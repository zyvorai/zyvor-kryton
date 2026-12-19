// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package cloudapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func get(srvURL string) func() (*http.Request, error) {
	return func() (*http.Request, error) { return http.NewRequest(http.MethodGet, srvURL, nil) }
}

func classify(status int, _ []byte) *Error {
	switch {
	case status == 429:
		return &Error{Kind: KindThrottled, Status: status, Code: "Throttled", Message: "slow down"}
	case status >= 500:
		return &Error{Kind: KindServer, Status: status, Message: "server"}
	}
	return &Error{Kind: KindInvalid, Status: status, Message: "bad"}
}

func TestDoRetriesWithGrowingBackoffThenSucceeds(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) <= 3 {
			w.WriteHeader(503)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	var sleeps []time.Duration
	h := &HTTP{Retries: 3, Base: 100 * time.Millisecond, Max: time.Second, Sleep: func(_ context.Context, d time.Duration) error { sleeps = append(sleeps, d); return nil }}
	_, body, err := h.Do(context.Background(), get(srv.URL), classify)
	if err != nil || string(body) != "ok" || len(sleeps) != 3 {
		t.Fatalf("body=%q err=%v sleeps=%v", body, err, sleeps)
	}
	for i, d := range sleeps {
		full := 100 * time.Millisecond << uint(i)
		if d < full/2 || d > full {
			t.Errorf("sleep %d = %v, want within [%v, %v]", i, d, full/2, full)
		}
	}
}

func TestDoDoesNotRetryClientErrors(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { n.Add(1); w.WriteHeader(400) }))
	defer srv.Close()
	h := &HTTP{Sleep: func(context.Context, time.Duration) error { t.Error("must not sleep"); return nil }}
	_, _, err := h.Do(context.Background(), get(srv.URL), classify)
	if !IsKind(err, KindInvalid) || n.Load() != 1 {
		t.Fatalf("err=%v calls=%d", err, n.Load())
	}
}

func TestDoHonoursRetryAfterAndGivesUp(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(429)
	}))
	defer srv.Close()
	var sleeps []time.Duration
	h := &HTTP{Retries: 2, Base: time.Millisecond, Sleep: func(_ context.Context, d time.Duration) error { sleeps = append(sleeps, d); return nil }}
	_, _, err := h.Do(context.Background(), get(srv.URL), classify)
	if !IsKind(err, KindThrottled) || len(sleeps) != 2 || sleeps[0] != 7*time.Second {
		t.Fatalf("err=%v sleeps=%v", err, sleeps)
	}
}

func TestDoRetriesNetworkErrorsAndStopsOnCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close() // connection refused
	calls := 0
	h := &HTTP{Retries: 2, Sleep: func(context.Context, time.Duration) error { calls++; return nil }}
	if _, _, err := h.Do(context.Background(), get(url), classify); err == nil || calls != 2 {
		t.Fatalf("err=%v sleeps=%d", err, calls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := (&HTTP{}).Do(ctx, get(url), classify); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled context: %v", err)
	}
}

func TestErrorHelpers(t *testing.T) {
	e := &Error{Kind: KindServer, Status: 500, Code: "X", Message: "boom"}
	if !e.Retryable() || (&Error{Kind: KindAuth}).Retryable() || e.Error() == "" {
		t.Error("retryability / message")
	}
	if !IsKind(errors.Join(errors.New("x"), e), KindServer) || IsKind(nil, KindServer) {
		t.Error("IsKind")
	}
	if (State("")).Live() || StateTerminated.Live() || !StateStopped.Live() {
		t.Error("Live")
	}
}
