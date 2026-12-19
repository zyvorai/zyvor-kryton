// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package cred

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// GCPScope is the single OAuth2 scope the Compute client needs.
const GCPScope = "https://www.googleapis.com/auth/cloud-platform"

// GCPOptions configures NewGCP.
type GCPOptions struct {
	Env        Env
	Clock      Clock
	HTTPClient *http.Client
}

type gcpFile struct {
	Type string `json:"type"`
	// service_account
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
	// external_account (workload identity federation)
	Audience         string `json:"audience"`
	SubjectTokenType string `json:"subject_token_type"`
	TokenURL         string `json:"token_url"`
	ImpersonationURL string `json:"service_account_impersonation_url"`
	CredentialSource struct {
		File string `json:"file"`
	} `json:"credential_source"`
}

// NewGCP picks GOOGLE_OAUTH_ACCESS_TOKEN (static, not refreshed) or the
// credential file named by GOOGLE_APPLICATION_CREDENTIALS: a service
// account key (JWT bearer) or an external_account file whose subject token
// is read from a file (workload identity federation).
func NewGCP(o GCPOptions) (TokenSource, string, error) {
	env := o.Env
	if env == nil {
		env = OSEnv
	}
	if t := env("GOOGLE_OAUTH_ACCESS_TOKEN"); t != "" {
		return StaticToken(t), "static access token (not refreshed)", nil
	}
	path := env("GOOGLE_APPLICATION_CREDENTIALS")
	if path == "" {
		return nil, "", errors.New("no GCP credentials: set GOOGLE_APPLICATION_CREDENTIALS (service_account or external_account file) or GOOGLE_OAUTH_ACCESS_TOKEN")
	}
	raw, err := readSecretFile(path)
	if err != nil {
		return nil, "", err
	}
	var f gcpFile
	if err := json.Unmarshal([]byte(raw), &f); err != nil {
		return nil, "", fmt.Errorf("parse %s: invalid JSON", path)
	}
	c := &Cached[string]{Clock: o.Clock}
	clock := o.Clock
	if clock == nil {
		clock = time.Now
	}
	switch f.Type {
	case "service_account":
		key, err := parseRSAKey(f.PrivateKey)
		if err != nil {
			return nil, "", fmt.Errorf("service account key in %s: %w", path, err)
		}
		if f.TokenURI == "" {
			f.TokenURI = "https://oauth2.googleapis.com/token"
		}
		c.Fetch = func(ctx context.Context) (string, time.Time, error) {
			now := clock()
			jwt, err := signJWT(key, "", map[string]any{"iss": f.ClientEmail, "scope": GCPScope, "aud": f.TokenURI, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()})
			if err != nil {
				return "", time.Time{}, err
			}
			form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {jwt}}
			return oauthToken(ctx, o.HTTPClient, f.TokenURI, form.Encode(), clock, nil)
		}
		return cachedToken{c}, "service account key file", nil
	case "external_account":
		if f.CredentialSource.File == "" || f.TokenURL == "" || f.Audience == "" {
			return nil, "", fmt.Errorf("external_account file %s needs credential_source.file, token_url and audience", path)
		}
		stype := f.SubjectTokenType
		if stype == "" {
			stype = "urn:ietf:params:oauth:token-type:jwt"
		}
		c.Fetch = func(ctx context.Context) (string, time.Time, error) {
			subject, err := readSecretFile(f.CredentialSource.File)
			if err != nil {
				return "", time.Time{}, err
			}
			form := url.Values{
				"grant_type":           {"urn:ietf:params:oauth:grant-type:token-exchange"},
				"audience":             {f.Audience},
				"scope":                {GCPScope},
				"requested_token_type": {"urn:ietf:params:oauth:token-type:access_token"},
				"subject_token_type":   {stype},
				"subject_token":        {subject},
			}
			tok, exp, err := oauthToken(ctx, o.HTTPClient, f.TokenURL, form.Encode(), clock, nil)
			if err != nil || f.ImpersonationURL == "" {
				return tok, exp, err
			}
			body, _ := json.Marshal(map[string]any{"scope": []string{GCPScope}})
			return impersonate(ctx, o.HTTPClient, f.ImpersonationURL, tok, body)
		}
		return cachedToken{c}, "external account (federated token file)", nil
	}
	return nil, "", fmt.Errorf("unsupported GCP credential type %q in %s (use service_account or external_account)", f.Type, path)
}

func impersonate(ctx context.Context, hc *http.Client, endpoint, bearer string, body []byte) (string, time.Time, error) {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return "", time.Time{}, err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("impersonation request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var r struct {
		AccessToken string `json:"accessToken"`
		ExpireTime  string `json:"expireTime"`
	}
	if resp.StatusCode/100 != 2 || json.NewDecoder(resp.Body).Decode(&r) != nil || r.AccessToken == "" {
		return "", time.Time{}, fmt.Errorf("service account impersonation failed (status %d)", resp.StatusCode)
	}
	exp, err := time.Parse(time.RFC3339, r.ExpireTime)
	if err != nil {
		return "", time.Time{}, errors.New("impersonation response has no expireTime")
	}
	return r.AccessToken, exp, nil
}

// oauthToken posts form to url and parses a standard {access_token, expires_in} reply.
func oauthToken(ctx context.Context, hc *http.Client, endpoint, form string, clock Clock, hdr map[string]string) (string, time.Time, error) {
	b, err := postForm(ctx, hc, endpoint, form, hdr)
	if err != nil {
		return "", time.Time{}, err
	}
	var r struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(b, &r); err != nil || r.AccessToken == "" {
		return "", time.Time{}, errors.New("token endpoint returned no access_token")
	}
	if r.ExpiresIn <= 0 {
		r.ExpiresIn = 3600
	}
	return r.AccessToken, clock().Add(time.Duration(r.ExpiresIn) * time.Second), nil
}

func parseRSAKey(p string) (*rsa.PrivateKey, error) {
	blk, _ := pem.Decode([]byte(p))
	if blk == nil {
		return nil, errors.New("no PEM block in private_key")
	}
	if k, err := x509.ParsePKCS8PrivateKey(blk.Bytes); err == nil {
		if rk, ok := k.(*rsa.PrivateKey); ok {
			return rk, nil
		}
		return nil, errors.New("private_key is not RSA")
	}
	return x509.ParsePKCS1PrivateKey(blk.Bytes)
}

// signJWT makes an RS256 JWT.
func signJWT(key *rsa.PrivateKey, kid string, claims map[string]any) (string, error) {
	hdr := map[string]any{"alg": "RS256", "typ": "JWT"}
	if kid != "" {
		hdr["kid"] = kid
	}
	hb, _ := json.Marshal(hdr)
	cb, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	signing := enc.EncodeToString(hb) + "." + enc.EncodeToString(cb)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signing + "." + enc.EncodeToString(sig), nil
}
