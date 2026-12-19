// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Command krytond is the Kryton daemon: it loads configuration from the
// environment, selects and wires a provider backend (demo, dockur, or
// kubevirt), starts the auth, events, metrics, and TTL-reconciler
// subsystems, serves the embedded operator web UI, and runs the HTTP(S)
// API server defined in internal/api.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"embed"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/zyvorai/kryton/internal/api"
	"github.com/zyvorai/kryton/internal/atlas"
	"github.com/zyvorai/kryton/internal/audit"
	"github.com/zyvorai/kryton/internal/auth"
	"github.com/zyvorai/kryton/internal/catalog"
	"github.com/zyvorai/kryton/internal/cloud"
	"github.com/zyvorai/kryton/internal/config"
	"github.com/zyvorai/kryton/internal/demo"
	"github.com/zyvorai/kryton/internal/dockur"
	"github.com/zyvorai/kryton/internal/events"
	"github.com/zyvorai/kryton/internal/golden"
	"github.com/zyvorai/kryton/internal/images"
	"github.com/zyvorai/kryton/internal/jobs"
	"github.com/zyvorai/kryton/internal/kubeapi"
	"github.com/zyvorai/kryton/internal/kubevirt"
	"github.com/zyvorai/kryton/internal/libvirt"
	"github.com/zyvorai/kryton/internal/metrics"
	"github.com/zyvorai/kryton/internal/oidc"
	"github.com/zyvorai/kryton/internal/protect"
	"github.com/zyvorai/kryton/internal/provider"
	"github.com/zyvorai/kryton/internal/quota"
	"github.com/zyvorai/kryton/internal/reconciler"
	"github.com/zyvorai/kryton/internal/schedule"
	"github.com/zyvorai/kryton/internal/settings"
	"github.com/zyvorai/kryton/internal/storage"
	"github.com/zyvorai/kryton/internal/webhooks"
)

//go:embed web/*
var assets embed.FS

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	cfg, err := config.Load()
	if err != nil {
		log.Error("invalid configuration", "error", err)
		os.Exit(2)
	}
	cat, err := catalog.Load(cfg.ImagesFile)
	if err != nil {
		log.Error("image catalog failed", "error", err)
		os.Exit(2)
	}
	authn, err := auth.New(auth.Config{Mode: cfg.AuthMode, APIKeysFile: cfg.APIKeysFile, TrustProxy: cfg.TrustProxy, ProxySecretFile: cfg.ProxySecretFile})
	if err != nil {
		log.Error("authentication configuration failed", "error", err)
		os.Exit(2)
	}

	authn.SetGuard(auth.NewGuard(auth.GuardConfig{MaxFailures: cfg.AuthMaxFailures, Window: cfg.AuthFailureWindow, Lockout: cfg.AuthLockout}), cfg.AuthClientIPHeader)
	var sso *oidc.Handler
	if cfg.OIDC.Enabled() {
		cfg.OIDC.Log = log
		cfg.OIDC.LoginNotice = cfg.LoginNotice
		cfg.OIDC.ClientIPHeader = cfg.AuthClientIPHeader
		sso, err = oidc.New(cfg.OIDC)
		if err != nil {
			log.Error("OIDC configuration failed", "error", err)
			os.Exit(2)
		}
		authn.SetSessionResolver(sso)
		if cfg.OIDCKeyGenerated {
			log.Warn("KRYTON_OIDC_SESSION_KEY is not set: using a random key, so SSO sessions end when krytond restarts and cannot be shared between replicas")
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := sso.Warm(ctx); err != nil {
				log.Warn("OIDC discovery failed (retried at first sign-in)", "error", err)
			}
		}()
		log.Info("OIDC single sign-on enabled", "issuer", cfg.OIDC.Issuer)
	}

	var p provider.Provider
	var kubeClient *kubeapi.Client
	var cloudProvider *cloud.Provider
	storagePath := cfg.StorageConfigFile
	if storagePath == "" {
		home, _ := os.UserHomeDir()
		if home != "" {
			storagePath = filepath.Join(home, ".kryton", "storage.json")
		}
	}
	storageStore, err := storage.NewStore(storagePath, cfg.StorageClass)
	if err != nil {
		log.Error("storage config store failed", "error", err)
		os.Exit(2)
	}
	settingsPath := os.Getenv("KRYTON_SETTINGS_CONFIG_FILE")
	if settingsPath == "" {
		if home, _ := os.UserHomeDir(); home != "" {
			settingsPath = filepath.Join(home, ".kryton", "settings.json")
		}
	}
	settingsStore, err := settings.NewStore(settingsPath, settings.Runtime{
		DefaultProject:  cfg.DefaultProject,
		ImageNamespace:  cfg.ImageNamespace,
		EventWebhookURL: cfg.EventWebhookURL,
		Atlas: atlas.Config{
			Enabled: os.Getenv("KRYTON_ATLAS_URL") != "",
			BaseURL: strings.TrimSpace(os.Getenv("KRYTON_ATLAS_URL")),
			Token:   strings.TrimSpace(os.Getenv("KRYTON_ATLAS_TOKEN")),
			Product: firstNonEmpty(os.Getenv("KRYTON_ATLAS_PRODUCT"), "kryton"),
		},
	})
	if err != nil {
		log.Error("settings store failed", "error", err)
		os.Exit(2)
	}
	runtimeSettings := settingsStore.Get()
	effectiveDefault := firstNonEmpty(runtimeSettings.DefaultProject, cfg.DefaultProject)
	effectiveImageNS := firstNonEmpty(runtimeSettings.ImageNamespace, cfg.ImageNamespace)
	effectiveSC := storageStore.Get().StorageClass
	if effectiveSC == "" {
		effectiveSC = cfg.StorageClass
	}
	switch cfg.Provider {
	case "kubevirt":
		kc, err := kubeapi.New(kubeapi.Config{
			Endpoint: cfg.Kubernetes.Endpoint, BearerToken: cfg.Kubernetes.BearerToken,
			TokenFile: cfg.Kubernetes.TokenFile, CAFile: cfg.Kubernetes.CAFile,
			ClientCertFile: cfg.Kubernetes.ClientCertFile, ClientKeyFile: cfg.Kubernetes.ClientKeyFile,
			InsecureSkipVerify: cfg.Kubernetes.InsecureSkipVerify,
		})
		if err != nil {
			log.Error("Kubernetes client failed", "error", err)
			os.Exit(2)
		}
		kubeClient = kc
		p = kubevirt.New(kubevirt.Config{Catalog: cat, Client: kc, NamespacePrefix: cfg.NamespacePrefix, ImageNamespace: effectiveImageNS, StorageClass: effectiveSC})
		if err := kubevirt.EnsureNamespaces(context.Background(), kc, cfg.NamespacePrefix, cfg.Projects); err != nil {
			log.Warn("project namespace bootstrap failed", "error", err)
		}
	case "aws", "gcp", "azure":
		ccfg, err := cloud.LoadConfig(cfg.CloudConfigFile, cfg.Provider)
		if err != nil {
			log.Error("cloud config failed", "error", err)
			os.Exit(2)
		}
		cp, err := cloud.Open(ccfg, cloud.OpenOptions{Catalog: cat, Log: log, Projects: cfg.Projects})
		if err != nil {
			log.Error("cloud provider failed", "error", err)
			os.Exit(2)
		}
		cloudProvider = cp
		p = cp
	case "libvirt":
		lp, err := libvirt.New(libvirt.Config{URI: cfg.LibvirtURI, DataDir: cfg.LibvirtDataDir, ImageDir: cfg.LinuxImageDir, Network: cfg.LibvirtNetwork, Catalog: cat})
		if err != nil {
			log.Error("libvirt provider failed", "error", err)
			os.Exit(2)
		}
		p = lp
	case "dockur":
		dp, err := dockur.New(dockur.Config{
			Runtime: cfg.Dockur.Runtime, DataDir: cfg.Dockur.DataDir, PublicHost: cfg.Dockur.PublicHost,
			HTTPBase: cfg.Dockur.HTTPBase, RDPBase: cfg.Dockur.RDPBase, Catalog: cat,
		})
		if err != nil {
			log.Error("dockur provider failed", "error", err)
			os.Exit(2)
		}
		p = dp
	default:
		p = demo.New()
	}

	web, err := fs.Sub(assets, "web")
	if err != nil {
		log.Error("embedded UI unavailable", "error", err)
		os.Exit(2)
	}
	bus, err := events.New(500, cfg.EventWebhookURL, cfg.EventWebhookSecret, cfg.EventsFile, log)
	if err != nil {
		log.Error("event bus failed", "error", err)
		os.Exit(2)
	}
	if runtimeSettings.EventWebhookURL != "" {
		bus.SetWebhookURL(runtimeSettings.EventWebhookURL)
	}
	m := metrics.New()

	stateFile := func(env, name string) string {
		if env != "" {
			return env
		}
		if home, _ := os.UserHomeDir(); home != "" {
			return filepath.Join(home, ".kryton", name)
		}
		return ""
	}
	auditStore, err := audit.New(audit.Config{File: cfg.AuditFile, MaxEntries: cfg.AuditMaxEntries, MaxFileBytes: cfg.AuditMaxFileBytes, MaxFiles: cfg.AuditMaxFiles})
	if err != nil {
		log.Error("audit log failed", "error", err)
		os.Exit(2)
	}
	defer func() { _ = auditStore.Close() }()
	quotaStore, err := quota.NewStore(stateFile(cfg.QuotasFile, "quotas.json"), quota.Limits{
		MaxMachines: cfg.QuotaDefault.MaxMachines, MaxVCPU: cfg.QuotaDefault.MaxVCPU,
		MaxMemoryMiB: cfg.QuotaDefault.MaxMemoryMiB, MaxDiskGiB: cfg.QuotaDefault.MaxDiskGiB,
	})
	if err != nil {
		log.Error("quota store failed", "error", err)
		os.Exit(2)
	}
	scheduleStore, err := schedule.NewStore(stateFile(cfg.SchedulesFile, "schedules.json"), nil)
	if err != nil {
		log.Error("schedule store failed", "error", err)
		os.Exit(2)
	}
	protectionStore, err := protect.NewStore(stateFile(cfg.ProtectionsFile, "protections.json"))
	if err != nil {
		log.Error("protection store failed", "error", err)
		os.Exit(2)
	}
	guard, err := webhooks.NewGuard(cfg.WebhookAllowHosts)
	if err != nil {
		log.Error("webhook allowlist invalid", "error", err)
		os.Exit(2)
	}
	hooks, err := webhooks.NewManager(webhooks.Config{
		File: stateFile(cfg.WebhooksFile, "webhooks.json"), Guard: guard, Log: log,
		OnAttempt: func(project, outcome string) {
			m.Inc("kryton_webhook_deliveries_total", "Webhook delivery attempts by outcome.", map[string]string{"project": project, "outcome": outcome})
		},
	})
	if err != nil {
		log.Error("webhook manager failed", "error", err)
		os.Exit(2)
	}
	bus.AddSink(hooks.Dispatch)
	projectRoot := findProjectRoot()
	var goldenMgr *golden.Manager
	var storageSetup *storage.SetupManager
	if projectRoot != "" {
		goldenMgr, _ = golden.New(golden.Config{
			BaseDir:        cfg.GoldenDir,
			ScriptPath:     filepath.Join(projectRoot, "scripts", "build-golden-image.sh"),
			BootstrapPath:  filepath.Join(projectRoot, "scripts", "bootstrap-kubevirt-images.sh"),
			OEMDir:         filepath.Join(projectRoot, "deploy", "dockur", "oem"),
			PublicHost:     firstNonEmpty(cfg.Dockur.PublicHost, "127.0.0.1"),
			ImageNamespace: effectiveImageNS,
			Resolver:       cat,
		})
		if cfg.Provider == "kubevirt" {
			storageSetup, _ = storage.NewSetupManager(storage.SetupConfig{
				SnapshotsScript: filepath.Join(projectRoot, "scripts", "enable-kubevirt-snapshots.sh"),
				RookScript:      filepath.Join(projectRoot, "scripts", "enable-rook-ceph.sh"),
				OnComplete: func(sc string, setDefault bool) {
					if !setDefault || sc == "" {
						return
					}
					_ = storageStore.Save(storage.Config{StorageClass: sc})
					if kv, ok := p.(*kubevirt.Provider); ok {
						kv.SetStorageClass(sc)
					}
				},
			})
		}
	}
	var cloudImageFn func(string) bool
	if cloudProvider != nil {
		cloudImageFn = cloudProvider.HasImage
	}
	scheduleRunner := &schedule.Runner{
		Store: scheduleStore, Provider: p, Events: bus, Audit: auditStore, Log: log,
		OnRun: func(action, outcome string) {
			m.Inc("kryton_scheduled_actions_total", "Scheduled power actions by action and outcome.", map[string]string{"action": action, "outcome": outcome})
		},
	}
	h := api.New(api.Config{
		Provider: p, Catalog: cat, Events: bus, Auth: authn, SSO: sso, LoginNotice: cfg.LoginNotice, Metrics: m, Web: web,
		Projects: cfg.Projects, DefaultProject: effectiveDefault, AuthMode: cfg.AuthMode,
		DockurDataDir: cfg.Dockur.DataDir, DockurRuntime: cfg.Dockur.Runtime,
		ImageNamespace: effectiveImageNS, NamespacePrefix: cfg.NamespacePrefix, StorageClass: effectiveSC,
		StorageStore: storageStore, StorageSetup: storageSetup, SettingsStore: settingsStore, KubeClient: kubeClient, Golden: goldenMgr,
		AllowInsecure: cfg.AllowInsecure, LabAutoAuth: cfg.LabAutoAuth, LabTokenFile: cfg.LabTokenFile,
		DefaultProjectEnv: cfg.DefaultProject, ImageNamespaceEnv: cfg.ImageNamespace,
		StorageConfigPath: storagePath, SettingsConfigPath: settingsPath,
		CORSOrigins:    cfg.CORSOrigins,
		RateLimitRPS:   cfg.RateLimitRPS,
		RateLimitBurst: cfg.RateLimitBurst,
		MaxUploadBytes: int64(cfg.Dockur.MaxUploadMiB) << 20,
		Jobs: &jobs.Service{
			Provider: p, Golden: goldenMgr, StorageSetup: storageSetup, Projects: cfg.Projects,
			DockurData: cfg.Dockur.DataDir, DockurRun: cfg.Dockur.Runtime,
		},
		Inventory: &images.Inventory{
			LinuxImageDir: cfg.LinuxImageDir, Provider: p.Name(), ImageNS: effectiveImageNS, KubeClient: kubeClient,
			Golden: goldenMgr, ProjectRoot: projectRoot, CloudImage: cloudImageFn,
		},
		Audit: auditStore, Quotas: quotaStore, Webhooks: hooks, Schedules: scheduleStore,
		Protections: protectionStore, ScheduleRunner: scheduleRunner,
		MetricsToken: cfg.MetricsToken, MetricsPublic: cfg.MetricsPublic, DefaultTTLMinutes: cfg.DefaultTTLMinutes,
		Log: log,
	}).Handler()
	server := &http.Server{Addr: cfg.Addr, Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 0, IdleTimeout: 120 * time.Second, MaxHeaderBytes: 1 << 20}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	go reconciler.TTL{
		Provider: p, Projects: cfg.Projects, Events: bus, Log: log, Interval: cfg.ReconcileInterval,
		Overrides: scheduleStore, Guard: protectionStore, Audit: auditStore, WarnBefore: cfg.TTLWarn,
		OnExpire: func(project string) {
			m.Inc("kryton_ttl_expirations_total", "Machines deleted by TTL expiry.", map[string]string{"project": project})
		},
	}.Run(ctx)
	go scheduleRunner.Run(ctx)
	if cloudProvider != nil {
		go cloudProvider.RunReaper(ctx)
	}
	go hooks.Start(ctx)
	if dp, ok := p.(*dockur.Provider); ok {
		// Guest job submission/completion become CloudEvents even when nobody polls.
		dp.SetEventSink(func(ctx context.Context, typ, subject string, data map[string]any) {
			bus.Publish(ctx, typ, subject, data)
		})
		go dp.RunMonitor(ctx, 5*time.Second)
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("Kryton starting", "addr", cfg.Addr, "provider", p.Name(), "auth", cfg.AuthMode, "projects", cfg.Projects, "storageClass", effectiveSC)
		if cfg.TLS.CertFile != "" {
			if cfg.TLS.ClientCAFile != "" {
				pem, err := os.ReadFile(cfg.TLS.ClientCAFile)
				if err != nil {
					errCh <- err
					return
				}
				pool := x509.NewCertPool()
				if !pool.AppendCertsFromPEM(pem) {
					errCh <- errors.New("client CA file contains no certificates")
					return
				}
				server.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert}
			}
			errCh <- server.ListenAndServeTLS(cfg.TLS.CertFile, cfg.TLS.KeyFile)
			return
		}
		errCh <- server.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		log.Info("shutdown requested")
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Error("server stopped", "error", err)
			os.Exit(1)
		}
	}
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer shutdownCancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Error("graceful shutdown failed", "error", err)
		_ = server.Close()
	}
	log.Info("Kryton stopped")
}

func findProjectRoot() string {
	if v := os.Getenv("KRYTON_PROJECT_ROOT"); v != "" {
		// #nosec G703 -- KRYTON_PROJECT_ROOT is operator configuration
		if _, err := os.Stat(filepath.Join(v, "scripts", "enable-kubevirt-snapshots.sh")); err == nil {
			return filepath.Clean(v)
		}
	}
	var candidates []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".deployments", "kryton"))
	}
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates, cwd)
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, dir, filepath.Join(dir, ".."), filepath.Join(dir, "..", ".."))
	}
	for _, c := range candidates {
		c = filepath.Clean(c)
		if _, err := os.Stat(filepath.Join(c, "scripts", "enable-kubevirt-snapshots.sh")); err == nil {
			return c
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
