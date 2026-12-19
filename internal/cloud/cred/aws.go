// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package cred

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// AWSCreds are signing credentials, possibly temporary.
type AWSCreds struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
}

// AWSSource yields AWS credentials.
type AWSSource interface {
	Retrieve(ctx context.Context) (AWSCreds, error)
	// Description names the source kind, never a secret.
	Description() string
}

// AWSOptions configures NewAWS. Zero values use the real environment.
type AWSOptions struct {
	Env         Env
	Clock       Clock
	HTTPClient  *http.Client
	Region      string
	STSEndpoint string // override for tests; default https://sts.<region>.amazonaws.com/
}

type awsStatic struct {
	c    AWSCreds
	desc string
}

func (s awsStatic) Retrieve(context.Context) (AWSCreds, error) { return s.c, nil }
func (s awsStatic) Description() string                        { return s.desc }

type awsCached struct {
	c    *Cached[AWSCreds]
	desc string
}

func (a awsCached) Retrieve(ctx context.Context) (AWSCreds, error) { return a.c.Get(ctx) }
func (a awsCached) Description() string                            { return a.desc }

// NewAWS picks the first configured source: static environment keys, a
// web-identity token file (AssumeRoleWithWebIdentity), then the shared
// credentials file. It reads nothing from the network until Retrieve.
func NewAWS(o AWSOptions) (AWSSource, error) {
	env := o.Env
	if env == nil {
		env = OSEnv
	}
	if ak, sk := env("AWS_ACCESS_KEY_ID"), env("AWS_SECRET_ACCESS_KEY"); ak != "" && sk != "" {
		return awsStatic{AWSCreds{ak, sk, env("AWS_SESSION_TOKEN")}, "environment access key"}, nil
	}
	if tf, role := env("AWS_WEB_IDENTITY_TOKEN_FILE"), env("AWS_ROLE_ARN"); tf != "" && role != "" {
		session := env("AWS_ROLE_SESSION_NAME")
		if session == "" {
			session = "kryton"
		}
		endpoint := o.STSEndpoint
		if endpoint == "" {
			if o.Region == "" {
				return nil, errors.New("aws web identity needs a region to locate STS")
			}
			endpoint = "https://sts." + o.Region + ".amazonaws.com/"
		}
		c := &Cached[AWSCreds]{Clock: o.Clock}
		c.Fetch = func(ctx context.Context) (AWSCreds, time.Time, error) {
			return assumeWebIdentity(ctx, o.HTTPClient, endpoint, tf, role, session)
		}
		return awsCached{c, "web identity token file"}, nil
	}
	path := env("AWS_SHARED_CREDENTIALS_FILE")
	if path == "" {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, ".aws", "credentials")
		}
	}
	profile := env("AWS_PROFILE")
	if profile == "" {
		profile = "default"
	}
	if path != "" {
		if _, err := os.Stat(path); err == nil {
			cr, err := parseAWSCredentialsFile(path, profile)
			if err != nil {
				return nil, err
			}
			return awsStatic{cr, "shared credentials file"}, nil
		}
	}
	return nil, errors.New("no AWS credentials: set AWS_ACCESS_KEY_ID/AWS_SECRET_ACCESS_KEY, AWS_WEB_IDENTITY_TOKEN_FILE with AWS_ROLE_ARN, or AWS_SHARED_CREDENTIALS_FILE")
}

func parseAWSCredentialsFile(path, profile string) (AWSCreds, error) {
	s, err := readSecretFile(path)
	if err != nil {
		return AWSCreds{}, err
	}
	var cur string
	var out AWSCreds
	found := false
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' && line[len(line)-1] == ']' {
			cur = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		if cur != profile {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "aws_access_key_id":
			out.AccessKeyID, found = v, true
		case "aws_secret_access_key":
			out.SecretAccessKey = v
		case "aws_session_token":
			out.SessionToken = v
		}
	}
	if !found || out.SecretAccessKey == "" {
		return AWSCreds{}, fmt.Errorf("profile %q not found or incomplete in %s", profile, path)
	}
	return out, nil
}

type stsResponse struct {
	XMLName xml.Name `xml:"AssumeRoleWithWebIdentityResponse"`
	Creds   struct {
		AccessKeyID     string `xml:"AccessKeyId"`
		SecretAccessKey string `xml:"SecretAccessKey"`
		SessionToken    string `xml:"SessionToken"`
		Expiration      string `xml:"Expiration"`
	} `xml:"AssumeRoleWithWebIdentityResult>Credentials"`
}

func assumeWebIdentity(ctx context.Context, hc *http.Client, endpoint, tokenFile, role, session string) (AWSCreds, time.Time, error) {
	tok, err := readSecretFile(tokenFile)
	if err != nil {
		return AWSCreds{}, time.Time{}, err
	}
	form := url.Values{"Action": {"AssumeRoleWithWebIdentity"}, "Version": {"2011-06-15"}, "RoleArn": {role}, "RoleSessionName": {session}, "WebIdentityToken": {tok}}
	b, err := postForm(ctx, hc, endpoint, form.Encode(), map[string]string{"Accept": "text/xml"})
	if err != nil {
		return AWSCreds{}, time.Time{}, err
	}
	var r stsResponse
	if err := xml.Unmarshal(b, &r); err != nil {
		return AWSCreds{}, time.Time{}, fmt.Errorf("parse STS response: %w", err)
	}
	exp, err := time.Parse(time.RFC3339, r.Creds.Expiration)
	if err != nil || r.Creds.AccessKeyID == "" {
		return AWSCreds{}, time.Time{}, errors.New("STS response has no usable credentials")
	}
	return AWSCreds{r.Creds.AccessKeyID, r.Creds.SecretAccessKey, r.Creds.SessionToken}, exp, nil
}
