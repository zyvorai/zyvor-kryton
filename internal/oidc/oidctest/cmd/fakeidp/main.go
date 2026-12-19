// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Command fakeidp runs a throwaway OpenID Connect provider that signs in one
// made-up user without asking for a password. It exists so the console's
// "Sign in with SSO" flow can be tried and tested locally (see scripts/demo-login.sh
// and docs/SSO.md). It only listens on loopback and must never face a network.
package main

import (
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strings"

	"github.com/zyvorai/kryton/internal/oidc/oidctest"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8081", "listen address (loopback only)")
	clientID := flag.String("client-id", "kryton", "OIDC client id")
	secret := flag.String("client-secret", "", "OIDC client secret (empty = public client)")
	redirect := flag.String("redirect-uri", "http://127.0.0.1:8080/api/v1/auth/sso/callback", "registered redirect URI")
	groups := flag.String("groups", "kryton-admins", "comma-separated groups of the fake user")
	user := flag.String("user", "alice", "preferred_username of the fake user")
	inUserinfo := flag.Bool("groups-in-userinfo", false, "serve the groups claim from /userinfo instead of the ID token")
	endSession := flag.Bool("end-session", false, "advertise an end_session_endpoint (RP-initiated logout)")
	flag.Parse()

	host, _, err := net.SplitHostPort(*addr)
	if err != nil || (host != "127.0.0.1" && host != "localhost" && host != "::1") {
		fmt.Fprintln(os.Stderr, "fakeidp: -addr must be a loopback address")
		os.Exit(2)
	}
	idp := oidctest.NewAt(*addr, *clientID, *secret, *redirect)
	var g []any
	for _, x := range strings.Split(*groups, ",") {
		if x = strings.TrimSpace(x); x != "" {
			g = append(g, x)
		}
	}
	idp.With(map[string]any{"preferred_username": *user, "email": *user + "@example.test", "groups": g})
	idp.Set(func(p *oidctest.Provider) { p.GroupsInUserinfo, p.EndSession = *inUserinfo, *endSession })
	fmt.Printf("fake OIDC provider (NOT a real IdP) on %s, signing in %q with groups %v\n", idp.Issuer, *user, g)
	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt)
	<-c
	idp.Close()
}
