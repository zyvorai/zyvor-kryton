# Sign-in and session management: gaps

A short survey of what a customer administrator expects around sign-in, compared with what Kryton did after single sign-on (PR #57). "Built" means this change; the rest is the next-up list. Effort: S is a day or less, M a few days, L needs a design decision first.

| # | Gap | Value | Effort | Status |
|---|---|---|---|---|
| 1 | Sign-in audit events (success, failure, logout; actor, source address) | High: nothing recorded a browser sign-in or a failed key on a GET | S | Built |
| 2 | Brute-force protection on failed API keys | High: unlimited guessing from one address | S | Built |
| 3 | Account menu: who am I, role, method, session end, sign out | High: the nav had only a sign-out icon | S | Built |
| 4 | SSO-only mode (hide the key field) and a sign-in notice | Medium: policy and legal text | S | Built |
| 5 | RP-initiated logout (`end_session_endpoint`) | Medium: sign-out left the IdP session, so "Sign in" signed straight back in | S | Built (opt-in) |
| 6 | Groups from `userinfo` when the ID token lacks them | Medium: some IdPs keep groups out of the token, so users got `no_access` | S | Built |
| 7 | API key management in the console (list, create with role, project, expiry, rotate, revoke; show-once secret) | High | L | Next. Keys are a read-only file or Kubernetes Secret loaded at start (`keys.json` has no expiry or id). A console needs a writable store, expiry in the record, hot reload and an ownership answer for Helm users |
| 8 | "Sign out everywhere" and a session list | Medium | L | Next. Sessions are sealed cookies with no server state, so they cannot be listed or revoked. Needs a small revocation store (per-user epoch) shared by replicas |
| 9 | Idle timeout and absolute session limit settings | Medium | M | Next. Only a fixed lifetime (`KRYTON_OIDC_SESSION_TTL`) exists; idle needs a sliding cookie refresh |
| 10 | First-run bootstrap of the first admin key | Medium | M | Next. `krytonctl generate-token` plus the ensure script cover labs; Helm users create the Secret by hand |
| 11 | Clearer 401/403 in the console (which role is needed, who to ask) | Medium | S | Next. 401 already returns to sign-in with a message; 403 shows a generic error |
| 12 | Remember last sign-in method, theme toggle on the sign-in screen | Low | S | Next |
| 13 | Failed-attempt state shared between replicas | Low | M | Next. The guard is per replica, in memory |

## What was built

- **Audit.** `auth.login`, `auth.login.failed` (reason code in the detail), `auth.logout`, `auth.key.rejected` and `auth.key.lockout`, with actor and source address. Failed writes are already audited by the existing middleware, so the new rejected-key record is only added for reads.
- **Guard.** Counts different wrong keys per client address, so the console re-sending one stale key does not lock anyone out. A locked address gets `429` for any request that carries a bearer key. Sessions and other addresses are unaffected. Behind an ingress every client shares one address unless `KRYTON_AUTH_CLIENT_IP_HEADER` is set to a header the proxy controls.
- **Account menu**, SSO-only mode and sign-in notice, provider sign-out and the userinfo fallback as described in [SSO.md](SSO.md) and [AUTH.md](AUTH.md#sign-in-protection-and-audit).

## Decisions for the maintainers

- The guard is on by default (10 different wrong keys in 5 minutes, 5 minute lockout). Set `KRYTON_AUTH_MAX_FAILURES=0` to turn it off.
- Provider sign-out is opt-in because the console root must be registered as a post-logout redirect URI at the IdP.
- Console key management (7) is not started: it changes how keys are stored and deployed.
