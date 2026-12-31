package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"starline/internal/apply"
	"starline/internal/assets"
	"starline/internal/autostart"
	"starline/internal/cfgcheck"
	"starline/internal/collector"
	"starline/internal/config"
	"starline/internal/events"
	"starline/internal/kernel"
	"starline/internal/logging"
	"starline/internal/mihomo"
	"starline/internal/nodes"
	"starline/internal/probe"
	"starline/internal/profile"
	"starline/internal/redact"
	"starline/internal/rules"
	"starline/internal/secret"
	"starline/internal/store"
	"starline/internal/svcmgr"
	"starline/internal/sysproxy"
)

// ServerOptions configures HTTP control-plane authentication and CORS behavior.
type ServerOptions struct {
	// AuthToken is the Bearer token accepted for CLI/agent API requests.
	// If empty, a 32-byte cryptographically random hex token is generated at startup.
	AuthToken string
	// AllowDevCORS enables CORS headers for the local Vite dev server (port 5173).
	AllowDevCORS bool
}

// Deps bundles optional Phase 1 dependencies for NewServerWithDeps.
type Deps struct {
	Store                *store.Store
	Tracker              *collector.ConnTracker
	Proxies              *collector.ProxyPoller
	ProbeRunner          *probe.Runner
	WebDistDir           string
	WebFS                fs.FS
	Mihomo               *mihomo.Client
	MihomoURL            string
	Kernel               kernel.Manager
	Logs                 *logging.Manager
	PolicyMeta           *config.PolicyMeta
	RepoRules            []string
	RuleMatcher          *rules.Matcher
	Checker              *cfgcheck.Checker
	Profile              *config.Profile
	ProfileLoaded        bool
	SysProxy             *sysproxy.Manager
	Assets               *assets.Manager
	Fetcher              *profile.Fetcher
	DataDir              string
	MihomoExePath        string
	ConfigDir            string
	ServiceAvailable     *bool
	ServiceAvailableFn   func() bool
	SetServiceAvailable  func(bool)
	KernelUpgrader       KernelUpgrader
	UWPExempter          UWPExempter
	Portable             bool
	ServiceInstaller     ServiceInstaller
	ServiceConnectFn     func(ctx context.Context) (bool, error)
	ServiceDisconnectFn  func(ctx context.Context)
	ServicePollTimeout   time.Duration
	ServicePollInterval  time.Duration
	Autostart            AutostartManager
	ProfileScheduler     ProfileScheduler
	ExePath              string
	EventBus             *events.Bus
	Apply                *apply.Coordinator
	RoutingMode          func() string
	SetRoutingMode       func(string)
	SetLogStreamLevel    func(string)
	RefreshCollectors    func(ctx context.Context)
	PublishSysProxyState func(sysproxy.Status)
	Options              ServerOptions
}

// ServiceInstaller abstracts one-click elevated service installation and binary checks.
// *svcmgr.Manager satisfies this interface directly.
type ServiceInstaller interface {
	BinaryStatus(dataDir string) svcmgr.BinaryInfo
	Install(ctx context.Context, opts svcmgr.InstallOptions) error
	Uninstall(ctx context.Context) error
}

// AutostartManager abstracts launch-at-login persistence.
// *autostart.Manager satisfies this interface directly.
type AutostartManager interface {
	Status() (autostart.Status, error)
	SetEnabled(enabled bool, exePath string) error
}

// ProfileScheduler abstracts dynamic toggling of background subscription refreshes.
// *profile.Scheduler satisfies this interface directly.
type ProfileScheduler interface {
	Enabled() bool
	SetEnabled(enabled bool)
}

type Server struct {
	startedAt              time.Time
	csrfToken              string
	authToken              string
	allowDevCORS           bool
	store                  *store.Store
	tracker                *collector.ConnTracker
	proxies                *collector.ProxyPoller
	probeRun               *probe.Runner
	mihomo                 *mihomo.Client
	mihomoURL              string
	kernel                 kernel.Manager
	logs                   *logging.Manager
	policyMeta             atomic.Pointer[config.PolicyMeta]
	repoRules              []string
	ruleMatcher            *rules.Matcher
	checker                *cfgcheck.Checker
	profile                config.Profile
	profileLoaded          bool
	sysProxy               *sysproxy.Manager
	assets                 *assets.Manager
	fetcher                *profile.Fetcher
	dataDir                string
	mihomoExePath          string
	installMu              sync.Mutex
	installCore            coreInstaller
	configDir              string
	tunMu                  sync.Mutex
	serviceAvailMu         sync.RWMutex
	serviceAvailSet        bool
	serviceAvailable       bool
	serviceAvailableFn     func() bool
	setServiceAvailableFn  func(bool)
	kernelUpgrader         KernelUpgrader
	uwpExempter            UWPExempter
	portable               bool
	serviceInstaller       ServiceInstaller
	serviceConnectFn       func(ctx context.Context) (bool, error)
	serviceDisconnectFn    func(ctx context.Context)
	servicePollTimeout     time.Duration
	servicePollInterval    time.Duration
	autostart              AutostartManager
	profileScheduler       ProfileScheduler
	exePath                string
	events                 *events.Bus
	apply                  *apply.Coordinator
	routingModeFn          func() string
	setRoutingModeFn       func(string)
	setLogStreamLevelFn    func(string)
	refreshCollectorsFn    func(ctx context.Context)
	publishSysProxyStateFn func(sysproxy.Status)
	webDistDir             string
	webFS                  fs.FS
	mux                    *http.ServeMux

	proxyURLMu sync.RWMutex
	proxyURL   string

	protectFn   func([]byte) ([]byte, error)
	unprotectFn func([]byte) ([]byte, error)

	liveTargetsMu  sync.Mutex
	liveTargets    map[string]bool
	liveTargetsExp time.Time
	routingHistory routingHistoryCache

	profileMetaMu    sync.Mutex
	profileMetaCache map[string]profileMetaCacheEntry
	globalRulesRev   atomic.Uint64

	quickProbeOverrides map[string]string // test-only URL overrides for whitelisted presets
}

func NewServer(
	st *store.Store,
	tracker *collector.ConnTracker,
	proxies *collector.ProxyPoller,
	probeRun *probe.Runner,
	webDistDir string,
) *Server {
	return NewServerWithDeps(Deps{
		Store:       st,
		Tracker:     tracker,
		Proxies:     proxies,
		ProbeRunner: probeRun,
		WebDistDir:  webDistDir,
	})
}

func NewServerWithDeps(deps Deps) *Server {
	var prof config.Profile
	if deps.Profile != nil {
		prof = *deps.Profile
	}
	authToken := strings.TrimSpace(deps.Options.AuthToken)
	if authToken == "" {
		authToken = generateAuthToken()
	}
	applyCoord := deps.Apply
	if applyCoord == nil {
		applyCoord = apply.NewCoordinator(deps.EventBus)
	}
	s := &Server{
		startedAt:              time.Now().UTC(),
		csrfToken:              generateCSRFToken(),
		authToken:              authToken,
		allowDevCORS:           deps.Options.AllowDevCORS,
		store:                  deps.Store,
		tracker:                deps.Tracker,
		proxies:                deps.Proxies,
		probeRun:               deps.ProbeRunner,
		mihomo:                 deps.Mihomo,
		mihomoURL:              deps.MihomoURL,
		kernel:                 deps.Kernel,
		logs:                   deps.Logs,
		repoRules:              deps.RepoRules,
		ruleMatcher:            deps.RuleMatcher,
		checker:                deps.Checker,
		profile:                prof,
		profileLoaded:          deps.ProfileLoaded,
		sysProxy:               deps.SysProxy,
		assets:                 deps.Assets,
		fetcher:                deps.Fetcher,
		dataDir:                deps.DataDir,
		mihomoExePath:          strings.TrimSpace(deps.MihomoExePath),
		installCore:            platformInstaller(),
		configDir:              deps.ConfigDir,
		kernelUpgrader:         deps.KernelUpgrader,
		uwpExempter:            deps.UWPExempter,
		portable:               deps.Portable,
		serviceInstaller:       deps.ServiceInstaller,
		serviceConnectFn:       deps.ServiceConnectFn,
		serviceDisconnectFn:    deps.ServiceDisconnectFn,
		servicePollTimeout:     deps.ServicePollTimeout,
		servicePollInterval:    deps.ServicePollInterval,
		autostart:              deps.Autostart,
		profileScheduler:       deps.ProfileScheduler,
		exePath:                deps.ExePath,
		events:                 deps.EventBus,
		apply:                  applyCoord,
		routingModeFn:          deps.RoutingMode,
		setRoutingModeFn:       deps.SetRoutingMode,
		setLogStreamLevelFn:    deps.SetLogStreamLevel,
		refreshCollectorsFn:    deps.RefreshCollectors,
		publishSysProxyStateFn: deps.PublishSysProxyState,
		serviceAvailableFn:     deps.ServiceAvailableFn,
		setServiceAvailableFn:  deps.SetServiceAvailable,
		webDistDir:             deps.WebDistDir,
		webFS:                  deps.WebFS,
		protectFn:              secret.Protect,
		unprotectFn:            secret.Unprotect,
		mux:                    http.NewServeMux(),
	}
	if deps.PolicyMeta != nil {
		s.policyMeta.Store(deps.PolicyMeta)
	} else {
		s.reloadPolicyMeta()
	}
	if deps.ServiceAvailable != nil {
		s.serviceAvailSet = true
		s.serviceAvailable = *deps.ServiceAvailable
	}
	if s.fetcher == nil {
		s.fetcher = profile.NewFetcher(defaultFetcherOptions(), profile.DefaultMaxBodyBytes)
	}
	if s.kernel != nil {
		s.proxyURL = s.kernel.ProxyURL()
	}
	if s.mihomo == nil && s.kernel != nil {
		s.mihomo = s.kernel.Client()
	}
	s.routes()
	return s
}

// AuthToken returns the active Bearer token for CLI/agent authentication.
func (s *Server) AuthToken() string {
	return s.authToken
}

func (s *Server) Handler() http.Handler {
	return s.withSecurity(s.mux)
}

func (s *Server) publishEvent(eventType string, data any) {
	if s.events != nil {
		s.events.Publish(eventType, data)
	}
}

func (s *Server) routes() {
	// Session / CSRF
	s.mux.HandleFunc("GET /api/session", s.handleSession)

	// Domain events SSE stream
	s.mux.HandleFunc("GET /api/events", s.handleEventsStream)

	// Existing 10 read/probe endpoints (backward compatible)
	s.mux.HandleFunc("GET /api/doctor", s.handleDoctor)
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/overview", s.handleOverview)
	s.mux.HandleFunc("GET /api/active", s.handleActive)
	s.mux.HandleFunc("GET /api/sessions", s.handleSessions)
	s.mux.HandleFunc("GET /api/histogram", s.handleHistogram)
	s.mux.HandleFunc("GET /api/timeline", s.handleTimeline)
	s.mux.HandleFunc("GET /api/reliability", s.handleReliability)
	s.mux.HandleFunc("GET /api/proxies", s.handleProxies)
	s.mux.HandleFunc("POST /api/probe/idle", s.handleCreateProbe)
	s.mux.HandleFunc("POST /api/probe/quick", s.handleQuickProbe)
	s.mux.HandleFunc("GET /api/probes", s.handleListProbes)

	// Phase 1 control-plane & observability endpoints (Go 1.25 ServeMux patterns)
	s.mux.HandleFunc("GET /api/routing", s.handleRouting)
	s.mux.HandleFunc("POST /api/proxies/delay", s.handleProxyDelay)
	s.mux.HandleFunc("PUT /api/proxies/{group}", s.handleSwitchProxy)
	s.mux.HandleFunc("DELETE /api/proxies/{group}/fixed", s.handleUnpinProxy)
	s.mux.HandleFunc("POST /api/connections/close", s.handleCloseConnectionsBulk)
	s.mux.HandleFunc("DELETE /api/connections/{id}", s.handleCloseConnection)
	s.mux.HandleFunc("GET /api/config/runtime", s.handleRuntimeConfig)
	s.mux.HandleFunc("GET /api/profile/discover", s.handleProfileDiscover)
	s.mux.HandleFunc("POST /api/config/check", s.handleConfigCheck)
	s.mux.HandleFunc("POST /api/config/publish", s.handleConfigPublish)
	s.mux.HandleFunc("PUT /api/mode", s.handleSetMode)
	s.mux.HandleFunc("GET /api/rules", s.handleRules)
	s.mux.HandleFunc("GET /api/usage", s.handleUsage)
	s.mux.HandleFunc("GET /api/diagnostics/network", s.handleNetworkDiagnosis)
	s.mux.HandleFunc("GET /api/diagnostics/anomalies", s.handleNetworkDiagnosis)
	s.mux.HandleFunc("GET /api/diagnostics/service", s.handleServiceDiagnosis)
	s.mux.HandleFunc("GET /api/assignments", s.handleAssignments)
	s.mux.HandleFunc("POST /api/assignments/preview", s.handleAssignmentChange(false))
	s.mux.HandleFunc("POST /api/assignments/apply", s.handleAssignmentChange(true))
	s.mux.HandleFunc("GET /api/websites", s.handleAssignments)
	s.mux.HandleFunc("POST /api/websites/preview", s.handleAssignmentChange(false))
	s.mux.HandleFunc("POST /api/websites/apply", s.handleAssignmentChange(true))
	s.mux.HandleFunc("GET /api/rules/stack", s.handleGetRuleStack)
	s.mux.HandleFunc("PUT /api/rules/global", s.handlePutGlobalRules)
	s.mux.HandleFunc("POST /api/rules/global/repair", s.handleRepairGlobalRules)
	s.mux.HandleFunc("PUT /api/rules/template", s.handlePutRuleTemplate)
	s.mux.HandleFunc("GET /api/rules/match", s.handleRulesMatch)
	s.mux.HandleFunc("GET /api/providers/proxies", s.handleProxyProviders)
	s.mux.HandleFunc("POST /api/providers/proxies/{name}/refresh", s.handleRefreshProxyProvider)
	s.mux.HandleFunc("POST /api/providers/rules/{name}/refresh", s.handleRefreshRuleProvider)
	s.mux.HandleFunc("POST /api/cache/flush", s.handleFlushCache)
	s.mux.HandleFunc("GET /api/logs", s.handleLogs)
	s.mux.HandleFunc("GET /api/logs/summary", s.handleLogSummary)
	s.mux.HandleFunc("GET /api/logs/stream", s.handleLogsStream)
	s.mux.HandleFunc("PUT /api/system/log-level", s.handleSetLogLevel)
	s.mux.HandleFunc("POST /api/system/cleanup", s.handleSystemCleanup)
	s.mux.HandleFunc("GET /api/settings/detection", s.handleGetDetectionSettings)
	s.mux.HandleFunc("PUT /api/settings/detection", s.handlePutDetectionSettings)
	s.mux.HandleFunc("DELETE /api/settings/detection", s.handleDeleteDetectionSettings)
	s.mux.HandleFunc("GET /api/settings/automation", s.handleGetAutomationSettings)
	s.mux.HandleFunc("PUT /api/settings/automation", s.handlePutAutomationSettings)

	// P2-A managed VPN control-plane endpoints (all protected by withSecurity Bearer/Cookie+CSRF middleware)
	s.mux.HandleFunc("GET /api/profiles", s.handleListProfiles)
	s.mux.HandleFunc("POST /api/profiles", s.handleCreateProfile)
	s.mux.HandleFunc("GET /api/profiles/migration/sources", s.handleMigrationSources)
	s.mux.HandleFunc("POST /api/profiles/migration/preview", s.handleMigrationPreview)
	s.mux.HandleFunc("POST /api/profiles/migration/import", s.handleMigrationImport)
	s.mux.HandleFunc("GET /api/profiles/detect-clash", s.handleDetectClashPaths)
	s.mux.HandleFunc("POST /api/profiles/import-clash", s.handleImportClashProfile)
	s.mux.HandleFunc("GET /api/profiles/{id}", s.handleGetProfile)
	s.mux.HandleFunc("PUT /api/profiles/{id}", s.handleUpdateProfile)
	s.mux.HandleFunc("DELETE /api/profiles/{id}", s.handleDeleteProfile)
	s.mux.HandleFunc("POST /api/profiles/{id}/activate", s.handleActivateProfile)
	s.mux.HandleFunc("POST /api/profiles/{id}/refresh", s.handleRefreshProfile)
	s.mux.HandleFunc("GET /api/profiles/{id}/overrides", s.handleGetProfileOverrides)
	s.mux.HandleFunc("PUT /api/profiles/{id}/overrides", s.handlePutProfileOverrides)
	s.mux.HandleFunc("POST /api/profiles/{id}/compile-preview", s.handleCompilePreview)
	s.mux.HandleFunc("POST /api/profiles/active/quick-rule", s.handleQuickRule)

	// Custom theme CSS & local safe assets
	s.mux.HandleFunc("GET /api/theme/status", s.handleThemeStatus)
	s.mux.HandleFunc("GET /api/theme/custom.css", s.handleGetCustomCSS)
	s.mux.HandleFunc("PUT /api/theme/custom.css", s.handlePutCustomCSS)
	s.mux.HandleFunc("DELETE /api/theme/custom.css", s.handleDeleteCustomCSS)
	s.mux.HandleFunc("GET /api/theme/assets/{name}", s.handleGetThemeAsset)
	s.mux.HandleFunc("POST /api/theme/assets", s.handleUploadThemeAsset)
	s.mux.HandleFunc("DELETE /api/theme/assets/{name}", s.handleDeleteThemeAsset)

	s.mux.HandleFunc("GET /api/kernel/setup", s.handleKernelSetup)
	s.mux.HandleFunc("POST /api/kernel/install", s.handleKernelInstall)
	s.mux.HandleFunc("GET /api/kernel/status", s.handleKernelStatus)
	s.mux.HandleFunc("POST /api/kernel/start", s.handleKernelStart)
	s.mux.HandleFunc("POST /api/kernel/stop", s.handleKernelStop)
	s.mux.HandleFunc("POST /api/kernel/restart", s.handleKernelRestart)
	s.mux.HandleFunc("POST /api/kernel/reload", s.handleKernelReload)
	s.mux.HandleFunc("POST /api/kernel/switch-port", s.handleKernelSwitchPort)
	s.mux.HandleFunc("POST /api/kernel/restore-preferred-port", s.handleKernelRestorePreferredPort)

	s.mux.HandleFunc("GET /api/sysproxy", s.handleGetSysProxy)
	s.mux.HandleFunc("POST /api/sysproxy", s.handlePostSysProxy)
	s.mux.HandleFunc("POST /api/network/recover", s.handleNetworkRecover)

	s.mux.HandleFunc("POST /api/rollback", s.handleRollback)
	s.mux.HandleFunc("POST /api/diag/export", s.handleDiagExport)

	s.mux.HandleFunc("GET /api/assets/status", s.handleGetAssetsStatus)
	s.mux.HandleFunc("POST /api/assets/sync", s.handleSyncAssets)

	// P2-B privileged service, TUN, signed kernel upgrade, and UWP exemption endpoints
	s.mux.HandleFunc("GET /api/coexistence/status", s.handleCoexistenceStatus)
	s.mux.HandleFunc("GET /api/service/status", s.handleServiceStatus)
	s.mux.HandleFunc("POST /api/service/install", s.requireServiceMode(s.handleServiceInstall))
	s.mux.HandleFunc("POST /api/service/uninstall", s.requireServiceMode(s.handleServiceUninstall))
	s.mux.HandleFunc("POST /api/service/reconnect", s.requireServiceMode(s.handleServiceReconnect))
	s.mux.HandleFunc("POST /api/tun", s.requireServiceMode(s.handleSetTUN))
	s.mux.HandleFunc("POST /api/kernel/upgrade", s.requireServiceMode(s.handleKernelUpgrade))
	s.mux.HandleFunc("POST /api/uwp/exempt", s.requireServiceMode(s.handleUWPExempt))

	// SPA / static assets
	s.mux.HandleFunc("/", s.handleStatic)
}

func (s *Server) isMihomoConnected(ctx context.Context) bool {
	if s.tracker != nil && s.tracker.Connected() {
		return true
	}
	if s.kernel != nil && s.kernel.Client() != nil {
		cctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
		defer cancel()
		if st, err := s.kernel.Status(cctx); err == nil && st.Connected {
			return true
		}
	}
	return false
}

type trackerDropReporter interface {
	DroppedStats() (batches, rows int64)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if authKindFromRequest(r) == authNone {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	count, _ := s.store.SampleCount(r.Context())
	var upBps, downBps int64
	var droppedBatches, droppedRows int64
	if s.tracker != nil {
		upBps, downBps = s.tracker.CurrentRate(time.Now().UTC())
		if rep, ok := any(s.tracker).(trackerDropReporter); ok {
			droppedBatches, droppedRows = rep.DroppedStats()
		}
	}
	var logDropped uint64
	if s.logs != nil {
		logDropped = s.logs.DroppedCount()
	}
	var eventBusDropped uint64
	if s.events != nil {
		eventBusDropped = s.events.TotalDropped()
	}
	resp := HealthResponse{
		ProbeRunning:            s.probeRun.Running(),
		OK:                      true,
		MihomoConnected:         s.isMihomoConnected(r.Context()),
		DBPath:                  s.store.Path(),
		UptimeS:                 int64(time.Since(s.startedAt).Seconds()),
		SampleCount:             count,
		Version:                 config.Version,
		CurrentUpBps:            upBps,
		CurrentDownBps:          downBps,
		CollectorDroppedBatches: droppedBatches,
		CollectorDroppedRows:    droppedRows,
		LogDroppedCount:         logDropped,
		EventBusDropped:         eventBusDropped,
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	winLabel, dur, err := parseWindowStrict(r.URL.Query().Get("window"), "24h", 24*time.Hour)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	now := time.Now().UTC()
	since := now.Add(-dur)
	ctx := r.Context()
	det := s.effectiveDetection(ctx).Effective

	nowLocal := now.Local()
	todayStart := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, nowLocal.Location()).UTC()
	overview, err := s.store.QueryDashboardOverview(ctx, since, todayStart, det)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	stats, todayStats := overview.Window, overview.Today
	var active collector.ActiveSummary
	var upBps, downBps int64
	if s.tracker != nil {
		active = s.tracker.ActiveSummary(now)
		upBps, downBps = s.tracker.CurrentRate(now)
	}
	var kernelUp, kernelDown *int64
	var kernelObservedAt, epochObservedAt *string
	if k := active.Kernel; !k.ObservedAt.IsZero() {
		sampled, epoch := store.FormatTime(k.ObservedAt), store.FormatTime(k.EpochObservedAt)
		kernelUp, kernelDown = &k.UpBytes, &k.DownBytes
		kernelObservedAt, epochObservedAt = &sampled, &epoch
	}
	longestAI := max(stats.LongestAIDurationMS, active.LongestAIDurationMS)

	// Soft-sort: profile priority groups first, then business -> infra -> pool, then alphabetically.
	proxyMap := s.proxies.Snapshot()
	groupMetaMap, nodeMetaMap, _ := s.proxyMetaMap()
	graph := s.buildGroupGraph(ctx, proxyMap, groupMetaMap, nodeMetaMap)
	groupNames := s.sortedGroupNamesWithGraph(proxyMap, groupMetaMap, &graph, true)

	chains := make([]ChainSummary, 0, len(groupNames))
	var fastest *FastestBusinessGroup
	bizCount := 0
	bizAliveCount := 0
	for _, g := range groupNames {
		chains = append(chains, ChainSummary{
			Group: g,
			Chain: mihomo.ResolveChain(proxyMap, g),
		})
		info := proxyMap[g]
		gm := groupMetaMap[g]
		hasProvider := len(gm.Use) > 0 || info.ProviderName != ""
		if graph.tier(g, info.Type, hasProvider) == "business" {
			bizCount++
			if info.Alive {
				bizAliveCount++
				delay := latestDelayFromProxy(proxyMap, g)
				if delay > 0 && delay < delayTimeoutCutoffMS {
					if fastest == nil || delay < fastest.DelayMS {
						fastest = &FastestBusinessGroup{
							Name:    g,
							Now:     info.Now,
							DelayMS: delay,
							Alive:   info.Alive,
						}
					}
				}
			}
		}
	}

	mihomoConnected := s.isMihomoConnected(ctx)
	hasSessions, _ := s.store.HasAnySessions(ctx)
	hasProbes, _ := s.store.HasAnyProbes(ctx)
	mixedProxyURL := s.resolveMixedProxyURL(ctx)

	todayCliffs := todayStats.AnomalyDropCount
	quickHealth := "ok"
	switch {
	case !mihomoConnected:
		quickHealth = "offline"
	case bizCount > 0 && bizAliveCount == 0:
		quickHealth = "err"
	case (bizCount > 0 && bizAliveCount < bizCount) || todayCliffs > 0 || (fastest != nil && fastest.DelayMS >= det.DelayWarnMS):
		quickHealth = "warn"
	}

	writeJSON(w, http.StatusOK, OverviewResponse{
		ActiveCount:                active.Count,
		ClosedCount:                stats.ClosedCount,
		CliffDropCount:             stats.AnomalyDropCount,
		AnomalyDropCount:           stats.AnomalyDropCount,
		IdleRecycleCount:           stats.IdleRecycleCount,
		SuspectedTimeoutCount:      stats.SuspectedTimeoutCount,
		AgyRetryCount:              stats.AgyRetryCount,
		LongestAIDurationMS:        longestAI,
		CurrentChains:              chains,
		Window:                     winLabel,
		TodayUpBytes:               overview.TodayUpBytes + active.UpBytes,
		TodayDownBytes:             overview.TodayDownBytes + active.DownBytes,
		TodayTransportUpBytes:      overview.TodayTransportUpBytes + active.TransportUpBytes,
		TodayTransportDownBytes:    overview.TodayTransportDownBytes + active.TransportDownBytes,
		KernelUpBytes:              kernelUp,
		KernelDownBytes:            kernelDown,
		KernelCountersObservedAt:   kernelObservedAt,
		KernelEpochObservedAt:      epochObservedAt,
		TodayClosedCount:           todayStats.ClosedCount,
		TodayCliffDropCount:        todayStats.AnomalyDropCount,
		TodayAnomalyDropCount:      todayStats.AnomalyDropCount,
		TodayIdleRecycleCount:      todayStats.IdleRecycleCount,
		TodaySuspectedTimeoutCount: todayStats.SuspectedTimeoutCount,
		CurrentUpBps:               upBps,
		CurrentDownBps:             downBps,
		Onboarding: OnboardingStatus{
			MihomoConnected: mihomoConnected,
			ProfileLoaded:   s.profileLoaded,
			HasSessions:     hasSessions,
			HasProbes:       hasProbes,
			ControllerURL:   redact.Text(s.mihomoURL),
			MixedProxyURL:   mixedProxyURL,
		},
		QuickHealth:          quickHealth,
		FastestBusinessGroup: fastest,
	})
}

func (s *Server) handleActive(w http.ResponseWriter, r *http.Request) {
	active := s.tracker.Active(time.Now().UTC())
	out := make([]ActiveConnectionDTO, 0, len(active))
	for _, c := range active {
		chain := c.Chain
		if chain == nil {
			chain = []string{}
		}
		out = append(out, ActiveConnectionDTO{
			ID:          c.ID,
			Host:        c.Host,
			DstIP:       c.DstIP,
			DstPort:     c.DstPort,
			Network:     c.Network,
			Process:     c.Process,
			Rule:        c.Rule,
			RulePayload: c.RulePayload,
			Chain:       chain,
			OpenTS:      store.FormatTime(c.OpenTS),
			DurationMS:  c.DurationMS,
			IdleMS:      c.IdleMS,
			UpBytes:     c.UpBytes,
			DownBytes:   c.DownBytes,
			IsTransport: c.IsTransport,
		})
	}
	writeJSON(w, http.StatusOK, ActiveResponse{Connections: out})
}

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	_, dur, err := parseWindowStrict(q.Get("window"), "24h", 24*time.Hour)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	limit, err := parseLimitStrict(q.Get("limit"), 200, 1000)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	cliffStr := strings.ToLower(strings.TrimSpace(q.Get("cliff_only")))
	cliffOnly := cliffStr == "1" || cliffStr == "true" || cliffStr == "yes"
	scope := strings.ToLower(strings.TrimSpace(q.Get("scope")))

	det := s.effectiveDetection(r.Context()).Effective
	filter := store.SessionFilter{
		Since:     time.Now().UTC().Add(-dur),
		Host:      q.Get("host"),
		Chain:     q.Get("chain"),
		Scope:     scope,
		CliffOnly: cliffOnly,
		Limit:     limit,
	}
	res, err := s.store.QuerySessionsWithDetection(r.Context(), filter, det)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]SessionDTO, 0, len(res.Items))
	for _, item := range res.Items {
		cs := item.Session
		cls := item.Class
		out = append(out, SessionDTO{
			ID:                cs.ID,
			ConnID:            cs.ConnID,
			Host:              cs.Host,
			DstIP:             cs.DstIP,
			DstPort:           cs.DstPort,
			Network:           cs.Network,
			Process:           processBasename(cs.Process),
			Rule:              cs.Rule,
			RulePayload:       cs.RulePayload,
			Chain:             cs.Chain,
			OpenTS:            store.FormatTime(cs.OpenTS),
			CloseTS:           store.FormatTime(cs.CloseTS),
			DurationMS:        cs.DurationMS,
			LastActiveTS:      store.FormatTime(cs.LastActiveTS),
			IdleBeforeCloseMS: cs.IdleBeforeCloseMS,
			UpBytes:           cs.UpBytes,
			DownBytes:         cs.DownBytes,
			IsTransport:       cs.IsTransport,
			CliffBucket:       cs.CliffBucket,
			CloseReason:       cls.CloseReason,
			CorrelatedError:   cls.CorrelatedError,
			MatchedWindowS:    cls.MatchedWindowS,
		})
	}
	writeJSON(w, http.StatusOK, SessionsResponse{
		Sessions:              out,
		TotalCount:            res.TotalCount,
		AnomalyDropCount:      res.AnomalyDropCount,
		IdleRecycleCount:      res.IdleRecycleCount,
		SuspectedTimeoutCount: res.SuspectedTimeoutCount,
	})
}

func (s *Server) handleHistogram(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	_, dur, err := parseWindowStrict(q.Get("window"), "24h", 24*time.Hour)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	scope := strings.ToLower(strings.TrimSpace(q.Get("scope")))
	det := s.effectiveDetection(r.Context()).Effective
	bins, err := s.store.QueryHistogramWithDetection(r.Context(), time.Now().UTC().Add(-dur), q.Get("host"), scope, det)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]HistogramBucket, 0, len(bins))
	for _, b := range bins {
		out = append(out, HistogramBucket{
			Label:                 b.Label,
			MinS:                  b.MinS,
			MaxS:                  b.MaxS,
			Count:                 b.Count,
			CliffDanger:           b.CliffDanger,
			BandKind:              b.BandKind,
			AnomalyCount:          b.AnomalyCount,
			RecycleCount:          b.RecycleCount,
			SuspectedTimeoutCount: b.SuspectedTimeoutCount,
		})
	}
	writeJSON(w, http.StatusOK, HistogramResponse{Buckets: out})
}

func (s *Server) handleTimeline(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	_, dur, err := parseWindowStrict(q.Get("window"), "6h", 6*time.Hour)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	limit, err := parseLimitStrict(q.Get("limit"), 200, 500)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	host := strings.TrimSpace(q.Get("host"))
	scope := strings.ToLower(strings.TrimSpace(q.Get("scope")))
	processFilter := strings.TrimSpace(q.Get("process"))

	var minSPtr, maxSPtr *int
	if raw := strings.TrimSpace(q.Get("min_s")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			writeError(w, http.StatusBadRequest, "invalid min_s parameter")
			return
		}
		minSPtr = &v
	}
	if raw := strings.TrimSpace(q.Get("max_s")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			writeError(w, http.StatusBadRequest, "invalid max_s parameter")
			return
		}
		maxSPtr = &v
	}
	if minSPtr != nil && maxSPtr != nil && *maxSPtr < *minSPtr {
		writeError(w, http.StatusBadRequest, "max_s must be greater than or equal to min_s")
		return
	}
	filtered := processFilter != "" || minSPtr != nil || maxSPtr != nil
	since := time.Now().UTC().Add(-dur)

	events := make([]TimelineEvent, 0)
	det := s.effectiveDetection(r.Context()).Effective

	drops, processes, err := s.store.QueryTimelineDropsFiltered(r.Context(), store.TimelineDropFilter{
		Since:   since,
		Host:    host,
		Scope:   scope,
		Process: processFilter,
		MinS:    minSPtr,
		MaxS:    maxSPtr,
		Limit:   limit,
	}, det)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, item := range drops {
		d := item.Session
		cls := item.Class
		proc := processBasename(d.Process)
		durS := float64(d.DurationMS) / 1000.0
		sev := "info"
		title := fmt.Sprintf("正常关闭 (%.1fs)", durS)
		switch cls.CloseReason {
		case store.CloseReasonAnomalyDrop:
			sev = "error"
			title = fmt.Sprintf("异常中断 %ds（关联报错 · %.1fs）", cls.MatchedWindowS, durS)
		case store.CloseReasonSuspectedTimeout:
			title = fmt.Sprintf("疑似超时 %ds（未关联报错 · %.1fs）", cls.MatchedWindowS, durS)
		case store.CloseReasonIdleRecycle:
			sev = "info"
			title = fmt.Sprintf("空闲回收 %ds (%.1fs)", cls.MatchedWindowS, durS)
		}
		durCopy := d.DurationMS
		idleCopy := d.IdleBeforeCloseMS
		corrCopy := cls.CorrelatedError
		winCopy := cls.MatchedWindowS
		detail := fmt.Sprintf("%s · 空闲 %.1fs 后断开 · ↑%dB ↓%dB", proc, float64(d.IdleBeforeCloseMS)/1000.0, d.UpBytes, d.DownBytes)
		if proc == "" {
			detail = fmt.Sprintf("空闲 %.1fs 后断开 · ↑%dB ↓%dB", float64(d.IdleBeforeCloseMS)/1000.0, d.UpBytes, d.DownBytes)
		}
		displayHost := d.Host
		if displayHost == "" {
			displayHost = "(bare-ip)"
		}
		events = append(events, TimelineEvent{
			ID:              fmt.Sprintf("drop-%d", d.ID),
			ConnID:          d.ConnID,
			TS:              store.FormatTime(d.CloseTS),
			Kind:            "conn_drop",
			Severity:        sev,
			Host:            displayHost,
			Process:         proc,
			Title:           title,
			Detail:          detail,
			Chain:           d.Chain,
			DurationMS:      &durCopy,
			IdleMS:          &idleCopy,
			CloseReason:     cls.CloseReason,
			CorrelatedError: &corrCopy,
			MatchedWindowS:  &winCopy,
			Rule:            d.Rule,
			RulePayload:     d.RulePayload,
		})
	}

	if !filtered {
		agyEvents, err := s.store.QueryAgyEvents(r.Context(), since, host, limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		for _, ev := range agyEvents {
			sev := "warn"
			if strings.Contains(ev.Title, "EOF") || strings.Contains(ev.Title, "timeout") || strings.Contains(ev.Title, "deadline") || ev.Level == "E" {
				sev = "error"
			}
			events = append(events, TimelineEvent{
				ID:       fmt.Sprintf("agy-%d", ev.ID),
				TS:       store.FormatTime(ev.TS),
				Kind:     "agy_retry",
				Severity: sev,
				Host:     ev.Host,
				Title:    ev.Title,
				Detail:   ev.Detail,
			})
		}

		if host == "" {
			switches, err := s.store.QueryProxySwitches(r.Context(), since, limit)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
			for _, sw := range switches {
				events = append(events, TimelineEvent{
					ID:       fmt.Sprintf("sw-%d", sw.ID),
					TS:       store.FormatTime(sw.TS),
					Kind:     "proxy_switch",
					Severity: "info",
					Host:     sw.GroupName,
					Title:    fmt.Sprintf("策略组切换: %s", sw.GroupName),
					Detail:   fmt.Sprintf("%s → %s", sw.FromNode, sw.ToNode),
					Chain:    []string{sw.ToNode, sw.GroupName},
				})
			}
		}
	}

	sort.Slice(events, func(i, j int) bool {
		if events[i].TS != events[j].TS {
			return events[i].TS > events[j].TS
		}
		return events[i].ID > events[j].ID
	})
	if len(events) > limit {
		events = events[:limit]
	}

	writeJSON(w, http.StatusOK, TimelineResponse{Events: events, Processes: processes})
}

func (s *Server) handleReliability(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	_, dur, err := parseWindowStrict(q.Get("window"), "24h", 24*time.Hour)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	scope := strings.ToLower(strings.TrimSpace(q.Get("scope")))
	det := s.effectiveDetection(r.Context()).Effective
	aggs, err := s.store.QueryReliabilityWithDetection(r.Context(), time.Now().UTC().Add(-dur), time.Time{}, scope, det)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	proxyMap := s.proxies.Snapshot()
	out := make([]ReliabilityNode, 0, len(aggs))
	for _, a := range aggs {
		alive := true
		avgDelay := a.AvgDelayMS
		p95Delay := a.P95DelayMS
		if info, ok := proxyMap[a.Name]; ok {
			alive = info.Alive
			if avgDelay == 0 {
				if hist := mihomo.EffectiveHistory(proxyMap, a.Name); len(hist) > 0 {
					vals := make([]int, 0, len(hist))
					var sum int
					for _, h := range hist {
						if h.Delay > 0 {
							vals = append(vals, h.Delay)
							sum += h.Delay
						}
					}
					if len(vals) > 0 {
						sort.Ints(vals)
						avgDelay = math.Round((float64(sum)/float64(len(vals)))*10) / 10
						p95Delay = float64(vals[len(vals)-1])
					}
				}
			}
		}
		out = append(out, ReliabilityNode{
			Name:                a.Name,
			ChainHead:           a.ChainHead,
			ConnCount:           a.ConnCount,
			SurvivalSampleCount: a.SurvivalSampleCount,
			Over60sSurvivalPct:  a.Over60sSurvivalPct,
			LongConnSampleCount: a.LongConnSampleCount,
			LongConnSurvivalPct: a.LongConnSurvivalPct,
			ShortConnCount:      a.ShortConnCount,
			CliffDrops:          a.CliffDrops,
			AnomalyDrops:        a.AnomalyDrops,
			IdleRecycles:        a.IdleRecycles,
			SuspectedTimeouts:   a.SuspectedTimeouts,
			AvgDelayMS:          avgDelay,
			P95DelayMS:          p95Delay,
			UpBytes:             a.UpBytes,
			DownBytes:           a.DownBytes,
			Alive:               alive,
		})
	}
	writeJSON(w, http.StatusOK, ReliabilityResponse{Nodes: out})
}

const (
	maxProxyChainHops        = 16
	maxNodeLabelCacheEntries = 2048
)

type nodeLabelCacheKey struct {
	rawName string
	rawType string
}

var (
	nodeLabelCacheMu sync.Mutex
	nodeLabelCache   = make(map[nodeLabelCacheKey]nodes.ParsedNode, 256)
)

func parseNodeLabelCached(rawName, rawType string) nodes.ParsedNode {
	key := nodeLabelCacheKey{rawName: rawName, rawType: rawType}
	nodeLabelCacheMu.Lock()
	if cached, ok := nodeLabelCache[key]; ok {
		nodeLabelCacheMu.Unlock()
		return cached
	}
	nodeLabelCacheMu.Unlock()

	parsed := nodes.ParseNodeLabel(rawName, rawType)

	nodeLabelCacheMu.Lock()
	if _, exists := nodeLabelCache[key]; !exists && len(nodeLabelCache) >= maxNodeLabelCacheEntries {
		// Evict one arbitrary key. Clearing everything thrashes on sequential scans
		// only slightly larger than the cache.
		for victim := range nodeLabelCache {
			delete(nodeLabelCache, victim)
			break
		}
	}
	nodeLabelCache[key] = parsed
	nodeLabelCacheMu.Unlock()
	return parsed
}

func nodeLabelCacheLen() int {
	nodeLabelCacheMu.Lock()
	defer nodeLabelCacheMu.Unlock()
	return len(nodeLabelCache)
}

func resetNodeLabelCache() {
	nodeLabelCacheMu.Lock()
	clear(nodeLabelCache)
	nodeLabelCacheMu.Unlock()
}

func latestPositiveHistoryDelay(history []mihomo.DelayHistory) int {
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Delay > 0 {
			return history[i].Delay
		}
	}
	return 0
}

func isBuiltinProxy(name, proxyType string) bool {
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS":
		return true
	}
	switch strings.ToLower(strings.TrimSpace(proxyType)) {
	case "direct", "reject", "rejectdrop", "reject-drop", "pass":
		return true
	}
	return false
}

func builtinTypeFallback(name string) string {
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case "DIRECT":
		return "Direct"
	case "REJECT":
		return "Reject"
	case "REJECT-DROP":
		return "RejectDrop"
	case "PASS":
		return "Pass"
	default:
		return ""
	}
}

func resolveProxyChainHops(
	proxyMap map[string]mihomo.ProxyInfo,
	nodeMeta map[string]config.ProxyNodeMeta,
	rootName string,
	rootDelay int,
) (hops []ProxyChainHopDTO, isChained bool, hasDialerChain bool) {
	visited := make(map[string]bool, 8)
	cur := strings.TrimSpace(rootName)
	for cur != "" && len(hops) < maxProxyChainHops {
		if visited[cur] {
			break
		}
		visited[cur] = true

		info, ok := proxyMap[cur]
		nm, hasMeta := nodeMeta[cur]

		nodeType := info.Type
		if nodeType == "" && hasMeta {
			nodeType = nm.Type
		}
		delay := latestPositiveHistoryDelay(info.History)
		alive := info.Alive

		if isBuiltinProxy(cur, nodeType) {
			if nodeType == "" {
				nodeType = builtinTypeFallback(cur)
			}
			if !ok {
				alive = true
			}
			parsed := parseNodeLabelCached(cur, nodeType)
			hops = append(hops, ProxyChainHopDTO{
				Name:        cur,
				Type:        nodeType,
				Kind:        "builtin",
				DelayMS:     delay,
				Alive:       alive,
				Switchable:  false,
				CleanName:   parsed.CleanName,
				ProviderTag: parsed.ProviderTag,
				RegionCode:  parsed.RegionCode,
				Protocol:    parsed.Protocol,
				Multiplier:  parsed.Multiplier,
				IsInfoNode:  parsed.IsInfoNode,
			})
			break
		}

		isGroup := ok && (len(info.All) > 0 || mihomo.IsGroupType(info.Type))
		if isGroup {
			if delay == 0 {
				delay = latestDelayFromProxy(proxyMap, cur)
			}
			parsed := parseNodeLabelCached(cur, nodeType)
			hops = append(hops, ProxyChainHopDTO{
				Name:        cur,
				Type:        nodeType,
				Kind:        "group",
				DelayMS:     delay,
				Alive:       alive,
				Switchable:  true,
				CleanName:   parsed.CleanName,
				ProviderTag: parsed.ProviderTag,
				RegionCode:  parsed.RegionCode,
				Protocol:    parsed.Protocol,
				Multiplier:  parsed.Multiplier,
				IsInfoNode:  parsed.IsInfoNode,
			})
			cur = strings.TrimSpace(info.Now)
			continue
		}

		dp := strings.TrimSpace(info.DialerProxy)
		if dp == "" && hasMeta {
			dp = strings.TrimSpace(nm.DialerProxy)
		}
		if dp != "" {
			parsed := parseNodeLabelCached(cur, nodeType)
			hops = append(hops, ProxyChainHopDTO{
				Name:        cur,
				Type:        nodeType,
				Kind:        "relay_exit",
				DelayMS:     delay,
				Alive:       alive,
				DialerProxy: dp,
				Switchable:  false,
				CleanName:   parsed.CleanName,
				ProviderTag: parsed.ProviderTag,
				RegionCode:  parsed.RegionCode,
				Protocol:    parsed.Protocol,
				Multiplier:  parsed.Multiplier,
				IsInfoNode:  parsed.IsInfoNode,
			})
			cur = dp
			continue
		}

		parsed := parseNodeLabelCached(cur, nodeType)
		hops = append(hops, ProxyChainHopDTO{
			Name:        cur,
			Type:        nodeType,
			Kind:        "leaf",
			DelayMS:     delay,
			Alive:       alive,
			Switchable:  false,
			CleanName:   parsed.CleanName,
			ProviderTag: parsed.ProviderTag,
			RegionCode:  parsed.RegionCode,
			Protocol:    parsed.Protocol,
			Multiplier:  parsed.Multiplier,
			IsInfoNode:  parsed.IsInfoNode,
		})
		break
	}

	// Fill empty group hop delays from the next resolved hop (stopping at relay_exit
	// so upstream pre-proxy latency never bleeds into exit/entry group hops).
	for i := len(hops) - 2; i >= 0; i-- {
		if hops[i].Kind == "group" && hops[i].DelayMS == 0 {
			hops[i].DelayMS = hops[i+1].DelayMS
		}
	}
	if len(hops) > 0 && hops[0].Kind == "group" && hops[0].DelayMS == 0 && rootDelay > 0 {
		hops[0].DelayMS = rootDelay
	}

	hasRelayExit := false
	for _, h := range hops {
		if h.Kind == "relay_exit" {
			hasRelayExit = true
		}
		if h.DialerProxy != "" {
			hasDialerChain = true
		}
	}
	isChained = hasRelayExit || len(hops) >= 3
	return hops, isChained, hasDialerChain
}

func buildProxyMemberMeta(
	proxyMap map[string]mihomo.ProxyInfo,
	nodeMeta map[string]config.ProxyNodeMeta,
	members []string,
	index map[string]*ProxyMemberMetaDTO,
) map[string]*ProxyMemberMetaDTO {
	if len(members) == 0 {
		return nil
	}
	meta := make(map[string]*ProxyMemberMetaDTO, len(members))
	for _, member := range members {
		if cached := index[member]; cached != nil {
			meta[member] = cached
			continue
		}
		m, ok := proxyMap[member]
		nm, hasMeta := nodeMeta[member]

		mType := m.Type
		if mType == "" && hasMeta {
			mType = nm.Type
		}
		if mType == "" {
			mType = builtinTypeFallback(member)
		}
		isGroup := ok && (len(m.All) > 0 || mihomo.IsGroupType(m.Type))
		dp := strings.TrimSpace(m.DialerProxy)
		if dp == "" && hasMeta {
			dp = strings.TrimSpace(nm.DialerProxy)
		}
		alive := m.Alive
		if !ok && isBuiltinProxy(member, mType) {
			alive = true
		}
		delay := latestPositiveHistoryDelay(m.History)
		if delay == 0 && isGroup {
			delay = latestDelayFromProxy(proxyMap, member)
		}
		parsed := parseNodeLabelCached(member, mType)
		meta[member] = &ProxyMemberMetaDTO{
			Type:        mType,
			DelayMS:     delay,
			Alive:       alive,
			IsGroup:     isGroup,
			DialerProxy: dp,
			CleanName:   parsed.CleanName,
			ProviderTag: parsed.ProviderTag,
			RegionCode:  parsed.RegionCode,
			Protocol:    parsed.Protocol,
			Multiplier:  parsed.Multiplier,
			IsInfoNode:  parsed.IsInfoNode,
		}
		index[member] = meta[member]
	}
	return meta
}

func (s *Server) handleProxies(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	compactStr := strings.ToLower(strings.TrimSpace(q.Get("compact")))
	compact := compactStr == "1" || compactStr == "true" || compactStr == "yes"
	groupFilter := strings.TrimSpace(q.Get("group"))

	proxyMap := s.proxies.Snapshot()
	groupMetaMap, nodeMetaMap, storeSelected := s.proxyMetaMap()
	graph := s.buildGroupGraph(r.Context(), proxyMap, groupMetaMap, nodeMetaMap)
	names := s.sortedGroupNamesWithGraph(proxyMap, groupMetaMap, &graph, false)
	if groupFilter != "" {
		filtered := make([]string, 0, 1)
		for _, n := range names {
			if strings.EqualFold(n, groupFilter) {
				filtered = append(filtered, n)
			}
		}
		names = filtered
	}
	det := s.effectiveDetection(r.Context()).Effective

	var batchHist map[string][]store.DelayPoint
	if s.store != nil && len(names) > 0 {
		limit := 60
		if compact {
			limit = 1 // Keep the same latest persisted delay without fetching a sparkline.
		}
		batchHist, _ = s.store.QueryProxyHistoryBatch(r.Context(), names, limit)
	}

	memberIndex := make(map[string]*ProxyMemberMetaDTO)
	groups := make([]ProxyGroupDTO, 0, len(names))
	for _, name := range names {
		info := proxyMap[name]
		all := info.All
		if all == nil {
			all = []string{}
		}
		var hist []ProxyHistoryPoint
		delay := 0
		if compact {
			delay = latestMergedDelay(proxyMap, name, batchHist[name])
		} else {
			hist = mergeProxyHistory(proxyMap, name, batchHist[name])
			if len(hist) > 0 {
				delay = hist[len(hist)-1].Delay
			}
		}
		gm := groupMetaMap[name]
		hasProviderUse := len(gm.Use) > 0 || info.ProviderName != ""
		delayHealth := classifyDelayHealthWithConfig(info.Alive, delay, det)
		cacheDiverged, attentionReasons := proxyAttention(info, gm, delay, delayHealth)
		resolvedChain, isChained, hasDialerChain := resolveProxyChainHops(proxyMap, nodeMetaMap, name, delay)
		var memberMeta map[string]*ProxyMemberMetaDTO
		if !compact {
			memberMeta = buildProxyMemberMeta(proxyMap, nodeMetaMap, all, memberIndex)
		}
		scenario := routeScenario(name, info)
		groups = append(groups, ProxyGroupDTO{
			Scenario:         scenario,
			ScenarioReady:    scenario != "" && usableScenarioChain(resolvedChain),
			Name:             name,
			Type:             info.Type,
			Tier:             graph.tier(name, info.Type, hasProviderUse),
			Now:              info.Now,
			All:              all,
			Alive:            info.Alive,
			DelayMS:          delay,
			DelayHealth:      delayHealth,
			History:          hist,
			DialerProxy:      info.DialerProxy,
			Fixed:            info.Fixed,
			Hidden:           info.Hidden,
			ProviderName:     redact.Text(info.ProviderName),
			TestURL:          redact.Text(info.TestURL),
			ConfiguredFirst:  gm.ConfiguredFirst,
			CacheDiverged:    cacheDiverged,
			StoreSelected:    storeSelected,
			AttentionReasons: attentionReasons,
			ResolvedChain:    resolvedChain,
			IsChained:        isChained,
			HasDialerChain:   hasDialerChain,
			MemberMeta:       memberMeta,
		})
	}

	writeJSON(w, http.StatusOK, ProxiesResponse{Groups: groups})
}

// Visit the live samples last so they win ties with persisted timestamps.
func visitProxyHistory(proxyMap map[string]mihomo.ProxyInfo, name string, dbHist []store.DelayPoint, visit func(string, int)) {
	for _, dp := range dbHist {
		if dp.Delay <= 0 {
			continue
		}
		visit(dp.Time, dp.Delay)
	}
	for _, h := range mihomo.EffectiveHistory(proxyMap, name) {
		if h.Delay <= 0 {
			continue
		}
		ts := h.Time
		if parsed, err := time.Parse(time.RFC3339Nano, h.Time); err == nil {
			ts = store.FormatTime(parsed)
		}
		visit(ts, h.Delay)
	}
}

func latestMergedDelay(proxyMap map[string]mihomo.ProxyInfo, name string, dbHist []store.DelayPoint) int {
	var latest string
	var delay int
	visitProxyHistory(proxyMap, name, dbHist, func(ts string, ms int) {
		if ts >= latest {
			latest, delay = ts, ms
		}
	})
	return delay
}

func mergeProxyHistory(proxyMap map[string]mihomo.ProxyInfo, name string, dbHist []store.DelayPoint) []ProxyHistoryPoint {
	seen := make(map[string]int, len(dbHist))
	visitProxyHistory(proxyMap, name, dbHist, func(ts string, ms int) { seen[ts] = ms })
	points := make([]ProxyHistoryPoint, 0, min(60, len(seen)))

	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) > 60 {
		keys = keys[len(keys)-60:]
	}
	for _, k := range keys {
		points = append(points, ProxyHistoryPoint{Time: k, Delay: seen[k]})
	}
	return points
}

func (s *Server) handleCreateProbe(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.probeRun == nil {
		writeError(w, http.StatusServiceUnavailable, "idle probe runner not configured")
		return
	}
	var req ProbeRequest
	if err := decodeJSONBody(w, r, 4096, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	p, err := s.probeRun.Start(r.Context(), req.WaitSeconds, req.TargetHost)
	if err != nil {
		s.writeAudit(r.Context(), r, "probe.idle", req.TargetHost, req, nil, "err", started, err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	resp := ProbeCreateResponse{ID: p.ID, Status: p.Status}
	s.writeAudit(r.Context(), r, "probe.idle", p.TargetHost, req, resp, "ok", started, "")
	writeJSON(w, http.StatusAccepted, resp)
}

func (s *Server) handleListProbes(w http.ResponseWriter, r *http.Request) {
	probes, err := s.store.ListIdleProbes(r.Context(), 50)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]ProbeDTO, 0, len(probes))
	for _, p := range probes {
		var ph *probe.Phases
		if strings.TrimSpace(p.PhasesJSON) != "" {
			var parsed probe.Phases
			if json.Unmarshal([]byte(p.PhasesJSON), &parsed) == nil {
				ph = &parsed
			}
		}
		out = append(out, ProbeDTO{
			ID:          p.ID,
			StartedAt:   store.FormatTime(p.StartedAt),
			FinishedAt:  store.FormatTime(p.FinishedAt),
			WaitSeconds: p.WaitSeconds,
			TargetHost:  p.TargetHost,
			ProxyChain:  p.ProxyChain,
			Status:      p.Status,
			ElapsedS:    p.ElapsedS,
			Detail:      p.Detail,
			Phases:      ph,
		})
	}
	writeJSON(w, http.StatusOK, ProbesResponse{Probes: out})
}

func resolveStaticPath(baseDir, rel string) (string, bool) {
	realBase, err := filepath.EvalSymlinks(baseDir)
	if err != nil {
		return "", false
	}
	target := filepath.Join(baseDir, rel)
	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", false
	}
	relReal, err := filepath.Rel(realBase, realTarget)
	if err != nil || relReal == ".." || strings.HasPrefix(relReal, ".."+string(filepath.Separator)) || filepath.IsAbs(relReal) {
		return "", false
	}
	info, err := os.Stat(realTarget)
	if err != nil || info.IsDir() {
		return "", false
	}
	return realTarget, true
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeError(w, http.StatusNotFound, "unknown API endpoint")
		return
	}
	if s.webDistDir == "" {
		if s.webFS != nil {
			s.serveStaticFS(w, r)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"service": "starline",
			"status":  "running",
			"hint":    "Frontend build (web/dist) not found; run `pnpm build` in web or query /api/health.",
		})
		return
	}

	rel := strings.TrimPrefix(filepath.Clean("/"+r.URL.Path), string(filepath.Separator))
	if realTarget, ok := resolveStaticPath(s.webDistDir, rel); ok {
		if strings.EqualFold(filepath.Base(realTarget), "index.html") {
			s.serveIndexHTML(w, r, realTarget)
			return
		}
		http.ServeFile(w, r, realTarget)
		return
	}
	if realIndex, ok := resolveStaticPath(s.webDistDir, "index.html"); ok {
		s.serveIndexHTML(w, r, realIndex)
		return
	}
	writeError(w, http.StatusNotFound, "frontend index.html not found")
}

func (s *Server) serveStaticFS(w http.ResponseWriter, r *http.Request) {
	clean := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if clean != "" {
		if info, err := fs.Stat(s.webFS, clean); err == nil && !info.IsDir() {
			if strings.EqualFold(path.Base(clean), "index.html") {
				data, rerr := fs.ReadFile(s.webFS, clean)
				if rerr != nil {
					writeError(w, http.StatusNotFound, "frontend index.html not found")
					return
				}
				s.serveIndexBytes(w, r, data)
				return
			}
			http.FileServer(http.FS(s.webFS)).ServeHTTP(w, r)
			return
		}
	}
	data, err := fs.ReadFile(s.webFS, "index.html")
	if err != nil {
		writeError(w, http.StatusNotFound, "frontend index.html not found")
		return
	}
	s.serveIndexBytes(w, r, data)
}

func (s *Server) serveIndexHTML(w http.ResponseWriter, r *http.Request, indexPath string) {
	data, err := os.ReadFile(indexPath)
	if err != nil {
		writeError(w, http.StatusNotFound, "frontend index.html not found")
		return
	}
	s.serveIndexBytes(w, r, data)
}

func (s *Server) serveIndexBytes(w http.ResponseWriter, r *http.Request, data []byte) {
	if isAllowedHost(r.Host) && !strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		s.setSessionCookie(w)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

const maxParsedWindowDuration = 365 * 24 * time.Hour

func parseWindow(raw, defaultLabel string, defaultDur time.Duration) (string, time.Duration) {
	label, dur, err := parseWindowStrict(raw, defaultLabel, defaultDur)
	if err != nil {
		return defaultLabel, defaultDur
	}
	return label, dur
}

func parseWindowStrict(raw, defaultLabel string, defaultDur time.Duration) (string, time.Duration, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return defaultLabel, defaultDur, nil
	}
	switch s {
	case "15m":
		return "15m", 15 * time.Minute, nil
	case "1h":
		return "1h", time.Hour, nil
	case "6h":
		return "6h", 6 * time.Hour, nil
	case "24h":
		return "24h", 24 * time.Hour, nil
	case "7d":
		return "7d", 7 * 24 * time.Hour, nil
	case "30d":
		return "30d", 30 * 24 * time.Hour, nil
	}
	if strings.HasSuffix(s, "d") {
		days, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil || days <= 0 || days > 365 {
			return "", 0, fmt.Errorf("invalid window %q (max 365d)", raw)
		}
		return s, time.Duration(days) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 || d > maxParsedWindowDuration {
		return "", 0, fmt.Errorf("invalid window %q (must be positive duration <= 365d)", raw)
	}
	return s, d, nil
}

func parseLimit(raw string, def, max int) int {
	n, err := parseLimitStrict(raw, def, max)
	if err != nil {
		return def
	}
	return n
}

func parseLimitStrict(raw string, def, max int) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return def, nil
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("invalid limit %q (must be positive integer)", raw)
	}
	if n > max {
		return max, nil
	}
	return n, nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": redact.Text(msg)})
}
