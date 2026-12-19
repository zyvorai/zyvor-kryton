// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Package cred loads cloud credentials from the environment, credential
// files and web-identity / federated token files, and refreshes them before
// they expire. Secrets are never logged or included in errors.
package cred

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// Clock returns the current time; tests inject a fake.
type Clock func() time.Time

// DefaultSkew is how long before expiry a credential is refreshed.
const DefaultSkew = 5 * time.Minute

// Cached memoises a credential and refetches it Skew before it expires. A
// zero expiry means the credential never expires (static credentials).
type Cached[T any] struct {
	Clock Clock
	Skew  time.Duration
	Fetch func(ctx context.Context) (T, time.Time, error)

	mu   sync.Mutex
	val  T
	exp  time.Time
	have bool
}

// Get returns a valid credential, fetching or refreshing as needed.
func (c *Cached[T]) Get(ctx context.Context) (T, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now
	if c.Clock != nil {
		now = c.Clock
	}
	skew := c.Skew
	if skew == 0 {
		skew = DefaultSkew
	}
	if c.have && (c.exp.IsZero() || now().Add(skew).Before(c.exp)) {
		return c.val, nil
	}
	v, exp, err := c.Fetch(ctx)
	if err != nil {
		var zero T
		return zero, err
	}
	c.val, c.exp, c.have = v, exp, true
	return v, nil
}

// TokenSource yields a bearer token (GCP OAuth2, Azure ARM).
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

type cachedToken struct{ c *Cached[string] }

func (t cachedToken) Token(ctx context.Context) (string, error) { return t.c.Get(ctx) }

// StaticToken is a fixed bearer token from the environment.
type StaticToken string

// Token implements TokenSource.
func (s StaticToken) Token(context.Context) (string, error) { return string(s), nil }

// Env looks up an environment variable; tests inject a map.
type Env func(string) string

// OSEnv reads the real environment.
func OSEnv(k string) string { return os.Getenv(k) }

func readSecretFile(path string) (string, error) {
	// #nosec G304 -- operator-configured credential path
	b, err := os.ReadFile(path)
	if err != nil {
		// Report the path, never the content.
		return "", fmt.Errorf("read credential file %s: %w", path, pathErr(err))
	}
	return strings.TrimSpace(string(b)), nil
}

func pathErr(err error) error {
	if pe, ok := err.(*os.PathError); ok {
		return pe.Err
	}
	return err
}

// postForm sends a form POST and returns the body; errors carry the status
// and a truncated body that may name an error code but never a secret we sent.
func postForm(ctx context.Context, hc *http.Client, url string, form string, header map[string]string) ([]byte, error) {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(form))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("token request to %s failed: %w", req.URL.Host, err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		msg := string(b)
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return nil, fmt.Errorf("token request to %s: status %d: %s", req.URL.Host, resp.StatusCode, msg)
	}
	return b, nil
}
