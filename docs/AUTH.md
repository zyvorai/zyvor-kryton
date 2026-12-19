---
hero:
  eyebrow: AUTH
  title: Authentication — how to get and use the API key
---

Kryton uses **bearer API keys** for lab and production (`KRYTON_AUTH_MODE=apikey`). The raw token is shown once (or stored in a local `lab.token` file); only a **SHA-256 digest** is kept in `keys.json`.

| Mode | When | Client sends |
|------|------|----------------|
| `disabled` | Local `make demo` only | Nothing (do not expose publicly) |
| `apikey` | Shared lab + production | `Authorization: Bearer <token>` |
| `proxy` | Behind SSO / reverse proxy | Trusted `X-Kryton-*` headers |

Browser single sign-on through an OIDC identity provider (for example the one Veyron uses) is available **in addition to** API keys when `KRYTON_AUTH_MODE=apikey`: see [SSO.md](SSO.md). It adds a **Sign in with SSO** button to the console; keys and `krytonctl` are unchanged.

---

## Lab: create the key (recommended)

On the Kryton host (after [DEPLOY-REMOTE.md](DEPLOY-REMOTE.md) or a checkout with `krytonctl` on `PATH`):

```bash
cd ~/.deployments/kryton   # or your clone
./scripts/ensure-api-keys.sh
```

This writes:

| File | Contents |
|------|----------|
| `~/.kryton/lab.token` | **Raw bearer token** — paste in the UI / use as `KRYTON_TOKEN` |
| `~/.kryton/keys.json` | Hashed key file Kryton loads (`sha256`, role, projects) |

Print the key:

```bash
cat ~/.kryton/lab.token
# or from your laptop:
ssh <user>@<host> 'cat ~/.kryton/lab.token'
```

Rotate (new token + new hash):

```bash
KRYTON_ROTATE_KEYS=true ./scripts/ensure-api-keys.sh
# then point KRYTON_API_KEYS_FILE at the new keys.json and restart krytond
```

### Harden dockur / kubevirt lab units

```bash
./scripts/ensure-api-keys.sh
KRYTON_LAB_PUBLIC_HOST=<public-ip> ./scripts/harden-lab-services.sh
```

That enables **apikey** auth and usually **`KRYTON_LAB_AUTO_AUTH=true`**, so the browser can connect without pasting. CLI still needs the token from `~/.kryton/lab.token`.

---

## Lab: use the key

### Browser (Apple Store chapter login)

1. Open `http://<host>:<port>/` (demo unit often `:8080` or `:18080`; dockur lab often `:7088`).
2. If auto-auth is **off**, the sign-in screen appears: paste the bearer token → **Sign in with API key**. If an administrator configured [SSO](SSO.md), **Sign in with SSO** is shown above the key field. **Where do I get a key?** links back to this page.
3. If auto-auth is **on**, the UI loads the token from `GET /api/v1/lab/bootstrap` (lab-only; requires `KRYTON_ALLOW_INSECURE=true`).
4. Settings → **Set session token** reopens the login gate to replace the token for this tab.
5. **Sign out** (top bar, or Settings → API access) clears this tab’s token and returns to the login chapters. With lab auto-auth, Sign out also skips auto-connect until you paste a key again (or clear `sessionStorage`).

Token storage: **sessionStorage for this browser tab only**.

### CLI

```bash
export KRYTON_URL=http://<host>:7088          # or :18080 / your port
export KRYTON_TOKEN=$(cat ~/.kryton/lab.token) # on the host
# from a laptop:
# export KRYTON_TOKEN=$(ssh <user>@<host> 'cat ~/.kryton/lab.token')

krytonctl doctor
krytonctl list
```

### curl

```bash
curl -sS -H "Authorization: Bearer $KRYTON_TOKEN" \
  "$KRYTON_URL/api/v1/me"
```

Public without a token: `GET /api/v1`, `/healthz`, `/readyz`, `/openapi.yaml`. `/metrics` is open only when auth is `disabled` or `KRYTON_METRICS_PUBLIC=true`; otherwise it needs the dedicated `KRYTON_METRICS_TOKEN` or any valid API key (see [OBSERVABILITY.md](OBSERVABILITY.md#who-may-scrape)).

---

## Manual key (no ensure script)

```bash
TOKEN=$(krytonctl generate-token)
HASH=$(krytonctl hash-token "$TOKEN")

sudo mkdir -p /etc/kryton
sudo tee /etc/kryton/keys.json >/dev/null <<EOF
{
  "keys": [
    {
      "name": "lab-admin",
      "sha256": "${HASH}",
      "role": "admin",
      "projects": ["*"]
    }
  ]
}
EOF
printf '%s\n' "$TOKEN" | sudo tee /etc/kryton/lab.token >/dev/null
sudo chmod 600 /etc/kryton/keys.json /etc/kryton/lab.token

# Point the unit at the file, then restart:
#   Environment=KRYTON_AUTH_MODE=apikey
#   Environment=KRYTON_API_KEYS_FILE=/etc/kryton/keys.json
sudo systemctl restart kryton   # or kryton-dockur / kryton-kubevirt
```

Read it later: `sudo cat /etc/kryton/lab.token`.

`keys.json` **must** be an object with a `"keys"` array (not a bare array).

---

## Production (Helm)

```bash
TOKEN=$(krytonctl generate-token)
HASH=$(krytonctl hash-token "$TOKEN")

cat > keys.json <<EOF
{
  "keys": [
    {
      "name": "ci-admin",
      "sha256": "${HASH}",
      "role": "admin",
      "projects": ["*"]
    }
  ]
}
EOF

# Save TOKEN in your secret manager — it is not stored in the cluster.
kubectl -n kryton create secret generic kryton-auth --from-file=keys.json
helm upgrade --install kryton ./deploy/helm/kryton \
  -n kryton --create-namespace \
  -f deploy/helm/kryton/values-customer.yaml
```

Use `export KRYTON_TOKEN=<saved raw token>` for `krytonctl` / CI. Chart details: [deploy/helm/kryton/README.md](https://github.com/zyvorai/kryton/blob/main/deploy/helm/kryton/README.md) · [DEPLOYMENT.md](DEPLOYMENT.md).

---

## Sign-in protection and audit

![Request path and auth modes](assets/diagrams/request-path.svg)

**Audit.** Sign-in is recorded in the [audit log](OBSERVABILITY.md#audit-log) next to mutating calls. Global admins read it with `GET /api/v1/audit` (filter `action=auth.login` and so on). Every record has the actor, result and source address, and never a key or token.

| Action | When |
|---|---|
| `auth.login` | A browser signed in with SSO (actor `sso:<user>`) |
| `auth.login.failed` | The SSO flow ended without a session; the detail holds the reason (`denied`, `state`, `exchange`, `token`, `no_access`, `unavailable`) |
| `auth.logout` | A user ended an SSO session |
| `auth.key.rejected` | A read presented a bearer key that matches nothing (failed writes are audited as the write itself) |
| `auth.key.lockout` | An address reached the failure limit below |

Successful API key calls are not logged one by one; mutating ones are audited under the key's name as before.

**Failed-key guard.** After `KRYTON_AUTH_MAX_FAILURES` (default `10`) different wrong keys from one address within `KRYTON_AUTH_FAILURE_WINDOW` (`5m`), that address gets `429 TOO_MANY_FAILED_ATTEMPTS` with `Retry-After` for `KRYTON_AUTH_LOCKOUT` (`5m`) on every request that carries a bearer key, even a valid one. The same wrong key sent again counts once, so a console holding a revoked key does not lock its user out. Requests without a bearer key (browser sessions) and other addresses are not affected. Set `KRYTON_AUTH_MAX_FAILURES=0` to turn the guard off. State is in memory, per replica, and restarts clear it.

The address is the TCP peer. Behind a reverse proxy or ingress that is the proxy itself, so one attacker would lock everyone out. If every request comes through a proxy you control, set `KRYTON_AUTH_CLIENT_IP_HEADER` to the header it fills in (for example `X-Forwarded-For`; the right-most entry is used). Never set it when clients can reach Kryton directly: they could choose their own address.

`KRYTON_LOGIN_NOTICE` (up to 1000 characters, plain text) is shown on the sign-in screen, for example an acceptable-use notice. The console shows who you are, your role, how you signed in and when an SSO session ends under the person icon in the top bar; `GET /api/v1/me` returns the same as `method` and `expiresAt`.

## Roles and projects

| Role | Typical use | Can |
|------|-------------|-----|
| `viewer` | Read-only | list/get machines, snapshots, events, schedules, quotas; mint console tickets |
| `operator` | Day-to-day work | everything a viewer can, plus create / start / stop / snapshot / delete machines, set TTL, manage schedules, read webhooks and delivery logs |
| `admin` | Project owner | everything an operator can, plus webhooks (create/change/delete/redeliver), quotas, and `GET /api/v1/audit` for the projects they administer |

Roles are a strict hierarchy: a higher role includes every lower one. Settings and storage changes also require `operator` or `admin` as the key's own `role`.

`projects` is a list of project names, or `["*"]` for all configured projects. Every endpoint checks the caller's role **for the project it touches**.

### Per-project roles (`grants`)

A key can hold a different role on different projects. `role` + `projects` set the baseline; `grants` adds or raises the role on individual projects (the highest matching role wins):

```json
{
  "keys": [
    { "name": "ci",      "sha256": "…", "role": "viewer", "projects": ["*"],
      "grants": { "lab": "operator", "staging": "admin" } },
    { "name": "lab-bot", "sha256": "…", "grants": { "lab": "operator" } },
    { "name": "legacy",  "sha256": "…", "role": "admin", "projects": ["*"] }
  ]
}
```

- `ci` can read everything, operate in `lab`, and administer `staging`.
- `lab-bot` has no baseline at all, only `lab`; it sees no other project (`GET /api/v1/projects` lists just `lab`).
- A key needs `projects` (with a `role`) and/or `grants`.

**Backward compatibility.** Existing `keys.json` files keep working unchanged. `role` is now optional; a key that lists `projects` but no `role` is treated as `admin`, which is what every key written before this feature effectively was. Keys that already say `role` keep exactly that role.

Generate an entry (token + hashed record) without touching the server:

```bash
krytonctl new-key --name ci --role viewer --project '*' --grant lab=operator --grant staging=admin
krytonctl new-key --name lab-bot --grant lab=operator
```

Append the printed object to the `keys` array and restart krytond. In `proxy` mode send the same idea as a header: `X-Kryton-Grants: lab=operator,staging=admin` (alongside, or instead of, `X-Kryton-Role` / `X-Kryton-Projects`).

`GET /api/v1/me` returns the resolved identity including `grants`. Everything a key does that changes state is recorded in the [audit log](OBSERVABILITY.md#audit-log) under the key's `name`, so give each key a name that identifies its owner.

---

## Browser consoles

Iframes, new tabs and websockets cannot send an `Authorization` header, so the
dashboard asks for a console ticket first:

```bash
curl -X POST -H "Authorization: Bearer $KRYTON_TOKEN" \
  "http://127.0.0.1:8080/api/v1/machines/$ID/console-ticket?project=default"
```

Any key with `viewer` access to the machine's project can mint one. A ticket:

- lasts 10 minutes, and the dashboard renews it every 8;
- is accepted as `?console_ticket=` or as the HttpOnly, `SameSite=Strict`
  `kryton_console` cookie that the mint call sets (scoped to
  `/api/v1/machines/{id}/`, `Secure` over TLS);
- only allows `GET`/`HEAD` on that one machine's `/console`, `/console/...`
  and `/vnc` paths, never other API calls;
- is signed with a per-process key, so restarting krytond invalidates every
  ticket.

The console proxy strips the ticket, `Authorization` and `Cookie` before
forwarding to the backend.

## Troubleshooting

| Symptom | Fix |
|---------|-----|
| Login page asks for a token | Auth is `apikey` and auto-auth is off — `cat ~/.kryton/lab.token` (or `/etc/kryton/lab.token`) and paste |
| `401` from API/CLI | Export `KRYTON_TOKEN` with the **raw** token, not the hash |
| `parse api keys file: cannot unmarshal array` | Use `{"keys":[…]}` wrapper, not a top-level JSON array |
| Auto-auth does nothing | Need `KRYTON_LAB_AUTO_AUTH=true`, `KRYTON_ALLOW_INSECURE=true`, `KRYTON_AUTH_MODE=apikey`, and `KRYTON_LAB_TOKEN_FILE` pointing at `lab.token` |
| Console iframe shows `401` | The ticket expired or krytond restarted; reopen the console to mint a new one |
| Lost the raw token | Rotate with `KRYTON_ROTATE_KEYS=true ./scripts/ensure-api-keys.sh` (old token stops working after restart) |

---

## Related

- [USER-GUIDE.md](USER-GUIDE.md) — role-based walkthroughs  
- [DEPLOY-REMOTE.md](DEPLOY-REMOTE.md) — SSH lab install  
- [API.md](API.md) — REST contract  
- [DOCKUR.md](DOCKUR.md) — dockur lab + auto-auth  
- [DEPLOYMENT.md](DEPLOYMENT.md) — production Helm  
