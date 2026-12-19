// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client is a minimal krytond REST client. The token is never logged or
// included in error text.
type Client struct {
	Base    string
	Token   string
	Project string
	HTTP    *http.Client
}

// NewClient returns a client with a 30 s per-request timeout.
func NewClient(base, token, project string) *Client {
	return &Client{Base: strings.TrimRight(base, "/"), Token: token, Project: project, HTTP: &http.Client{Timeout: 30 * time.Second}}
}

// APIError is a non-2xx answer in Kryton's error envelope.
type APIError struct {
	Status  int
	Code    string
	Message string
	Hint    string
}

func (e *APIError) Error() string {
	s := fmt.Sprintf("Kryton API error: HTTP %d %s: %s", e.Status, e.Code, e.Message)
	if e.Hint != "" {
		s += " (hint: " + e.Hint + ")"
	}
	return s
}

// Reply is a raw API answer.
type Reply struct {
	Status int
	Header http.Header
	Body   []byte
}

// Do sends one request. Non-2xx answers become *APIError unless the status is
// listed in okStatus.
func (c *Client) Do(ctx context.Context, method, path string, q url.Values, body any, hdr map[string]string, okStatus ...int) (*Reply, error) {
	u := c.Base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		// url.Error text contains the URL only, never headers.
		return nil, fmt.Errorf("cannot reach krytond at %s: %w", c.Base, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	rep := &Reply{Status: resp.StatusCode, Header: resp.Header, Body: data}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return rep, nil
	}
	for _, s := range okStatus {
		if s == resp.StatusCode {
			return rep, nil
		}
	}
	ae := &APIError{Status: resp.StatusCode, Code: http.StatusText(resp.StatusCode)}
	var env struct {
		Error struct {
			Code, Message, Hint string
		} `json:"error"`
	}
	if json.Unmarshal(data, &env) == nil && env.Error.Code != "" {
		ae.Code, ae.Message, ae.Hint = env.Error.Code, env.Error.Message, env.Error.Hint
	} else {
		ae.Message = strings.TrimSpace(string(data))
		if len(ae.Message) > 300 {
			ae.Message = ae.Message[:300]
		}
	}
	return nil, ae
}

// JSON runs Do and decodes a JSON answer into out (out may be nil).
func (c *Client) JSON(ctx context.Context, method, path string, q url.Values, body any, out any) error {
	rep, err := c.Do(ctx, method, path, q, body, nil)
	if err != nil {
		return err
	}
	if out == nil || len(rep.Body) == 0 {
		return nil
	}
	return json.Unmarshal(rep.Body, out)
}
