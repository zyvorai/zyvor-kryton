// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// readTimeout bounds quick calls (get, list, doctor, ...).
	readTimeout = 30 * time.Second
	// longTimeout bounds operations the server may legitimately run for
	// minutes: the first create pulls the Windows container image, a graceful
	// stop waits for Windows to shut down, a restart does both plus boot.
	longTimeout = 30 * time.Minute
	// exitTimeout is the exit status when krytonctl gave up waiting (the same
	// value timeout(1) uses). The server side may still be working.
	exitTimeout = 124
)

// parseTimeout accepts a Go duration ("90s", "30m", "1h") or a bare number
// of seconds ("90").
func parseTimeout(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	if n, err := strconv.Atoi(s); err == nil {
		if n <= 0 {
			return 0, fmt.Errorf("invalid timeout %q: must be positive", s)
		}
		return time.Duration(n) * time.Second, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid timeout %q (use seconds like 90 or a duration like 30m)", s)
	}
	return d, nil
}

// envTimeout reads KRYTON_TIMEOUT; an invalid value is a usage error.
func envTimeout() time.Duration {
	d, err := parseTimeout(os.Getenv("KRYTON_TIMEOUT"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "KRYTON_TIMEOUT:", err)
		os.Exit(2)
	}
	return d
}

// effective is how long one API call may take: an explicit --timeout or
// KRYTON_TIMEOUT wins, otherwise the command's default.
func (c client) effective() time.Duration {
	if c.timeout > 0 {
		return c.timeout
	}
	if c.def > 0 {
		return c.def
	}
	return readTimeout
}

// withTimeout applies the --timeout flag value (empty keeps the env value)
// and the command's default.
func (c *client) withTimeout(flagValue string, def time.Duration) {
	c.def = def
	if flagValue == "" {
		return
	}
	d, err := parseTimeout(flagValue)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	c.timeout = d
}

// longByDefault reports the commands whose server side can run for minutes.
func longByDefault(cmd string) bool {
	switch cmd {
	case "create", "start", "stop", "restart", "delete", "snapshot", "restore", "delete-snapshot":
		return true
	}
	return false
}

var machinePathRE = regexp.MustCompile(`/machines/([^/?]+)`)

// timedOut reports whether err is a client-side deadline.
func timedOut(err error) bool {
	var ne net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout())
}

// timeoutMessage explains a client-side timeout. The request was not
// cancelled on the server: the daemon keeps running the operation, so the
// operator must look at the machine instead of blindly retrying.
func timeoutMessage(method, path string, after time.Duration) string {
	check := "krytonctl list"
	if m := machinePathRE.FindStringSubmatch(path); m != nil {
		check = "krytonctl get " + m[1]
	}
	return fmt.Sprintf("krytonctl: no answer after %s for %s %s.\n"+
		"The server may still be working on it (an interrupted request does not cancel the operation). Check with: %s\n"+
		"To wait longer, pass --timeout (e.g. --timeout 45m) or set KRYTON_TIMEOUT.",
		after.Round(time.Second), method, strings.SplitN(path, "?", 2)[0], check)
}

// working prints "still working" lines on stderr while a long call is in
// flight, so a minutes-long create does not look hung. It returns the stop
// function.
func (c client) working(method, path string) func() {
	if method == "GET" || c.effective() <= readTimeout {
		return func() {}
	}
	verb := strings.ToLower(method)
	if len(path) > 0 {
		parts := strings.Split(strings.SplitN(path, "?", 2)[0], "/")
		if n := len(parts); n > 0 && parts[n-1] != "" && method == "POST" {
			verb = parts[n-1]
		}
	}
	done := make(chan struct{})
	start := time.Now()
	go func() {
		t := time.NewTimer(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				fmt.Fprintf(os.Stderr, "krytonctl: %s: working… %s elapsed (image pulls and Windows shutdown can take minutes)\n", verb, time.Since(start).Round(time.Second))
				t.Reset(30 * time.Second)
			}
		}
	}()
	return func() { close(done) }
}
