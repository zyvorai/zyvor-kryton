// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package cloud

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/zyvorai/kryton/internal/cloud/cloudapi"
)

func tagged(h *harness, id, tenant string, expires time.Time, age time.Duration) *cloudapi.Instance {
	in := &cloudapi.Instance{ID: id, State: cloudapi.StateRunning, Launched: h.now.Add(-age), Tags: map[string]string{
		cloudapi.TagCreatedBy: "kryton", cloudapi.TagTenant: tenant, cloudapi.TagID: "m-" + id, cloudapi.TagExpires: expires.Format(time.RFC3339)}}
	h.api.insts = append(h.api.insts, in)
	return in
}

func ids(rep SweepReport) string {
	var out []string
	for _, a := range rep.Actions {
		out = append(out, a.Kind+":"+a.ID)
	}
	return strings.Join(out, ",")
}

func TestSweepDeletesExpiredAfterGraceOnly(t *testing.T) {
	h := newHarness(t, nil)
	tagged(h, "fresh", "lab", h.now.Add(time.Hour), time.Hour)
	tagged(h, "just-expired", "lab", h.now.Add(-2*time.Minute), time.Hour) // inside the 10 minute grace: Kryton's own reconciler goes first
	tagged(h, "expired", "lab", h.now.Add(-11*time.Minute), 3*time.Hour)
	rep, err := h.p.Sweep(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ids(rep) != "instance:expired" || rep.Deleted != 1 || rep.Actions[0].Reason != "expired" || !rep.Actions[0].Deleted {
		t.Fatalf("report = %+v", rep)
	}
	if len(h.api.terminate) != 1 || h.api.terminate[0] != "expired" {
		t.Fatalf("terminated %v", h.api.terminate)
	}
}

func TestSweepIsIdempotent(t *testing.T) {
	h := newHarness(t, nil)
	tagged(h, "old", "lab", h.now.Add(-time.Hour), 5*time.Hour)
	rep1, _ := h.p.Sweep(context.Background())
	rep2, _ := h.p.Sweep(context.Background())
	if rep1.Deleted != 1 || len(rep2.Actions) != 0 || len(h.api.terminate) != 1 {
		t.Fatalf("second pass must find nothing: %+v %+v terminate=%v", rep1, rep2, h.api.terminate)
	}
}

func TestSweepOrphansNeedGraceAndOwnershipTag(t *testing.T) {
	h := newHarness(t, nil)
	noExpiry := tagged(h, "no-expiry", "lab", h.now, 2*time.Hour)
	delete(noExpiry.Tags, cloudapi.TagExpires)
	badExpiry := tagged(h, "bad-expiry", "lab", h.now, 2*time.Hour)
	badExpiry.Tags[cloudapi.TagExpires] = "tomorrow"
	noID := tagged(h, "no-id", "lab", h.now.Add(time.Hour), 2*time.Hour)
	delete(noID.Tags, cloudapi.TagID)
	young := tagged(h, "young-orphan", "lab", h.now, 5*time.Minute)
	delete(young.Tags, cloudapi.TagExpires)
	h.api.insts = append(h.api.insts, &cloudapi.Instance{ID: "not-ours", State: cloudapi.StateRunning, Launched: h.now.Add(-9 * time.Hour), Tags: map[string]string{"Name": "pet"}})
	rep, _ := h.p.Sweep(context.Background())
	if got := ids(rep); got != "instance:no-expiry,instance:bad-expiry,instance:no-id" {
		t.Fatalf("actions = %s", got)
	}
	for _, a := range rep.Actions {
		if !strings.HasPrefix(a.Reason, "orphan") {
			t.Errorf("reason = %q", a.Reason)
		}
	}
	for _, id := range h.api.terminate {
		if id == "young-orphan" || id == "not-ours" {
			t.Errorf("deleted %s", id)
		}
	}
}

func TestSweepLeavesOtherTenantsAndOwners(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.Owner = "mine" })
	a := tagged(h, "mine-expired", "lab", h.now.Add(-time.Hour), 5*time.Hour)
	a.Tags[cloudapi.TagOwner] = "mine"
	b := tagged(h, "theirs-expired", "lab", h.now.Add(-time.Hour), 5*time.Hour)
	b.Tags[cloudapi.TagOwner] = "theirs"
	c := tagged(h, "foreign-tenant", "someone-elses-project", h.now.Add(-time.Hour), 5*time.Hour)
	c.Tags[cloudapi.TagOwner] = "mine"
	rep, _ := h.p.Sweep(context.Background())
	if ids(rep) != "instance:mine-expired" {
		t.Fatalf("actions = %s", ids(rep))
	}
}

func TestSweepDryRunDeletesNothing(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.Reaper.DryRun = true })
	tagged(h, "old", "lab", h.now.Add(-time.Hour), 5*time.Hour)
	rep, err := h.p.Sweep(context.Background())
	if err != nil || !rep.DryRun || len(rep.Actions) != 1 || rep.Actions[0].Deleted || rep.Deleted != 0 || len(h.api.terminate) != 0 {
		t.Fatalf("%+v %v terminate=%v", rep, err, h.api.terminate)
	}
	live, _ := h.p.SweepWith(context.Background(), false)
	if live.Deleted != 1 || len(h.api.terminate) != 1 {
		t.Fatalf("explicit live sweep: %+v", live)
	}
}

func TestSweepIsRateLimited(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.Reaper.MaxDeletesPerSweep = 2; c.Reaper.DeleteIntervalMs = 250 })
	for i := 0; i < 5; i++ {
		tagged(h, fmt.Sprintf("old-%d", i), "lab", h.now.Add(-time.Hour), time.Duration(10-i)*time.Hour)
	}
	rep, _ := h.p.Sweep(context.Background())
	if rep.Deleted != 2 || rep.Deferred != 3 || len(h.sleeps) != 2 || h.sleeps[0] != 250*time.Millisecond {
		t.Fatalf("deleted=%d deferred=%d sleeps=%v", rep.Deleted, rep.Deferred, h.sleeps)
	}
	if ids(rep) != "instance:old-0,instance:old-1" {
		t.Errorf("oldest first expected: %s", ids(rep))
	}
	rep, _ = h.p.Sweep(context.Background())
	if rep.Deleted != 2 || rep.Deferred != 1 {
		t.Fatalf("next pass resumes: %+v", rep)
	}
}

func TestSweepBacksOffWhenThrottled(t *testing.T) {
	h := newHarness(t, nil)
	tagged(h, "a", "lab", h.now.Add(-time.Hour), 5*time.Hour)
	tagged(h, "b", "lab", h.now.Add(-time.Hour), 4*time.Hour)
	h.api.termErr = &cloudapi.Error{Kind: cloudapi.KindThrottled, Code: "RequestLimitExceeded"}
	rep, _ := h.p.Sweep(context.Background())
	if rep.Failed != 1 || rep.Deferred != 1 || rep.Deleted != 0 || rep.Actions[0].Error == "" {
		t.Fatalf("%+v", rep)
	}
}

func TestSweepSnapshots(t *testing.T) {
	h := newHarness(t, nil)
	live := tagged(h, "alive", "lab", h.now.Add(time.Hour), time.Hour)
	gone := tagged(h, "expired-vm", "lab", h.now.Add(-time.Hour), 5*time.Hour)
	snap := func(id, machine string, expires time.Time, age time.Duration) {
		h.api.snaps = append(h.api.snaps, &cloudapi.Snapshot{ID: id, Created: h.now.Add(-age), Tags: map[string]string{
			cloudapi.TagCreatedBy: "kryton", cloudapi.TagTenant: "lab", cloudapi.TagID: machine, cloudapi.TagExpires: expires.Format(time.RFC3339)}})
	}
	snap("keep", live.Tags[cloudapi.TagID], h.now.Add(time.Hour), time.Hour)
	snap("expired-snap", live.Tags[cloudapi.TagID], h.now.Add(-time.Hour), 5*time.Hour)
	snap("of-expired-machine", gone.Tags[cloudapi.TagID], h.now.Add(-time.Hour), 5*time.Hour)
	snap("orphan", "m-vanished", h.now.Add(time.Hour), 2*time.Hour)
	snap("young-orphan", "m-vanished", h.now.Add(time.Hour), 5*time.Minute)
	rep, _ := h.p.Sweep(context.Background())
	got := ids(rep)
	for _, want := range []string{"instance:expired-vm", "snapshot:expired-snap", "snapshot:of-expired-machine", "snapshot:orphan"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
	for _, bad := range []string{"snapshot:keep", "snapshot:young-orphan", "instance:alive"} {
		if strings.Contains(got, bad) {
			t.Errorf("must keep %s: %s", bad, got)
		}
	}
	if !strings.HasPrefix(got, "instance:") {
		t.Errorf("machines must go before their snapshots: %s", got)
	}
}

func TestSweepSkipsTerminatingAndPropagatesListErrors(t *testing.T) {
	h := newHarness(t, nil)
	in := tagged(h, "dying", "lab", h.now.Add(-time.Hour), 5*time.Hour)
	in.State = cloudapi.StateTerminating
	if rep, _ := h.p.Sweep(context.Background()); len(rep.Actions) != 0 {
		t.Fatalf("%+v", rep)
	}
	h.api.listErr = &cloudapi.Error{Kind: cloudapi.KindAuth, Code: "AuthFailure"}
	if _, err := h.p.Sweep(context.Background()); err == nil {
		t.Fatal("list failure must surface")
	}
}

func TestRunReaperDisabledReturns(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.Reaper.Disabled = true })
	done := make(chan struct{})
	go func() { h.p.RunReaper(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("disabled reaper must return immediately")
	}
}

func TestRunReaperStopsOnCancel(t *testing.T) {
	h := newHarness(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.p.RunReaper(ctx); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("reaper ignored cancellation")
	}
}
