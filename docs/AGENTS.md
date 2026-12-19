---
hero:
  eyebrow: AI AGENTS
  title: Kryton for agents
---

A compact guide for an AI agent (or the person wiring one up) that has to create and manage machines through Kryton. Two ways in: the **MCP server** (`krytonctl mcp serve`, guarded, recommended; see [MCP.md](MCP.md)) or the **REST API** directly (below). Machine-readable entry points: [`/llms.txt`](llms.txt), `GET /api/v1` (discovery, no auth), `GET /openapi.yaml` (OpenAPI 3.1 with an `operationId` on every operation).

## Rules of the road

1. **Discover first.** `GET /api/v1/images` lists templates (`id`, `os`, `minCpu`, `minMemoryMiB`, `defaultDiskGiB`, `ready`). `GET /api/v1/quotas/{project}` shows headroom. `GET /api/v1/capabilities` says what the provider supports (snapshots, console, TTL). `GET /api/v1/me` shows your role and projects.
2. **Everything is project scoped.** Pass `project` in the body or query. A key can be limited to projects and a role (`viewer` < `operator` < `admin`); a 403 means the key, not the request, is the problem.
3. **Creates are asynchronous.** `POST /machines` returns `201` while the machine is `provisioning`. Poll `GET /machines/{id}` (watch `state`, `progressPercent`, `message`) or `GET /machines/{id}/ready?wait=true`, or subscribe to `GET /events/stream`.
4. **Always send `Idempotency-Key` on create.** A retry with the same key and body returns the original result; a different body is `422 IDEMPOTENCY_KEY_REUSED`.
5. **Label and expire what you create.** Set `labels` (for example `created-by=<agent>`) and `ttlMinutes`, so cleanup is one selector query away and forgotten machines delete themselves.
6. **Dry-run bulk changes.** `POST /machines/actions` with `"dryRun": true` first; a real bulk delete also needs `"confirm": true`. Cap is 100 machines per call.
7. **Respect `allowedActions` and `protection`.** Each machine lists the actions it accepts now. A machine with `protection` returns `409 MACHINE_PROTECTED` on delete; do not try to remove protection, ask a human.
8. **Never print secrets.** `generatedPassword` appears once in the create response. Do not log it, do not store it in labels.
9. **Back off on 429.** `RATE_LIMITED` has no body contract beyond the envelope; wait and retry with the same Idempotency-Key.

## Error envelope

Every non-2xx response is `{"error": {"code", "message", "hint?", "requestId"}}`. Codes worth handling: `INVALID_REQUEST` (fix the input; read `message`), `UNAUTHORIZED`, `FORBIDDEN`, `NOT_FOUND`, `CONFLICT` (name taken), `QUOTA_EXCEEDED` (delete something or ask for more quota), `MACHINE_PROTECTED`, `PRECONDITION_FAILED` (wrong state for the action), `IDEMPOTENCY_IN_PROGRESS` (retry shortly), `UNSUPPORTED` / `NOT_CONFIGURED` (`501`, the provider cannot do this), `RATE_LIMITED`.

## The 10 calls most tasks need

| Intent | Call (`operationId`) |
|--------|----------------------|
| What can I create? | `GET /api/v1/images` (`listImages`) |
| Do I have room? | `GET /api/v1/quotas/{project}` (`getQuota`) |
| Create | `POST /api/v1/machines` (`createMachine`) with `Idempotency-Key` |
| Find mine | `GET /api/v1/machines?selector=created-by=agent` (`listMachines`) |
| Is it up? | `GET /api/v1/machines/{id}/ready?wait=true` (`getMachineReadiness`, dockur) or poll `getMachine` |
| Start / stop | `POST /api/v1/machines/{id}/start` / `/stop` |
| Safety copy | `POST /api/v1/machines/{id}/snapshot` (`createSnapshot`) |
| Roll back | `POST /api/v1/machines/{id}/snapshots/{sid}/restore` (`restoreSnapshot`) |
| Run a script in a Windows guest | `POST /api/v1/machines/{id}/jobs` (`submitGuestJob`), poll `getGuestJob` |
| Delete | `DELETE /api/v1/machines/{id}` (`deleteMachine`); bulk: `bulkMachineAction` |

A minimal create, with the guards:

```bash
curl -sS -X POST "$KRYTON_URL/api/v1/machines" \
  -H "Authorization: Bearer $KRYTON_TOKEN" -H "Content-Type: application/json" \
  -H "Idempotency-Key: agent-task-42-dev-win" \
  -d '{"project":"agents","name":"dev-win","image":"windows-11-enterprise",
       "compute":{"cpu":4,"memoryMiB":8192},"disk":{"sizeGiB":80},
       "labels":{"created-by":"agent"},"ttlMinutes":240}'
```

Linux guests are password-locked: add `"initialization": {"username": "ubuntu", "sshAuthorizedKeys": ["ssh-ed25519 AAAA..."]}` with a **public** key.

## Generating tools from the spec

`openapi.yaml` has a unique `operationId` for every operation (a test keeps it that way), schemas for `Machine`, `MachineList`, `Snapshot`, `CreateMachine`, `GuestJobSpec`, `ProjectQuota` and more, and a bearer security scheme. Generic OpenAPI-to-MCP generators work, but they expose delete and bulk operations without the guards in [MCP.md](MCP.md#safety-model) (scope label, confirm-by-name, dry-run default, caps, TTL, redaction). Prefer `krytonctl mcp serve`; if you generate your own, restrict it to the read-only operations plus `createMachine` with a TTL.

## Where to read more

[MCP.md](MCP.md) (tools, safety model, client configs) · [API.md](API.md) (full endpoint list, fleet operations) · [AUTH.md](AUTH.md) (keys and roles) · [OBSERVABILITY.md](OBSERVABILITY.md) (events, audit, quotas, webhooks)
