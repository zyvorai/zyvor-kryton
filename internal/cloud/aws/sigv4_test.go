// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package aws

import (
	"encoding/hex"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/zyvorai/kryton/internal/cloud/cred"
)

// The "Signature Version 4 signing process" worked example from the AWS
// General Reference (IAM ListUsers, 2015-08-30T12:36:00Z).
func TestSigV4KnownAnswer(t *testing.T) {
	const (
		secret = "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY"
		date   = "20150830"
	)
	key := hex.EncodeToString(signingKey(secret, date, "us-east-1", "iam"))
	if want := "c4afb1cc5771d871763a393e44b703571b55cc28424d1a5e86da6ed3c154a4b9"; key != want {
		t.Fatalf("signing key = %s, want %s", key, want)
	}
	req, _ := http.NewRequest(http.MethodGet, "https://iam.amazonaws.com/?Action=ListUsers&Version=2010-05-08", nil)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	now := time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC)
	Sign(req, nil, cred.AWSCreds{AccessKeyID: "AKIDEXAMPLE", SecretAccessKey: secret}, "us-east-1", "iam", now)
	canon, _ := canonicalRequest(req, sha256Hex(nil))
	if got, want := sha256Hex([]byte(canon)), "f536975d06c0309214f805bb90ccff089219ecd68b2577efef23edd43b7e1a59"; got != want {
		t.Fatalf("canonical request hash = %s, want %s\n%s", got, want, canon)
	}
	want := "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/iam/aws4_request, SignedHeaders=content-type;host;x-amz-date, Signature=5d672d79c15b13162d9279b0855cfba6789a8edb4c82c400e06b5924a6f2b5d7"
	if got := req.Header.Get("Authorization"); got != want {
		t.Fatalf("Authorization =\n%s\nwant\n%s", got, want)
	}
	if req.Header.Get("X-Amz-Date") != "20150830T123600Z" {
		t.Fatalf("X-Amz-Date = %q", req.Header.Get("X-Amz-Date"))
	}
}

func TestSigV4SessionTokenIsSigned(t *testing.T) {
	req, _ := http.NewRequest(http.MethodPost, "https://ec2.eu-west-1.amazonaws.com/", strings.NewReader("Action=DescribeRegions"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	Sign(req, []byte("Action=DescribeRegions"), cred.AWSCreds{AccessKeyID: "AK", SecretAccessKey: "SK", SessionToken: "TOKEN"}, "eu-west-1", "ec2", time.Unix(1700000000, 0))
	a := req.Header.Get("Authorization")
	if !strings.Contains(a, "SignedHeaders=content-type;host;x-amz-date;x-amz-security-token") {
		t.Fatalf("session token not signed: %s", a)
	}
	if req.Header.Get("X-Amz-Security-Token") != "TOKEN" {
		t.Fatal("token header missing")
	}
	if strings.Contains(a, "SK") || strings.Contains(a, "TOKEN") {
		t.Fatal("secret leaked into Authorization")
	}
}

func TestAWSEscape(t *testing.T) {
	for in, want := range map[string]string{"a b": "a%20b", "a+b/c": "a%2Bb%2Fc", "AZaz09-_.~": "AZaz09-_.~", "é": "%C3%A9", "tag:created-by": "tag%3Acreated-by"} {
		if got := awsEscape(in); got != want {
			t.Errorf("awsEscape(%q) = %q, want %q", in, got, want)
		}
	}
}
