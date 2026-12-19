---
hero:
  eyebrow: USER GUIDE
  title: Kryton user guide
---

How to use Kryton from first eval through production KubeVirt. One API — four providers, Windows and Linux guests.

---

## Choose your path

| You are… | Provider | Auth | Start here |
|----------|----------|------|------------|
| Evaluating the UI/API locally | `demo` | disabled | [§1 Evaluator](#1-evaluator-local-demo) |
| Running real Windows in a lab | `dockur` | apikey on shared hosts | [§2 Lab operator](#2-lab-operator-dockur) |
| Running Linux VMs on a KVM host | `libvirt` | apikey | [§2b Linux operator](#2b-linux-operator-libvirt) |
| Operating production K8s estates | `kubevirt` | apikey + TLS | [§3 Production](#3-production-operator-kubevirt) |
| Wiring a portal or CI pipeline | any | apikey or proxy | [§4 Integrator](#4-integrator-api--automation) |

---

![Providers compared](assets/diagrams/providers.svg)

![Machine lifecycle](assets/diagrams/lifecycle.svg)

## 1. Evaluator (local demo)

**Goal:** See the dashboard and API without Kubernetes or Docker.

### Install and run

```bash
git clone https://github.com/zyvorai/kryton.git
cd kryton
make demo
```

Open **http://localhost:8080**. Auth is **disabled** — do not expose this port publicly.

### CLI

```bash
go run ./cmd/krytonctl list
go run ./cmd/krytonctl create win-dev-01
go run ./cmd/krytonctl get <uuid>
go run ./cmd/krytonctl doctor
go run ./cmd/krytonctl delete <uuid>
```

### UI walkthrough

![Kryton console: overview in dark mode](assets/screens/overview-dark.jpg)

1. **Overview** — project summary and recent activity  
2. **Machines** — create, start/stop, open console, snapshots (demo simulates progress)  
3. **Images** — catalog of Windows image IDs  
4. **Activity** — event stream (SSE also at `/api/v1/events/stream`)  
5. **Settings** — provider info, storage, Atlas integration (when configured)

### What you get

In-memory machines with stable UUIDs. No real Windows — suitable for API contract tests and UI exploration.

---

## 2. Lab operator (dockur)

**Goal:** Real Windows guests on a Linux host with Docker/Podman + KVM.

### Requirements

- Linux x86_64, `/dev/kvm`, Docker or Podman + Compose v2  
- ~32–64 GiB disk per VM  
- Outbound HTTPS (443) to `docker.io` (the `dockurr/windows` image), the container registries it uses (`registry-1.docker.io`, `ghcr.io`) and Microsoft's download hosts (the Windows ISO). `curl -sI https://registry-1.docker.io/v2/` should answer, not hang.  
- User in `docker` group if using Docker  
- Go 1.27.1+ only if you build from source: [install steps](https://github.com/zyvorai/zyvor-kryton#install-go-only-to-build-from-source) (Ubuntu 24.04 needs the official tarball), or use a release binary

On a [FluxVM](https://zyvor.dev) guest whose default egress mode is `loopback` the host has no internet at all (installs time out). Open egress for that VM only:

```bash
fluxctl network egress-set <id> --mode allowlist \
  --allow 0.0.0.0/0:tcp/443 --allow 0.0.0.0/0:tcp/80 --allow 0.0.0.0/0:udp/53
```

### Deploy Kryton to a lab host

```bash
make deploy-remote H=<host> U=<user> ARGS='--quick --key'
```

Then enable dockur (see [DEPLOY-REMOTE.md](DEPLOY-REMOTE.md)) or use hardened lab units:

```bash
ssh <user>@<host>
cd ~/.deployments/kryton
./scripts/ensure-api-keys.sh
KRYTON_LAB_PUBLIC_HOST=<public-ip> ./scripts/harden-lab-services.sh
```

This installs:

- `kryton-dockur.service` on **:7088** (typical)  
- `kryton-kubevirt.service` on **:9088** (typical)  
- apikey auth + **lab auto-auth** for the browser UI

### Authenticate

Full key lifecycle: **[AUTH.md](AUTH.md)**.

**Create / show the key** (on the lab host):

```bash
./scripts/ensure-api-keys.sh
cat ~/.kryton/lab.token
# laptop: ssh <user>@<host> 'cat ~/.kryton/lab.token'
```

**Browser:** Open `http://<host>:7088/`.

- With **lab auto-auth** (`harden-lab-services.sh`): UI connects without pasting.
- Without auto-auth: the sign-in screen → paste the bearer from `lab.token` → **Sign in with API key**. If your administrator enabled single sign-on there is also a **Sign in with SSO** button ([SSO.md](SSO.md)).
- Expired or revoked key: the console returns to sign-in with a message and keeps the page you were on.
- Preview the sign-in screen locally: `make demo-login` (or `make demo-sso` with a fake SSO provider).

**CLI / scripts:**

```bash
export KRYTON_URL=http://127.0.0.1:7088
export KRYTON_TOKEN=$(cat ~/.kryton/lab.token)
krytonctl doctor
```

### Create a Windows VM

**CLI:**

```bash
krytonctl create \
  --image windows-11-enterprise \
  --cpu 4 --memory 8192 --disk 80 \
  --dockur-username admin \
  --dockur-password 'Str0ng-Lab-Only!' \
  win11-lab-01
```

**UI:** Machines → **Create** → pick image → expand **Dockur options** → submit.

> **Passwords.** If you omit the password, Kryton generates a 20-character one and returns it **once** as `generatedPassword` in the create response. There is no default `admin` password. RDP and the web viewer listen on `127.0.0.1` unless you create the machine with `publicBind` (CLI: `--dockur-public-bind`); tunnel with `ssh -L` otherwise.

**API:**

```bash
curl -s -X POST "$KRYTON_URL/api/v1/machines" \
  -H "Authorization: Bearer $KRYTON_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{
    "project": "default",
    "name": "lab-win01",
    "image": "windows-11-enterprise",
    "compute": {"cpu": 4, "memoryMiB": 8192},
    "disk": {"sizeGiB": 80},
    "dockur": {"username": "admin", "password": "<choose-a-strong-password>", "audio": true}
  }'
```

![Windows on dockur: create to ready](assets/diagrams/windows-install.svg)

### While Windows installs

- **Expect 60-90 minutes the first time** on a nested-virtualisation or slow-disk host (about 3 minutes to download the ISO, then a long first boot and "Getting ready" phase). A fast bare-metal SSD host is much quicker. `krytonctl create` itself returns as soon as the container is up; the install continues in the background.
- Optional speedup: `docker pull dockurr/windows` before the first create, so the image pull is not part of it.
- `progressPercent` only moves forward. 10 = container created, 5-45 = ISO download, 50 extracting, 60 building the install image, 70 = Windows booting or running its unattended setup (this stays at 70 for most of the wait: the firmware and installer lines do not move it), 100 = RDP answers. `Windows is booting / running its unattended setup` is normal for an hour.
- Check readiness with `krytonctl ready <id> --wait --timeout 5400` or `GET /api/v1/machines/<id>/ready` (200 when container, RDP and, for `jobAgent`, the agent heartbeat are all up). Do not use `nc -z` on the RDP port: the container runtime accepts connections there long before Windows is up.
- Open **consoleUrl** in the dashboard (embedded noVNC) or browser  
- Watch `progressPercent` and `message` on the machine detail page  
- Use **Copy RDP** when RDP ports are published (`KRYTON_DOCKUR_RDP_BASE`, default 13389+)

### Day-2

```bash
krytonctl stop <uuid>
krytonctl start <uuid>
krytonctl delete <uuid>
```

`create`, `start`, `stop`, `restart`, `delete` and `bulk` wait up to 30 minutes and print `working…` on stderr; quick reads give up after 30 s. Change it with `--timeout 45m` (or seconds) or `KRYTON_TIMEOUT=45m`. If `krytonctl` does time out (exit 124) it says so: the server keeps going, so run `krytonctl get <uuid>` rather than retrying blindly. Repeating `stop`, `start` or `delete` while one is in flight joins it.

Full dockur option matrix: [DOCKUR.md](DOCKUR.md).

### Image catalog (14 images)

| Image ID | Windows variant |
|----------|-----------------|
| `windows-11-enterprise` | 11 Enterprise |
| `windows-11-pro` | 11 Pro |
| `windows-11-ltsc` | 11 LTSC |
| `windows-10-enterprise` | 10 Enterprise |
| `windows-10-pro` | 10 Pro |
| `windows-10-ltsc` | 10 LTSC |
| `windows-tiny11` | Tiny11 |
| `windows-tiny11-core` | Tiny11 Core |
| `windows-server-2025` | Server 2025 |
| `windows-server-2022` | Server 2022 |
| `windows-server-2019` | Server 2019 |
| `windows-server-2016` | Server 2016 |
| `windows-server-2012` | Server 2012 |
| `windows-tiny10` | Tiny10 |

---


### Unattended builds and tests (shared folder, jobs, readiness)

For CI-style work on a Windows guest, create the machine with the job agent:

```bash
krytonctl create --image windows-11-enterprise --cpu 4 --memory 8192 --disk 64 \
  --dockur-job-agent lab-ci-win           # implies --dockur-shared; prints generatedPassword once
krytonctl ready <id> --wait --timeout 3600   # exits 0 only when the container is up, RDP answers and the agent is alive
krytonctl shared-put <id> ./build.ps1 build.ps1
krytonctl job-run <id> --shell powershell --timeout 1800 --wait --file build.ps1
krytonctl job-logs <id> <job-id>             # then job-artifacts / job-artifact to download results
krytonctl restart <id>                       # graceful (ACPI) restart; waits until RDP answers again
```

Jobs run through the shared folder (`Z:` / the desktop **Shared** folder in the guest), so job state survives a `krytond` restart. Every file the guest writes is treated as untrusted. Details, limits and the HTTP API are in [DOCKUR.md](DOCKUR.md). The job agent has been tested against a simulated guest; run it once on a real lab VM before depending on it.

### Day-two operations

Metrics, the audit log, webhooks, scheduled power actions, TTLs, quotas and per-project key roles are described in [OBSERVABILITY.md](OBSERVABILITY.md) and [AUTH.md](AUTH.md). `/metrics` now needs a token when API auth is on (`KRYTON_METRICS_TOKEN` or any valid key).

## 2b. Linux operator (libvirt)

**Goal:** Linux cloud-image VMs (Ubuntu 22.04/24.04/26.04, Debian 12/13, Rocky 9/10, AlmaLinux 9/10, CentOS Stream 10 and Fedora 44) on one KVM host, without Docker or Kubernetes.

**Host needs:** KVM, libvirt (`virsh`), `qemu-img`, `genisoimage`, and a libvirt network with DHCP (default `default`).

### Deploy

```bash
./scripts/deploy-remote.sh <host> <user> --key --apikey --provider libvirt
```

This installs krytond as a systemd unit with `KRYTON_PROVIDER=libvirt` and API-key auth, and creates `/var/lib/kryton/machines` (setgid, owned by the QEMU group) and `/var/lib/kryton/images`. The token is in `/etc/kryton/lab.token`.

### Fetch an image

```bash
bin/kryton-image fetch --image ubuntu-24.04 --dir /var/lib/kryton/images --sha256 "$APPROVED_SHA256"
```

Kryton requires an approved digest taken from the distribution's signed checksum manifest; it never trusts a checksum fetched beside the image. Fetched images show as available in the UI's image picker.

### Create and connect

```bash
export KRYTON_TOKEN=$(sudo cat /etc/kryton/lab.token)
krytonctl create --image ubuntu-24.04 --cpu 2 --memory 2048 --disk 20 \
  --ssh-key ~/.ssh/id_ed25519.pub linux-dev
```

In the UI, pick a Linux template, paste your SSH public key, and create. Once running, the machine drawer shows the guest IP and a ready-to-copy `ssh` command. The libvirt provider has no browser console or snapshots yet; Linux guests on KubeVirt get both. Over the API, set `initialization.username` and `initialization.sshAuthorizedKeys` on create.

Guests are password-locked; access is by SSH key only. libvirt is an initial host backend, not GA. Full setup, image verification and host permissions: [LINUX-TEMPLATES.md](LINUX-TEMPLATES.md). Host test evidence: [LINUX-TEST-RESULTS.md](LINUX-TEST-RESULTS.md).

**Linux on KubeVirt:** publish a fetched image as a CDI `DataSource` with `kryton-image cdi`, then create the same way against the `kubevirt` provider.

---

## 3. Production operator (KubeVirt)

**Goal:** Windows VMs on Kubernetes with golden images, CDI, snapshots, and apikey auth.

### Prerequisites

1. Kubernetes + **KubeVirt** + **CDI**  
2. Snapshot-capable CSI (**Rook Ceph** or **Longhorn**) — see [STORAGE.md](STORAGE.md)  
3. Sysprepped **golden qcow2** — see [GOLDEN-IMAGES.md](GOLDEN-IMAGES.md)  
4. `kubectl`, `virtctl`, `qemu-img` on the operator host

### One-shot setup (recommended)

```bash
# Build golden + bootstrap CDI + install API + smoke VM
./scripts/setup-kubevirt-production.sh --build-golden

# Or with existing qcow2:
KRYTON_WINDOWS_IMAGE=./out/windows-11e-golden.qcow2 \
  ./scripts/setup-kubevirt-production.sh

# Remote from laptop:
make run-kubevirt-production-remote H=<host> U=<user> BUILD=1
```

### User Helm profile

```bash
./scripts/setup-kubevirt-production.sh \
  --user-helm \
  --image ./out/windows-11e-golden.qcow2
```

Or manually:

```bash
helm upgrade --install kryton ./deploy/helm/kryton \
  -n kryton --create-namespace \
  -f deploy/helm/kryton/values-customer.yaml
```

### Verify readiness

```bash
kubectl -n kryton-images get datasource windows-11-enterprise
krytonctl doctor   # zero "fail" checks
```

### Create a production VM

```bash
export KRYTON_URL=https://kryton.example.com
export KRYTON_TOKEN=<api-key>
krytonctl create --image windows-11-enterprise --cpu 4 --memory 8192 prod-win-01
```

Snapshots:

```bash
krytonctl snapshot <uuid>
krytonctl snapshots <uuid>
krytonctl restore <uuid> <snapshot-id>
```

Full details: [KUBEVIRT.md](KUBEVIRT.md) · [USER.md](USER.md) · [GA.md](GA.md).

---

## 4. Integrator (API + automation)

**Goal:** Call Kryton from a portal, pipeline, or another Zyvor product.

### Discovery

```bash
curl -s "$KRYTON_URL/api/v1" | jq .
curl -s "$KRYTON_URL/openapi.yaml" -o openapi.yaml
```

![Request path and auth modes](assets/diagrams/request-path.svg)

### Authentication

| Mode | When | How |
|------|------|-----|
| `disabled` | Local demo only | No header |
| `apikey` | Lab + production | `Authorization: Bearer <token>` |
| `proxy` | SSO behind nginx/Envoy | `X-Kryton-User`, `X-Kryton-Role`, `X-Kryton-Projects` |

**Get a key** — see **[AUTH.md](AUTH.md)**. Short version:

```bash
./scripts/ensure-api-keys.sh          # lab: writes ~/.kryton/lab.token + keys.json
export KRYTON_TOKEN=$(cat ~/.kryton/lab.token)

# Or manually / for Helm:
TOKEN=$(krytonctl generate-token)
krytonctl hash-token "$TOKEN"         # store hash in keys.json; keep TOKEN secret
```

Roles: `viewer` · `operator` · `admin` (scoped to projects).

### Core workflow

```text
GET  /api/v1/capabilities     # what this provider supports
GET  /api/v1/doctor           # preflight before create
POST /api/v1/machines         # create
GET  /api/v1/machines/{id}    # poll state, consoleUrl, IPs
POST /api/v1/machines/{id}/start|stop|snapshot
GET  /api/v1/events/stream    # SSE for automation
```

Machine IDs are **stable UUIDs** — store them in your database, not provider VM names.

### CloudEvents

History and webhooks use CloudEvents-compatible payloads. Configure `KRYTON_EVENT_WEBHOOK_SECRET` for HMAC signatures.

Full contract: [API.md](API.md).

---

## CLI reference

Environment: `KRYTON_URL` (default `http://localhost:8080`), `KRYTON_TOKEN`, `KRYTON_PROJECT` (default `default`).

| Command | Description |
|---------|-------------|
| `krytonctl list` | List machines in project |
| `krytonctl create [flags] NAME` | Create machine |
| `krytonctl get <id>` | Machine detail |
| `krytonctl start\|stop\|delete <id>` | Lifecycle |
| `krytonctl snapshot <id>` | Take snapshot |
| `krytonctl snapshots <id>` | List snapshots |
| `krytonctl restore <id> <snap-id>` | Restore snapshot |
| `krytonctl delete-snapshot <id> <snap-id>` | Delete snapshot |
| `krytonctl doctor` | Environment diagnostics |
| `krytonctl images` | Image catalog |
| `krytonctl capabilities` | Provider capabilities |
| `krytonctl events` | Recent events |
| `krytonctl storage` | Storage classes (kubevirt) |
| `krytonctl set-storage <class>` | Set default StorageClass |
| `krytonctl generate-token` | New random API token |
| `krytonctl hash-token <token>` | Hash for keys.json |

### Create flags (common)

| Flag | Default | Description |
|------|---------|-------------|
| `--image` | `windows-server-2025` | Catalog image ID |
| `--cpu` | 4 | vCPUs |
| `--memory` | 8192 | RAM MiB |
| `--disk` | 80 | Boot disk GiB |
| `--ttl` | 0 | Auto-delete after N minutes |
| `--dockur-*` | | Full dockur options (lab provider) |

---

## UI reference

| Page | Actions |
|------|---------|
| **Overview** | Project stats, health, quick links |
| **Machines** | Create, filter, start/stop, delete |
| **Machine detail** | Console (noVNC), Copy RDP, Dockur options summary, snapshots, events |
| **Images** | Catalog, golden image factory (when enabled) |
| **Activity** | Event timeline |
| **Settings** | Auth mode, storage class, Atlas URL, CORS |

**Light/dark** appearance toggles in the rail. Session token stored in browser for apikey mode.

---

## Troubleshooting

| Symptom | Check |
|---------|-------|
| Create fails immediately | `krytonctl doctor` — KVM, docker, kubeconfig |
| UI shows unauthorized | Set `KRYTON_TOKEN` or enable lab auto-auth |
| Console blank / iframe error | v1.1.0+ embeds noVNC; check CSP on reverse proxy |
| KubeVirt VM stuck provisioning | `kubectl get vm,vmi,dv` in target namespace; CDI DataSource ready? |
| Snapshots fail | StorageClass must support VolumeSnapshot — see [STORAGE.md](STORAGE.md) |
| Lab host hung | `./scripts/lab-recover.sh` then restart services |

---

## Suite context

| Product | Use with Kryton when… |
|---------|----------------------|
| [Veyron](https://zyvor.dev/veyron) | Fleet templates + GitOps CRDs at scale |
| [Zeus OS](https://zyvor.dev/zeus-os) | Visual day-2 operator workspace |
| [Axiom](https://zyvor.dev/axiom) | Private cloud console calling Kryton API |
| [Atlas](https://zyvor.dev/docs/atlas) | Storage control plane — optional Settings integration |
| [HyperCluster](https://zyvor.dev/hypercluster) | Bootstrap the target cluster first |

Marketing: [zyvor.dev/kryton](https://zyvor.dev/kryton) · [Blog index](https://zyvor.dev/blog/introducing-kryton)

---

## What Kryton does not do

- Ship Windows ISOs, keys, or activation  
- Replace Veyron template libraries or Zeus OS consoles  
- Expose raw KubeVirt YAML to callers — that stays inside the provider

Microsoft licensing remains **your responsibility**.
