// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package oidc

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zyvorai/kryton/internal/auth"
	"github.com/zyvorai/kryton/internal/oidc/oidctest"
)

const testKey = "0123456789abcdef0123456789abcdef-test-only"

type env struct {
	t      *testing.T
	idp    *oidctest.Provider
	h      *Handler
	srv    *httptest.Server
	client *http.Client
	now    time.Time
}

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// newEnv starts a fake IdP and a Kryton handler served over a real listener.
func newEnv(t *testing.T, tweak func(c *Config)) *env {
	t.Helper()
	e := &env{t: t, now: time.Now()}
	e.srv = httptest.NewUnstartedServer(nil)
	redirect := "http://" + e.srv.Listener.Addr().String() + CallbackPath
	e.idp = oidctest.New("kryton", "s3cret-test", redirect)
	cfg := Config{
		Issuer: e.idp.Issuer, ClientID: "kryton", ClientSecret: "s3cret-test", RedirectURL: redirect,
		Rules: []Rule{
			{Group: "kryton-admins", Role: auth.Admin, Projects: []string{"*"}},
			{Group: "team-a", Role: auth.Operator, Projects: []string{"a"}},
			{Group: "team-a-ro", Role: auth.Viewer, Projects: []string{"a", "b"}},
		},
		SessionKey: []byte(testKey), ProviderName: "Veyron",
		Log: quietLog(), Now: func() time.Time { return e.now },
	}
	if tweak != nil {
		tweak(&cfg)
	}
	var err error
	if e.h, err = New(cfg); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	e.h.Register(mux)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "console") })
	e.srv.Config.Handler = mux
	e.srv.Start()
	t.Cleanup(func() { e.srv.Close(); e.idp.Close() })
	jar, _ := cookiejar.New(nil)
	e.client = &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	e.idp.With(map[string]any{"groups": []any{"kryton-admins"}})
	return e
}

func (e *env) get(u string) *http.Response {
	e.t.Helper()
	resp, err := e.client.Get(u)
	if err != nil {
		e.t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp
}

// signIn walks login -> IdP -> callback by hand and returns the callback response.
func (e *env) signIn(ret string) *http.Response {
	e.t.Helper()
	login := e.get(e.srv.URL + LoginPath + "?return=" + url.QueryEscape(ret))
	if login.StatusCode != http.StatusFound {
		e.t.Fatalf("login status %d", login.StatusCode)
	}
	authz := e.get(login.Header.Get("Location"))
	if authz.StatusCode != http.StatusFound {
		e.t.Fatalf("authorize status %d", authz.StatusCode)
	}
	return e.get(authz.Header.Get("Location"))
}

func location(t *testing.T, r *http.Response) *url.URL {
	t.Helper()
	u, err := url.Parse(r.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func setCookie(r *http.Response, name string) *http.Cookie {
	for _, c := range r.Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestPKCEVector(t *testing.T) {
	// RFC 7636 appendix B.
	if got := pkceChallenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"); got != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" {
		t.Fatalf("challenge %q", got)
	}
}

func TestLoginRedirectCarriesPKCEStateNonce(t *testing.T) {
	e := newEnv(t, nil)
	login := e.get(e.srv.URL + LoginPath)
	if login.StatusCode != http.StatusFound {
		t.Fatalf("status %d", login.StatusCode)
	}
	loc := location(t, login)
	if !strings.HasPrefix(loc.String(), e.idp.Issuer+"/authorize?") {
		t.Fatalf("redirect %s", loc)
	}
	q := loc.Query()
	for k, want := range map[string]string{
		"response_type": "code", "client_id": "kryton", "redirect_uri": e.h.cfg.RedirectURL,
		"scope": "openid profile email", "code_challenge_method": "S256",
	} {
		if q.Get(k) != want {
			t.Errorf("%s = %q, want %q", k, q.Get(k), want)
		}
	}
	if len(q.Get("state")) < 40 || len(q.Get("nonce")) < 40 || len(q.Get("code_challenge")) != 43 {
		t.Errorf("weak or missing state/nonce/challenge: %v", q)
	}
	// The challenge must be the S256 of the verifier sealed in the login cookie.
	fc := setCookie(login, "kryton_oidc")
	if fc == nil {
		t.Fatal("no login cookie")
	}
	var f flowState
	if err := e.h.flows.open(fc.Value, &f); err != nil {
		t.Fatal(err)
	}
	if pkceChallenge(f.Verifier) != q.Get("code_challenge") || f.State != q.Get("state") || f.Nonce != q.Get("nonce") {
		t.Error("login cookie does not match the redirect")
	}
	if strings.Contains(fc.Value, f.Verifier) {
		t.Error("verifier visible in cookie")
	}
	if !fc.HttpOnly || fc.SameSite != http.SameSiteLaxMode || fc.MaxAge != 600 {
		t.Errorf("login cookie flags: %+v", fc)
	}
	// Two logins never share secrets.
	q2 := location(t, e.get(e.srv.URL+LoginPath)).Query()
	if q2.Get("state") == q.Get("state") || q2.Get("nonce") == q.Get("nonce") {
		t.Error("state/nonce reused")
	}
}

func TestFullFlowSetsSessionAndAuthenticates(t *testing.T) {
	e := newEnv(t, nil)
	cb := e.signIn("/#/machines")
	if cb.StatusCode != http.StatusFound || location(t, cb).Path != "/" {
		t.Fatalf("callback: %d -> %s", cb.StatusCode, cb.Header.Get("Location"))
	}
	if setCookie(cb, "kryton_oidc").MaxAge >= 0 {
		t.Error("login cookie not cleared")
	}
	sc := setCookie(cb, "kryton_session")
	if sc == nil || !sc.HttpOnly || sc.SameSite != http.SameSiteLaxMode || sc.Path != "/" || sc.MaxAge != 8*3600 {
		t.Fatalf("session cookie flags: %+v", sc)
	}
	if sc.Secure {
		t.Error("http redirect URL must not set Secure (browsers would drop it)")
	}
	if strings.Contains(sc.Value, "alice") {
		t.Error("session cookie is not encrypted")
	}

	// The session answers GET requests through the Authenticator.
	req, _ := http.NewRequest("GET", e.srv.URL+"/x", nil)
	req.AddCookie(sc)
	p, ok, err := e.h.Resolve(req)
	if err != nil || !ok || p.Name != "sso:alice" || p.Role != auth.Admin || !reflect.DeepEqual(p.Projects, []string{"*"}) {
		t.Fatalf("resolve: %+v ok=%v err=%v", p, ok, err)
	}

	// Session endpoint.
	resp, _ := e.client.Get(e.srv.URL + SessionPath)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.Header.Get("Cache-Control") != "no-store" || !strings.Contains(string(body), `"authenticated":true`) ||
		!strings.Contains(string(body), `"providerName":"Veyron"`) || !strings.Contains(string(body), `"csrfToken"`) {
		t.Errorf("session body %s", body)
	}

	// Unsafe methods need the CSRF token.
	post, _ := http.NewRequest("POST", e.srv.URL+"/x", nil)
	post.AddCookie(sc)
	if _, ok, err := e.h.Resolve(post); ok || err == nil {
		t.Error("POST without CSRF token was accepted")
	}
	post.Header.Set(CSRFHeader, "wrong")
	if _, ok, err := e.h.Resolve(post); ok || err == nil {
		t.Error("POST with wrong CSRF token was accepted")
	}
	var s sessionData
	_ = e.h.sessions.open(sc.Value, &s)
	post.Header.Set(CSRFHeader, s.CSRF)
	if _, ok, err := e.h.Resolve(post); !ok || err != nil {
		t.Errorf("POST with CSRF token refused: %v", err)
	}
	post.Header.Set("Sec-Fetch-Site", "cross-site")
	if _, ok, err := e.h.Resolve(post); ok || err == nil {
		t.Error("cross-site POST was accepted")
	}
}

func TestReturnPathIsFollowed(t *testing.T) {
	e := newEnv(t, nil)
	cb := e.signIn("/some/page")
	if location(t, cb).Path != "/some/page" {
		t.Errorf("location %s", cb.Header.Get("Location"))
	}
}

func TestSessionLifetimeAndTampering(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.SessionTTL = time.Hour })
	sc := setCookie(e.signIn("/"), "kryton_session")
	req := func(c *http.Cookie) *http.Request {
		r, _ := http.NewRequest("GET", e.srv.URL+"/x", nil)
		r.AddCookie(c)
		return r
	}
	if _, ok, _ := e.h.Resolve(req(sc)); !ok {
		t.Fatal("fresh session refused")
	}
	// Tampered value.
	bad := *sc
	bad.Value = sc.Value[:len(sc.Value)-2] + "AA"
	if _, ok, _ := e.h.Resolve(req(&bad)); ok {
		t.Error("tampered session accepted")
	}
	// A login-flow cookie is not a session (distinct keys per purpose).
	login := e.get(e.srv.URL + LoginPath)
	fc := setCookie(login, "kryton_oidc")
	asSession := &http.Cookie{Name: "kryton_session", Value: fc.Value}
	if _, ok, _ := e.h.Resolve(req(asSession)); ok {
		t.Error("login cookie accepted as a session")
	}
	// Another deployment's key cannot forge a session.
	other, _ := New(Config{Issuer: e.idp.Issuer, ClientID: "kryton", RedirectURL: e.h.cfg.RedirectURL, SessionKey: []byte(strings.Repeat("z", 40)),
		Rules: e.h.cfg.Rules, Log: quietLog()})
	if _, ok, _ := other.Resolve(req(sc)); ok {
		t.Error("session sealed with a different key accepted")
	}
	// Expiry.
	e.now = e.now.Add(61 * time.Minute)
	if _, ok, _ := e.h.Resolve(req(sc)); ok {
		t.Error("expired session accepted")
	}
}

func TestLogoutClearsSession(t *testing.T) {
	e := newEnv(t, nil)
	e.signIn("/")
	resp, err := e.client.Post(e.srv.URL+LogoutPath, "text/plain", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	c := setCookie(resp, "kryton_session")
	if resp.StatusCode != http.StatusNoContent || c == nil || c.MaxAge >= 0 || !c.HttpOnly {
		t.Fatalf("logout: %d %+v", resp.StatusCode, c)
	}
	body, _ := io.ReadAll(e.get2(SessionPath).Body)
	if !strings.Contains(string(body), `"authenticated":false`) {
		t.Errorf("still signed in: %s", body)
	}
	req, _ := http.NewRequest("POST", e.srv.URL+LogoutPath, nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	r2, _ := e.client.Do(req)
	_ = r2.Body.Close()
	if r2.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site logout status %d", r2.StatusCode)
	}
}

func (e *env) get2(path string) *http.Response {
	resp, err := e.client.Get(e.srv.URL + path)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp
}

func TestSecureCookiesWithHTTPSRedirect(t *testing.T) {
	idp := oidctest.New("kryton", "s", "https://kryton.example.test"+CallbackPath)
	defer idp.Close()
	h, err := New(Config{Issuer: idp.Issuer, ClientID: "kryton", ClientSecret: "s", RedirectURL: "https://kryton.example.test" + CallbackPath,
		DefaultProjects: []string{"a"}, SessionKey: []byte(testKey), Log: quietLog()})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.login(rec, httptest.NewRequest("GET", LoginPath, nil))
	fc := setCookie(rec.Result(), "__Host-kryton_oidc")
	if fc == nil || !fc.Secure || !fc.HttpOnly || fc.SameSite != http.SameSiteLaxMode || fc.Path != "/" || fc.Domain != "" {
		t.Fatalf("login cookie: %+v", fc)
	}
	// Finish the flow against the fake IdP and inspect the session cookie.
	authz, _ := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Get(rec.Result().Header.Get("Location"))
	_ = authz.Body.Close()
	cbURL := authz.Header.Get("Location")
	cb := httptest.NewRecorder()
	req := httptest.NewRequest("GET", cbURL, nil)
	req.AddCookie(fc)
	h.callback(cb, req)
	sc := setCookie(cb.Result(), "__Host-kryton_session")
	if sc == nil || !sc.Secure || !sc.HttpOnly || sc.SameSite != http.SameSiteLaxMode || sc.Path != "/" || sc.Domain != "" {
		t.Fatalf("session cookie: %+v (location %s)", sc, cb.Header().Get("Location"))
	}
}

func ssoError(t *testing.T, r *http.Response) string {
	t.Helper()
	if r.StatusCode != http.StatusFound {
		t.Fatalf("status %d", r.StatusCode)
	}
	if e := location(t, r).Query().Get("sso_error"); e != "" {
		return e
	}
	return "<signed in>"
}

func TestCallbackRejectsBadState(t *testing.T) {
	e := newEnv(t, nil)
	login := e.get(e.srv.URL + LoginPath)
	authz := e.get(login.Header.Get("Location"))
	cbURL := location(t, authz)
	q := cbURL.Query()
	q.Set("state", "attacker-chosen")
	cbURL.RawQuery = q.Encode()
	if got := ssoError(t, e.get(cbURL.String())); got != "state" {
		t.Fatalf("forged state: %q", got)
	}
	if e.get2(SessionPath).Header.Get("Set-Cookie") != "" && setCookie(e.get2(SessionPath), "kryton_session") != nil {
		t.Error("session issued after a state failure")
	}
}

func TestCallbackWithoutOrReplayedLoginCookie(t *testing.T) {
	e := newEnv(t, nil)
	login := e.get(e.srv.URL + LoginPath)
	authz := e.get(login.Header.Get("Location"))
	cb := authz.Header.Get("Location")
	// A browser that never started the flow (login CSRF / stolen link).
	fresh := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, _ := fresh.Get(cb)
	_ = resp.Body.Close()
	if got := ssoError(t, resp); got != "state" {
		t.Errorf("no cookie: %q", got)
	}
	// The real browser completes it once; replaying the same URL fails.
	if got := ssoError(t, e.get(cb)); got != "<signed in>" {
		t.Fatalf("first use: %q", got)
	}
	jar2, _ := cookiejar.New(nil)
	e.client.Jar = jar2
	if got := ssoError(t, e.get(cb)); got != "state" {
		t.Errorf("replay: %q", got)
	}
}

func TestCallbackLoginCookieExpires(t *testing.T) {
	e := newEnv(t, nil)
	login := e.get(e.srv.URL + LoginPath)
	authz := e.get(login.Header.Get("Location"))
	e.now = e.now.Add(11 * time.Minute)
	if got := ssoError(t, e.get(authz.Header.Get("Location"))); got != "state" {
		t.Errorf("expired flow: %q", got)
	}
}

func TestIdPDenialAndFailures(t *testing.T) {
	cases := []struct {
		name string
		set  func(p *oidctest.Provider)
		want string
	}{
		{"user denied at IdP", func(p *oidctest.Provider) { p.Deny = true }, "denied"},
		{"token endpoint error", func(p *oidctest.Provider) { p.TokenStatus = 500 }, "exchange"},
		{"no id_token", func(p *oidctest.Provider) { p.NoIDToken = true }, "exchange"},
		{"signed by unknown key", func(p *oidctest.Provider) { p.WrongKey = true }, "token"},
		{"nonce replayed", func(p *oidctest.Provider) { p.Mutate = func(c map[string]any) { c["nonce"] = "other" } }, "token"},
		{"wrong audience", func(p *oidctest.Provider) { p.Mutate = func(c map[string]any) { c["aud"] = "another-app" } }, "token"},
		{"wrong issuer", func(p *oidctest.Provider) { p.Mutate = func(c map[string]any) { c["iss"] = "https://evil.test" } }, "token"},
		{"expired", func(p *oidctest.Provider) {
			p.Mutate = func(c map[string]any) { c["exp"] = float64(time.Now().Add(-time.Hour).Unix()) }
		}, "token"},
		{"no subject", func(p *oidctest.Provider) { p.Mutate = func(c map[string]any) { c["sub"] = "" } }, "token"},
		{"no groups, no default", func(p *oidctest.Provider) { p.Claims = map[string]any{"groups": []any{"unrelated"}} }, "no_access"},
		{"multi-audience without azp", func(p *oidctest.Provider) {
			p.Mutate = func(c map[string]any) { c["aud"] = []any{"kryton", "x"} }
		}, "token"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, nil)
			e.idp.Set(tc.set)
			cb := e.signIn("/")
			if got := ssoError(t, cb); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			if setCookie(cb, "kryton_session") != nil {
				t.Error("session cookie set on failure")
			}
		})
	}
}

func TestES256AndPostAuth(t *testing.T) {
	e := newEnv(t, nil)
	e.idp.Set(func(p *oidctest.Provider) { p.ES256, p.PostAuth = true, true })
	if got := ssoError(t, e.signIn("/")); got != "<signed in>" {
		t.Fatalf("ES256 + client_secret_post: %q", got)
	}
}

func TestPublicClientHasNoSecret(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.ClientSecret = "" })
	e.idp.ClientSecret = ""
	if got := ssoError(t, e.signIn("/")); got != "<signed in>" {
		t.Fatalf("public client: %q", got)
	}
}

func TestWrongClientSecretFails(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.ClientSecret = "nope" })
	if got := ssoError(t, e.signIn("/")); got != "exchange" {
		t.Fatalf("%q", got)
	}
}

func TestDiscoveryFailureAndIssuerMismatch(t *testing.T) {
	e := newEnv(t, nil)
	e.idp.Close()
	if got := ssoError(t, e.get(e.srv.URL+LoginPath)); got != "unavailable" {
		t.Errorf("IdP down: %q", got)
	}
	// Issuer in the document differs from the configured one (mix-up defence).
	idp := oidctest.New("kryton", "s", "http://127.0.0.1:1"+CallbackPath)
	defer idp.Close()
	h, _ := New(Config{Issuer: idp.Issuer + "/", ClientID: "kryton", RedirectURL: "http://127.0.0.1:1" + CallbackPath, DefaultProjects: []string{"a"}, SessionKey: []byte(testKey), Log: quietLog()})
	if _, err := h.discover(context.Background()); err != nil {
		t.Fatalf("trailing slash must be tolerated: %v", err)
	}
	h2, _ := New(Config{Issuer: idp.Issuer + "/realm", ClientID: "kryton", RedirectURL: "http://127.0.0.1:1" + CallbackPath, DefaultProjects: []string{"a"}, SessionKey: []byte(testKey), Log: quietLog()})
	if _, err := h2.discover(context.Background()); err == nil {
		t.Error("discovery from the wrong path accepted")
	}
}

func TestDefaultProjectsLeastPrivilege(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.DefaultProjects = []string{"a"} })
	e.idp.With(map[string]any{"groups": []any{"nobody"}})
	sc := setCookie(e.signIn("/"), "kryton_session")
	r, _ := http.NewRequest("GET", e.srv.URL, nil)
	r.AddCookie(sc)
	p, ok, _ := e.h.Resolve(r)
	if !ok || p.Role != "" || p.Grants["a"] != auth.Viewer || len(p.Grants) != 1 {
		t.Fatalf("default access: %+v", p)
	}
	if auth.Can(p, "a", auth.Operator) || !auth.Can(p, "a", auth.Viewer) || auth.Can(p, "b", auth.Viewer) {
		t.Error("default grants more or less than viewer on project a")
	}
}

func TestMapPrincipal(t *testing.T) {
	cfg := Config{
		GroupsClaim: "groups",
		Rules: []Rule{
			{Group: "admins", Role: auth.Admin, Projects: []string{"*"}},
			{Group: "devs", Role: auth.Operator, Projects: []string{"a", "b"}},
			{Group: "ro", Role: auth.Viewer, Projects: []string{"a", "c"}},
		},
	}
	cases := []struct {
		name   string
		claims claims
		role   auth.Role
		proj   []string
		grants map[string]auth.Role
		err    error
	}{
		{"admin everywhere", claims{"preferred_username": "x", "groups": []any{"admins"}}, auth.Admin, []string{"*"}, nil, nil},
		{"highest role per project", claims{"sub": "s", "groups": []any{"devs", "ro"}}, "", nil, map[string]auth.Role{"a": auth.Operator, "b": auth.Operator, "c": auth.Viewer}, nil},
		{"wildcard plus project grant", claims{"sub": "s", "groups": []any{"admins", "ro"}}, auth.Admin, []string{"*"}, map[string]auth.Role{"a": auth.Viewer, "c": auth.Viewer}, nil},
		{"single string claim", claims{"sub": "s", "groups": "ro"}, "", nil, map[string]auth.Role{"a": auth.Viewer, "c": auth.Viewer}, nil},
		{"group names are case sensitive", claims{"sub": "s", "groups": []any{"Admins"}}, "", nil, nil, ErrNoAccess},
		{"missing claim", claims{"sub": "s"}, "", nil, nil, ErrNoAccess},
		{"non-string group entries ignored", claims{"sub": "s", "groups": []any{1, nil, "ro"}}, "", nil, map[string]auth.Role{"a": auth.Viewer, "c": auth.Viewer}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, err := cfg.mapPrincipal(tc.claims)
			if err != tc.err {
				t.Fatalf("err %v, want %v", err, tc.err)
			}
			if err != nil {
				return
			}
			if p.Role != tc.role || !reflect.DeepEqual(p.Projects, tc.proj) || !reflect.DeepEqual(p.Grants, tc.grants) {
				t.Errorf("got role=%q projects=%v grants=%v", p.Role, p.Projects, p.Grants)
			}
			if !strings.HasPrefix(p.Name, "sso:") {
				t.Errorf("name %q lacks the sso: prefix", p.Name)
			}
		})
	}
	// Custom claim name.
	c2 := Config{GroupsClaim: "roles", Rules: cfg.Rules}
	if p, err := c2.mapPrincipal(claims{"sub": "s", "roles": []any{"admins"}}); err != nil || p.Role != auth.Admin {
		t.Errorf("custom claim: %+v %v", p, err)
	}
	// Default role is viewer unless set.
	c3 := Config{GroupsClaim: "groups", DefaultProjects: []string{"a"}}
	if p, _ := c3.mapPrincipal(claims{"sub": "s"}); p.Grants["a"] != auth.Viewer {
		t.Errorf("default role: %+v", p)
	}
	c3.DefaultRole = auth.Operator
	if p, _ := c3.mapPrincipal(claims{"sub": "s"}); p.Grants["a"] != auth.Operator {
		t.Errorf("configured default role: %+v", p)
	}
}

func TestVerifySignatureRejectsWeakAlgorithms(t *testing.T) {
	for _, alg := range []string{"none", "HS256", "RS512", ""} {
		if err := verifySignature(jwtHeader{Alg: alg}, nil, []byte("x"), []byte("y")); err == nil {
			t.Errorf("alg %q accepted", alg)
		}
	}
}

func TestParseJWKSSkipsWeakKeys(t *testing.T) {
	// 1024-bit modulus (128 bytes) must be ignored.
	weak := `{"keys":[{"kty":"RSA","kid":"w","n":"` + strings.Repeat("A", 171) + `","e":"AQAB"}]}`
	if _, err := parseJWKS([]byte(weak)); err == nil {
		t.Error("1024-bit RSA key accepted")
	}
	if _, err := parseJWKS([]byte(`{"keys":[]}`)); err == nil {
		t.Error("empty key set accepted")
	}
}

func TestSafeReturn(t *testing.T) {
	for in, want := range map[string]string{
		"": "/", "/": "/", "/machines": "/machines", "/a?b=c": "/a?b=c",
		"//evil.test": "/", "https://evil.test": "/", "/\\evil.test": "/", "evil": "/",
		"/ok\r\nSet-Cookie: x=1": "/", "/" + strings.Repeat("a", 600): "/",
	} {
		if got := safeReturn(in); got != want {
			t.Errorf("safeReturn(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestValidate(t *testing.T) {
	ok := Config{
		Issuer: "https://idp.example.test/realms/z", ClientID: "kryton", RedirectURL: "https://k.example.test" + CallbackPath,
		Scopes: []string{"openid"}, SessionKey: []byte(testKey), DefaultProjects: []string{"a"},
	}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (Config{}).Validate(); err != nil {
		t.Errorf("disabled config must be valid: %v", err)
	}
	cases := map[string]func(c *Config){
		"client id":           func(c *Config) { c.ClientID = "" },
		"http issuer":         func(c *Config) { c.Issuer = "http://idp.example.test" },
		"http redirect":       func(c *Config) { c.RedirectURL = "http://k.example.test" + CallbackPath },
		"wrong redirect path": func(c *Config) { c.RedirectURL = "https://k.example.test/callback" },
		"redirect query":      func(c *Config) { c.RedirectURL += "?x=1" },
		"relative redirect":   func(c *Config) { c.RedirectURL = CallbackPath },
		"short key":           func(c *Config) { c.SessionKey = []byte("short") },
		"bad default role":    func(c *Config) { c.DefaultRole = "root" },
		"nobody can sign in":  func(c *Config) { c.DefaultProjects = nil },
		"no openid scope":     func(c *Config) { c.Scopes = []string{"profile"} },
		"rule bad role":       func(c *Config) { c.Rules = []Rule{{Group: "g", Role: "root", Projects: []string{"a"}}} },
		"rule no group":       func(c *Config) { c.Rules = []Rule{{Role: auth.Admin, Projects: []string{"a"}}} },
		"rule no projects":    func(c *Config) { c.Rules = []Rule{{Group: "g", Role: auth.Admin}} },
	}
	for name, mut := range cases {
		c := ok
		mut(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// http is fine on loopback and, explicitly, when insecure is allowed.
	c := ok
	c.Issuer, c.RedirectURL = "http://127.0.0.1:9000", "http://localhost:8080"+CallbackPath
	if err := c.Validate(); err != nil {
		t.Errorf("loopback http: %v", err)
	}
	c.Issuer, c.AllowInsecure = "http://idp.lab.test", true
	if err := c.Validate(); err != nil {
		t.Errorf("allow insecure: %v", err)
	}
}

func TestKeyRotationRefetchesJWKS(t *testing.T) {
	e := newEnv(t, nil)
	if got := ssoError(t, e.signIn("/")); got != "<signed in>" {
		t.Fatal(got)
	}
	before := e.idp.JWKSFetches
	// Cached: a second sign-in does not refetch.
	e.signIn("/")
	if e.idp.JWKSFetches != before {
		t.Errorf("jwks fetched again within TTL (%d -> %d)", before, e.idp.JWKSFetches)
	}
	if e.idp.Discoveries != 1 {
		t.Errorf("discovery fetched %d times", e.idp.Discoveries)
	}
	e.now = e.now.Add(2 * time.Hour) // past both TTLs
	e.signIn("/")
	if e.idp.JWKSFetches == before || e.idp.Discoveries != 2 {
		t.Errorf("stale caches not refreshed: jwks=%d discovery=%d", e.idp.JWKSFetches, e.idp.Discoveries)
	}
}

func TestRunFakeIdPForE2E(t *testing.T) {
	// Not a test: with KRYTON_FAKE_IDP_ADDR set it serves the fake IdP until
	// killed, so a real krytond can be driven by hand (see docs/SSO.md).
	addr := os.Getenv("KRYTON_FAKE_IDP_ADDR")
	if addr == "" {
		t.Skip("set KRYTON_FAKE_IDP_ADDR to run the fake IdP")
	}
	idp := oidctest.NewAt(addr, os.Getenv("KRYTON_FAKE_IDP_CLIENT_ID"), os.Getenv("KRYTON_FAKE_IDP_CLIENT_SECRET"), os.Getenv("KRYTON_FAKE_IDP_REDIRECT_URI"))
	groups := []any{}
	for _, g := range strings.Split(os.Getenv("KRYTON_FAKE_IDP_GROUPS"), ",") {
		if g != "" {
			groups = append(groups, g)
		}
	}
	idp.With(map[string]any{"groups": groups})
	var buf bytes.Buffer
	buf.WriteString("fake IdP listening on " + idp.Issuer + "\n")
	_, _ = os.Stderr.Write(buf.Bytes())
	select {}
}
