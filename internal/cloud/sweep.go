// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package cloud

import (
	"context"
	"slices"
	"sort"
	"time"

	"github.com/zyvorai/kryton/internal/cloud/cloudapi"
)

// SweepAction is one decision of a sweep pass.
type SweepAction struct {
	Kind      string `json:"kind"` // instance | snapshot
	ID        string `json:"id"`
	MachineID string `json:"machineId,omitempty"`
	Reason    string `json:"reason"` // expired | orphan: ...
	Deleted   bool   `json:"deleted"`
	Error     string `json:"error,omitempty"`
}

// SweepReport summarises one pass. Deferred counts candidates left for the
// next pass because the per-sweep delete cap was reached.
type SweepReport struct {
	DryRun   bool          `json:"dryRun"`
	Examined int           `json:"examined"`
	Actions  []SweepAction `json:"actions"`
	Deleted  int           `json:"deleted"`
	Failed   int           `json:"failed"`
	Deferred int           `json:"deferred"`
}

// Sweep runs one reaper pass using the configured dry-run setting.
func (p *Provider) Sweep(ctx context.Context) (SweepReport, error) {
	return p.SweepWith(ctx, p.cfg.Reaper.DryRun)
}

// SweepWith lists everything tagged created-by=kryton (and owner, if set),
// deletes expired machines and orphans, and returns what it did. It is
// idempotent (already-terminating machines are skipped, deletes tolerate
// not-found), rate limited (a per-pass cap and a pause between deletes) and
// never touches resources without the created-by tag or of other tenants.
func (p *Provider) SweepWith(ctx context.Context, dryRun bool) (SweepReport, error) {
	p.sweep.Lock()
	defer p.sweep.Unlock()
	rep := SweepReport{DryRun: dryRun, Actions: []SweepAction{}}
	now := p.clock().UTC()
	instances, err := p.api.List(ctx, p.baseTags(""))
	if err != nil {
		return rep, mapErr(err)
	}
	snaps, err := p.api.ListSnapshots(ctx, p.baseTags(""))
	if err != nil {
		return rep, mapErr(err)
	}
	rep.Examined = len(instances) + len(snaps)

	live := map[string]bool{}
	for _, in := range instances {
		if in.State.Live() && in.State != cloudapi.StateTerminating {
			live[in.Tags[cloudapi.TagID]] = true
		}
	}
	type cand struct {
		inst   *cloudapi.Instance
		snap   *cloudapi.Snapshot
		reason string
		when   time.Time
	}
	var cands []cand
	for i := range instances {
		in := instances[i]
		if !in.State.Live() || in.State == cloudapi.StateTerminating {
			continue
		}
		if r := p.reapReason(in.Tags, in.Launched, now); r != "" {
			cands = append(cands, cand{inst: &in, reason: r, when: in.Launched})
		}
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].when.Before(cands[j].when) })
	for i := range snaps {
		s := snaps[i]
		r := p.reapReason(s.Tags, s.Created, now)
		if r == "" && s.Tags[cloudapi.TagID] != "" && !live[s.Tags[cloudapi.TagID]] && p.ownTenant(s.Tags) && now.Sub(s.Created) >= p.orphanGrace() {
			r = "orphan: source machine no longer exists"
		}
		if r != "" {
			cands = append(cands, cand{snap: &s, reason: r, when: s.Created})
		}
	}

	deleted := 0
	deletedMachines := map[string]bool{}
	stop := false
	handle := func(c cand) {
		if stop {
			rep.Deferred++
			return
		}
		a := SweepAction{Reason: c.reason}
		if c.inst != nil {
			a.Kind, a.ID, a.MachineID = "instance", c.inst.ID, c.inst.Tags[cloudapi.TagID]
		} else {
			a.Kind, a.ID, a.MachineID = "snapshot", c.snap.ID, c.snap.Tags[cloudapi.TagID]
		}
		if deleted >= p.cfg.Reaper.MaxDeletesPerSweep {
			rep.Deferred++
			return
		}
		deleted++
		if dryRun {
			rep.Actions = append(rep.Actions, a)
			if c.inst != nil {
				deletedMachines[a.MachineID] = true
			}
			p.log.Info("cloud sweep (dry run): would delete", "kind", a.Kind, "id", a.ID, "reason", a.Reason)
			return
		}
		var err error
		if c.inst != nil {
			err = p.api.Terminate(ctx, *c.inst)
		} else {
			err = p.api.DeleteSnapshot(ctx, *c.snap)
		}
		if err != nil {
			a.Error = mapErr(err).Error()
			rep.Failed++
			if cloudapi.IsKind(err, cloudapi.KindThrottled) || ctx.Err() != nil {
				stop = true // back off; the next pass resumes
			}
			p.log.Warn("cloud sweep delete failed", "kind", a.Kind, "id", a.ID, "error", a.Error)
		} else {
			a.Deleted = true
			rep.Deleted++
			if c.inst != nil {
				deletedMachines[a.MachineID] = true
			}
			p.log.Info("cloud sweep deleted", "kind", a.Kind, "id", a.ID, "reason", a.Reason)
		}
		rep.Actions = append(rep.Actions, a)
		if d := time.Duration(p.cfg.Reaper.DeleteIntervalMs) * time.Millisecond; d > 0 && !stop {
			if err := p.pause(ctx, d); err != nil {
				stop = true
			}
		}
	}
	// Machines first, so their snapshots can follow in the same pass.
	for _, c := range cands {
		if c.inst != nil {
			handle(c)
		}
	}
	for _, c := range cands {
		if c.snap != nil {
			handle(c)
		}
	}
	return rep, nil
}

func (p *Provider) pause(ctx context.Context, d time.Duration) error {
	if p.opt.Sleep != nil {
		return p.opt.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (p *Provider) orphanGrace() time.Duration {
	return time.Duration(p.cfg.Reaper.OrphanGraceMinutes) * time.Minute
}

func (p *Provider) ownTenant(tags map[string]string) bool {
	return len(p.opt.Projects) == 0 || slices.Contains(p.opt.Projects, tags[cloudapi.TagTenant])
}

// reapReason decides whether a tagged resource must go: "" means keep.
func (p *Provider) reapReason(tags map[string]string, born, now time.Time) string {
	exp, err := time.Parse(time.RFC3339, tags[cloudapi.TagExpires])
	if tags[cloudapi.TagID] == "" || tags[cloudapi.TagTenant] == "" || err != nil {
		if now.Sub(born) >= p.orphanGrace() {
			return "orphan: missing or invalid ownership tags"
		}
		return ""
	}
	if !p.ownTenant(tags) {
		return ""
	}
	if now.Sub(exp) >= time.Duration(p.cfg.Reaper.ExpiredGraceMinutes)*time.Minute {
		return "expired"
	}
	return ""
}

// RunReaper sweeps every Reaper.IntervalSeconds until ctx ends.
func (p *Provider) RunReaper(ctx context.Context) {
	if p.cfg.Reaper.Disabled {
		p.log.Warn("cloud reaper is disabled; only Kryton's own TTL reconciler removes expired machines")
		return
	}
	t := time.NewTimer(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		rep, err := p.Sweep(ctx)
		if err != nil {
			p.log.Warn("cloud sweep failed", "error", err)
		} else if len(rep.Actions) > 0 || rep.Deferred > 0 {
			p.log.Info("cloud sweep finished", "dryRun", rep.DryRun, "examined", rep.Examined, "deleted", rep.Deleted, "failed", rep.Failed, "deferred", rep.Deferred)
		}
		t.Reset(p.cfg.reaperInterval())
	}
}
