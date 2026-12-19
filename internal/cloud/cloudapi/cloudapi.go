// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Package cloudapi defines the thin, SDK-free contract between Kryton's
// cloud provider and one public cloud's REST API (AWS EC2, GCP Compute,
// Azure ARM). Drivers translate these calls to signed HTTP requests;
// the provider on top owns guardrails, TTL, tagging policy and the sweep.
package cloudapi

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Ownership tags stamped on every resource at creation time (never added
// afterwards). Drivers encode them for their cloud's tag rules and decode
// them back to these canonical keys and values.
const (
	TagCreatedBy   = "created-by"
	TagTenant      = "zyvor-tenant"
	TagID          = "zyvor-id"
	TagExpires     = "zyvor-expires" // RFC 3339
	TagName        = "zyvor-name"
	TagImage       = "zyvor-image"
	TagSize        = "zyvor-size"
	TagDisk        = "zyvor-disk"
	TagCreated     = "zyvor-created" // RFC 3339
	TagOwner       = "zyvor-owner"   // optional partition between Kryton installs
	TagLabelPrefix = "zyvor-l-"      // user labels, prefix + key
	CreatedByValue = "kryton"
)

// State is the cloud-neutral instance state.
type State string

const (
	StatePending     State = "pending"
	StateRunning     State = "running"
	StateStopping    State = "stopping"
	StateStopped     State = "stopped"
	StateTerminating State = "terminating"
	StateTerminated  State = "terminated"
	StateFailed      State = "failed"
	StateUnknown     State = "unknown"
)

// Live reports whether the instance still exists and can cost money.
func (s State) Live() bool { return s != StateTerminated && s != "" }

// Instance is one cloud VM as the drivers report it.
type Instance struct {
	ID        string // cloud-native identifier used for lifecycle calls
	Name      string // cloud resource name
	State     State
	PrivateIP string
	PublicIP  string
	Tags      map[string]string // canonical keys (see Tag* constants)
	Launched  time.Time
	Type      string
	Zone      string
	RootDisk  string // cloud-native id of the root disk, for snapshots
}

// ImageRef selects an image. Which fields a driver reads is documented per
// driver; all are optional so one JSON shape serves three clouds.
type ImageRef struct {
	// ID is an explicit image (AWS AMI id, GCP image path, Azure image resource id).
	ID string `json:"id,omitempty"`
	// AWS: pick the newest image owned by Owner whose name matches NamePattern.
	Owner       string `json:"owner,omitempty"`
	NamePattern string `json:"namePattern,omitempty"`
	// GCP: Family is "projects/<project>/global/images/family/<family>" (or short form project/family).
	Family string `json:"family,omitempty"`
	// Azure marketplace reference.
	Publisher string `json:"publisher,omitempty"`
	Offer     string `json:"offer,omitempty"`
	SKU       string `json:"sku,omitempty"`
	Version   string `json:"version,omitempty"`
}

// Network is the pre-provisioned landing zone machines attach to. Kryton
// never creates networks; no public address is allocated unless PublicIP.
type Network struct {
	Network        string   `json:"network,omitempty"` // GCP network; unused elsewhere
	Subnet         string   `json:"subnet,omitempty"`  // AWS subnet id, GCP subnetwork path, Azure subnet resource id
	SecurityGroups []string `json:"securityGroups,omitempty"`
	PublicIP       bool     `json:"publicIp,omitempty"`
}

// LaunchRequest is everything a driver needs to create one VM.
type LaunchRequest struct {
	Name         string // cloud resource name
	Token        string // idempotency token: same token, same machine
	Image        ImageRef
	RootUser     string // image default user (Azure requires an admin user)
	SSHKey       string // first authorized key (Azure requires one)
	InstanceType string
	DiskGiB      int
	Tags         map[string]string // canonical keys
	UserData     string            // cloud-config text (drivers encode as needed)
	Network      Network
}

// Snapshot is a root-disk snapshot.
type Snapshot struct {
	ID      string
	Name    string
	State   string // pending | ready | error
	Created time.Time
	Tags    map[string]string
}

// API is the per-cloud driver contract. Implementations must be safe for
// concurrent use and must apply the ownership tags at creation.
type API interface {
	// Name is "aws", "gcp" or "azure".
	Name() string
	// Probe makes one harmless read-only call (DescribeRegions, list zones...).
	Probe(ctx context.Context) error
	// Launch creates a VM; repeating it with the same Token must not create a second one.
	Launch(ctx context.Context, req LaunchRequest) (Instance, error)
	// List returns live (non-terminated) instances whose tags match every filter entry.
	List(ctx context.Context, tags map[string]string) ([]Instance, error)
	Start(ctx context.Context, inst Instance) error
	Stop(ctx context.Context, inst Instance) error
	// Terminate deletes the VM and the disks and NICs the driver created for it.
	Terminate(ctx context.Context, inst Instance) error
	CreateSnapshot(ctx context.Context, inst Instance, name string, tags map[string]string) (Snapshot, error)
	ListSnapshots(ctx context.Context, tags map[string]string) ([]Snapshot, error)
	DeleteSnapshot(ctx context.Context, snap Snapshot) error
}

// Kind classifies a cloud failure independent of the cloud.
type Kind int

const (
	KindOther     Kind = iota
	KindNotFound       // 404 / InvalidInstanceID.NotFound
	KindConflict       // already exists
	KindInvalid        // 400 caller input rejected
	KindAuth           // credentials missing, expired or unauthorised
	KindCapacity       // quota or capacity exhausted
	KindThrottled      // 429 / RequestLimitExceeded
	KindServer         // 5xx
)

// Error is a classified cloud API failure. Messages are safe to log: they
// never contain credentials.
type Error struct {
	Kind    Kind
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string {
	return fmt.Sprintf("cloud api: %s (status %d, code %s)", e.Message, e.Status, e.Code)
}

// Retryable reports whether the same request may succeed if repeated.
func (e *Error) Retryable() bool { return e.Kind == KindThrottled || e.Kind == KindServer }

// IsKind reports whether err is a cloud Error of kind k.
func IsKind(err error, k Kind) bool {
	var e *Error
	return errors.As(err, &e) && e.Kind == k
}
