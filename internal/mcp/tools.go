// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package mcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zyvorai/kryton/internal/model"
)

// Kryton wires the Kryton REST API to an MCP Server under a Policy.
type Kryton struct {
	C   *Client
	P   Policy
	Log *slog.Logger

	mu      sync.Mutex
	created int
	session string
}

// New returns the tool set for one MCP session.
func New(c *Client, p Policy, log *slog.Logger) *Kryton {
	if p.Project == "" {
		p.Project = c.Project
	}
	if p.Project == "" {
		p.Project = "default"
	}
	if log == nil {
		log = slog.New(slog.NewTextHandler(discard{}, nil))
	}
	var sb [4]byte
	_, _ = rand.Read(sb[:])
	return &Kryton{C: c, P: p, Log: log, session: hex.EncodeToString(sb[:])}
}

type discard struct{}

func (discard) Write(b []byte) (int, error) { return len(b), nil }

// Server builds the MCP server: tools, resources, prompts and the policy gates.
func (k *Kryton) Server(version string) *Server {
	s := NewServer("kryton", version)
	s.ReadOnly, s.AllowWrite, s.AllowDestructive = k.P.ReadOnly, k.P.AllowWrite, k.P.AllowDestructive
	if len(k.P.Allow) > 0 {
		s.Allow = map[string]bool{}
		for _, n := range k.P.Allow {
			s.Allow[strings.TrimSpace(n)] = true
		}
	}
	if b := newBucket(k.P.RatePerMinute); b != nil {
		s.RateLimit = b.allow
	}
	red := Redactor{Token: k.C.Token, KeepGeneratedPassword: k.P.RevealPassword}
	s.Redact = red.Text
	s.Audit = func(tool string, args json.RawMessage, err error, d time.Duration) {
		outcome := "ok"
		if err != nil {
			outcome = "error"
		}
		// Arguments are summarised by size only: they may carry scripts or keys.
		k.Log.Info("mcp write tool", "tool", tool, "outcome", outcome, "argBytes", len(args), "ms", d.Milliseconds())
	}
	s.Instructions = "Kryton manages Windows and Linux machines. Call list_templates before create_machine. " +
		"Machines you create are labelled created-by=mcp and expire after a default TTL; extend nothing silently. " +
		"Destructive tools need confirm=<machine name>. Passwords and keys are never returned unless the operator enabled it."
	s.Add(k.tools()...)
	s.Resources = []ResourceInfo{
		{"kryton://machines", "Machines", "Compact list of machines in the default project.", "application/json"},
		{"kryton://catalog", "Template catalog", "Images/templates that create_machine accepts, with minimum sizes.", "application/json"},
	}
	s.Templates = []TemplateInfo{{"kryton://machine/{id}", "Machine", "Full state of one machine by id (secrets redacted).", "application/json"}}
	s.Read = k.readResource
	s.Prompts = k.prompts()
	return s
}

// ---- schema helpers ----

type props = map[string]any

func obj(p props, required ...string) map[string]any {
	m := map[string]any{"type": "object", "properties": p, "additionalProperties": false}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}
func str(desc string) props { return props{"type": "string", "description": desc} }
func boolean(desc string) props {
	return props{"type": "boolean", "description": desc}
}
func integer(desc string, min, max int) props {
	p := props{"type": "integer", "description": desc, "minimum": min}
	if max > 0 {
		p["maximum"] = max
	}
	return p
}

var (
	projectProp = str("Project name. Defaults to the server's project.")
	machineProp = str("Machine id (UUID) or exact machine name.")
)

func decode(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}

// ---- API helpers ----

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func (k *Kryton) proj(p string) string {
	if p != "" {
		return p
	}
	return k.P.Project
}

func pq(project string) url.Values { return url.Values{"project": {project}} }

func mpath(id string, rest ...string) string {
	return "/api/v1/machines/" + url.PathEscape(id) + strings.Join(rest, "")
}

// resolve turns an id or exact name into a machine id.
func (k *Kryton) resolve(ctx context.Context, project, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", errors.New("machine is required (id or exact name)")
	}
	if uuidRe.MatchString(ref) {
		return ref, nil
	}
	q := pq(project)
	q.Set("name", ref)
	q.Set("limit", "500")
	var out struct {
		Items []model.Machine `json:"items"`
	}
	if err := k.C.JSON(ctx, "GET", "/api/v1/machines", q, nil, &out); err != nil {
		return "", err
	}
	var hit []string
	for _, m := range out.Items {
		if m.Spec.Name == ref {
			hit = append(hit, m.ID)
		}
	}
	switch len(hit) {
	case 0:
		return "", fmt.Errorf("no machine named %q in project %s; use list_machines", ref, project)
	case 1:
		return hit[0], nil
	}
	return "", fmt.Errorf("%d machines are named %q; use the machine id", len(hit), ref)
}

func (k *Kryton) getMachine(ctx context.Context, project, id string) (model.Machine, error) {
	var m model.Machine
	err := k.C.JSON(ctx, "GET", mpath(id), pq(project), nil, &m)
	return m, err
}

func managed(m model.Machine) bool { return m.Spec.Labels[ManagedLabelKey] == ManagedLabelValue }

// scoped resolves a machine and enforces the created-by=mcp scope.
func (k *Kryton) scoped(ctx context.Context, project, ref string, needManaged bool) (model.Machine, error) {
	id, err := k.resolve(ctx, project, ref)
	if err != nil {
		return model.Machine{}, err
	}
	m, err := k.getMachine(ctx, project, id)
	if err != nil {
		return m, err
	}
	if needManaged && !k.P.ManageAll && !managed(m) {
		return m, fmt.Errorf("machine %q is not labelled %s=%s, so this MCP session may not change it (it only manages machines it created; the operator can lift this with --manage-all)", m.Spec.Name, ManagedLabelKey, ManagedLabelValue)
	}
	return m, nil
}

func summary(m model.Machine) map[string]any {
	out := map[string]any{
		"id": m.ID, "name": m.Spec.Name, "state": string(m.State), "image": m.Spec.Image,
		"cpu": m.Spec.Compute.CPU, "memoryMiB": m.Spec.Compute.MemoryMiB, "diskGiB": m.Spec.Disk.SizeGiB,
		"provider": m.Provider, "managedByMcp": managed(m), "protected": m.Protection != nil,
	}
	if len(m.Spec.Labels) > 0 {
		out["labels"] = m.Spec.Labels
	}
	if len(m.IPAddresses) > 0 {
		out["ipAddresses"] = m.IPAddresses
	}
	if m.ExpiresAt != nil {
		out["expiresAt"] = m.ExpiresAt
	}
	if len(m.AllowedActions) > 0 {
		out["allowedActions"] = m.AllowedActions
	}
	if m.Message != "" {
		out["message"] = m.Message
	}
	if m.ProgressPercent != nil {
		out["progressPercent"] = *m.ProgressPercent
	}
	return out
}

func (k *Kryton) catalog(ctx context.Context) ([]model.Image, error) {
	var out struct {
		Items []model.Image `json:"items"`
	}
	if err := k.C.JSON(ctx, "GET", "/api/v1/images", nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

func templateView(im model.Image) map[string]any {
	return map[string]any{"id": im.ID, "name": im.Name, "os": im.OS, "family": im.Family, "version": im.Version,
		"minCpu": im.MinCPU, "minMemoryMiB": im.MinMemoryMiB, "defaultDiskGiB": im.DefaultDiskGB,
		"ready": im.Ready, "availability": im.Availability, "providers": im.Providers, "defaultUser": im.DefaultUser}
}

// ---- tools ----

func (k *Kryton) tools() []Tool {
	return []Tool{
		{Name: "list_templates", Description: "List the machine templates (images) create_machine accepts: id, OS, minimum cpu/memory, default disk and whether the image is ready. Filter by os=windows|linux.",
			Schema: obj(props{"os": str("windows or linux")}),
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var a struct{ OS string }
				if err := decode(raw, &a); err != nil {
					return nil, err
				}
				items, err := k.catalog(ctx)
				if err != nil {
					return nil, err
				}
				out := []map[string]any{}
				for _, im := range items {
					if a.OS == "" || strings.EqualFold(im.OS, a.OS) {
						out = append(out, templateView(im))
					}
				}
				return map[string]any{"templates": out}, nil
			}},
		{Name: "list_machines", Description: "List machines in a project with compact state. Filter with a label selector (e.g. created-by=mcp,env!=prod), comma-separated states (running,stopped) or a name substring. Paginated: pass nextCursor back as cursor.",
			Schema: obj(props{"project": projectProp, "selector": str("Label selector, e.g. env=ci,!pinned"), "state": str("Comma-separated states"), "name": str("Case-insensitive name substring"),
				"limit": integer("Items per page (default 50)", 1, 500), "cursor": str("nextCursor from the previous page")}),
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var a struct {
					Project, Selector, State, Name, Cursor string
					Limit                                  int
				}
				if err := decode(raw, &a); err != nil {
					return nil, err
				}
				q := pq(k.proj(a.Project))
				for key, v := range map[string]string{"selector": a.Selector, "state": a.State, "name": a.Name, "cursor": a.Cursor} {
					if v != "" {
						q.Set(key, v)
					}
				}
				if a.Limit > 0 {
					q.Set("limit", strconv.Itoa(a.Limit))
				}
				var out struct {
					Items      []model.Machine `json:"items"`
					NextCursor string          `json:"nextCursor"`
				}
				if err := k.C.JSON(ctx, "GET", "/api/v1/machines", q, nil, &out); err != nil {
					return nil, err
				}
				items := []map[string]any{}
				for _, m := range out.Items {
					items = append(items, summary(m))
				}
				res := map[string]any{"machines": items}
				if out.NextCursor != "" {
					res["nextCursor"] = out.NextCursor
				}
				return res, nil
			}},
		{Name: "get_machine", Description: "Get the full state of one machine (spec, state, IPs, conditions, TTL expiry, delete protection, allowed actions). Secrets are redacted.",
			Schema: obj(props{"machine": machineProp, "project": projectProp}, "machine"),
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var a struct{ Machine, Project string }
				if err := decode(raw, &a); err != nil {
					return nil, err
				}
				m, err := k.scoped(ctx, k.proj(a.Project), a.Machine, false)
				return m, err
			}},
		{Name: "create_machine", Write: true, Description: "Create a Windows or Linux machine from a template. The machine is labelled created-by=mcp and gets a TTL (default applies when ttl_minutes is omitted) so it cleans itself up. Uses an Idempotency-Key so a retried call never creates a duplicate. Linux needs ssh_authorized_keys (guests are password-locked). cpu/memory/disk default to the template's minimums and are capped by the server. Call list_templates first.",
			Schema: obj(props{
				"name":                str("DNS-style label, at most 63 characters"),
				"template":            str("Template id from list_templates, e.g. windows-11-enterprise or ubuntu-24.04"),
				"os":                  props{"type": "string", "enum": []string{"windows", "linux"}, "description": "Optional cross-check against the template's OS"},
				"cpu":                 integer("vCPU (default: template minimum)", 1, 256),
				"memory_mib":          integer("Memory in MiB (default: template minimum)", 512, 0),
				"disk_gib":            integer("Boot disk in GiB (default: template default)", 8, 0),
				"labels":              props{"type": "object", "additionalProperties": props{"type": "string"}, "description": "Extra labels. created-by=mcp is always added."},
				"ttl_minutes":         integer("Auto-delete after this many minutes", 1, 43200),
				"ssh_authorized_keys": props{"type": "array", "items": props{"type": "string"}, "description": "Public SSH keys for Linux guests (never private keys)"},
				"username":            str("Linux login user (template default if empty)"),
				"idempotency_key":     str("Optional retry key (1-128 chars A-Za-z0-9_.:-). Derived from the arguments when omitted."),
				"project":             projectProp,
			}, "name", "template"),
			Call: k.createMachine},
		{Name: "start_machine", Write: true, Idempotent: true, Description: "Start a stopped machine.",
			Schema: obj(props{"machine": machineProp, "project": projectProp}, "machine"),
			Call:   k.lifecycle("start", false)},
		{Name: "stop_machine", Write: true, Idempotent: true, Description: "Stop a running machine (graceful where the provider supports it). Only machines created by this MCP session unless the operator allowed all.",
			Schema: obj(props{"machine": machineProp, "project": projectProp}, "machine"),
			Call:   k.lifecycle("stop", true)},
		{Name: "restart_machine", Write: true, Description: "Gracefully restart a machine (dockur provider; others answer UNSUPPORTED). Only machines created by this MCP session unless the operator allowed all.",
			Schema: obj(props{"machine": machineProp, "project": projectProp, "force": boolean("Kill instead of graceful shutdown")}, "machine"),
			Call:   k.lifecycle("restart", true)},
		{Name: "snapshot_create", Write: true, Description: "Take a snapshot of a machine (needs a provider with snapshot support).",
			Schema: obj(props{"machine": machineProp, "name": str("Snapshot name"), "project": projectProp}, "machine"),
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var a struct{ Machine, Name, Project string }
				if err := decode(raw, &a); err != nil {
					return nil, err
				}
				p := k.proj(a.Project)
				m, err := k.scoped(ctx, p, a.Machine, false)
				if err != nil {
					return nil, err
				}
				var out any
				err = k.C.JSON(ctx, "POST", mpath(m.ID, "/snapshot"), pq(p), props{"name": a.Name}, &out)
				return map[string]any{"machine": m.Spec.Name, "snapshot": out}, err
			}},
		{Name: "snapshot_list", Description: "List a machine's snapshots.",
			Schema: obj(props{"machine": machineProp, "project": projectProp}, "machine"),
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var a struct{ Machine, Project string }
				if err := decode(raw, &a); err != nil {
					return nil, err
				}
				p := k.proj(a.Project)
				id, err := k.resolve(ctx, p, a.Machine)
				if err != nil {
					return nil, err
				}
				var out any
				err = k.C.JSON(ctx, "GET", mpath(id, "/snapshots"), pq(p), nil, &out)
				return out, err
			}},
		{Name: "snapshot_restore", Write: true, Destructive: true, Description: "Restore a machine to a snapshot. This discards the machine's current disk state, so confirm must equal the machine name. dry_run=true only checks. Only machines created by this MCP session unless the operator allowed all.",
			Schema: obj(props{"machine": machineProp, "snapshot": str("Snapshot id from snapshot_list"), "confirm": str("Must equal the machine's name"), "dry_run": boolean("Validate only"), "project": projectProp}, "machine", "snapshot", "confirm"),
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var a struct {
					Machine, Snapshot, Confirm, Project string
					DryRun                              bool `json:"dry_run"`
				}
				if err := decode(raw, &a); err != nil {
					return nil, err
				}
				p := k.proj(a.Project)
				m, err := k.scoped(ctx, p, a.Machine, true)
				if err != nil {
					return nil, err
				}
				if a.Confirm != m.Spec.Name {
					return nil, fmt.Errorf("confirm must equal the machine name %q (restoring discards its current state)", m.Spec.Name)
				}
				if a.Snapshot == "" {
					return nil, errors.New("snapshot is required")
				}
				if a.DryRun {
					return map[string]any{"dryRun": true, "wouldRestore": a.Snapshot, "machine": m.Spec.Name, "state": string(m.State)}, nil
				}
				var out any
				err = k.C.JSON(ctx, "POST", mpath(m.ID, "/snapshots/", url.PathEscape(a.Snapshot), "/restore"), pq(p), nil, &out)
				return map[string]any{"machine": m.Spec.Name, "restoring": a.Snapshot, "result": out}, err
			}},
		{Name: "delete_machine", Write: true, Destructive: true, Idempotent: true, Description: "Permanently delete a machine and its disk. confirm must equal the machine's exact name. Refused for delete-protected machines (MACHINE_PROTECTED) and for machines this MCP session did not create. dry_run=true only checks. Consider snapshot_create first.",
			Schema: obj(props{"machine": machineProp, "confirm": str("Must equal the machine's exact name"), "dry_run": boolean("Validate only; nothing is deleted"), "project": projectProp}, "machine", "confirm"),
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var a struct {
					Machine, Confirm, Project string
					DryRun                    bool `json:"dry_run"`
				}
				if err := decode(raw, &a); err != nil {
					return nil, err
				}
				p := k.proj(a.Project)
				m, err := k.scoped(ctx, p, a.Machine, true)
				if err != nil {
					return nil, err
				}
				if a.Confirm != m.Spec.Name {
					return nil, fmt.Errorf("confirm must equal the machine name %q; nothing was deleted", m.Spec.Name)
				}
				if m.Protection != nil {
					return nil, fmt.Errorf("machine %q is delete-protected (%s); an operator must run krytonctl unprotect first", m.Spec.Name, m.Protection.Reason)
				}
				if a.DryRun {
					return map[string]any{"dryRun": true, "wouldDelete": m.Spec.Name, "id": m.ID, "state": string(m.State)}, nil
				}
				if _, err := k.C.Do(ctx, "DELETE", mpath(m.ID), pq(p), nil, nil); err != nil {
					return nil, err
				}
				return map[string]any{"deleted": m.Spec.Name, "id": m.ID}, nil
			}},
		{Name: "bulk_action", Write: true, Destructive: true, Description: "Start, stop, snapshot or delete many machines at once, by ids or a label selector (at most 100). dry_run defaults to TRUE and changes nothing. To delete for real set dry_run=false and confirm_count to the number of machines the dry run reported. Without the operator's --manage-all the selector is narrowed to created-by=mcp and ids must be machines this session created.",
			Schema: obj(props{
				"action":        props{"type": "string", "enum": []string{"start", "stop", "snapshot", "delete"}},
				"ids":           props{"type": "array", "items": props{"type": "string"}, "description": "Machine ids (exclusive with selector)"},
				"selector":      str("Label selector (exclusive with ids)"),
				"dry_run":       boolean("Default true. Nothing changes while true."),
				"confirm_count": integer("For a real delete: the machine count the dry run returned", 0, 0),
				"snapshot_name": str("Name for snapshot actions"),
				"project":       projectProp,
			}, "action"),
			Call: k.bulk},
		{Name: "run_job", Write: true, Destructive: true, Description: "Run a script inside a Windows guest (needs a machine created with the guest job agent; dockur provider). This executes arbitrary code in the guest, so it needs --allow-destructive. Returns a job id; poll job_status. Only machines created by this MCP session unless the operator allowed all.",
			Schema: obj(props{"machine": machineProp, "script": str("Script text (max 64 KiB)"), "shell": props{"type": "string", "enum": []string{"cmd", "powershell"}}, "name": str("Job label"),
				"timeout_seconds": integer("Kill after this many seconds (server cap applies)", 1, 86400), "project": projectProp}, "machine", "script"),
			Call: k.runJob},
		{Name: "job_status", Description: "Get a guest job's state and exit code, or list recent jobs when job_id is omitted. include_logs=true appends the last 16 KiB of output (secrets in it are redacted).",
			Schema: obj(props{"machine": machineProp, "job_id": str("Job id from run_job"), "include_logs": boolean("Tail of the job output"), "project": projectProp}, "machine"),
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var a struct {
					Machine, Project string
					JobID            string `json:"job_id"`
					IncludeLogs      bool   `json:"include_logs"`
				}
				if err := decode(raw, &a); err != nil {
					return nil, err
				}
				p := k.proj(a.Project)
				id, err := k.resolve(ctx, p, a.Machine)
				if err != nil {
					return nil, err
				}
				if a.JobID == "" {
					var out any
					err = k.C.JSON(ctx, "GET", mpath(id, "/jobs"), pq(p), nil, &out)
					return out, err
				}
				var job map[string]any
				if err := k.C.JSON(ctx, "GET", mpath(id, "/jobs/", url.PathEscape(a.JobID)), pq(p), nil, &job); err != nil {
					return nil, err
				}
				if a.IncludeLogs {
					rep, err := k.C.Do(ctx, "GET", mpath(id, "/jobs/", url.PathEscape(a.JobID), "/logs"), pq(p), nil, nil)
					if err == nil {
						b := rep.Body
						if len(b) > 16<<10 {
							b = b[len(b)-16<<10:]
						}
						job["logTail"] = string(b)
					}
				}
				return job, nil
			}},
		{Name: "machine_ready", Description: "Check whether a machine is ready to use (RDP answering, guest agent up on dockur; otherwise state=running). wait=true long-polls up to timeout_seconds (max 120).",
			Schema: obj(props{"machine": machineProp, "wait": boolean("Long-poll until ready"), "timeout_seconds": integer("Wait limit, default 60, max 120", 1, 120), "project": projectProp}, "machine"),
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var a struct {
					Machine, Project string
					Wait             bool
					TimeoutSeconds   int `json:"timeout_seconds"`
				}
				if err := decode(raw, &a); err != nil {
					return nil, err
				}
				p := k.proj(a.Project)
				id, err := k.resolve(ctx, p, a.Machine)
				if err != nil {
					return nil, err
				}
				q := pq(p)
				if a.Wait {
					t := a.TimeoutSeconds
					if t <= 0 || t > 120 {
						t = 60
					}
					q.Set("wait", "true")
					q.Set("timeoutSeconds", strconv.Itoa(t))
				}
				rep, err := k.C.Do(ctx, "GET", mpath(id, "/ready"), q, nil, nil, 503)
				var ae *APIError
				if errors.As(err, &ae) && ae.Status == 501 {
					m, gerr := k.getMachine(ctx, p, id)
					if gerr != nil {
						return nil, gerr
					}
					return map[string]any{"ready": m.State == model.MachineState("running"), "state": string(m.State), "source": "machine state (provider has no readiness probe)"}, nil
				}
				if err != nil {
					return nil, err
				}
				var out any
				_ = json.Unmarshal(rep.Body, &out)
				return out, nil
			}},
		{Name: "get_rdp", Description: "RDP connection details for a machine: host, port, username and IPs. No passwords are returned.",
			Schema: obj(props{"machine": machineProp, "project": projectProp}, "machine"),
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var a struct{ Machine, Project string }
				if err := decode(raw, &a); err != nil {
					return nil, err
				}
				m, err := k.scoped(ctx, k.proj(a.Project), a.Machine, false)
				if err != nil {
					return nil, err
				}
				return map[string]any{"machine": m.Spec.Name, "state": string(m.State), "rdpHost": m.RdpHost, "rdpPort": m.RdpPort, "rdpUsername": m.RdpUsername, "ipAddresses": m.IPAddresses,
					"note": "Passwords are never returned by this server. A password given at creation is only shown once by krytond."}, nil
			}},
		{Name: "console_info", Description: "Web console details for a machine (URL and kind). No console ticket or credential is minted.",
			Schema: obj(props{"machine": machineProp, "project": projectProp}, "machine"),
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var a struct{ Machine, Project string }
				if err := decode(raw, &a); err != nil {
					return nil, err
				}
				p := k.proj(a.Project)
				m, err := k.scoped(ctx, p, a.Machine, false)
				if err != nil {
					return nil, err
				}
				res := map[string]any{"machine": m.Spec.Name, "state": string(m.State), "consoleUrl": m.ConsoleURL, "apiConsolePath": mpath(m.ID, "/console") + "?project=" + url.QueryEscape(p)}
				if rep, err := k.C.Do(ctx, "GET", mpath(m.ID, "/console"), pq(p), nil, nil); err == nil && strings.HasPrefix(strings.TrimSpace(string(rep.Body)), "{") {
					var info any
					if json.Unmarshal(rep.Body, &info) == nil {
						res["console"] = info
					}
				}
				return res, nil
			}},
		{Name: "events_recent", Description: "Recent CloudEvents (machine created/started/stopped, snapshots, jobs, TTL expiry...). Filter by type (comma-separated, trailing * matches a prefix), machine id and RFC 3339 since. Searches the last 500 events.",
			Schema: obj(props{"type": str("e.g. io.kryton.machine.*"), "machine_id": str("Machine id"), "since": str("RFC 3339 time"), "limit": integer("Default 20, max 100", 1, 100)}),
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var a struct {
					Type, Since string
					MachineID   string `json:"machine_id"`
					Limit       int
				}
				if err := decode(raw, &a); err != nil {
					return nil, err
				}
				q := url.Values{}
				if a.Type != "" {
					q.Set("type", a.Type)
				}
				if a.MachineID != "" {
					q.Set("machineId", a.MachineID)
				}
				if a.Since != "" {
					q.Set("since", a.Since)
				}
				if a.Limit <= 0 {
					a.Limit = 20
				}
				q.Set("limit", strconv.Itoa(min(a.Limit, 100)))
				var out any
				err := k.C.JSON(ctx, "GET", "/api/v1/events", q, nil, &out)
				return out, err
			}},
		{Name: "quota_status", Description: "A project's quota limits and current usage (machines, vCPU, memory, disk). 0 means unlimited. Check before creating several machines.",
			Schema: obj(props{"project": projectProp}),
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var a struct{ Project string }
				if err := decode(raw, &a); err != nil {
					return nil, err
				}
				var out any
				err := k.C.JSON(ctx, "GET", "/api/v1/quotas/"+url.PathEscape(k.proj(a.Project)), nil, nil, &out)
				return out, err
			}},
		{Name: "fleet_summary", Description: "Totals for a project (machines, running, stopped, CPU, memory), optionally grouped by a label key such as team.",
			Schema: obj(props{"project": projectProp, "group_by": str("Label key to group by")}),
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var a struct {
					Project string
					GroupBy string `json:"group_by"`
				}
				if err := decode(raw, &a); err != nil {
					return nil, err
				}
				q := pq(k.proj(a.Project))
				if a.GroupBy != "" {
					q.Set("groupBy", a.GroupBy)
				}
				var out any
				err := k.C.JSON(ctx, "GET", "/api/v1/summary", q, nil, &out)
				return out, err
			}},
		{Name: "doctor", Description: "Run Kryton's environment diagnostics (auth, provider health, catalog, KVM...). Findings have status pass, warn or fail.",
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var out any
				err := k.C.JSON(ctx, "GET", "/api/v1/doctor", nil, nil, &out)
				return out, err
			}},
		{Name: "session_info", Description: "What this MCP session may do: mode, enabled tools, caps and how many machines it has created so far, plus the API identity (role, projects). Read this before planning a multi-step change.",
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				k.mu.Lock()
				created := k.created
				k.mu.Unlock()
				res := map[string]any{
					"project": k.P.Project, "readOnly": k.P.ReadOnly, "allowWrite": k.P.AllowWrite && !k.P.ReadOnly,
					"allowDestructive": k.P.AllowDestructive, "manageAll": k.P.ManageAll,
					"caps": map[string]any{"maxCreate": k.P.MaxCreate, "created": created, "maxCpu": k.P.MaxCPU, "maxMemoryMiB": k.P.MaxMemoryMiB, "maxDiskGiB": k.P.MaxDiskGiB,
						"defaultTtlMinutes": k.P.DefaultTTLMin, "maxTtlMinutes": k.P.MaxTTLMin, "callsPerMinute": k.P.RatePerMinute},
					"managedLabel": ManagedLabelKey + "=" + ManagedLabelValue,
				}
				var me any
				if err := k.C.JSON(ctx, "GET", "/api/v1/me", nil, nil, &me); err == nil {
					res["identity"] = me
				} else {
					res["identityError"] = err.Error()
				}
				return res, nil
			}},
	}
}

// ---- tool bodies ----

func (k *Kryton) lifecycle(action string, needManaged bool) func(context.Context, json.RawMessage) (any, error) {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		var a struct {
			Machine, Project string
			Force            bool
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		p := k.proj(a.Project)
		m, err := k.scoped(ctx, p, a.Machine, needManaged)
		if err != nil {
			return nil, err
		}
		var body any
		if action == "restart" {
			body = props{"force": a.Force, "wait": false}
		}
		var out any
		if err := k.C.JSON(ctx, "POST", mpath(m.ID, "/"+action), pq(p), body, &out); err != nil {
			return nil, err
		}
		return map[string]any{"machine": m.Spec.Name, "action": action, "result": out}, nil
	}
}

var idemRe = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

func (k *Kryton) createMachine(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Name, Template, OS, Username, Project string
		CPU                                   int
		MemoryMiB                             int `json:"memory_mib"`
		DiskGiB                               int `json:"disk_gib"`
		Labels                                map[string]string
		TTLMinutes                            int      `json:"ttl_minutes"`
		SSHKeys                               []string `json:"ssh_authorized_keys"`
		IdempotencyKey                        string   `json:"idempotency_key"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	p := k.proj(a.Project)
	if a.Name == "" || a.Template == "" {
		return nil, errors.New("name and template are required; call list_templates for template ids")
	}
	items, err := k.catalog(ctx)
	if err != nil {
		return nil, err
	}
	var im *model.Image
	for i := range items {
		if items[i].ID == a.Template {
			im = &items[i]
		}
	}
	if im == nil {
		return nil, fmt.Errorf("unknown template %q; call list_templates", a.Template)
	}
	if a.OS != "" && !strings.EqualFold(a.OS, im.OS) {
		return nil, fmt.Errorf("template %q is a %s image, not %s", im.ID, im.OS, a.OS)
	}
	if a.CPU == 0 {
		a.CPU = max(im.MinCPU, 1)
	}
	if a.MemoryMiB == 0 {
		a.MemoryMiB = max(im.MinMemoryMiB, 512)
	}
	if a.DiskGiB == 0 {
		a.DiskGiB = max(im.DefaultDiskGB, 16)
	}
	for _, c := range []struct {
		what      string
		got, caps int
	}{{"cpu", a.CPU, k.P.MaxCPU}, {"memory_mib", a.MemoryMiB, k.P.MaxMemoryMiB}, {"disk_gib", a.DiskGiB, k.P.MaxDiskGiB}} {
		if c.caps > 0 && c.got > c.caps {
			return nil, fmt.Errorf("%s=%d exceeds this MCP session's cap of %d", c.what, c.got, c.caps)
		}
	}
	if a.TTLMinutes == 0 {
		a.TTLMinutes = k.P.DefaultTTLMin
		if k.P.MaxTTLMin > 0 && a.TTLMinutes > k.P.MaxTTLMin {
			a.TTLMinutes = k.P.MaxTTLMin
		}
	}
	if k.P.MaxTTLMin > 0 && (a.TTLMinutes > k.P.MaxTTLMin || a.TTLMinutes == 0) {
		return nil, fmt.Errorf("ttl_minutes=%d is not allowed: this session requires a TTL of 1 to %d minutes", a.TTLMinutes, k.P.MaxTTLMin)
	}
	if v, ok := a.Labels[ManagedLabelKey]; ok && v != ManagedLabelValue {
		return nil, fmt.Errorf("label %s is reserved (always %s)", ManagedLabelKey, ManagedLabelValue)
	}
	labels := map[string]string{}
	for key, v := range a.Labels {
		labels[key] = v
	}
	labels[ManagedLabelKey] = ManagedLabelValue
	body := props{"project": p, "name": a.Name, "image": im.ID,
		"compute": props{"cpu": a.CPU, "memoryMiB": a.MemoryMiB}, "disk": props{"sizeGiB": a.DiskGiB},
		"labels": labels, "ttlMinutes": a.TTLMinutes}
	if strings.EqualFold(im.OS, "linux") {
		if len(a.SSHKeys) == 0 {
			return nil, errors.New("linux guests are password-locked: pass ssh_authorized_keys with at least one public key")
		}
		for _, key := range a.SSHKeys {
			if strings.Contains(key, "PRIVATE KEY") {
				return nil, errors.New("ssh_authorized_keys must be PUBLIC keys; never send a private key")
			}
		}
		body["initialization"] = props{"username": a.Username, "sshAuthorizedKeys": a.SSHKeys}
	}
	idem := a.IdempotencyKey
	if idem == "" {
		h := sha256.New()
		enc, _ := json.Marshal(body) // map keys are sorted: stable
		h.Write(enc)
		idem = "mcp-" + k.session + "-" + hex.EncodeToString(h.Sum(nil))[:20]
	}
	if !idemRe.MatchString(idem) {
		return nil, errors.New("idempotency_key must be 1-128 characters of A-Za-z0-9_.:-")
	}

	k.mu.Lock()
	if k.P.MaxCreate > 0 && k.created >= k.P.MaxCreate {
		k.mu.Unlock()
		return nil, fmt.Errorf("this MCP session already created %d machines (cap %d); ask the operator to restart it with a higher --max-create", k.created, k.P.MaxCreate)
	}
	k.created++ // reserve; released on failure or replay
	k.mu.Unlock()
	release := func() {
		k.mu.Lock()
		k.created--
		k.mu.Unlock()
	}

	rep, err := k.C.Do(ctx, "POST", "/api/v1/machines", nil, body, map[string]string{"Idempotency-Key": idem})
	if err != nil {
		release()
		return nil, err
	}
	replay := rep.Header.Get("Idempotent-Replay") == "true"
	if replay {
		release()
	}
	var m model.Machine
	if err := json.Unmarshal(rep.Body, &m); err != nil {
		return nil, fmt.Errorf("created, but cannot parse the answer: %w", err)
	}
	res := summary(m)
	res["idempotentReplay"] = replay
	res["ttlMinutes"] = a.TTLMinutes
	if m.GeneratedPassword != "" {
		if k.P.RevealPassword {
			res["generatedPassword"] = m.GeneratedPassword
			res["note"] = "Shown once. Store it now."
		} else {
			res["note"] = "krytond generated a one-time guest password. This MCP server withholds it (start with --reveal-generated-password to return it); the operator cannot retrieve it later."
		}
	}
	return res, nil
}

type bulkResult struct {
	Total     int              `json:"total"`
	Succeeded int              `json:"succeeded"`
	Failed    int              `json:"failed"`
	Results   []map[string]any `json:"results"`
}

func (k *Kryton) bulk(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Action, Selector, Project string
		IDs                       []string
		DryRun                    *bool  `json:"dry_run"`
		ConfirmCount              *int   `json:"confirm_count"`
		SnapshotName              string `json:"snapshot_name"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	switch a.Action {
	case "start", "stop", "snapshot", "delete":
	default:
		return nil, errors.New("action must be start, stop, snapshot or delete")
	}
	if (len(a.IDs) == 0) == (a.Selector == "") {
		return nil, errors.New("give exactly one of ids or selector")
	}
	dry := a.DryRun == nil || *a.DryRun
	p := k.proj(a.Project)
	body := props{"project": p, "action": a.Action}
	if a.Selector != "" {
		sel := a.Selector
		if !k.P.ManageAll {
			sel += "," + ManagedLabelKey + "=" + ManagedLabelValue
		}
		body["selector"] = sel
	} else {
		if !k.P.ManageAll && (a.Action == "stop" || a.Action == "delete") {
			for _, id := range a.IDs {
				if _, err := k.scoped(ctx, p, id, true); err != nil {
					return nil, err
				}
			}
		}
		body["ids"] = a.IDs
	}
	if a.SnapshotName != "" {
		body["snapshotName"] = a.SnapshotName
	}
	run := func(dryRun, confirm bool) (*bulkResult, error) {
		b := props{}
		for key, v := range body {
			b[key] = v
		}
		b["dryRun"] = dryRun
		if confirm {
			b["confirm"] = true
		}
		var out bulkResult
		return &out, k.C.JSON(ctx, "POST", "/api/v1/machines/actions", nil, b, &out)
	}
	pre, err := run(true, false)
	if err != nil {
		return nil, err
	}
	if dry {
		return map[string]any{"dryRun": true, "action": a.Action, "result": pre, "next": "To apply, call again with dry_run=false" + map[bool]string{true: fmt.Sprintf(" and confirm_count=%d", pre.Total), false: ""}[a.Action == "delete"]}, nil
	}
	if a.Action == "delete" {
		if a.ConfirmCount == nil || *a.ConfirmCount != pre.Total {
			return nil, fmt.Errorf("bulk delete would remove %d machines; set confirm_count=%d to proceed (nothing was deleted)", pre.Total, pre.Total)
		}
		if pre.Failed > 0 {
			return nil, fmt.Errorf("the dry run found %d machine(s) that cannot be deleted (protected or in a wrong state); fix the selection first: %s", pre.Failed, mustJSON(pre.Results))
		}
	}
	out, err := run(false, a.Action == "delete")
	if err != nil {
		return nil, err
	}
	return map[string]any{"dryRun": false, "action": a.Action, "result": out}, nil
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func (k *Kryton) runJob(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Machine, Script, Shell, Name, Project string
		TimeoutSeconds                        int `json:"timeout_seconds"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	if a.Script == "" {
		return nil, errors.New("script is required")
	}
	p := k.proj(a.Project)
	m, err := k.scoped(ctx, p, a.Machine, true)
	if err != nil {
		return nil, err
	}
	if a.TimeoutSeconds == 0 {
		a.TimeoutSeconds = 600
	}
	if k.P.MaxJobSeconds > 0 && a.TimeoutSeconds > k.P.MaxJobSeconds {
		return nil, fmt.Errorf("timeout_seconds=%d exceeds this session's cap of %d", a.TimeoutSeconds, k.P.MaxJobSeconds)
	}
	spec := props{"script": a.Script, "timeoutSeconds": a.TimeoutSeconds}
	if a.Shell != "" {
		spec["shell"] = a.Shell
	}
	if a.Name != "" {
		spec["name"] = a.Name
	}
	var out any
	err = k.C.JSON(ctx, "POST", mpath(m.ID, "/jobs"), pq(p), spec, &out)
	return map[string]any{"machine": m.Spec.Name, "job": out}, err
}

// ---- resources ----

func (k *Kryton) readResource(ctx context.Context, uri string) (string, string, error) {
	var v any
	switch {
	case uri == "kryton://machines":
		var out struct {
			Items []model.Machine `json:"items"`
		}
		if err := k.C.JSON(ctx, "GET", "/api/v1/machines", func() url.Values { q := pq(k.P.Project); q.Set("limit", "200"); return q }(), nil, &out); err != nil {
			return "", "", err
		}
		items := []map[string]any{}
		for _, m := range out.Items {
			items = append(items, summary(m))
		}
		v = map[string]any{"project": k.P.Project, "machines": items}
	case uri == "kryton://catalog":
		items, err := k.catalog(ctx)
		if err != nil {
			return "", "", err
		}
		views := []map[string]any{}
		for _, im := range items {
			views = append(views, templateView(im))
		}
		sort.Slice(views, func(i, j int) bool { return views[i]["id"].(string) < views[j]["id"].(string) })
		v = map[string]any{"templates": views}
	case strings.HasPrefix(uri, "kryton://machine/"):
		id := strings.TrimPrefix(uri, "kryton://machine/")
		if !uuidRe.MatchString(id) {
			return "", "", fmt.Errorf("kryton://machine/{id} needs a machine UUID, got %q", id)
		}
		m, err := k.getMachine(ctx, k.P.Project, id)
		if err != nil {
			return "", "", err
		}
		v = m
	default:
		return "", "", fmt.Errorf("unknown resource %q", uri)
	}
	b, err := json.MarshalIndent(v, "", "  ")
	return string(b), "application/json", err
}

// ---- prompts ----

func (k *Kryton) prompts() []Prompt {
	return []Prompt{
		{Name: "provision_windows_dev_box", Description: "Create a Windows development machine and wait until it is usable.",
			Arguments: []PromptArg{{"name", "Machine name (DNS label)", true}, {"template", "Template id; default: the newest ready Windows template", false}, {"ttl_minutes", "Lifetime in minutes (default: server default)", false}},
			Render: func(a map[string]string) (string, error) {
				return fmt.Sprintf(`Provision a Windows development machine named %q on Kryton.
1. Call session_info to learn the caps and whether writes are enabled. Stop and tell me if they are not.
2. Call quota_status; stop if the project cannot fit one more machine.
3. Call list_templates with os=windows%s. Choose a template with ready=true and tell me which one and why.
4. Call create_machine with name=%q, that template%s. Keep cpu/memory/disk at the template minimums unless I asked for more.
5. Call machine_ready with wait=true until ready (repeat at most 5 times), then get_rdp.
6. Report the machine id, state, RDP host/port, the TTL expiry time and that it is labelled created-by=mcp. Never ask for or print passwords.`,
					a["name"], tplNote(a["template"]), a["name"], ttlNote(a["ttl_minutes"])), nil
			}},
		{Name: "provision_linux_box", Description: "Create a Linux machine reachable over SSH.",
			Arguments: []PromptArg{{"name", "Machine name (DNS label)", true}, {"template", "Template id such as ubuntu-24.04", true}, {"ssh_public_key", "Public SSH key (ssh-ed25519 AAAA...)", true}},
			Render: func(a map[string]string) (string, error) {
				return fmt.Sprintf(`Create a Linux machine named %q from template %q on Kryton.
1. Call session_info, then quota_status; stop if writes are disabled or the quota is full.
2. Call create_machine with name=%q, template=%q and ssh_authorized_keys=[%q]. The key must be a public key.
3. Call machine_ready with wait=true, then get_machine, and report the IP address and the SSH user (the template's defaultUser from list_templates).`, a["name"], a["template"], a["name"], a["template"], a["ssh_public_key"]), nil
			}},
		{Name: "cleanup_idle_machines", Description: "Find and (with approval) delete machines this session created that are no longer needed.",
			Arguments: []PromptArg{{"selector", "Label selector (default created-by=mcp)", false}, {"older_than_hours", "Treat machines older than this as candidates (default 24)", false}},
			Render: func(a map[string]string) (string, error) {
				sel, hrs := a["selector"], a["older_than_hours"]
				if sel == "" {
					sel = "created-by=mcp"
				}
				if hrs == "" {
					hrs = "24"
				}
				return fmt.Sprintf(`Clean up idle Kryton machines matching selector %q that are older than %s hours.
1. Call list_machines with that selector. Use state and createdAt/expiresAt in get_machine, and events_recent with machine_id, to judge which are idle. Skip anything protected=true.
2. Present a table (name, state, age, last event) and recommend keep/delete for each. Do not delete yet.
3. For machines I approve, call snapshot_create first if I asked for a safety copy.
4. Call bulk_action with action=delete and dry_run=true; show me the result.
5. Only after I explicitly say yes, call bulk_action with dry_run=false and confirm_count equal to the dry-run total, or delete_machine with confirm set to each exact name.
6. Report what was deleted and what remains.`, sel, hrs), nil
			}},
		{Name: "investigate_machine", Description: "Diagnose a machine that is slow to start or unreachable.",
			Arguments: []PromptArg{{"machine", "Machine id or name", true}},
			Render: func(a map[string]string) (string, error) {
				return fmt.Sprintf(`Diagnose Kryton machine %q.
Call get_machine, machine_ready (wait=false), events_recent (machine_id from get_machine, limit 30) and doctor. Summarise state, install progress, conditions and recent events, name the most likely cause and the next safe step. Do not change anything unless I ask.`, a["machine"]), nil
			}},
	}
}

func tplNote(t string) string {
	if t == "" {
		return ""
	}
	return fmt.Sprintf(" (I prefer %q)", t)
}

func ttlNote(t string) string {
	if t == "" {
		return ""
	}
	return " and ttl_minutes=" + t
}
