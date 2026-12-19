// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package mcp

import (
	"bytes"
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
)

const testToken = "throwaway-test-token-1234567890"

// fakeAPI is a tiny stand-in for krytond.
type fakeAPI struct {
	mu       sync.Mutex
	machines map[string]map[string]any
	idem     map[string]string
	reqs     []string
	lastBody map[string]any
	protect  map[string]bool
	seq      int
	badAuth  int
}

func uuidN(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }

func newFake(t *testing.T) (*fakeAPI, *Client) {
	f := &fakeAPI{machines: map[string]map[string]any{}, idem: map[string]string{}, protect: map[string]bool{}}
	mux := http.NewServeMux()
	wr := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	apiErr := func(w http.ResponseWriter, code int, c, m string) {
		wr(w, code, map[string]any{"error": map[string]any{"code": c, "message": m, "hint": "echo " + testToken}})
	}
	mux.HandleFunc("/api/v1/", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.reqs = append(f.reqs, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			f.badAuth++
			apiErr(w, 401, "UNAUTHORIZED", "no")
			return
		}
		p := strings.TrimPrefix(r.URL.Path, "/api/v1/")
		switch {
		case p == "images":
			wr(w, 200, map[string]any{"items": []map[string]any{
				{"id": "windows-11-enterprise", "name": "Windows 11", "os": "windows", "minCpu": 4, "minMemoryMiB": 8192, "defaultDiskGiB": 80, "ready": true},
				{"id": "ubuntu-24.04", "name": "Ubuntu 24.04", "os": "linux", "minCpu": 1, "minMemoryMiB": 1024, "defaultDiskGiB": 20, "ready": true, "defaultUser": "ubuntu"},
			}})
		case p == "me":
			wr(w, 200, map[string]any{"name": "k", "role": "operator"})
		case p == "events" || p == "summary":
			wr(w, 200, map[string]any{"items": []any{}})
		case p == "doctor":
			wr(w, 200, map[string]any{"healthy": true, "findings": []any{}})
		case strings.HasPrefix(p, "quotas/"):
			wr(w, 200, map[string]any{"project": "default", "limits": map[string]any{"maxMachines": 10}})
		case p == "machines" && r.Method == "POST":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.lastBody = body
			key := r.Header.Get("Idempotency-Key")
			if id, ok := f.idem[key]; ok {
				w.Header().Set("Idempotent-Replay", "true")
				wr(w, 201, f.machines[id])
				return
			}
			f.seq++
			id := uuidN(f.seq)
			spec := map[string]any{"name": body["name"], "image": body["image"], "compute": body["compute"], "disk": body["disk"], "labels": body["labels"]}
			m := map[string]any{"id": id, "project": "default", "provider": "demo", "state": "provisioning", "spec": spec}
			if body["image"] == "windows-11-enterprise" {
				m["generatedPassword"] = "S3cr3t-Pa55"
			}
			f.machines[id] = m
			f.idem[key] = id
			wr(w, 201, m)
		case p == "machines" && r.Method == "GET":
			items := []any{}
			for _, m := range f.machines {
				if n := r.URL.Query().Get("name"); n != "" && !strings.Contains(m["spec"].(map[string]any)["name"].(string), n) {
					continue
				}
				items = append(items, m)
			}
			wr(w, 200, map[string]any{"items": items})
		case p == "machines/actions":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.lastBody = body
			n := len(f.machines)
			if ids, ok := body["ids"].([]any); ok {
				n = len(ids)
			}
			wr(w, 200, map[string]any{"total": n, "succeeded": n, "failed": 0, "results": []any{}})
		case strings.HasPrefix(p, "machines/"):
			rest := strings.Split(strings.TrimPrefix(p, "machines/"), "/")
			m, ok := f.machines[rest[0]]
			if !ok {
				apiErr(w, 404, "NOT_FOUND", "no machine")
				return
			}
			switch {
			case len(rest) == 1 && r.Method == "GET":
				out := map[string]any{}
				for k, v := range m {
					out[k] = v
				}
				delete(out, "generatedPassword")
				if f.protect[rest[0]] {
					out["protection"] = map[string]any{"reason": "prod database", "setAt": time.Now()}
				}
				wr(w, 200, out)
			case len(rest) == 1 && r.Method == "DELETE":
				if f.protect[rest[0]] {
					apiErr(w, 409, "MACHINE_PROTECTED", "protected")
					return
				}
				delete(f.machines, rest[0])
				w.WriteHeader(204)
			case rest[1] == "ready":
				apiErr(w, 501, "UNSUPPORTED", "no guest management")
			default:
				wr(w, 200, map[string]any{"ok": true, "action": rest[1]})
			}
		default:
			apiErr(w, 404, "NOT_FOUND", "no route")
		}
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return f, NewClient(ts.URL, testToken, "default")
}

func policy() Policy {
	p := DefaultPolicy()
	p.AllowWrite, p.AllowDestructive, p.Project = true, true, "default"
	return p
}

func newTest(t *testing.T, mod func(*Policy)) (*Server, *fakeAPI) {
	f, c := newFake(t)
	p := policy()
	if mod != nil {
		mod(&p)
	}
	return New(c, p, nil).Server("test"), f
}

func rpc(t *testing.T, s *Server, method string, params any) map[string]any {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	out := s.Handle(context.Background(), b)
	if out == nil {
		t.Fatalf("%s: no reply", method)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("bad reply %s: %v", out, err)
	}
	return m
}

// call runs a tool and returns (text, isError).
func call(t *testing.T, s *Server, name string, args any) (string, bool) {
	t.Helper()
	m := rpc(t, s, "tools/call", map[string]any{"name": name, "arguments": args})
	if m["error"] != nil {
		return fmt.Sprint(m["error"]), true
	}
	res := m["result"].(map[string]any)
	text := res["content"].([]any)[0].(map[string]any)["text"].(string)
	return text, res["isError"].(bool)
}

func mustOK(t *testing.T, s *Server, name string, args any) map[string]any {
	t.Helper()
	text, isErr := call(t, s, name, args)
	if isErr {
		t.Fatalf("%s failed: %s", name, text)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%s: not JSON: %q", name, text)
	}
	return out
}

func mustFail(t *testing.T, s *Server, name string, args any, want string) {
	t.Helper()
	text, isErr := call(t, s, name, args)
	if !isErr || !strings.Contains(text, want) {
		t.Fatalf("%s: want error containing %q, got isError=%v %q", name, want, isErr, text)
	}
}

func TestInitializeNegotiatesVersion(t *testing.T) {
	s, _ := newTest(t, nil)
	r := rpc(t, s, "initialize", map[string]any{"protocolVersion": "2025-03-26"})["result"].(map[string]any)
	if r["protocolVersion"] != "2025-03-26" {
		t.Errorf("version = %v", r["protocolVersion"])
	}
	r = rpc(t, s, "initialize", map[string]any{"protocolVersion": "1999-01-01"})["result"].(map[string]any)
	if r["protocolVersion"] != ProtocolVersion {
		t.Errorf("unknown version should answer %s, got %v", ProtocolVersion, r["protocolVersion"])
	}
	caps := r["capabilities"].(map[string]any)
	for _, c := range []string{"tools", "resources", "prompts"} {
		if caps[c] == nil {
			t.Errorf("missing capability %s", c)
		}
	}
	if r["serverInfo"].(map[string]any)["name"] != "kryton" {
		t.Errorf("serverInfo = %v", r["serverInfo"])
	}
	if rpc(t, s, "ping", nil)["result"] == nil {
		t.Error("ping")
	}
}

func listed(t *testing.T, s *Server) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, x := range rpc(t, s, "tools/list", nil)["result"].(map[string]any)["tools"].([]any) {
		tool := x.(map[string]any)
		out[tool["name"].(string)] = tool
	}
	return out
}

func TestToolsListSchemasAreValid(t *testing.T) {
	s, _ := newTest(t, nil)
	tools := listed(t, s)
	for _, want := range []string{"list_templates", "list_machines", "get_machine", "create_machine", "start_machine", "stop_machine", "restart_machine",
		"snapshot_create", "snapshot_list", "snapshot_restore", "delete_machine", "bulk_action", "run_job", "job_status", "machine_ready", "get_rdp",
		"console_info", "events_recent", "quota_status", "fleet_summary", "doctor", "session_info"} {
		if tools[want] == nil {
			t.Errorf("tool %s is not listed", want)
		}
	}
	for name, tool := range tools {
		if tool["description"].(string) == "" {
			t.Errorf("%s has no description", name)
		}
		sch := tool["inputSchema"].(map[string]any)
		if sch["type"] != "object" {
			t.Errorf("%s schema type = %v", name, sch["type"])
		}
		pr, _ := sch["properties"].(map[string]any)
		if pr == nil {
			t.Errorf("%s has no properties map", name)
		}
		if req, ok := sch["required"].([]any); ok {
			for _, r := range req {
				if _, ok := pr[r.(string)]; !ok {
					t.Errorf("%s requires unknown property %v", name, r)
				}
			}
		}
		for pn, pv := range pr {
			pm := pv.(map[string]any)
			if pm["type"] == nil {
				t.Errorf("%s.%s has no type", name, pn)
			}
		}
		ann := tool["annotations"].(map[string]any)
		if _, ok := ann["readOnlyHint"].(bool); !ok {
			t.Errorf("%s has no readOnlyHint", name)
		}
	}
	// annotations agree with behaviour
	if tools["list_machines"]["annotations"].(map[string]any)["readOnlyHint"] != true {
		t.Error("list_machines should be readOnly")
	}
	del := tools["delete_machine"]["annotations"].(map[string]any)
	if del["readOnlyHint"] != false || del["destructiveHint"] != true || del["idempotentHint"] != true {
		t.Errorf("delete_machine annotations = %v", del)
	}
	if tools["stop_machine"]["annotations"].(map[string]any)["destructiveHint"] != false {
		t.Error("stop_machine is not destructive")
	}
	// the whole response must be valid JSON a client can round-trip
	if _, err := json.Marshal(tools); err != nil {
		t.Fatal(err)
	}
}

func TestReadOnlyAndGates(t *testing.T) {
	ro, _ := newTest(t, func(p *Policy) { p.ReadOnly = true })
	for name, tool := range listed(t, ro) {
		if tool["annotations"].(map[string]any)["readOnlyHint"] != true {
			t.Errorf("read-only mode lists writer %s", name)
		}
	}
	mustFail(t, ro, "create_machine", map[string]any{"name": "a", "template": "ubuntu-24.04"}, "read-only")

	noWrite, _ := newTest(t, func(p *Policy) { p.AllowWrite = false })
	if listed(t, noWrite)["create_machine"] != nil {
		t.Error("writes must need --allow-write")
	}
	mustFail(t, noWrite, "start_machine", map[string]any{"machine": uuidN(1)}, "--allow-write")

	noDestr, _ := newTest(t, func(p *Policy) { p.AllowDestructive = false })
	tools := listed(t, noDestr)
	for _, n := range []string{"delete_machine", "snapshot_restore", "bulk_action", "run_job"} {
		if tools[n] != nil {
			t.Errorf("%s offered without --allow-destructive", n)
		}
	}
	if tools["create_machine"] == nil || tools["stop_machine"] == nil {
		t.Error("non-destructive writers should remain")
	}
	mustFail(t, noDestr, "delete_machine", map[string]any{"machine": "x", "confirm": "x"}, "--allow-destructive")

	// ReadOnly overrides everything
	both, _ := newTest(t, func(p *Policy) { p.ReadOnly = true; p.AllowWrite = true; p.AllowDestructive = true })
	if listed(t, both)["delete_machine"] != nil {
		t.Error("--read-only must win")
	}
}

func TestAllowList(t *testing.T) {
	s, _ := newTest(t, func(p *Policy) { p.Allow = []string{"list_machines", "create_machine"} })
	tools := listed(t, s)
	if len(tools) != 2 || tools["list_machines"] == nil || tools["create_machine"] == nil {
		t.Errorf("allow-list ignored: %v", len(tools))
	}
	mustFail(t, s, "doctor", nil, "allow-list")
}

func TestCreateMachine(t *testing.T) {
	s, f := newTest(t, nil)
	out := mustOK(t, s, "create_machine", map[string]any{"name": "dev1", "template": "windows-11-enterprise", "os": "windows"})
	if out["name"] != "dev1" || out["idempotentReplay"] != false {
		t.Errorf("create = %v", out)
	}
	body := f.lastBody
	labels := body["labels"].(map[string]any)
	if labels["created-by"] != "mcp" {
		t.Errorf("labels = %v", labels)
	}
	if body["ttlMinutes"].(float64) != 240 {
		t.Errorf("default ttl not applied: %v", body["ttlMinutes"])
	}
	if c := body["compute"].(map[string]any); c["cpu"].(float64) != 4 || c["memoryMiB"].(float64) != 8192 {
		t.Errorf("template minimums not used: %v", c)
	}
	if !strings.Contains(out["note"].(string), "withholds") || out["generatedPassword"] != nil {
		t.Errorf("password must be withheld: %v", out)
	}
	// identical retry replays and does not use up the cap
	out = mustOK(t, s, "create_machine", map[string]any{"name": "dev1", "template": "windows-11-enterprise"})
	if out["idempotentReplay"] != true {
		t.Errorf("retry should replay: %v", out)
	}
	si := mustOK(t, s, "session_info", nil)
	if si["caps"].(map[string]any)["created"].(float64) != 1 {
		t.Errorf("replay counted against cap: %v", si["caps"])
	}
	if si["identity"] == nil {
		t.Error("session_info lacks identity")
	}
}

func TestCreateRevealPassword(t *testing.T) {
	s, _ := newTest(t, func(p *Policy) { p.RevealPassword = true })
	out := mustOK(t, s, "create_machine", map[string]any{"name": "dev1", "template": "windows-11-enterprise"})
	if out["generatedPassword"] != "S3cr3t-Pa55" {
		t.Errorf("opt-in reveal failed: %v", out)
	}
}

func TestCreateCapsAndValidation(t *testing.T) {
	s, _ := newTest(t, func(p *Policy) {
		p.MaxCreate = 2
		p.MaxCPU = 4
		p.MaxMemoryMiB = 8192
		p.MaxDiskGiB = 100
		p.MaxTTLMin = 60
	})
	win := func(extra map[string]any) map[string]any {
		m := map[string]any{"name": "a", "template": "windows-11-enterprise", "ttl_minutes": 30}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	mustFail(t, s, "create_machine", win(map[string]any{"cpu": 8}), "cap of 4")
	mustFail(t, s, "create_machine", win(map[string]any{"memory_mib": 65536}), "cap of 8192")
	mustFail(t, s, "create_machine", win(map[string]any{"disk_gib": 500}), "cap of 100")
	mustFail(t, s, "create_machine", win(map[string]any{"ttl_minutes": 600}), "TTL of 1 to 60")
	mustFail(t, s, "create_machine", win(map[string]any{"labels": map[string]any{"created-by": "human"}}), "reserved")
	mustFail(t, s, "create_machine", win(map[string]any{"template": "nope"}), "unknown template")
	mustFail(t, s, "create_machine", win(map[string]any{"os": "linux"}), "not linux")
	mustFail(t, s, "create_machine", map[string]any{"name": "x", "template": "ubuntu-24.04"}, "ssh_authorized_keys")
	mustFail(t, s, "create_machine", map[string]any{"name": "x", "template": "ubuntu-24.04", "ssh_authorized_keys": []string{"-----BEGIN OPENSSH PRIVATE KEY-----"}}, "PUBLIC")
	mustFail(t, s, "create_machine", win(map[string]any{"bogus": 1}), "invalid arguments")
	ok := func(name string) {
		mustOK(t, s, "create_machine", win(map[string]any{"name": name}))
	}
	ok("a1")
	ok("a2")
	mustFail(t, s, "create_machine", win(map[string]any{"name": "a3"}), "already created 2")
}

func TestLinuxCreateSendsKeysAndIdempotencyKey(t *testing.T) {
	s, f := newTest(t, nil)
	mustOK(t, s, "create_machine", map[string]any{"name": "l1", "template": "ubuntu-24.04", "ssh_authorized_keys": []string{"ssh-ed25519 AAAAC3 test@x"}, "idempotency_key": "order:1"})
	init := f.lastBody["initialization"].(map[string]any)
	if init["sshAuthorizedKeys"].([]any)[0] != "ssh-ed25519 AAAAC3 test@x" {
		t.Errorf("init = %v", init)
	}
	if _, ok := f.idem["order:1"]; !ok {
		t.Errorf("explicit idempotency key not sent: %v", f.idem)
	}
	mustFail(t, s, "create_machine", map[string]any{"name": "l2", "template": "ubuntu-24.04", "ssh_authorized_keys": []string{"ssh-ed25519 A"}, "idempotency_key": "bad key!"}, "idempotency_key")
}

func TestDeleteConfirmScopeAndProtection(t *testing.T) {
	s, f := newTest(t, nil)
	created := mustOK(t, s, "create_machine", map[string]any{"name": "dev1", "template": "windows-11-enterprise"})
	id := created["id"].(string)

	mustFail(t, s, "delete_machine", map[string]any{"machine": "dev1"}, "confirm must equal")
	mustFail(t, s, "delete_machine", map[string]any{"machine": "dev1", "confirm": "yes"}, `confirm must equal the machine name "dev1"`)
	if _, ok := f.machines[id]; !ok {
		t.Fatal("deleted without confirm")
	}
	dry := mustOK(t, s, "delete_machine", map[string]any{"machine": "dev1", "confirm": "dev1", "dry_run": true})
	if dry["dryRun"] != true || f.machines[id] == nil {
		t.Errorf("dry run deleted: %v", dry)
	}
	f.protect[id] = true
	mustFail(t, s, "delete_machine", map[string]any{"machine": id, "confirm": "dev1"}, "delete-protected")
	delete(f.protect, id)
	out := mustOK(t, s, "delete_machine", map[string]any{"machine": "dev1", "confirm": "dev1"})
	if out["deleted"] != "dev1" || f.machines[id] != nil {
		t.Errorf("delete = %v", out)
	}

	// a machine we did not create
	fid := uuidN(900)
	f.machines[fid] = map[string]any{"id": fid, "state": "running", "spec": map[string]any{"name": "prod-db", "labels": map[string]any{"env": "prod"}}}
	mustFail(t, s, "delete_machine", map[string]any{"machine": "prod-db", "confirm": "prod-db"}, "not labelled created-by=mcp")
	mustFail(t, s, "stop_machine", map[string]any{"machine": fid}, "not labelled")
	mustOK(t, s, "start_machine", map[string]any{"machine": fid}) // start is not scoped
	if f.machines[fid] == nil {
		t.Fatal("foreign machine was removed")
	}
	all, f2 := newTest(t, func(p *Policy) { p.ManageAll = true })
	f2.machines[fid] = f.machines[fid]
	mustOK(t, all, "delete_machine", map[string]any{"machine": fid, "confirm": "prod-db"})
}

func TestBulkActionGuards(t *testing.T) {
	s, f := newTest(t, nil)
	for i := 1; i <= 2; i++ {
		mustOK(t, s, "create_machine", map[string]any{"name": fmt.Sprintf("m%d", i), "template": "windows-11-enterprise"})
	}
	r := mustOK(t, s, "bulk_action", map[string]any{"action": "delete", "selector": "env=ci"})
	if r["dryRun"] != true {
		t.Errorf("bulk must default to dry run: %v", r)
	}
	if sel := f.lastBody["selector"].(string); sel != "env=ci,created-by=mcp" {
		t.Errorf("selector not narrowed: %q", sel)
	}
	if f.lastBody["dryRun"] != true {
		t.Error("dry run flag not sent")
	}
	mustFail(t, s, "bulk_action", map[string]any{"action": "delete", "selector": "env=ci", "dry_run": false}, "confirm_count=2")
	mustFail(t, s, "bulk_action", map[string]any{"action": "delete", "selector": "env=ci", "dry_run": false, "confirm_count": 1}, "confirm_count=2")
	r = mustOK(t, s, "bulk_action", map[string]any{"action": "delete", "selector": "env=ci", "dry_run": false, "confirm_count": 2})
	if r["dryRun"] != false || f.lastBody["confirm"] != true || f.lastBody["dryRun"] != false {
		t.Errorf("real delete = %v body=%v", r, f.lastBody)
	}
	mustFail(t, s, "bulk_action", map[string]any{"action": "delete"}, "exactly one of ids or selector")
	mustFail(t, s, "bulk_action", map[string]any{"action": "explode", "selector": "a=b"}, "action must be")
	mustFail(t, s, "bulk_action", map[string]any{"action": "stop", "ids": []string{uuidN(777)}}, "NOT_FOUND")
}

func TestRedactor(t *testing.T) {
	r := Redactor{Token: testToken}
	cases := []struct{ in, notWant string }{
		{`{"dockur":{"password":"hunter2hunter2"}}`, "hunter2"},
		{`{"generatedPassword":"abc"}`, `"abc"`},
		{`{"ticket":"tick-123","apiKey":"k-999"}`, "tick-123"},
		{"Authorization: Bearer abcdefghijklmnop", "abcdefghijklmnop"},
		{"-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n-----END OPENSSH PRIVATE KEY-----", "AAAA"},
		{"connect password=Winter2026! now", "Winter2026"},
		{"echo " + testToken, testToken},
	}
	for _, c := range cases {
		got := r.Text(c.in)
		if strings.Contains(got, c.notWant) || !strings.Contains(got, redacted) {
			t.Errorf("Text(%q) = %q", c.in, got)
		}
	}
	keep := Redactor{KeepGeneratedPassword: true}.Text(`{"generatedPassword":"abc","password":"zzz"}`)
	if !strings.Contains(keep, `"abc"`) || strings.Contains(keep, "zzz") {
		t.Errorf("keep = %s", keep)
	}
	pub := `{"sshAuthorizedKeys":["ssh-ed25519 AAAAC3NzaC1 me@x"],"keyboard":"en-US"}`
	if r.Text(pub) != pub {
		t.Errorf("public keys and benign fields must survive: %s", r.Text(pub))
	}
}

func TestTokenNeverLeaksIntoOutputs(t *testing.T) {
	s, _ := newTest(t, nil)
	// the fake API echoes the token inside its error hint
	text, isErr := call(t, s, "get_machine", map[string]any{"machine": uuidN(404)})
	if !isErr || strings.Contains(text, testToken) {
		t.Errorf("token leaked or no error: %q", text)
	}
	if !strings.Contains(text, "NOT_FOUND") {
		t.Errorf("API error code missing: %q", text)
	}
	// wrong key => 401 surfaced without exposing the key
	f, c := newFake(t)
	c.Token = "wrong-token-wrong-token"
	_ = f
	s2 := New(c, policy(), nil).Server("t")
	text, isErr = call(t, s2, "doctor", nil)
	if !isErr || !strings.Contains(text, "UNAUTHORIZED") || strings.Contains(text, "wrong-token") {
		t.Errorf("401 handling: %q", text)
	}
}

func TestReadTools(t *testing.T) {
	s, _ := newTest(t, nil)
	if n := len(mustOK(t, s, "list_templates", map[string]any{"os": "linux"})["templates"].([]any)); n != 1 {
		t.Errorf("os filter: %d", n)
	}
	mustOK(t, s, "create_machine", map[string]any{"name": "dev1", "template": "windows-11-enterprise"})
	ms := mustOK(t, s, "list_machines", nil)["machines"].([]any)
	if len(ms) != 1 || ms[0].(map[string]any)["managedByMcp"] != true {
		t.Errorf("list = %v", ms)
	}
	rd := mustOK(t, s, "machine_ready", map[string]any{"machine": "dev1"})
	if _, ok := rd["ready"].(bool); !ok || !strings.Contains(rd["source"].(string), "machine state") {
		t.Errorf("ready fallback = %v", rd)
	}
	for _, n := range []string{"quota_status", "doctor", "events_recent", "fleet_summary"} {
		mustOK(t, s, n, nil)
	}
	g := mustOK(t, s, "get_rdp", map[string]any{"machine": "dev1"})
	if g["machine"] != "dev1" {
		t.Errorf("rdp = %v", g)
	}
	mustFail(t, s, "get_machine", map[string]any{"machine": "ghost"}, "no machine named")
	mustFail(t, s, "list_machines", map[string]any{"limit": "ten"}, "invalid arguments")
}

func TestMalformedJSONRPC(t *testing.T) {
	s, _ := newTest(t, nil)
	h := func(in string) map[string]any {
		out := s.Handle(context.Background(), []byte(in))
		if out == nil {
			return nil
		}
		var m map[string]any
		if err := json.Unmarshal(out, &m); err != nil {
			t.Fatalf("reply not JSON: %q", out)
		}
		return m
	}
	code := func(m map[string]any) float64 { return m["error"].(map[string]any)["code"].(float64) }
	if c := code(h(`{not json`)); c != -32700 {
		t.Errorf("parse error code %v", c)
	}
	if m := h(`{not json`); m["id"] != nil {
		t.Errorf("parse error id must be null: %v", m["id"])
	}
	if c := code(h(`{"jsonrpc":"1.0","id":1,"method":"ping"}`)); c != -32600 {
		t.Errorf("bad version code %v", c)
	}
	if c := code(h(`{"jsonrpc":"2.0","id":1}`)); c != -32600 {
		t.Errorf("missing method code %v", c)
	}
	if c := code(h(`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`)); c != -32600 {
		t.Errorf("batch code %v", c)
	}
	if c := code(h(`{"jsonrpc":"2.0","id":7,"method":"nope"}`)); c != -32601 {
		t.Errorf("unknown method code %v", c)
	}
	if c := code(h(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"zzz"}}`)); c != -32602 {
		t.Errorf("unknown tool code %v", c)
	}
	if c := code(h(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":"x"}`)); c != -32602 {
		t.Errorf("bad params code %v", c)
	}
	if c := code(h(`{"jsonrpc":"2.0","id":7,"method":"resources/read","params":{}}`)); c != -32602 {
		t.Errorf("resources/read without uri %v", c)
	}
	if h(`{"jsonrpc":"2.0","method":"notifications/initialized"}`) != nil {
		t.Error("notification must not be answered")
	}
	if h(`{"jsonrpc":"2.0","id":3,"result":{}}`) != nil {
		t.Error("a client response must be ignored")
	}
	if m := h(`{"jsonrpc":"2.0","id":"abc","method":"ping"}`); m["id"] != "abc" {
		t.Errorf("string id lost: %v", m)
	}
}

func TestRateLimit(t *testing.T) {
	s, _ := newTest(t, func(p *Policy) { p.RatePerMinute = 3 })
	for i := 0; i < 3; i++ {
		mustOK(t, s, "doctor", nil)
	}
	mustFail(t, s, "doctor", nil, "rate limit")
	b := newBucket(60)
	now := time.Now()
	for i := 0; i < 60; i++ {
		if !b.allow(now) {
			t.Fatal("burst should be allowed")
		}
	}
	if b.allow(now) || !b.allow(now.Add(2*time.Second)) {
		t.Error("bucket refill wrong")
	}
}

func TestResourcesAndPrompts(t *testing.T) {
	s, _ := newTest(t, nil)
	created := mustOK(t, s, "create_machine", map[string]any{"name": "dev1", "template": "windows-11-enterprise"})
	res := rpc(t, s, "resources/list", nil)["result"].(map[string]any)["resources"].([]any)
	if len(res) != 2 {
		t.Errorf("resources = %v", res)
	}
	tpl := rpc(t, s, "resources/templates/list", nil)["result"].(map[string]any)["resourceTemplates"].([]any)
	if tpl[0].(map[string]any)["uriTemplate"] != "kryton://machine/{id}" {
		t.Errorf("templates = %v", tpl)
	}
	read := func(uri string) string {
		r := rpc(t, s, "resources/read", map[string]any{"uri": uri})
		if r["error"] != nil {
			return "ERR " + fmt.Sprint(r["error"])
		}
		return r["result"].(map[string]any)["contents"].([]any)[0].(map[string]any)["text"].(string)
	}
	if !strings.Contains(read("kryton://machines"), "dev1") || !strings.Contains(read("kryton://catalog"), "windows-11-enterprise") {
		t.Error("resource content")
	}
	if m := read("kryton://machine/" + created["id"].(string)); !strings.Contains(m, "dev1") || strings.Contains(m, "S3cr3t") {
		t.Errorf("machine resource: %s", m)
	}
	if !strings.HasPrefix(read("kryton://machine/not-a-uuid"), "ERR") || !strings.HasPrefix(read("kryton://nope"), "ERR") {
		t.Error("bad URIs must error")
	}
	pl := rpc(t, s, "prompts/list", nil)["result"].(map[string]any)["prompts"].([]any)
	if len(pl) < 3 {
		t.Errorf("prompts = %v", pl)
	}
	g := rpc(t, s, "prompts/get", map[string]any{"name": "provision_windows_dev_box", "arguments": map[string]any{"name": "dev9"}})
	txt := g["result"].(map[string]any)["messages"].([]any)[0].(map[string]any)["content"].(map[string]any)["text"].(string)
	if !strings.Contains(txt, `"dev9"`) || !strings.Contains(txt, "create_machine") {
		t.Errorf("prompt text: %s", txt)
	}
	if rpc(t, s, "prompts/get", map[string]any{"name": "provision_windows_dev_box"})["error"] == nil {
		t.Error("missing required argument must be rejected")
	}
	if rpc(t, s, "prompts/get", map[string]any{"name": "nope"})["error"] == nil {
		t.Error("unknown prompt")
	}
	// every prompt only names tools that exist
	tools := listed(t, s)
	for _, p := range pl {
		pn := p.(map[string]any)["name"].(string)
		args := map[string]any{"name": "a", "template": "b", "ssh_public_key": "c", "machine": "d"}
		r := rpc(t, s, "prompts/get", map[string]any{"name": pn, "arguments": args})
		txt := r["result"].(map[string]any)["messages"].([]any)[0].(map[string]any)["content"].(map[string]any)["text"].(string)
		for _, w := range strings.Fields(strings.NewReplacer(",", " ", ".", " ", "(", " ", ")", " ", "=", " ").Replace(txt)) {
			if strings.Contains(w, "_") && (strings.HasSuffix(w, "_machine") || strings.HasSuffix(w, "_machines") || strings.HasSuffix(w, "_action") || w == "session_info" || w == "quota_status" || w == "list_templates" || w == "machine_ready" || w == "events_recent" || w == "snapshot_create" || w == "get_rdp") {
				if tools[w] == nil {
					t.Errorf("prompt %s mentions unknown tool %s", pn, w)
				}
			}
		}
	}
}

func TestServeOverPipes(t *testing.T) {
	s, _ := newTest(t, nil)
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		``,
		`garbage`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := s.Serve(context.Background(), strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("want 3 replies (initialize, parse error, tools/list), got %d: %q", len(lines), out.String())
	}
	for _, l := range lines {
		var m map[string]any
		if json.Unmarshal([]byte(l), &m) != nil || m["jsonrpc"] != "2.0" {
			t.Errorf("stdout carries a non-protocol line: %q", l)
		}
	}
}

func TestHTTPTransport(t *testing.T) {
	s, _ := newTest(t, nil)
	srv := httptest.NewServer(s.HTTPHandler("http-bearer-token-0123456789", []string{"https://app.example"}))
	defer srv.Close()
	do := func(method, auth, origin, body string) (*http.Response, string) {
		req, _ := http.NewRequest(method, srv.URL+"/mcp", strings.NewReader(body))
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp, string(b)
	}
	good := "Bearer http-bearer-token-0123456789"
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	if r, _ := do("POST", "", "", ping); r.StatusCode != 401 || r.Header.Get("WWW-Authenticate") == "" {
		t.Errorf("no token: %d", r.StatusCode)
	}
	if r, _ := do("POST", "Bearer wrong", "", ping); r.StatusCode != 401 {
		t.Errorf("wrong token: %d", r.StatusCode)
	}
	if r, b := do("POST", good, "", ping); r.StatusCode != 200 || !strings.Contains(b, `"result"`) || r.Header.Get("Content-Type") != "application/json" {
		t.Errorf("ok: %d %s", r.StatusCode, b)
	}
	if r, _ := do("POST", good, "https://evil.example", ping); r.StatusCode != 403 {
		t.Errorf("foreign origin: %d", r.StatusCode)
	}
	if r, _ := do("POST", good, "https://app.example", ping); r.StatusCode != 200 {
		t.Errorf("allowed origin: %d", r.StatusCode)
	}
	if r, _ := do("POST", good, "http://localhost:3000", ping); r.StatusCode != 200 {
		t.Errorf("loopback origin: %d", r.StatusCode)
	}
	if r, _ := do("GET", good, "", ""); r.StatusCode != 405 {
		t.Errorf("GET: %d", r.StatusCode)
	}
	if r, _ := do("POST", good, "", `{"jsonrpc":"2.0","method":"notifications/initialized"}`); r.StatusCode != 202 {
		t.Errorf("notification: %d", r.StatusCode)
	}
	if r, b := do("POST", good, "", `{oops`); r.StatusCode != 200 || !strings.Contains(b, "-32700") {
		t.Errorf("malformed: %d %s", r.StatusCode, b)
	}
	if bearerOK(httptest.NewRequest("POST", "/", nil), "") {
		t.Error("empty server token must never authenticate")
	}
}

func TestOutputIsCapped(t *testing.T) {
	s := NewServer("x", "1")
	s.AllowWrite = true
	s.Add(Tool{Name: "big", Call: func(ctx context.Context, a json.RawMessage) (any, error) {
		return map[string]any{"s": strings.Repeat("é", MaxOutput)}, nil
	}})
	text, isErr := call(t, s, "big", nil)
	if isErr || len(text) > MaxOutput+300 || !strings.Contains(text, "truncated") {
		t.Errorf("not capped: %d", len(text))
	}
}
