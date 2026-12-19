// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package cloud

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zyvorai/kryton/internal/cloud/cloudapi"
	"github.com/zyvorai/kryton/internal/id"
	"github.com/zyvorai/kryton/internal/model"
	"github.com/zyvorai/kryton/internal/provider"
)

// ImageCatalog is the part of internal/catalog the provider needs.
type ImageCatalog interface {
	Get(id string) (model.Image, bool)
}

// Options are the injectable collaborators of a Provider.
type Options struct {
	Catalog ImageCatalog
	Clock   func() time.Time
	Log     *slog.Logger
	// Sleep paces sweep deletions; tests inject a recorder.
	Sleep func(context.Context, time.Duration) error
	// CredCheck verifies credentials can be obtained (Health and doctor probe).
	CredCheck func(context.Context) error
	// CredSource names the credential source for doctor output (never a secret).
	CredSource string
	// Projects are the Kryton projects this install serves; the sweep never
	// touches machines of other tenants.
	Projects []string
}

// Provider implements provider.Provider on one public cloud.
type Provider struct {
	cfg    Config
	api    cloudapi.API
	opt    Options
	clock  func() time.Time
	log    *slog.Logger
	create sync.Mutex // serialises guardrail check + launch
	sweep  sync.Mutex
}

// New builds a Provider over api. cfg must already be validated.
func New(cfg Config, api cloudapi.API, opt Options) *Provider {
	p := &Provider{cfg: cfg, api: api, opt: opt, clock: opt.Clock, log: opt.Log}
	if p.clock == nil {
		p.clock = time.Now
	}
	if p.log == nil {
		p.log = slog.New(slog.DiscardHandler)
	}
	return p
}

// HasImage reports whether a template id has an image mapping on this cloud.
func (p *Provider) HasImage(templateID string) bool {
	_, ok := p.cfg.Images[templateID]
	return ok
}

// Name is the driver name: aws, gcp or azure.
func (p *Provider) Name() string { return p.cfg.Driver }

// Config returns the effective configuration (no secrets).
func (p *Provider) Config() Config { return p.cfg }

// Health reports whether credentials are available. It makes no
// cloud-API call beyond what refreshing a credential needs; use the
// doctor's probe for a live API check.
func (p *Provider) Health(ctx context.Context) error {
	if p.opt.CredCheck != nil {
		if err := p.opt.CredCheck(ctx); err != nil {
			return fmt.Errorf("cloud credentials unavailable: %w", err)
		}
	}
	return nil
}

// Capabilities advertises only what this provider really does. Restore of a
// snapshot in place is not implemented (see docs/PROVIDERS-CLOUD.md).
func (p *Provider) Capabilities(context.Context) (model.Capabilities, error) {
	return model.Capabilities{Provider: p.Name(), Snapshots: true, Networks: false, TTL: true, LiveMigration: false, Console: false, GoldenImages: false}, nil
}

func (p *Provider) baseTags(project string) map[string]string {
	t := map[string]string{cloudapi.TagCreatedBy: cloudapi.CreatedByValue}
	if project != "" {
		t[cloudapi.TagTenant] = project
	}
	if p.cfg.Owner != "" {
		t[cloudapi.TagOwner] = p.cfg.Owner
	}
	return t
}

// pickSize returns the smallest preset covering cpu and memory.
func (p *Provider) pickSize(cpu, mem int) (string, Size, error) {
	names := make([]string, 0, len(p.cfg.Sizes))
	for n := range p.cfg.Sizes {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		a, b := p.cfg.Sizes[names[i]], p.cfg.Sizes[names[j]]
		if a.CPU != b.CPU {
			return a.CPU < b.CPU
		}
		if a.MemoryMiB != b.MemoryMiB {
			return a.MemoryMiB < b.MemoryMiB
		}
		return names[i] < names[j]
	})
	for _, n := range names {
		if s := p.cfg.Sizes[n]; s.CPU >= cpu && s.MemoryMiB >= mem {
			return n, s, nil
		}
	}
	var desc []string
	for _, n := range names {
		s := p.cfg.Sizes[n]
		desc = append(desc, fmt.Sprintf("%s=%d vCPU/%d MiB", n, s.CPU, s.MemoryMiB))
	}
	return "", Size{}, fmt.Errorf("%w: no size preset covers %d vCPU and %d MiB (available: %s)", provider.ErrInvalid, cpu, mem, strings.Join(desc, ", "))
}

func (p *Provider) imageRef(templateID string) (cloudapi.ImageRef, error) {
	r, ok := p.cfg.Images[templateID]
	if !ok {
		return cloudapi.ImageRef{}, fmt.Errorf("%w: template %q has no %s image mapping; add it under \"images\" in the cloud config", provider.ErrInvalid, templateID, p.Name())
	}
	return r, nil
}

// requestToken is the cloud-side idempotency token: identical requests in the
// same hour share it, so a retry after a lost response never launches twice.
func (p *Provider) requestToken(project string, spec model.MachineSpec) string {
	h := sha256.Sum256([]byte(strings.Join([]string{"kryton", p.Name(), p.cfg.Owner, project, spec.Name, spec.Image,
		strconv.Itoa(spec.Compute.CPU), strconv.Itoa(spec.Compute.MemoryMiB), strconv.Itoa(spec.Disk.SizeGiB), strconv.Itoa(spec.TTLMinutes),
		strconv.FormatInt(p.clock().Unix()/3600, 10)}, "\x00")))
	return fmt.Sprintf("%x", h[:20])
}

func cloudName(name, machineID string) string {
	n := name
	if len(n) > 40 {
		n = strings.TrimRight(n[:40], "-")
	}
	return n + "-" + strings.ReplaceAll(machineID, "-", "")[:8]
}

// Create launches one VM after every guardrail passes.
func (p *Provider) Create(ctx context.Context, project string, spec model.MachineSpec) (*model.Machine, error) {
	if err := model.ValidateProject(project); err != nil {
		return nil, fmt.Errorf("%w: %v", provider.ErrInvalid, err)
	}
	img, err := p.checkSpec(spec)
	if err != nil {
		return nil, err
	}
	sizeName, size, err := p.pickSize(spec.Compute.CPU, spec.Compute.MemoryMiB)
	if err != nil {
		return nil, err
	}
	ref, err := p.imageRef(spec.Image)
	if err != nil {
		return nil, err
	}
	userData, err := model.CloudConfig(img, spec)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", provider.ErrInvalid, err)
	}

	p.create.Lock()
	defer p.create.Unlock()
	now := p.clock().UTC()
	existing, err := p.api.List(ctx, p.baseTags(""))
	if err != nil {
		return nil, mapErr(err)
	}
	for _, in := range existing {
		if in.Tags[cloudapi.TagTenant] != project || in.Tags[cloudapi.TagName] != spec.Name || !in.State.Live() || in.State == cloudapi.StateTerminating {
			continue
		}
		created, _ := time.Parse(time.RFC3339, in.Tags[cloudapi.TagCreated])
		if in.Tags[cloudapi.TagImage] == spec.Image && in.Tags[cloudapi.TagSize] == sizeName && now.Sub(created) < time.Hour {
			return p.toMachine(in), nil // replay of a request whose response was lost
		}
		return nil, fmt.Errorf("%w: a machine named %q already exists in project %q", provider.ErrConflict, spec.Name, project)
	}
	if err := p.checkBudget(existing, sizeName, size); err != nil {
		return nil, err
	}

	machineID := id.New()
	expires := now.Add(time.Duration(spec.TTLMinutes) * time.Minute)
	tags := p.baseTags(project)
	tags[cloudapi.TagID] = machineID
	tags[cloudapi.TagExpires] = expires.Format(time.RFC3339)
	tags[cloudapi.TagCreated] = now.Format(time.RFC3339)
	tags[cloudapi.TagName] = spec.Name
	tags[cloudapi.TagImage] = spec.Image
	tags[cloudapi.TagSize] = sizeName
	tags[cloudapi.TagDisk] = strconv.Itoa(spec.Disk.SizeGiB)
	for k, v := range spec.Labels {
		tags[cloudapi.TagLabelPrefix+k] = v
	}
	req := cloudapi.LaunchRequest{
		Name: cloudName(spec.Name, machineID), Token: p.requestToken(project, spec), Image: ref,
		RootUser: img.DefaultUser, InstanceType: size.InstanceType, DiskGiB: spec.Disk.SizeGiB,
		Tags: tags, UserData: userData, Network: p.cfg.Network,
	}
	if spec.Initialization != nil && len(spec.Initialization.SSHAuthorizedKeys) > 0 {
		req.SSHKey = spec.Initialization.SSHAuthorizedKeys[0]
		if spec.Initialization.Username != "" {
			req.RootUser = spec.Initialization.Username
		}
	}
	in, err := p.api.Launch(ctx, req)
	if err != nil {
		return nil, mapErr(err)
	}
	if in.Tags[cloudapi.TagID] == "" {
		in.Tags = tags // some clouds do not echo tags on create
	}
	m := p.toMachine(in)
	m.State = model.StateProvisioning
	m.Message = "Cloud VM is being created"
	return m, nil
}

func (p *Provider) checkSpec(spec model.MachineSpec) (model.Image, error) {
	var zero model.Image
	if p.opt.Catalog == nil {
		return zero, errors.New("cloud provider has no image catalog")
	}
	img, ok := p.opt.Catalog.Get(spec.Image)
	if !ok {
		return zero, fmt.Errorf("%w: unknown template %q", provider.ErrInvalid, spec.Image)
	}
	if img.OS != "linux" || spec.Dockur != nil {
		return zero, fmt.Errorf("%w: Windows machines are not supported on public clouds yet (roadmap decision); use the kubevirt or dockur provider", provider.ErrInvalid)
	}
	if spec.TTLMinutes < 1 {
		return zero, fmt.Errorf("%w: ttlMinutes is required for cloud machines (1 to %d); every cloud VM must expire", provider.ErrInvalid, p.cfg.MaxTTLMinutes)
	}
	if spec.TTLMinutes > p.cfg.MaxTTLMinutes {
		return zero, fmt.Errorf("%w: ttlMinutes %d exceeds the configured maximum of %d", provider.ErrInvalid, spec.TTLMinutes, p.cfg.MaxTTLMinutes)
	}
	if spec.Disk.SizeGiB > p.cfg.MaxDiskGiB {
		return zero, fmt.Errorf("%w: disk.sizeGiB %d exceeds the configured maximum of %d", provider.ErrInvalid, spec.Disk.SizeGiB, p.cfg.MaxDiskGiB)
	}
	if spec.Network.NetworkID != "" {
		return zero, fmt.Errorf("%w: network selection is not supported; machines use the network profile in the cloud config", provider.ErrInvalid)
	}
	if spec.Disk.StorageClass != "" || spec.Disk.VolumeMode != "" {
		return zero, fmt.Errorf("%w: disk.storageClass and disk.volumeMode are kubevirt-only", provider.ErrInvalid)
	}
	return img, nil
}

// BudgetError is returned when a guardrail refuses a Create. It maps to the
// API's BUDGET_EXCEEDED (HTTP 409) via provider.ErrBudget.
type BudgetError struct {
	Rule      string // machines | vcpu | hourly-cost
	Limit     float64
	Current   float64
	Requested float64
}

func (e *BudgetError) Error() string {
	return fmt.Sprintf("%s: cloud %s limit %g would be exceeded (in use %g, requested %g)", provider.ErrBudget.Error(), e.Rule, e.Limit, e.Current, e.Requested)
}

// Is makes errors.Is(err, provider.ErrBudget) true.
func (e *BudgetError) Is(t error) bool { return t == provider.ErrBudget }

func (p *Provider) sizeOf(in cloudapi.Instance) Size {
	if s, ok := p.cfg.Sizes[in.Tags[cloudapi.TagSize]]; ok {
		return s
	}
	var big Size // unknown size (config changed): count the largest preset, the safe direction
	for _, s := range p.cfg.Sizes {
		if s.CPU > big.CPU || s.CPU == big.CPU && s.HourlyUSD > big.HourlyUSD {
			big = s
		}
	}
	return big
}

func (p *Provider) checkBudget(existing []cloudapi.Instance, sizeName string, size Size) error {
	var machines, vcpu, cost float64
	for _, in := range existing {
		if !in.State.Live() || in.State == cloudapi.StateTerminating {
			continue
		}
		s := p.sizeOf(in)
		machines++
		vcpu += float64(s.CPU)
		cost += s.HourlyUSD
	}
	if machines+1 > float64(p.cfg.MaxMachines) {
		return &BudgetError{Rule: "machines", Limit: float64(p.cfg.MaxMachines), Current: machines, Requested: 1}
	}
	if vcpu+float64(size.CPU) > float64(p.cfg.MaxVCPU) {
		return &BudgetError{Rule: "vcpu", Limit: float64(p.cfg.MaxVCPU), Current: vcpu, Requested: float64(size.CPU)}
	}
	if p.cfg.MaxHourlyCostUSD > 0 && cost+size.HourlyUSD > p.cfg.MaxHourlyCostUSD {
		return &BudgetError{Rule: "hourly-cost", Limit: p.cfg.MaxHourlyCostUSD, Current: cost, Requested: size.HourlyUSD}
	}
	return nil
}

func (p *Provider) find(ctx context.Context, project, machineID string) (cloudapi.Instance, error) {
	t := p.baseTags(project)
	t[cloudapi.TagID] = machineID
	ins, err := p.api.List(ctx, t)
	if err != nil {
		return cloudapi.Instance{}, mapErr(err)
	}
	for _, in := range ins {
		if in.State.Live() && in.State != cloudapi.StateTerminating {
			return in, nil
		}
	}
	return cloudapi.Instance{}, provider.ErrNotFound
}

// Get implements provider.Provider.
func (p *Provider) Get(ctx context.Context, project, machineID string) (*model.Machine, error) {
	in, err := p.find(ctx, project, machineID)
	if err != nil {
		return nil, err
	}
	return p.toMachine(in), nil
}

// List implements provider.Provider.
func (p *Provider) List(ctx context.Context, project string) ([]model.Machine, error) {
	ins, err := p.api.List(ctx, p.baseTags(project))
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]model.Machine, 0, len(ins))
	for _, in := range ins {
		if in.State.Live() && in.State != cloudapi.StateTerminating && in.Tags[cloudapi.TagID] != "" {
			out = append(out, *p.toMachine(in))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// Start implements provider.Provider.
func (p *Provider) Start(ctx context.Context, project, machineID string) (*model.Machine, error) {
	in, err := p.find(ctx, project, machineID)
	if err != nil {
		return nil, err
	}
	switch in.State {
	case cloudapi.StateRunning, cloudapi.StatePending:
		return p.toMachine(in), nil
	case cloudapi.StateStopped:
		if err := p.api.Start(ctx, in); err != nil {
			return nil, mapErr(err)
		}
		in.State = cloudapi.StatePending
		return p.toMachine(in), nil
	}
	return nil, fmt.Errorf("%w: cannot start a machine that is %s", provider.ErrPrecondition, in.State)
}

// Stop implements provider.Provider.
func (p *Provider) Stop(ctx context.Context, project, machineID string) (*model.Machine, error) {
	in, err := p.find(ctx, project, machineID)
	if err != nil {
		return nil, err
	}
	switch in.State {
	case cloudapi.StateStopped, cloudapi.StateStopping:
		return p.toMachine(in), nil
	case cloudapi.StateRunning, cloudapi.StatePending:
		if err := p.api.Stop(ctx, in); err != nil {
			return nil, mapErr(err)
		}
		in.State = cloudapi.StateStopping
		return p.toMachine(in), nil
	}
	return nil, fmt.Errorf("%w: cannot stop a machine that is %s", provider.ErrPrecondition, in.State)
}

// Delete terminates the VM, then removes its snapshots. A snapshot that
// cannot be deleted now is left for the orphan sweep.
func (p *Provider) Delete(ctx context.Context, project, machineID string) error {
	in, err := p.find(ctx, project, machineID)
	if err != nil {
		return err
	}
	if err := p.api.Terminate(ctx, in); err != nil {
		return mapErr(err)
	}
	t := p.baseTags(project)
	t[cloudapi.TagID] = machineID
	snaps, err := p.api.ListSnapshots(ctx, t)
	if err != nil {
		p.log.Warn("cloud snapshot cleanup list failed; the sweep will retry", "machine", machineID, "error", err)
		return nil
	}
	for _, s := range snaps {
		if err := p.api.DeleteSnapshot(ctx, s); err != nil {
			p.log.Warn("cloud snapshot delete failed; the sweep will retry", "machine", machineID, "snapshot", s.ID, "error", err)
		}
	}
	return nil
}

func (p *Provider) snapTags(project, machineID string) map[string]string {
	t := p.baseTags(project)
	t[cloudapi.TagID] = machineID
	return t
}

// Snapshot snapshots the root disk (an EBS/persistent-disk/managed-disk snapshot, not an image).
func (p *Provider) Snapshot(ctx context.Context, project, machineID, name string) (*model.Snapshot, error) {
	in, err := p.find(ctx, project, machineID)
	if err != nil {
		return nil, err
	}
	now := p.clock().UTC()
	if name == "" {
		name = "snap-" + now.Format("20060102-150405")
	}
	if len(name) > 63 || !isDNSLabel(name) {
		return nil, fmt.Errorf("%w: snapshot name must be a DNS-style label up to 63 characters", provider.ErrInvalid)
	}
	existing, err := p.api.ListSnapshots(ctx, p.snapTags(project, machineID))
	if err != nil {
		return nil, mapErr(err)
	}
	if p.cfg.MaxSnapshotsPerMachine > 0 && len(existing) >= p.cfg.MaxSnapshotsPerMachine {
		return nil, &BudgetError{Rule: "snapshots", Limit: float64(p.cfg.MaxSnapshotsPerMachine), Current: float64(len(existing)), Requested: 1}
	}
	for _, s := range existing {
		if s.Name == name {
			return nil, fmt.Errorf("%w: a snapshot named %q already exists", provider.ErrConflict, name)
		}
	}
	tags := p.snapTags(project, machineID)
	tags[cloudapi.TagExpires] = in.Tags[cloudapi.TagExpires]
	tags[cloudapi.TagCreated] = now.Format(time.RFC3339)
	snap, err := p.api.CreateSnapshot(ctx, in, name, tags)
	if err != nil {
		return nil, mapErr(err)
	}
	return toModelSnapshot(project, machineID, snap), nil
}

// ListSnapshots implements provider.Provider.
func (p *Provider) ListSnapshots(ctx context.Context, project, machineID string) ([]model.Snapshot, error) {
	if _, err := p.find(ctx, project, machineID); err != nil {
		return nil, err
	}
	snaps, err := p.api.ListSnapshots(ctx, p.snapTags(project, machineID))
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]model.Snapshot, 0, len(snaps))
	for _, s := range snaps {
		out = append(out, *toModelSnapshot(project, machineID, s))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// RestoreSnapshot is not implemented: replacing a running VM's root disk
// differs per cloud and is destructive. Create a disk from the snapshot with
// the cloud's own tooling.
func (p *Provider) RestoreSnapshot(ctx context.Context, project, machineID, snapshotID string) (*model.Snapshot, error) {
	if _, err := p.find(ctx, project, machineID); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("%w: restoring a snapshot in place is not supported on %s; create a disk from snapshot %s with the cloud's tools", provider.ErrUnsupported, p.Name(), snapshotID)
}

// DeleteSnapshot implements provider.Provider.
func (p *Provider) DeleteSnapshot(ctx context.Context, project, machineID, snapshotID string) error {
	if _, err := p.find(ctx, project, machineID); err != nil {
		return err
	}
	snaps, err := p.api.ListSnapshots(ctx, p.snapTags(project, machineID))
	if err != nil {
		return mapErr(err)
	}
	for _, s := range snaps {
		if s.ID == snapshotID {
			return mapErr(p.api.DeleteSnapshot(ctx, s))
		}
	}
	return provider.ErrNotFound
}

func toModelSnapshot(project, machineID string, s cloudapi.Snapshot) *model.Snapshot {
	created := s.Created
	if t, err := time.Parse(time.RFC3339, s.Tags[cloudapi.TagCreated]); err == nil && created.IsZero() {
		created = t
	}
	return &model.Snapshot{ID: s.ID, Project: project, MachineID: machineID, Name: s.Name, State: s.State, CreatedAt: created}
}

func isDNSLabel(s string) bool {
	if s == "" || s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	for _, c := range s {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

func (p *Provider) toMachine(in cloudapi.Instance) *model.Machine {
	t := in.Tags
	created, _ := time.Parse(time.RFC3339, t[cloudapi.TagCreated])
	if created.IsZero() {
		created = in.Launched
	}
	size := p.cfg.Sizes[t[cloudapi.TagSize]]
	disk, _ := strconv.Atoi(t[cloudapi.TagDisk])
	spec := model.MachineSpec{Name: t[cloudapi.TagName], Image: t[cloudapi.TagImage], Compute: model.ComputeSpec{CPU: size.CPU, MemoryMiB: size.MemoryMiB}, Disk: model.DiskSpec{SizeGiB: disk}}
	if spec.Name == "" {
		spec.Name = in.Name
	}
	m := &model.Machine{
		ID: t[cloudapi.TagID], Project: t[cloudapi.TagTenant], Provider: p.Name(), State: machineState(in.State), Spec: spec,
		ProviderRef: model.ProviderRef{Provider: p.Name(), Namespace: p.scope(in), Name: in.ID},
		CreatedAt:   created, UpdatedAt: p.clock().UTC(),
	}
	if in.PrivateIP != "" {
		m.IPAddresses = append(m.IPAddresses, in.PrivateIP)
	}
	if in.PublicIP != "" {
		m.IPAddresses = append(m.IPAddresses, in.PublicIP)
	}
	if exp, err := time.Parse(time.RFC3339, t[cloudapi.TagExpires]); err == nil {
		e := exp.UTC()
		m.ExpiresAt = &e
		if !created.IsZero() {
			spec.TTLMinutes = int(exp.Sub(created).Round(time.Minute) / time.Minute)
			m.Spec = spec
		}
	}
	for k, v := range t {
		if lk, ok := strings.CutPrefix(k, cloudapi.TagLabelPrefix); ok {
			if m.Spec.Labels == nil {
				m.Spec.Labels = map[string]string{}
			}
			m.Spec.Labels[lk] = v
		}
	}
	if in.State == cloudapi.StateFailed {
		m.Message = "The cloud reports the VM failed to provision"
	}
	return m
}

func (p *Provider) scope(in cloudapi.Instance) string {
	switch {
	case in.Zone != "":
		return in.Zone
	}
	return p.cfg.Region
}

func machineState(s cloudapi.State) model.MachineState {
	switch s {
	case cloudapi.StatePending:
		return model.StateProvisioning
	case cloudapi.StateRunning:
		return model.StateRunning
	case cloudapi.StateStopping:
		return model.StateStopping
	case cloudapi.StateStopped:
		return model.StateStopped
	case cloudapi.StateTerminating:
		return model.StateDeleting
	case cloudapi.StateFailed:
		return model.StateFailed
	}
	return model.StateUnknown
}

// mapErr turns a cloud failure into a provider sentinel. Messages are
// trimmed, and credential or authorisation detail is never echoed.
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	var ce *cloudapi.Error
	if !errors.As(err, &ce) {
		return err
	}
	msg := ce.Message
	if len(msg) > 200 {
		msg = msg[:200]
	}
	switch ce.Kind {
	case cloudapi.KindNotFound:
		return provider.ErrNotFound
	case cloudapi.KindConflict:
		return fmt.Errorf("%w: %s", provider.ErrConflict, msg)
	case cloudapi.KindInvalid:
		return fmt.Errorf("%w: %s", provider.ErrInvalid, msg)
	case cloudapi.KindCapacity:
		return fmt.Errorf("%w: cloud quota or capacity exhausted (%s): %s", provider.ErrPrecondition, ce.Code, msg)
	case cloudapi.KindThrottled:
		return fmt.Errorf("%w: the cloud API is throttling requests (%s); retry later", provider.ErrPrecondition, ce.Code)
	case cloudapi.KindAuth:
		return fmt.Errorf("cloud credentials were rejected (%s); check the provider's role and credentials", ce.Code)
	}
	return fmt.Errorf("cloud api error (%s, status %d)", ce.Code, ce.Status)
}

var _ provider.Provider = (*Provider)(nil)
