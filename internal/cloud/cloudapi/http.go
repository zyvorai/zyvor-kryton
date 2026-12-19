// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package cloudapi

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"time"
)

// maxBody bounds every cloud response we are willing to read.
const maxBody = 8 << 20

// HTTP performs requests with bounded retries and exponential backoff.
// Build is called once per attempt so signed requests carry a fresh
// timestamp and a fresh body reader.
type HTTP struct {
	Client  *http.Client
	Retries int                                        // retries after the first attempt; default 3
	Base    time.Duration                              // first backoff; default 200ms
	Max     time.Duration                              // backoff cap; default 5s
	Sleep   func(context.Context, time.Duration) error // injectable; default real sleep
}

// Do sends the request built by build. It returns the final status and
// body; classify turns a non-2xx response into an *Error and decides
// retryability. Network errors are retried.
func (h *HTTP) Do(ctx context.Context, build func() (*http.Request, error), classify func(status int, body []byte) *Error) (int, []byte, error) {
	client := h.Client
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	retries := h.Retries
	if retries <= 0 {
		retries = 3
	}
	var lastErr error
	for attempt := 0; ; attempt++ {
		req, err := build()
		if err != nil {
			return 0, nil, err
		}
		resp, err := client.Do(req.WithContext(ctx))
		var status int
		var body []byte
		var retryAfter time.Duration
		if err == nil {
			status = resp.StatusCode
			body, err = io.ReadAll(io.LimitReader(resp.Body, maxBody))
			if s := resp.Header.Get("Retry-After"); s != "" {
				if n, convErr := strconv.Atoi(s); convErr == nil && n >= 0 && n <= 60 {
					retryAfter = time.Duration(n) * time.Second
				}
			}
			_ = resp.Body.Close()
		}
		switch {
		case err != nil:
			if ctx.Err() != nil {
				return 0, nil, ctx.Err()
			}
			lastErr = err
		case status >= 200 && status < 300:
			return status, body, nil
		default:
			ce := classify(status, body)
			if ce == nil {
				ce = &Error{Kind: KindOther, Status: status, Message: http.StatusText(status)}
			}
			if !ce.Retryable() {
				return status, body, ce
			}
			lastErr = ce
		}
		if attempt >= retries {
			return status, body, lastErr
		}
		if err := h.sleep(ctx, h.backoff(attempt, retryAfter)); err != nil {
			return 0, nil, err
		}
	}
}

func (h *HTTP) backoff(attempt int, retryAfter time.Duration) time.Duration {
	base, maxD := h.Base, h.Max
	if base <= 0 {
		base = 200 * time.Millisecond
	}
	if maxD <= 0 {
		maxD = 5 * time.Second
	}
	d := base << uint(attempt)
	if d > maxD || d <= 0 {
		d = maxD
	}
	// Full jitter in [d/2, d]; deterministic enough for tests that inject Sleep.
	d = d/2 + time.Duration(rand.Int64N(int64(d/2)+1)) // #nosec G404 -- jitter, not security
	if retryAfter > d {
		d = retryAfter
	}
	return d
}

func (h *HTTP) sleep(ctx context.Context, d time.Duration) error {
	if h.Sleep != nil {
		return h.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// ErrNoCredentials is returned when no credential source is configured.
var ErrNoCredentials = errors.New("no cloud credentials configured")
