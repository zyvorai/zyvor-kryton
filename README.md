<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/social/kryton-banner-dark.png">
  <img src="docs/social/kryton-banner-light.png" width="840" alt="Kryton: One API for Windows and Linux VMs.">
</picture>

[![CI](https://github.com/zyvorai/zyvor-kryton/actions/workflows/ci.yml/badge.svg)](https://github.com/zyvorai/zyvor-kryton/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/zyvorai/zyvor-kryton?label=release&color=0071e3)](https://github.com/zyvorai/zyvor-kryton/releases)
[![License: Zyvor Production Licence v2.0](https://img.shields.io/badge/license-Zyvor_Production_Licence_v2.0-0071e3)](LICENSE)

[Quickstart](#quickstart) &nbsp;·&nbsp; [User guide](docs/USER-GUIDE.md) &nbsp;·&nbsp; [API](docs/API.md) &nbsp;·&nbsp; [GA checklist](docs/GA.md)

</div>

![The Kryton console listing three running machines in the demo provider](docs/assets/screens/machines.jpg)

Kryton is a control plane for Windows and Linux machines. Portals, CI and automation talk to one REST and CloudEvents API whether the backend is an in-memory demo, Windows through [dockur/windows](https://github.com/dockur/windows), Linux cloud images on libvirt, or VMs on KubeVirt.

## Quickstart

Requires **Go 1.27.1+** ([how to install it](docs/INSTALL.md#install-go)).

```bash
git clone https://github.com/zyvorai/zyvor-kryton.git && cd zyvor-kryton
make demo
```

Open [http://localhost:8080](http://localhost:8080). The local demo uses the `demo` provider with authentication **disabled**, for evaluation only. In a second terminal:

```bash
go run ./cmd/krytonctl list
go run ./cmd/krytonctl create win-dev-01
go run ./cmd/krytonctl doctor
```

New here? [FAQ](docs/FAQ.md) · troubleshooting in the [user guide](docs/USER-GUIDE.md#troubleshooting), [AUTH](docs/AUTH.md#troubleshooting) and [KUBEVIRT](docs/KUBEVIRT.md#troubleshooting)

## What you get

| When this happens… | Kryton gives you… |
|---|---|
| Every portal, pipeline and script talks to Windows and Linux VMs differently | **One REST + CloudEvents contract** with OpenAPI at `/openapi.yaml`, whatever the backend |
| You want to prototype on a laptop and ship on Kubernetes | **Same API, four providers**: `demo` → `dockur` / `libvirt` → `kubevirt` |
| You need Linux VMs next to Windows ones | **Eleven Linux cloud-image templates** (Ubuntu, Debian, Rocky, AlmaLinux, CentOS Stream, Fedora) with cloud-init, SSH keys and checksum-pinned images |
| Integrations break when a VM moves namespace or gets renamed | **Stable UUID identity**, independent of the provider's own name |
| Raw KubeVirt gives your apps YAML, not an API | **Machines, lifecycle, snapshots, jobs and an SSE event stream** over HTTP |
| Shared credentials for automation make auditors nervous | **API keys stored as SHA-256 digests**, TLS, per-caller rate limits, `kubevirt` refuses disabled auth unless you set `KRYTON_ALLOW_INSECURE` |
| "Is this host ready?" is a half-day of guessing | **`krytonctl doctor`**: auth, catalog, namespaces, DataSources, snapshot CRDs, StorageClass ↔ snapshot class |

## How it works

![Architecture: clients, krytond, four providers and the machines they run, with CloudEvents and webhooks out](docs/assets/diagrams/architecture.svg)

Callers see one machine API; providers translate it into demo state, dockur compose stacks, libvirt domains or KubeVirt VirtualMachines. Details: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

## Configuration

Set with `KRYTON_*` environment variables. See [docs/CONFIGURATION.md](docs/CONFIGURATION.md).

## Documentation

| Topic | Pages |
|---|---|
| Start | [User guide](docs/USER-GUIDE.md) · [Overview and screenshots](docs/OVERVIEW.md) · [Index](docs/README.md) |
| Deploy | [Install and run](docs/INSTALL.md) · [GA checklist](docs/GA.md) · [Linux templates](docs/LINUX-TEMPLATES.md) · [Cloud providers](docs/PROVIDERS-CLOUD.md) |
| Reference | [API](docs/API.md) · [Configuration](docs/CONFIGURATION.md) · [Architecture](docs/ARCHITECTURE.md) · [Changelog](CHANGELOG.md) |
| AI agents | [MCP server](docs/MCP.md) · [Agent guide](docs/AGENTS.md) |

## What Kryton is not

Not a Windows installer, activation service, or media distributor. Microsoft licensing remains the **operator's** responsibility. Linux images are fetched from the distributions by the operator against an approved checksum; Kryton ships none.

## Maturity

> **Maturity (honest):** [`docs/GA.md`](docs/GA.md) is the production checklist — **`dockur` remains a lab installer and `libvirt` an initial host backend, neither GA**; multi-replica `krytond` is explicitly out of GA scope (single-writer reconciler, in-process event bus). **KubeVirt is the GA path.**

| Area | Status |
|---|---|
| `kubevirt` provider behind Helm, API keys and TLS | GA path |
| `dockur` provider | Lab installer, not GA (no dockur snapshots) |
| `libvirt` provider (Linux) | Initial host backend, not GA |
| `aws`, `gcp`, `azure` providers (one VM per machine, Linux only) | New; tested against fake cloud APIs only, never run on a real cloud ([docs/PROVIDERS-CLOUD.md](docs/PROVIDERS-CLOUD.md)) |
| `demo` provider | Evaluation only, in-memory |
| Multiple `krytond` replicas | Out of GA scope (`replicaCount: 1`) |
| Live migration of the guest VM | Out of GA scope |

## Support

Under the [Free Use Addendum](FREE-USE-ADDENDUM.md), evaluation is free for 60 days on any number of nodes (no production use), and use on up to 3 nodes for your own internal operations, production included, is free; beyond that a paid Order is needed. If it helps you, you can donate any amount you like: <https://rzp.io/rzp/utwdYh3>. A donation is voluntary and supports development and maintenance. It is not a purchase: it buys no support, SLA, features, priority or license, and it is not tax-deductible (Zyvor AI Labs Private Limited is a company, not a charity). Zyvor Enterprise (supported releases, SLAs, a named contact and enterprise features) is separate: [sales@zyvor.dev](mailto:sales@zyvor.dev).

## License

**Free, with no order** ([Kryton Free Use Addendum](FREE-USE-ADDENDUM.md)): evaluate on any number of nodes for 60 days (no production use), or run up to 3 nodes, production included. This applies where other text here says a paid order is needed.

Kryton is source-available under the **[Zyvor Production Licence v2.0](LICENSE)** (SPDX `LicenseRef-Zyvor-Production-2.0`, also in [LICENSES/](LICENSES/LicenseRef-Zyvor-Production-2.0.txt); see [NOTICE](NOTICE)).

- **Evaluation:** Under the [Free Use Addendum](FREE-USE-ADDENDUM.md), evaluation is free for 60 days on any number of nodes (no production use), and use on up to 3 nodes for your own internal operations, production included, is free; beyond that a paid Order is needed.
- **Use beyond the free grants of the [Free Use Addendum](FREE-USE-ADDENDUM.md) needs a paid Order** under the Zyvor Production Licence v2.0. Buy / get a quote: [zyvor.dev/buy](https://zyvor.dev/buy) · [sales@zyvor.dev](mailto:sales@zyvor.dev).
- **Price:** INR 29,699 per node per year incl. 18% GST in India; US$300 per node per year excl. tax elsewhere. Buy: [zyvor.dev/buy](https://zyvor.dev/buy). Orders of USD 5,000 or more and quotes are invoiced in USD through Skydo.

**Zyvor Enterprise** adds what production teams ask for: supported releases, deployment and upgrade guidance, priority incident triage, a named technical contact and 24x7 critical intake. Plans and terms: [docs/SUBSCRIPTION-MODEL.md](docs/SUBSCRIPTION-MODEL.md) · [Pricing](https://zyvor.dev/pricing?utm_source=github&utm_medium=kryton&utm_campaign=readme_license) · [sales@zyvor.dev](mailto:sales@zyvor.dev). Support is on the one Zyvor Support meter per worker node per year: Supported INR 59,999 in India / USD 600 elsewhere, Supported Plus INR 119,999 in India / USD 1,200 elsewhere. Prices: INR incl. 18% GST in India; US dollars excl. tax elsewhere. Buy / get a quote: [zyvor.dev/buy](https://zyvor.dev/buy).

Report vulnerabilities per [SECURITY.md](SECURITY.md). Contributions: [CONTRIBUTING.md](CONTRIBUTING.md).
