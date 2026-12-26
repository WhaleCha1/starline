package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"starline/internal/api"
	"starline/internal/apiclient"
	"starline/internal/assets"
	"starline/internal/autostart"
	"starline/internal/cfgcheck"
	"starline/internal/collector"
	"starline/internal/config"
	"starline/internal/logging"
	"starline/internal/mihomo"
	"starline/internal/netguard"
	"starline/internal/netwatch"
	"starline/internal/probe"
	"starline/internal/profile"
	"starline/internal/redact"
	"starline/internal/rules"
	"starline/internal/secret"
	"starline/internal/store"
	"starline/internal/svcmgr"
	"starline/internal/sysproxy"
	"starline/internal/winapp"
)

func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func dashboardURLFromAddr(listenAddr string, fallbackPort int) string {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(listenAddr))
	if err != nil {
		return fmt.Sprintf("http://127.0.0.1:%d", fallbackPort)
	}
	p, pErr := strconv.Atoi(portStr)
	if pErr != nil || p <= 0 || p > 65535 {
		p = fallbackPort
	}
	h := strings.TrimSpace(host)
	if strings.EqualFold(h, "localhost") {
		h = "localhost"
	} else if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		h = ip.String()
	} else {
		h = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(h, strconv.Itoa(p))
}

func generateAuthToken() (string, error) {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("crypto/rand failed: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}

func parsePortFromURL(rawURL string, fallback int) int {
	trimmed := strings.TrimSpace(rawURL)
	trimmed = strings.TrimPrefix(trimmed, "http://")
	trimmed = strings.TrimPrefix(trimmed, "https://")
	if idx := strings.IndexByte(trimmed, '/'); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	if _, portStr, err := net.SplitHostPort(trimmed); err == nil {
		if p, err := strconv.Atoi(portStr); err == nil && p > 0 && p <= 65535 {
			return p
		}
	}
	return fallback
}

func envFlagTrue(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func applyPortablePaths(cmd *cobra.Command, opts *cliOptions, cfg *config.Config) {
	if cmd.Flags().Changed("portable") && cfg.Portable && os.Getenv("STARLINE_DATA_DIR") == "" {
		base := "data"
		if exe, exeErr := os.Executable(); exeErr == nil && exe != "" {
			base = filepath.Join(filepath.Dir(exe), "data")
		}
		cfg.DataDir = base
		if os.Getenv("STARLINE_RUN_DIR") == "" {
			cfg.RunDir = config.DefaultRunDir(cfg.DataDir)
		}
		if strings.TrimSpace(opts.tokenFile) == "" && os.Getenv("STARLINE_TOKEN_FILE") == "" {
			cfg.TokenFile = config.DefaultTokenFile(cfg.RunDir)
		}
		if !cmd.Flags().Changed("db") && os.Getenv("STARLINE_DB") == "" {
			cfg.DBPath = filepath.Join(cfg.DataDir, "starline.db")
		}
		if !cmd.Flags().Changed("log-dir") && os.Getenv("STARLINE_LOG_DIR") == "" {
			cfg.LogDir = ""
		}
	}
	if tf := strings.TrimSpace(opts.tokenFile); tf != "" {
		cfg.TokenFile = tf
	}
}

func buildAgyTailers(cfg config.Config, st *store.Store, logMgr *logging.Manager) []*collector.AgyTailer {
	var tailers []*collector.AgyTailer
	for _, tc := range cfg.Profile.LogTailers {
		if tc.Dir == "" {
			continue
		}
		if tc.Kind != "" && !strings.EqualFold(tc.Kind, "agy_cli") {
			continue
		}
		tl := collector.NewAgyTailerWithConfig(collector.TailerConfig{
			Name:        tc.Name,
			Dir:         tc.Dir,
			Glob:        tc.Glob,
			SkipHosts:   tc.SkipHosts,
			DefaultHost: tc.DefaultHost,
		}, st, cfg.AgyPollInterval, cfg.AgyInitialFiles, cfg.AgyMaxBackfillKB)
		tl.SetLogger(logMgr)
		tailers = append(tailers, tl)
	}
	if len(tailers) == 0 && strings.TrimSpace(cfg.AgyLogDir) != "" {
		tl := collector.NewAgyTailer(cfg.AgyLogDir, st, cfg.AgyPollInterval, cfg.AgyInitialFiles, cfg.AgyMaxBackfillKB)
		tl.SetLogger(logMgr)
		tailers = append(tailers, tl)
	}
	return tailers
}

func runServe(cmd *cobra.Command, opts *cliOptions) error {
	cfg := opts.serveCfg.cfg
	applyPortablePaths(cmd, opts, &cfg)
	if err := config.ResolvePathsAndSecrets(&cfg); err != nil {
		return apiclient.WrapExitErr(apiclient.ExitRuntimeErr, "config error", err)
	}
	if !isLoopbackAddr(cfg.ListenAddr) {
		return apiclient.ExitErr(apiclient.ExitBadArgs, "refusing non-loopback listen address %q (only 127.0.0.1/localhost/::1 allowed)", cfg.ListenAddr)
	}

	dashboardURL := dashboardURLFromAddr(cfg.ListenAddr, 9099)

	// Single-instance Named Mutex (port-independent) — strictly in serve mode!
	releaseMutex, alreadyRunning, err := winapp.AcquireSingleInstance()
	if err != nil {
		return apiclient.WrapExitErr(apiclient.ExitRuntimeErr, "single-instance lock failed", err)
	}
	if alreadyRunning {
		if opts.serveCfg.noTray {
			return apiclient.ExitErr(apiclient.ExitBusy, "starline is already running (single-instance lock held)")
		}
		if winapp.ShowExistingWindow() {
			fmt.Fprintf(opts.out, "starline already running; focused existing window\n")
			return nil
		}
		fmt.Fprintf(opts.out, "starline already running; opening dashboard window\n")
		if openErr := winapp.OpenAppWindow(dashboardURL); openErr != nil {
			fmt.Fprintf(opts.err, "warning: failed to open dashboard window: %v\n", openErr)
		}
		return nil
	}
	defer releaseMutex()

	authToken := strings.TrimSpace(cfg.AuthToken)
	if authToken == "" {
		tok, err := generateAuthToken()
		if err != nil {
			return apiclient.WrapExitErr(apiclient.ExitRuntimeErr, "auth token generation failed", err)
		}
		authToken = tok
	}
	tokenFile := strings.TrimSpace(cfg.TokenFile)
	dataDir := strings.TrimSpace(cfg.DataDir)
	if dataDir == "" {
		dataDir = config.DefaultDataDir()
	}
	runDir := strings.TrimSpace(cfg.RunDir)
	if runDir == "" {
		runDir = config.DefaultRunDir(dataDir)
	}
	if tokenFile == "" {
		tokenFile = config.DefaultTokenFile(runDir)
	}
	if err := config.WriteTokenFile(tokenFile, authToken); err != nil {
		return apiclient.WrapExitErr(apiclient.ExitRuntimeErr, "write auth token file failed", err)
	}
	defer config.RemoveTokenFile(tokenFile)

	coreDir := filepath.Join(dataDir, "core")
	configDir := filepath.Join(dataDir, "config")

	// Seed in-memory secret blacklist and profile-driven classification BEFORE collectors start.
	redact.SetBlacklist(config.ExtractBlacklist(cfg.RepoConfigPath, cfg.ClashConfigPath))
	redact.SetRelayKeywords(cfg.Profile.Classification.RelayKeywords)
	store.SetLongConnWatch(
		cfg.Profile.LongConnWatch.Hosts,
		cfg.Profile.LongConnWatch.HostKeywords,
		cfg.Profile.LongConnWatch.GroupKeywords,
	)

	logMgr, err := logging.NewManager(cfg.LogDir, cfg.LogLevel)
	if err != nil {
		return apiclient.WrapExitErr(apiclient.ExitRuntimeErr, "logging init failed", err)
	}
	defer func() { _ = logMgr.Close() }()

	// Crash-recovery for Windows system proxy BEFORE starting listeners or kernel.
	sysProxyMgr := sysproxy.NewManager(runDir, nil)
	if recovered, recErr := sysProxyMgr.RecoverIfDirty(); recErr != nil {
		logMgr.Warn("system", fmt.Sprintf("sysproxy dirty recovery failed: %v", recErr))
	} else if recovered {
		logMgr.Info("system", "recovered dirty system proxy settings from previous unclean exit")
	}

	safeDisableSysProxy := func() {
		stProxy, err := sysProxyMgr.Status()
		if err != nil || !stProxy.Dirty {
			return
		}
		if err := sysProxyMgr.Disable(); err != nil {
			logMgr.Warn("system", fmt.Sprintf("sysproxy disable on exit failed: %v", err))
			return
		}
		logMgr.Info("system", "system proxy disabled and original settings restored")
	}

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		return apiclient.WrapExitErr(apiclient.ExitRuntimeErr, "sqlite open failed", err)
	}
	var closeStoreOnce sync.Once
	closeStore := func() {
		closeStoreOnce.Do(func() { _ = st.Close() })
	}
	bgStarted := false
	defer func() {
		if !bgStarted {
			closeStore()
		}
	}()

	logMgr.AttachStore(st)

	if err := st.MarkOrphanProbesError(context.Background()); err != nil {
		logMgr.Warn("system", fmt.Sprintf("failed to mark orphan probes: %v", err))
	}

	// Load read-only whitelist policy metadata & rule providers.
	var policyMetaPtr *config.PolicyMeta
	var repoRules []string
	if cfg.RepoConfigPath != "" {
		if meta, err := config.LoadPolicyMeta(cfg.RepoConfigPath); err == nil {
			policyMetaPtr = &meta
			var relayGroups []string
			for _, p := range meta.Proxies {
				if dp := strings.TrimSpace(p.DialerProxy); dp != "" {
					relayGroups = append(relayGroups, dp)
				}
			}
			redact.SetRelayGroups(relayGroups)
		} else {
			logMgr.Warn("system", fmt.Sprintf("load policy meta failed: %v", err))
		}
		if rr, err := config.LoadRepoRules(cfg.RepoConfigPath); err == nil {
			repoRules = rr
		} else {
			logMgr.Warn("system", fmt.Sprintf("load repo rules failed: %v", err))
		}
	}

	ruleMatcher := rules.NewMatcher(cfg.ClashProfilesDir)
	if policyMetaPtr != nil && len(policyMetaPtr.RuleProviders) > 0 {
		if err := ruleMatcher.LoadProviders(policyMetaPtr.RuleProviders); err != nil {
			logMgr.Warn("system", fmt.Sprintf("load rule providers warning: %v", err))
		}
	}

	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var wg sync.WaitGroup
	var bgMu sync.Mutex
	var bgClosed bool
	closeBG := func() {
		bgMu.Lock()
		bgClosed = true
		bgMu.Unlock()
	}
	spawnBG := func(fn func()) bool {
		bgMu.Lock()
		if bgClosed {
			bgMu.Unlock()
			return false
		}
		wg.Add(1)
		bgMu.Unlock()
		go func() {
			defer wg.Done()
			fn()
		}()
		return true
	}
	startBG := func(fn func(context.Context)) {
		spawnBG(func() {
			fn(ctx)
		})
	}

	coord := NewRuntimeCoordinator(RuntimeCoordinatorOptions{
		Ctx:         ctx,
		SysProxyMgr: sysProxyMgr,
		LogMgr:      logMgr,
		LogLevel:    cfg.LogLevel,
		SpawnBG:     spawnBG,
	})
	defer coord.EventBus().Close()

	automationCfg, autoErr := api.LoadAutomationConfig(ctx, st)
	if autoErr != nil {
		logMgr.Warn("system", fmt.Sprintf("load automation config warning: %v", redact.Text(autoErr.Error())))
	}

	kernelRT := initKernelManager(ctx, kernelInitOptions{
		cmd:           cmd,
		cfg:           cfg,
		dataDir:       dataDir,
		coreDir:       coreDir,
		configDir:     configDir,
		st:            st,
		logMgr:        logMgr,
		automationCfg: automationCfg,
		onClientFn: func(mc *mihomo.Client) {
			coord.SyncKernelClient(ctx, mc)
		},
		onServiceAvailFn: coord.SetServiceAvailable,
	})
	kernelMgr := kernelRT.manager
	serviceAvailable := kernelRT.serviceAvailable
	coord.SetKernelManager(kernelMgr)
	coord.SetServiceAvailable(serviceAvailable)

	var exitCleanupOnce sync.Once
	runExitCleanup := func(timeout time.Duration) {
		exitCleanupOnce.Do(func() {
			safeDisableSysProxy()
			if kernelMgr.Capabilities().ManageLifecycle {
				kctx, kcancel := context.WithTimeout(context.Background(), timeout)
				if err := kernelMgr.Stop(kctx); err != nil {
					logMgr.Warn("system", fmt.Sprintf("managed kernel stop on exit warning: %v", err))
				}
				kcancel()
			}
		})
	}
	svcMgr := svcmgr.NewManager(svcmgr.WithDataDir(dataDir))
	autostartMgr := autostart.NewDefault()
	exePath, _ := os.Executable()

	assetsMgr := assets.NewManager(assets.Options{CoreDir: coreDir})
	subFetcher := profile.NewFetcher(netguard.Options{}, profile.DefaultMaxBodyBytes)

	tracker := collector.NewConnTracker(kernelMgr.Client(), st, cfg.PollInterval)
	tracker.SetLogger(logMgr)

	proxyPoller := collector.NewProxyPoller(kernelMgr.Client(), st, cfg.ProxyInterval)
	proxyPoller.SetLogger(logMgr)

	tailers := buildAgyTailers(cfg, st, logMgr)

	probeProxyURL := cfg.ProxyURL
	if mp := kernelMgr.MixedPort(); mp > 0 {
		probeProxyURL = fmt.Sprintf("http://127.0.0.1:%d", mp)
	}
	probeRunner, err := probe.NewRunner(ctx, probeProxyURL, st, tracker.FindChainByHost)
	if err != nil {
		return apiclient.WrapExitErr(apiclient.ExitRuntimeErr, "probe runner init failed", err)
	}
	probeRunner.SetLogger(logMgr)
	defer probeRunner.Stop()

	checker := cfgcheck.NewChecker(cfg, kernelMgr.Client())
	coord.SetRuntimeDeps(tracker, proxyPoller, checker)

	// Mark bgStarted before spawning collectors so early returns do not close SQLite under live writers.
	bgStarted = true
	// Both collectors are nil-client safe and receive live clients dynamically via RuntimeCoordinator.
	startBG(tracker.Run)
	startBG(proxyPoller.Run)
	if mc := kernelMgr.Client(); mc != nil {
		coord.SyncKernelClient(ctx, mc)
	}

	netWatcher := netwatch.New(netwatch.DefaultDebounce, func() {
		if ok, detail := coord.Recover(ctx, "netchange"); !ok && detail != "" {
			logMgr.Info("system", fmt.Sprintf("post-netchange recovery skipped/failed: %s", detail))
		}
	})
	netWatcherStarted := false
	if err := netWatcher.Start(); err != nil {
		logMgr.Warn("system", fmt.Sprintf("network change watcher disabled: %v", err))
	} else {
		netWatcherStarted = true
		defer netWatcher.Stop()
	}

	for _, tl := range tailers {
		t := tl
		startBG(t.Run)
	}
	startBG(func(ctx context.Context) {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := st.Checkpoint(ctx, "PASSIVE"); err != nil {
					logMgr.Warn("system", fmt.Sprintf("sqlite wal checkpoint (PASSIVE) failed: %v", err))
				}
			}
		}
	})
	startBG(func(ctx context.Context) {
		timer := time.NewTimer(30 * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if rep, err := st.CleanupRetention(ctx, time.Now().UTC()); err != nil {
				logMgr.Warn("system", fmt.Sprintf("retention cleanup failed: %v", err))
			} else {
				logMgr.Info("system", fmt.Sprintf("retention cleanup complete (sessions=%d, buckets=%d, health=%d, logs=%d, agy=%d)",
					rep.ConnSessions, rep.ActivityBuckets, rep.ProxyHealth, rep.SystemLogs, rep.AgyEvents))
			}
		}
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := st.CleanupRetention(ctx, time.Now().UTC()); err != nil {
					logMgr.Warn("system", fmt.Sprintf("daily retention cleanup failed: %v", err))
				}
			}
		}
	})

	var profilePtr *config.Profile
	if cfg.ProfileLoaded {
		profilePtr = &cfg.Profile
	}
	autoUpdateEnabled := automationCfg.AutoUpdateProfiles
	var srv *api.Server
	profileScheduler := profile.NewScheduler(profile.SchedulerOptions{
		Store:     st,
		Fetcher:   subFetcher,
		DecryptFn: secret.Unprotect,
		EncryptFn: secret.Protect,
		Enabled:   &autoUpdateEnabled,
		ValidateAndApplyActiveWithCommit: func(uCtx context.Context, profileID string, yamlBody []byte, commit func(context.Context) error) error {
			return validateAndApplyActiveProfileWithCommit(uCtx, st, coord, cfg, configDir, profileID, yamlBody, commit)
		},
		ValidateAndApplyActive: func(uCtx context.Context, profileID string, yamlBody []byte) error {
			return validateAndApplyActiveProfile(uCtx, st, coord, cfg, configDir, profileID, yamlBody)
		},
		Logger: func(level, msg string) {
			logMgr.Emit("scheduler", level, msg)
		},
	})
	coord.SetScheduler(profileScheduler)
	webFS := embeddedWebFS()
	srv = api.NewServerWithDeps(api.Deps{
		Store:                st,
		Tracker:              tracker,
		Proxies:              proxyPoller,
		ProbeRunner:          probeRunner,
		WebDistDir:           cfg.WebDistDir,
		WebFS:                webFS,
		Mihomo:               kernelMgr.Client(),
		MihomoURL:            cfg.MihomoURL,
		Kernel:               kernelMgr,
		Logs:                 logMgr,
		PolicyMeta:           policyMetaPtr,
		RepoRules:            repoRules,
		RuleMatcher:          ruleMatcher,
		Checker:              checker,
		Profile:              profilePtr,
		ProfileLoaded:        cfg.ProfileLoaded,
		SysProxy:             sysProxyMgr,
		Assets:               assetsMgr,
		Fetcher:              subFetcher,
		DataDir:              dataDir,
		ConfigDir:            configDir,
		ServiceAvailableFn:   coord.ServiceAvailable,
		SetServiceAvailable:  coord.SetServiceAvailable,
		ServiceInstaller:     svcMgr,
		ServiceConnectFn:     kernelRT.TryConnectService,
		ServiceDisconnectFn:  kernelRT.DisconnectToManaged,
		Autostart:            autostartMgr,
		ProfileScheduler:     profileScheduler,
		ExePath:              exePath,
		EventBus:             coord.EventBus(),
		Apply:                coord.ApplyCoordinator(),
		RoutingMode:          coord.RoutingMode,
		SetRoutingMode:       coord.SetRoutingMode,
		SetLogStreamLevel:    coord.SetLogStreamLevel,
		PublishSysProxyState: coord.PublishSysProxyState,
		RefreshCollectors: func(rctx context.Context) {
			coord.SyncKernelClient(rctx, kernelMgr.Client())
		},
		Options: api.ServerOptions{
			AuthToken:    authToken,
			AllowDevCORS: cfg.AllowDevCORS,
		},
	})
	httpSrv := api.NewHTTPServer(cfg.ListenAddr, srv.Handler())
	httpSrv.MaxHeaderBytes = 1 << 20

	secretState := "unset"
	if cfg.Secret != "" {
		secretState = "loaded"
	}
	webState := "none"
	if cfg.WebDistDir != "" {
		webState = cfg.WebDistDir
	} else if webFS != nil {
		webState = "embedded"
	}
	startMsg := fmt.Sprintf("starline %s listening on %s (kernel=%s, secret=%s, token_file=%s, dev_cors=%v, db=%s, logs=%s, web_dist=%s, blacklist=%d)",
		config.Version, dashboardURL, kernelMgr.Mode(), secretState, tokenFile, cfg.AllowDevCORS, cfg.DBPath, cfg.LogDir, webState, redact.BlacklistCount())
	logMgr.Info("system", startMsg)
	fmt.Fprintln(opts.out, startMsg)

	// Bind listener synchronously so startup failures and `--open` race conditions never happen.
	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		stop()
		closeBG()
		coord.StopLogStream()
		if netWatcherStarted {
			netWatcher.Stop()
		}
		probeRunner.Stop()
		doneEarly := make(chan struct{})
		go func() {
			wg.Wait()
			close(doneEarly)
		}()
		select {
		case <-doneEarly:
			closeStore()
		case <-time.After(3 * time.Second):
		}
		return apiclient.WrapExitErr(apiclient.ExitRuntimeErr, fmt.Sprintf("listen %s failed", cfg.ListenAddr), err)
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- httpSrv.Serve(ln)
	}()

	// Sync initial Mihomo routing mode asynchronously so a hung kernel never delays UI startup.
	if mc := kernelMgr.Client(); mc != nil {
		spawnBG(func() {
			cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			if rc, err := mc.GetConfigs(cctx); err == nil && rc.Mode != "" {
				coord.SetRoutingMode(rc.Mode)
			}
		})
	}

	profileScheduler.Start(ctx)
	defer profileScheduler.Stop()

	if automationCfg.AutoStartKernel && kernelMgr.Mode() != "external" && kernelMgr.Capabilities().ManageLifecycle {
		spawnBG(func() {
			actx, acancel := context.WithTimeout(ctx, 20*time.Second)
			defer acancel()
			if err := srv.AutoStartActiveProfile(actx); err != nil {
				logMgr.Warn("system", fmt.Sprintf("auto-start active profile kernel skipped/failed: %s", redact.Text(err.Error())))
				return
			}
			if kst, stErr := kernelMgr.Status(actx); stErr == nil && kst.Connected {
				logMgr.Info("system", fmt.Sprintf("auto-start kernel ready (mode=%s, mixed_port=%d, preferred_port=%d, auto_shifted=%v)", kst.Mode, kst.MixedPort, kst.PreferredPort, kst.PortAutoShifted))
				if kst.MixedPort > 0 {
					srv.SetCurrentProxyURL(fmt.Sprintf("http://127.0.0.1:%d", kst.MixedPort))
				}
				srv.ApplyStartupTakeover(actx, automationCfg)
			}
		})
	}

	shouldOpen := opts.serveCfg.open || (!opts.serveCfg.noTray && !opts.serveCfg.silent)
	coord.SetWindowVisible(shouldOpen)
	winapp.SetWindowVisibilityHandler(coord.SetWindowVisible)
	defer winapp.SetWindowVisibilityHandler(nil)

	var tray *winapp.Tray
	if !opts.serveCfg.noTray {
		refreshCh := make(chan struct{}, 1)
		coord.SetRefreshTray(func() {
			notifyTrayRefresh(refreshCh)
		})
		tray = startTray(ctx, trayWiring{
			dashboardURL:        dashboardURL,
			dataDir:             dataDir,
			logDir:              cfg.LogDir,
			fallbackProxyURL:    cfg.ProxyURL,
			kernelMgr:           kernelMgr,
			sysProxyMgr:         sysProxyMgr,
			st:                  st,
			logMgr:              logMgr,
			coord:               coord,
			safeDisableSysProxy: safeDisableSysProxy,
			runExitCleanup:      runExitCleanup,
			windowVisible:       coord.WindowVisible,
			setWindowVisible:    coord.SetWindowVisible,
			spawnBG:             spawnBG,
			stop:                stop,
			refreshCh:           refreshCh,
		})
	}

	var openDone chan struct{}
	if shouldOpen {
		done := make(chan struct{})
		started := spawnBG(func() {
			defer close(done)
			if ctx.Err() != nil {
				return
			}
			if err := winapp.OpenNativeWindow(dashboardURL, dataDir); err != nil {
				logMgr.Warn("system", fmt.Sprintf("auto-open dashboard failed: %v", err))
			}
		})
		if started {
			openDone = done
		}
	}

	var serveErr error
	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr = apiclient.WrapExitErr(apiclient.ExitRuntimeErr, "http server error", err)
		}
	case <-ctx.Done():
	}

	// Graceful shutdown order:
	// cancel ctx -> closeBG -> stop logStream, netWatcher, profileScheduler ->
	// close SSE brokers (EventBus + logMgr subscribers) -> httpSrv.Shutdown(5s) ->
	// wait openWindow -> CloseNativeWindow(3s) -> tray.Stop(3s) -> safeDisableSysProxy (once) ->
	// kernelMgr.Stop(5s, once) -> probeRunner.Stop() -> wg.Wait() -> WAL TRUNCATE -> st.Close()
	stop()
	closeBG()

	coord.StopLogStream()

	if netWatcherStarted {
		netWatcher.Stop()
	}
	profileScheduler.Stop()

	coord.EventBus().Close()
	logMgr.CloseSubscribers()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = httpSrv.Shutdown(shutdownCtx)
	cancel()

	if openDone != nil {
		select {
		case <-openDone:
		case <-time.After(2 * time.Second):
		}
	}
	winapp.CloseNativeWindow()

	if tray != nil {
		tray.Stop()
	}

	runExitCleanup(5 * time.Second)

	probeRunner.Stop()

	doneCh := make(chan struct{})
	go func() {
		wg.Wait()
		close(doneCh)
	}()
	select {
	case <-doneCh:
		cpCtx, cpCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = st.Checkpoint(cpCtx, "TRUNCATE")
		cpCancel()
		closeStore()
	case <-time.After(6 * time.Second):
		logMgr.Warn("system", "timed out waiting for collectors to exit; skipping final WAL truncate and db close")
	}

	return serveErr
}
