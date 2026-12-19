---
hero:
  eyebrow: AI AGENTS
  title: MCP server for agents
---

`krytonctl mcp serve` is a [Model Context Protocol](https://modelcontextprotocol.io) server that lets an AI agent (Claude Code, Claude Desktop, Cursor, or any MCP client) create and manage Windows and Linux machines through a running `krytond`. It is a thin, guarded layer over the REST API in [API.md](API.md): the agent never talks to a provider directly, and every call is still authenticated, role-checked, quota-checked and audited by `krytond` with the API key you give the server.

It follows the conventions of the other Zyvor products (`kaironctl mcp serve`, Veyron's `/mcp`): MCP protocol `2025-06-18` (older `2025-03-26` and `2024-11-05` are negotiated down), snake_case tool names, **read-only until you opt in**, and a `server.json` for the MCP registry. It is standard library only: no new dependency.

For a short, agent-facing summary of the API itself (what to call, error codes, safe patterns), see [AGENTS.md](AGENTS.md) and [`llms.txt`](llms.txt).

## Quick start

```bash
# 1. a key for the agent: operator role, one project (see AUTH.md)
export KRYTON_URL=https://kryton.example.com
export KRYTON_TOKEN=...            # never commit this

# 2. read-only: safe to point at anything
krytonctl mcp serve

# 3. let it create machines it can manage (labelled created-by=mcp, with a TTL)
krytonctl mcp serve --allow-write

# 4. also let it delete, restore snapshots and run guest scripts
krytonctl mcp serve --allow-write --allow-destructive
```

The server reads JSON-RPC from stdin and writes only protocol messages to stdout; logs go to stderr. Try it by hand:

```bash
printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}' \
               '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' | krytonctl mcp serve | head -c 400
```

Give the agent its own key, not an admin key. A viewer key makes every write fail at `krytond` even if you start the MCP server with `--allow-write`, which is a good second lock:

```bash
TOKEN=$(krytonctl generate-token)
krytonctl hash-token "$TOKEN"   # put the digest in keys.json with "role": "operator", "projects": ["agents"]
```

## Client configuration

Replace the URL and token file. The key is read from `KRYTON_TOKEN` or `--token-file`; there is deliberately no `--token` flag, so the key never shows in `ps`. Ready-to-copy files are in [`examples/mcp/`](https://github.com/zyvorai/zyvor-kryton/tree/main/examples/mcp).

=== "Claude Code"

    Project-scoped `.mcp.json` (Claude Code expands `${VAR}` from your shell):

    ```json
    {
      "mcpServers": {
        "kryton": {
          "command": "krytonctl",
          "args": ["mcp", "serve", "--allow-write", "--project", "agents"],
          "env": {
            "KRYTON_URL": "https://kryton.example.com",
            "KRYTON_TOKEN": "${KRYTON_TOKEN}"
          }
        }
      }
    }
    ```

    or `claude mcp add kryton --env KRYTON_URL=https://kryton.example.com --env KRYTON_TOKEN="$KRYTON_TOKEN" -- krytonctl mcp serve --allow-write`.

=== "Claude Desktop"

    `~/Library/Application Support/Claude/claude_desktop_config.json` (macOS) or `%APPDATA%\Claude\claude_desktop_config.json`. Desktop does not expand variables, so keep the key in a `chmod 600` file:

    ```json
    {
      "mcpServers": {
        "kryton": {
          "command": "/usr/local/bin/krytonctl",
          "args": ["mcp", "serve", "--allow-write",
                   "--url", "https://kryton.example.com",
                   "--token-file", "/Users/you/.kryton/agent.token"]
        }
      }
    }
    ```

=== "Cursor"

    `.cursor/mcp.json` in the project, or `~/.cursor/mcp.json`:

    ```json
    {
      "mcpServers": {
        "kryton": {
          "command": "krytonctl",
          "args": ["mcp", "serve", "--allow-write",
                   "--url", "https://kryton.example.com",
                   "--token-file", "/home/you/.kryton/agent.token"]
        }
      }
    }
    ```

=== "Remote (HTTP)"

    Run the server once, centrally (see [Streamable HTTP](#streamable-http-and-kubernetes)) and point clients at it:

    ```json
    {
      "mcpServers": {
        "kryton": {
          "type": "http",
          "url": "https://mcp.kryton.example.com/mcp",
          "headers": {"Authorization": "Bearer ${KRYTON_MCP_TOKEN}"}
        }
      }
    }
    ```

!!! note "What has and has not been tried"
    The server was exercised with the official MCP Inspector CLI and a scripted stdio client (see [Testing](#testing)). The client snippets above follow each product's documented `mcpServers` format but were **not** run in Claude Desktop, Claude Code or Cursor themselves.

## Tools

Annotations follow the MCP spec: `readOnlyHint`, `destructiveHint`, `idempotentHint`. "Needs" is the server switch that makes a tool appear in `tools/list` at all.

| Tool | Does | Annotations | Needs |
|------|------|-------------|-------|
| `list_templates` | Templates/images with OS, minimum CPU and memory, readiness. Filter by `os`. | read-only | - |
| `list_machines` | Compact machine list; `selector`, `state`, `name`, paging. | read-only | - |
| `get_machine` | Full machine state (secrets redacted). Accepts id or exact name. | read-only | - |
| `snapshot_list` | A machine's snapshots. | read-only | - |
| `job_status` | A guest job's state, or recent jobs; optional output tail. | read-only | - |
| `machine_ready` | Readiness probe (long-poll up to 120 s); falls back to `state` on providers without one. | read-only | - |
| `get_rdp` | RDP host, port, username, IPs. **No passwords.** | read-only | - |
| `console_info` | Console URL and kind. **No console ticket is minted.** | read-only | - |
| `events_recent` | Recent CloudEvents with `type`, `machine_id`, `since`. | read-only | - |
| `quota_status` | Project limits and usage. | read-only | - |
| `fleet_summary` | Totals, optionally grouped by a label key. | read-only | - |
| `doctor` | Environment diagnostics. | read-only | - |
| `session_info` | This session's mode, caps, created count, API identity. | read-only | - |
| `create_machine` | Create from a template; sets `created-by=mcp`, a TTL, an `Idempotency-Key`; enforces caps. | write | `--allow-write` |
| `start_machine` | Start. | write, idempotent | `--allow-write` |
| `stop_machine` | Stop (scoped to machines this session created). | write, idempotent | `--allow-write` |
| `restart_machine` | Graceful restart (dockur provider). | write | `--allow-write` |
| `snapshot_create` | Snapshot a machine. | write | `--allow-write` |
| `snapshot_restore` | Roll a machine back. `confirm` must equal its name. | write, **destructive** | `--allow-destructive` |
| `delete_machine` | Delete. `confirm` must equal its name; refuses protected machines. `dry_run`. | write, **destructive**, idempotent | `--allow-destructive` |
| `bulk_action` | start/stop/snapshot/delete up to 100 machines by ids or selector. `dry_run` defaults to **true**. | write, **destructive** | `--allow-destructive` |
| `run_job` | Run a script in a Windows guest (dockur job agent). | write, **destructive** | `--allow-destructive` |

`run_job` is marked destructive because it executes arbitrary code in the guest. Machines are addressed by `machine`, which takes a UUID or an exact name; an ambiguous or missing name is a tool error that tells the agent to use `list_machines`.

### Resources and prompts

| URI | Content |
|-----|---------|
| `kryton://machines` | Compact list of the default project's machines |
| `kryton://machine/{id}` | One machine in full (resource template) |
| `kryton://catalog` | Templates `create_machine` accepts |

| Prompt | Arguments | Walks the agent through |
|--------|-----------|-------------------------|
| `provision_windows_dev_box` | `name`, `template?`, `ttl_minutes?` | session_info, quota_status, list_templates, create_machine, machine_ready, get_rdp |
| `provision_linux_box` | `name`, `template`, `ssh_public_key` | the same for Linux with an SSH key |
| `cleanup_idle_machines` | `selector?`, `older_than_hours?` | list, judge idleness, snapshot, **dry run**, ask the human, then delete |
| `investigate_machine` | `machine` | get_machine, machine_ready, events_recent, doctor; changes nothing |

## Safety model

![How an agent reaches a machine: three gates, then krytond](assets/diagrams/mcp-gates.svg)

Layered, and each layer works on its own:

1. **Your API key is the outer wall.** `krytond` still enforces role, project scope, quotas, delete protection and rate limits, and writes the audit log. Use an operator (or viewer) key limited to one project.
2. **Read-only by default.** Without `--allow-write` no state-changing tool is listed or callable. `--read-only` (or `KRYTON_MCP_READ_ONLY=true`) is a hard override that wins over `--allow-write`, handy in shared configs.
3. **Destructive tools are a second switch.** `delete_machine`, `snapshot_restore`, `bulk_action` and `run_job` need `--allow-destructive`.
4. **Scope: `created-by=mcp`.** `create_machine` always stamps this label (an agent cannot set it to something else). Unless you pass `--manage-all`, `stop`, `restart`, `snapshot_restore`, `delete`, `run_job` and bulk `stop`/`delete` work only on machines carrying it, so an agent cannot stop or delete a colleague's production machine. Bulk selectors get `,created-by=mcp` appended. `start_machine` and `snapshot_create` are harmless enough to work anywhere.
5. **Confirm guards.** `delete_machine` and `snapshot_restore` need `confirm` equal to the exact machine name; both support `dry_run`. Bulk delete needs `dry_run=false` **and** `confirm_count` equal to what the server's own dry run counted, and it refuses when the dry run found machines that cannot be deleted. Delete protection (`MACHINE_PROTECTED`) is checked before and enforced by `krytond`.
6. **Caps per server process.** `--max-create` (5), `--max-cpu` (8), `--max-memory-mib` (16384), `--max-disk-gib` (200), `--max-job-seconds` (3600); `0` disables a cap. CPU, memory and disk default to the template's minimums. Over-cap requests are tool errors that name the cap.
7. **Machines expire.** Machines created without `ttl_minutes` get `--default-ttl` (240); `--max-ttl` (1440) is the ceiling. Krytond's TTL reconciler deletes them (it skips protected ones).
8. **Idempotent creates.** Every create sends an `Idempotency-Key` (yours via `idempotency_key`, otherwise derived from the arguments and the session), so a retried call after a timeout never makes a duplicate. A replay does not count against `--max-create`. Keys live 24 h in krytond's memory; if an agent deletes a machine and wants the same name again in the same session, pass a fresh `idempotency_key`.
9. **Rate limit.** `--rate` tool calls per minute (120), token bucket.
10. **Secrets stay out of the model.** Passwords, tokens, tickets, API keys and private keys are redacted from every tool result, resource and error: JSON values under secret-looking keys, `key=value` assignments in logs, `Bearer ...`, PEM private-key blocks and the server's own API key wherever it appears. The one-time `generatedPassword` of a new machine is withheld unless the operator starts the server with `--reveal-generated-password`. `get_rdp` and `console_info` return no credentials, and the server never mints console tickets. Public SSH keys are not secrets and pass through; `create_machine` rejects anything that looks like a private key. Redaction is pattern based, so treat it as a safety net, not a guarantee: do not let an agent read guest files that hold secrets.
11. **Audit.** Every write tool call is logged to stderr (tool, outcome, duration, argument size; never arguments or keys), and `krytond`'s own audit log records the API calls under the key's name.

Known limits: the per-process counters (`--max-create`) reset when the server restarts, and in HTTP mode all clients share one session; protections and idempotency keys live in `krytond` memory/state as described in [API.md](API.md#fleet-operations).

## Flags and environment

| Flag | Default | Meaning |
|------|---------|---------|
| `--url` / `KRYTON_URL` | `http://localhost:8080` | krytond base URL |
| `--token-file` / `KRYTON_TOKEN` | required | API key |
| `--project` / `KRYTON_PROJECT` | `default` | default project (every tool also takes `project`) |
| `--allow-write` | off | offer create/start/stop/restart/snapshot |
| `--allow-destructive` | off | also delete, restore, bulk, run_job |
| `--read-only` / `KRYTON_MCP_READ_ONLY` | off | hard read-only |
| `--manage-all` | off | lift the `created-by=mcp` scope |
| `--allow-tools a,b` | all | allow-list; only these are offered |
| `--max-create`, `--max-cpu`, `--max-memory-mib`, `--max-disk-gib`, `--max-job-seconds` | 5, 8, 16384, 200, 3600 | caps (0 = none) |
| `--default-ttl`, `--max-ttl` | 240, 1440 | minutes |
| `--rate` | 120 | calls per minute |
| `--reveal-generated-password` | off | return the one-time guest password |
| `--http ADDR`, `KRYTON_MCP_TOKEN` / `--http-token-file`, `--allow-origin` | off | Streamable HTTP instead of stdio |

## Streamable HTTP and Kubernetes

`--http 127.0.0.1:8765` serves the MCP Streamable HTTP transport on `/mcp` (POST only; one JSON reply per request, no server-sent stream) and `/healthz`. Every request needs `Authorization: Bearer <KRYTON_MCP_TOKEN>` (at least 16 characters; the server refuses to start without one), and a request that carries an `Origin` header must come from a loopback host or `--allow-origin`. The server speaks plain HTTP: bind loopback, or put TLS in front (Ingress, Gateway, a mesh). Use it when several agents should share one guarded endpoint; for a single developer, stdio is simpler and has no network surface.

The Helm chart can run it as its own Deployment (off by default) with both secrets referenced, never inlined:

```bash
kubectl -n kryton create secret generic kryton-mcp-key    --from-literal=token="$AGENT_API_KEY"
kubectl -n kryton create secret generic kryton-mcp-client --from-literal=token="$(krytonctl generate-token)"

helm upgrade --install kryton deploy/helm/kryton -n kryton \
  --set mcp.enabled=true \
  --set mcp.apiKeySecret.name=kryton-mcp-key \
  --set mcp.clientTokenSecret.name=kryton-mcp-client \
  --set mcp.allowWrite=true          # omit for read-only
```

`kryton-mcp-key` holds an operator key registered in `keys.json` (see [AUTH.md](AUTH.md)); `kryton-mcp-client` is the bearer your MCP clients present. The Deployment reuses the `krytond` image (which ships `/krytonctl`), runs non-root with a read-only root filesystem and no service-account token, and reaches `krytond` through the in-cluster Service. All caps are `mcp.*` values (`values.yaml`). `docker build --target mcp .` produces a stdio-only image whose entrypoint is `krytonctl mcp serve`, the shape `server.json` references.

## Example session

An agent asked to "give me a Windows 11 box for a day, then clean up". Output abridged and illustrative; the reply fields come from a run against the demo provider.

```text
user      Spin up a Windows 11 dev machine called dev-win for today.

agent     session_info()
  -> allowWrite: true, allowDestructive: false, caps: {maxCreate: 5, created: 0, maxCpu: 8, ...},
     identity: {role: "operator", projects: ["agents"]}
agent     quota_status()
  -> usage: {machines: 2, vCPU: 8}, limits: {maxMachines: 10, maxVCPU: 32}
agent     list_templates(os="windows")
  -> windows-11-enterprise (minCpu 4, minMemoryMiB 8192, ready: true), windows-11-pro, ...
agent     create_machine(name="dev-win", template="windows-11-enterprise", ttl_minutes=1440)
  -> id 49637b4e-..., state: "provisioning", labels: {created-by: "mcp"},
     expiresAt: "2026-12-20T10:10:06Z", idempotentReplay: false,
     note: "krytond generated a one-time guest password. This MCP server withholds it ..."
agent     machine_ready(machine="dev-win", wait=true, timeout_seconds=60)
  -> ready: true, state: "running"
agent     get_rdp(machine="dev-win")
  -> ipAddresses: ["10.44.0.20"], rdpPort: 3389, "Passwords are never returned by this server."

agent     Your machine dev-win is running (4 vCPU, 8 GiB). It expires tomorrow 10:10 UTC and is
          labelled created-by=mcp. The initial password was withheld; ask your operator to
          start the MCP server with --reveal-generated-password or set one in the dockur options.

user      Done for today, delete it.

agent     snapshot_create(machine="dev-win", name="end-of-day")        # asked first, you said yes
agent     delete_machine(machine="dev-win", confirm="dev-win")
  -> deleted: "dev-win"
```

Attempts the guard rails stop (these are the actual tool error texts):

```text
delete_machine(machine="dev-win", confirm="yes")
  -> confirm must equal the machine name "dev-win"; nothing was deleted
delete_machine(machine="prod-db", confirm="prod-db")
  -> machine "prod-db" is not labelled created-by=mcp, so this MCP session may not change it ...
bulk_action(action="delete", selector="created-by=mcp", dry_run=false)
  -> bulk delete would remove 1 machines; set confirm_count=1 to proceed (nothing was deleted)
create_machine(name="big", template="windows-11-enterprise", cpu=64)
  -> cpu=64 exceeds this MCP session's cap of 8
```

## Testing

What the repository tests (`go test ./internal/mcp`): protocol handshake and version negotiation, schema validity of every listed tool, success and error paths, read-only mode, the allow-list, destructive gating, per-session caps and the idempotent replay, the confirm guards and `created-by=mcp` scope, delete protection, redaction, malformed JSON-RPC (parse error, invalid request, batch, unknown method/tool, notifications), rate limiting, resources, prompts, stdio framing and the HTTP transport's auth, origin and method handling, against a fake `krytond`. `TestToolsCallDocumentedEndpoints` fails when a tool calls an API path that `openapi.yaml` lacks.

End to end, against a real `krytond` (demo provider, apikey mode, throwaway key), a scripted stdio client drove `krytonctl mcp serve` through create, idempotent replay, list, ready, stop/start, snapshot create/list/restore, bulk dry run and delete, and delete with and without confirm; the official MCP Inspector CLI (`@modelcontextprotocol/inspector --cli`) independently listed tools, resources and prompts and called `quota_status`, which checks that a third-party client accepts the handshake and schemas. The HTTP transport was exercised with `curl` (401 without the bearer, 403 for a foreign origin, a tool call with it).

Not tested: real Claude Desktop, Claude Code or Cursor sessions; the `dockur`, `libvirt` and `kubevirt` providers (so `run_job`, `machine_ready` against a real readiness probe and `restart_machine` are covered only by the fake and the demo provider's 501 path); Streamable HTTP behind a real TLS proxy; the Helm Deployment on a cluster (it renders and lints); and the published registry image.
