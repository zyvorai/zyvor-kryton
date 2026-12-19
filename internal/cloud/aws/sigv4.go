// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Package aws is the SDK-free EC2 Query API driver for Kryton's cloud
// provider: AWS Signature Version 4 request signing and the handful of EC2
// actions needed to run, find, stop, snapshot and terminate tagged VMs.
package aws

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/zyvorai/kryton/internal/cloud/cred"
)

const (
	amzDate      = "20060102T150405Z"
	amzShortDate = "20060102"
)

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// signingKey derives the SigV4 signing key.
func signingKey(secret, date, region, service string) []byte {
	k := hmacSHA256([]byte("AWS4"+secret), date)
	k = hmacSHA256(k, region)
	k = hmacSHA256(k, service)
	return hmacSHA256(k, "aws4_request")
}

// awsEscape percent-encodes everything except RFC 3986 unreserved characters.
func awsEscape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			b.WriteString("%" + strings.ToUpper(hex.EncodeToString([]byte{c})))
		}
	}
	return b.String()
}

func canonicalQuery(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vs := append([]string(nil), q[k]...)
		sort.Strings(vs)
		for _, v := range vs {
			parts = append(parts, awsEscape(k)+"="+awsEscape(v))
		}
	}
	return strings.Join(parts, "&")
}

// canonicalRequest returns the SigV4 canonical request and the signed header list.
func canonicalRequest(req *http.Request, payloadHash string) (string, string) {
	hdrs := map[string]string{"host": req.Host, "x-amz-date": req.Header.Get("X-Amz-Date")}
	if ct := req.Header.Get("Content-Type"); ct != "" {
		hdrs["content-type"] = ct
	}
	if t := req.Header.Get("X-Amz-Security-Token"); t != "" {
		hdrs["x-amz-security-token"] = t
	}
	names := make([]string, 0, len(hdrs))
	for k := range hdrs {
		names = append(names, k)
	}
	sort.Strings(names)
	var ch strings.Builder
	for _, k := range names {
		ch.WriteString(k + ":" + strings.TrimSpace(hdrs[k]) + "\n")
	}
	signed := strings.Join(names, ";")
	path := req.URL.EscapedPath()
	if path == "" {
		path = "/"
	}
	canon := strings.Join([]string{req.Method, path, canonicalQuery(req.URL.Query()), ch.String(), signed, payloadHash}, "\n")
	return canon, signed
}

// Sign adds the X-Amz-Date, optional X-Amz-Security-Token and Authorization
// headers (SigV4, header form) to req for body at time now.
func Sign(req *http.Request, body []byte, c cred.AWSCreds, region, service string, now time.Time) {
	now = now.UTC()
	if req.Host == "" {
		req.Host = req.URL.Host
	}
	req.Header.Set("X-Amz-Date", now.Format(amzDate))
	if c.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", c.SessionToken)
	}
	canon, signed := canonicalRequest(req, sha256Hex(body))
	scope := strings.Join([]string{now.Format(amzShortDate), region, service, "aws4_request"}, "/")
	sts := strings.Join([]string{"AWS4-HMAC-SHA256", now.Format(amzDate), scope, sha256Hex([]byte(canon))}, "\n")
	sig := hex.EncodeToString(hmacSHA256(signingKey(c.SecretAccessKey, now.Format(amzShortDate), region, service), sts))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+c.AccessKeyID+"/"+scope+", SignedHeaders="+signed+", Signature="+sig)
}
