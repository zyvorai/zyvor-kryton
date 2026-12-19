// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Package gcp is the SDK-free Compute Engine REST driver for Kryton's cloud
// provider. It talks to the v1 API with an OAuth2 bearer from a cred.TokenSource.
package gcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zyvorai/kryton/internal/cloud/cloudapi"
	"github.com/zyvorai/kryton/internal/cloud/cred"
)

// Config configures the Compute client.
type Config struct {
	Project  string
	Zone     string // e.g. europe-west4-a; the region is derived from it
	Endpoint string // default https://compute.googleapis.com/compute/v1
	Tokens   cred.TokenSource
	HTTP     *cloudapi.HTTP
}

// Client implements cloudapi.API over Compute Engine REST.
type Client struct {
	project, zone, region, endpoint string
	tokens                          cred.TokenSource
	http                            *cloudapi.HTTP
}

// New builds a Client; it makes no network calls.
func New(c Config) (*Client, error) {
	if c.Project == "" || c.Zone == "" {
		return nil, errors.New("gcp: project and zone are required")
	}
	if c.Tokens == nil {
		return nil, cloudapi.ErrNoCredentials
	}
	cl := &Client{project: c.Project, zone: c.Zone, tokens: c.Tokens, http: c.HTTP, endpoint: strings.TrimRight(c.Endpoint, "/")}
	if i := strings.LastIndex(c.Zone, "-"); i > 0 {
		cl.region = c.Zone[:i]
	}
	if cl.endpoint == "" {
		cl.endpoint = "https://compute.googleapis.com/compute/v1"
	}
	if cl.http == nil {
		cl.http = &cloudapi.HTTP{}
	}
	return cl, nil
}

// Name implements cloudapi.API.
func (c *Client) Name() string { return "gcp" }

func (c *Client) zonePath(s string) string {
	return fmt.Sprintf("%s/projects/%s/zones/%s/%s", c.endpoint, c.project, c.zone, s)
}

func (c *Client) globalPath(s string) string {
	return fmt.Sprintf("%s/projects/%s/global/%s", c.endpoint, c.project, s)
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
	if err != nil {
		return nil, err
	}
	// Compute returns an Operation for mutations; a synchronous failure is in op.error.
	var op struct {
		Error *struct {
			Errors []struct{ Code, Message string } `json:"errors"`
		} `json:"error"`
	}
	if json.Unmarshal(out, &op) == nil && op.Error != nil && len(op.Error.Errors) > 0 {
		e := op.Error.Errors[0]
		return nil, classifyReason(http.StatusOK, e.Code, e.Message)
	}
	return out, nil
}

type gErr struct {
	Error struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Errors  []struct {
			Reason  string `json:"reason"`
			Message string `json:"message"`
		} `json:"errors"`
	} `json:"error"`
}

func classify(status int, body []byte) *cloudapi.Error {
	var g gErr
	_ = json.Unmarshal(body, &g)
	reason := ""
	if len(g.Error.Errors) > 0 {
		reason = g.Error.Errors[0].Reason
	}
	msg := g.Error.Message
	if msg == "" {
		msg = http.StatusText(status)
	}
	return classifyReason(status, reason, msg)
}

func classifyReason(status int, reason, msg string) *cloudapi.Error {
	e := &cloudapi.Error{Status: status, Code: reason, Message: msg}
	switch {
	case status == http.StatusNotFound || reason == "notFound" || reason == "RESOURCE_NOT_FOUND":
		e.Kind = cloudapi.KindNotFound
	case reason == "alreadyExists" || reason == "RESOURCE_ALREADY_EXISTS" || status == http.StatusConflict:
		e.Kind = cloudapi.KindConflict
	case reason == "quotaExceeded" || reason == "QUOTA_EXCEEDED" || strings.Contains(reason, "RESOURCE_POOL_EXHAUSTED") || reason == "ZONE_RESOURCE_POOL_EXHAUSTED_WITH_DETAILS" || reason == "limitExceeded":
		e.Kind = cloudapi.KindCapacity
	case reason == "rateLimitExceeded" || reason == "userRateLimitExceeded" || status == http.StatusTooManyRequests:
		e.Kind = cloudapi.KindThrottled
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		e.Kind = cloudapi.KindAuth
	case status >= 500:
		e.Kind = cloudapi.KindServer
	case status >= 400 || reason != "":
		e.Kind = cloudapi.KindInvalid
	}
	return e
}

var labelBad = regexp.MustCompile(`[^a-z0-9_-]`)

func sanitizeLabel(s string) string {
	s = labelBad.ReplaceAllString(strings.ToLower(s), "_")
	if len(s) > 63 {
		s = s[:63]
	}
	return s
}

// encodeLabels maps canonical tags to GCP labels: lowercase, [a-z0-9_-], at
// most 63 characters, timestamps as epoch seconds (RFC 3339 has ':').
func encodeLabels(tags map[string]string) map[string]string {
	out := make(map[string]string, len(tags))
	for k, v := range tags {
		if k == cloudapi.TagExpires || k == cloudapi.TagCreated {
			if t, err := time.Parse(time.RFC3339, v); err == nil {
				v = strconv.FormatInt(t.Unix(), 10)
			}
		}
		out[sanitizeLabel(k)] = sanitizeLabel(v)
	}
	return out
}

func decodeLabels(labels map[string]string) map[string]string {
	out := make(map[string]string, len(labels))
	for k, v := range labels {
		switch k {
		case cloudapi.TagExpires, cloudapi.TagCreated:
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				v = time.Unix(n, 0).UTC().Format(time.RFC3339)
			}
		case cloudapi.TagImage:
			v = strings.ReplaceAll(v, "_", ".")
		}
		out[k] = v
	}
	return out
}

func filterExpr(tags map[string]string) string {
	enc := encodeLabels(tags)
	keys := make([]string, 0, len(enc))
	for k := range enc {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf(`labels.%s = "%s"`, k, enc[k]))
	}
	return strings.Join(parts, " AND ")
}

func matches(have, want map[string]string) bool {
	for k, v := range want {
		if have[k] != v {
			return false
		}
	}
	return true
}

// Probe lists the zone's machine types with maxResults=1 (read-only).
func (c *Client) Probe(ctx context.Context) error {
	_, err := c.do(ctx, http.MethodGet, c.zonePath("instances")+"?maxResults=1", nil)
	return err
}

// uuidFromToken makes a stable UUID-shaped requestId from an arbitrary token.
func uuidFromToken(tok string) string {
	h := sha256.Sum256([]byte(tok))
	h[6] = (h[6] & 0x0f) | 0x50
	h[8] = (h[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", h[0:4], h[4:6], h[6:8], h[8:10], h[10:16])
}

// Launch inserts an instance with requestId derived from the token.
func (c *Client) Launch(ctx context.Context, req cloudapi.LaunchRequest) (cloudapi.Instance, error) {
	src := req.Image.ID
	if src == "" {
		src = req.Image.Family
		if src != "" && !strings.Contains(src, "/") {
			return cloudapi.Instance{}, &cloudapi.Error{Kind: cloudapi.KindInvalid, Code: "ImageRef", Message: "gcp image family must be projects/<project>/global/images/family/<family>"}
		}
	}
	if src == "" {
		return cloudapi.Instance{}, &cloudapi.Error{Kind: cloudapi.KindInvalid, Code: "ImageRef", Message: "gcp image needs id or family"}
	}
	labels := encodeLabels(req.Tags)
	ni := map[string]any{}
	if req.Network.Network != "" {
		ni["network"] = req.Network.Network
	}
	if req.Network.Subnet != "" {
		ni["subnetwork"] = req.Network.Subnet
	}
	if req.Network.PublicIP {
		ni["accessConfigs"] = []map[string]any{{"type": "ONE_TO_ONE_NAT", "name": "External NAT"}}
	}
	body := map[string]any{
		"name":        req.Name,
		"machineType": fmt.Sprintf("zones/%s/machineTypes/%s", c.zone, req.InstanceType),
		"labels":      labels,
		"disks": []map[string]any{{
			"boot": true, "autoDelete": true,
			"initializeParams": map[string]any{
				"sourceImage": src, "diskSizeGb": strconv.Itoa(req.DiskGiB), "labels": labels,
				"diskType": fmt.Sprintf("projects/%s/zones/%s/diskTypes/pd-balanced", c.project, c.zone),
			},
		}},
		"networkInterfaces": []map[string]any{ni},
	}
	if len(req.Network.SecurityGroups) > 0 {
		body["tags"] = map[string]any{"items": req.Network.SecurityGroups} // network tags select firewall rules
	}
	if req.UserData != "" {
		body["metadata"] = map[string]any{"items": []map[string]string{{"key": "user-data", "value": req.UserData}}}
	}
	if _, err := c.do(ctx, http.MethodPost, c.zonePath("instances")+"?requestId="+uuidFromToken(req.Token), body); err != nil {
		return cloudapi.Instance{}, err
	}
	return cloudapi.Instance{ID: req.Name, Name: req.Name, State: cloudapi.StatePending, Tags: req.Tags, Type: req.InstanceType, Zone: c.zone, RootDisk: req.Name, Launched: time.Now().UTC()}, nil
}

type gInstance struct {
	ID                string            `json:"id"`
	Name              string            `json:"name"`
	Status            string            `json:"status"`
	Labels            map[string]string `json:"labels"`
	CreationTimestamp string            `json:"creationTimestamp"`
	MachineType       string            `json:"machineType"`
	Disks             []struct {
		Boot   bool   `json:"boot"`
		Source string `json:"source"`
	} `json:"disks"`
	NetworkInterfaces []struct {
		NetworkIP     string `json:"networkIP"`
		AccessConfigs []struct {
			NatIP string `json:"natIP"`
		} `json:"accessConfigs"`
	} `json:"networkInterfaces"`
}

func (g gInstance) toInstance(zone string) cloudapi.Instance {
	in := cloudapi.Instance{ID: g.Name, Name: g.Name, Zone: zone, Type: path.Base(g.MachineType), Tags: decodeLabels(g.Labels), State: mapState(g.Status)}
	in.Launched, _ = time.Parse(time.RFC3339, g.CreationTimestamp)
	for _, d := range g.Disks {
		if d.Boot {
			in.RootDisk = path.Base(d.Source)
		}
	}
	if len(g.NetworkInterfaces) > 0 {
		in.PrivateIP = g.NetworkInterfaces[0].NetworkIP
		if ac := g.NetworkInterfaces[0].AccessConfigs; len(ac) > 0 {
			in.PublicIP = ac[0].NatIP
		}
	}
	return in
}

func mapState(s string) cloudapi.State {
	switch s {
	case "PROVISIONING", "STAGING":
		return cloudapi.StatePending
	case "RUNNING":
		return cloudapi.StateRunning
	case "STOPPING", "SUSPENDING":
		return cloudapi.StateStopping
	case "TERMINATED", "STOPPED", "SUSPENDED":
		return cloudapi.StateStopped
	}
	return cloudapi.StateUnknown
}

// List implements cloudapi.API. Matching is re-checked client-side.
func (c *Client) List(ctx context.Context, tags map[string]string) ([]cloudapi.Instance, error) {
	var out []cloudapi.Instance
	token := ""
	for page := 0; page < 100; page++ {
		q := url.Values{"maxResults": {"500"}}
		if f := filterExpr(tags); f != "" {
			q.Set("filter", f)
		}
		if token != "" {
			q.Set("pageToken", token)
		}
		b, err := c.do(ctx, http.MethodGet, c.zonePath("instances")+"?"+q.Encode(), nil)
		if err != nil {
			return nil, err
		}
		var r struct {
			Items []gInstance `json:"items"`
			Next  string      `json:"nextPageToken"`
		}
		if err := json.Unmarshal(b, &r); err != nil {
			return nil, fmt.Errorf("parse instances list: %w", err)
		}
		for _, g := range r.Items {
			if in := g.toInstance(c.zone); matches(in.Tags, tags) {
				out = append(out, in)
			}
		}
		if r.Next == "" {
			break
		}
		token = r.Next
	}
	return out, nil
}

func (c *Client) act(ctx context.Context, method string, inst cloudapi.Instance, verb string) error {
	p := "instances/" + url.PathEscape(inst.ID)
	if verb != "" {
		p += "/" + verb
	}
	_, err := c.do(ctx, method, c.zonePath(p), nil)
	return err
}

// Start implements cloudapi.API.
func (c *Client) Start(ctx context.Context, inst cloudapi.Instance) error {
	return c.act(ctx, http.MethodPost, inst, "start")
}

// Stop implements cloudapi.API.
func (c *Client) Stop(ctx context.Context, inst cloudapi.Instance) error {
	return c.act(ctx, http.MethodPost, inst, "stop")
}

// Terminate deletes the instance; its boot disk was created with autoDelete.
func (c *Client) Terminate(ctx context.Context, inst cloudapi.Instance) error {
	err := c.act(ctx, http.MethodDelete, inst, "")
	if cloudapi.IsKind(err, cloudapi.KindNotFound) {
		return nil
	}
	return err
}

type gSnapshot struct {
	Name   string            `json:"name"`
	Status string            `json:"status"`
	Time   string            `json:"creationTimestamp"`
	Labels map[string]string `json:"labels"`
}

func (g gSnapshot) toSnapshot() cloudapi.Snapshot {
	s := cloudapi.Snapshot{ID: g.Name, Name: g.Name, Tags: decodeLabels(g.Labels)}
	switch g.Status {
	case "READY":
		s.State = "ready"
	case "FAILED":
		s.State = "error"
	default:
		s.State = "pending"
	}
	s.Created, _ = time.Parse(time.RFC3339, g.Time)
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

// CreateSnapshot snapshots the boot disk.
func (c *Client) CreateSnapshot(ctx context.Context, inst cloudapi.Instance, name string, tags map[string]string) (cloudapi.Snapshot, error) {
	if inst.RootDisk == "" {
		return cloudapi.Snapshot{}, &cloudapi.Error{Kind: cloudapi.KindInvalid, Code: "NoBootDisk", Message: "instance reports no boot disk"}
	}
	cloudName := snapName(tags, name)
	t := map[string]string{}
	for k, v := range tags {
		t[k] = v
	}
	t[cloudapi.TagName] = name
	body := map[string]any{"name": cloudName, "labels": encodeLabels(t)}
	if _, err := c.do(ctx, http.MethodPost, c.zonePath("disks/"+url.PathEscape(inst.RootDisk)+"/createSnapshot"), body); err != nil {
		return cloudapi.Snapshot{}, err
	}
	return cloudapi.Snapshot{ID: cloudName, Name: name, State: "pending", Created: time.Now().UTC(), Tags: t}, nil
}

// ListSnapshots implements cloudapi.API.
func (c *Client) ListSnapshots(ctx context.Context, tags map[string]string) ([]cloudapi.Snapshot, error) {
	var out []cloudapi.Snapshot
	token := ""
	for page := 0; page < 100; page++ {
		q := url.Values{"maxResults": {"500"}}
		if f := filterExpr(tags); f != "" {
			q.Set("filter", f)
		}
		if token != "" {
			q.Set("pageToken", token)
		}
		b, err := c.do(ctx, http.MethodGet, c.globalPath("snapshots")+"?"+q.Encode(), nil)
		if err != nil {
			return nil, err
		}
		var r struct {
			Items []gSnapshot `json:"items"`
			Next  string      `json:"nextPageToken"`
		}
		if err := json.Unmarshal(b, &r); err != nil {
			return nil, fmt.Errorf("parse snapshots list: %w", err)
		}
		for _, g := range r.Items {
			if s := g.toSnapshot(); matches(s.Tags, tags) {
				out = append(out, s)
			}
		}
		if r.Next == "" {
			break
		}
		token = r.Next
	}
	return out, nil
}

// DeleteSnapshot implements cloudapi.API.
func (c *Client) DeleteSnapshot(ctx context.Context, s cloudapi.Snapshot) error {
	_, err := c.do(ctx, http.MethodDelete, c.globalPath("snapshots/"+url.PathEscape(s.ID)), nil)
	if cloudapi.IsKind(err, cloudapi.KindNotFound) {
		return nil
	}
	return err
}

var _ cloudapi.API = (*Client)(nil)
