// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Package api implements krytond's public HTTP surface: the /api/v1 REST
// routes for machines, images, jobs, settings, storage, and events (plus
// /openapi.yaml and the embedded operator web UI), backed by a
// provider.Provider and enforcing auth/project scoping on every request.
package api

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zyvorai/kryton/internal/audit"
	"github.com/zyvorai/kryton/internal/auth"
	"github.com/zyvorai/kryton/internal/catalog"
	"github.com/zyvorai/kryton/internal/events"
	"github.com/zyvorai/kryton/internal/golden"
	"github.com/zyvorai/kryton/internal/images"
	"github.com/zyvorai/kryton/internal/jobs"
	"github.com/zyvorai/kryton/internal/kubeapi"
	"github.com/zyvorai/kryton/internal/metrics"
	"github.com/zyvorai/kryton/internal/model"
	"github.com/zyvorai/kryton/internal/oidc"
	"github.com/zyvorai/kryton/internal/protect"
	"github.com/zyvorai/kryton/internal/provider"
	"github.com/zyvorai/kryton/internal/quota"
	"github.com/zyvorai/kryton/internal/schedule"
	"github.com/zyvorai/kryton/internal/settings"
	"github.com/zyvorai/kryton/internal/storage"
	"github.com/zyvorai/kryton/internal/webhooks"
)

// Config is everything Server needs, assembled once at startup in
// cmd/krytond from parsed environment configuration. The DefaultProjectEnv,
// ImageNamespaceEnv, StorageConfigPath, and SettingsConfigPath fields carry
// no runtime behavior of their own — they're echoed back read-only through
// GET /api/v1/settings so operators can see which env vars/files are
// currently authoritative for those values.
type Config struct {
	Provider provider.Provider
	Catalog  *catalog.Catalog
	Events   *events.Bus
	Auth     *auth.Authenticator
	// SSO serves browser single sign-on routes; nil when OIDC is off.
	SSO *oidc.Handler
	// LoginNotice is shown on the console sign-in screen.
	LoginNotice        string
	Metrics            *metrics.Metrics
	Web                fs.FS
	Projects           []string
	DefaultProject     string
	AuthMode           string
	DockurDataDir      string
	DockurRuntime      string
	ImageNamespace     string
	NamespacePrefix    string
	StorageClass       string
	StorageStore       *storage.Store
	StorageSetup       *storage.SetupManager
	SettingsStore      *settings.Store
	KubeClient         *kubeapi.Client
	Golden             *golden.Manager
	Jobs               *jobs.Service
	Inventory          *images.Inventory
	Log                *slog.Logger
	AllowInsecure      bool
	LabAutoAuth        bool
	LabTokenFile       string
	DefaultProjectEnv  string
	ImageNamespaceEnv  string
	StorageConfigPath  string
	SettingsConfigPath string
	CORSOrigins        []string
	// RateLimitRPS/RateLimitBurst configure the per-caller token bucket;
	// RateLimitRPS <= 0 disables rate limiting (the default).
	RateLimitRPS   int
	RateLimitBurst int
	// MaxUploadBytes caps one shared-folder upload (default 1 GiB).
	MaxUploadBytes int64
	// Operations & observability (all optional; nil/zero disables).
	Audit     *audit.Store
	Quotas    *quota.Store
	Webhooks  *webhooks.Manager
	Schedules *schedule.Store
	// Protections holds per-machine delete protection.
	Protections *protect.Store
	// ScheduleRunner serves "run this schedule now".
	ScheduleRunner *schedule.Runner
	// MetricsToken is a dedicated bearer token for /metrics; MetricsPublic
	// leaves /metrics unauthenticated even when API auth is on.
	MetricsToken  string
	MetricsPublic bool
	// DefaultTTLMinutes is applied to creates that omit ttlMinutes (0 = none).
	DefaultTTLMinutes int
}

// Server is the assembled HTTP API: a single provider.Provider plus the
// supporting stores (catalog, events, settings, storage, jobs) needed to
// serve /api/v1. Construct it with New and call Handler to get the
// http.Handler to serve.
type Server struct {
	p                  provider.Provider
	catalog            *catalog.Catalog
	events             *events.Bus
	auth               *auth.Authenticator
	sso                *oidc.Handler
	loginNotice        string
	metrics            *metrics.Metrics
	web                fs.FS
	projects           []string
	defaultProject     string
	authMode           string
	dockurDataDir      string
	dockurRuntime      string
	imageNamespace     string
	namespacePrefix    string
	storageClass       string
	storageStore       *storage.Store
	storageSetup       *storage.SetupManager
	settingsStore      *settings.Store
	kubeClient         *kubeapi.Client
	golden             *golden.Manager
	jobs               *jobs.Service
	inventory          *images.Inventory
	log                *slog.Logger
	allowInsecure      bool
	labAutoAuth        bool
	labTokenFile       string
	defaultProjectEnv  string
	imageNamespaceEnv  string
	storageConfigPath  string
	settingsConfigPath string
	rateLimiter        *rateLimiter
	corsOrigins        []string
	consoleTickets     *consoleTickets
	maxUpload          int64
	audit              *audit.Store
	quotas             *quota.Store
	webhooks           *webhooks.Manager
	schedules          *schedule.Store
	protections        *protect.Store
	runner             *schedule.Runner
	metricsToken       string
	metricsPublic      bool
	defaultTTL         int
	createMu           sync.Mutex
	idem               *idemStore
	scrape             scrapeCache
}

type createRequest struct {
	Project string `json:"project"`
	model.MachineSpec
}
type snapshotRequest struct {
	Name string `json:"name,omitempty"`
}
type listResponse[T any] struct {
	Items []T `json:"items"`
	// NextCursor, when non-empty, is passed back as ?cursor= to fetch the
	// next page; its absence means the caller has the last page.
	NextCursor string `json:"nextCursor,omitempty"`
}

// MarshalJSON renders a nil Items as [] so an empty list is always a JSON
// array, never null, whichever handler built the response.
func (l listResponse[T]) MarshalJSON() ([]byte, error) {
	if l.Items == nil {
		l.Items = []T{}
	}
	type plain listResponse[T]
	return json.Marshal(plain(l))
}

// pageLimit parses the ?limit= query parameter (1-500). An absent value
// yields def; anything else out of range or not an integer is a 400.
func (s *Server) pageLimit(w http.ResponseWriter, r *http.Request, def int) (int, bool) {
	v := r.URL.Query().Get("limit")
	if v == "" {
		return def, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 500 {
		s.badRequest(w, r, "limit must be an integer between 1 and 500")
		return 0, false
	}
	return n, true
}

type errorEnvelope struct {
	Error APIError `json:"error"`
}

// APIError is the JSON shape of every non-2xx response body, wrapped in
// an errorEnvelope under an "error" key. RequestID lets an operator
// correlate a client-reported error with the matching server log line.
type APIError struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Hint      string `json:"hint,omitempty"`
	RequestID string `json:"requestId,omitempty"`
}

// New assembles a Server from cfg. It does not start listening; call
// Handler and pass the result to an http.Server.
func New(cfg Config) *Server {
	s := &Server{
		audit: cfg.Audit, quotas: cfg.Quotas, webhooks: cfg.Webhooks, schedules: cfg.Schedules,
		protections: cfg.Protections, runner: cfg.ScheduleRunner,
		metricsToken: cfg.MetricsToken, metricsPublic: cfg.MetricsPublic, defaultTTL: cfg.DefaultTTLMinutes,
		p: cfg.Provider, catalog: cfg.Catalog, events: cfg.Events, auth: cfg.Auth, sso: cfg.SSO, loginNotice: cfg.LoginNotice, metrics: cfg.Metrics, web: cfg.Web,
		projects: cfg.Projects, defaultProject: cfg.DefaultProject, authMode: cfg.AuthMode,
		dockurDataDir: cfg.DockurDataDir, dockurRuntime: cfg.DockurRuntime, imageNamespace: cfg.ImageNamespace,
		namespacePrefix: cfg.NamespacePrefix, storageClass: cfg.StorageClass, storageStore: cfg.StorageStore, storageSetup: cfg.StorageSetup, settingsStore: cfg.SettingsStore, kubeClient: cfg.KubeClient, golden: cfg.Golden, jobs: cfg.Jobs, inventory: cfg.Inventory, log: cfg.Log,
		allowInsecure: cfg.AllowInsecure, labAutoAuth: cfg.LabAutoAuth, labTokenFile: cfg.LabTokenFile,
		defaultProjectEnv: cfg.DefaultProjectEnv, imageNamespaceEnv: cfg.ImageNamespaceEnv,
		storageConfigPath: cfg.StorageConfigPath, settingsConfigPath: cfg.SettingsConfigPath, corsOrigins: cfg.CORSOrigins,
		rateLimiter:    newRateLimiter(cfg.RateLimitRPS, cfg.RateLimitBurst),
		consoleTickets: newConsoleTickets(),
		maxUpload:      cfg.MaxUploadBytes,
		idem:           newIdemStore(),
	}
	if s.metrics != nil && s.p != nil {
		s.metrics.AddCollector(s.collectMetrics)
	}
	s.wireAuthEvents()
	return s
}

// Handler builds the full request pipeline: request-ID tagging, access
// logging, CORS, security headers, panic recovery, then routing to the
// public root endpoints, the auth-gated /api/v1 mux, or the embedded
// static UI. Safe to call once at startup; the returned Handler is safe
// for concurrent use by the HTTP server.
func (s *Server) Handler() http.Handler {
	apiMux := http.NewServeMux()
	apiMux.HandleFunc("GET /api/v1/me", s.me)
	apiMux.HandleFunc("GET /api/v1/projects", s.listProjects)
	apiMux.HandleFunc("GET /api/v1/capabilities", s.capabilities)
	apiMux.HandleFunc("GET /api/v1/doctor", s.doctor)
	apiMux.HandleFunc("GET /api/v1/storage", s.getStorage)
	apiMux.HandleFunc("GET /api/v1/storage/config", s.getStorageConfig)
	apiMux.HandleFunc("PUT /api/v1/storage/config", s.putStorageConfig)
	apiMux.HandleFunc("GET /api/v1/storage/setup", s.getStorageSetup)
	apiMux.HandleFunc("POST /api/v1/storage/setup", s.postStorageSetup)
	apiMux.HandleFunc("GET /api/v1/settings", s.getSettings)
	apiMux.HandleFunc("PUT /api/v1/settings", s.putSettings)
	apiMux.HandleFunc("POST /api/v1/settings/test", s.postSettingsTest)
	apiMux.HandleFunc("POST /api/v1/integrations/atlas/test", s.postAtlasTest)
	apiMux.HandleFunc("GET /api/v1/images", s.images)
	apiMux.HandleFunc("GET /api/v1/golden", s.goldenList)
	apiMux.HandleFunc("POST /api/v1/golden", s.goldenStart)
	apiMux.HandleFunc("GET /api/v1/golden/{id}", s.goldenGet)
	apiMux.HandleFunc("GET /api/v1/golden/{id}/passport", s.goldenPassport)
	apiMux.HandleFunc("POST /api/v1/golden/{id}/bootstrap", s.goldenBootstrap)
	apiMux.HandleFunc("GET /api/v1/jobs", s.listJobs)
	apiMux.HandleFunc("GET /api/v1/jobs/{id}", s.getJob)
	apiMux.HandleFunc("GET /api/v1/summary", s.summary)
	apiMux.HandleFunc("GET /api/v1/machines", s.listMachines)
	apiMux.HandleFunc("POST /api/v1/machines", s.createMachine)
	apiMux.HandleFunc("POST /api/v1/machines/actions", s.bulkMachineAction)
	apiMux.HandleFunc("GET /api/v1/machines/{id}", s.getMachine)
	apiMux.HandleFunc("GET /api/v1/machines/{id}/console", s.machineConsole)
	apiMux.HandleFunc("/api/v1/machines/{id}/console/{path...}", s.machineConsole)
	apiMux.HandleFunc("POST /api/v1/machines/{id}/console-ticket", s.machineConsoleTicket)
	apiMux.HandleFunc("GET /api/v1/machines/{id}/vnc", s.machineVNC)
	apiMux.HandleFunc("DELETE /api/v1/machines/{id}", s.deleteMachine)
	apiMux.HandleFunc("POST /api/v1/machines/{id}/start", s.startMachine)
	apiMux.HandleFunc("POST /api/v1/machines/{id}/stop", s.stopMachine)
	apiMux.HandleFunc("POST /api/v1/machines/{id}/restart", s.restartMachine)
	apiMux.HandleFunc("GET /api/v1/machines/{id}/ready", s.machineReady)
	apiMux.HandleFunc("GET /api/v1/machines/{id}/logs", s.machineLogs)
	apiMux.HandleFunc("GET /api/v1/machines/{id}/shared", s.sharedList)
	apiMux.HandleFunc("GET /api/v1/machines/{id}/shared/{path...}", s.sharedDownload)
	apiMux.HandleFunc("PUT /api/v1/machines/{id}/shared/{path...}", s.sharedUpload)
	apiMux.HandleFunc("DELETE /api/v1/machines/{id}/shared/{path...}", s.sharedDelete)
	apiMux.HandleFunc("POST /api/v1/machines/{id}/jobs", s.jobSubmit)
	apiMux.HandleFunc("GET /api/v1/machines/{id}/jobs", s.jobList)
	apiMux.HandleFunc("GET /api/v1/machines/{id}/jobs/{jid}", s.jobGet)
	apiMux.HandleFunc("POST /api/v1/machines/{id}/jobs/{jid}/cancel", s.jobCancel)
	apiMux.HandleFunc("GET /api/v1/machines/{id}/jobs/{jid}/logs", s.jobLog)
	apiMux.HandleFunc("GET /api/v1/machines/{id}/jobs/{jid}/artifacts", s.jobArtifacts)
	apiMux.HandleFunc("GET /api/v1/machines/{id}/jobs/{jid}/artifacts/{path...}", s.jobArtifactDownload)
	apiMux.HandleFunc("POST /api/v1/machines/{id}/snapshot", s.snapshotMachine)
	apiMux.HandleFunc("GET /api/v1/machines/{id}/snapshots", s.listSnapshots)
	apiMux.HandleFunc("POST /api/v1/machines/{id}/snapshots/{sid}/restore", s.restoreSnapshot)
	apiMux.HandleFunc("DELETE /api/v1/machines/{id}/snapshots/{sid}", s.deleteSnapshot)
	apiMux.HandleFunc("PUT /api/v1/machines/{id}/ttl", s.setMachineTTL)
	apiMux.HandleFunc("PUT /api/v1/machines/{id}/protection", s.setMachineProtection)
	apiMux.HandleFunc("GET /api/v1/snapshots", s.listProjectSnapshots)
	apiMux.HandleFunc("GET /api/v1/audit", s.listAudit)
	apiMux.HandleFunc("GET /api/v1/webhooks", s.listWebhooks)
	apiMux.HandleFunc("POST /api/v1/webhooks", s.createWebhook)
	apiMux.HandleFunc("GET /api/v1/webhooks/deliveries", s.listWebhookDeliveries)
	apiMux.HandleFunc("GET /api/v1/webhooks/dead-letters", s.listWebhookDeadLetters)
	apiMux.HandleFunc("GET /api/v1/webhooks/deliveries/{id}", s.getWebhookDelivery)
	apiMux.HandleFunc("POST /api/v1/webhooks/deliveries/{id}/redeliver", s.redeliverWebhook)
	apiMux.HandleFunc("GET /api/v1/webhooks/{id}", s.getWebhook)
	apiMux.HandleFunc("PUT /api/v1/webhooks/{id}", s.updateWebhook)
	apiMux.HandleFunc("DELETE /api/v1/webhooks/{id}", s.deleteWebhook)
	apiMux.HandleFunc("POST /api/v1/webhooks/{id}/test", s.testWebhook)
	apiMux.HandleFunc("GET /api/v1/schedules", s.listSchedules)
	apiMux.HandleFunc("POST /api/v1/schedules", s.createSchedule)
	apiMux.HandleFunc("GET /api/v1/schedules/{id}", s.getSchedule)
	apiMux.HandleFunc("PUT /api/v1/schedules/{id}", s.updateSchedule)
	apiMux.HandleFunc("DELETE /api/v1/schedules/{id}", s.deleteSchedule)
	apiMux.HandleFunc("POST /api/v1/schedules/{id}/run", s.runSchedule)
	apiMux.HandleFunc("GET /api/v1/quotas", s.listQuotas)
	apiMux.HandleFunc("GET /api/v1/quotas/{project}", s.getQuota)
	apiMux.HandleFunc("PUT /api/v1/quotas/{project}", s.putQuota)
	apiMux.HandleFunc("DELETE /api/v1/quotas/{project}", s.deleteQuota)
	apiMux.HandleFunc("GET /api/v1/events", s.listEvents)
	apiMux.HandleFunc("GET /api/v1/events/stream", s.streamEvents)

	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		jsonResponse(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	root.HandleFunc("GET /readyz", s.ready)
	root.HandleFunc("GET /metrics", s.serveMetrics)
	root.HandleFunc("GET /openapi.yaml", s.serveOpenAPI)
	root.HandleFunc("GET /api/openapi.yaml", s.serveOpenAPI)
	// Exact match only — a trailing-slash pattern would steal /api/v1/*.
	root.HandleFunc("GET /api/v1", s.apiDiscovery)
	root.HandleFunc("GET /api/v1/lab/bootstrap", s.labBootstrap)
	if s.sso != nil {
		s.sso.Register(root)
	} else {
		// The console asks this on load to decide whether to show the SSO button.
		root.HandleFunc("GET "+oidc.SessionPath, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			jsonResponse(w, http.StatusOK, oidc.SessionInfo{Notice: s.loginNotice})
		})
	}
	api := s.auditActor(s.rateLimit(s.jsonRouteErrors(apiMux)))
	authed := s.auth.MiddlewareWith(api, func(w http.ResponseWriter, r *http.Request) {
		s.writeAPIError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "unauthorized", "Send a valid API key as 'Authorization: Bearer <key>'.")
	})
	root.Handle("/api/", s.auditMiddleware(s.consoleTicketAuth(authed, api)))
	root.Handle("/", s.staticHandler())
	return s.requestID(s.accessLog(s.cors(s.security(s.recoverer(root)))))
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	jsonResponse(w, http.StatusOK, auth.FromContext(r.Context()))
}
func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) {
	jsonResponse(w, http.StatusOK, listResponse[string]{Items: auth.FilterProjects(auth.FromContext(r.Context()), s.projects)})
}
func (s *Server) capabilities(w http.ResponseWriter, r *http.Request) {
	c, err := s.p.Capabilities(r.Context())
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	c.GoldenImages = goldenEnabled(s.golden)
	jsonResponse(w, http.StatusOK, c)
}
func (s *Server) doctor(w http.ResponseWriter, r *http.Request) {
	report := s.runDoctor(r)
	status := http.StatusOK
	if !report.Healthy {
		status = http.StatusServiceUnavailable
	}
	jsonResponse(w, status, report)
}
func (s *Server) images(w http.ResponseWriter, r *http.Request) {
	items := s.catalog.List()
	if s.inventory != nil {
		items = s.inventory.Enrich(r.Context(), s.catalog)
	}
	jsonResponse(w, http.StatusOK, listResponse[model.Image]{Items: items})
}

func (s *Server) summary(w http.ResponseWriter, r *http.Request) {
	project, ok := s.requireProject(w, r, auth.Viewer)
	if !ok {
		return
	}
	ms, err := s.p.List(r.Context(), project)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	x := model.Summary{Project: project, Provider: s.p.Name(), Machines: len(ms)}
	tally := func(m model.Machine, running, stopped, attention, cpu, mem *int) {
		*cpu += m.Spec.Compute.CPU
		*mem += m.Spec.Compute.MemoryMiB
		switch m.State {
		case model.StateRunning:
			*running++
		case model.StateStopped:
			*stopped++
		case model.StateFailed, model.StateUnknown:
			*attention++
		}
	}
	groupBy := r.URL.Query().Get("groupBy")
	if groupBy != "" && !labelKeyPattern.MatchString(groupBy) {
		s.badRequest(w, r, "groupBy must be a label key")
		return
	}
	groups := map[string]*model.SummaryGroup{}
	for _, m := range ms {
		tally(m, &x.Running, &x.Stopped, &x.Attention, &x.CPU, &x.MemoryMiB)
		if groupBy != "" {
			v := m.Spec.Labels[groupBy]
			g := groups[v]
			if g == nil {
				g = &model.SummaryGroup{Value: v}
				groups[v] = g
			}
			g.Machines++
			tally(m, &g.Running, &g.Stopped, &g.Attention, &g.CPU, &g.MemoryMiB)
		}
	}
	if groupBy != "" {
		x.GroupBy = groupBy
		x.Groups = make([]model.SummaryGroup, 0, len(groups))
		for _, g := range groups {
			x.Groups = append(x.Groups, *g)
		}
		sort.Slice(x.Groups, func(i, j int) bool { return x.Groups[i].Value < x.Groups[j].Value })
	}
	jsonResponse(w, http.StatusOK, x)
}

func (s *Server) listMachines(w http.ResponseWriter, r *http.Request) {
	project, ok := s.requireProject(w, r, auth.Viewer)
	if !ok {
		return
	}
	sel, err := parseSelectorParam(r.URL.Query().Get("selector"))
	if err != nil {
		s.badRequest(w, r, err.Error())
		return
	}
	ms, err := s.p.List(r.Context(), project)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	ms = filterBySelector(ms, sel)
	mf, err := parseMachineFilter(r)
	if err != nil {
		s.badRequest(w, r, err.Error())
		return
	}
	ms = mf.apply(ms)
	limit, ok := s.pageLimit(w, r, 50)
	if !ok {
		return
	}
	ac := s.actionContext(r.Context())
	for i := range ms {
		s.applyExpiry(&ms[i])
		ac.annotate(&ms[i])
		s.applyProtection(&ms[i])
	}
	page, next, err := paginateMachines(ms, limit, r.URL.Query().Get("cursor"))
	if err != nil {
		s.badRequest(w, r, "invalid cursor")
		return
	}
	jsonResponse(w, http.StatusOK, listResponse[model.Machine]{Items: page, NextCursor: next})
}

// paginateMachines sorts ms by ID for a stable order across calls (the
// provider gives no ordering guarantee), then returns up to limit items
// starting just after cursor's machine ID. cursor is the opaque
// base64-encoded ID returned as NextCursor by the previous page; an empty
// cursor starts from the beginning. Returns a non-nil error only if cursor
// is not validly base64-encoded.
func paginateMachines(ms []model.Machine, limit int, cursor string) (page []model.Machine, nextCursor string, err error) {
	sort.Slice(ms, func(i, j int) bool { return ms[i].ID < ms[j].ID })
	start := 0
	if cursor != "" {
		afterID, decErr := decodeMachineCursor(cursor)
		if decErr != nil {
			return nil, "", decErr
		}
		start = sort.Search(len(ms), func(i int) bool { return ms[i].ID > afterID })
	}
	end := start + limit
	if end > len(ms) {
		end = len(ms)
	}
	page = ms[start:end]
	if end < len(ms) {
		nextCursor = encodeMachineCursor(page[len(page)-1].ID)
	}
	return page, nextCursor, nil
}

func encodeMachineCursor(id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(id))
}

func decodeMachineCursor(cursor string) (string, error) {
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
func (s *Server) getMachine(w http.ResponseWriter, r *http.Request) {
	project, ok := s.requireProject(w, r, auth.Viewer)
	if !ok {
		return
	}
	m, err := s.p.Get(r.Context(), project, r.PathValue("id"))
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	s.applyExpiry(m)
	s.actionContext(r.Context()).annotate(m)
	s.applyProtection(m)
	jsonResponse(w, http.StatusOK, m)
}

func (s *Server) createMachine(w http.ResponseWriter, r *http.Request) {
	var req createRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.badRequest(w, r, err.Error())
		return
	}
	if req.Project == "" {
		req.Project = s.defaultProject
	}
	if !s.projectConfigured(req.Project) {
		s.badRequest(w, r, "project is not configured")
		return
	}
	auditNote(r.Context(), req.Project, "")
	if !auth.Can(auth.FromContext(r.Context()), req.Project, auth.Operator) {
		s.forbidden(w, r)
		return
	}
	idemKey, err := idempotencyKey(r)
	if err != nil {
		s.badRequest(w, r, err.Error())
		return
	}
	if req.TTLMinutes == 0 && s.defaultTTL > 0 {
		req.TTLMinutes = s.defaultTTL
	}
	if err := model.ValidateProject(req.Project); err != nil {
		s.badRequest(w, r, err.Error())
		return
	}
	if err := model.ValidateMachineSpec(req.MachineSpec); err != nil {
		s.badRequest(w, r, err.Error())
		return
	}
	img, exists := s.catalog.Get(req.Image)
	if !exists {
		s.badRequest(w, r, "image is not present in the Kryton image catalog")
		return
	}
	if !img.SupportsProvider(s.p.Name()) {
		switch s.p.Name() {
		case "aws", "gcp", "azure":
			if img.OS != "linux" {
				s.badRequest(w, r, "Windows machines are not supported on public clouds yet; use the kubevirt or dockur provider")
				return
			}
		}
		s.badRequest(w, r, "image does not support this provider")
		return
	}
	if req.Initialization != nil && img.OS != "linux" {
		s.badRequest(w, r, "initialization is only supported for Linux")
		return
	}
	if req.Compute.CPU < img.MinCPU || req.Compute.MemoryMiB < img.MinMemoryMiB {
		s.badRequest(w, r, fmt.Sprintf("image requires at least %d CPU and %d MiB memory", img.MinCPU, img.MinMemoryMiB))
		return
	}
	if s.inventory != nil {
		for _, invImg := range s.inventory.Enrich(r.Context(), s.catalog) {
			if invImg.ID != req.Image {
				continue
			}
			if !invImg.Ready {
				s.writeAPIError(w, r, http.StatusBadRequest, "IMAGE_NOT_READY",
					fmt.Sprintf("image %q is not ready to deploy (%s)", req.Image, invImg.Availability),
					fmt.Sprintf("Build a golden image or bootstrap a CDI DataSource in %s (docs/GOLDEN-IMAGES.md). Until then only Stored/on-demand images can be created.", firstNonEmptyStr(s.imageNamespace, "kryton-images")))
				return
			}
			break
		}
	}
	var idemLK string
	if idemKey != "" {
		idemLK = idemLookupKey(auth.FromContext(r.Context()).Name, req.Project, idemKey)
		switch st, e := s.idem.begin(idemLK, idemFingerprint(req)); st {
		case idemReplay:
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Idempotent-Replay", "true")
			w.WriteHeader(e.status)
			_, _ = w.Write(e.body)
			return
		case idemMismatch:
			s.writeAPIError(w, r, http.StatusUnprocessableEntity, "IDEMPOTENCY_KEY_REUSED", "this Idempotency-Key was already used with a different request body", "Use a new key for a different request.")
			return
		case idemInFlight:
			s.writeAPIError(w, r, http.StatusConflict, "IDEMPOTENCY_IN_PROGRESS", "a request with this Idempotency-Key is still being processed", "Retry shortly with the same key.")
			return
		case idemFull:
			s.writeAPIError(w, r, http.StatusServiceUnavailable, "IDEMPOTENCY_STORE_FULL", "too many idempotency keys are in use", "Retry later or omit the Idempotency-Key header.")
			return
		}
	}
	unlock, ok := s.enforceQuota(w, r, req.Project, req.MachineSpec)
	if !ok {
		if idemLK != "" {
			s.idem.abandon(idemLK)
		}
		return
	}
	m, err := s.p.Create(r.Context(), req.Project, req.MachineSpec)
	unlock()
	if err != nil {
		if idemLK != "" {
			s.idem.abandon(idemLK)
		}
		s.writeErr(w, r, err)
		return
	}
	if idemLK != "" {
		// A replay never repeats the one-time generated password.
		saved := *m
		saved.GeneratedPassword = ""
		if b, mErr := json.Marshal(saved); mErr == nil && len(b) <= idemMaxBody {
			s.idem.complete(idemLK, http.StatusCreated, append(b, '\n'))
		} else {
			s.idem.abandon(idemLK)
		}
	}
	auditNote(r.Context(), req.Project, m.ID)
	s.metrics.Operation("create")
	s.events.Publish(r.Context(), "io.kryton.machine.created", "machines/"+m.ID, map[string]any{"project": m.Project, "machineId": m.ID, "name": m.Spec.Name, "state": m.State, "consoleUrl": m.ConsoleURL})
	if m.State == model.StateProvisioning {
		s.events.Publish(r.Context(), "io.kryton.machine.install.started", "machines/"+m.ID, map[string]any{"project": m.Project, "machineId": m.ID, "name": m.Spec.Name, "consoleUrl": m.ConsoleURL, "message": m.Message})
	}
	jsonResponse(w, http.StatusCreated, m)
}

func (s *Server) startMachine(w http.ResponseWriter, r *http.Request) { s.machineAction(w, r, "start") }
func (s *Server) stopMachine(w http.ResponseWriter, r *http.Request)  { s.machineAction(w, r, "stop") }
func (s *Server) machineAction(w http.ResponseWriter, r *http.Request, action string) {
	project, ok := s.requireProject(w, r, auth.Operator)
	if !ok {
		return
	}
	m, err := s.lifecycle(r, project, r.PathValue("id"), action)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	jsonResponse(w, http.StatusOK, m)
}

// lifecycle runs a start or stop and records the metric and CloudEvent; the
// caller has already authorised the request for project.
func (s *Server) lifecycle(r *http.Request, project, machineID, action string) (*model.Machine, error) {
	var m *model.Machine
	var err error
	if action == "start" {
		m, err = s.p.Start(r.Context(), project, machineID)
	} else {
		m, err = s.p.Stop(r.Context(), project, machineID)
	}
	if err != nil {
		return nil, err
	}
	s.metrics.Operation(action)
	eventType := "io.kryton.machine.started"
	if action == "stop" {
		eventType = "io.kryton.machine.stopped"
	}
	s.events.Publish(r.Context(), eventType, "machines/"+m.ID, map[string]any{"project": project, "machineId": m.ID, "name": m.Spec.Name, "state": m.State})
	return m, nil
}

func (s *Server) deleteMachine(w http.ResponseWriter, r *http.Request) {
	project, ok := s.requireProject(w, r, auth.Operator)
	if !ok {
		return
	}
	if _, err := s.deleteOne(r, project, r.PathValue("id")); err != nil {
		s.writeErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// deleteOne deletes a machine and records the metric and CloudEvent; the
// caller has already authorised the request. It returns the machine name.
func (s *Server) deleteOne(r *http.Request, project, machineID string) (string, error) {
	m, err := s.p.Get(r.Context(), project, machineID)
	if err != nil {
		return "", err
	}
	if s.protections != nil {
		release, err := s.protections.BeginDelete(project, machineID)
		if err != nil {
			return m.Spec.Name, err
		}
		defer release()
	}
	if err := s.p.Delete(r.Context(), project, machineID); err != nil {
		return "", err
	}
	if s.schedules != nil {
		s.schedules.ForgetMachine(project, machineID)
	}
	s.metrics.Operation("delete")
	s.events.Publish(r.Context(), "io.kryton.machine.deleted", "machines/"+machineID, map[string]any{"project": project, "machineId": machineID, "name": m.Spec.Name})
	return m.Spec.Name, nil
}

// snapshotOne takes a snapshot and records the metric and CloudEvent.
func (s *Server) snapshotOne(r *http.Request, project, machineID, name string) (*model.Snapshot, error) {
	snap, err := s.p.Snapshot(r.Context(), project, machineID, name)
	if err != nil {
		return nil, err
	}
	s.metrics.Operation("snapshot")
	s.events.Publish(r.Context(), "io.kryton.snapshot.created", "snapshots/"+snap.ID, map[string]any{"project": project, "machineId": snap.MachineID, "snapshotId": snap.ID, "name": snap.Name})
	return snap, nil
}

func (s *Server) snapshotMachine(w http.ResponseWriter, r *http.Request) {
	project, ok := s.requireProject(w, r, auth.Operator)
	if !ok {
		return
	}
	var req snapshotRequest
	if r.ContentLength > 0 {
		if err := decodeJSON(w, r, &req); err != nil {
			s.badRequest(w, r, err.Error())
			return
		}
	}
	snap, err := s.snapshotOne(r, project, r.PathValue("id"), req.Name)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	jsonResponse(w, http.StatusCreated, snap)
}

func (s *Server) listSnapshots(w http.ResponseWriter, r *http.Request) {
	project, ok := s.requireProject(w, r, auth.Viewer)
	if !ok {
		return
	}
	items, err := s.p.ListSnapshots(r.Context(), project, r.PathValue("id"))
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	if items == nil {
		items = []model.Snapshot{}
	}
	jsonResponse(w, http.StatusOK, listResponse[model.Snapshot]{Items: items})
}

func (s *Server) restoreSnapshot(w http.ResponseWriter, r *http.Request) {
	project, ok := s.requireProject(w, r, auth.Operator)
	if !ok {
		return
	}
	snap, err := s.p.RestoreSnapshot(r.Context(), project, r.PathValue("id"), r.PathValue("sid"))
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	s.metrics.Operation("snapshot-restore")
	s.events.Publish(r.Context(), "io.kryton.snapshot.restored", "snapshots/"+snap.ID, map[string]any{"project": project, "machineId": snap.MachineID, "snapshotId": snap.ID, "name": snap.Name})
	jsonResponse(w, http.StatusAccepted, snap)
}

func (s *Server) deleteSnapshot(w http.ResponseWriter, r *http.Request) {
	project, ok := s.requireProject(w, r, auth.Operator)
	if !ok {
		return
	}
	sid := r.PathValue("sid")
	if err := s.p.DeleteSnapshot(r.Context(), project, r.PathValue("id"), sid); err != nil {
		s.writeErr(w, r, err)
		return
	}
	s.metrics.Operation("snapshot-delete")
	s.events.Publish(r.Context(), "io.kryton.snapshot.deleted", "snapshots/"+sid, map[string]any{"project": project, "machineId": r.PathValue("id"), "snapshotId": sid})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listEvents(w http.ResponseWriter, r *http.Request) {
	p := auth.FromContext(r.Context())
	limit, ok := s.pageLimit(w, r, 50)
	if !ok {
		return
	}
	f, err := parseEventFilter(r)
	if err != nil {
		s.badRequest(w, r, err.Error())
		return
	}
	all := s.events.List(500)
	visible := make([]events.Event, 0, limit)
	for _, e := range all {
		if s.eventVisible(p, e) && f.match(e) {
			visible = append(visible, e)
			if len(visible) == limit {
				break
			}
		}
	}
	jsonResponse(w, http.StatusOK, listResponse[events.Event]{Items: visible})
}
func (s *Server) streamEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		s.writeAPIError(w, r, http.StatusNotImplemented, "STREAM_UNSUPPORTED", "streaming unsupported")
		return
	}
	f, err := parseEventFilter(r)
	if err != nil {
		s.badRequest(w, r, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	p := auth.FromContext(r.Context())
	ch, cancel := s.events.Subscribe()
	defer cancel()
	_, _ = fmt.Fprint(w, ": kryton event stream\n\n")
	flusher.Flush()
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		case e, open := <-ch:
			if !open {
				return
			}
			if !s.eventVisible(p, e) || !f.match(e) {
				continue
			}
			b, _ := json.Marshal(e)
			_, _ = fmt.Fprintf(w, "id: %s\nevent: cloudevent\ndata: %s\n\n", e.ID, b)
			flusher.Flush()
		}
	}
}
func (s *Server) eventVisible(p auth.Principal, e events.Event) bool {
	project, _ := e.Data["project"].(string)
	return project == "" || auth.Can(p, project, auth.Viewer)
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := s.p.Health(ctx); err != nil {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]any{"status": "not-ready", "provider": s.p.Name()})
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"status": "ready", "provider": s.p.Name()})
}

func (s *Server) requireProject(w http.ResponseWriter, r *http.Request, role auth.Role) (string, bool) {
	project := r.URL.Query().Get("project")
	if project == "" {
		project = s.defaultProject
	}
	if strings.Contains(r.URL.Path, "/machines/") {
		auditNote(r.Context(), project, r.PathValue("id"))
	} else {
		auditNote(r.Context(), project, "")
	}
	if !s.projectConfigured(project) {
		s.badRequest(w, r, "project is not configured")
		return "", false
	}
	if !auth.Can(auth.FromContext(r.Context()), project, role) {
		s.forbidden(w, r)
		return "", false
	}
	return project, true
}
func (s *Server) projectConfigured(project string) bool {
	for _, p := range s.projects {
		if p == project {
			return true
		}
	}
	return false
}

func (s *Server) writeErr(w http.ResponseWriter, r *http.Request, err error) {
	c := classifyError(err)
	if c.Status >= 500 {
		s.log.Error("request failed", "request_id", requestID(r.Context()), "code", c.Code, "error", err)
	} else {
		s.log.Info("request rejected", "request_id", requestID(r.Context()), "code", c.Code, "error", err)
	}
	s.writeAPIError(w, r, c.Status, c.Code, c.Message, c.Hint)
}
func (s *Server) badRequest(w http.ResponseWriter, r *http.Request, msg string) {
	s.writeAPIError(w, r, http.StatusBadRequest, "INVALID_REQUEST", msg, "Correct the request fields and retry.")
}
func (s *Server) forbidden(w http.ResponseWriter, r *http.Request) {
	s.writeAPIError(w, r, http.StatusForbidden, "FORBIDDEN", "you do not have access to this project or operation", "Use an API key or identity with Operator access to this project.")
}
func (s *Server) writeAPIError(w http.ResponseWriter, r *http.Request, status int, code, msg string, hint ...string) {
	ae := APIError{Code: code, Message: msg, RequestID: requestID(r.Context())}
	if len(hint) > 0 {
		ae.Hint = strings.TrimSpace(hint[0])
	}
	jsonResponse(w, status, errorEnvelope{Error: ae})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("request body must contain one JSON object")
	}
	return nil
}
func jsonResponse(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if status != http.StatusNoContent {
		_ = json.NewEncoder(w).Encode(v)
	}
}
