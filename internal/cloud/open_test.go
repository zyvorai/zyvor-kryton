// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package cloud

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zyvorai/kryton/internal/catalog"
	"github.com/zyvorai/kryton/internal/cloud/cloudapi"
	"github.com/zyvorai/kryton/internal/cloud/cred"
)

func findings(p *Provider, probe bool) map[string]string {
	out := map[string]string{}
	for _, f := range p.DoctorFindings(context.Background(), probe) {
		out[f.Check] = f.Status + ": " + f.Message
	}
	return out
}

func TestOpenWiresEachDriverAndDoctorProbes(t *testing.T) {
	var hits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.Method+" "+r.URL.Path)
		switch {
		case strings.Contains(r.URL.Path, "/instances"):
			_, _ = fmt.Fprint(w, `{"items":[]}`)
		case strings.Contains(r.URL.Path, "resourceGroups"):
			_, _ = fmt.Fprint(w, `{"name":"rg"}`)
		default:
			_, _ = fmt.Fprint(w, `<DescribeRegionsResponse/>`)
		}
	}))
	defer srv.Close()
	cat, _ := catalog.Load("")
	cases := map[string]struct {
		cfg Config
		env map[string]string
		src string
	}{
		"aws":   {Config{Driver: "aws", Region: "eu-west-1", Endpoint: srv.URL + "/", Network: cloudapi.Network{Subnet: "subnet-1"}}, map[string]string{"AWS_ACCESS_KEY_ID": "AK", "AWS_SECRET_ACCESS_KEY": "SK"}, "environment access key"},
		"gcp":   {Config{Driver: "gcp", Account: "proj", Zone: "eu-a", Endpoint: srv.URL, Network: cloudapi.Network{Subnet: "s"}}, map[string]string{"GOOGLE_OAUTH_ACCESS_TOKEN": "t"}, "static access token"},
		"azure": {Config{Driver: "azure", Account: "sub", ResourceGroup: "rg", Region: "westeurope", Endpoint: srv.URL, Network: cloudapi.Network{Subnet: "/s"}}, map[string]string{"AZURE_ACCESS_TOKEN": "t"}, "static access token"},
	}
	for d, tc := range cases {
		tc.cfg.applyDefaults()
		p, err := Open(tc.cfg, OpenOptions{Env: func(k string) string { return tc.env[k] }, Catalog: cat, Projects: []string{"lab"}})
		if err != nil {
			t.Fatalf("%s: %v", d, err)
		}
		if p.Name() != d {
			t.Errorf("name = %s", p.Name())
		}
		if err := p.Health(context.Background()); err != nil {
			t.Errorf("%s health: %v", d, err)
		}
		off := findings(p, false)
		if !strings.HasPrefix(off["cloud-config"], "pass") || !strings.Contains(off["cloud-credentials"], tc.src) || !strings.HasPrefix(off["cloud-probe"], "pass: Live API probe skipped") {
			t.Errorf("%s offline findings = %v", d, off)
		}
		before := len(hits)
		on := findings(p, true)
		if !strings.HasPrefix(on["cloud-probe"], "pass: Read-only probe") || len(hits) != before+1 {
			t.Errorf("%s probe findings = %v hits=%v", d, on, hits[before:])
		}
		for _, v := range off {
			if strings.Contains(v, "SK") && d == "aws" {
				t.Errorf("finding leaks a secret: %s", v)
			}
		}
	}
}

func TestOpenFailsClearly(t *testing.T) {
	cat, _ := catalog.Load("")
	noEnv := func(string) string { return "" }
	good := Config{Driver: "aws", Region: "r", Network: cloudapi.Network{Subnet: "s"}}
	good.applyDefaults()
	if _, err := Open(good, OpenOptions{Env: func(k string) string {
		if k == "AWS_SHARED_CREDENTIALS_FILE" {
			return "/nonexistent/creds"
		}
		return ""
	}, Catalog: cat}); err == nil || !strings.Contains(err.Error(), "no AWS credentials") {
		t.Errorf("missing creds: %v", err)
	}
	bad := good
	bad.Network.Subnet = ""
	if _, err := Open(bad, OpenOptions{Env: noEnv, Catalog: cat}); err == nil || !strings.Contains(err.Error(), "invalid cloud config") {
		t.Errorf("bad config: %v", err)
	}
}

func TestDoctorProbeFailureAndWarnings(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.Reaper.DryRun = true; delete(c.Images, "debian-12") })
	h.api.probeErr = &cloudapi.Error{Kind: cloudapi.KindAuth, Code: "AuthFailure", Message: "arn:aws:iam::123456789012:user/x"}
	f := findings(h.p, true)
	if !strings.HasPrefix(f["cloud-probe"], "fail") || strings.Contains(f["cloud-probe"], "123456789012") {
		t.Errorf("probe = %q", f["cloud-probe"])
	}
	if !strings.HasPrefix(f["cloud-reaper"], "warn") || !strings.HasPrefix(f["cloud-images"], "warn") || !strings.Contains(f["cloud-images"], "debian-12") {
		t.Errorf("findings = %v", f)
	}
	h.p.opt.CredCheck = func(context.Context) error { return fmt.Errorf("no token") }
	if f := findings(h.p, true); !strings.HasPrefix(f["cloud-probe"], "fail: Credentials unavailable") {
		t.Errorf("cred failure = %v", f["cloud-probe"])
	}
	h.p.cfg.Network.Subnet = ""
	if f := findings(h.p, false); !strings.HasPrefix(f["cloud-config"], "fail") {
		t.Errorf("offline config validation = %v", f["cloud-config"])
	}
	h.p.cfg.Reaper.Disabled = true
	if f := findings(h.p, false); !strings.Contains(f["cloud-reaper"], "disabled") {
		t.Errorf("reaper = %v", f["cloud-reaper"])
	}
}

var _ = cred.OSEnv
