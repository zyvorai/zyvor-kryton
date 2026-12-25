---
hero:
  eyebrow: OVERVIEW
  title: Kryton overview
---

# Kryton overview

Highlights, console screenshots, diagrams and who does what.

[Back to the README](https://github.com/zyvorai/zyvor-kryton#readme)

## Highlights

From [CHANGELOG.md](https://github.com/zyvorai/zyvor-kryton/blob/main/CHANGELOG.md) (1.1.0 to 1.4.4, plus the *Unreleased* changes on `main`; the v0.1.0 tag predates some of them, including MCP and the public cloud providers):

| | |
|---|---|
| **Operations and observability** | Prometheus `/metrics` (machines by state, provider health, latency histograms, quotas) behind a metrics token; append-only audit log with `GET /api/v1/audit`; HMAC-signed per-project webhooks with retries, dead letters and an SSRF guard; cron-scheduled start/stop/restart/snapshot with timezones; machine TTL extend/default; per-project quotas; per-project API-key roles. See [docs/OBSERVABILITY.md](OBSERVABILITY.md). |
| **Unattended Windows workflows** | dockur machines can mount a host-managed shared folder and an OEM script, run guest **jobs** (`krytonctl job-run --wait`), expose a real **readiness probe** (`/machines/{id}/ready`: container, RDP handshake, agent heartbeat), restart gracefully, and report install progress. Passwords are generated when omitted, and RDP and the console bind to loopback unless you opt in with `publicBind`. |
| **API rate limiting** | `KRYTON_RATE_LIMIT_RPS` / `KRYTON_RATE_LIMIT_BURST`: a per-caller token bucket keyed by API-key name, returning `429` / `RATE_LIMITED`. Off by default. |
| **Fleet operations** | Label selectors on `GET /machines?selector=`, `Idempotency-Key` on create, bulk start/stop/snapshot/delete by id or selector with `dryRun` and a delete `confirm` guard (`POST /machines/actions`, up to 100 machines, per-machine results), `allowedActions` on machines, `state`/`name` list filters, `summary?groupBy=` and event filters (`type`, `machineId`, `since`) on both the list and the SSE stream. See [docs/API.md](API.md#fleet-operations); research and ranked ideas in [docs/RESEARCH.md](RESEARCH.md). |
| **Guard rails** | Delete protection (blocks delete, bulk delete and TTL expiry), snapshot retention and run-now for schedules, auto-disable after repeated failures, and a project-wide snapshot inventory. The web console covers these plus bulk actions with a dry-run preview. See [docs/API.md](API.md#fleet-operations). |
| **AI agents (MCP)** | `krytonctl mcp serve` is a standard-library MCP server (stdio or Streamable HTTP) so Claude Code, Claude Desktop, Cursor and other agents can create and manage machines safely: read-only by default, created machines labelled `created-by=mcp` with a TTL, confirm-by-name deletes, bulk dry-run, caps, rate limit and secret redaction. Plus [`llms.txt`](llms.txt), [docs/AGENTS.md](AGENTS.md), `operationId` on every OpenAPI operation, a Helm option and a registry `server.json`. See [docs/MCP.md](MCP.md). |
| **Console usability** (unreleased) | An expired or rejected key returns to sign-in with a message and keeps the page you were on; deleting a machine asks you to type its name; Machines sorts and pages, IDs have copy buttons; Jobs tells "failed to load" apart from "no jobs"; a first-run guide, keyboard shortcuts and a skip link. |
| **API consistency** (unreleased) | An invalid `?limit=` is `400`, empty lists are `[]`, and `401`, unknown-route `404` and `405` use the JSON error envelope. At most 64 labels per machine. |
| **Pagination** | `GET /api/v1/machines?limit=&cursor=` with `nextCursor`, matching the events API. |
| **Helm for operations** | `serviceMonitor` and `podDisruptionBudget` templates, plus a chart README for every values key and overlay. |
| **KubeVirt production scripts** | `scripts/setup-kubevirt-production.sh` automates golden-image build and CDI bootstrap end to end. |
| **Lab auto-auth** | `KRYTON_LAB_AUTO_AUTH` so shared lab hosts don't need a bearer token pasted per session. |
| **Full dockur options** | `spec.dockur` on create: credentials, locale, AD join, shared folders, custom ISO, secure boot + TPM, extra disks and more. |
| **Console and catalog** | Embedded noVNC console with no CDN dependency, Copy RDP, and 14 Windows catalog images. |

## Feature graphic

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/marketing/features-dark.svg">
  <img src="assets/marketing/features-light.svg" alt="Eight things Kryton gives you: one contract, four providers, Windows and Linux, snapshots, events, keys and SSO, MCP agents and the doctor command" width="100%">
</picture>

## The console

<p align="center">
  <img src="assets/screens/signin.jpg" alt="Kryton sign-in with Haven SSO first and an API key fallback" width="49%">
  <img src="assets/screens/machines.jpg" alt="Kryton machines list" width="49%">
  <img src="assets/screens/create-machine.jpg" alt="New machine dialog on the Windows tab with size presets and a first-install notice" width="49%">
  <img src="assets/screens/machine-drawer.jpg" alt="Machine drawer with Stop, Console, Snapshot, Protect and Delete" width="49%">
</p>

Press `Ctrl/Cmd-K` for the command palette and `?` for the keyboard shortcuts. Brand assets (mark, wordmark, favicon, social card) live in [`docs/assets/brand/`](https://github.com/zyvorai/zyvor-kryton/tree/main/docs/assets/brand).

## How a request flows

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/marketing/how-it-works-dark.svg">
  <img src="assets/marketing/how-it-works-light.svg" alt="How it works in four steps: pick an image, call the API, Kryton provisions, connect and react" width="100%">
</picture>

```text
  Veyron / Zeus / Atlas / Haven / Axiom / CI
                    │
             REST + CloudEvents
                    │
                 Kryton
    demo │ dockur │ libvirt │ kubevirt
```

## Diagrams

| Diagram | What it shows |
|---|---|
| [Machine lifecycle](assets/diagrams/lifecycle.svg) | Every state, delete protection and the Windows first install |
| [Request path and auth modes](assets/diagrams/request-path.svg) | API key, SSO or disabled, then roles, limits and the lockout |
| [Providers compared](assets/diagrams/providers.svg) | demo, dockur, libvirt and KubeVirt side by side |
| [Windows install pipeline](assets/diagrams/windows-install.svg) | ISO download to ready, with measured durations ([DOCKUR.md](DOCKUR.md)) |
| [SSO sequence](assets/diagrams/sso-sequence.svg) | Browser, Kryton and the IdP ([SSO.md](SSO.md)) |
| [Agent gates](assets/diagrams/mcp-gates.svg) | Read-only, write, destructive and confirm-by-name ([MCP.md](MCP.md)) |

Every asset is listed in [docs/GRAPHICS.md](GRAPHICS.md).

## How to use Kryton

Full walkthroughs: **[docs/USER-GUIDE.md](USER-GUIDE.md)**.

| You are… | Do this | Provider | Auth |
|----------|---------|----------|------|
| Trying locally | `make demo` → `:8080` | `demo` | off |
| Real Windows in a lab | [Remote deploy](INSTALL.md#remote-deploy) + [dockur](INSTALL.md#dockur-lab-provider) | `dockur` | apikey |
| Linux VMs on a KVM host | [Linux on libvirt](INSTALL.md#linux-vms-libvirt-and-kubevirt) | `libvirt` | apikey |
| Production K8s | [Golden image](GOLDEN-IMAGES.md) + [KubeVirt](INSTALL.md#kubevirt-windows-vms) + Helm (Windows and Linux) | `kubevirt` | apikey + TLS |
| Portal / CI | [API](INSTALL.md#api) + `KRYTON_TOKEN` | any | apikey |

## Part of the Zyvor stack

| Product | Role next to Kryton |
|---|---|
| **Kryton** | Windows and Linux machine control plane: one machine API over demo, dockur, libvirt and KubeVirt |
| **[Atlas](https://github.com/zyvorai/zyvor-atlas)** | Storage control plane; Kryton integrates via Settings → Integrations ([docs/ATLAS.md](ATLAS.md)) |
| **[Haven](https://github.com/zyvorai/zyvor-haven)** | A suite product Kryton's CORS support is designed for, so its browser UI can call Kryton |
| **[Kairon](https://github.com/zyvorai/zyvor-kairon)** | Next to Kryton: VMs on Kubernetes without KubeVirt, including Windows guests |

→ [zyvor.dev](https://zyvor.dev)
