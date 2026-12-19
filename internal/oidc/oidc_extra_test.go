// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package oidc

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/zyvorai/kryton/internal/auth"
	"github.com/zyvorai/kryton/internal/oidc/oidctest"
)

type recorder struct {
	mu sync.Mutex
	ev []Event
}

func (r *recorder) add(e Event) { r.mu.Lock(); r.ev = append(r.ev, e); r.mu.Unlock() }
func (r *recorder) kinds() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var k []string
	for _, e := range r.ev {
		k = append(k, e.Kind+":"+e.Detail)
	}
	return strings.Join(k, ",")
}

func TestGroupsFromUserinfoWhenMissingFromIDToken(t *testing.T) {
	e := newEnv(t, nil)
	e.idp.Set(func(p *oidctest.Provider) { p.GroupsInUserinfo = true })
	if resp := e.signIn("/"); !strings.HasPrefix(location(t, resp).String(), "/") || location(t, resp).Query().Get("sso_error") != "" {
		t.Fatalf("sign-in with userinfo groups failed: %s", resp.Header.Get("Location"))
	}
	r, _ := http.NewRequest("GET", e.srv.URL+"/x", nil)
	for _, c := range e.client.Jar.Cookies(mustURL(e.srv.URL)) {
		r.AddCookie(c)
	}
	p, ok, err := e.h.Resolve(r)
	if err != nil || !ok || p.Role != auth.Admin || p.Method != "sso" || p.ExpiresAt == "" {
		t.Fatalf("principal %+v ok=%v err=%v", p, ok, err)
	}
}

func TestUserinfoIgnoredWhenSubjectDiffersOrMissing(t *testing.T) {
	for name, set := range map[string]func(p *oidctest.Provider){
		"subject mismatch": func(p *oidctest.Provider) { p.GroupsInUserinfo, p.UserinfoSub = true, "someone-else" },
		"no endpoint":      func(p *oidctest.Provider) { p.GroupsInUserinfo, p.NoUserinfo = true, true },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, func(c *Config) { c.DefaultProjects = nil })
			e.idp.Set(set)
			if got := location(t, e.signIn("/")).Query().Get("sso_error"); got != "no_access" {
				t.Fatalf("sso_error = %q, want no_access", got)
			}
		})
	}
}

func TestUserinfoNotCalledWhenIDTokenHasGroups(t *testing.T) {
	e := newEnv(t, nil)
	e.idp.Set(func(p *oidctest.Provider) { p.UserinfoSub = "would-mismatch" })
	if got := location(t, e.signIn("/")).Query().Get("sso_error"); got != "" {
		t.Fatalf("groups in the ID token must suffice, got %q", got)
	}
}

func TestIdPLogoutRedirect(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.IdPLogout = true })
	e.idp.Set(func(p *oidctest.Provider) { p.EndSession = true })
	e.signIn("/")
	resp := e.post(LogoutPath)
	if resp.status != http.StatusOK {
		t.Fatalf("logout = %d", resp.status)
	}
	var out LogoutResult
	if err := json.Unmarshal([]byte(resp.body), &out); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(out.RedirectURL)
	if !strings.HasPrefix(out.RedirectURL, e.idp.Issuer+"/logout?") || u.Query().Get("client_id") != "kryton" ||
		u.Query().Get("post_logout_redirect_uri") != "http://"+e.srv.Listener.Addr().String()+"/" {
		t.Fatalf("redirect %s", out.RedirectURL)
	}
	if strings.Contains(out.RedirectURL, "s3cret") {
		t.Fatal("client secret leaked into the logout URL")
	}
	// The session is gone either way, and a second logout has nothing to redirect to.
	if again := e.post(LogoutPath); again.status != http.StatusNoContent {
		t.Fatalf("second logout = %d", again.status)
	}
}

func TestLogoutStaysLocalUnlessEnabledAndAdvertised(t *testing.T) {
	e := newEnv(t, nil) // IdPLogout off
	e.idp.Set(func(p *oidctest.Provider) { p.EndSession = true })
	e.signIn("/")
	if r := e.post(LogoutPath); r.status != http.StatusNoContent {
		t.Fatalf("logout with the option off = %d", r.status)
	}
	e2 := newEnv(t, func(c *Config) { c.IdPLogout = true }) // IdP has no end_session_endpoint
	e2.signIn("/")
	if r := e2.post(LogoutPath); r.status != http.StatusNoContent {
		t.Fatalf("logout without end_session_endpoint = %d", r.status)
	}
}

func TestSignInEventsReachTheObserver(t *testing.T) {
	var rec recorder
	e := newEnv(t, func(c *Config) { c.ClientIPHeader = "" })
	e.h.SetObserver(rec.add)
	e.signIn("/")
	e.post(LogoutPath)
	e.idp.Set(func(p *oidctest.Provider) { p.Deny = true })
	e.signIn("/")
	if got := rec.kinds(); got != "login:,logout:,login_failed:denied" {
		t.Fatalf("events %s", got)
	}
	if rec.ev[0].User != "sso:alice" || rec.ev[0].Role != auth.Admin || rec.ev[0].Remote != "127.0.0.1" {
		t.Errorf("login event %+v", rec.ev[0])
	}
}

func TestSessionInfoCarriesLoginExtras(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.SSOOnly, c.LoginNotice = true, "Authorised use only." })
	r := e.getBody(SessionPath)
	var info SessionInfo
	if err := json.Unmarshal([]byte(r), &info); err != nil || !info.SSOOnly || info.Notice != "Authorised use only." || info.Authenticated {
		t.Fatalf("%s (%v)", r, err)
	}
}

type postResult struct {
	status int
	body   string
}

func (e *env) post(path string) postResult {
	e.t.Helper()
	resp, err := e.client.Post(e.srv.URL+path, "application/json", strings.NewReader("{}"))
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return postResult{resp.StatusCode, string(b)}
}

func (e *env) getBody(path string) string {
	e.t.Helper()
	resp, err := e.client.Get(e.srv.URL + path)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func mustURL(s string) *url.URL { u, _ := url.Parse(s); return u }

// sessionCookie returns the sealed session cookie the browser holds.
func (e *env) sessionCookie() *http.Cookie {
	e.t.Helper()
	u, _ := url.Parse(e.srv.URL)
	for _, c := range e.client.Jar.Cookies(u) {
		if c.Name == e.h.sessName {
			return c
		}
	}
	e.t.Fatal("no session cookie")
	return nil
}

func (e *env) logoutURL() *url.URL {
	e.t.Helper()
	resp := e.post(LogoutPath)
	if resp.status != http.StatusOK {
		e.t.Fatalf("logout = %d", resp.status)
	}
	var out LogoutResult
	if err := json.Unmarshal([]byte(resp.body), &out); err != nil {
		e.t.Fatal(err)
	}
	u, err := url.Parse(out.RedirectURL)
	if err != nil {
		e.t.Fatal(err)
	}
	return u
}

// haven-shaped ID token claims (an ES256 token from Haven carries about these).
func havenClaims() map[string]any {
	return map[string]any{
		"sub": "3f2b8c1e-5d4a-4e7b-9a60-1c2d3e4f5a6b", "azp": "kryton", "sid": "9b1d6f20-77aa-4c3e-8d55-0e6a2f1b3c4d",
		"auth_time": 1797000000, "acr": "1", "amr": []any{"pwd"}, "preferred_username": "alice", "name": "Alice Example",
		"email": "alice@example.test", "email_verified": true, "at_hash": "x7Qm3vK9pLw2Zr8Tn4Yc1A",
		"groups": []any{"kryton-admins", "kryton-operators", "platform-team"},
	}
}

func TestIdPLogoutSendsIDTokenHint(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.IdPLogout = true })
	e.idp.Set(func(p *oidctest.Provider) { p.EndSession, p.ES256 = true, true })
	e.idp.With(havenClaims())
	e.signIn("/")
	sealed := e.sessionCookie().Value
	// Measured with an ES256 token of Haven's shape: the cookie stays far under the 4 KB browser limit.
	t.Logf("sealed session cookie with ES256 ID token: %d bytes", len(sealed))
	if len(sealed) > 2500 {
		t.Fatalf("session cookie is %d bytes; a normal ES256 session should be well under the %d cap", len(sealed), maxSessionCookieValue)
	}
	q := e.logoutURL().Query()
	hint := q.Get("id_token_hint")
	if strings.Count(hint, ".") != 2 {
		t.Fatalf("id_token_hint is not a JWT: %q", hint)
	}
	_, cl, _, _, err := splitJWT(hint)
	if err != nil || cl.str("sub") != "3f2b8c1e-5d4a-4e7b-9a60-1c2d3e4f5a6b" {
		t.Fatalf("hint does not carry the user's ID token: %v %v", cl, err)
	}
	if q.Get("client_id") != "kryton" || q.Get("logout_hint") != "" {
		t.Fatalf("query %v", q)
	}
}

func TestIdPLogoutFallsBackWhenTheTokenDoesNotFit(t *testing.T) {
	groups := make([]any, 0, 200)
	groups = append(groups, "kryton-admins")
	for i := 0; i < 200; i++ {
		groups = append(groups, fmt.Sprintf("a-rather-long-group-name-%03d", i))
	}
	e := newEnv(t, func(c *Config) { c.IdPLogout = true })
	e.idp.Set(func(p *oidctest.Provider) { p.EndSession, p.ES256 = true, true })
	e.idp.With(map[string]any{"groups": groups})
	if got := location(t, e.signIn("/")).Query().Get("sso_error"); got != "" {
		t.Fatalf("a large token must not break sign-in: %q", got)
	}
	if n := len(e.sessionCookie().Value); n > maxSessionCookieValue {
		t.Fatalf("session cookie is %d bytes, over the %d cap", n, maxSessionCookieValue)
	}
	if r := e.get2("/api/v1/auth/sso/session"); r.StatusCode != http.StatusOK {
		t.Fatalf("session = %d", r.StatusCode)
	}
	q := e.logoutURL().Query()
	if q.Get("id_token_hint") != "" {
		t.Fatal("an oversized token must not be sent")
	}
	if q.Get("client_id") != "kryton" || q.Get("logout_hint") != "sso:alice" {
		t.Fatalf("fallback query %v", q)
	}
}

func TestIDTokenIsOnlyKeptForIdPLogout(t *testing.T) {
	e := newEnv(t, nil) // IdPLogout off: nothing new in the cookie
	e.signIn("/")
	var sd sessionData
	if err := e.h.sessions.open(e.sessionCookie().Value, &sd); err != nil {
		t.Fatal(err)
	}
	if sd.IDToken != "" {
		t.Fatal("the ID token must not be stored unless IdP logout is enabled")
	}
	e2 := newEnv(t, func(c *Config) { c.IdPLogout = true })
	e2.signIn("/")
	if err := e2.h.sessions.open(e2.sessionCookie().Value, &sd); err != nil || sd.IDToken == "" {
		t.Fatalf("IdP logout should keep the token: %v", err)
	}
}
