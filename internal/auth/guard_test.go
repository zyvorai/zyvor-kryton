// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package auth

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func guardAuth(t *testing.T, g *Guard, header string) (*Authenticator, *[]Event) {
	t.Helper()
	f := filepath.Join(t.TempDir(), "keys.json")
	if err := os.WriteFile(f, []byte(`{"keys":[{"name":"ci","sha256":"`+HashToken("good-key")+`","role":"viewer","projects":["p"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := New(Config{Mode: "apikey", APIKeysFile: f})
	if err != nil {
		t.Fatal(err)
	}
	var evs []Event
	a.SetGuard(g, header)
	a.SetObserver(func(e Event) { evs = append(evs, e) })
	return a, &evs
}

func call(a *Authenticator, key, remote string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = remote
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	w := httptest.NewRecorder()
	a.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })).ServeHTTP(w, r)
	return w
}

func TestGuardLocksOutAfterDistinctWrongKeys(t *testing.T) {
	now := time.Unix(1000, 0)
	g := NewGuard(GuardConfig{MaxFailures: 3, Window: time.Minute, Lockout: 2 * time.Minute, Now: func() time.Time { return now }})
	a, evs := guardAuth(t, g, "")
	// The same stale key sent again and again is one failure, not many.
	for i := 0; i < 20; i++ {
		if w := call(a, "stale", "10.0.0.1:5000"); w.Code != 401 {
			t.Fatalf("stale key #%d = %d", i, w.Code)
		}
	}
	if w := call(a, "good-key", "10.0.0.1:5000"); w.Code != 200 {
		t.Fatalf("good key after repeated stale key = %d", w.Code)
	}
	call(a, "guess-1", "10.0.0.1:5000")
	if w := call(a, "guess-2", "10.0.0.1:5000"); w.Code != 401 {
		t.Fatalf("third distinct failure = %d, want 401 (the one that locks)", w.Code)
	}
	w := call(a, "good-key", "10.0.0.1:5000")
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("locked client with a valid key = %d retry=%q", w.Code, w.Header().Get("Retry-After"))
	}
	if secs, _ := strconv.Atoi(w.Header().Get("Retry-After")); secs < 100 || secs > 121 {
		t.Errorf("Retry-After %d", secs)
	}
	// Other addresses and session-cookie requests (no bearer) are untouched.
	if w := call(a, "good-key", "10.0.0.2:5000"); w.Code != 200 {
		t.Errorf("other address = %d", w.Code)
	}
	if w := call(a, "", "10.0.0.1:5000"); w.Code != 401 {
		t.Errorf("no key from locked address = %d, want 401 not 429", w.Code)
	}
	// The lock ends.
	now = now.Add(2*time.Minute + time.Second)
	if w := call(a, "good-key", "10.0.0.1:5000"); w.Code != 200 {
		t.Errorf("after lockout = %d", w.Code)
	}
	var rejected, lockouts int
	for _, e := range *evs {
		switch e.Kind {
		case EventKeyRejected:
			rejected++
		case EventKeyLockout:
			lockouts++
		}
		if e.Remote == "" || e.Detail == "" {
			t.Errorf("event %+v lacks remote/detail", e)
		}
	}
	if lockouts != 1 || rejected < 3 {
		t.Errorf("events: %d rejected, %d lockouts", rejected, lockouts)
	}
}

func TestGuardWindowResets(t *testing.T) {
	now := time.Unix(1000, 0)
	g := NewGuard(GuardConfig{MaxFailures: 2, Window: time.Minute, Lockout: time.Minute, Now: func() time.Time { return now }})
	if g.Fail("c", "a") {
		t.Fatal("locked on first failure")
	}
	now = now.Add(2 * time.Minute)
	if g.Fail("c", "b") {
		t.Fatal("failure outside the window still counted")
	}
	if !g.Fail("c", "c") {
		t.Fatal("two distinct failures inside the window should lock")
	}
}

func TestGuardDisabledAndNilSafe(t *testing.T) {
	if NewGuard(GuardConfig{MaxFailures: 0}) != nil {
		t.Fatal("guard should be nil when disabled")
	}
	a, _ := guardAuth(t, nil, "")
	for i := 0; i < 50; i++ {
		if w := call(a, "wrong-"+strconv.Itoa(i), "10.0.0.1:1"); w.Code != 401 {
			t.Fatalf("disabled guard changed the answer: %d", w.Code)
		}
	}
}

func TestClientIPHeader(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "192.0.2.9:4000"
	if got := ClientIP(r, ""); got != "192.0.2.9" {
		t.Errorf("peer = %q", got)
	}
	r.Header.Set("X-Forwarded-For", "203.0.113.50, 198.51.100.7")
	if got := ClientIP(r, ""); got != "192.0.2.9" {
		t.Errorf("header must be ignored unless configured, got %q", got)
	}
	if got := ClientIP(r, "X-Forwarded-For"); got != "198.51.100.7" {
		t.Errorf("right-most entry expected, got %q", got)
	}
	r.Header.Set("X-Forwarded-For", "not-an-ip")
	if got := ClientIP(r, "X-Forwarded-For"); got != "192.0.2.9" {
		t.Errorf("garbage header should fall back to the peer, got %q", got)
	}
}

func TestPrincipalMethod(t *testing.T) {
	a, _ := guardAuth(t, nil, "")
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Authorization", "Bearer good-key")
	p, err := a.Authenticate(r)
	if err != nil || p.Method != "apikey" || p.ExpiresAt != "" {
		t.Fatalf("%+v %v", p, err)
	}
}
