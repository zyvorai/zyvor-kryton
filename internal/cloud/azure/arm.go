// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Package azure is the SDK-free Azure Resource Manager REST driver for
// Kryton's cloud provider: one VM plus one NIC per machine, with the OS disk
// and NIC created with deleteOption=Delete so deleting the VM removes them.
package azure

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/zyvorai/kryton/internal/cloud/cloudapi"
	"github.com/zyvorai/kryton/internal/cloud/cred"
)

const (
	computeAPI  = "2024-03-01"
	networkAPI  = "2024-01-01"
	snapshotAPI = "2023-10-02"
	rgAPI       = "2021-04-01"
)

// Config configures the ARM client.
type Config struct {
	SubscriptionID string
	ResourceGroup  string
	Location       string
	Endpoint       string // default https://management.azure.com
	Tokens         cred.TokenSource
	HTTP           *cloudapi.HTTP
}

// Client implements cloudapi.API over ARM REST.
type Client struct {
	sub, rg, location, endpoint string
	tokens                      cred.TokenSource
	http                        *cloudapi.HTTP
}

// New builds a Client; it makes no network calls.
func New(c Config) (*Client, error) {
	if c.SubscriptionID == "" || c.ResourceGroup == "" || c.Location == "" {
		return nil, errors.New("azure: subscription, resourceGroup and region are required")
	}
	if c.Tokens == nil {
		return nil, cloudapi.ErrNoCredentials
	}
	cl := &Client{sub: c.SubscriptionID, rg: c.ResourceGroup, location: c.Location, tokens: c.Tokens, http: c.HTTP, endpoint: strings.TrimRight(c.Endpoint, "/")}
	if cl.endpoint == "" {
		cl.endpoint = "https://management.azure.com"
	}
	if cl.http == nil {
		cl.http = &cloudapi.HTTP{}
	}
	return cl, nil
}

// Name implements cloudapi.API.
func (c *Client) Name() string { return "azure" }

func (c *Client) rgPath(provider, rest, apiVersion string) string {
	u := fmt.Sprintf("%s/subscriptions/%s/resourceGroups/%s", c.endpoint, c.sub, c.rg)
	if provider != "" {
		u += "/providers/" + provider + "/" + rest
	}
	return u + "?api-version=" + apiVersion
}

func (c *Client) do(ctx context.Context, method, u string, body any) ([]byte, error) {
	var raw []byte
	if body != nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			return nil, err
		}
	}
	_, out, err := c.http.Do(ctx, func() (*http.Request, error) {
		tok, err := c.tokens.Token(ctx)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequest(method, u, bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		if raw != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		return req, nil
	}, classify)
	return out, err
}

func classify(status int, body []byte) *cloudapi.Error {
	var a struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &a)
	e := &cloudapi.Error{Status: status, Code: a.Error.Code, Message: a.Error.Message}
	if e.Message == "" {
		e.Message = http.StatusText(status)
	}
	code := a.Error.Code
	switch {
	case status == http.StatusNotFound || strings.HasSuffix(code, "NotFound"):
		e.Kind = cloudapi.KindNotFound
	case code == "SkuNotAvailable" || code == "QuotaExceeded" || strings.Contains(code, "AllocationFailed") || code == "OverconstrainedAllocationRequest" || code == "OperationNotAllowed" && strings.Contains(strings.ToLower(e.Message), "quota"):
		e.Kind = cloudapi.KindCapacity
	case status == http.StatusTooManyRequests || code == "TooManyRequests" || code == "RetryableError":
		e.Kind = cloudapi.KindThrottled
	case status == http.StatusUnauthorized || status == http.StatusForbidden || code == "AuthorizationFailed" || code == "ExpiredAuthenticationToken":
		e.Kind = cloudapi.KindAuth
	case status == http.StatusConflict:
		e.Kind = cloudapi.KindConflict
	case status >= 500:
		e.Kind = cloudapi.KindServer
	case status >= 400:
		e.Kind = cloudapi.KindInvalid
	}
	return e
}

var tagKeyBad = regexp.MustCompile(`[<>%&\\?/]`)

func encodeTags(tags map[string]string) map[string]string {
	out := make(map[string]string, len(tags))
	for k, v := range tags {
		k = tagKeyBad.ReplaceAllString(k, "_")
		if len(v) > 256 {
			v = v[:256]
		}
		out[k] = v
	}
	return out
}

func matches(have, want map[string]string) bool {
	for k, v := range want {
		if have[k] != v {
			return false
		}
	}
	return true
}

// Probe reads the configured resource group (read-only).
func (c *Client) Probe(ctx context.Context) error {
	_, err := c.do(ctx, http.MethodGet, c.rgPath("", "", rgAPI), nil)
	return err
}

// Launch creates the NIC then the VM. A retried Launch with the same
// token (the machine's deterministic name) PUTs the same resources again.
func (c *Client) Launch(ctx context.Context, req cloudapi.LaunchRequest) (cloudapi.Instance, error) {
	if req.Network.PublicIP {
		return cloudapi.Instance{}, &cloudapi.Error{Kind: cloudapi.KindInvalid, Code: "PublicIP", Message: "the azure driver does not allocate public IPs; set network.publicIp=false"}
	}
	if req.Network.Subnet == "" {
		return cloudapi.Instance{}, &cloudapi.Error{Kind: cloudapi.KindInvalid, Code: "Network", Message: "azure needs network.subnet (a subnet resource id)"}
	}
	if req.SSHKey == "" {
		return cloudapi.Instance{}, &cloudapi.Error{Kind: cloudapi.KindInvalid, Code: "SSHKey", Message: "azure Linux machines need initialization.sshAuthorizedKeys (password login is disabled)"}
	}
	tags := encodeTags(req.Tags)
	nicName := req.Name + "-nic"
	ipc := map[string]any{"name": "ipconfig1", "properties": map[string]any{"subnet": map[string]any{"id": req.Network.Subnet}, "privateIPAllocationMethod": "Dynamic"}}
	nicProps := map[string]any{"ipConfigurations": []any{ipc}}
	if len(req.Network.SecurityGroups) > 0 {
		nicProps["networkSecurityGroup"] = map[string]any{"id": req.Network.SecurityGroups[0]}
	}
	nicBody := map[string]any{"location": c.location, "tags": tags, "properties": nicProps}
	b, err := c.do(ctx, http.MethodPut, c.rgPath("Microsoft.Network", "networkInterfaces/"+nicName, networkAPI), nicBody)
	if err != nil {
		return cloudapi.Instance{}, err
	}
	var nic struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(b, &nic)
	if nic.ID == "" {
		nic.ID = fmt.Sprintf("/subscriptions/%s/resourceGroups/%s/providers/Microsoft.Network/networkInterfaces/%s", c.sub, c.rg, nicName)
	}
	img := map[string]any{}
	if req.Image.ID != "" {
		img["id"] = req.Image.ID
	} else {
		v := req.Image.Version
		if v == "" {
			v = "latest"
		}
		img = map[string]any{"publisher": req.Image.Publisher, "offer": req.Image.Offer, "sku": req.Image.SKU, "version": v}
	}
	user := req.RootUser
	if user == "" {
		user = "kryton"
	}
	osProfile := map[string]any{
		"computerName": req.Name, "adminUsername": user,
		"linuxConfiguration": map[string]any{
			"disablePasswordAuthentication": true,
			"ssh":                           map[string]any{"publicKeys": []any{map[string]any{"path": "/home/" + user + "/.ssh/authorized_keys", "keyData": req.SSHKey}}},
		},
	}
	if req.UserData != "" {
		osProfile["customData"] = base64.StdEncoding.EncodeToString([]byte(req.UserData))
	}
	vmBody := map[string]any{
		"location": c.location, "tags": tags,
		"properties": map[string]any{
			"hardwareProfile": map[string]any{"vmSize": req.InstanceType},
			"storageProfile": map[string]any{
				"imageReference": img,
				"osDisk": map[string]any{
					"createOption": "FromImage", "diskSizeGB": req.DiskGiB, "deleteOption": "Delete",
					"managedDisk": map[string]any{"storageAccountType": "StandardSSD_LRS"},
				},
			},
			"osProfile":      osProfile,
			"networkProfile": map[string]any{"networkInterfaces": []any{map[string]any{"id": nic.ID, "properties": map[string]any{"primary": true, "deleteOption": "Delete"}}}},
		},
	}
	vb, err := c.do(ctx, http.MethodPut, c.rgPath("Microsoft.Compute", "virtualMachines/"+req.Name, computeAPI), vmBody)
	if err != nil {
		// Do not leave a NIC behind when the VM was refused (best effort; in-use NICs refuse).
		_, _ = c.do(context.WithoutCancel(ctx), http.MethodDelete, c.rgPath("Microsoft.Network", "networkInterfaces/"+nicName, networkAPI), nil)
		return cloudapi.Instance{}, err
	}
	var vm aVM
	if err := json.Unmarshal(vb, &vm); err != nil {
		return cloudapi.Instance{}, fmt.Errorf("parse VM response: %w", err)
	}
	in := vm.toInstance()
	if in.Name == "" {
		in.ID, in.Name = req.Name, req.Name
	}
	if in.State == cloudapi.StateUnknown {
		in.State = cloudapi.StatePending
	}
	return in, nil
}

type aVM struct {
	Name       string            `json:"name"`
	ID         string            `json:"id"`
	Tags       map[string]string `json:"tags"`
	Properties struct {
		ProvisioningState string `json:"provisioningState"`
		TimeCreated       string `json:"timeCreated"`
		Hardware          struct {
			Size string `json:"vmSize"`
		} `json:"hardwareProfile"`
		Storage struct {
			OSDisk struct {
				Managed struct {
					ID string `json:"id"`
				} `json:"managedDisk"`
			} `json:"osDisk"`
		} `json:"storageProfile"`
		InstanceView struct {
			Statuses []struct {
				Code string `json:"code"`
			} `json:"statuses"`
		} `json:"instanceView"`
	} `json:"properties"`
}

func (v aVM) toInstance() cloudapi.Instance {
	in := cloudapi.Instance{ID: v.Name, Name: v.Name, Tags: v.Tags, Type: v.Properties.Hardware.Size, RootDisk: v.Properties.Storage.OSDisk.Managed.ID, State: v.state()}
	if in.Tags == nil {
		in.Tags = map[string]string{}
	}
	in.Launched, _ = time.Parse(time.RFC3339, v.Properties.TimeCreated)
	return in
}

func (v aVM) hasPower() bool {
	for _, s := range v.Properties.InstanceView.Statuses {
		if strings.HasPrefix(s.Code, "PowerState/") {
			return true
		}
	}
	return false
}

func (v aVM) state() cloudapi.State {
	switch strings.ToLower(v.Properties.ProvisioningState) {
	case "creating":
		return cloudapi.StatePending
	case "deleting":
		return cloudapi.StateTerminating
	case "failed":
		return cloudapi.StateFailed
	}
	for _, s := range v.Properties.InstanceView.Statuses {
		switch s.Code {
		case "PowerState/running":
			return cloudapi.StateRunning
		case "PowerState/starting":
			return cloudapi.StatePending
		case "PowerState/stopping", "PowerState/deallocating":
			return cloudapi.StateStopping
		case "PowerState/stopped", "PowerState/deallocated":
			return cloudapi.StateStopped
		}
	}
	if strings.EqualFold(v.Properties.ProvisioningState, "updating") {
		return cloudapi.StatePending
	}
	return cloudapi.StateUnknown
}

type aNIC struct {
	Properties struct {
		VM *struct {
			ID string `json:"id"`
		} `json:"virtualMachine"`
		IPConfigs []struct {
			Properties struct {
				PrivateIP string `json:"privateIPAddress"`
			} `json:"properties"`
		} `json:"ipConfigurations"`
	} `json:"properties"`
}

type listPage[T any] struct {
	Value []T    `json:"value"`
	Next  string `json:"nextLink"`
}

// pages follows nextLink (bounded) and returns every item.
func pages[T any](ctx context.Context, c *Client, first string) ([]T, error) {
	var out []T
	u := first
	for i := 0; i < 100 && u != ""; i++ {
		b, err := c.do(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		var p listPage[T]
		if err := json.Unmarshal(b, &p); err != nil {
			return nil, fmt.Errorf("parse list: %w", err)
		}
		out = append(out, p.Value...)
		u = p.Next
		if u != "" && !strings.HasPrefix(u, c.endpoint+"/") {
			return nil, errors.New("azure: refusing nextLink outside the ARM endpoint")
		}
	}
	return out, nil
}

// List implements cloudapi.API. The resource group is the scope; tags are
// matched client-side. Power state comes from instanceView, with a per-VM
// GET fallback when the list omits it.
func (c *Client) List(ctx context.Context, tags map[string]string) ([]cloudapi.Instance, error) {
	vms, err := pages[aVM](ctx, c, c.rgPath("Microsoft.Compute", "virtualMachines", computeAPI)+"&$expand=instanceView")
	if err != nil {
		return nil, err
	}
	ips := map[string]string{}
	nics, err := pages[aNIC](ctx, c, c.rgPath("Microsoft.Network", "networkInterfaces", networkAPI))
	if err != nil {
		return nil, err
	}
	for _, n := range nics {
		if n.Properties.VM != nil && len(n.Properties.IPConfigs) > 0 {
			ips[strings.ToLower(n.Properties.VM.ID)] = n.Properties.IPConfigs[0].Properties.PrivateIP
		}
	}
	var out []cloudapi.Instance
	for _, v := range vms {
		if !matches(v.Tags, tags) {
			continue
		}
		if !v.hasPower() && strings.EqualFold(v.Properties.ProvisioningState, "succeeded") {
			if b, err := c.do(ctx, http.MethodGet, c.rgPath("Microsoft.Compute", "virtualMachines/"+v.Name, computeAPI)+"&$expand=instanceView", nil); err == nil {
				var full aVM
				if json.Unmarshal(b, &full) == nil {
					v.Properties.InstanceView = full.Properties.InstanceView
				}
			}
		}
		in := v.toInstance()
		in.PrivateIP = ips[strings.ToLower(v.ID)]
		in.Zone = c.location
		out = append(out, in)
	}
	return out, nil
}

func (c *Client) vmAction(ctx context.Context, method string, inst cloudapi.Instance, verb string) error {
	rest := "virtualMachines/" + url.PathEscape(inst.ID)
	if verb != "" {
		rest += "/" + verb
	}
	_, err := c.do(ctx, method, c.rgPath("Microsoft.Compute", rest, computeAPI), nil)
	return err
}

// Start implements cloudapi.API.
func (c *Client) Start(ctx context.Context, inst cloudapi.Instance) error {
	return c.vmAction(ctx, http.MethodPost, inst, "start")
}

// Stop deallocates, which releases compute billing (disks still bill).
func (c *Client) Stop(ctx context.Context, inst cloudapi.Instance) error {
	return c.vmAction(ctx, http.MethodPost, inst, "deallocate")
}

// Terminate deletes the VM; OS disk and NIC carry deleteOption=Delete.
func (c *Client) Terminate(ctx context.Context, inst cloudapi.Instance) error {
	err := c.vmAction(ctx, http.MethodDelete, inst, "")
	if cloudapi.IsKind(err, cloudapi.KindNotFound) {
		return nil
	}
	return err
}

type aSnap struct {
	Name       string            `json:"name"`
	Tags       map[string]string `json:"tags"`
	Properties struct {
		State string `json:"provisioningState"`
		Time  string `json:"timeCreated"`
	} `json:"properties"`
}

func (a aSnap) toSnapshot() cloudapi.Snapshot {
	s := cloudapi.Snapshot{ID: a.Name, Name: a.Name, Tags: a.Tags}
	if s.Tags == nil {
		s.Tags = map[string]string{}
	}
	switch strings.ToLower(a.Properties.State) {
	case "succeeded":
		s.State = "ready"
	case "failed":
		s.State = "error"
	default:
		s.State = "pending"
	}
	s.Created, _ = time.Parse(time.RFC3339, a.Properties.Time)
	if n := s.Tags[cloudapi.TagName]; n != "" {
		s.Name = n
	}
	return s
}

var nameBad = regexp.MustCompile(`[^a-z0-9-]`)

func snapName(tags map[string]string, name string) string {
	id := strings.ReplaceAll(tags[cloudapi.TagID], "-", "")
	if len(id) > 8 {
		id = id[:8]
	}
	n := strings.Trim(nameBad.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if len(n) > 40 {
		n = n[:40]
	}
	return strings.Trim("k-"+id+"-"+n, "-")
}

// CreateSnapshot copies the OS disk into a snapshot resource.
func (c *Client) CreateSnapshot(ctx context.Context, inst cloudapi.Instance, name string, tags map[string]string) (cloudapi.Snapshot, error) {
	if inst.RootDisk == "" {
		return cloudapi.Snapshot{}, &cloudapi.Error{Kind: cloudapi.KindInvalid, Code: "NoOSDisk", Message: "VM reports no managed OS disk"}
	}
	t := map[string]string{}
	for k, v := range tags {
		t[k] = v
	}
	t[cloudapi.TagName] = name
	cloudName := snapName(tags, name)
	body := map[string]any{
		"location": c.location, "tags": encodeTags(t), "sku": map[string]any{"name": "Standard_LRS"},
		"properties": map[string]any{"creationData": map[string]any{"createOption": "Copy", "sourceResourceId": inst.RootDisk}},
	}
	if _, err := c.do(ctx, http.MethodPut, c.rgPath("Microsoft.Compute", "snapshots/"+cloudName, snapshotAPI), body); err != nil {
		return cloudapi.Snapshot{}, err
	}
	return cloudapi.Snapshot{ID: cloudName, Name: name, State: "pending", Created: time.Now().UTC(), Tags: t}, nil
}

// ListSnapshots implements cloudapi.API.
func (c *Client) ListSnapshots(ctx context.Context, tags map[string]string) ([]cloudapi.Snapshot, error) {
	items, err := pages[aSnap](ctx, c, c.rgPath("Microsoft.Compute", "snapshots", snapshotAPI))
	if err != nil {
		return nil, err
	}
	var out []cloudapi.Snapshot
	for _, a := range items {
		if s := a.toSnapshot(); matches(s.Tags, tags) {
			out = append(out, s)
		}
	}
	return out, nil
}

// DeleteSnapshot implements cloudapi.API.
func (c *Client) DeleteSnapshot(ctx context.Context, s cloudapi.Snapshot) error {
	_, err := c.do(ctx, http.MethodDelete, c.rgPath("Microsoft.Compute", "snapshots/"+url.PathEscape(s.ID), snapshotAPI), nil)
	if cloudapi.IsKind(err, cloudapi.KindNotFound) {
		return nil
	}
	return err
}

var _ cloudapi.API = (*Client)(nil)
