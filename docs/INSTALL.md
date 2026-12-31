---
hero:
  eyebrow: INSTALL
  title: Install and run
---

# Install and run

Building Kryton and running it on each backend.

[Back to the README](https://github.com/zyvorai/zyvor-kryton#readme)

## Install Go

Kryton needs **Go 1.27.1 or newer**. Ubuntu 24.04's `golang-go` package is far older, so use the official tarball (any 1.27.x at or above 1.27.1; pick the current one from <https://go.dev/dl/>):

```bash
GOVER=1.27.5
curl -fsSLO "https://go.dev/dl/go${GOVER}.linux-amd64.tar.gz"
sudo rm -rf /usr/local/go && sudo tar -C /usr/local -xzf "go${GOVER}.linux-amd64.tar.gz"
echo 'export PATH=$PATH:/usr/local/go/bin' >> ~/.profile && . ~/.profile
go version            # go version go1.27.5 linux/amd64
```

Use `linux-arm64` on ARM hosts (the dockur provider itself needs x86_64). The v0.1.0 release has no binary downloads, so build from source.

Build and install:

```bash
make build
sudo install -m755 bin/krytond bin/krytonctl /usr/local/bin/
```

Container: `docker build -t kryton:dev .` with `KRYTON_PROVIDER=demo`, `KRYTON_AUTH_MODE=disabled`, `KRYTON_ALLOW_INSECURE=true`.

| Target | What it does |
|--------|----------------|
| `make check` | fmt · test · vet · build · web-check (console typecheck + tests, when `web/node_modules` is installed) |
| `make deploy-remote H=… U=…` | SSH deploy — [DEPLOY-REMOTE.md](DEPLOY-REMOTE.md) |
| `make setup-kubevirt-production BUILD=1` | Golden + CDI + API + VM |

## KubeVirt Windows VMs

```bash
VERSION=11e ./scripts/build-golden-image.sh
export KRYTON_WINDOWS_IMAGE=./out/windows-11e-golden.qcow2
./scripts/setup-kubevirt.sh
```

See **[docs/KUBEVIRT.md](KUBEVIRT.md)** and **[docs/GOLDEN-IMAGES.md](GOLDEN-IMAGES.md)**.

## Linux VMs (libvirt and KubeVirt)

Eleven amd64 cloud-image templates: **Ubuntu 22.04 / 24.04 / 26.04, Debian 12 / 13, Rocky 9 / 10, AlmaLinux 9 / 10, CentOS Stream 10, Fedora 44**. Guests get cloud-init with your SSH keys and user; the UI shows the guest IP and a ready-to-copy `ssh` command (browser console on KubeVirt; not yet on libvirt). `kryton-image` fetches images against an approved SHA-256 and exports them to libvirt or CDI.

```bash
# Native libvirt host: deploy, fetch an image, create a VM
./scripts/deploy-remote.sh <host> <user> --key --apikey --provider libvirt
bin/kryton-image fetch --image ubuntu-24.04 --dir /var/lib/kryton/images --sha256 "$APPROVED_SHA256"
krytonctl create --image ubuntu-24.04 --cpu 2 --memory 2048 --disk 20 --ssh-key ~/.ssh/id_ed25519.pub linux-dev
```

On KubeVirt, publish the image as a CDI `DataSource` (`kryton-image cdi`) and create the same way. Setup, image verification and host requirements: **[docs/LINUX-TEMPLATES.md](LINUX-TEMPLATES.md)**; host test evidence: [docs/LINUX-TEST-RESULTS.md](LINUX-TEST-RESULTS.md). libvirt is an initial host backend, not GA.

## Remote deploy

```bash
make deploy-remote H=<host> U=<user> ARGS='--quick --key'
make deploy-remote H=<host> U=<user> ARGS='--quick --key --apikey --provider libvirt'   # Linux on libvirt
```

## Dockur lab provider

```bash
export KRYTON_PROVIDER=dockur
export KRYTON_DOCKUR_PUBLIC_HOST=<your-host-ip>
krytonctl create --image windows-11-enterprise --cpu 4 --memory 8192 lab-win01
```

See **[docs/DOCKUR.md](DOCKUR.md)**.

## Helm (KubeVirt)

Production: KubeVirt + CDI, administrator `DataSource` objects, API-key auth. The chart's default image, `ghcr.io/zyvorai/kryton`, is a private package: request access at sales@zyvor.dev, or build your own (`make image`), push it and set `image.repository` and `image.tag`. See **[docs/DEPLOYMENT.md](DEPLOYMENT.md)** and [the chart README](https://github.com/zyvorai/zyvor-kryton/blob/main/deploy/helm/kryton/README.md).

**Authentication:** `./scripts/ensure-api-keys.sh` → `~/.kryton/lab.token`. Full guide: **[docs/AUTH.md](AUTH.md)**.

## Gateway API (optional, Setura)

As an alternative to the Ingress, the chart can expose the service through a Gateway API
`Gateway` and `HTTPRoute` served by [Setura](https://github.com/zyvorai/zyvor-setura-gateway).
Install the controller once per cluster, then switch the chart over:

```sh
setura gateway install --image ghcr.io/zyvorai/zyvor-setura-gateway:0.10.0 --namespace setura-system | kubectl apply -f -
# --reuse-values keeps what you set at install (image, auth, storage); without it they revert to chart defaults.
helm upgrade --install RELEASE CHART_PATH --reuse-values --set gateway.enabled=true --set ingress.enabled=false
```

Hosts and paths come from the `ingress` values. Set `gateway.tls.enabled=true` and
`gateway.tls.secretName` to add an HTTPS listener. `gateway.enabled` defaults to `false`.

## API

Discovery at `GET /api/v1`; machines at `GET/POST /api/v1/machines`; lifecycle, snapshots, events stream. OpenAPI: [`openapi.yaml`](https://github.com/zyvorai/zyvor-kryton/blob/main/openapi.yaml) and `/openapi.yaml`. Contract: **[docs/API.md](API.md)**. For AI agents: **[docs/MCP.md](MCP.md)** (`krytonctl mcp serve`) and **[docs/AGENTS.md](AGENTS.md)**.

## Development

```bash
make check && make test && make race && make vet
```

CI runs license headers, golangci-lint, govulncheck, gosec, tests, multi-arch container image build. **[CONTRIBUTING.md](https://github.com/zyvorai/zyvor-kryton/blob/main/CONTRIBUTING.md)**.
