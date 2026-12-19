// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package azure

import (
	"context"
	"encoding/base64"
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

const rgBase = "/subscriptions/sub-1/resourceGroups/rg-kryton"

type fakeARM struct {
	mu     sync.Mutex
	vms    map[string]map[string]any
	nics   map[string]map[string]any
	snaps  map[string]map[string]any
	calls  []string
	apis   map[string]bool
	noView bool // omit instanceView on list to exercise the per-VM fallback
	fail   map[string]int
	srvURL string
}

func (f *fakeARM) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer arm-token" {
		w.WriteHeader(401)
		_, _ = fmt.Fprint(w, `{"error":{"code":"InvalidAuthenticationToken","message":"bad"}}`)
		return
	}
	f.calls = append(f.calls, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
	f.apis[r.URL.Query().Get("api-version")] = true
	for sfx, st := range f.fail {
		if strings.HasSuffix(r.URL.Path, sfx) && r.Method != "GET" {
			delete(f.fail, sfx)
			w.WriteHeader(st)
			_, _ = fmt.Fprint(w, `{"error":{"code":"SkuNotAvailable","message":"The requested size is not available"}}`)
			return
		}
	}
	var body map[string]any
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &body)
	p := r.URL.Path
	name := p[strings.LastIndex(p, "/")+1:]
	switch {
	case r.Method == "GET" && p == rgBase:
		_, _ = fmt.Fprint(w, `{"name":"rg-kryton"}`)
	case r.Method == "PUT" && strings.Contains(p, "/networkInterfaces/"):
		body["id"] = p
		body["name"] = name
		f.nics[name] = body
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(body)
	case r.Method == "PUT" && strings.Contains(p, "/virtualMachines/"):
		body["id"], body["name"] = p, name
		props := body["properties"].(map[string]any)
		props["provisioningState"] = "Creating"
		props["timeCreated"] = "2026-01-02T03:04:05Z"
		f.vms[name] = body
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(body)
	case r.Method == "GET" && strings.HasSuffix(p, "/virtualMachines"):
		items := []any{}
		for _, vm := range f.vms {
			c := map[string]any{}
			for k, v := range vm {
				c[k] = v
			}
			if f.noView {
				pr := map[string]any{}
				for k, v := range c["properties"].(map[string]any) {
					if k != "instanceView" {
						pr[k] = v
					}
				}
				c["properties"] = pr
			}
			items = append(items, c)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"value": items})
	case r.Method == "GET" && strings.Contains(p, "/virtualMachines/"):
		vm, ok := f.vms[name]
		if !ok {
			w.WriteHeader(404)
			_, _ = fmt.Fprint(w, `{"error":{"code":"ResourceNotFound","message":"nope"}}`)
			return
		}
		_ = json.NewEncoder(w).Encode(vm)
	case r.Method == "GET" && strings.HasSuffix(p, "/networkInterfaces"):
		items := []any{}
		for n, nic := range f.nics {
			vmName := strings.TrimSuffix(n, "-nic")
			items = append(items, map[string]any{"name": n, "properties": map[string]any{
				"virtualMachine":   map[string]any{"id": strings.ToUpper(rgBase) + "/providers/Microsoft.Compute/virtualMachines/" + vmName},
				"ipConfigurations": []any{map[string]any{"properties": map[string]any{"privateIPAddress": "10.2.0.4"}}}}})
			_ = nic
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"value": items})
	case r.Method == "POST" && strings.HasSuffix(p, "/start"), r.Method == "POST" && strings.HasSuffix(p, "/deallocate"):
		parts := strings.Split(p, "/")
		vm := f.vms[parts[len(parts)-2]]
		if vm == nil {
			w.WriteHeader(404)
			_, _ = fmt.Fprint(w, `{"error":{"code":"ResourceNotFound","message":"nope"}}`)
			return
		}
		code := "PowerState/running"
		if strings.HasSuffix(p, "deallocate") {
			code = "PowerState/deallocating"
		}
		vm["properties"].(map[string]any)["provisioningState"] = "Succeeded"
		vm["properties"].(map[string]any)["instanceView"] = map[string]any{"statuses": []any{map[string]any{"code": code}}}
		w.WriteHeader(202)
	case r.Method == "DELETE" && strings.Contains(p, "/virtualMachines/"):
		if _, ok := f.vms[name]; !ok {
			w.WriteHeader(204)
			return
		}
		delete(f.vms, name)
		delete(f.nics, name+"-nic") // deleteOption=Delete
		w.WriteHeader(202)
	case r.Method == "DELETE" && strings.Contains(p, "/networkInterfaces/"):
		delete(f.nics, name)
		w.WriteHeader(200)
	case r.Method == "PUT" && strings.Contains(p, "/snapshots/"):
		body["name"] = name
		body["properties"].(map[string]any)["provisioningState"] = "Succeeded"
		body["properties"].(map[string]any)["timeCreated"] = "2026-01-02T03:04:05Z"
		f.snaps[name] = body
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(body)
	case r.Method == "GET" && strings.HasSuffix(p, "/snapshots"):
		items := []any{}
		for _, s := range f.snaps {
			items = append(items, s)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"value": items})
	case r.Method == "DELETE" && strings.Contains(p, "/snapshots/"):
		delete(f.snaps, name)
		w.WriteHeader(200)
	default:
		w.WriteHeader(404)
	}
}

func setup(t *testing.T) (*Client, *fakeARM) {
	f := &fakeARM{vms: map[string]map[string]any{}, nics: map[string]map[string]any{}, snaps: map[string]map[string]any{}, apis: map[string]bool{}, fail: map[string]int{}}
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	f.srvURL = srv.URL
	c, err := New(Config{SubscriptionID: "sub-1", ResourceGroup: "rg-kryton", Location: "westeurope", Endpoint: srv.URL, Tokens: cred.StaticToken("arm-token"),
		HTTP: &cloudapi.HTTP{Retries: 2, Sleep: func(context.Context, time.Duration) error { return nil }}})
	if err != nil {
		t.Fatal(err)
	}
	return c, f
}

func launch() cloudapi.LaunchRequest {
	return cloudapi.LaunchRequest{
		Name: "web-1a2b3c4d", Token: "tok", InstanceType: "Standard_B2s", DiskGiB: 40, UserData: "#cloud-config\n", RootUser: "ubuntu", SSHKey: "ssh-ed25519 AAAAC3Nza test",
		Image:   cloudapi.ImageRef{Publisher: "Canonical", Offer: "ubuntu-24_04-lts", SKU: "server"},
		Network: cloudapi.Network{Subnet: "/subscriptions/sub-1/resourceGroups/rg-net/providers/Microsoft.Network/virtualNetworks/v/subnets/s", SecurityGroups: []string{"/subscriptions/sub-1/resourceGroups/rg-net/providers/Microsoft.Network/networkSecurityGroups/nsg"}},
		Tags:    map[string]string{cloudapi.TagCreatedBy: "kryton", cloudapi.TagTenant: "lab", cloudapi.TagID: "0a1b2c3d-0000-4000-8000-000000000001", cloudapi.TagExpires: "2026-01-02T04:04:05Z", cloudapi.TagLabelPrefix + "a/b": "x"},
	}
}

func TestLaunchCreatesTaggedNICThenVM(t *testing.T) {
	c, f := setup(t)
	in, err := c.Launch(context.Background(), launch())
	if err != nil || in.ID != "web-1a2b3c4d" || in.State != cloudapi.StatePending {
		t.Fatalf("%+v %v", in, err)
	}
	if !strings.HasPrefix(f.calls[0], "PUT "+rgBase+"/providers/Microsoft.Network/networkInterfaces/web-1a2b3c4d-nic") || !strings.HasPrefix(f.calls[1], "PUT "+rgBase+"/providers/Microsoft.Compute/virtualMachines/web-1a2b3c4d") {
		t.Fatalf("call order = %v", f.calls)
	}
	for name, res := range map[string]map[string]any{"nic": f.nics["web-1a2b3c4d-nic"], "vm": f.vms["web-1a2b3c4d"]} {
		tags := res["tags"].(map[string]any)
		if tags["created-by"] != "kryton" || tags["zyvor-tenant"] != "lab" || tags["zyvor-id"] == nil || tags["zyvor-expires"] != "2026-01-02T04:04:05Z" {
			t.Errorf("%s tags = %v", name, tags)
		}
		if _, bad := tags["zyvor-l-a/b"]; bad {
			t.Errorf("%s kept a tag key ARM rejects: %v", name, tags)
		}
		if res["location"] != "westeurope" {
			t.Errorf("%s location = %v", name, res["location"])
		}
	}
	nic := f.nics["web-1a2b3c4d-nic"]["properties"].(map[string]any)
	ip := nic["ipConfigurations"].([]any)[0].(map[string]any)["properties"].(map[string]any)
	if _, hasPublic := ip["publicIPAddress"]; hasPublic || ip["subnet"] == nil || nic["networkSecurityGroup"] == nil {
		t.Errorf("nic properties = %v", nic)
	}
	props := f.vms["web-1a2b3c4d"]["properties"].(map[string]any)
	os := props["storageProfile"].(map[string]any)["osDisk"].(map[string]any)
	nicRef := props["networkProfile"].(map[string]any)["networkInterfaces"].([]any)[0].(map[string]any)["properties"].(map[string]any)
	if os["deleteOption"] != "Delete" || nicRef["deleteOption"] != "Delete" || os["diskSizeGB"] != float64(40) {
		t.Errorf("disk/nic must be deleted with the VM: %v %v", os, nicRef)
	}
	prof := props["osProfile"].(map[string]any)
	cd, _ := base64.StdEncoding.DecodeString(prof["customData"].(string))
	if string(cd) != "#cloud-config\n" || prof["adminUsername"] != "ubuntu" || prof["linuxConfiguration"].(map[string]any)["disablePasswordAuthentication"] != true {
		t.Errorf("osProfile = %v", prof)
	}
	img := props["storageProfile"].(map[string]any)["imageReference"].(map[string]any)
	if img["publisher"] != "Canonical" || img["offer"] != "ubuntu-24_04-lts" || img["version"] != "latest" {
		t.Errorf("image = %v", img)
	}
	if !f.apis[computeAPI] || !f.apis[networkAPI] {
		t.Errorf("api versions used: %v", f.apis)
	}
}

func TestLaunchRefusals(t *testing.T) {
	c, f := setup(t)
	r := launch()
	r.Network.PublicIP = true
	if _, err := c.Launch(context.Background(), r); !cloudapi.IsKind(err, cloudapi.KindInvalid) {
		t.Errorf("public ip: %v", err)
	}
	r = launch()
	r.SSHKey = ""
	if _, err := c.Launch(context.Background(), r); !cloudapi.IsKind(err, cloudapi.KindInvalid) {
		t.Errorf("no ssh key: %v", err)
	}
	r = launch()
	r.Network.Subnet = ""
	if _, err := c.Launch(context.Background(), r); !cloudapi.IsKind(err, cloudapi.KindInvalid) {
		t.Errorf("no subnet: %v", err)
	}
	if len(f.calls) != 0 {
		t.Errorf("refused launches must not call the API: %v", f.calls)
	}
}

func TestFailedVMCleansUpNICAndClassifiesCapacity(t *testing.T) {
	c, f := setup(t)
	f.fail["/virtualMachines/web-1a2b3c4d"] = 409
	_, err := c.Launch(context.Background(), launch())
	if !cloudapi.IsKind(err, cloudapi.KindCapacity) {
		t.Fatalf("err = %v", err)
	}
	if len(f.nics) != 0 {
		t.Errorf("NIC left behind: %v", f.nics)
	}
}

func TestListStatesIPsAndFallback(t *testing.T) {
	for _, noView := range []bool{false, true} {
		c, f := setup(t)
		f.noView = noView
		ctx := context.Background()
		if _, err := c.Launch(ctx, launch()); err != nil {
			t.Fatal(err)
		}
		got, _ := c.List(ctx, map[string]string{cloudapi.TagCreatedBy: "kryton"})
		if len(got) != 1 || got[0].State != cloudapi.StatePending || got[0].PrivateIP != "10.2.0.4" {
			t.Fatalf("noView=%v creating: %+v", noView, got)
		}
		vm := f.vms["web-1a2b3c4d"]["properties"].(map[string]any)
		vm["provisioningState"] = "Succeeded"
		vm["instanceView"] = map[string]any{"statuses": []any{map[string]any{"code": "ProvisioningState/succeeded"}, map[string]any{"code": "PowerState/running"}}}
		got, _ = c.List(ctx, map[string]string{cloudapi.TagTenant: "lab"})
		if got[0].State != cloudapi.StateRunning {
			t.Fatalf("noView=%v running state: %+v", noView, got[0])
		}
		if none, _ := c.List(ctx, map[string]string{cloudapi.TagTenant: "other"}); len(none) != 0 {
			t.Fatalf("tag filter: %v", none)
		}
	}
}

func TestStartStopDeleteSnapshots(t *testing.T) {
	c, f := setup(t)
	ctx := context.Background()
	in, _ := c.Launch(ctx, launch())
	if err := c.Stop(ctx, in); err != nil || !strings.Contains(strings.Join(f.calls, "\n"), "POST "+rgBase+"/providers/Microsoft.Compute/virtualMachines/web-1a2b3c4d/deallocate") {
		t.Fatalf("stop must deallocate: %v %v", err, f.calls)
	}
	if err := c.Start(ctx, in); err != nil {
		t.Fatal(err)
	}
	in.RootDisk = "/subscriptions/sub-1/resourceGroups/rg-kryton/providers/Microsoft.Compute/disks/osdisk"
	tags := map[string]string{cloudapi.TagCreatedBy: "kryton", cloudapi.TagTenant: "lab", cloudapi.TagID: "0a1b2c3d-0000-4000-8000-000000000001"}
	s, err := c.CreateSnapshot(ctx, in, "pre-upgrade", tags)
	if err != nil || s.ID != "k-0a1b2c3d-pre-upgrade" {
		t.Fatalf("%+v %v", s, err)
	}
	props := f.snaps[s.ID]["properties"].(map[string]any)["creationData"].(map[string]any)
	if props["createOption"] != "Copy" || props["sourceResourceId"] != in.RootDisk || f.snaps[s.ID]["tags"].(map[string]any)["created-by"] != "kryton" {
		t.Errorf("snapshot body = %v", f.snaps[s.ID])
	}
	list, _ := c.ListSnapshots(ctx, tags)
	if len(list) != 1 || list[0].Name != "pre-upgrade" || list[0].State != "ready" {
		t.Fatalf("list = %+v", list)
	}
	if err := c.DeleteSnapshot(ctx, list[0]); err != nil || len(f.snaps) != 0 {
		t.Fatal(err)
	}
	if err := c.Terminate(ctx, in); err != nil || len(f.vms) != 0 || len(f.nics) != 0 {
		t.Fatalf("terminate %v vms=%d nics=%d", err, len(f.vms), len(f.nics))
	}
	if err := c.Terminate(ctx, in); err != nil {
		t.Fatalf("second terminate: %v", err)
	}
	if _, err := c.CreateSnapshot(ctx, cloudapi.Instance{}, "x", tags); !cloudapi.IsKind(err, cloudapi.KindInvalid) {
		t.Errorf("no os disk: %v", err)
	}
}

func TestProbeAndAuthAndNextLink(t *testing.T) {
	c, _ := setup(t)
	if err := c.Probe(context.Background()); err != nil {
		t.Fatal(err)
	}
	c.tokens = cred.StaticToken("wrong")
	if err := c.Probe(context.Background()); !cloudapi.IsKind(err, cloudapi.KindAuth) {
		t.Fatalf("auth: %v", err)
	}
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"value":[],"nextLink":"https://attacker.example/steal"}`)
	}))
	defer evil.Close()
	c2, _ := New(Config{SubscriptionID: "s", ResourceGroup: "r", Location: "l", Endpoint: evil.URL, Tokens: cred.StaticToken("t")})
	if _, err := c2.List(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "nextLink") {
		t.Fatalf("nextLink off the ARM endpoint must be refused: %v", err)
	}
}

func TestNewValidates(t *testing.T) {
	if _, err := New(Config{SubscriptionID: "s", Location: "l", Tokens: cred.StaticToken("t")}); err == nil {
		t.Error("resource group required")
	}
	if _, err := New(Config{SubscriptionID: "s", ResourceGroup: "r", Location: "l"}); err == nil {
		t.Error("tokens required")
	}
}
