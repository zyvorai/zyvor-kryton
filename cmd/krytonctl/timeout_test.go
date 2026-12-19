// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestParseTimeout(t *testing.T) {
	for in, want := range map[string]time.Duration{"": 0, "90": 90 * time.Second, "30m": 30 * time.Minute, "1h30m": 90 * time.Minute, " 5s ": 5 * time.Second} {
		got, err := parseTimeout(in)
		if err != nil || got != want {
			t.Errorf("parseTimeout(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"-1", "0", "abc", "5x", "-3s"} {
		if _, err := parseTimeout(bad); err == nil {
			t.Errorf("parseTimeout(%q) should fail", bad)
		}
	}
}

func TestDefaultTimeouts(t *testing.T) {
	for _, cmd := range []string{"create", "start", "stop", "restart", "delete", "bulk", "snapshot"} {
		if defaultTimeout(cmd) != longTimeout {
			t.Errorf("%s should wait long by default", cmd)
		}
	}
	for _, cmd := range []string{"get", "list", "doctor", "images", "ready", "jobs"} {
		if defaultTimeout(cmd) != readTimeout {
			t.Errorf("%s should be a short read by default", cmd)
		}
	}
	c := client{}
	if c.effective() != readTimeout {
		t.Fatalf("zero client = %v", c.effective())
	}
	c.withTimeout("", longTimeout)
	if c.effective() != longTimeout {
		t.Fatalf("default = %v", c.effective())
	}
	c.timeout = 7 * time.Second // env value
	if c.effective() != 7*time.Second {
		t.Fatalf("env override = %v", c.effective())
	}
	c.withTimeout("2m", longTimeout) // flag wins
	if c.effective() != 2*time.Minute {
		t.Fatalf("flag override = %v", c.effective())
	}
}

func TestTimeoutMessageSaysServerMayStillBeWorking(t *testing.T) {
	m := timeoutMessage("POST", "/api/v1/machines/abc123/stop?project=default", 30*time.Second)
	for _, want := range []string{"30s", "may still be working", "krytonctl get abc123", "--timeout", "KRYTON_TIMEOUT"} {
		if !strings.Contains(m, want) {
			t.Errorf("message lacks %q:\n%s", want, m)
		}
	}
	if m := timeoutMessage("POST", "/api/v1/machines", time.Minute); !strings.Contains(m, "krytonctl list") {
		t.Errorf("create timeout should point at list:\n%s", m)
	}
}

func TestJobExitStatus(t *testing.T) {
	i := func(n int) *int { return &n }
	cases := []struct {
		state string
		code  *int
		want  int
	}{
		{"succeeded", i(0), 0},
		{"failed", i(7), 7},
		{"failed", i(1), 1},
		{"failed", i(125), 125},
		{"failed", i(126), exitJobOutOfRange},
		{"failed", i(3010), exitJobOutOfRange},
		{"failed", i(-1073741819), exitJobOutOfRange},
		{"failed", nil, 1},
		{"timed_out", nil, 124},
		{"canceled", nil, 130},
	}
	for _, c := range cases {
		if got := jobExitStatus(c.state, c.code); got != c.want {
			t.Errorf("%s/%v: got %d want %d", c.state, c.code, got, c.want)
		}
	}
}

func TestLastLines(t *testing.T) {
	if got := lastLines("a\nb\nc\nd\n", 2); got != "c\nd" {
		t.Fatalf("got %q", got)
	}
	if got := lastLines("only\r\n", 5); got != "only" {
		t.Fatalf("got %q", got)
	}
}

// A call slower than the old fixed 30s limit style must work when the
// command's limit allows it, and the shared client has no global timeout.
func TestDoHasNoGlobalClientTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(150 * time.Millisecond)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	c := client{base: srv.URL, http: &http.Client{}, timeout: 5 * time.Second}
	c.do("GET", "/x", nil) // would os.Exit on a timeout
	if c.http.Timeout != 0 {
		t.Fatal("client must not carry a global timeout")
	}
}

// TestDoTimeoutExits124 re-runs the test binary to observe os.Exit.
func TestDoTimeoutExits124(t *testing.T) {
	if os.Getenv("KRYTONCTL_TIMEOUT_CHILD") == "1" {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		}))
		defer srv.Close()
		c := client{base: srv.URL, http: &http.Client{}, timeout: 200 * time.Millisecond}
		c.do("POST", "/api/v1/machines/m1/stop?project=default", nil)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestDoTimeoutExits124$")
	cmd.Env = append(os.Environ(), "KRYTONCTL_TIMEOUT_CHILD=1")
	out, err := cmd.CombinedOutput()
	ee, ok := err.(*exec.ExitError)
	if !ok || ee.ExitCode() != exitTimeout {
		t.Fatalf("want exit %d, got %v\n%s", exitTimeout, err, out)
	}
	if !strings.Contains(string(out), "may still be working") || !strings.Contains(string(out), "krytonctl get m1") {
		t.Fatalf("message missing:\n%s", out)
	}
}
