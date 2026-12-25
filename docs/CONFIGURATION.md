---
hero:
  eyebrow: CONFIGURATION
  title: Configuration
---

# Configuration

Environment variables read by `krytond`.

[Back to the README](https://github.com/zyvorai/zyvor-kryton#readme)

Configuration highlights (defaults from [`internal/config/config.go`](https://github.com/zyvorai/zyvor-kryton/blob/main/internal/config/config.go); the complete list is there):

| Variable | Default | Purpose |
|---|---|---|
| `KRYTON_PROVIDER` | `demo` | `demo`, `dockur`, `libvirt`, `kubevirt`, or a public cloud: `aws`, `gcp`, `azure` (also `cloud:<driver>`; needs `KRYTON_CLOUD_CONFIG_FILE`, see [docs/PROVIDERS-CLOUD.md](PROVIDERS-CLOUD.md)) |
| `KRYTON_AUTH_MODE` | `disabled` | `disabled` or `apikey` (see [docs/AUTH.md](AUTH.md)) |
| `KRYTON_OIDC_ISSUER` (+ `_CLIENT_ID`, `_REDIRECT_URL`, `_ROLE_MAP`, …) | *(off)* | Browser single sign-on next to API keys (needs `apikey` mode); see [docs/SSO.md](SSO.md) |
| `KRYTON_ADDR` | `:8080` | Listen address |
| `KRYTON_PROJECTS` / `KRYTON_DEFAULT_PROJECT` | `default` | Projects (namespaces on KubeVirt) |
| `KRYTON_KUBECONFIG` / `KRYTON_KUBERNETES_ENDPOINT` | *(none)* | Kubernetes credentials for `kubevirt` |
| `KRYTON_STORAGE_CLASS` | *(none)* | Storage class for machine disks |
| `KRYTON_CORS_ORIGINS` | *(none)* | Allowed browser origins |
| `KRYTON_RATE_LIMIT_RPS` / `KRYTON_RATE_LIMIT_BURST` | `0` (off) | Per-caller rate limit |
| `KRYTON_SHUTDOWN_TIMEOUT` | `15s` | Graceful shutdown wait |
