#!/usr/bin/env bash
# Copyright 2026 Zyvor AI Labs · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0
# Run krytond (demo provider) with API-key authentication so the console shows its sign-in
# screen, using a throwaway key. With "sso" it also starts a fake OIDC provider on loopback and
# turns on "Sign in with SSO" (the fake user is admin on every project).
#   make demo-login        # API key only
#   make demo-sso          # API key + fake SSO
# PORT (default 8080) and IDP_PORT (default 8081) pick the loopback ports.
# In sso mode, DEMO_SSO_ONLY=1 hides the key field, DEMO_IDP_LOGOUT=1 turns on provider sign-out,
# DEMO_USERINFO_GROUPS=1 serves the groups from /userinfo, and DEMO_NOTICE="text" shows a notice.
set -euo pipefail
cd "$(dirname "$0")/.."

mode="${1:-}"
port="${PORT:-8080}"
idp_port="${IDP_PORT:-8081}"
dir="$(mktemp -d)"
trap 'kill $(jobs -p) 2>/dev/null || true; rm -rf "$dir"' EXIT INT TERM

go build -o "$dir/krytond" ./cmd/krytond
go build -o "$dir/krytonctl" ./cmd/krytonctl
token="$("$dir/krytonctl" generate-token)"
printf '{"keys":[{"name":"demo","sha256":"%s","role":"admin","projects":["*"]}]}' "$("$dir/krytonctl" hash-token "$token")" >"$dir/keys.json"

[ -n "${DEMO_NOTICE:-}" ] && export KRYTON_LOGIN_NOTICE="$DEMO_NOTICE"
export HOME="$dir" KRYTON_PROVIDER=demo KRYTON_AUTH_MODE=apikey KRYTON_API_KEYS_FILE="$dir/keys.json" KRYTON_ADDR="127.0.0.1:${port}"
if [ "$mode" = "sso" ]; then
  go build -o "$dir/fakeidp" ./internal/oidc/oidctest/cmd/fakeidp
  secret="demo-secret-$RANDOM$RANDOM"
  redirect="http://127.0.0.1:${port}/api/v1/auth/sso/callback"
  idp_flags=()
  [ -n "${DEMO_USERINFO_GROUPS:-}" ] && idp_flags+=(-groups-in-userinfo)
  [ -n "${DEMO_IDP_LOGOUT:-}" ] && idp_flags+=(-end-session)
  "$dir/fakeidp" -addr "127.0.0.1:${idp_port}" -client-secret "$secret" -redirect-uri "$redirect" ${idp_flags[@]+"${idp_flags[@]}"} &
  sleep 1
  export KRYTON_OIDC_ISSUER="http://127.0.0.1:${idp_port}" KRYTON_OIDC_CLIENT_ID=kryton KRYTON_OIDC_CLIENT_SECRET="$secret" \
    KRYTON_OIDC_REDIRECT_URL="$redirect" KRYTON_OIDC_PROVIDER_NAME=Veyron \
    KRYTON_OIDC_SSO_ONLY="${DEMO_SSO_ONLY:+true}" KRYTON_OIDC_IDP_LOGOUT="${DEMO_IDP_LOGOUT:+true}" \
    KRYTON_OIDC_ROLE_MAP='[{"group":"kryton-admins","role":"admin","projects":["*"]}]'
fi

echo
echo "Kryton sign-in screen: http://127.0.0.1:${port}/"
echo "Throwaway API key:     ${token}"
[ "$mode" = "sso" ] && echo "SSO:                   the button signs in the fake user 'alice' (admin)"
echo "Stop with Ctrl-C."
echo
"$dir/krytond"
