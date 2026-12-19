// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package oidc

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
)

// clockSkew is the leeway applied to exp, nbf and iat.
const clockSkew = 2 * time.Minute

type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

type jwkSet struct {
	Keys []jwk `json:"keys"`
}

type keyEntry struct {
	kid string
	alg string // "" when the JWK does not pin one
	pub crypto.PublicKey
}

func b64(s string) ([]byte, error) { return base64.RawURLEncoding.DecodeString(s) }

// parseJWKS turns a JWKS document into verification keys. Unsupported key
// types and weak RSA keys are skipped rather than failing the whole set.
func parseJWKS(raw []byte) ([]keyEntry, error) {
	var set jwkSet
	if err := json.Unmarshal(raw, &set); err != nil {
		return nil, fmt.Errorf("parse jwks: %w", err)
	}
	var out []keyEntry
	for _, k := range set.Keys {
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		switch k.Kty {
		case "RSA":
			n, err1 := b64(k.N)
			e, err2 := b64(k.E)
			if err1 != nil || err2 != nil || len(n) < 256 || len(e) == 0 || len(e) > 4 {
				continue // under 2048 bits or malformed
			}
			ev := 0
			for _, c := range e {
				ev = ev<<8 | int(c)
			}
			out = append(out, keyEntry{kid: k.Kid, alg: k.Alg, pub: &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: ev}})
		case "EC":
			if k.Crv != "P-256" {
				continue
			}
			x, err1 := b64(k.X)
			y, err2 := b64(k.Y)
			if err1 != nil || err2 != nil || len(x) != 32 || len(y) != 32 {
				continue
			}
			// ParseUncompressedPublicKey also checks the point is on the curve.
			pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, x...), y...))
			if err != nil {
				continue
			}
			out = append(out, keyEntry{kid: k.Kid, alg: k.Alg, pub: pub})
		}
	}
	if len(out) == 0 {
		return nil, errors.New("jwks has no usable signing keys")
	}
	return out, nil
}

// claims is a decoded ID token payload.
type claims map[string]any

func (c claims) str(k string) string {
	s, _ := c[k].(string)
	return s
}

func (c claims) num(k string) (float64, bool) {
	f, ok := c[k].(float64)
	return f, ok
}

// audiences returns the aud claim as a list (it may be a string or an array).
func (c claims) audiences() []string {
	switch v := c["aud"].(type) {
	case string:
		return []string{v}
	case []any:
		var out []string
		for _, x := range v {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// groups reads a claim holding group names: an array of strings or one string.
func (c claims) groups(name string) []string {
	switch v := c[name].(type) {
	case string:
		if v != "" {
			return []string{v}
		}
	case []any:
		var out []string
		for _, x := range v {
			if s, ok := x.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

// splitJWT returns the decoded header plus the signed input and signature.
func splitJWT(tok string) (jwtHeader, claims, []byte, []byte, error) {
	var h jwtHeader
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return h, nil, nil, nil, errors.New("malformed token")
	}
	hb, err := b64(parts[0])
	if err != nil || json.Unmarshal(hb, &h) != nil {
		return h, nil, nil, nil, errors.New("malformed token header")
	}
	pb, err := b64(parts[1])
	if err != nil {
		return h, nil, nil, nil, errors.New("malformed token payload")
	}
	var c claims
	if err := json.Unmarshal(pb, &c); err != nil || c == nil {
		return h, nil, nil, nil, errors.New("malformed token payload")
	}
	sig, err := b64(parts[2])
	if err != nil {
		return h, nil, nil, nil, errors.New("malformed token signature")
	}
	return h, c, []byte(parts[0] + "." + parts[1]), sig, nil
}

// verifySignature checks sig over input with the key matching the header.
// Only RS256 and ES256 are accepted; "none" and HMAC algorithms never are.
func verifySignature(h jwtHeader, keys []keyEntry, input, sig []byte) error {
	if h.Alg != "RS256" && h.Alg != "ES256" {
		return fmt.Errorf("unsupported signing algorithm %q", h.Alg)
	}
	digest := sha256.Sum256(input)
	matched := false
	for _, k := range keys {
		if h.Kid != "" && k.kid != "" && k.kid != h.Kid {
			continue
		}
		if k.alg != "" && k.alg != h.Alg {
			continue
		}
		switch pub := k.pub.(type) {
		case *rsa.PublicKey:
			if h.Alg != "RS256" {
				continue
			}
			matched = true
			if rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig) == nil {
				return nil
			}
		case *ecdsa.PublicKey:
			if h.Alg != "ES256" || len(sig) != 64 {
				continue
			}
			matched = true
			if ecdsa.Verify(pub, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
				return nil
			}
		}
	}
	if !matched {
		return errUnknownKey
	}
	return errors.New("bad signature")
}

var errUnknownKey = errors.New("no matching signing key")

// validateClaims applies the ID token checks of OIDC Core 3.1.3.7.
func validateClaims(c claims, issuer, clientID, nonce string, now time.Time) error {
	if c.str("iss") != issuer {
		return errors.New("issuer mismatch")
	}
	auds := c.audiences()
	found := false
	for _, a := range auds {
		if a == clientID {
			found = true
		}
	}
	if !found {
		return errors.New("audience does not include this client")
	}
	if len(auds) > 1 && c.str("azp") != clientID {
		return errors.New("authorized party mismatch")
	}
	exp, ok := c.num("exp")
	if !ok || now.After(time.Unix(int64(exp), 0).Add(clockSkew)) {
		return errors.New("token expired")
	}
	if iat, ok := c.num("iat"); ok && time.Unix(int64(iat), 0).After(now.Add(clockSkew)) {
		return errors.New("token issued in the future")
	}
	if nbf, ok := c.num("nbf"); ok && time.Unix(int64(nbf), 0).After(now.Add(clockSkew)) {
		return errors.New("token not yet valid")
	}
	if c.str("sub") == "" {
		return errors.New("token has no subject")
	}
	if nonce == "" || c.str("nonce") != nonce {
		return errors.New("nonce mismatch")
	}
	return nil
}
