// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package mcp

import (
	"regexp"
	"strings"
	"sync"
	"time"
)

// ManagedLabel is stamped on every machine an MCP session creates; without
// --manage-all the session may only stop, restart, restore, delete or run
// jobs on machines that carry it.
const (
	ManagedLabelKey   = "created-by"
	ManagedLabelValue = "mcp"
)

// Policy is the safety envelope of one MCP server process (a "session").
type Policy struct {
	ReadOnly         bool
	AllowWrite       bool
	AllowDestructive bool
	ManageAll        bool // lift the created-by=mcp scope
	RevealPassword   bool // return the one-time generatedPassword

	Allow []string

	MaxCreate     int // machines this session may create (0 = unlimited)
	MaxCPU        int // per machine (0 = unlimited)
	MaxMemoryMiB  int
	MaxDiskGiB    int
	DefaultTTLMin int // applied when create_machine gives no ttl (0 = none)
	MaxTTLMin     int // ceiling (0 = none)
	RatePerMinute int // tool calls per minute (0 = unlimited)
	MaxJobSeconds int

	Project string
}

// DefaultPolicy returns the conservative defaults used by `krytonctl mcp serve`.
func DefaultPolicy() Policy {
	return Policy{MaxCreate: 5, MaxCPU: 8, MaxMemoryMiB: 16384, MaxDiskGiB: 200, DefaultTTLMin: 240, MaxTTLMin: 1440, RatePerMinute: 120, MaxJobSeconds: 3600}
}

// bucket is a token bucket refilled continuously.
type bucket struct {
	mu     sync.Mutex
	tokens float64
	max    float64
	perSec float64
	last   time.Time
}

func newBucket(perMinute int) *bucket {
	if perMinute <= 0 {
		return nil
	}
	return &bucket{tokens: float64(perMinute), max: float64(perMinute), perSec: float64(perMinute) / 60}
}

func (b *bucket) allow(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.last.IsZero() {
		b.tokens += now.Sub(b.last).Seconds() * b.perSec
		if b.tokens > b.max {
			b.tokens = b.max
		}
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

var (
	secretKeyRe = regexp.MustCompile(`(?i)(pass(word|wd|phrase)|secret|token|api[-_]?key|private[-_]?key|credential|ticket|productkey|authorization)`)
	privKeyRe   = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(-----END [A-Z ]*PRIVATE KEY-----|$)`)
	bearerRe    = regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/=-]{8,}`)
	assignRe    = regexp.MustCompile(`(?i)\b(pass(?:word|wd|phrase)?|secret|token|api[_-]?key)(\s*[=:]\s*)[^\s,;"'}]+`)
)

// Redactor scrubs secrets from text sent to the model: JSON values under
// keys that look secret, private-key blocks, bearer tokens, key=value
// assignments in logs, and the exact API token wherever it appears.
type Redactor struct {
	Token string
	// KeepGeneratedPassword exempts the one-time generatedPassword field.
	KeepGeneratedPassword bool
}

const redacted = "[REDACTED]"

// Text redacts a JSON document or plain text.
func (r Redactor) Text(s string) string {
	s = r.jsonKeys(s)
	s = privKeyRe.ReplaceAllString(s, redacted)
	s = bearerRe.ReplaceAllString(s, "${1}"+redacted)
	s = assignRe.ReplaceAllString(s, "${1}${2}"+redacted)
	if len(r.Token) >= 8 {
		s = strings.ReplaceAll(s, r.Token, redacted)
	}
	return s
}

// jsonKeys blanks string values whose JSON key looks secret, without
// re-encoding the document.
var jsonPairRe = regexp.MustCompile(`"([^"\\]{1,64})"\s*:\s*"((?:[^"\\]|\\.)*)"`)

func (r Redactor) jsonKeys(s string) string {
	return jsonPairRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := jsonPairRe.FindStringSubmatch(m)
		if sub == nil || !secretKeyRe.MatchString(sub[1]) {
			return m
		}
		if r.KeepGeneratedPassword && sub[1] == "generatedPassword" {
			return m
		}
		if sub[2] == "" {
			return m
		}
		return `"` + sub[1] + `":"` + redacted + `"`
	})
}
