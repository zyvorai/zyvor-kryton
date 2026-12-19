---
hero:
  eyebrow: SSO
  title: Single sign-on (OIDC)
---

Kryton can sign people in to the web console through an OpenID Connect identity provider (IdP), for example the one Veyron uses (Keycloak, Okta, Auth0, Azure AD or any OIDC-compliant provider). **API keys keep working exactly as before**: SSO is an extra way in for browsers, never a replacement, and it cannot be turned on unless `KRYTON_AUTH_MODE=apikey`.

!!! warning "Status"
    The flow is covered by unit tests, an in-process fake IdP and a manual end-to-end run against a fake provider (see [Try it locally](#try-it-locally-without-an-idp)). It has **not** been run against Veyron's live IdP or a real Keycloak yet. Do that in a lab before relying on it.

## How it works

![SSO sequence between the browser, Kryton and the identity provider](assets/diagrams/sso-sequence.svg)

1. The sign-in screen asks `GET /api/v1/auth/sso/session`. If SSO is configured it shows **Sign in with `<provider name>`**.
2. The button opens `GET /api/v1/auth/sso/login`. Kryton reads the IdP's discovery document (`{issuer}/.well-known/openid-configuration`), creates a random `state`, `nonce` and PKCE verifier (S256), stores them in a short-lived encrypted cookie and redirects to the IdP.
3. The IdP sends the browser back to `GET /api/v1/auth/sso/callback`. Kryton checks `state` against the cookie (one use, 10 minutes), exchanges the code on the server side (the client secret never reaches the browser), verifies the ID token (RS256 or ES256 signature from the IdP's JWKS, `iss`, `aud`, `exp`, `nonce`) and maps the user's groups to a Kryton role.
4. Kryton sets a session cookie and redirects to the console. The cookie is encrypted (AES-256-GCM), `HttpOnly`, `SameSite=Lax`, and `Secure` when the redirect URL is `https` (then also named `__Host-kryton_session`). It lasts `KRYTON_OIDC_SESSION_TTL` (default 8 hours); there is no refresh, so users sign in again after that.
5. API calls authenticated by the cookie must send the `X-Kryton-CSRF` header (the console does; the token comes from the session endpoint) on every request other than `GET`, `HEAD` and `OPTIONS`. A request with an `Authorization` header is always judged on the header alone, so scripts and CI using API keys are unaffected, and a wrong key is never rescued by a cookie.

Sign out clears the cookie (`POST /api/v1/auth/sso/logout`). It does not end the session at the IdP, so signing in again may not ask for a password.

!!! note "No server-side session store"
    The session is a signed-and-encrypted cookie, so Kryton cannot revoke one early. Keep `KRYTON_OIDC_SESSION_TTL` short, and rotate `KRYTON_OIDC_SESSION_KEY` to end every session at once. Roles are fixed at sign-in; a group change takes effect at the next sign-in.

Kryton uses the Go standard library only for this (no new dependency): discovery, PKCE, the token exchange and JWT verification are implemented in `internal/oidc`. Not supported: encrypted ID tokens, algorithms other than RS256 and ES256 (P-256), userinfo lookups (put the groups claim in the **ID token**), refresh tokens, front- or back-channel logout, a custom CA bundle for the IdP (use a certificate the system trusts).

## Settings

| Variable | Default | Notes |
|---|---|---|
| `KRYTON_OIDC_ISSUER` | *(off)* | Issuer URL, for Keycloak `https://<host>/realms/<realm>`. Setting it turns SSO on. Must be `https` (loopback and `KRYTON_ALLOW_INSECURE=true` excepted) |
| `KRYTON_OIDC_CLIENT_ID` | *(required)* | Client registered at the IdP |
| `KRYTON_OIDC_CLIENT_SECRET` or `KRYTON_OIDC_CLIENT_SECRET_FILE` | *(none)* | Secret of a confidential client. Leave unset for a public client. Under Helm it comes from a Secret reference only |
| `KRYTON_OIDC_REDIRECT_URL` | *(required)* | Absolute URL, must end in `/api/v1/auth/sso/callback`, registered exactly at the IdP. Its scheme decides the `Secure` cookie flag |
| `KRYTON_OIDC_SCOPES` | `openid profile email` | Must include `openid`. Space or comma separated |
| `KRYTON_OIDC_GROUPS_CLAIM` | `groups` | Claim holding group names (array of strings, or one string). Read from the ID token; if it is absent there and role rules exist, Kryton asks the IdP's `userinfo` endpoint (same `sub` only) |
| `KRYTON_OIDC_ROLE_MAP` | *(none)* | JSON array, see below |
| `KRYTON_OIDC_DEFAULT_ROLE` | `viewer` | Role for a user no map entry matches |
| `KRYTON_OIDC_DEFAULT_PROJECTS` | *(none)* | Projects the default role applies to. **With none, an unmatched user is refused** (least privilege) |
| `KRYTON_OIDC_PROVIDER_NAME` | `SSO` | Button label: "Sign in with Veyron" |
| `KRYTON_OIDC_SESSION_KEY` or `KRYTON_OIDC_SESSION_KEY_FILE` | random per start | At least 32 bytes. Without it sessions end at every restart and cannot be shared between replicas; krytond logs a warning |
| `KRYTON_OIDC_SESSION_TTL` | `8h` | Session lifetime |
| `KRYTON_OIDC_SSO_ONLY` | `false` | Hide the API key field on the sign-in screen. Presentation only: API keys still work for CI, and "Use an API key instead" (or `/?method=key`) brings the field back for break-glass use |
| `KRYTON_OIDC_IDP_LOGOUT` | `false` | Sign-out also ends the session at the IdP (RP-initiated logout). Needs `end_session_endpoint` in discovery. Kryton sends `client_id`, `post_logout_redirect_uri=<console origin>/` and, so the IdP can end the session without asking "Sign out?" first, `id_token_hint` (the ID token from sign-in, kept only in the encrypted session cookie, never logged or shown). If that token is too large for the cookie (it would pass about 3.6 KB sealed, for example with hundreds of groups), none is kept and sign-out sends `logout_hint` (the signed-in user) instead; the provider (Haven, for one) may then show its own "Sign out?" confirmation page, which is the only cost. A Haven ES256 ID token is about 750 bytes, so the cookie is well under the limit. Register the post-logout URL at the IdP. Without it the IdP session stays and the next "Sign in" may sign straight back in |
| `KRYTON_LOGIN_NOTICE` | *(none)* | Plain text shown on the sign-in screen (see [AUTH.md](AUTH.md#sign-in-protection-and-audit)) |

Startup fails (exit code 2) if the settings are inconsistent: SSO with `KRYTON_AUTH_MODE` other than `apikey`, a role map that names a project missing from `KRYTON_PROJECTS`, a bad role, an `http` issuer, or a configuration that would let nobody in. An unreachable IdP does not stop krytond; discovery is retried at the next sign-in and the error is logged.

### Mapping groups to roles and projects

`KRYTON_OIDC_ROLE_MAP` is a JSON array. Each entry gives members of one group a role (`viewer`, `operator`, `admin`) on a list of projects; `"*"` means every project. Group names match exactly, case-sensitive.

```json
[
  {"group": "kryton-admins", "role": "admin",    "projects": ["*"]},
  {"group": "team-a",        "role": "operator", "projects": ["team-a"]},
  {"group": "auditors",      "role": "viewer",   "projects": ["team-a", "team-b"]}
]
```

A user in several groups gets the highest role per project. A user in no listed group gets `KRYTON_OIDC_DEFAULT_ROLE` on `KRYTON_OIDC_DEFAULT_PROJECTS`, or is refused with "no Kryton access is assigned". Roles mean the same as for API keys (see [AUTH.md](AUTH.md)). Audit entries name SSO users as `sso:<preferred_username>` (falling back to `email`, then `sub`).

## Worked example: Keycloak (Veyron's IdP)

Veyron documents Keycloak as its IdP ([Veyron SSO](https://github.com/zyvorai/veyron/blob/main/docs/sso.md)). Use the **same realm** so people have one identity, but give Kryton its **own client**.

1. In the realm (for example `veyron`) create a client `kryton`: client authentication **on**, standard flow **on**, direct access grants off.
2. Valid redirect URI: `https://kryton.example.com/api/v1/auth/sso/callback` (exact). Web origin: `https://kryton.example.com`.
3. Copy the secret from the client's **Credentials** tab into a Kubernetes Secret (never into values files or the command line).
4. On the client's dedicated scope add a **Group Membership** mapper: token claim name `groups`, **Full group path off**, **Add to ID token on**. (Kryton reads groups from the ID token, so a mapper that only feeds the access token or userinfo is not enough.)
5. Create groups `kryton-admins` and `team-a`, and add users.

Helm (`deploy/helm/kryton`):

```bash
kubectl -n kryton create secret generic kryton-oidc \
  --from-literal=clientSecret='<paste from Keycloak>' \
  --from-literal=sessionKey="$(openssl rand -base64 48)"
```

```yaml
# values overlay
auth:
  mode: apikey
  existingSecret: kryton-auth      # API keys keep working
oidc:
  enabled: true
  issuer: https://keycloak.example.com/realms/veyron
  clientId: kryton
  redirectURL: https://kryton.example.com/api/v1/auth/sso/callback
  providerName: Veyron
  roleMap:
    - {group: kryton-admins, role: admin,    projects: ["*"]}
    - {group: team-a,        role: operator, projects: [team-a]}
  existingSecret: kryton-oidc
```

Without Helm, set the same values as `KRYTON_OIDC_*` environment variables (secrets through `_FILE` variables pointing at mounted files).

Behind a TLS-terminating proxy or ingress, `redirectURL` is the public `https` URL; Kryton itself needs no extra header handling because it never infers the scheme from the request.

## Try it locally without an IdP

`make demo` runs with authentication **disabled**, so it skips the sign-in screen. To see the screen:

```bash
make demo-login   # http://127.0.0.1:8080/ , prints a throwaway API key
make demo-sso     # same plus a fake OIDC provider and a "Sign in with Veyron" button
```

`make demo-sso` starts `internal/oidc/oidctest/cmd/fakeidp`, a stand-in IdP that signs in one made-up user (`alice`, admin) without a password. It listens on loopback only and is for testing; never point a real deployment at it. `PORT` and `IDP_PORT` change the ports. Try the options with `DEMO_SSO_ONLY=1` (hide the key field), `DEMO_IDP_LOGOUT=1` (provider sign-out), `DEMO_USERINFO_GROUPS=1` (groups served from `userinfo`) and `DEMO_NOTICE="text"` (sign-in notice).

## Troubleshooting

The browser returns to the sign-in screen with a message; the log has the detail (`kubectl logs`, look for `sso callback:` and `sso login:`).

| Message on the sign-in screen | Likely cause |
|---|---|
| "…not reachable right now" (`unavailable`) | Kryton cannot fetch the discovery document or JWKS: wrong `KRYTON_OIDC_ISSUER`, DNS, firewall or egress policy, or an IdP certificate the pod does not trust. The log shows the URL and error. The issuer must match the document's `issuer` exactly (a trailing slash is tolerated) |
| "…could not verify your sign-in" (`exchange`) | The token endpoint refused the code: wrong or missing client secret, redirect URL not registered exactly, clock skew on the code, or the code was used twice. Log: `code exchange failed … HTTP 400 (invalid_client / invalid_grant)` |
| "…could not verify your sign-in" (`token`) | The ID token failed a check: audience is not the client id (add an audience mapper), `iss` differs from the issuer, signed with an unsupported algorithm (RS256 and ES256 only), expired, or wrong nonce. Log: `ID token rejected: <reason>` |
| "You signed in, but no Kryton access is assigned" (`no_access`) | No role-map entry matches the user's groups and there are no default projects. Check the `groups` claim really is in the **ID token** (the IdP's client-scope evaluate/preview tool shows it; do not paste real tokens into websites), the claim name matches `KRYTON_OIDC_GROUPS_CLAIM`, and group names match case-sensitively and without a leading `/` (turn "Full group path" off) |
| "That sign-in attempt expired or was interrupted" (`state`) | The 10-minute login cookie is missing or does not match: the user took too long, opened the link in another browser, blocked cookies, or the redirect URL's host differs from the one used to start (`localhost` vs `127.0.0.1`). With `https` the cookie is `Secure`, so the console must be reached over `https` |
| "Sign-in was cancelled or refused" (`denied`) | The user or the IdP declined (`error=access_denied`) |
| Sign-in loops back to the screen without a message | The browser dropped the session cookie: an `http://` console with an `https://` redirect URL, a proxy that strips `Set-Cookie`, or a cookie larger than 4 KB (very many project grants) |
| krytond exits with "KRYTON_OIDC_* requires KRYTON_AUTH_MODE=apikey" | SSO needs API-key mode; it never replaces authentication |
| Sessions end at every restart | `KRYTON_OIDC_SESSION_KEY` is unset (see the startup warning) |

To see which groups the IdP sends, use the IdP's own token preview for the `kryton` client; Kryton never logs tokens, codes or secrets.

## Security notes

- Authorization-code flow with PKCE (S256), random `state` and `nonce` per attempt, one-use login cookie, exact redirect URL, `return` limited to same-origin paths.
- ID token signature, issuer, audience (and `azp` for several audiences), expiry, `iat`/`nbf` and nonce are checked; `alg: none` and HMAC tokens are rejected; RSA keys under 2048 bits are ignored; unknown key IDs trigger at most one JWKS refetch per minute.
- Cookies are encrypted and authenticated with keys derived from `KRYTON_OIDC_SESSION_KEY`, with a different key per purpose, so a login cookie can never act as a session.
- Writes made with the cookie need the CSRF token, and requests the browser marks `Sec-Fetch-Site: cross-site` are refused.
- The client secret and session key are read from the environment or a file and are never logged or returned by any endpoint.
- Sessions are sealed cookies with no server-side list, so an administrator cannot end one early: signing out clears the browser's cookie only, and a copied cookie stays valid until it expires (`KRYTON_OIDC_SESSION_TTL`). Keep the TTL short; changing `KRYTON_OIDC_SESSION_KEY` ends every session at once.
- Sign-in, failed sign-in and sign-out are audited with the source address; see [AUTH.md](AUTH.md#sign-in-protection-and-audit).
