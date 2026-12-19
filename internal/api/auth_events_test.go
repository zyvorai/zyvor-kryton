// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package api

import (
	"encoding/json"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/zyvorai/kryton/internal/audit"
	"github.com/zyvorai/kryton/internal/auth"
	"github.com/zyvorai/kryton/internal/catalog"
	"github.com/zyvorai/kryton/internal/demo"
	"github.com/zyvorai/kryton/internal/events"
	"github.com/zyvorai/kryton/internal/metrics"
)

func newGuardedServer(t *testing.T, maxFailures int) (*httptest.Server, *audit.Store) {
	t.Helper()
	keyFile := filepath.Join(t.TempDir(), "keys.json")
	if err := os.WriteFile(keyFile, []byte(`{"keys":[{"name":"root","sha256":"`+auth.HashToken("admin-key")+`","role":"admin","projects":["*"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := auth.New(auth.Config{Mode: "apikey", APIKeysFile: keyFile})
	if err != nil {
		t.Fatal(err)
	}
	a.SetGuard(auth.NewGuard(auth.GuardConfig{MaxFailures: maxFailures, Window: time.Minute, Lockout: time.Minute}), "")
	st, err := audit.New(audit.Config{})
	if err != nil {
		t.Fatal(err)
	}
	cat, _ := catalog.Load("")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	bus, _ := events.New(100, "", "", "", log)
	var web fs.FS = fstest.MapFS{"index.html": {Data: []byte("ok")}}
	srv := httptest.NewServer(New(Config{Provider: demo.New(), Catalog: cat, Events: bus, Auth: a, Metrics: metrics.New(), Web: web,
		Projects: []string{"default"}, DefaultProject: "default", AuthMode: "apikey", Audit: st, LoginNotice: "Authorised use only.", Log: log}).Handler())
	t.Cleanup(srv.Close)
	return srv, st
}

func getWith(t *testing.T, srv *httptest.Server, path, key string) (int, http.Header, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", srv.URL+path, nil)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(b)
}

func TestFailedKeysAreAuditedThenLockedOut(t *testing.T) {
	srv, st := newGuardedServer(t, 3)
	for _, k := range []string{"guess-a", "guess-b", "guess-c"} {
		if code, _, _ := getWith(t, srv, "/api/v1/me", k); code != http.StatusUnauthorized {
			t.Fatalf("%s = %d", k, code)
		}
	}
	code, hdr, body := getWith(t, srv, "/api/v1/me", "admin-key")
	if code != http.StatusTooManyRequests || hdr.Get("Retry-After") == "" || !strings.Contains(body, "TOO_MANY_FAILED_ATTEMPTS") {
		t.Fatalf("locked out client = %d %v %s", code, hdr, body)
	}
	items, _, err := st.Query(audit.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, e := range items {
		counts[e.Action]++
		if e.Actor != "anonymous" || e.Result != audit.ResultDenied || e.Remote != "127.0.0.1" {
			t.Errorf("entry %+v", e)
		}
		for _, secret := range []string{"guess-a", "guess-b", "guess-c", "admin-key"} {
			if strings.Contains(e.Detail, secret) || strings.Contains(e.Path, secret) {
				t.Errorf("audit entry leaks a key: %+v", e)
			}
		}
	}
	if counts[auditKeyRejected] != 3 || counts[auditKeyLockout] != 1 {
		t.Fatalf("audit actions %v", counts)
	}
}

func TestKeyGuardOffByZero(t *testing.T) {
	srv, _ := newGuardedServer(t, 0)
	for i := 0; i < 30; i++ {
		getWith(t, srv, "/api/v1/me", "wrong-"+strings.Repeat("x", i))
	}
	if code, _, _ := getWith(t, srv, "/api/v1/me", "admin-key"); code != http.StatusOK {
		t.Fatalf("valid key = %d with the guard off", code)
	}
}

func TestMeReportsMethodAndSessionStubCarriesNotice(t *testing.T) {
	srv, _ := newGuardedServer(t, 3)
	_, _, body := getWith(t, srv, "/api/v1/me", "admin-key")
	var me map[string]any
	if err := json.Unmarshal([]byte(body), &me); err != nil || me["method"] != "apikey" || me["name"] != "root" {
		t.Fatalf("/me = %s (%v)", body, err)
	}
	if _, ok := me["expiresAt"]; ok {
		t.Error("an API key has no expiry to report")
	}
	_, _, sess := getWith(t, srv, "/api/v1/auth/sso/session", "")
	if !strings.Contains(sess, `"notice":"Authorised use only."`) || !strings.Contains(sess, `"enabled":false`) {
		t.Fatalf("session stub %s", sess)
	}
}
