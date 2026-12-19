// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/zyvorai/kryton/internal/mcp"
)

// version is stamped by the release build (-ldflags "-X main.version=...").
var version = "dev"

const mcpUsage = `krytonctl mcp serve [flags]

Model Context Protocol server so an AI agent can manage Kryton machines.
Speaks JSON-RPC 2.0 on stdin/stdout, or Streamable HTTP with --http.
Logs go to stderr; stdout carries only protocol messages.

Environment: KRYTON_URL, KRYTON_TOKEN (or --token-file), KRYTON_PROJECT,
KRYTON_MCP_TOKEN (bearer for --http, or --http-token-file).
Read-only unless --allow-write. Destructive tools also need --allow-destructive.

Flags:
`

func mcpCommand(args []string) {
	if len(args) == 0 || args[0] != "serve" {
		fmt.Fprint(os.Stderr, mcpUsage)
		os.Exit(2)
	}
	f := flag.NewFlagSet("mcp serve", flag.ContinueOnError)
	f.SetOutput(os.Stderr)
	def := mcp.DefaultPolicy()
	url := f.String("url", env("KRYTON_URL", "http://localhost:8080"), "krytond base URL")
	tokenFile := f.String("token-file", "", "file holding the API key (default: KRYTON_TOKEN)")
	project := f.String("project", env("KRYTON_PROJECT", "default"), "default project")
	readOnly := f.Bool("read-only", os.Getenv("KRYTON_MCP_READ_ONLY") == "true", "hard read-only: never offer tools that change state (overrides --allow-write)")
	allowWrite := f.Bool("allow-write", false, "offer tools that create and change machines")
	allowDestructive := f.Bool("allow-destructive", false, "also offer delete_machine, snapshot_restore, bulk_action and run_job")
	manageAll := f.Bool("manage-all", false, "let stop/restart/delete/restore/run_job act on machines not created by this server (default: only created-by=mcp)")
	reveal := f.Bool("reveal-generated-password", false, "return krytond's one-time generated guest password from create_machine")
	allow := f.String("allow-tools", "", "comma-separated allow-list; only these tools are offered")
	f.IntVar(&def.MaxCreate, "max-create", def.MaxCreate, "machines this server process may create (0 = unlimited)")
	f.IntVar(&def.MaxCPU, "max-cpu", def.MaxCPU, "vCPU cap per machine (0 = unlimited)")
	f.IntVar(&def.MaxMemoryMiB, "max-memory-mib", def.MaxMemoryMiB, "memory cap per machine in MiB (0 = unlimited)")
	f.IntVar(&def.MaxDiskGiB, "max-disk-gib", def.MaxDiskGiB, "disk cap per machine in GiB (0 = unlimited)")
	f.IntVar(&def.DefaultTTLMin, "default-ttl", def.DefaultTTLMin, "TTL in minutes applied to created machines that give none (0 = none)")
	f.IntVar(&def.MaxTTLMin, "max-ttl", def.MaxTTLMin, "longest TTL in minutes an agent may ask for (0 = no ceiling; a TTL is then optional)")
	f.IntVar(&def.RatePerMinute, "rate", def.RatePerMinute, "tool calls per minute (0 = unlimited)")
	f.IntVar(&def.MaxJobSeconds, "max-job-seconds", def.MaxJobSeconds, "run_job timeout cap in seconds (0 = krytond's limit)")
	httpAddr := f.String("http", "", "serve Streamable HTTP on this address instead of stdio, e.g. 127.0.0.1:8765")
	httpTokenFile := f.String("http-token-file", "", "file holding the bearer token HTTP clients must send (default: KRYTON_MCP_TOKEN)")
	origins := f.String("allow-origin", "", "comma-separated extra Origins accepted over HTTP (loopback origins always are)")
	if err := f.Parse(args[1:]); err != nil {
		os.Exit(2)
	}

	token := os.Getenv("KRYTON_TOKEN")
	if *tokenFile != "" {
		b, err := os.ReadFile(*tokenFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, "token-file:", err)
			os.Exit(2)
		}
		token = strings.TrimSpace(string(b))
	}
	if token == "" {
		fmt.Fprintln(os.Stderr, "no API key: set KRYTON_TOKEN or --token-file (the key is never logged)")
		os.Exit(2)
	}
	def.ReadOnly, def.AllowWrite, def.AllowDestructive = *readOnly, *allowWrite, *allowDestructive
	def.ManageAll, def.RevealPassword, def.Project = *manageAll, *reveal, *project
	if *allow != "" {
		def.Allow = strings.Split(*allow, ",")
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	k := mcp.New(mcp.NewClient(*url, token, *project), def, log)
	srv := k.Server(version)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Info("kryton mcp starting", "url", *url, "project", *project, "readOnly", def.ReadOnly, "allowWrite", def.AllowWrite && !def.ReadOnly,
		"allowDestructive", def.AllowDestructive, "manageAll", def.ManageAll, "tools", srv.ToolNames())

	if *httpAddr == "" {
		if err := srv.Serve(ctx, os.Stdin, os.Stdout); err != nil && !errors.Is(err, context.Canceled) {
			log.Error("serve", "err", err)
			os.Exit(1)
		}
		return
	}
	htok := os.Getenv("KRYTON_MCP_TOKEN")
	if *httpTokenFile != "" {
		b, err := os.ReadFile(*httpTokenFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, "http-token-file:", err)
			os.Exit(2)
		}
		htok = strings.TrimSpace(string(b))
	}
	if len(htok) < 16 {
		fmt.Fprintln(os.Stderr, "--http needs a bearer token of at least 16 characters in KRYTON_MCP_TOKEN or --http-token-file")
		os.Exit(2)
	}
	if host, _, err := net.SplitHostPort(*httpAddr); err != nil || host == "" {
		log.Warn("--http listens on all interfaces; put TLS in front of it (ingress/proxy) or bind 127.0.0.1")
	}
	var extra []string
	if *origins != "" {
		extra = strings.Split(*origins, ",")
	}
	hs := mcp.NewHTTPServer(*httpAddr, srv.HTTPHandler(htok, extra))
	go func() {
		<-ctx.Done()
		sc, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(sc)
	}()
	log.Info("listening", "addr", *httpAddr, "path", "/mcp")
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("http", "err", err)
		os.Exit(1)
	}
}
