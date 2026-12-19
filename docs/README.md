---
hero:
  eyebrow: README
  title: Kryton documentation
---

Start here, then drill into the guide that matches your role.

| I want to… | Read |
|------------|------|
| **Understand what Kryton is and pick a path** | [USER-GUIDE.md](USER-GUIDE.md) · [ARCHITECTURE.md](ARCHITECTURE.md) |
| **Get / rotate the API key and sign in** | [AUTH.md](AUTH.md) |
| **Try it locally in 5 minutes (demo)** | [USER-GUIDE.md § Evaluator](USER-GUIDE.md#1-evaluator-local-demo) · [README](https://github.com/zyvorai/zyvor-kryton#quickstart) |
| **Run Linux VMs (libvirt or KubeVirt)** | [USER-GUIDE.md § Linux operator](USER-GUIDE.md#2b-linux-operator-libvirt) · [LINUX-TEMPLATES.md](LINUX-TEMPLATES.md) · [LINUX-TEST-RESULTS.md](LINUX-TEST-RESULTS.md) |
| **Run Linux machines as AWS, GCP or Azure VMs** | [PROVIDERS-CLOUD.md](PROVIDERS-CLOUD.md) |
| **Run real Windows in a lab (dockur)** | [USER-GUIDE.md § Lab operator](USER-GUIDE.md#2-lab-operator-dockur) · [DOCKUR.md](DOCKUR.md) |
| **Deploy to a remote Linux host over SSH** | [DEPLOY-REMOTE.md](DEPLOY-REMOTE.md) |
| **Production Windows and Linux on Kubernetes (KubeVirt)** | [USER-GUIDE.md § Production](USER-GUIDE.md#3-production-operator-kubevirt) · [KUBEVIRT.md](KUBEVIRT.md) · [USER.md](USER.md) |
| **Build golden images + CDI bootstrap** | [GOLDEN-IMAGES.md](GOLDEN-IMAGES.md) |
| **Integrate portals / CI via HTTP** | [USER-GUIDE.md § Integrator](USER-GUIDE.md#4-integrator-api--automation) · [API.md](API.md) |
| **Let an AI agent manage machines (MCP)** | [MCP.md](MCP.md) · [AGENTS.md](AGENTS.md) · [llms.txt](llms.txt) |
| **Storage (Rook Ceph / Longhorn / snapshots)** | [STORAGE.md](STORAGE.md) |
| **Helm install + user values** | [DEPLOYMENT.md](DEPLOYMENT.md) |
| **Atlas storage integration** | [ATLAS.md](ATLAS.md) |
| **Go-live checklist** | [GA.md](GA.md) · [USER.md](USER.md) |
| **Report a security issue** | [SECURITY.md](https://github.com/zyvorai/zyvor-kryton/blob/main/SECURITY.md) |
| **Contribute code** | [CONTRIBUTING.md](https://github.com/zyvorai/zyvor-kryton/blob/main/CONTRIBUTING.md) |
| **See what changed between versions** | [CHANGELOG.md](https://github.com/zyvorai/zyvor-kryton/blob/main/CHANGELOG.md) · [RELEASE_NOTES.md](https://github.com/zyvorai/zyvor-kryton/blob/main/RELEASE_NOTES.md) |
| **Configure the Helm chart** | [deploy/helm/kryton/README.md](https://github.com/zyvorai/zyvor-kryton/blob/main/deploy/helm/kryton/README.md) |

## Product site

- [zyvor.dev/kryton](https://zyvor.dev/kryton) — product page  
- [zyvor.dev/docs/kryton](https://zyvor.dev/docs/kryton) — suite docs  
- [Blog: Introducing Kryton](https://zyvor.dev/blog/introducing-kryton)

## Scripts

| Script | Purpose |
|--------|---------|
| `scripts/deploy-remote.sh` | SSH/rsync install (demo unit) |
| `scripts/ensure-api-keys.sh` | Create `~/.kryton/lab.token` + hashed `keys.json` |
| `scripts/harden-lab-services.sh` | apikey + systemd for dockur/kubevirt lab |
| `scripts/lab-recover.sh` | Free hung ports before long jobs |
| `scripts/build-golden-image.sh` | dockur → Sysprep → golden qcow2 |
| `scripts/bootstrap-kubevirt-images.sh` | CDI DataSource bootstrap |
| `scripts/setup-kubevirt.sh` | Bootstrap + API + smoke VM |
| `scripts/setup-kubevirt-production.sh` | Full production chain |
| `scripts/add-license-headers.sh` | Apply Zyvor Production Licence headers (maintainers) |
