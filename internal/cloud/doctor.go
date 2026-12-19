// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package cloud

import (
	"context"
	"fmt"
	"sort"

	"github.com/zyvorai/kryton/internal/model"
)

// DoctorFindings implements the doctor's provider-specific hook. Without
// probe it only inspects configuration; with probe it also obtains
// credentials and makes one harmless read-only call to the cloud.
func (p *Provider) DoctorFindings(ctx context.Context, probe bool) []model.DoctorFinding {
	var out []model.DoctorFinding
	add := func(check, status, msg, hint string) {
		out = append(out, model.DoctorFinding{Check: check, Status: status, Message: msg, Hint: hint})
	}
	if err := p.cfg.Validate(); err != nil {
		add("cloud-config", "fail", err.Error(), "Fix the file named by KRYTON_CLOUD_CONFIG_FILE (see docs/PROVIDERS-CLOUD.md)")
	} else {
		add("cloud-config", "pass", fmt.Sprintf("%s config is valid (region %q)", p.Name(), p.cfg.Region), "")
	}
	if p.opt.CredSource != "" {
		add("cloud-credentials", "pass", "Credential source: "+p.opt.CredSource, "")
	} else {
		add("cloud-credentials", "warn", "Credential source is unknown", "")
	}
	add("cloud-guardrails", "pass", fmt.Sprintf("Limits: %d machines, %d vCPU, %d GiB disk, TTL at most %d minutes%s", p.cfg.MaxMachines, p.cfg.MaxVCPU, p.cfg.MaxDiskGiB, p.cfg.MaxTTLMinutes, costNote(p.cfg)), "")
	var unmapped []string
	if p.opt.Catalog != nil {
		for _, id := range []string{"ubuntu-22.04", "ubuntu-24.04", "debian-12"} {
			if _, ok := p.cfg.Images[id]; !ok {
				unmapped = append(unmapped, id)
			}
		}
	}
	sort.Strings(unmapped)
	if len(unmapped) > 0 {
		add("cloud-images", "warn", fmt.Sprintf("No %s image for: %v", p.Name(), unmapped), "Add them under \"images\" in the cloud config")
	} else {
		add("cloud-images", "pass", fmt.Sprintf("%d template images are mapped; Windows templates are not supported on public clouds", len(p.cfg.Images)), "")
	}
	switch {
	case p.cfg.Reaper.Disabled:
		add("cloud-reaper", "warn", "The cloud reaper is disabled", "Expired and orphaned VMs keep costing money if Kryton's TTL reconciler misses them")
	case p.cfg.Reaper.DryRun:
		add("cloud-reaper", "warn", "The cloud reaper is in dry-run mode: it logs but deletes nothing", "Set reaper.dryRun to false once the logged actions look right")
	default:
		add("cloud-reaper", "pass", fmt.Sprintf("Reaper runs every %ds (cap %d deletions per pass)", p.cfg.Reaper.IntervalSeconds, p.cfg.Reaper.MaxDeletesPerSweep), "")
	}
	if !probe {
		add("cloud-probe", "pass", "Live API probe skipped (offline checks only)", "Run the doctor with probe=1 (krytonctl doctor --probe) to call the cloud")
		return out
	}
	if p.opt.CredCheck != nil {
		if err := p.opt.CredCheck(ctx); err != nil {
			add("cloud-probe", "fail", "Credentials unavailable: "+err.Error(), "Check the environment or credential file named in docs/PROVIDERS-CLOUD.md")
			return out
		}
	}
	if err := p.api.Probe(ctx); err != nil {
		add("cloud-probe", "fail", "Read-only probe failed: "+mapErr(err).Error(), "Check region, account and the provider's role")
	} else {
		add("cloud-probe", "pass", "Read-only probe of the "+p.Name()+" API succeeded", "")
	}
	return out
}

func costNote(c Config) string {
	if c.MaxHourlyCostUSD > 0 {
		return fmt.Sprintf(", estimated cost at most %g USD per hour", c.MaxHourlyCostUSD)
	}
	return ", no cost ceiling configured"
}
