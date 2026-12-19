// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Package cloud implements Kryton's public-cloud provider family: one
// Kryton machine is one cloud VM on AWS, GCP or Azure, created through thin
// REST drivers (no cloud SDKs) behind the cloudapi.API interface. The
// provider owns the policy the drivers must not: mandatory TTL, budget
// guardrails, ownership tags, idempotent creates and the expiry/orphan sweep.
package cloud

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/zyvorai/kryton/internal/cloud/cloudapi"
)

// Drivers lists the supported cloud drivers.
var Drivers = []string{"aws", "gcp", "azure"}

// ParseDriver maps a KRYTON_PROVIDER value (aws, gcp, azure or cloud:<driver>)
// to a driver name; ok is false for anything else.
func ParseDriver(provider string) (string, bool) {
	p := strings.ToLower(strings.TrimSpace(provider))
	p = strings.TrimPrefix(p, "cloud:")
	for _, d := range Drivers {
		if p == d {
			return d, true
		}
	}
	return "", false
}

// Size is one machine size preset.
type Size struct {
	CPU          int     `json:"cpu"`
	MemoryMiB    int     `json:"memoryMiB"`
	InstanceType string  `json:"instanceType"`
	HourlyUSD    float64 `json:"hourlyUsd,omitempty"` // operator-supplied estimate; never a built-in default
}

// ReaperConfig tunes the TTL reaper and orphan sweep.
type ReaperConfig struct {
	Disabled            bool `json:"disabled,omitempty"`
	DryRun              bool `json:"dryRun,omitempty"`
	IntervalSeconds     int  `json:"intervalSeconds,omitempty"`     // default 300
	ExpiredGraceMinutes int  `json:"expiredGraceMinutes,omitempty"` // default 10: Kryton's own TTL reconciler goes first
	OrphanGraceMinutes  int  `json:"orphanGraceMinutes,omitempty"`  // default 30
	MaxDeletesPerSweep  int  `json:"maxDeletesPerSweep,omitempty"`  // default 20
	DeleteIntervalMs    int  `json:"deleteIntervalMs,omitempty"`    // default 250
}

// Config is the cloud provider configuration (a JSON file named by
// KRYTON_CLOUD_CONFIG_FILE). Credentials are never part of it.
type Config struct {
	Driver string `json:"driver,omitempty"` // set from KRYTON_PROVIDER when empty
	Region string `json:"region"`
	// Zone is the GCP zone; unused elsewhere.
	Zone string `json:"zone,omitempty"`
	// Account is the GCP project id or the Azure subscription id; unused on AWS.
	Account       string `json:"account,omitempty"`
	ResourceGroup string `json:"resourceGroup,omitempty"` // Azure
	// Endpoint overrides the cloud API base URL (tests, private endpoints).
	Endpoint string `json:"endpoint,omitempty"`
	// Owner is stamped as zyvor-owner and filtered on, so several Kryton
	// installs can share one account without touching each other's machines.
	Owner string `json:"owner,omitempty"`

	MaxTTLMinutes          int     `json:"maxTtlMinutes,omitempty"`          // default 1440
	MaxMachines            int     `json:"maxMachines,omitempty"`            // default 5
	MaxVCPU                int     `json:"maxVcpu,omitempty"`                // default 16
	MaxDiskGiB             int     `json:"maxDiskGiB,omitempty"`             // default 100
	MaxSnapshotsPerMachine int     `json:"maxSnapshotsPerMachine,omitempty"` // default 5
	MaxHourlyCostUSD       float64 `json:"maxHourlyCostUsd,omitempty"`       // 0 disables; needs hourlyUsd on every size

	Network cloudapi.Network             `json:"network"`
	Sizes   map[string]Size              `json:"sizes,omitempty"`
	Images  map[string]cloudapi.ImageRef `json:"images,omitempty"`
	Reaper  ReaperConfig                 `json:"reaper,omitempty"`
}

// LoadConfig reads and strictly parses a config file, then applies defaults.
func LoadConfig(path, driver string) (Config, error) {
	var c Config
	if path != "" {
		// #nosec G304 -- operator configuration path
		b, err := os.ReadFile(path)
		if err != nil {
			return Config{}, fmt.Errorf("read cloud config: %w", err)
		}
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&c); err != nil {
			return Config{}, fmt.Errorf("parse cloud config: %w", err)
		}
	}
	if c.Driver != "" && driver != "" && c.Driver != driver {
		return Config{}, fmt.Errorf("cloud config driver %q does not match KRYTON_PROVIDER %q", c.Driver, driver)
	}
	if driver != "" {
		c.Driver = driver
	}
	c.applyDefaults()
	return c, nil
}

func (c *Config) applyDefaults() {
	if c.MaxTTLMinutes == 0 {
		c.MaxTTLMinutes = 1440
	}
	if c.MaxMachines == 0 {
		c.MaxMachines = 5
	}
	if c.MaxVCPU == 0 {
		c.MaxVCPU = 16
	}
	if c.MaxDiskGiB == 0 {
		c.MaxDiskGiB = 100
	}
	if c.MaxSnapshotsPerMachine == 0 {
		c.MaxSnapshotsPerMachine = 5
	}
	r := &c.Reaper
	if r.IntervalSeconds == 0 {
		r.IntervalSeconds = 300
	}
	if r.ExpiredGraceMinutes == 0 {
		r.ExpiredGraceMinutes = 10
	}
	if r.OrphanGraceMinutes == 0 {
		r.OrphanGraceMinutes = 30
	}
	if r.MaxDeletesPerSweep == 0 {
		r.MaxDeletesPerSweep = 20
	}
	if r.DeleteIntervalMs == 0 {
		r.DeleteIntervalMs = 250
	}
	sizes := DefaultSizes(c.Driver)
	for k, v := range c.Sizes {
		sizes[strings.ToLower(k)] = v
	}
	c.Sizes = sizes
	images := DefaultImages(c.Driver)
	for k, v := range c.Images {
		images[k] = v
	}
	c.Images = images
}

var ownerRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

// Validate checks the config offline and returns every problem found.
func (c Config) Validate() error {
	var p []string
	add := func(f string, a ...any) { p = append(p, fmt.Sprintf(f, a...)) }
	switch c.Driver {
	case "aws":
		if c.Region == "" {
			add("region is required")
		}
		if c.Network.Subnet == "" {
			add("network.subnet (subnet id) is required: Kryton never launches into a default VPC")
		}
	case "gcp":
		if c.Account == "" {
			add("account (GCP project id) is required")
		}
		if c.Zone == "" {
			add("zone is required")
		}
		if c.Network.Subnet == "" && c.Network.Network == "" {
			add("network.network or network.subnet is required")
		}
	case "azure":
		if c.Account == "" {
			add("account (subscription id) is required")
		}
		if c.ResourceGroup == "" {
			add("resourceGroup is required (use a dedicated group: the sweep lists it)")
		}
		if c.Region == "" {
			add("region is required")
		}
		if c.Network.Subnet == "" {
			add("network.subnet (subnet resource id) is required")
		}
		if c.Network.PublicIP {
			add("network.publicIp is not supported by the azure driver")
		}
	default:
		add("driver must be one of %s", strings.Join(Drivers, "|"))
	}
	if c.Owner != "" && !ownerRe.MatchString(c.Owner) {
		add("owner must be lowercase letters, digits and dashes (max 41)")
	}
	if c.MaxTTLMinutes < 1 || c.MaxTTLMinutes > 43200 {
		add("maxTtlMinutes must be between 1 and 43200")
	}
	if c.MaxMachines < 1 || c.MaxVCPU < 1 || c.MaxDiskGiB < 16 || c.MaxSnapshotsPerMachine < 0 || c.MaxHourlyCostUSD < 0 {
		add("maxMachines, maxVcpu, maxDiskGiB (>=16) and maxSnapshotsPerMachine must be positive; maxHourlyCostUsd must not be negative")
	}
	if len(c.Sizes) == 0 {
		add("at least one size preset is required")
	}
	names := make([]string, 0, len(c.Sizes))
	for n := range c.Sizes {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		s := c.Sizes[n]
		if s.CPU < 1 || s.MemoryMiB < 512 || s.InstanceType == "" {
			add("size %q needs cpu>=1, memoryMiB>=512 and instanceType", n)
		}
		if c.MaxHourlyCostUSD > 0 && s.HourlyUSD <= 0 {
			add("size %q needs hourlyUsd because maxHourlyCostUsd is set", n)
		}
		if s.HourlyUSD < 0 {
			add("size %q has a negative hourlyUsd", n)
		}
	}
	ids := make([]string, 0, len(c.Images))
	for id := range c.Images {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if err := checkImageRef(c.Driver, c.Images[id]); err != nil {
			add("image %q: %v", id, err)
		}
	}
	r := c.Reaper
	if r.IntervalSeconds < 10 || r.ExpiredGraceMinutes < 0 || r.OrphanGraceMinutes < 1 || r.MaxDeletesPerSweep < 1 || r.DeleteIntervalMs < 0 {
		add("reaper: intervalSeconds>=10, orphanGraceMinutes>=1, maxDeletesPerSweep>=1 and non-negative grace and interval are required")
	}
	if len(p) > 0 {
		return errors.New(strings.Join(p, "; "))
	}
	return nil
}

func checkImageRef(driver string, r cloudapi.ImageRef) error {
	switch driver {
	case "aws":
		if r.ID == "" && (r.Owner == "" || r.NamePattern == "") {
			return errors.New("needs id, or owner with namePattern")
		}
	case "gcp":
		if r.ID == "" && !strings.HasPrefix(r.Family, "projects/") {
			return errors.New("needs id, or family as projects/<project>/global/images/family/<family>")
		}
	case "azure":
		if r.ID == "" && (r.Publisher == "" || r.Offer == "" || r.SKU == "") {
			return errors.New("needs id, or publisher, offer and sku")
		}
	}
	return nil
}

func (c Config) reaperInterval() time.Duration {
	return time.Duration(c.Reaper.IntervalSeconds) * time.Second
}
