package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"starline/internal/apply"
	"starline/internal/assignment"
	"starline/internal/cfgcheck"
	"starline/internal/collector"
	"starline/internal/compiler"
	"starline/internal/config"
	"starline/internal/events"
	"starline/internal/kernel"
	"starline/internal/logging"
	"starline/internal/mihomo"
	"starline/internal/profile"
	"starline/internal/redact"
	"starline/internal/store"
	"starline/internal/sysproxy"
)

const defaultRecoverMinInterval = 2 * time.Second

// RuntimeCoordinatorOptions configures a RuntimeCoordinator.
type RuntimeCoordinatorOptions struct {
	Ctx                context.Context
	EventBus           *events.Bus
	ApplyCoord         *apply.Coordinator
	KernelMgr          kernel.Manager
	SysProxyMgr        *sysproxy.Manager
	Tracker            *collector.ConnTracker
	ProxyPoller        *collector.ProxyPoller
	Checker            *cfgcheck.Checker
	LogMgr             *logging.Manager
	LogLevel           string
	Scheduler          *profile.Scheduler
	SpawnBG            func(func()) bool
	RefreshTray        func()
	RecoverMinInterval time.Duration
	RecoverNowFn       func() time.Time
}

// RuntimeCoordinator is the single control-plane coordinator in cmd/starline owning
// runtime state transitions, client binding, log stream lifecycle, debounced recovery,
// and domain event publication.
type RuntimeCoordinator struct {
	ctx        context.Context
	eventBus   *events.Bus
	applyCoord *apply.Coordinator

	mu          sync.RWMutex
	kernelMgr   kernel.Manager
	sysProxyMgr *sysproxy.Manager
	tracker     *collector.ConnTracker
	proxyPoller *collector.ProxyPoller
	checker     *cfgcheck.Checker
	logMgr      *logging.Manager
	scheduler   *profile.Scheduler
	spawnBG     func(func()) bool
	refreshTray func()

	logMu     sync.Mutex
	logStream *collector.LogStream
	logCancel context.CancelFunc
	logLevel  atomic.Value // string

	boundClient      atomic.Pointer[mihomo.Client]
	routingMode      atomic.Value // canonical "rule" | "global" | "direct"
	serviceAvailable atomic.Bool
	windowVisible    atomic.Bool

	recoverMu          sync.Mutex
	lastRecoverAt      time.Time
	retryAfterResume   bool
	recoverMinInterval time.Duration
	recoverNowFn       func() time.Time
}

// NewRuntimeCoordinator constructs a RuntimeCoordinator and registers its Snapshot
// provider on the event bus.
func NewRuntimeCoordinator(opts RuntimeCoordinatorOptions) *RuntimeCoordinator {
	baseCtx := opts.Ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	bus := opts.EventBus
	if bus == nil {
		bus = events.NewBus(0)
	}
	applyCoord := opts.ApplyCoord
	if applyCoord == nil {
		applyCoord = apply.NewCoordinator(bus)
	}
	minInterval := opts.RecoverMinInterval
	if minInterval <= 0 {
		minInterval = defaultRecoverMinInterval
	}
	nowFn := opts.RecoverNowFn
	if nowFn == nil {
		nowFn = time.Now
	}
	logLevel := strings.TrimSpace(opts.LogLevel)
	if logLevel == "" {
		logLevel = "info"
	}

	rc := &RuntimeCoordinator{
		ctx:                baseCtx,
		eventBus:           bus,
		applyCoord:         applyCoord,
		kernelMgr:          opts.KernelMgr,
		sysProxyMgr:        opts.SysProxyMgr,
		tracker:            opts.Tracker,
		proxyPoller:        opts.ProxyPoller,
		checker:            opts.Checker,
		logMgr:             opts.LogMgr,
		scheduler:          opts.Scheduler,
		spawnBG:            opts.SpawnBG,
		refreshTray:        opts.RefreshTray,
		recoverMinInterval: minInterval,
		recoverNowFn:       nowFn,
	}
	rc.routingMode.Store("rule")
	rc.logLevel.Store(logLevel)
	bus.SetSnapshotFunc(rc.Snapshot)
	return rc
}

func (rc *RuntimeCoordinator) EventBus() *events.Bus {
	return rc.eventBus
}

func (rc *RuntimeCoordinator) ApplyCoordinator() *apply.Coordinator {
	return rc.applyCoord
}

func (rc *RuntimeCoordinator) SetKernelManager(km kernel.Manager) {
	rc.mu.Lock()
	rc.kernelMgr = km
	rc.mu.Unlock()
}

func (rc *RuntimeCoordinator) SetRuntimeDeps(tracker *collector.ConnTracker, proxyPoller *collector.ProxyPoller, checker *cfgcheck.Checker) {
	rc.mu.Lock()
	rc.tracker = tracker
	rc.proxyPoller = proxyPoller
	rc.checker = checker
	rc.mu.Unlock()
}

func (rc *RuntimeCoordinator) SetScheduler(s *profile.Scheduler) {
	rc.mu.Lock()
	rc.scheduler = s
	rc.mu.Unlock()
}

func (rc *RuntimeCoordinator) SetRefreshTray(fn func()) {
	rc.mu.Lock()
	rc.refreshTray = fn
	rc.mu.Unlock()
}

func (rc *RuntimeCoordinator) runBG(fn func()) {
	rc.mu.RLock()
	spawn := rc.spawnBG
	rc.mu.RUnlock()
	if spawn != nil {
		if !spawn(fn) {
			return
		}
		return
	}
	go fn()
}

func (rc *RuntimeCoordinator) triggerTrayRefresh() {
	rc.mu.RLock()
	fn := rc.refreshTray
	rc.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

func normalizeRoutingMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "rule":
		return "rule"
	case "global":
		return "global"
	case "direct":
		return "direct"
	default:
		return ""
	}
}

// SetRoutingMode updates the canonical routing mode (rule/global/direct) and emits
// events.TypeRoutingMode when valid.
func (rc *RuntimeCoordinator) SetRoutingMode(mode string) {
	norm := normalizeRoutingMode(mode)
	if norm == "" {
		return
	}
	prev, _ := rc.routingMode.Load().(string)
	rc.routingMode.Store(norm)
	if prev != norm {
		rc.eventBus.Publish(events.TypeRoutingMode, map[string]any{
			"mode":     norm,
			"previous": prev,
		})
		rc.triggerTrayRefresh()
	}
}

// RoutingMode returns the canonical routing mode (rule/global/direct).
func (rc *RuntimeCoordinator) RoutingMode() string {
	if v, ok := rc.routingMode.Load().(string); ok && v != "" {
		return v
	}
	return "rule"
}

// SetServiceAvailable updates the privileged service availability state and emits
// events.TypeServiceState when it changes.
func (rc *RuntimeCoordinator) SetServiceAvailable(avail bool) {
	prev := rc.serviceAvailable.Swap(avail)
	if prev != avail {
		rc.eventBus.Publish(events.TypeServiceState, map[string]any{
			"available": avail,
		})
	}
}

func (rc *RuntimeCoordinator) ServiceAvailable() bool {
	return rc.serviceAvailable.Load()
}

func (rc *RuntimeCoordinator) SetWindowVisible(visible bool) {
	rc.windowVisible.Store(visible)
}

func (rc *RuntimeCoordinator) WindowVisible() bool {
	return rc.windowVisible.Load()
}

// SetLogStreamLevel updates the subscription level on the active Mihomo LogStream
// and remembers it for future stream restarts.
func (rc *RuntimeCoordinator) SetLogStreamLevel(level string) {
	lvl := strings.TrimSpace(level)
	if lvl == "" {
		return
	}
	rc.logLevel.Store(lvl)
	rc.logMu.Lock()
	ls := rc.logStream
	rc.logMu.Unlock()
	if ls != nil {
		ls.SetLevel(lvl)
	}
}

func (rc *RuntimeCoordinator) currentLogLevel() string {
	if v, ok := rc.logLevel.Load().(string); ok && v != "" {
		return v
	}
	return "info"
}

// StopLogStream cancels any active Mihomo /logs stream goroutine.
func (rc *RuntimeCoordinator) StopLogStream() {
	rc.logMu.Lock()
	cancel := rc.logCancel
	rc.logCancel = nil
	rc.logStream = nil
	rc.logMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (rc *RuntimeCoordinator) restartLogStream(_ context.Context, mc *mihomo.Client) {
	rc.mu.RLock()
	logMgr := rc.logMgr
	rc.mu.RUnlock()

	if mc == nil || logMgr == nil {
		rc.StopLogStream()
		return
	}
	// Always bind the live /logs stream to the daemon lifecycle ctx so short-lived
	// HTTP request contexts never cancel it when the handler returns.
	lctx, lcancel := context.WithCancel(rc.ctx)
	ls := collector.NewLogStream(mc, logMgr, rc.currentLogLevel())

	rc.logMu.Lock()
	prevCancel := rc.logCancel
	rc.logCancel = lcancel
	rc.logStream = ls
	rc.logMu.Unlock()
	if prevCancel != nil {
		prevCancel()
	}

	rc.runBG(func() {
		ls.Run(lctx)
	})
}

// SyncKernelClient is the single control-plane replacement for syncRuntimeClient.
// It updates boundClient, collectors, checker, restarts logStream, runs an immediate
// PollOnce, publishes events.TypeKernelState, and refreshes the tray.
func (rc *RuntimeCoordinator) SyncKernelClient(ctx context.Context, mc *mihomo.Client) {
	rc.boundClient.Store(mc)

	rc.mu.RLock()
	tracker := rc.tracker
	proxyPoller := rc.proxyPoller
	checker := rc.checker
	km := rc.kernelMgr
	rc.mu.RUnlock()

	if tracker != nil {
		tracker.SetClient(mc)
	}
	if proxyPoller != nil {
		proxyPoller.SetClient(mc)
	}
	if checker != nil {
		checker.SetClient(mc)
	}

	if mc != nil {
		rc.restartLogStream(ctx, mc)
		rc.runBG(func() {
			pctx, pcancel := context.WithTimeout(rc.ctx, 5*time.Second)
			defer pcancel()
			if tracker != nil {
				tracker.PollOnce(pctx)
			}
			if proxyPoller != nil {
				proxyPoller.PollOnce(pctx)
			}
		})
	} else {
		rc.StopLogStream()
	}

	payload := map[string]any{
		"connected": mc != nil,
	}
	if km != nil {
		payload["mode"] = km.Mode()
		payload["mixed_port"] = km.MixedPort()
		if km.Mode() == "service" && mc != nil {
			rc.SetServiceAvailable(true)
		}
	}
	rc.eventBus.Publish(events.TypeKernelState, payload)
	rc.triggerTrayRefresh()
}

// PublishSysProxyState broadcasts a system proxy state update on the event bus.
func (rc *RuntimeCoordinator) PublishSysProxyState(st sysproxy.Status) {
	rc.eventBus.Publish(events.TypeSysProxyState, map[string]any{
		"enabled":   st.Enabled,
		"owned":     st.Enabled && st.Owned,
		"server":    st.Server,
		"dirty":     st.Dirty,
		"supported": st.Supported,
	})
	rc.triggerTrayRefresh()
}

// Recover executes the unified, debounced (singleflight + 2s min interval) recovery pipeline:
// status check -> optional controlled Start if degraded -> client resync -> best-effort
// DNS/FakeIP cache flush -> immediate collector polls -> recovery event -> tray refresh.
func (rc *RuntimeCoordinator) Recover(ctx context.Context, trigger string) (bool, string) {
	// The watcher coalesces interface changes on its own worker. A wake can
	// still be in progress when the first usable interface comes back.
	if trigger == "netchange" {
		rc.recoverMu.Lock()
	} else if !rc.recoverMu.TryLock() {
		return false, "recovery already in progress"
	}
	defer rc.recoverMu.Unlock()

	baseCtx := ctx
	if baseCtx == nil {
		baseCtx = rc.ctx
	}
	if err := baseCtx.Err(); err != nil {
		return false, err.Error()
	}
	now := rc.recoverNowFn()
	retry := trigger == "netchange" && rc.retryAfterResume
	if !retry && !rc.lastRecoverAt.IsZero() && now.Sub(rc.lastRecoverAt) < rc.recoverMinInterval {
		return false, "debounced"
	}
	rc.lastRecoverAt = now
	rc.retryAfterResume = false

	if trigger == "" {
		trigger = "manual"
	}

	rc.mu.RLock()
	km := rc.kernelMgr
	tracker := rc.tracker
	proxyPoller := rc.proxyPoller
	logMgr := rc.logMgr
	rc.mu.RUnlock()

	logInfo := func(msg string) {
		if logMgr != nil {
			logMgr.Info("system", msg)
		}
	}
	logWarn := func(msg string) {
		if logMgr != nil {
			logMgr.Warn("system", msg)
		}
	}

	if km == nil {
		detail := "kernel manager not configured"
		rc.eventBus.Publish(events.TypeRecovery, map[string]any{
			"trigger": trigger,
			"ok":      false,
			"detail":  detail,
		})
		return false, detail
	}

	logInfo(fmt.Sprintf("recovery started (trigger=%s)", trigger))

	var details []string
	checkStatus := func() (kernel.Status, error) {
		// A controlled start can outlast the initial status deadline.
		sctx, cancel := context.WithTimeout(baseCtx, 5*time.Second)
		defer cancel()
		st, err := km.Status(sctx)
		if err != nil {
			msg := redact.Text(err.Error())
			logWarn(fmt.Sprintf("recovery (%s) kernel status check warning: %s", trigger, msg))
			details = append(details, "status_err="+msg)
			st.Connected = false
		}
		return st, err
	}

	status, err := checkStatus()
	// IPC errors can mark a healthy service degraded. Start would replace
	// the running kernel and its TUN, so require a successful status first.
	if err != nil && baseCtx.Err() == nil {
		status, err = checkStatus()
	}
	restart := err == nil && status.State == kernel.StateDegraded && !status.Connected &&
		km.Capabilities().ManageLifecycle && baseCtx.Err() == nil
	if restart {
		logWarn(fmt.Sprintf("recovery (%s): kernel degraded; attempting controlled start", trigger))
		sctx, scancel := context.WithTimeout(baseCtx, 10*time.Second)
		startErr := km.Start(sctx)
		scancel()
		if startErr != nil {
			msg := redact.Text(startErr.Error())
			logWarn(fmt.Sprintf("recovery (%s): controlled start failed: %s", trigger, msg))
			details = append(details, "start_err="+msg)
		} else {
			status, err = checkStatus()
			if err == nil && status.Connected {
				details = append(details, "started_from_degraded")
			} else {
				details = append(details, "start_unverified")
			}
		}
	}

	mc := km.Client()
	clientChanged := mc != rc.boundClient.Load()
	if clientChanged {
		rc.SyncKernelClient(baseCtx, mc)
		details = append(details, "client_resynced")
	}

	if status.Connected && mc != nil {
		fctx, fcancel := context.WithTimeout(baseCtx, 3*time.Second)
		if dnsErr := mc.FlushDNSCache(fctx); dnsErr != nil {
			logWarn(fmt.Sprintf("recovery (%s): flush DNS cache warning: %s", trigger, redact.Text(dnsErr.Error())))
			details = append(details, "dns_flush_warn")
		}
		if fakeErr := mc.FlushFakeIPCache(fctx); fakeErr != nil {
			logWarn(fmt.Sprintf("recovery (%s): flush FakeIP cache warning: %s", trigger, redact.Text(fakeErr.Error())))
			details = append(details, "fakeip_flush_warn")
		}
		fcancel()

		if !clientChanged {
			pctx, pcancel := context.WithTimeout(baseCtx, 5*time.Second)
			if tracker != nil {
				tracker.PollOnce(pctx)
			}
			if proxyPoller != nil {
				proxyPoller.PollOnce(pctx)
			}
			pcancel()
		}
	}

	// An intentionally stopped kernel is fine, but a stopped kernel after
	// Start is not proof of a successful recovery.
	ok := err == nil && (status.Connected || (!restart && status.State == kernel.StateStopped))
	rc.retryAfterResume = trigger == "resume" && !ok
	if len(details) == 0 {
		details = append(details, fmt.Sprintf("state=%s connected=%v", status.State, status.Connected))
	}
	detail := strings.Join(details, "; ")

	rc.eventBus.Publish(events.TypeRecovery, map[string]any{
		"trigger":   trigger,
		"ok":        ok,
		"connected": status.Connected,
		"state":     status.State,
		"detail":    detail,
	})
	rc.triggerTrayRefresh()
	logInfo(fmt.Sprintf("recovery finished (trigger=%s, ok=%v, detail=%s)", trigger, ok, detail))
	return ok, detail
}

// Snapshot returns a fast, non-blocking control-plane snapshot for GET /api/events hydration.
func (rc *RuntimeCoordinator) Snapshot() any {
	rc.mu.RLock()
	km := rc.kernelMgr
	sp := rc.sysProxyMgr
	rc.mu.RUnlock()

	kernelSnap := map[string]any{
		"connected": rc.boundClient.Load() != nil,
	}
	if km != nil {
		kernelSnap["mode"] = km.Mode()
		kernelSnap["mixed_port"] = km.MixedPort()
	}

	snap := map[string]any{
		"routing_mode":      rc.RoutingMode(),
		"service_available": rc.ServiceAvailable(),
		"window_visible":    rc.WindowVisible(),
		"kernel":            kernelSnap,
	}
	if sp != nil {
		if st, err := sp.Status(); err == nil {
			snap["sysproxy"] = map[string]any{
				"enabled":   st.Enabled,
				"owned":     st.Enabled && st.Owned,
				"server":    st.Server,
				"dirty":     st.Dirty,
				"supported": st.Supported,
			}
		}
	}
	return snap
}

func controllerAddrFromURL(rawURL string) string {
	s := strings.TrimSpace(rawURL)
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimPrefix(s, "https://")
	if idx := strings.IndexAny(s, "/?#"); idx >= 0 {
		s = s[:idx]
	}
	if s == "" {
		return "127.0.0.1:9097"
	}
	return s
}

func validateAndApplyActiveProfileWithCommit(
	ctx context.Context,
	st *store.Store,
	coord *RuntimeCoordinator,
	cfg config.Config,
	configDir string,
	profileID string,
	yamlBody []byte,
	commit func(context.Context) error,
) error {
	coord.ApplyCoordinator().Lock()
	defer coord.ApplyCoordinator().Unlock()
	return validateAndApplyActiveProfileLocked(ctx, st, coord, cfg, configDir, profileID, yamlBody, commit)
}

// validateAndApplyActiveProfileLocked runs under the same coordinator as API
// activation and override edits, from the first profile read through commit.
func validateAndApplyActiveProfileLocked(
	ctx context.Context,
	st *store.Store,
	coord *RuntimeCoordinator,
	cfg config.Config,
	configDir string,
	profileID string,
	yamlBody []byte,
	commit func(context.Context) error,
) error {
	if st == nil {
		return errors.New("store not configured")
	}
	rec, err := st.GetProfile(ctx, profileID)
	if err != nil {
		return err
	}
	if !rec.Active {
		return errors.New("profile deactivated during active refresh")
	}
	ov, err := st.GetProfileOverride(ctx, rec.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	globalRules, err := st.GetGlobalRules(ctx)
	if err != nil {
		return fmt.Errorf("load global rules: %w", err)
	}
	preset := strings.ToLower(strings.TrimSpace(ov.Preset))
	if preset == "" {
		preset = compiler.PresetBalanced
	}
	var patch compiler.TypedPatch
	if strings.TrimSpace(ov.PatchJSON) != "" {
		if err := json.Unmarshal([]byte(ov.PatchJSON), &patch); err != nil {
			return fmt.Errorf("invalid override patch JSON: %w", err)
		}
	}

	coord.mu.RLock()
	km := coord.kernelMgr
	coord.mu.RUnlock()

	if km != nil && km.MixedPort() > 0 && patch.MixedPort == 0 {
		patch.MixedPort = km.MixedPort()
	}

	hosts, processes, err := assignment.LoadTargets(ctx, st, rec.ID)
	if err != nil {
		return fmt.Errorf("load routing assignments: %w", err)
	}
	compiled, err := compiler.Compile(yamlBody, compiler.Options{
		Websites:           hosts,
		Processes:          processes,
		Preset:             preset,
		Patch:              patch,
		GlobalPrependRules: globalRules,
		CustomYAML:         []byte(ov.CustomYAML),
		ControllerAddr:     controllerAddrFromURL(cfg.MihomoURL),
		Isolation:          cfg.Profile.Isolation,
	})
	if err != nil {
		return err
	}

	_, err = coord.ApplyCoordinator().ApplyYAMLLocked(ctx, apply.StagedRequest{
		ProfileID: rec.ID,
		YAML:      compiled.YAML,
		ConfigDir: configDir,
		Kernel:    km,
		Commit:    commit,
		OnApplied: func(actx context.Context, res apply.Result) {
			if km != nil && res.Reloaded {
				coord.SyncKernelClient(actx, km.Client())
			}
		},
	})
	return err
}
