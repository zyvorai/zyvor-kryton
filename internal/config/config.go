// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Package config loads krytond's runtime Config from KRYTON_* environment
// variables: provider selection, project list, auth mode, storage class,
// TLS/insecure flags, and file paths for images, API keys, and events.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zyvorai/kryton/internal/auth"
	"github.com/zyvorai/kryton/internal/kubeapi"
	"github.com/zyvorai/kryton/internal/model"
	"github.com/zyvorai/kryton/internal/oidc"
)

// Config is krytond's fully-resolved runtime configuration, produced by
// Load from KRYTON_* environment variables (see README.md's Configuration
// table for the env var each field maps to) and checked by Validate.
type Config struct {
	Addr               string
	Provider           string
	CloudConfigFile    string // KRYTON_CLOUD_CONFIG_FILE: JSON config for the aws, gcp and azure providers
	Projects           []string
	DefaultProject     string
	ImageNamespace     string
	NamespacePrefix    string
	StorageClass       string
	ImagesFile         string
	AuthMode           string
	APIKeysFile        string
	ProxySecretFile    string
	TrustProxy         bool
	AllowInsecure      bool
	LabAutoAuth        bool
	LabTokenFile       string
	EventWebhookURL    string
	EventWebhookSecret string
	EventsFile         string
	GoldenDir          string
	StorageConfigFile  string
	CORSOrigins        []string
	ReconcileInterval  time.Duration
	ShutdownTimeout    time.Duration
	// RateLimitRPS/RateLimitBurst configure the per-caller API token
	// bucket (internal/api's rateLimit middleware); RateLimitRPS <= 0
	// disables rate limiting entirely.
	RateLimitRPS   int
	RateLimitBurst int
	// MetricsToken, when set, is the dedicated bearer token Prometheus
	// presents to /metrics (KRYTON_METRICS_TOKEN or KRYTON_METRICS_TOKEN_FILE).
	// MetricsPublic keeps /metrics unauthenticated even with auth enabled.
	MetricsToken  string
	MetricsPublic bool
	// OIDC is browser single sign-on (KRYTON_OIDC_*); it is off unless
	// KRYTON_OIDC_ISSUER is set. OIDCKeyGenerated reports that no session key
	// was configured, so a random one was made and sessions end at restart.
	OIDC             oidc.Config
	OIDCKeyGenerated bool
	// Failed API key guard (KRYTON_AUTH_MAX_FAILURES, _FAILURE_WINDOW,
	// _LOCKOUT, _CLIENT_IP_HEADER): that many different wrong keys from one
	// address within the window lock it out. 0 failures turns the guard off.
	AuthMaxFailures    int
	AuthFailureWindow  time.Duration
	AuthLockout        time.Duration
	AuthClientIPHeader string
	// LoginNotice is plain text shown on the console sign-in screen.
	LoginNotice string
	// Audit log (KRYTON_AUDIT_*).
	AuditFile         string
	AuditMaxEntries   int
	AuditMaxFileBytes int64
	AuditMaxFiles     int
	// Outbound per-project webhooks (KRYTON_WEBHOOKS_FILE,
	// KRYTON_WEBHOOK_ALLOW_HOSTS).
	WebhooksFile      string
	WebhookAllowHosts []string
	// Scheduled power actions and TTL hygiene.
	SchedulesFile     string
	ProtectionsFile   string
	DefaultTTLMinutes int
	TTLWarn           time.Duration
	// Per-project quotas: QuotasFile holds per-project overrides; the
	// QuotaDefault* limits apply to projects without one (0 = unlimited).
	QuotasFile     string
	QuotaDefault   QuotaDefaults
	Kubernetes     Kubernetes
	TLS            TLS
	Dockur         Dockur
	LibvirtURI     string
	LibvirtDataDir string
	LinuxImageDir  string
	LibvirtNetwork string
}

// QuotaDefaults are the fallback per-project limits from the environment.
type QuotaDefaults struct {
	MaxMachines  int
	MaxVCPU      int
	MaxMemoryMiB int
	MaxDiskGiB   int
}

// Dockur configures the dockur provider: which container runtime to
// drive and the host-side port ranges to publish per machine.
type Dockur struct {
	Runtime    string
	DataDir    string
	PublicHost string
	HTTPBase   int
	RDPBase    int
	// MaxUploadMiB caps one shared-folder upload (KRYTON_DOCKUR_MAX_UPLOAD_MIB, default 1024).
	MaxUploadMiB int
}

// Kubernetes carries the credentials the kubevirt provider uses to reach
// the Kubernetes API. Load populates it explicitly from KRYTON_KUBERNETES_*
// vars, or falls back to in-cluster/kubeconfig discovery via resolveKubernetes.
type Kubernetes struct {
	Endpoint           string
	BearerToken        string
	TokenFile          string
	CAFile             string
	ClientCertFile     string
	ClientKeyFile      string
	InsecureSkipVerify bool
}

// TLS configures krytond's own listener certificate and, optionally,
// mutual-TLS client verification.
type TLS struct {
	CertFile     string
	KeyFile      string
	ClientCAFile string
}

// Load reads Config from the environment, fills in the kubevirt
// Kubernetes credentials when needed, and calls Validate before
// returning — cmd/krytond treats any returned error as fatal at startup.
func Load() (Config, error) {
	projects := splitCSV(getenv("KRYTON_PROJECTS", "default"))
	cfg := Config{
		LibvirtURI:         getenv("KRYTON_LIBVIRT_URI", "qemu:///system"),
		LibvirtDataDir:     getenv("KRYTON_LIBVIRT_DATA_DIR", "/var/lib/kryton/machines"),
		LinuxImageDir:      getenv("KRYTON_LINUX_IMAGE_DIR", "/var/lib/kryton/images"),
		LibvirtNetwork:     getenv("KRYTON_LIBVIRT_NETWORK", "default"),
		Addr:               getenv("KRYTON_ADDR", ":8080"),
		Provider:           normalizeProvider(getenv("KRYTON_PROVIDER", "demo")),
		CloudConfigFile:    strings.TrimSpace(os.Getenv("KRYTON_CLOUD_CONFIG_FILE")),
		Projects:           projects,
		DefaultProject:     getenv("KRYTON_DEFAULT_PROJECT", first(projects, "default")),
		ImageNamespace:     getenv("KRYTON_IMAGE_NAMESPACE", "kryton-images"),
		NamespacePrefix:    getenv("KRYTON_NAMESPACE_PREFIX", ""),
		StorageClass:       getenv("KRYTON_STORAGE_CLASS", ""),
		ImagesFile:         os.Getenv("KRYTON_IMAGES_FILE"),
		AuthMode:           strings.ToLower(getenv("KRYTON_AUTH_MODE", "disabled")),
		APIKeysFile:        os.Getenv("KRYTON_API_KEYS_FILE"),
		ProxySecretFile:    os.Getenv("KRYTON_PROXY_SECRET_FILE"),
		TrustProxy:         boolEnv("KRYTON_TRUST_PROXY", false),
		AllowInsecure:      boolEnv("KRYTON_ALLOW_INSECURE", false),
		LabAutoAuth:        boolEnv("KRYTON_LAB_AUTO_AUTH", false),
		LabTokenFile:       os.Getenv("KRYTON_LAB_TOKEN_FILE"),
		EventWebhookURL:    os.Getenv("KRYTON_EVENT_WEBHOOK_URL"),
		EventWebhookSecret: os.Getenv("KRYTON_EVENT_WEBHOOK_SECRET"),
		EventsFile:         os.Getenv("KRYTON_EVENTS_FILE"),
		GoldenDir:          getenv("KRYTON_GOLDEN_DIR", ""),
		StorageConfigFile:  getenv("KRYTON_STORAGE_CONFIG_FILE", ""),
		CORSOrigins:        splitCSV(os.Getenv("KRYTON_CORS_ORIGINS")),
		ReconcileInterval:  durationEnv("KRYTON_RECONCILE_INTERVAL", 30*time.Second),
		ShutdownTimeout:    durationEnv("KRYTON_SHUTDOWN_TIMEOUT", 15*time.Second),
		RateLimitRPS:       intEnv("KRYTON_RATE_LIMIT_RPS", 0),
		RateLimitBurst:     intEnv("KRYTON_RATE_LIMIT_BURST", 0),
		MetricsPublic:      boolEnv("KRYTON_METRICS_PUBLIC", false),
		AuthMaxFailures:    intEnv("KRYTON_AUTH_MAX_FAILURES", 10),
		AuthFailureWindow:  durationEnv("KRYTON_AUTH_FAILURE_WINDOW", 5*time.Minute),
		AuthLockout:        durationEnv("KRYTON_AUTH_LOCKOUT", 5*time.Minute),
		AuthClientIPHeader: strings.TrimSpace(os.Getenv("KRYTON_AUTH_CLIENT_IP_HEADER")),
		LoginNotice:        strings.TrimSpace(os.Getenv("KRYTON_LOGIN_NOTICE")),
		AuditFile:          os.Getenv("KRYTON_AUDIT_FILE"),
		AuditMaxEntries:    intEnv("KRYTON_AUDIT_MAX_ENTRIES", 10000),
		AuditMaxFileBytes:  int64(intEnv("KRYTON_AUDIT_MAX_FILE_BYTES", 10<<20)),
		AuditMaxFiles:      intEnv("KRYTON_AUDIT_MAX_FILES", 5),
		WebhooksFile:       os.Getenv("KRYTON_WEBHOOKS_FILE"),
		WebhookAllowHosts:  splitCSV(os.Getenv("KRYTON_WEBHOOK_ALLOW_HOSTS")),
		SchedulesFile:      os.Getenv("KRYTON_SCHEDULES_FILE"),
		ProtectionsFile:    os.Getenv("KRYTON_PROTECTIONS_FILE"),
		DefaultTTLMinutes:  intEnv("KRYTON_DEFAULT_TTL_MINUTES", 0),
		TTLWarn:            durationEnv("KRYTON_TTL_WARN", 15*time.Minute),
		QuotasFile:         os.Getenv("KRYTON_QUOTAS_FILE"),
		QuotaDefault: QuotaDefaults{
			MaxMachines:  intEnv("KRYTON_QUOTA_MAX_MACHINES", 0),
			MaxVCPU:      intEnv("KRYTON_QUOTA_MAX_VCPU", 0),
			MaxMemoryMiB: intEnv("KRYTON_QUOTA_MAX_MEMORY_MIB", 0),
			MaxDiskGiB:   intEnv("KRYTON_QUOTA_MAX_DISK_GIB", 0),
		},
		Kubernetes: Kubernetes{
			Endpoint:           os.Getenv("KRYTON_KUBERNETES_ENDPOINT"),
			BearerToken:        os.Getenv("KRYTON_KUBERNETES_BEARER_TOKEN"),
			TokenFile:          getenv("KRYTON_KUBERNETES_TOKEN_FILE", "/var/run/secrets/kubernetes.io/serviceaccount/token"),
			CAFile:             getenv("KRYTON_KUBERNETES_CA_FILE", "/var/run/secrets/kubernetes.io/serviceaccount/ca.crt"),
			ClientCertFile:     os.Getenv("KRYTON_KUBERNETES_CLIENT_CERT_FILE"),
			ClientKeyFile:      os.Getenv("KRYTON_KUBERNETES_CLIENT_KEY_FILE"),
			InsecureSkipVerify: boolEnv("KRYTON_KUBERNETES_INSECURE_SKIP_VERIFY", false),
		},
		TLS: TLS{
			CertFile:     os.Getenv("KRYTON_TLS_CERT_FILE"),
			KeyFile:      os.Getenv("KRYTON_TLS_KEY_FILE"),
			ClientCAFile: os.Getenv("KRYTON_CLIENT_CA_FILE"),
		},
		Dockur: Dockur{
			Runtime:    getenv("KRYTON_DOCKUR_RUNTIME", "docker"),
			DataDir:    os.Getenv("KRYTON_DOCKUR_DATA_DIR"),
			PublicHost: getenv("KRYTON_DOCKUR_PUBLIC_HOST", "127.0.0.1"),
			HTTPBase:   intEnv("KRYTON_DOCKUR_HTTP_BASE", 18006),
			RDPBase:    intEnv("KRYTON_DOCKUR_RDP_BASE", 13389),

			MaxUploadMiB: intEnv("KRYTON_DOCKUR_MAX_UPLOAD_MIB", 1024),
		},
	}
	if cfg.Provider == "kubevirt" {
		if err := cfg.resolveKubernetes(); err != nil {
			return Config{}, err
		}
	}
	cfg.MetricsToken = strings.TrimSpace(os.Getenv("KRYTON_METRICS_TOKEN"))
	if f := strings.TrimSpace(os.Getenv("KRYTON_METRICS_TOKEN_FILE")); f != "" && cfg.MetricsToken == "" {
		// #nosec G304 G703 -- operator-configured secret file
		b, err := os.ReadFile(f)
		if err != nil {
			return Config{}, fmt.Errorf("read KRYTON_METRICS_TOKEN_FILE: %w", err)
		}
		cfg.MetricsToken = strings.TrimSpace(string(b))
	}
	var err error
	if cfg.OIDC, cfg.OIDCKeyGenerated, err = loadOIDC(cfg.AllowInsecure); err != nil {
		return Config{}, err
	}
	if cfg.LabTokenFile == "" && cfg.APIKeysFile != "" {
		cfg.LabTokenFile = filepath.Join(filepath.Dir(cfg.APIKeysFile), "lab.token")
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate checks cross-field invariants Load cannot enforce
// per-variable alone: provider/auth-mode combinations, project list
// consistency, namespace validity, and the insecure-mode opt-in rules.
func (c Config) Validate() error {
	switch c.Provider {
	case "demo", "kubevirt", "dockur", "libvirt":
	case "aws", "gcp", "azure":
		if c.CloudConfigFile == "" {
			return fmt.Errorf("KRYTON_CLOUD_CONFIG_FILE is required for KRYTON_PROVIDER=%s", c.Provider)
		}
	default:
		return fmt.Errorf("unsupported KRYTON_PROVIDER %q (demo|kubevirt|dockur|libvirt|aws|gcp|azure)", c.Provider)
	}
	if len(c.Projects) == 0 {
		return errors.New("at least one KRYTON_PROJECTS entry is required")
	}
	foundDefault := false
	for _, p := range c.Projects {
		if err := model.ValidateProject(p); err != nil {
			return fmt.Errorf("invalid project %q: %w", p, err)
		}
		if p == c.DefaultProject {
			foundDefault = true
		}
	}
	if !foundDefault {
		return errors.New("KRYTON_DEFAULT_PROJECT must be present in KRYTON_PROJECTS")
	}
	if c.Provider == "kubevirt" {
		if err := model.ValidateProject(c.ImageNamespace); err != nil {
			return fmt.Errorf("invalid KRYTON_IMAGE_NAMESPACE: %w", err)
		}
		for _, p := range c.Projects {
			if err := model.ValidateProject(c.NamespacePrefix + p); err != nil {
				return fmt.Errorf("namespace mapping for project %q is invalid: %w", p, err)
			}
		}
	}
	switch c.AuthMode {
	case "disabled":
		if c.Provider != "demo" && c.Provider != "dockur" && !c.AllowInsecure {
			return errors.New("authentication cannot be disabled with a production provider unless KRYTON_ALLOW_INSECURE=true")
		}
	case "apikey":
		if c.APIKeysFile == "" {
			return errors.New("KRYTON_API_KEYS_FILE is required for apikey authentication")
		}
	case "proxy":
		if !c.TrustProxy {
			return errors.New("proxy auth requires KRYTON_TRUST_PROXY=true")
		}
		if c.ProxySecretFile == "" {
			return errors.New("proxy auth requires KRYTON_PROXY_SECRET_FILE")
		}
	default:
		return fmt.Errorf("unsupported KRYTON_AUTH_MODE %q", c.AuthMode)
	}
	if c.AuthMaxFailures < 0 || c.AuthFailureWindow < 0 || c.AuthLockout < 0 {
		return errors.New("KRYTON_AUTH_MAX_FAILURES, KRYTON_AUTH_FAILURE_WINDOW and KRYTON_AUTH_LOCKOUT must not be negative")
	}
	if len([]rune(c.LoginNotice)) > 1000 {
		return errors.New("KRYTON_LOGIN_NOTICE is longer than 1000 characters")
	}
	if c.OIDC.Enabled() {
		// Single sign-on adds a way in next to API keys; it never replaces
		// authentication, so it only makes sense when authentication is on.
		if c.AuthMode != "apikey" {
			return errors.New("KRYTON_OIDC_* requires KRYTON_AUTH_MODE=apikey (SSO sits next to API keys and never turns authentication off)")
		}
		if err := c.OIDC.Validate(); err != nil {
			return err
		}
		for _, r := range append(append([]oidc.Rule{}, c.OIDC.Rules...), oidc.Rule{Group: "default", Projects: c.OIDC.DefaultProjects}) {
			for _, p := range r.Projects {
				if p != "*" && !slices.Contains(c.Projects, p) {
					return fmt.Errorf("KRYTON_OIDC_* names project %q, which is not in KRYTON_PROJECTS", p)
				}
			}
		}
	}
	if c.LabAutoAuth {
		if !c.AllowInsecure {
			return errors.New("KRYTON_LAB_AUTO_AUTH requires KRYTON_ALLOW_INSECURE=true")
		}
		if c.AuthMode != "apikey" {
			return errors.New("KRYTON_LAB_AUTO_AUTH requires KRYTON_AUTH_MODE=apikey")
		}
	}
	if c.DefaultTTLMinutes < 0 || c.DefaultTTLMinutes > 43200 {
		return errors.New("KRYTON_DEFAULT_TTL_MINUTES must be between 0 and 43200")
	}
	if q := c.QuotaDefault; q.MaxMachines < 0 || q.MaxVCPU < 0 || q.MaxMemoryMiB < 0 || q.MaxDiskGiB < 0 {
		return errors.New("KRYTON_QUOTA_MAX_* values must not be negative")
	}
	if c.AuditMaxEntries < 0 || c.AuditMaxFileBytes < 0 || c.AuditMaxFiles < 0 {
		return errors.New("KRYTON_AUDIT_MAX_* values must not be negative")
	}
	if (c.TLS.CertFile == "") != (c.TLS.KeyFile == "") {
		return errors.New("both KRYTON_TLS_CERT_FILE and KRYTON_TLS_KEY_FILE must be set together")
	}
	return nil
}

func (c *Config) resolveKubernetes() error {
	if strings.TrimSpace(c.Kubernetes.Endpoint) != "" {
		return nil
	}
	if os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
		return nil
	}
	path := strings.TrimSpace(os.Getenv("KRYTON_KUBECONFIG"))
	if path == "" {
		path = strings.TrimSpace(os.Getenv("KUBECONFIG"))
	}
	kc, err := kubeapi.FromKubeconfig(path)
	if err != nil {
		return fmt.Errorf("kubernetes config: %w (set KRYTON_KUBERNETES_ENDPOINT or KRYTON_KUBECONFIG)", err)
	}
	if c.Kubernetes.BearerToken == "" {
		c.Kubernetes.BearerToken = kc.BearerToken
	}
	if c.Kubernetes.CAFile == "" || c.Kubernetes.CAFile == "/var/run/secrets/kubernetes.io/serviceaccount/ca.crt" {
		if kc.CAFile != "" {
			c.Kubernetes.CAFile = kc.CAFile
		}
	}
	if c.Kubernetes.ClientCertFile == "" {
		c.Kubernetes.ClientCertFile = kc.ClientCertFile
	}
	if c.Kubernetes.ClientKeyFile == "" {
		c.Kubernetes.ClientKeyFile = kc.ClientKeyFile
	}
	c.Kubernetes.Endpoint = kc.Endpoint
	if kc.InsecureSkipVerify {
		c.Kubernetes.InsecureSkipVerify = true
	}
	return nil
}

func getenv(k, d string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return d
}

func splitCSV(v string) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range strings.Split(v, ",") {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func first(v []string, d string) string {
	if len(v) > 0 {
		return v[0]
	}
	return d
}

func boolEnv(k string, d bool) bool {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return d
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return d
	}
	return b
}

func durationEnv(k string, d time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return d
	}
	x, err := time.ParseDuration(v)
	if err != nil {
		return d
	}
	return x
}

func intEnv(k string, d int) int {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return d
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return d
	}
	return n
}

// secretEnv reads a secret from NAME or, failing that, the file named by
// NAME_FILE (the Kubernetes Secret volume pattern).
func secretEnv(name string) (string, error) {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v, nil
	}
	f := strings.TrimSpace(os.Getenv(name + "_FILE"))
	if f == "" {
		return "", nil
	}
	// #nosec G304 G703 -- operator-configured secret file
	b, err := os.ReadFile(f)
	if err != nil {
		return "", fmt.Errorf("read %s_FILE: %w", name, err)
	}
	return strings.TrimSpace(string(b)), nil
}

// loadOIDC reads KRYTON_OIDC_* . The bool reports a generated session key.
func loadOIDC(allowInsecure bool) (oidc.Config, bool, error) {
	issuer := strings.TrimSpace(os.Getenv("KRYTON_OIDC_ISSUER"))
	if issuer == "" {
		return oidc.Config{}, false, nil
	}
	secret, err := secretEnv("KRYTON_OIDC_CLIENT_SECRET")
	if err != nil {
		return oidc.Config{}, false, err
	}
	key, err := secretEnv("KRYTON_OIDC_SESSION_KEY")
	if err != nil {
		return oidc.Config{}, false, err
	}
	c := oidc.Config{
		Issuer:          issuer,
		ClientID:        getenv("KRYTON_OIDC_CLIENT_ID", ""),
		ClientSecret:    secret,
		RedirectURL:     getenv("KRYTON_OIDC_REDIRECT_URL", ""),
		Scopes:          strings.Fields(strings.ReplaceAll(getenv("KRYTON_OIDC_SCOPES", "openid profile email"), ",", " ")),
		GroupsClaim:     getenv("KRYTON_OIDC_GROUPS_CLAIM", "groups"),
		DefaultRole:     auth.Role(strings.ToLower(getenv("KRYTON_OIDC_DEFAULT_ROLE", "viewer"))),
		DefaultProjects: splitCSV(os.Getenv("KRYTON_OIDC_DEFAULT_PROJECTS")),
		ProviderName:    getenv("KRYTON_OIDC_PROVIDER_NAME", "SSO"),
		SessionTTL:      durationEnv("KRYTON_OIDC_SESSION_TTL", 8*time.Hour),
		AllowInsecure:   allowInsecure,
		IdPLogout:       boolEnv("KRYTON_OIDC_IDP_LOGOUT", false),
		SSOOnly:         boolEnv("KRYTON_OIDC_SSO_ONLY", false),
	}
	if m := strings.TrimSpace(os.Getenv("KRYTON_OIDC_ROLE_MAP")); m != "" {
		dec := json.NewDecoder(strings.NewReader(m))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&c.Rules); err != nil {
			return oidc.Config{}, false, fmt.Errorf("KRYTON_OIDC_ROLE_MAP is not valid JSON ([{\"group\":..,\"role\":..,\"projects\":[..]}]): %w", err)
		}
	}
	generated := false
	if key == "" {
		if c.SessionKey, err = oidc.GenerateKey(); err != nil {
			return oidc.Config{}, false, err
		}
		generated = true
	} else {
		c.SessionKey = []byte(key)
	}
	return c, generated, nil
}

// normalizeProvider lowercases KRYTON_PROVIDER and accepts cloud:<driver> as
// an alias of the bare driver name (aws, gcp, azure).
func normalizeProvider(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if d, ok := strings.CutPrefix(v, "cloud:"); ok {
		return d
	}
	return v
}
