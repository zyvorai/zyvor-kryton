// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Package oidctest is a tiny in-process OpenID Connect provider for tests
// and local end-to-end runs. It auto-approves every authorization request
// for one configured user, verifies PKCE and client credentials at the token
// endpoint, and signs ID tokens with a throwaway key. It is not a real IdP.
package oidctest

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Provider is a running fake IdP.
type Provider struct {
	Server       *httptest.Server
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURI  string

	mu sync.Mutex
	// Claims are merged into every ID token (sub defaults to "u-1").
	Claims map[string]any
	// Mutate may rewrite the claims just before signing (fault injection).
	Mutate func(c map[string]any)
	// Deny makes /authorize answer access_denied.
	Deny bool
	// ES256 signs with an EC key instead of RSA.
	ES256 bool
	// PostAuth advertises client_secret_post only.
	PostAuth bool
	// TokenStatus, when non-zero, makes the token endpoint fail with it.
	TokenStatus int
	// NoIDToken makes the token endpoint omit the id_token.
	NoIDToken bool
	// WrongKey signs with a key that is not in the JWKS.
	WrongKey bool
	// GroupsInUserinfo moves the "groups" claim out of the ID token and
	// serves it from /userinfo, as some IdPs do.
	GroupsInUserinfo bool
	// NoUserinfo hides the userinfo endpoint from discovery.
	NoUserinfo bool
	// EndSession advertises an end_session_endpoint (RP-initiated logout).
	EndSession bool
	// UserinfoSub overrides the sub /userinfo answers with (fault injection).
	UserinfoSub string

	rsaKey   *rsa.PrivateKey
	otherKey *rsa.PrivateKey
	ecKey    *ecdsa.PrivateKey
	codes    map[string]codeInfo
	tokens   map[string]bool
	// Counters, for assertions.
	Discoveries, JWKSFetches, TokenCalls int
}

type codeInfo struct {
	nonce, challenge, redirect string
}

// New starts a provider on a random loopback port.
func New(clientID, clientSecret, redirectURI string) *Provider {
	return NewAt("127.0.0.1:0", clientID, clientSecret, redirectURI)
}

// NewAt starts a provider listening on addr.
func NewAt(addr, clientID, clientSecret, redirectURI string) *Provider {
	p := &Provider{ClientID: clientID, ClientSecret: clientSecret, RedirectURI: redirectURI, codes: map[string]codeInfo{}, tokens: map[string]bool{}, Claims: map[string]any{}}
	p.rsaKey, _ = rsa.GenerateKey(rand.Reader, 2048)
	p.otherKey, _ = rsa.GenerateKey(rand.Reader, 2048)
	p.ecKey, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("/jwks", p.jwks)
	mux.HandleFunc("/authorize", p.authorize)
	mux.HandleFunc("/token", p.token)
	mux.HandleFunc("/userinfo", p.userinfo)
	mux.HandleFunc("/logout", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("signed out of the fake IdP")) })
	l, err := net.Listen("tcp", addr)
	if err != nil {
		panic(err)
	}
	p.Server = httptest.NewUnstartedServer(mux)
	_ = p.Server.Listener.Close()
	p.Server.Listener = l
	p.Server.Start()
	p.Issuer = p.Server.URL
	return p
}

// Close stops the provider.
func (p *Provider) Close() { p.Server.Close() }

// Set changes the provider's knobs under its lock.
func (p *Provider) Set(f func(p *Provider)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f(p)
}

// With sets claims under the lock.
func (p *Provider) With(c map[string]any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.Claims = c
}

func (p *Provider) discovery(w http.ResponseWriter, _ *http.Request) {
	p.mu.Lock()
	p.Discoveries++
	methods := []string{"client_secret_basic", "client_secret_post"}
	if p.PostAuth {
		methods = []string{"client_secret_post"}
	}
	noUI, endSession := p.NoUserinfo, p.EndSession
	p.mu.Unlock()
	doc := map[string]any{
		"issuer": p.Issuer, "authorization_endpoint": p.Issuer + "/authorize", "token_endpoint": p.Issuer + "/token",
		"jwks_uri": p.Issuer + "/jwks", "token_endpoint_auth_methods_supported": methods,
	}
	if !noUI {
		doc["userinfo_endpoint"] = p.Issuer + "/userinfo"
	}
	if endSession {
		doc["end_session_endpoint"] = p.Issuer + "/logout"
	}
	_ = json.NewEncoder(w).Encode(doc)
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (p *Provider) jwks(w http.ResponseWriter, _ *http.Request) {
	p.mu.Lock()
	p.JWKSFetches++
	es := p.ES256
	p.mu.Unlock()
	var k map[string]string
	if es {
		pub, _ := p.ecKey.PublicKey.Bytes()
		k = map[string]string{"kty": "EC", "crv": "P-256", "kid": "k1", "use": "sig", "alg": "ES256",
			"x": b64(pub[1:33]), "y": b64(pub[33:])}
	} else {
		k = map[string]string{"kty": "RSA", "kid": "k1", "use": "sig", "alg": "RS256",
			"n": b64(p.rsaKey.N.Bytes()), "e": b64(big.NewInt(int64(p.rsaKey.E)).Bytes())}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{k}})
}

func (p *Provider) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("client_id") != p.ClientID || q.Get("redirect_uri") != p.RedirectURI || q.Get("response_type") != "code" ||
		q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("state") == "" || q.Get("nonce") == "" {
		http.Error(w, "invalid_request", http.StatusBadRequest)
		return
	}
	back, _ := url.Parse(p.RedirectURI)
	bq := back.Query()
	bq.Set("state", q.Get("state"))
	p.mu.Lock()
	deny := p.Deny
	code := ""
	if !deny {
		code = b64(randBytes(16))
		p.codes[code] = codeInfo{nonce: q.Get("nonce"), challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri")}
	}
	p.mu.Unlock()
	if deny {
		bq.Set("error", "access_denied")
	} else {
		bq.Set("code", code)
	}
	back.RawQuery = bq.Encode()
	http.Redirect(w, r, back.String(), http.StatusFound)
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	p.TokenCalls++
	status, noID, es, wrong := p.TokenStatus, p.NoIDToken, p.ES256, p.WrongKey
	postOnly := p.PostAuth
	p.mu.Unlock()
	if status != 0 {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"error":"server_error"}`))
		return
	}
	_ = r.ParseForm()
	id, secret, basic := r.BasicAuth()
	if basic {
		id, _ = url.QueryUnescape(id)
		secret, _ = url.QueryUnescape(secret)
	} else {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	fail := func(msg string) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
	}
	if id != p.ClientID || (p.ClientSecret != "" && secret != p.ClientSecret) || (postOnly && basic) {
		fail("invalid_client")
		return
	}
	p.mu.Lock()
	ci, ok := p.codes[r.PostForm.Get("code")]
	delete(p.codes, r.PostForm.Get("code")) // single use
	p.mu.Unlock()
	h := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if !ok || r.PostForm.Get("grant_type") != "authorization_code" || r.PostForm.Get("redirect_uri") != ci.redirect || b64(h[:]) != ci.challenge {
		fail("invalid_grant")
		return
	}
	at := "at-" + b64(randBytes(8))
	p.mu.Lock()
	p.tokens[at] = true
	p.mu.Unlock()
	resp := map[string]any{"access_token": at, "token_type": "Bearer", "expires_in": 300}
	if !noID {
		resp["id_token"] = p.sign(ci.nonce, es, wrong)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (p *Provider) userinfo(w http.ResponseWriter, r *http.Request) {
	at := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	p.mu.Lock()
	ok := p.tokens[at]
	sub := p.UserinfoSub
	groups := p.Claims["groups"]
	p.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if sub == "" {
		sub = "u-1"
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"sub": sub, "groups": groups})
}

func (p *Provider) sign(nonce string, es, wrong bool) string {
	now := time.Now()
	p.mu.Lock()
	c := map[string]any{"sub": "u-1", "preferred_username": "alice", "email": "alice@example.test"}
	for k, v := range p.Claims {
		c[k] = v
	}
	mutate := p.Mutate
	if p.GroupsInUserinfo {
		delete(c, "groups")
	}
	p.mu.Unlock()
	c["iss"], c["aud"], c["nonce"] = p.Issuer, p.ClientID, nonce
	c["iat"], c["exp"] = now.Unix(), now.Add(5*time.Minute).Unix()
	if mutate != nil {
		mutate(c)
	}
	alg := "RS256"
	if es {
		alg = "ES256"
	}
	hb, _ := json.Marshal(map[string]string{"alg": alg, "kid": "k1", "typ": "JWT"})
	pb, _ := json.Marshal(c)
	input := b64(hb) + "." + b64(pb)
	d := sha256.Sum256([]byte(input))
	var sig []byte
	if es {
		r, s, _ := ecdsa.Sign(rand.Reader, p.ecKey, d[:])
		sig = append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
	} else {
		key := p.rsaKey
		if wrong {
			key = p.otherKey
		}
		sig, _ = rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, d[:])
	}
	return input + "." + b64(sig)
}
