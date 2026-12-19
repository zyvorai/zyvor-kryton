// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package cloud

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zyvorai/kryton/internal/catalog"
	"github.com/zyvorai/kryton/internal/cloud/cloudapi"
	"github.com/zyvorai/kryton/internal/model"
	"github.com/zyvorai/kryton/internal/provider"
)

// fakeAPI is an in-memory cloudapi.API with the same tag-filter semantics as the real drivers.
type fakeAPI struct {
	mu        sync.Mutex
	insts     []*cloudapi.Instance
	snaps     []*cloudapi.Snapshot
	seq       int
	launches  int
	tokens    map[string]*cloudapi.Instance
	lastReq   cloudapi.LaunchRequest
	terminate []string
	deletedS  []string
	launchErr error
	listErr   error
	termErr   error
	probeErr  error
}

func newFakeAPI() *fakeAPI { return &fakeAPI{tokens: map[string]*cloudapi.Instance{}} }

func (f *fakeAPI) Name() string { return "aws" }
func (f *fakeAPI) Probe(context.Context) error {
	return f.probeErr
}

func tagsMatch(have, want map[string]string) bool {
	for k, v := range want {
		if have[k] != v {
			return false
		}
	}
	return true
}

func (f *fakeAPI) Launch(_ context.Context, r cloudapi.LaunchRequest) (cloudapi.Instance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.launchErr != nil {
		return cloudapi.Instance{}, f.launchErr
	}
	f.lastReq = r
	if in, ok := f.tokens[r.Token]; ok {
		return *in, nil
	}
	f.launches++
	f.seq++
	in := &cloudapi.Instance{ID: fmt.Sprintf("i-%03d", f.seq), Name: r.Name, State: cloudapi.StatePending, Tags: copyTags(r.Tags), Launched: time.Now(), Type: r.InstanceType, RootDisk: fmt.Sprintf("vol-%03d", f.seq)}
	f.insts = append(f.insts, in)
	f.tokens[r.Token] = in
	return *in, nil
}

func copyTags(m map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

func (f *fakeAPI) List(_ context.Context, tags map[string]string) ([]cloudapi.Instance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []cloudapi.Instance
	for _, in := range f.insts {
		if in.State != cloudapi.StateTerminated && tagsMatch(in.Tags, tags) {
			out = append(out, *in)
		}
	}
	return out, nil
}
func (f *fakeAPI) set(id string, s cloudapi.State) {
	for _, in := range f.insts {
		if in.ID == id {
			in.State = s
		}
	}
}
func (f *fakeAPI) Start(_ context.Context, i cloudapi.Instance) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.set(i.ID, cloudapi.StatePending)
	return nil
}
func (f *fakeAPI) Stop(_ context.Context, i cloudapi.Instance) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.set(i.ID, cloudapi.StateStopping)
	return nil
}
func (f *fakeAPI) Terminate(_ context.Context, i cloudapi.Instance) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.termErr != nil {
		return f.termErr
	}
	f.terminate = append(f.terminate, i.ID)
	f.set(i.ID, cloudapi.StateTerminating)
	return nil
}
func (f *fakeAPI) CreateSnapshot(_ context.Context, i cloudapi.Instance, name string, tags map[string]string) (cloudapi.Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := &cloudapi.Snapshot{ID: fmt.Sprintf("snap-%03d", len(f.snaps)+1), Name: name, State: "pending", Created: time.Now(), Tags: copyTags(tags)}
	f.snaps = append(f.snaps, s)
	return *s, nil
}
func (f *fakeAPI) ListSnapshots(_ context.Context, tags map[string]string) ([]cloudapi.Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []cloudapi.Snapshot
	for _, s := range f.snaps {
		if tagsMatch(s.Tags, tags) {
			out = append(out, *s)
		}
	}
	return out, nil
}
func (f *fakeAPI) DeleteSnapshot(_ context.Context, s cloudapi.Snapshot) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletedS = append(f.deletedS, s.ID)
	for i, x := range f.snaps {
		if x.ID == s.ID {
			f.snaps = append(f.snaps[:i], f.snaps[i+1:]...)
			break
		}
	}
	return nil
}

type harness struct {
	p      *Provider
	api    *fakeAPI
	now    time.Time
	sleeps []time.Duration
}

func baseConfig() Config {
	c := Config{Driver: "aws", Region: "eu-west-1", Network: cloudapi.Network{Subnet: "subnet-1", SecurityGroups: []string{"sg-1"}}}
	c.applyDefaults()
	return c
}

func newHarness(t *testing.T, mod func(*Config)) *harness {
	t.Helper()
	cfg := baseConfig()
	if mod != nil {
		mod(&cfg)
	}
	cat, err := catalog.Load("")
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{api: newFakeAPI(), now: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)}
	h.p = New(cfg, h.api, Options{Catalog: cat, Clock: func() time.Time { return h.now }, Projects: []string{"lab", "dev"},
		Sleep: func(_ context.Context, d time.Duration) error { h.sleeps = append(h.sleeps, d); return nil }, CredSource: "test"})
	return h
}

func spec(name string) model.MachineSpec {
	return model.MachineSpec{Name: name, Image: "ubuntu-22.04", Compute: model.ComputeSpec{CPU: 2, MemoryMiB: 4096}, Disk: model.DiskSpec{SizeGiB: 30}, TTLMinutes: 60,
		Initialization: &model.Initialization{SSHAuthorizedKeys: []string{"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA test"}}, Labels: map[string]string{"team": "ops"}}
}

func TestParseDriver(t *testing.T) {
	for in, want := range map[string]string{"aws": "aws", "GCP": "gcp", "cloud:azure": "azure", " cloud:aws ": "aws", "": "", "cloud": "", "cloud:oracle": "", "kubevirt": ""} {
		got, ok := ParseDriver(in)
		if got != want || ok != (want != "") {
			t.Errorf("ParseDriver(%q) = %q,%v", in, got, ok)
		}
	}
}

func TestCreateStampsOwnershipTagsAndMapsEverything(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.Owner = "prod" })
	m, err := h.p.Create(context.Background(), "lab", spec("web"))
	if err != nil {
		t.Fatal(err)
	}
	r := h.api.lastReq
	want := map[string]string{
		cloudapi.TagCreatedBy: "kryton", cloudapi.TagTenant: "lab", cloudapi.TagID: m.ID, cloudapi.TagExpires: "2026-06-01T13:00:00Z",
		cloudapi.TagCreated: "2026-06-01T12:00:00Z", cloudapi.TagName: "web", cloudapi.TagImage: "ubuntu-22.04", cloudapi.TagSize: "small",
		cloudapi.TagDisk: "30", cloudapi.TagOwner: "prod", cloudapi.TagLabelPrefix + "team": "ops",
	}
	for k, v := range want {
		if r.Tags[k] != v {
			t.Errorf("tag %s = %q, want %q", k, r.Tags[k], v)
		}
	}
	if r.InstanceType != "t3.medium" || r.DiskGiB != 30 || r.Network.PublicIP || r.Network.Subnet != "subnet-1" || r.Image.Owner != "099720109477" {
		t.Errorf("launch request = %+v", r)
	}
	if !strings.HasPrefix(r.UserData, "#cloud-config") || !strings.Contains(r.UserData, "ssh-ed25519") || r.SSHKey == "" || r.RootUser != "ubuntu" {
		t.Errorf("user data / ssh key not passed: %q", r.UserData)
	}
	if len(r.Token) != 40 || !strings.HasPrefix(r.Name, "web-") || len(r.Name) != len("web-")+8 {
		t.Errorf("token %q name %q", r.Token, r.Name)
	}
	if m.State != model.StateProvisioning || m.Provider != "aws" || m.Project != "lab" || m.ExpiresAt == nil || !m.ExpiresAt.Equal(time.Date(2026, 6, 1, 13, 0, 0, 0, time.UTC)) {
		t.Errorf("machine = %+v", m)
	}
	if m.Spec.TTLMinutes != 60 || m.Spec.Compute.CPU != 2 || m.Spec.Labels["team"] != "ops" || m.Spec.Image != "ubuntu-22.04" {
		t.Errorf("spec = %+v", m.Spec)
	}
}

func TestCreateRefusals(t *testing.T) {
	h := newHarness(t, nil)
	for name, tc := range map[string]struct {
		mod    func(*model.MachineSpec)
		substr string
	}{
		"ttl required":     {func(s *model.MachineSpec) { s.TTLMinutes = 0 }, "ttlMinutes is required"},
		"ttl over max":     {func(s *model.MachineSpec) { s.TTLMinutes = 1441 }, "exceeds the configured maximum of 1440"},
		"windows":          {func(s *model.MachineSpec) { s.Image = "windows-11-pro" }, "Windows machines are not supported on public clouds"},
		"windows server":   {func(s *model.MachineSpec) { s.Image = "windows-server-2022" }, "not supported on public clouds"},
		"dockur options":   {func(s *model.MachineSpec) { s.Dockur = &model.DockurOptions{} }, "not supported on public clouds"},
		"unknown template": {func(s *model.MachineSpec) { s.Image = "nope" }, "unknown template"},
		"unmapped image":   {func(s *model.MachineSpec) { s.Image = "rocky-9" }, "no aws image mapping"},
		"too big":          {func(s *model.MachineSpec) { s.Compute.CPU = 64 }, "no size preset covers 64 vCPU"},
		"disk too big":     {func(s *model.MachineSpec) { s.Disk.SizeGiB = 101 }, "exceeds the configured maximum of 100"},
		"network id":       {func(s *model.MachineSpec) { s.Network.NetworkID = "x" }, "network selection is not supported"},
		"storage class":    {func(s *model.MachineSpec) { s.Disk.StorageClass = "fast" }, "kubevirt-only"},
	} {
		s := spec("m")
		tc.mod(&s)
		_, err := h.p.Create(context.Background(), "lab", s)
		if !errors.Is(err, provider.ErrInvalid) || !strings.Contains(err.Error(), tc.substr) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if h.api.launches != 0 {
		t.Errorf("refused creates must not launch (%d)", h.api.launches)
	}
	if _, err := h.p.Create(context.Background(), "Bad_Project", spec("m")); !errors.Is(err, provider.ErrInvalid) {
		t.Errorf("project: %v", err)
	}
}

func TestSizeMappingTable(t *testing.T) {
	h := newHarness(t, nil)
	for _, tc := range []struct {
		cpu, mem int
		name     string
		typ      string
		ok       bool
	}{
		{1, 1024, "small", "t3.medium", true},
		{2, 4096, "small", "t3.medium", true},
		{2, 4097, "medium", "m5.xlarge", true},
		{3, 2048, "medium", "m5.xlarge", true},
		{4, 16384, "medium", "m5.xlarge", true},
		{5, 1024, "large", "m5.2xlarge", true},
		{8, 32768, "large", "m5.2xlarge", true},
		{8, 32769, "", "", false},
		{9, 512, "", "", false},
	} {
		n, s, err := h.p.pickSize(tc.cpu, tc.mem)
		if (err == nil) != tc.ok || n != tc.name || s.InstanceType != tc.typ {
			t.Errorf("pickSize(%d,%d) = %q %q %v", tc.cpu, tc.mem, n, s.InstanceType, err)
		}
	}
}

func TestDefaultMappingsPerDriver(t *testing.T) {
	for _, d := range Drivers {
		sizes, images := DefaultSizes(d), DefaultImages(d)
		for _, n := range []string{"small", "medium", "large"} {
			if sizes[n].InstanceType == "" || sizes[n].CPU < 1 || sizes[n].HourlyUSD != 0 {
				t.Errorf("%s size %s = %+v (no built-in prices allowed)", d, n, sizes[n])
			}
		}
		for _, id := range []string{"ubuntu-22.04", "ubuntu-24.04", "debian-12"} {
			if err := checkImageRef(d, images[id]); err != nil {
				t.Errorf("%s image %s: %v", d, id, err)
			}
		}
		for id := range images {
			if strings.HasPrefix(id, "windows") {
				t.Errorf("%s maps a Windows template %s", d, id)
			}
		}
	}
	if r := DefaultImages("aws")["ubuntu-22.04"]; r.Owner != "099720109477" {
		t.Errorf("Canonical owner = %q", r.Owner)
	}
	if r := DefaultImages("gcp")["ubuntu-22.04"]; !strings.Contains(r.Family, "ubuntu-os-cloud") {
		t.Errorf("gcp family = %q", r.Family)
	}
	if r := DefaultImages("azure")["ubuntu-24.04"]; r.Publisher != "Canonical" || r.Offer != "ubuntu-24_04-lts" {
		t.Errorf("azure ref = %+v", r)
	}
}

func TestConfigImageOverrideAndSizeOverride(t *testing.T) {
	h := newHarness(t, func(c *Config) {
		c.Images["rocky-9"] = cloudapi.ImageRef{ID: "ami-rocky"}
		c.Sizes["small"] = Size{CPU: 2, MemoryMiB: 4096, InstanceType: "t3a.medium", HourlyUSD: 0.5}
	})
	if _, err := h.p.Create(context.Background(), "lab", func() model.MachineSpec { s := spec("r"); s.Image = "rocky-9"; return s }()); err != nil {
		t.Fatal(err)
	}
	if h.api.lastReq.Image.ID != "ami-rocky" || h.api.lastReq.InstanceType != "t3a.medium" {
		t.Errorf("request = %+v", h.api.lastReq)
	}
}

func TestBudgetGuardrails(t *testing.T) {
	cases := map[string]struct {
		mod  func(*Config)
		rule string
	}{
		"machines": {func(c *Config) { c.MaxMachines = 2 }, "machines"},
		"vcpu":     {func(c *Config) { c.MaxVCPU = 5 }, "vcpu"},
		"cost": {func(c *Config) {
			c.MaxHourlyCostUSD = 0.25
			s := c.Sizes["small"]
			s.HourlyUSD = 0.1
			c.Sizes["small"] = s
		}, "hourly-cost"},
	}
	for name, tc := range cases {
		h := newHarness(t, tc.mod)
		ctx := context.Background()
		for i := 0; i < 2; i++ {
			if _, err := h.p.Create(ctx, "lab", spec(fmt.Sprintf("m%d", i))); err != nil {
				t.Fatalf("%s: create %d: %v", name, i, err)
			}
		}
		before := h.api.launches
		_, err := h.p.Create(ctx, "dev", spec("third"))
		var be *BudgetError
		if !errors.Is(err, provider.ErrBudget) || !errors.As(err, &be) || be.Rule != tc.rule {
			t.Fatalf("%s: err = %v", name, err)
		}
		if h.api.launches != before {
			t.Errorf("%s: refused create launched anyway", name)
		}
		if !strings.Contains(err.Error(), "budget exceeded: cloud "+tc.rule) {
			t.Errorf("%s: message %q", name, err)
		}
	}
}

func TestBudgetCountsStoppedAndIgnoresTerminating(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.MaxMachines = 1 })
	ctx := context.Background()
	m, _ := h.p.Create(ctx, "lab", spec("a"))
	h.api.set(h.api.insts[0].ID, cloudapi.StateStopped)
	if _, err := h.p.Create(ctx, "lab", spec("b")); !errors.Is(err, provider.ErrBudget) {
		t.Fatalf("stopped VM still costs disk and counts: %v", err)
	}
	if err := h.p.Delete(ctx, "lab", m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.p.Create(ctx, "lab", spec("b")); err != nil {
		t.Fatalf("terminating VM must not count: %v", err)
	}
}

func TestBudgetCostRequiresPriceEvenForUnknownSize(t *testing.T) {
	c := baseConfig()
	c.MaxHourlyCostUSD = 1
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "needs hourlyUsd") {
		t.Fatalf("validate = %v", err)
	}
}

func TestCreateIsIdempotentOnRetry(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	a, err := h.p.Create(ctx, "lab", spec("web"))
	if err != nil {
		t.Fatal(err)
	}
	h.now = h.now.Add(20 * time.Minute)
	b, err := h.p.Create(ctx, "lab", spec("web"))
	if err != nil || b.ID != a.ID || h.api.launches != 1 {
		t.Fatalf("retry: %v id %s vs %s launches=%d", err, b.ID, a.ID, h.api.launches)
	}
	s2 := spec("web")
	s2.Compute.CPU = 8
	if _, err := h.p.Create(ctx, "lab", s2); !errors.Is(err, provider.ErrConflict) {
		t.Fatalf("different request with the same name: %v", err)
	}
	if _, err := h.p.Create(ctx, "dev", spec("web")); err != nil || h.api.launches != 2 {
		t.Fatalf("same name in another project must be allowed: %v", err)
	}
	h.now = h.now.Add(2 * time.Hour)
	if _, err := h.p.Create(ctx, "lab", spec("web")); !errors.Is(err, provider.ErrConflict) {
		t.Fatalf("an old machine of the same name is a conflict, not a replay: %v", err)
	}
}

func TestRequestTokenStableWithinHourOnly(t *testing.T) {
	h := newHarness(t, nil)
	s := spec("web")
	t1 := h.p.requestToken("lab", s)
	h.now = h.now.Add(10 * time.Minute)
	if h.p.requestToken("lab", s) != t1 {
		t.Error("token changed within the hour bucket")
	}
	h.now = h.now.Add(61 * time.Minute)
	if h.p.requestToken("lab", s) == t1 {
		t.Error("token must change across hours so a re-created name is a new launch")
	}
	s.Disk.SizeGiB++
	if h.p.requestToken("lab", s) == t1 {
		t.Error("token ignores the spec")
	}
}

func TestLifecycleAndProjectIsolation(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	m, _ := h.p.Create(ctx, "lab", spec("web"))
	if _, err := h.p.Get(ctx, "dev", m.ID); !errors.Is(err, provider.ErrNotFound) {
		t.Fatalf("other project sees the machine: %v", err)
	}
	if got, _ := h.p.List(ctx, "dev"); len(got) != 0 {
		t.Fatalf("dev list = %v", got)
	}
	got, err := h.p.Get(ctx, "lab", m.ID)
	if err != nil || got.State != model.StateProvisioning {
		t.Fatalf("%+v %v", got, err)
	}
	h.api.set("i-001", cloudapi.StateRunning)
	h.api.insts[0].PrivateIP, h.api.insts[0].PublicIP = "10.0.0.5", "203.0.113.9"
	got, _ = h.p.Get(ctx, "lab", m.ID)
	if got.State != model.StateRunning || len(got.IPAddresses) != 2 || got.IPAddresses[0] != "10.0.0.5" {
		t.Fatalf("running machine = %+v", got)
	}
	if st, err := h.p.Start(ctx, "lab", m.ID); err != nil || st.State != model.StateRunning {
		t.Fatalf("start of a running machine is a no-op: %v %v", st, err)
	}
	st, err := h.p.Stop(ctx, "lab", m.ID)
	if err != nil || st.State != model.StateStopping {
		t.Fatalf("stop: %+v %v", st, err)
	}
	h.api.set("i-001", cloudapi.StateStopped)
	st, err = h.p.Start(ctx, "lab", m.ID)
	if err != nil || st.State != model.StateProvisioning {
		t.Fatalf("start: %+v %v", st, err)
	}
	h.api.set("i-001", cloudapi.StateFailed)
	if _, err := h.p.Start(ctx, "lab", m.ID); !errors.Is(err, provider.ErrPrecondition) {
		t.Fatalf("start of a failed machine: %v", err)
	}
	if err := h.p.Delete(ctx, "dev", m.ID); !errors.Is(err, provider.ErrNotFound) {
		t.Fatalf("cross-project delete: %v", err)
	}
	if err := h.p.Delete(ctx, "lab", m.ID); err != nil || len(h.api.terminate) != 1 {
		t.Fatalf("delete: %v", err)
	}
	if _, err := h.p.Get(ctx, "lab", m.ID); !errors.Is(err, provider.ErrNotFound) {
		t.Fatalf("terminating machine must read as gone: %v", err)
	}
}

func TestListIgnoresForeignAndUntaggedResources(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.Owner = "mine" })
	ctx := context.Background()
	_, _ = h.p.Create(ctx, "lab", spec("a"))
	h.api.insts = append(h.api.insts,
		&cloudapi.Instance{ID: "i-other-owner", State: cloudapi.StateRunning, Tags: map[string]string{cloudapi.TagCreatedBy: "kryton", cloudapi.TagTenant: "lab", cloudapi.TagID: "x", cloudapi.TagOwner: "theirs"}},
		&cloudapi.Instance{ID: "i-manual", State: cloudapi.StateRunning, Tags: map[string]string{"Name": "hand made"}})
	got, _ := h.p.List(ctx, "lab")
	if len(got) != 1 || got[0].Spec.Name != "a" {
		t.Fatalf("list = %+v", got)
	}
}

func TestSnapshots(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.MaxSnapshotsPerMachine = 2 })
	ctx := context.Background()
	m, _ := h.p.Create(ctx, "lab", spec("web"))
	s1, err := h.p.Snapshot(ctx, "lab", m.ID, "before")
	if err != nil || s1.Name != "before" || s1.MachineID != m.ID {
		t.Fatalf("%+v %v", s1, err)
	}
	tags := h.api.snaps[0].Tags
	if tags[cloudapi.TagCreatedBy] != "kryton" || tags[cloudapi.TagID] != m.ID || tags[cloudapi.TagExpires] != "2026-06-01T13:00:00Z" || tags[cloudapi.TagTenant] != "lab" {
		t.Errorf("snapshot tags = %v", tags)
	}
	if _, err := h.p.Snapshot(ctx, "lab", m.ID, "before"); !errors.Is(err, provider.ErrConflict) {
		t.Errorf("duplicate name: %v", err)
	}
	if _, err := h.p.Snapshot(ctx, "lab", m.ID, "Bad Name"); !errors.Is(err, provider.ErrInvalid) {
		t.Errorf("bad name: %v", err)
	}
	if auto, err := h.p.Snapshot(ctx, "lab", m.ID, ""); err != nil || !strings.HasPrefix(auto.Name, "snap-20260601-120000") {
		t.Errorf("auto name: %+v %v", auto, err)
	}
	if _, err := h.p.Snapshot(ctx, "lab", m.ID, "third"); !errors.Is(err, provider.ErrBudget) {
		t.Errorf("snapshot cap: %v", err)
	}
	list, _ := h.p.ListSnapshots(ctx, "lab", m.ID)
	if len(list) != 2 {
		t.Fatalf("list = %v", list)
	}
	if _, err := h.p.RestoreSnapshot(ctx, "lab", m.ID, s1.ID); !errors.Is(err, provider.ErrUnsupported) {
		t.Errorf("restore must be unsupported: %v", err)
	}
	if _, err := h.p.ListSnapshots(ctx, "dev", m.ID); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("cross project: %v", err)
	}
	if err := h.p.DeleteSnapshot(ctx, "lab", m.ID, "snap-999"); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("unknown snapshot: %v", err)
	}
	if err := h.p.DeleteSnapshot(ctx, "lab", m.ID, s1.ID); err != nil || len(h.api.snaps) != 1 {
		t.Errorf("delete snapshot: %v", err)
	}
	if err := h.p.Delete(ctx, "lab", m.ID); err != nil || len(h.api.snaps) != 0 {
		t.Errorf("deleting the machine must delete its snapshots: %v %d", err, len(h.api.snaps))
	}
}

func TestCapabilitiesAreTruthful(t *testing.T) {
	for _, d := range Drivers {
		h := newHarness(t, func(c *Config) { c.Driver = d })
		c, _ := h.p.Capabilities(context.Background())
		want := model.Capabilities{Provider: d, Snapshots: true, TTL: true}
		if c != want {
			t.Errorf("%s capabilities = %+v, want %+v", d, c, want)
		}
		if h.p.Name() != d {
			t.Errorf("name = %s", h.p.Name())
		}
	}
}

func TestErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		kind   cloudapi.Kind
		target error
	}{
		{cloudapi.KindNotFound, provider.ErrNotFound}, {cloudapi.KindConflict, provider.ErrConflict}, {cloudapi.KindInvalid, provider.ErrInvalid},
		{cloudapi.KindCapacity, provider.ErrPrecondition}, {cloudapi.KindThrottled, provider.ErrPrecondition},
	} {
		got := mapErr(&cloudapi.Error{Kind: tc.kind, Code: "X", Message: "m"})
		if !errors.Is(got, tc.target) {
			t.Errorf("kind %d -> %v", tc.kind, got)
		}
	}
	auth := mapErr(&cloudapi.Error{Kind: cloudapi.KindAuth, Code: "UnauthorizedOperation", Message: "arn:aws:iam::123456789012:user/x is not authorized"})
	if strings.Contains(auth.Error(), "123456789012") || errors.Is(auth, provider.ErrNotFound) {
		t.Errorf("auth error leaks detail: %v", auth)
	}
	long := mapErr(&cloudapi.Error{Kind: cloudapi.KindInvalid, Message: strings.Repeat("x", 500)})
	if len(long.Error()) > 260 {
		t.Errorf("message not trimmed: %d", len(long.Error()))
	}
	if mapErr(nil) != nil {
		t.Error("nil")
	}
	plain := errors.New("boom")
	if mapErr(plain) != plain {
		t.Error("non-cloud errors pass through")
	}
}

func TestCreateMapsCloudErrors(t *testing.T) {
	h := newHarness(t, nil)
	h.api.launchErr = &cloudapi.Error{Kind: cloudapi.KindCapacity, Code: "InstanceLimitExceeded", Message: "You have requested more vCPU capacity"}
	_, err := h.p.Create(context.Background(), "lab", spec("a"))
	if !errors.Is(err, provider.ErrPrecondition) || !strings.Contains(err.Error(), "InstanceLimitExceeded") {
		t.Fatalf("err = %v", err)
	}
	h.api.launchErr = nil
	h.api.listErr = &cloudapi.Error{Kind: cloudapi.KindAuth, Code: "AuthFailure"}
	if _, err := h.p.Create(context.Background(), "lab", spec("a")); err == nil || errors.Is(err, provider.ErrNotFound) {
		t.Fatalf("auth failure during list: %v", err)
	}
}

func TestMachineSizesSortedStable(t *testing.T) {
	h := newHarness(t, nil)
	names := []string{}
	for n := range h.p.cfg.Sizes {
		names = append(names, n)
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "large,medium,small" {
		t.Fatalf("default presets = %v", names)
	}
}

func TestHealthUsesCredCheck(t *testing.T) {
	h := newHarness(t, nil)
	if err := h.p.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.p.opt.CredCheck = func(context.Context) error { return errors.New("expired") }
	if err := h.p.Health(context.Background()); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("health = %v", err)
	}
}
