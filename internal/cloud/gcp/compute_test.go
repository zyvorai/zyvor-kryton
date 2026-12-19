// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package gcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zyvorai/kryton/internal/cloud/cloudapi"
	"github.com/zyvorai/kryton/internal/cloud/cred"
)

type fakeGCE struct {
	mu       sync.Mutex
	insts    map[string]map[string]any
	requests map[string]string // requestId -> instance name
	snaps    map[string]map[string]any
	paths    []string
	filters  []string
	bodies   []map[string]any
	badAuth  int
	failOnce map[string]int // path suffix -> status
}

func newFake() *fakeGCE {
	return &fakeGCE{insts: map[string]map[string]any{}, requests: map[string]string{}, snaps: map[string]map[string]any{}, failOnce: map[string]int{}}
}

const zonePrefix = "/projects/proj-1/zones/europe-west4-a/"

func (f *fakeGCE) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer tok-1" {
		f.badAuth++
		w.WriteHeader(401)
		_, _ = fmt.Fprint(w, `{"error":{"code":401,"message":"bad token"}}`)
		return
	}
	f.paths = append(f.paths, r.Method+" "+r.URL.Path)
	for suffix, st := range f.failOnce {
		if strings.HasSuffix(r.URL.Path, suffix) {
			delete(f.failOnce, suffix)
			w.WriteHeader(st)
			if st == 403 {
				_, _ = fmt.Fprint(w, `{"error":{"code":403,"message":"Quota 'CPUS' exceeded","errors":[{"reason":"quotaExceeded"}]}}`)
			}
			return
		}
	}
	var body map[string]any
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &body)
	f.bodies = append(f.bodies, body)
	p := r.URL.Path
	op := `{"kind":"compute#operation","status":"RUNNING"}`
	switch {
	case r.Method == "POST" && p == zonePrefix[:len(zonePrefix)-1]+"/instances" || r.Method == "POST" && p == "/projects/proj-1/zones/europe-west4-a/instances":
		rid := r.URL.Query().Get("requestId")
		if _, dup := f.requests[rid]; !dup {
			name := body["name"].(string)
			if _, exists := f.insts[name]; exists {
				w.WriteHeader(409)
				_, _ = fmt.Fprint(w, `{"error":{"code":409,"message":"already exists","errors":[{"reason":"alreadyExists"}]}}`)
				return
			}
			f.requests[rid] = name
			body["status"] = "PROVISIONING"
			body["id"] = "123"
			body["creationTimestamp"] = "2026-01-02T03:04:05.000-00:00"
			f.insts[name] = body
		}
		_, _ = fmt.Fprint(w, op)
	case r.Method == "GET" && p == "/projects/proj-1/zones/europe-west4-a/instances":
		f.filters = append(f.filters, r.URL.Query().Get("filter"))
		items := []any{}
		for _, in := range f.insts {
			items = append(items, in)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
	case r.Method == "POST" && strings.HasSuffix(p, "/start"), r.Method == "POST" && strings.HasSuffix(p, "/stop"):
		name := strings.Split(strings.TrimPrefix(p, zonePrefix+"instances/"), "/")[0]
		in, ok := f.insts[name]
		if !ok {
			w.WriteHeader(404)
			_, _ = fmt.Fprint(w, `{"error":{"code":404,"message":"not found","errors":[{"reason":"notFound"}]}}`)
			return
		}
		in["status"] = map[bool]string{true: "RUNNING", false: "STOPPING"}[strings.HasSuffix(p, "/start")]
		_, _ = fmt.Fprint(w, op)
	case r.Method == "DELETE" && strings.HasPrefix(p, zonePrefix+"instances/"):
		name := strings.TrimPrefix(p, zonePrefix+"instances/")
		if _, ok := f.insts[name]; !ok {
			w.WriteHeader(404)
			_, _ = fmt.Fprint(w, `{"error":{"code":404,"message":"not found","errors":[{"reason":"notFound"}]}}`)
			return
		}
		delete(f.insts, name)
		_, _ = fmt.Fprint(w, op)
	case r.Method == "POST" && strings.HasSuffix(p, "/createSnapshot"):
		f.snaps[body["name"].(string)] = map[string]any{"name": body["name"], "labels": body["labels"], "status": "READY", "creationTimestamp": "2026-01-02T03:04:05.000-00:00"}
		_, _ = fmt.Fprint(w, op)
	case r.Method == "GET" && p == "/projects/proj-1/global/snapshots":
		items := []any{}
		for _, s := range f.snaps {
			items = append(items, s)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
	case r.Method == "DELETE" && strings.HasPrefix(p, "/projects/proj-1/global/snapshots/"):
		delete(f.snaps, strings.TrimPrefix(p, "/projects/proj-1/global/snapshots/"))
		_, _ = fmt.Fprint(w, op)
	default:
		w.WriteHeader(404)
	}
}

func setup(t *testing.T) (*Client, *fakeGCE, *[]time.Duration) {
	f := newFake()
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	var sleeps []time.Duration
	c, err := New(Config{Project: "proj-1", Zone: "europe-west4-a", Endpoint: srv.URL, Tokens: cred.StaticToken("tok-1"),
		HTTP: &cloudapi.HTTP{Retries: 2, Sleep: func(_ context.Context, d time.Duration) error { sleeps = append(sleeps, d); return nil }}})
	if err != nil {
		t.Fatal(err)
	}
	return c, f, &sleeps
}

func req() cloudapi.LaunchRequest {
	return cloudapi.LaunchRequest{
		Name: "web-1a2b3c4d", Token: "token-1", InstanceType: "e2-medium", DiskGiB: 30, UserData: "#cloud-config\n",
		Image:   cloudapi.ImageRef{Family: "projects/ubuntu-os-cloud/global/images/family/ubuntu-2204-lts"},
		Network: cloudapi.Network{Subnet: "projects/proj-1/regions/europe-west4/subnetworks/kryton", SecurityGroups: []string{"kryton-fw"}},
		Tags: map[string]string{cloudapi.TagCreatedBy: "kryton", cloudapi.TagTenant: "lab", cloudapi.TagID: "0a1b2c3d-0000-4000-8000-000000000001",
			cloudapi.TagExpires: "2026-01-02T04:04:05Z", cloudapi.TagImage: "ubuntu-22.04", cloudapi.TagName: "web", cloudapi.TagLabelPrefix + "Team": "Ops Team"},
	}
}

func TestLaunchBodyAndLabels(t *testing.T) {
	c, f, _ := setup(t)
	in, err := c.Launch(context.Background(), req())
	if err != nil || in.ID != "web-1a2b3c4d" {
		t.Fatalf("%+v %v", in, err)
	}
	b := f.bodies[0]
	labels := b["labels"].(map[string]any)
	want := map[string]string{"created-by": "kryton", "zyvor-tenant": "lab", "zyvor-id": "0a1b2c3d-0000-4000-8000-000000000001", "zyvor-expires": fmt.Sprint(time.Date(2026, 1, 2, 4, 4, 5, 0, time.UTC).Unix()), "zyvor-image": "ubuntu-22_04", "zyvor-l-team": "ops_team"}
	for k, v := range want {
		if labels[k] != v {
			t.Errorf("label %s = %v, want %s", k, labels[k], v)
		}
	}
	for k, v := range labels {
		if k != strings.ToLower(k) || strings.ContainsAny(k+v.(string), ":. /") {
			t.Errorf("label %q=%q is not GCP-safe", k, v)
		}
	}
	disk := b["disks"].([]any)[0].(map[string]any)
	ip := disk["initializeParams"].(map[string]any)
	if disk["autoDelete"] != true || ip["diskSizeGb"] != "30" || ip["sourceImage"] != "projects/ubuntu-os-cloud/global/images/family/ubuntu-2204-lts" || ip["labels"] == nil {
		t.Errorf("disk = %v", disk)
	}
	ni := b["networkInterfaces"].([]any)[0].(map[string]any)
	if _, has := ni["accessConfigs"]; has {
		t.Error("no external IP must be requested by default")
	}
	if ni["subnetwork"] != "projects/proj-1/regions/europe-west4/subnetworks/kryton" || b["machineType"] != "zones/europe-west4-a/machineTypes/e2-medium" {
		t.Errorf("body = %v", b)
	}
	if b["tags"].(map[string]any)["items"].([]any)[0] != "kryton-fw" {
		t.Errorf("network tags = %v", b["tags"])
	}
	if md := b["metadata"].(map[string]any)["items"].([]any)[0].(map[string]any); md["key"] != "user-data" {
		t.Errorf("metadata = %v", md)
	}
}

func TestPublicIPOnlyWhenConfigured(t *testing.T) {
	c, f, _ := setup(t)
	r := req()
	r.Network.PublicIP = true
	if _, err := c.Launch(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	ni := f.bodies[0]["networkInterfaces"].([]any)[0].(map[string]any)
	if ni["accessConfigs"] == nil {
		t.Error("publicIp=true must add an access config")
	}
}

func TestLaunchIdempotentViaRequestID(t *testing.T) {
	c, f, _ := setup(t)
	for i := 0; i < 2; i++ {
		if _, err := c.Launch(context.Background(), req()); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.insts) != 1 || len(f.requests) != 1 {
		t.Fatalf("instances=%d requests=%d", len(f.insts), len(f.requests))
	}
	for rid := range f.requests {
		if len(rid) != 36 || rid[14] != '5' {
			t.Errorf("requestId %q is not a UUID", rid)
		}
	}
}

func TestListDecodesLabelsAndFilters(t *testing.T) {
	c, f, _ := setup(t)
	_, _ = c.Launch(context.Background(), req())
	f.insts["web-1a2b3c4d"]["status"] = "RUNNING"
	f.insts["web-1a2b3c4d"]["machineType"] = "https://x/zones/z/machineTypes/e2-medium"
	f.insts["web-1a2b3c4d"]["networkInterfaces"] = []any{map[string]any{"networkIP": "10.1.0.4"}}
	f.insts["web-1a2b3c4d"]["disks"] = []any{map[string]any{"boot": true, "source": "https://x/zones/z/disks/web-1a2b3c4d"}}
	got, err := c.List(context.Background(), map[string]string{cloudapi.TagCreatedBy: "kryton", cloudapi.TagTenant: "lab"})
	if err != nil || len(got) != 1 {
		t.Fatalf("%v %v", got, err)
	}
	in := got[0]
	if in.State != cloudapi.StateRunning || in.PrivateIP != "10.1.0.4" || in.RootDisk != "web-1a2b3c4d" || in.Type != "e2-medium" {
		t.Errorf("instance = %+v", in)
	}
	if in.Tags[cloudapi.TagExpires] != "2026-01-02T04:04:05Z" || in.Tags[cloudapi.TagImage] != "ubuntu-22.04" {
		t.Errorf("decoded tags = %v", in.Tags)
	}
	if !strings.Contains(f.filters[0], `labels.created-by = "kryton"`) || !strings.Contains(f.filters[0], `labels.zyvor-tenant = "lab"`) {
		t.Errorf("filter = %q", f.filters[0])
	}
	other, _ := c.List(context.Background(), map[string]string{cloudapi.TagTenant: "someone-else"})
	if len(other) != 0 {
		t.Errorf("client-side match failed: %v", other)
	}
}

func TestLifecycleAndSnapshots(t *testing.T) {
	c, f, _ := setup(t)
	ctx := context.Background()
	in, _ := c.Launch(ctx, req())
	if err := c.Stop(ctx, in); err != nil || f.insts[in.ID]["status"] != "STOPPING" {
		t.Fatalf("stop %v", err)
	}
	if err := c.Start(ctx, in); err != nil || f.insts[in.ID]["status"] != "RUNNING" {
		t.Fatalf("start %v", err)
	}
	tags := map[string]string{cloudapi.TagCreatedBy: "kryton", cloudapi.TagTenant: "lab", cloudapi.TagID: "0a1b2c3d-0000-4000-8000-000000000001"}
	s, err := c.CreateSnapshot(ctx, in, "Before Upgrade", tags)
	if err != nil || s.ID != "k-0a1b2c3d-before-upgrade" {
		t.Fatalf("snapshot %+v %v", s, err)
	}
	list, err := c.ListSnapshots(ctx, tags)
	if err != nil || len(list) != 1 || list[0].Name != "before_upgrade" || list[0].State != "ready" {
		t.Fatalf("list %+v %v", list, err)
	}
	if err := c.DeleteSnapshot(ctx, list[0]); err != nil || len(f.snaps) != 0 {
		t.Fatalf("delete snapshot %v", err)
	}
	if err := c.Terminate(ctx, in); err != nil || len(f.insts) != 0 {
		t.Fatalf("terminate %v", err)
	}
	if err := c.Terminate(ctx, in); err != nil {
		t.Fatalf("second terminate must be a no-op: %v", err)
	}
}

func TestErrorsAndRetries(t *testing.T) {
	c, f, sleeps := setup(t)
	f.failOnce["/instances"] = 503
	if err := c.Probe(context.Background()); err != nil || len(*sleeps) != 1 {
		t.Fatalf("probe after 503: %v sleeps=%v", err, *sleeps)
	}
	f.failOnce["/instances"] = 403
	err := func() error { _, e := c.Launch(context.Background(), req()); return e }()
	if !cloudapi.IsKind(err, cloudapi.KindCapacity) {
		t.Fatalf("quota error kind: %v", err)
	}
	if err := c.Start(context.Background(), cloudapi.Instance{ID: "nope"}); !cloudapi.IsKind(err, cloudapi.KindNotFound) {
		t.Fatalf("404 kind: %v", err)
	}
	bad, _ := New(Config{Project: "proj-1", Zone: "europe-west4-a", Endpoint: strings.TrimSuffix("http://127.0.0.1:1", "/"), Tokens: cred.StaticToken("x"), HTTP: &cloudapi.HTTP{Retries: 1, Sleep: func(context.Context, time.Duration) error { return nil }}})
	if err := bad.Probe(context.Background()); err == nil {
		t.Fatal("unreachable endpoint must fail")
	}
}

func TestSynchronousOperationErrorIsClassified(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"status":"DONE","error":{"errors":[{"code":"ZONE_RESOURCE_POOL_EXHAUSTED","message":"no capacity"}]}}`)
	}))
	defer srv.Close()
	c, _ := New(Config{Project: "p", Zone: "z-a", Endpoint: srv.URL, Tokens: cred.StaticToken("t")})
	_, err := c.Launch(context.Background(), req())
	if !cloudapi.IsKind(err, cloudapi.KindCapacity) {
		t.Fatalf("err = %v", err)
	}
}

func TestBadTokenIsAuthError(t *testing.T) {
	c, f, _ := setup(t)
	c.tokens = cred.StaticToken("wrong")
	if err := c.Probe(context.Background()); !cloudapi.IsKind(err, cloudapi.KindAuth) || f.badAuth != 1 {
		t.Fatalf("err=%v badAuth=%d", err, f.badAuth)
	}
}

func TestImageRefValidation(t *testing.T) {
	c, _, _ := setup(t)
	r := req()
	r.Image = cloudapi.ImageRef{Family: "ubuntu-2204-lts"}
	if _, err := c.Launch(context.Background(), r); !cloudapi.IsKind(err, cloudapi.KindInvalid) {
		t.Fatalf("short family: %v", err)
	}
	r.Image = cloudapi.ImageRef{}
	if _, err := c.Launch(context.Background(), r); !cloudapi.IsKind(err, cloudapi.KindInvalid) {
		t.Fatalf("empty: %v", err)
	}
}

func TestLabelRoundTrip(t *testing.T) {
	in := map[string]string{cloudapi.TagExpires: "2030-05-06T07:08:09Z", cloudapi.TagCreated: "2030-05-06T00:00:00Z", cloudapi.TagImage: "debian-12", cloudapi.TagName: "a-b"}
	out := decodeLabels(encodeLabels(in))
	for k, v := range in {
		if out[k] != v {
			t.Errorf("%s: %q != %q", k, out[k], v)
		}
	}
	if got := sanitizeLabel(strings.Repeat("A", 100)); len(got) != 63 || got != strings.Repeat("a", 63) {
		t.Errorf("sanitize length: %d", len(got))
	}
}

func TestNewValidates(t *testing.T) {
	if _, err := New(Config{Zone: "z-a", Tokens: cred.StaticToken("t")}); err == nil {
		t.Error("project required")
	}
	if _, err := New(Config{Project: "p", Zone: "z-a"}); err == nil {
		t.Error("tokens required")
	}
}
