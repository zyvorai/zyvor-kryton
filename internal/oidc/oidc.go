// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Package oidc adds browser single sign-on to krytond: the OpenID Connect
// authorization-code flow with PKCE, implemented on the standard library
// only (discovery, token exchange, RS256/ES256 ID token verification).
//
// A successful sign-in sets an encrypted, HttpOnly, SameSite=Lax session
// cookie; the auth package accepts it as an alternative to a bearer API key.
// API keys are never affected: a request that carries an Authorization
// header is judged on that header alone.
package oidc

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zyvorai/kryton/internal/auth"
)

// Routes served by Handler.Register.
const (
	LoginPath    = "/api/v1/auth/sso/login"
	CallbackPath = "/api/v1/auth/sso/callback"
	LogoutPath   = "/api/v1/auth/sso/logout"
	SessionPath  = "/api/v1/auth/sso/session"
	// CSRFHeader must echo the csrfToken from SessionPath on every unsafe
	// request authenticated by the session cookie.
	CSRFHeader = "X-Kryton-CSRF"
)

const (
	flowTTL        = 10 * time.Minute
	discoveryTTL   = time.Hour
	jwksTTL        = time.Hour
	jwksRetryAfter = time.Minute
	maxBody        = 1 << 20
)

// Config configures the single sign-on flow. The zero value is "off".
type Config struct {
	// Issuer is the IdP's issuer URL; discovery reads
	// {Issuer}/.well-known/openid-configuration.
	Issuer       string
	ClientID     string
	ClientSecret string // empty for a public client
	// RedirectURL is the absolute URL registered with the IdP; its path must
	// be CallbackPath. Its scheme decides the Secure cookie flag.
	RedirectURL string
	Scopes      []string
	// GroupsClaim names the ID token claim that holds group names.
	GroupsClaim string
	Rules       []Rule
	// DefaultRole/DefaultProjects apply to users no rule matches. With no
	// DefaultProjects such users are refused.
	DefaultRole     auth.Role
	DefaultProjects []string
	// ProviderName labels the sign-in button ("Sign in with <name>").
	ProviderName string
	// SessionKey encrypts the cookies. Every replica must share it.
	SessionKey []byte
	SessionTTL time.Duration
	// AllowInsecure permits http:// issuer and redirect URLs on non-loopback
	// hosts (KRYTON_ALLOW_INSECURE). Never set it in production.
	AllowInsecure bool
	// IdPLogout makes sign-out also end the session at the identity provider
	// (RP-initiated logout), when its discovery document has an
	// end_session_endpoint. The post-logout URL is the console root, which must
	// be registered at the IdP.
	IdPLogout bool
	// SSOOnly asks the console to hide the API key field on the sign-in screen.
	// It is presentation only: API keys keep working for automation.
	SSOOnly bool
	// LoginNotice is plain text shown on the sign-in screen (for example a
	// legal or acceptable-use notice).
	LoginNotice string
	// ClientIPHeader names a header set by a trusted reverse proxy that holds
	// the client address (see auth.ClientIP); it only affects audit records.
	ClientIPHeader string

	// Test hooks.
	HTTPClient *http.Client
	Now        func() time.Time
	Log        *slog.Logger
}

// Enabled reports whether single sign-on is configured at all.
func (c Config) Enabled() bool { return strings.TrimSpace(c.Issuer) != "" }

// Validate checks a Config. It is called by New and by config.Validate so
// that mistakes fail at startup, not at first sign-in.
func (c Config) Validate() error {
	if !c.Enabled() {
		return nil
	}
	if c.ClientID == "" {
		return errors.New("KRYTON_OIDC_CLIENT_ID is required when KRYTON_OIDC_ISSUER is set")
	}
	if err := checkURL("KRYTON_OIDC_ISSUER", c.Issuer, c.AllowInsecure); err != nil {
		return err
	}
	if c.RedirectURL == "" {
		return errors.New("KRYTON_OIDC_REDIRECT_URL is required when KRYTON_OIDC_ISSUER is set")
	}
	if err := checkURL("KRYTON_OIDC_REDIRECT_URL", c.RedirectURL, c.AllowInsecure); err != nil {
		return err
	}
	if u, _ := url.Parse(c.RedirectURL); u.Path != CallbackPath || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("KRYTON_OIDC_REDIRECT_URL must end in %s (no query or fragment)", CallbackPath)
	}
	if len(c.SessionKey) < 32 {
		return errors.New("the OIDC session key must be at least 32 bytes")
	}
	if c.DefaultRole != "" && !validRole(c.DefaultRole) {
		return fmt.Errorf("KRYTON_OIDC_DEFAULT_ROLE %q is invalid (use viewer, operator or admin)", c.DefaultRole)
	}
	if err := validateRules(c.Rules); err != nil {
		return fmt.Errorf("KRYTON_OIDC_ROLE_MAP: %w", err)
	}
	if len(c.Rules) == 0 && len(c.DefaultProjects) == 0 {
		return errors.New("OIDC would let nobody in: set KRYTON_OIDC_ROLE_MAP and/or KRYTON_OIDC_DEFAULT_PROJECTS")
	}
	if !slices.Contains(c.Scopes, "openid") {
		return errors.New("KRYTON_OIDC_SCOPES must include openid")
	}
	return nil
}

func checkURL(name, raw string, allowInsecure bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%s %q is not an absolute URL", name, raw)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if allowInsecure || isLoopback(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("%s must use https (http is accepted only for localhost or with KRYTON_ALLOW_INSECURE=true)", name)
	}
	return fmt.Errorf("%s %q must be an http(s) URL", name, raw)
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type discovery struct {
	Issuer      string   `json:"issuer"`
	AuthURL     string   `json:"authorization_endpoint"`
	TokenURL    string   `json:"token_endpoint"`
	JWKSURL     string   `json:"jwks_uri"`
	AuthMethods []string `json:"token_endpoint_auth_methods_supported"`
	UserinfoURL string   `json:"userinfo_endpoint"`
	EndSession  string   `json:"end_session_endpoint"`
}

// Event kinds sent to the observer (see Handler.SetObserver).
const (
	EventLogin       = "login"        // a session was created
	EventLoginFailed = "login_failed" // the flow ended without a session; Detail is the console error code
	EventLogout      = "logout"       // a session was ended by the user
)

// Event is a sign-in occurrence for the audit log. It never holds a token.
type Event struct {
	Kind   string
	User   string // "sso:<name>" once known
	Role   auth.Role
	Remote string
	Detail string
}

// SetObserver receives sign-in events. Call it before serving requests.
func (h *Handler) SetObserver(f func(Event)) { h.observer = f }

func (h *Handler) emit(r *http.Request, e Event) {
	if h.observer == nil {
		return
	}
	e.Remote = auth.ClientIP(r, h.cfg.ClientIPHeader)
	h.observer(e)
}

// Handler serves the sign-in routes and resolves session cookies.
type Handler struct {
	cfg      Config
	secure   bool
	sessions *sealer
	flows    *sealer
	client   *http.Client
	now      func() time.Time
	log      *slog.Logger
	observer func(Event)

	mu       sync.Mutex
	disc     *discovery
	discAt   time.Time
	keys     []keyEntry
	keysAt   time.Time
	keysTry  time.Time
	sessName string
	flowName string
}

// New validates cfg and builds a Handler. It does not contact the IdP.
func New(cfg Config) (*Handler, error) {
	if cfg.GroupsClaim == "" {
		cfg.GroupsClaim = "groups"
	}
	if len(cfg.Scopes) == 0 {
		cfg.Scopes = []string{"openid", "profile", "email"}
	}
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = 8 * time.Hour
	}
	if cfg.ProviderName == "" {
		cfg.ProviderName = "SSO"
	}
	cfg.Issuer = strings.TrimRight(cfg.Issuer, "/")
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	h := &Handler{cfg: cfg, client: cfg.HTTPClient, now: cfg.Now, log: cfg.Log}
	if h.client == nil {
		h.client = &http.Client{Timeout: 10 * time.Second}
	}
	if h.now == nil {
		h.now = time.Now
	}
	if h.log == nil {
		h.log = slog.Default()
	}
	u, _ := url.Parse(cfg.RedirectURL)
	h.secure = u.Scheme == "https"
	h.sessName, h.flowName = "kryton_session", "kryton_oidc"
	if h.secure {
		// The __Host- prefix makes browsers insist on Secure, Path=/ and no Domain.
		h.sessName, h.flowName = "__Host-kryton_session", "__Host-kryton_oidc"
	}
	var err error
	if h.sessions, err = newSealer(cfg.SessionKey, "session"); err != nil {
		return nil, err
	}
	if h.flows, err = newSealer(cfg.SessionKey, "flow"); err != nil {
		return nil, err
	}
	return h, nil
}

// Register mounts the sign-in routes on mux.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET "+LoginPath, h.login)
	mux.HandleFunc("GET "+CallbackPath, h.callback)
	mux.HandleFunc("POST "+LogoutPath, h.logout)
	mux.HandleFunc("GET "+SessionPath, h.session)
}

// Warm tries discovery once so a bad issuer shows up in the startup log.
func (h *Handler) Warm(ctx context.Context) error {
	_, err := h.discover(ctx)
	return err
}

// ---- IdP metadata ---------------------------------------------------------

func (h *Handler) getJSON(ctx context.Context, u string, v any) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := h.client.Do(req) // #nosec G704 -- URL is operator configuration or taken from the configured issuer's discovery document
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: HTTP %d", u, resp.StatusCode)
	}
	if v != nil {
		if err := json.Unmarshal(body, v); err != nil {
			return nil, fmt.Errorf("GET %s: %w", u, err)
		}
	}
	return body, nil
}

func (h *Handler) discover(ctx context.Context) (*discovery, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.disc != nil && h.now().Sub(h.discAt) < discoveryTTL {
		return h.disc, nil
	}
	var d discovery
	if _, err := h.getJSON(ctx, h.cfg.Issuer+"/.well-known/openid-configuration", &d); err != nil {
		return nil, fmt.Errorf("oidc discovery: %w", err)
	}
	if strings.TrimRight(d.Issuer, "/") != h.cfg.Issuer {
		return nil, fmt.Errorf("oidc discovery: issuer %q does not match KRYTON_OIDC_ISSUER %q", d.Issuer, h.cfg.Issuer)
	}
	for name, v := range map[string]string{"authorization_endpoint": d.AuthURL, "token_endpoint": d.TokenURL, "jwks_uri": d.JWKSURL} {
		if err := checkURL(name, v, h.cfg.AllowInsecure); err != nil {
			return nil, fmt.Errorf("oidc discovery: %w", err)
		}
	}
	h.disc, h.discAt = &d, h.now()
	return h.disc, nil
}

// signingKeys returns the cached JWKS, refetching when stale or, at most once
// a minute, when force is set (an ID token named a key we do not have).
func (h *Handler) signingKeys(ctx context.Context, d *discovery, force bool) ([]keyEntry, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	stale := h.keys == nil || now.Sub(h.keysAt) >= jwksTTL
	canForce := force && now.Sub(h.keysTry) >= jwksRetryAfter
	if !stale && !canForce {
		return h.keys, nil
	}
	h.keysTry = now
	raw, err := h.getJSON(ctx, d.JWKSURL, nil)
	if err != nil {
		if h.keys != nil {
			return h.keys, nil // keep serving the old set through an IdP blip
		}
		return nil, fmt.Errorf("fetch jwks: %w", err)
	}
	keys, err := parseJWKS(raw)
	if err != nil {
		return nil, err
	}
	h.keys, h.keysAt = keys, now
	return keys, nil
}

// ---- routes ---------------------------------------------------------------

func (h *Handler) cookie(name, value string, maxAge int) *http.Cookie {
	// #nosec G124 -- Secure follows the redirect URL scheme: http is accepted only for loopback or KRYTON_ALLOW_INSECURE
	return &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: h.secure, SameSite: http.SameSiteLaxMode,
	}
}

// login starts the flow: new state, nonce and PKCE verifier, kept in a
// short-lived sealed cookie, then a redirect to the IdP.
func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	d, err := h.discover(r.Context())
	if err != nil {
		h.log.Error("sso login: IdP unavailable", "error", err)
		redirectError(w, r, "unavailable")
		return
	}
	state, e1 := randomToken(32)
	nonce, e2 := randomToken(32)
	verifier, e3 := randomToken(32)
	if e1 != nil || e2 != nil || e3 != nil {
		redirectError(w, r, "unavailable")
		return
	}
	flow := flowState{State: state, Nonce: nonce, Verifier: verifier, Return: safeReturn(r.URL.Query().Get("return")), Expires: h.now().Add(flowTTL).Unix()}
	sealed, err := h.flows.seal(flow)
	if err != nil {
		redirectError(w, r, "unavailable")
		return
	}
	http.SetCookie(w, h.cookie(h.flowName, sealed, int(flowTTL.Seconds())))
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {h.cfg.ClientID},
		"redirect_uri":          {h.cfg.RedirectURL},
		"scope":                 {strings.Join(h.cfg.Scopes, " ")},
		"state":                 {state},
		"nonce":                 {nonce},
		"code_challenge":        {pkceChallenge(verifier)},
		"code_challenge_method": {"S256"},
	}
	sep := "?"
	if strings.Contains(d.AuthURL, "?") {
		sep = "&"
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, d.AuthURL+sep+q.Encode(), http.StatusFound)
}

func (h *Handler) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// The login cookie is single use whatever happens next.
	http.SetCookie(w, h.cookie(h.flowName, "", -1))
	fail := func(code string) {
		h.emit(r, Event{Kind: EventLoginFailed, Detail: code})
		redirectError(w, r, code)
	}
	c, err := r.Cookie(h.flowName)
	if err != nil {
		h.log.Warn("sso callback: login cookie missing")
		fail("state")
		return
	}
	var flow flowState
	if err := h.flows.open(c.Value, &flow); err != nil || flow.expired(h.now()) {
		h.log.Warn("sso callback: login cookie invalid or expired")
		fail("state")
		return
	}
	q := r.URL.Query()
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(flow.State)) != 1 {
		h.log.Warn("sso callback: state mismatch")
		fail("state")
		return
	}
	if e := q.Get("error"); e != "" {
		h.log.Warn("sso callback: IdP refused sign-in", "error", e, "description", truncate(q.Get("error_description"), 200))
		fail("denied")
		return
	}
	code := q.Get("code")
	if code == "" {
		fail("state")
		return
	}
	p, idToken, code2 := h.complete(r.Context(), code, flow)
	if code2 != "" {
		fail(code2)
		return
	}
	now := h.now()
	csrf, err := randomToken(32)
	if err != nil {
		fail("unavailable")
		return
	}
	sd := sessionData{
		Name: p.Name, Role: p.Role, Projects: p.Projects, Grants: p.Grants,
		CSRF: csrf, Issued: now.Unix(), Expires: now.Add(h.cfg.SessionTTL).Unix(),
	}
	if h.cfg.IdPLogout {
		sd.IDToken = idToken // only used as id_token_hint at sign-out; see sealSession for the size cap
	}
	sealed, err := h.sealSession(sd)
	if err != nil {
		fail("unavailable")
		return
	}
	http.SetCookie(w, h.cookie(h.sessName, sealed, int(h.cfg.SessionTTL.Seconds())))
	h.log.Info("sso sign-in", "user", p.Name)
	h.emit(r, Event{Kind: EventLogin, User: p.Name, Role: p.Role})
	http.Redirect(w, r, flow.Return, http.StatusFound)
}

// complete exchanges the code and verifies the ID token. On failure it
// returns a short error code for the console; details go to the log.
//
// It also returns the verified raw ID token (never logged) for the logout hint.
func (h *Handler) complete(ctx context.Context, code string, flow flowState) (auth.Principal, string, string) {
	d, err := h.discover(ctx)
	if err != nil {
		h.log.Error("sso callback: IdP unavailable", "error", err)
		return auth.Principal{}, "", "unavailable"
	}
	idToken, accessToken, err := h.exchange(ctx, d, code, flow.Verifier)
	if err != nil {
		h.log.Warn("sso callback: code exchange failed", "error", err)
		return auth.Principal{}, "", "exchange"
	}
	cl, err := h.verifyIDToken(ctx, d, idToken, flow.Nonce)
	if err != nil {
		h.log.Warn("sso callback: ID token rejected", "error", err)
		return auth.Principal{}, "", "token"
	}
	h.fillGroupsFromUserinfo(ctx, d, cl, accessToken)
	p, err := h.cfg.mapPrincipal(cl)
	if err != nil {
		h.log.Warn("sso callback: no access", "user", displayName(cl))
		return auth.Principal{}, "", "no_access"
	}
	return p, idToken, ""
}

func (h *Handler) exchange(ctx context.Context, d *discovery, code, verifier string) (idToken, accessToken string, err error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {h.cfg.RedirectURL},
		"code_verifier": {verifier},
	}
	basic := false
	if h.cfg.ClientSecret == "" {
		form.Set("client_id", h.cfg.ClientID)
	} else if slices.Contains(d.AuthMethods, "client_secret_post") && !slices.Contains(d.AuthMethods, "client_secret_basic") {
		form.Set("client_id", h.cfg.ClientID)
		form.Set("client_secret", h.cfg.ClientSecret)
	} else {
		basic = true
	}
	req, rerr := http.NewRequestWithContext(ctx, http.MethodPost, d.TokenURL, strings.NewReader(form.Encode()))
	if rerr != nil {
		return "", "", rerr
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if basic {
		req.SetBasicAuth(url.QueryEscape(h.cfg.ClientID), url.QueryEscape(h.cfg.ClientSecret))
	}
	resp, err := h.client.Do(req) // #nosec G704 -- token endpoint comes from the configured issuer's discovery document
	if err != nil {
		return "", "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return "", "", err
	}
	var tr struct {
		IDToken     string `json:"id_token"`
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	_ = json.Unmarshal(body, &tr)
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("token endpoint answered HTTP %d (%s)", resp.StatusCode, tr.Error)
	}
	if tr.IDToken == "" {
		return "", "", errors.New("token endpoint returned no id_token (is the openid scope granted?)")
	}
	return tr.IDToken, tr.AccessToken, nil
}

func (h *Handler) verifyIDToken(ctx context.Context, d *discovery, tok, nonce string) (claims, error) {
	hdr, cl, input, sig, err := splitJWT(tok)
	if err != nil {
		return nil, err
	}
	keys, err := h.signingKeys(ctx, d, false)
	if err != nil {
		return nil, err
	}
	err = verifySignature(hdr, keys, input, sig)
	if errors.Is(err, errUnknownKey) { // the IdP may have rotated its keys
		if keys, kerr := h.signingKeys(ctx, d, true); kerr == nil {
			err = verifySignature(hdr, keys, input, sig)
		}
	}
	if err != nil {
		return nil, err
	}
	if err := validateClaims(cl, h.cfg.Issuer, h.cfg.ClientID, nonce, h.now()); err != nil {
		return nil, err
	}
	return cl, nil
}

// fillGroupsFromUserinfo asks the IdP's userinfo endpoint for the groups claim
// when the ID token has none (some IdPs keep large claims out of the token).
// It only runs when role rules exist, the claim is absent and the IdP offers
// the endpoint; the answer must belong to the same subject. Failure is not
// fatal: the user then simply matches no group rule.
func (h *Handler) fillGroupsFromUserinfo(ctx context.Context, d *discovery, cl claims, accessToken string) {
	if len(h.cfg.Rules) == 0 || len(cl.groups(h.cfg.GroupsClaim)) > 0 || d.UserinfoURL == "" || accessToken == "" {
		return
	}
	if err := checkURL("userinfo_endpoint", d.UserinfoURL, h.cfg.AllowInsecure); err != nil {
		h.log.Warn("sso callback: userinfo endpoint ignored", "error", err)
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.UserinfoURL, nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	resp, err := h.client.Do(req) // #nosec G704 -- endpoint comes from the configured issuer's discovery document
	if err != nil {
		h.log.Warn("sso callback: userinfo request failed", "error", err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		h.log.Warn("sso callback: userinfo request refused", "status", resp.StatusCode)
		return
	}
	var ui claims
	if json.Unmarshal(body, &ui) != nil {
		return
	}
	if sub := cl.str("sub"); sub == "" || subtle.ConstantTimeCompare([]byte(ui.str("sub")), []byte(sub)) != 1 {
		h.log.Warn("sso callback: userinfo subject does not match the ID token; ignored")
		return
	}
	if v, ok := ui[h.cfg.GroupsClaim]; ok {
		cl[h.cfg.GroupsClaim] = v
	}
}

// LogoutResult is the JSON answer of POST /api/v1/auth/sso/logout when the
// identity provider should also end its session; otherwise the answer is 204.
type LogoutResult struct {
	RedirectURL string `json:"redirectUrl"`
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s, had := h.readSession(r)
	http.SetCookie(w, h.cookie(h.sessName, "", -1))
	if had {
		h.emit(r, Event{Kind: EventLogout, User: s.Name, Role: s.Role})
	}
	if had && h.cfg.IdPLogout {
		if d, err := h.discover(r.Context()); err == nil && d.EndSession != "" && checkURL("end_session_endpoint", d.EndSession, h.cfg.AllowInsecure) == nil {
			u, _ := url.Parse(d.EndSession)
			q := u.Query()
			q.Set("client_id", h.cfg.ClientID)
			if s.IDToken != "" {
				// Lets the IdP end the session without its own "sign out?" confirmation page.
				q.Set("id_token_hint", s.IDToken)
			} else if s.Name != "" {
				// The token did not fit in the cookie (or the session predates this feature).
				q.Set("logout_hint", s.Name)
			}
			if back, err := url.Parse(h.cfg.RedirectURL); err == nil {
				q.Set("post_logout_redirect_uri", back.Scheme+"://"+back.Host+"/")
			}
			u.RawQuery = q.Encode()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(LogoutResult{RedirectURL: u.String()})
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// SessionInfo is the public answer of GET /api/v1/auth/sso/session.
type SessionInfo struct {
	Enabled       bool   `json:"enabled"`
	ProviderName  string `json:"providerName,omitempty"`
	LoginURL      string `json:"loginUrl,omitempty"`
	Authenticated bool   `json:"authenticated"`
	Name          string `json:"name,omitempty"`
	ExpiresAt     string `json:"expiresAt,omitempty"`
	CSRFToken     string `json:"csrfToken,omitempty"`
	// SSOOnly asks the console to hide the API key field; Notice is shown on
	// the sign-in screen. Both are public by design.
	SSOOnly bool   `json:"ssoOnly,omitempty"`
	Notice  string `json:"notice,omitempty"`
}

func (h *Handler) session(w http.ResponseWriter, r *http.Request) {
	info := SessionInfo{Enabled: true, ProviderName: h.cfg.ProviderName, LoginURL: LoginPath, SSOOnly: h.cfg.SSOOnly, Notice: h.cfg.LoginNotice}
	if s, ok := h.readSession(r); ok {
		info.Authenticated, info.Name, info.CSRFToken = true, s.Name, s.CSRF
		info.ExpiresAt = time.Unix(s.Expires, 0).UTC().Format(time.RFC3339)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(info)
}

// ---- session cookie -------------------------------------------------------

type sessionData struct {
	Name     string               `json:"n"`
	Role     auth.Role            `json:"r,omitempty"`
	Projects []string             `json:"p,omitempty"`
	Grants   map[string]auth.Role `json:"g,omitempty"`
	CSRF     string               `json:"c"`
	// IDToken is the raw ID token, kept only to send as id_token_hint on IdP sign-out
	// (KRYTON_OIDC_IDP_LOGOUT). It is never logged or returned by any API.
	IDToken string `json:"t,omitempty"`
	Issued  int64  `json:"i"`
	Expires int64  `json:"e"`
}

// maxSessionCookieValue caps the sealed session cookie value. Browsers drop a cookie
// above about 4096 bytes counting name and attributes, so stay well below that;
// a normal session is about 0.5 KB and an ES256 Haven ID token adds about 1.3 KB.
const maxSessionCookieValue = 3600

// sealSession seals the session. When the ID token would push the cookie over
// maxSessionCookieValue (many groups in the token), it is left out: the session
// still works and sign-out falls back to client_id + logout_hint.
func (h *Handler) sealSession(sd sessionData) (string, error) {
	sealed, err := h.sessions.seal(sd)
	if err != nil || sd.IDToken == "" || len(sealed) <= maxSessionCookieValue {
		return sealed, err
	}
	h.log.Info("sso sign-in: ID token too large for the session cookie; sign-out will not send id_token_hint", "user", sd.Name, "sealedBytes", len(sealed))
	sd.IDToken = ""
	return h.sessions.seal(sd)
}

func (h *Handler) readSession(r *http.Request) (sessionData, bool) {
	var s sessionData
	c, err := r.Cookie(h.sessName)
	if err != nil || h.sessions.open(c.Value, &s) != nil || h.now().Unix() >= s.Expires || s.Name == "" {
		return sessionData{}, false
	}
	return s, true
}

// Resolve implements auth.SessionResolver. ok is false when the request has
// no valid session cookie. An unsafe method also needs the CSRF token and a
// same-site origin; failing that is an error, never a silent fallback.
func (h *Handler) Resolve(r *http.Request) (auth.Principal, bool, error) {
	s, ok := h.readSession(r)
	if !ok {
		return auth.Principal{}, false, nil
	}
	if !safeMethod(r.Method) {
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			return auth.Principal{}, false, errors.New("cross-site request refused")
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get(CSRFHeader)), []byte(s.CSRF)) != 1 {
			return auth.Principal{}, false, errors.New("missing or wrong " + CSRFHeader)
		}
	}
	return auth.Principal{Name: s.Name, Role: s.Role, Projects: s.Projects, Grants: s.Grants, Method: "sso",
		ExpiresAt: time.Unix(s.Expires, 0).UTC().Format(time.RFC3339)}, true, nil
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// ---- helpers --------------------------------------------------------------

func redirectError(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, "/?sso_error="+url.QueryEscape(code), http.StatusFound)
}

// safeReturn keeps the post-login redirect on this origin: a rooted path, not
// protocol-relative, no backslashes or control characters.
func safeReturn(v string) string {
	if v == "" || len(v) > 512 || v[0] != '/' || strings.HasPrefix(v, "//") || strings.ContainsAny(v, "\\\r\n\t") {
		return "/"
	}
	for _, r := range v {
		if r < 0x20 || r == 0x7f {
			return "/"
		}
	}
	return v
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// GenerateKey returns a random session key, for deployments that did not
// configure one (sessions then end at restart).
func GenerateKey() ([]byte, error) {
	s, err := randomToken(48)
	if err != nil {
		return nil, err
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	return b, err
}
