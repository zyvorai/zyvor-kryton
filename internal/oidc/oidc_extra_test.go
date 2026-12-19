// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package oidc

import (
	"encoding/json"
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
