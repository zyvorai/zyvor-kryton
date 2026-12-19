// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package auth

import (
	"crypto/sha256"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// GuardConfig tunes the failed-key guard. MaxFailures <= 0 disables it.
type GuardConfig struct {
	// MaxFailures is how many different wrong keys one client address may
	// present within Window before it is locked out for Lockout.
	MaxFailures int
	Window      time.Duration
	Lockout     time.Duration
	Now         func() time.Time
}

// Guard slows down API-key guessing. It counts DISTINCT wrong keys per client
// address (the console re-sends one stale key from many parallel requests; that
// must not lock a user out), and a locked address gets 429 for every request that
// presents a bearer key, valid or not. State is in memory and per replica.
type Guard struct {
	cfg GuardConfig
	mu  sync.Mutex
	by  map[string]*guardEntry
}

type guardEntry struct {
	first  time.Time
	seen   map[[32]byte]struct{}
	locked time.Time // zero unless locked; the lock ends at this time
}

const guardMaxClients = 10000

// NewGuard returns nil (a valid, inert guard) when cfg.MaxFailures <= 0.
func NewGuard(cfg GuardConfig) *Guard {
	if cfg.MaxFailures <= 0 {
		return nil
	}
	if cfg.Window <= 0 {
		cfg.Window = 5 * time.Minute
	}
	if cfg.Lockout <= 0 {
		cfg.Lockout = 5 * time.Minute
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Guard{cfg: cfg, by: map[string]*guardEntry{}}
}

// Blocked reports whether client is locked out and for how much longer.
func (g *Guard) Blocked(client string) (time.Duration, bool) {
	if g == nil {
		return 0, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	e := g.by[client]
	if e == nil || e.locked.IsZero() {
		return 0, false
	}
	now := g.cfg.Now()
	if !now.Before(e.locked) {
		delete(g.by, client)
		return 0, false
	}
	return e.locked.Sub(now), true
}

// Fail records a wrong key from client and reports whether this failure
// started a lockout. Only a digest of the key is kept, in memory.
func (g *Guard) Fail(client string, token string) (locked bool) {
	if g == nil {
		return false
	}
	d := sha256.Sum256([]byte(token))
	now := g.cfg.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	e := g.by[client]
	if e != nil && e.locked.IsZero() && now.Sub(e.first) > g.cfg.Window {
		e = nil
	}
	if e == nil {
		if len(g.by) >= guardMaxClients {
			g.prune(now)
			if len(g.by) >= guardMaxClients {
				return false // table full of live entries: fail open rather than grow
			}
		}
		e = &guardEntry{first: now, seen: map[[32]byte]struct{}{}}
		g.by[client] = e
	}
	if !e.locked.IsZero() {
		return false
	}
	e.seen[d] = struct{}{}
	if len(e.seen) >= g.cfg.MaxFailures {
		e.locked = now.Add(g.cfg.Lockout)
		e.seen = nil
		return true
	}
	return false
}

func (g *Guard) prune(now time.Time) {
	for k, e := range g.by {
		if (!e.locked.IsZero() && !now.Before(e.locked)) || (e.locked.IsZero() && now.Sub(e.first) > g.cfg.Window) {
			delete(g.by, k)
		}
	}
}

// ClientIP is the address a request counts against. It is the TCP peer unless
// header names a header (for example X-Forwarded-For) that a TRUSTED reverse
// proxy sets; for a list the right-most entry is used, because that is the
// one the proxy itself appended. Never set header when clients can reach
// Kryton directly: they could then pick their own address.
func ClientIP(r *http.Request, header string) string {
	if header != "" {
		if v := strings.TrimSpace(r.Header.Get(header)); v != "" {
			parts := strings.Split(v, ",")
			if ip := net.ParseIP(strings.TrimSpace(parts[len(parts)-1])); ip != nil {
				return ip.String()
			}
		}
	}
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}
