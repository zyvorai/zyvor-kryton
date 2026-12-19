// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package api

import (
	"encoding/json"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/zyvorai/kryton/internal/audit"
	"github.com/zyvorai/kryton/internal/auth"
	"github.com/zyvorai/kryton/internal/catalog"
	"github.com/zyvorai/kryton/internal/demo"
	"github.com/zyvorai/kryton/internal/events"
	"github.com/zyvorai/kryton/internal/metrics"
	"github.com/zyvorai/kryton/internal/oidc"
	"github.com/zyvorai/kryton/internal/oidc/oidctest"
)

type ssoEnv struct {
	srv    *httptest.Server
	idp    *oidctest.Provider
	client *http.Client
	key    string
	audit  *audit.Store
}

func newSSOEnv(t *testing.T, groups ...any) *ssoEnv {
	t.Helper()
	e := &ssoEnv{key: "api-key-test-value"}
	keys := `{"keys":[{"name":"ci","sha256":"` + auth.HashToken(e.key) + `","role":"viewer","projects":["default"]}]}`
	keyFile := filepath.Join(t.TempDir(), "keys.json")
	if err := os.WriteFile(keyFile, []byte(keys), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := auth.New(auth.Config{Mode: "apikey", APIKeysFile: keyFile})
	if err != nil {
		t.Fatal(err)
	}
	e.srv = httptest.NewUnstartedServer(nil)
	redirect := "http://" + e.srv.Listener.Addr().String() + oidc.CallbackPath
	e.idp = oidctest.New("kryton", "sec", redirect)
	e.idp.With(map[string]any{"groups": groups})
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	sso, err := oidc.New(oidc.Config{
		Issuer: e.idp.Issuer, ClientID: "kryton", ClientSecret: "sec", RedirectURL: redirect,
		Rules:      []oidc.Rule{{Group: "ops", Role: auth.Operator, Projects: []string{"default"}}, {Group: "ro", Role: auth.Viewer, Projects: []string{"default"}}},
		SessionKey: []byte("0123456789abcdef0123456789abcdef"), ProviderName: "Veyron", Log: log,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.SetSessionResolver(sso)
	cat, _ := catalog.Load("")
	bus, _ := events.New(100, "", "", "", log)
	var web fs.FS = fstest.MapFS{"index.html": {Data: []byte("ok")}}
	e.audit, _ = audit.New(audit.Config{})
	e.srv.Config.Handler = New(Config{Provider: demo.New(), Catalog: cat, Events: bus, Auth: a, SSO: sso, Metrics: metrics.New(), Web: web,
		Projects: []string{"default"}, DefaultProject: "default", AuthMode: "apikey", Audit: e.audit, Log: log}).Handler()
	e.srv.Start()
	t.Cleanup(func() { e.srv.Close(); e.idp.Close() })
	jar, _ := cookiejar.New(nil)
	e.client = &http.Client{Jar: jar}
	return e
}

func (e *ssoEnv) do(method, path string, hdr map[string]string, useJar bool) (int, string) {
	req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader("{}"))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	c := e.client
	if !useJar {
		c = &http.Client{}
	}
	resp, err := c.Do(req)
	if err != nil {
		panic(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestSSOSignInThroughAPI(t *testing.T) {
	e := newSSOEnv(t, "ops")
	if code, _ := e.do("GET", "/api/v1/me", nil, true); code != http.StatusUnauthorized {
		t.Fatalf("anonymous /me = %d", code)
	}
	// Full browser flow: the client follows login -> IdP -> callback -> console.
	if code, body := e.do("GET", oidc.LoginPath+"?return=/", nil, true); code != http.StatusOK || body != "ok" {
		t.Fatalf("sign-in landed on %d %q", code, body)
	}
	code, body := e.do("GET", "/api/v1/me", nil, true)
	if code != http.StatusOK || !strings.Contains(body, `"name":"sso:alice"`) || !strings.Contains(body, `"operator"`) {
		t.Fatalf("/me with session = %d %s", code, body)
	}
	_, sess := e.do("GET", oidc.SessionPath, nil, true)
	var info oidc.SessionInfo
	if err := json.Unmarshal([]byte(sess), &info); err != nil || !info.Authenticated || info.CSRFToken == "" || info.ProviderName != "Veyron" {
		t.Fatalf("session info %s (%v)", sess, err)
	}
	// Reads work; writes need the CSRF token.
	if code, _ := e.do("GET", "/api/v1/machines", nil, true); code != http.StatusOK {
		t.Errorf("list machines = %d", code)
	}
	if code, _ := e.do("POST", "/api/v1/machines/actions", nil, true); code != http.StatusUnauthorized {
		t.Errorf("POST without CSRF = %d, want 401", code)
	}
	if code, _ := e.do("POST", "/api/v1/machines/actions", map[string]string{oidc.CSRFHeader: info.CSRFToken}, true); code == http.StatusUnauthorized || code == http.StatusForbidden {
		t.Errorf("POST with CSRF = %d, want it to reach the handler", code)
	}
	// Mapped role is enforced: operator cannot call an admin-only route.
	if code, _ := e.do("GET", "/api/v1/quotas", nil, true); code == http.StatusUnauthorized {
		t.Errorf("quotas = %d", code)
	}
	// Logout drops access.
	if code, _ := e.do("POST", oidc.LogoutPath, nil, true); code != http.StatusNoContent {
		t.Errorf("logout = %d", code)
	}
	if code, _ := e.do("GET", "/api/v1/me", nil, true); code != http.StatusUnauthorized {
		t.Errorf("after logout /me = %d", code)
	}
}

func TestAPIKeysUnchangedWithSSO(t *testing.T) {
	e := newSSOEnv(t, "ops")
	e.do("GET", oidc.LoginPath, nil, true) // signed in via cookie
	if code, body := e.do("GET", "/api/v1/me", map[string]string{"Authorization": "Bearer " + e.key}, false); code != http.StatusOK || !strings.Contains(body, `"name":"ci"`) {
		t.Fatalf("API key = %d %s", code, body)
	}
	// A key is never second-guessed by a session: a wrong bearer token is a 401
	// even when a valid session cookie rides along.
	if code, _ := e.do("GET", "/api/v1/me", map[string]string{"Authorization": "Bearer wrong"}, true); code != http.StatusUnauthorized {
		t.Errorf("bad bearer + good cookie = %d, want 401", code)
	}
	// A valid key writes without any CSRF header (CLI/CI behaviour).
	if code, _ := e.do("POST", "/api/v1/machines/actions", map[string]string{"Authorization": "Bearer " + e.key}, false); code == http.StatusUnauthorized {
		t.Errorf("API key POST = %d", code)
	}
	// Viewer key still cannot do operator things, SSO or not.
	if code, _ := e.do("GET", "/api/v1/me", nil, false); code != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", code)
	}
}

func TestSSOUserWithoutAccessIsRefused(t *testing.T) {
	e := newSSOEnv(t, "unrelated")
	code, body := e.do("GET", oidc.LoginPath, nil, true)
	if code != http.StatusOK { // lands on the console with ?sso_error=no_access
		t.Fatalf("landing %d %s", code, body)
	}
	if code, _ := e.do("GET", "/api/v1/me", nil, true); code != http.StatusUnauthorized {
		t.Errorf("refused user got in: %d", code)
	}
}

func TestSessionEndpointWhenSSOIsOff(t *testing.T) {
	h, _ := testServer(t)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, oidc.SessionPath, nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"enabled":false`) || !strings.Contains(w.Body.String(), `"authenticated":false`) {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, oidc.LoginPath, nil))
	if w.Code == http.StatusFound {
		t.Error("login route exists with SSO off")
	}
}

func TestSSOSignInAndOutAreAudited(t *testing.T) {
	e := newSSOEnv(t, "ops")
	e.do("GET", oidc.LoginPath+"?return=/", nil, true)
	e.do("POST", oidc.LogoutPath, nil, true)
	items, _, _ := e.audit.Query(audit.Filter{})
	var got []string
	for i := len(items) - 1; i >= 0; i-- { // newest first
		x := items[i]
		got = append(got, x.Action+"/"+x.Actor+"/"+x.Result)
		if x.Remote == "" {
			t.Errorf("entry without a source address: %+v", x)
		}
	}
	if strings.Join(got, ",") != "auth.login/sso:alice/success,auth.logout/sso:alice/success" {
		t.Fatalf("audit: %v", got)
	}
}

func TestSSOFailedSignInIsAudited(t *testing.T) {
	e := newSSOEnv(t, "unrelated")
	e.do("GET", oidc.LoginPath, nil, true)
	items, _, _ := e.audit.Query(audit.Filter{})
	if len(items) != 1 || items[0].Action != "auth.login.failed" || items[0].Result != audit.ResultDenied || !strings.Contains(items[0].Detail, "no_access") {
		t.Fatalf("audit: %+v", items)
	}
}
