// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package cloud

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zyvorai/kryton/internal/cloud/cloudapi"
)

func writeCfg(t *testing.T, s string) string {
	p := filepath.Join(t.TempDir(), "cloud.json")
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadConfigDefaultsAndMerge(t *testing.T) {
	p := writeCfg(t, `{"region":"eu-west-1","network":{"subnet":"subnet-1"},"maxMachines":3,
	  "sizes":{"Small":{"cpu":2,"memoryMiB":4096,"instanceType":"t3a.medium","hourlyUsd":0.03}},
	  "images":{"rocky-9":{"id":"ami-1"}}}`)
	c, err := LoadConfig(p, "aws")
	if err != nil {
		t.Fatal(err)
	}
	if c.MaxMachines != 3 || c.MaxVCPU != 16 || c.MaxTTLMinutes != 1440 || c.MaxDiskGiB != 100 || c.Reaper.IntervalSeconds != 300 || c.Reaper.OrphanGraceMinutes != 30 || c.Reaper.MaxDeletesPerSweep != 20 {
		t.Errorf("defaults = %+v", c)
	}
	if c.Sizes["small"].InstanceType != "t3a.medium" || c.Sizes["medium"].InstanceType != "m5.xlarge" {
		t.Errorf("sizes = %+v", c.Sizes)
	}
	if c.Images["rocky-9"].ID != "ami-1" || c.Images["debian-12"].Owner == "" {
		t.Errorf("images = %+v", c.Images)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestLoadConfigErrors(t *testing.T) {
	if _, err := LoadConfig(writeCfg(t, `{"region":"x","bogus":1}`), "aws"); err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Errorf("unknown fields must be rejected: %v", err)
	}
	if _, err := LoadConfig(writeCfg(t, `{"driver":"gcp"}`), "aws"); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Errorf("driver mismatch: %v", err)
	}
	if _, err := LoadConfig(filepath.Join(t.TempDir(), "missing.json"), "aws"); err == nil {
		t.Error("missing file")
	}
	if _, err := LoadConfig(writeCfg(t, `{`), "aws"); err == nil {
		t.Error("bad json")
	}
}

func TestValidateTable(t *testing.T) {
	good := map[string]Config{
		"aws":   {Driver: "aws", Region: "r", Network: cloudapi.Network{Subnet: "subnet-1"}},
		"gcp":   {Driver: "gcp", Region: "r", Zone: "r-a", Account: "p", Network: cloudapi.Network{Subnet: "projects/p/regions/r/subnetworks/s"}},
		"azure": {Driver: "azure", Region: "westeurope", Account: "sub", ResourceGroup: "rg", Network: cloudapi.Network{Subnet: "/subscriptions/x/subnets/y"}},
	}
	for d, c := range good {
		c.applyDefaults()
		if err := c.Validate(); err != nil {
			t.Errorf("%s: %v", d, err)
		}
	}
	bad := map[string]func(*Config){
		"aws no subnet":   func(c *Config) { *c = good["aws"]; c.Network.Subnet = "" },
		"aws no region":   func(c *Config) { *c = good["aws"]; c.Region = "" },
		"gcp no zone":     func(c *Config) { *c = good["gcp"]; c.Zone = "" },
		"gcp no project":  func(c *Config) { *c = good["gcp"]; c.Account = "" },
		"azure no group":  func(c *Config) { *c = good["azure"]; c.ResourceGroup = "" },
		"azure public ip": func(c *Config) { *c = good["azure"]; c.Network.PublicIP = true },
		"unknown driver":  func(c *Config) { *c = good["aws"]; c.Driver = "oracle" },
		"ttl too big":     func(c *Config) { *c = good["aws"]; c.MaxTTLMinutes = 50000 },
		"bad owner":       func(c *Config) { *c = good["aws"]; c.Owner = "Prod Team" },
		"bad size":        func(c *Config) { *c = good["aws"]; c.Sizes = map[string]Size{"x": {CPU: 0}} },
		"bad aws image":   func(c *Config) { *c = good["aws"]; c.Images = map[string]cloudapi.ImageRef{"x": {Owner: "1"}} },
		"bad gcp image":   func(c *Config) { *c = good["gcp"]; c.Images = map[string]cloudapi.ImageRef{"x": {Family: "ubuntu"}} },
		"bad azure image": func(c *Config) { *c = good["azure"]; c.Images = map[string]cloudapi.ImageRef{"x": {Publisher: "p"}} },
		"negative price": func(c *Config) {
			*c = good["aws"]
			c.Sizes = map[string]Size{"x": {CPU: 1, MemoryMiB: 1024, InstanceType: "t", HourlyUSD: -1}}
		},
		"reaper interval small": func(c *Config) { *c = good["aws"]; c.Reaper.IntervalSeconds = 1 },
	}
	for name, mod := range bad {
		var c Config
		mod(&c)
		c.applyDefaults()
		if err := c.Validate(); err == nil {
			t.Errorf("%s: expected a validation error", name)
		}
	}
}
