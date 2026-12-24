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
	"sync/atomic"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"starline/internal/api"
	"starline/internal/assets"
	"starline/internal/cfgcheck"
	"starline/internal/collector"
	"starline/internal/config"
	"starline/internal/kernel"
	"starline/internal/logging"
	"starline/internal/mihomo"
	"starline/internal/netguard"
	"starline/internal/probe"
	"starline/internal/profile"
	"starline/internal/redact"
	"starline/internal/rules"
	"starline/internal/store"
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

func runServe(cmd *cobra.Command, opts *cliOptions) error {
	cfg := opts.serveCfg.cfg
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
	if err := config.ResolvePathsAndSecrets(&cfg); err != nil {
		return wrapExitErr(ExitRuntimeErr, "config error", err)
	}
	if !isLoopbackAddr(cfg.ListenAddr) {
		return exitErr(ExitBadArgs, "refusing non-loopback listen address %q (only 127.0.0.1/localhost/::1 allowed)", cfg.ListenAddr)
	}

	port := winapp.ExtractPort(cfg.ListenAddr, 9099)
	dashboardURL := fmt.Sprintf("http://127.0.0.1:%d", port)

	// Single-instance Named Mutex (port-independent) — strictly in serve mode!
	releaseMutex, alreadyRunning, err := winapp.AcquireSingleInstance()
	if err != nil {
		return wrapExitErr(ExitRuntimeErr, "single-instance lock failed", err)
	}
	if alreadyRunning {
		if opts.serveCfg.noTray {
			return exitErr(ExitBusy, "starline is already running (single-instance lock held)")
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
			return wrapExitErr(ExitRuntimeErr, "auth token generation failed", err)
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
		return wrapExitErr(ExitRuntimeErr, "write auth token file failed", err)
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
		return wrapExitErr(ExitRuntimeErr, "logging init failed", err)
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
		return wrapExitErr(ExitRuntimeErr, "sqlite open failed", err)
	}
	defer func() { _ = st.Close() }()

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

	// Select kernel mode: default ManagedMihomoAdapter; fall back to ExternalMihomoAdapter
	// only when STARLINE_EXTERNAL=1 or an explicit --mihomo-url is supplied with no local core binary.
	explicitExternal := envFlagTrue("STARLINE_EXTERNAL")
	explicitMihomoURL := cmd.Flags().Changed("mihomo-url") || strings.TrimSpace(os.Getenv("STARLINE_MIHOMO_URL")) != ""
	resolvedExe := kernel.ResolveExePath(cfg.MihomoExePath, dataDir)
	useExternal := explicitExternal || (explicitMihomoURL && resolvedExe == "")

	var kernelMgr kernel.Manager
	var tracker *collector.ConnTracker
	var proxyPoller *collector.ProxyPoller
	var checker *cfgcheck.Checker
	var mihomoLogsMu sync.Mutex
	var mihomoLogsCancel context.CancelFunc

	startMihomoLogStream := func(mc *mihomo.Client) {
		if mc == nil {
			return
		}
		mihomoLogsMu.Lock()
		if mihomoLogsCancel != nil {
			mihomoLogsCancel()
			mihomoLogsCancel = nil
		}
		lctx, lcancel := context.WithCancel(ctx)
		mihomoLogsCancel = lcancel
		mihomoLogsMu.Unlock()

		ls := collector.NewLogStream(mc, logMgr, cfg.LogLevel)
		go ls.Run(lctx)
	}

	syncRuntimeClient := func(mc *mihomo.Client) {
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
			startMihomoLogStream(mc)
			go func() {
				pctx, pcancel := context.WithTimeout(ctx, 5*time.Second)
				defer pcancel()
				if tracker != nil {
					tracker.PollOnce(pctx)
				}
				if proxyPoller != nil {
					proxyPoller.PollOnce(pctx)
				}
			}()
			return
		}
		mihomoLogsMu.Lock()
		if mihomoLogsCancel != nil {
			mihomoLogsCancel()
			mihomoLogsCancel = nil
		}
		mihomoLogsMu.Unlock()
	}

	if useExternal {
		kernelMgr = kernel.NewExternalMihomoAdapter(mihomo.NewClient(cfg.MihomoURL, cfg.Secret), cfg.MihomoURL).WithProxyURL(cfg.ProxyURL)
		logMgr.Info("system", fmt.Sprintf("kernel mode=external (controller=%s)", cfg.MihomoURL))
	} else {
		mixedPort := parsePortFromURL(cfg.ProxyURL, kernel.DefaultMixedPort)
		if !cmd.Flags().Changed("proxy-url") && strings.TrimSpace(os.Getenv("STARLINE_PROXY_URL")) == "" {
			if saved, found, gErr := st.GetAppState(ctx, "mixed_port"); gErr == nil && found {
				if p, pErr := strconv.Atoi(strings.TrimSpace(saved)); pErr == nil && p > 0 && p <= 65535 {
					mixedPort = p
				}
			}
		}
		ctrlPort := parsePortFromURL(cfg.MihomoURL, kernel.DefaultControllerPort)
		kernelMgr = kernel.NewManagedMihomoAdapter(kernel.ManagedOptions{
			ExePath:        cfg.MihomoExePath,
			DataDir:        dataDir,
			WorkDir:        coreDir,
			ConfigDir:      configDir,
			MixedPort:      mixedPort,
			ControllerPort: ctrlPort,
			Logger: func(level, msg string) {
				logMgr.Emit("kernel", level, msg)
			},
			OnStateChange: func(state string) {
				logMgr.Info("kernel", fmt.Sprintf("managed kernel state -> %s", state))
				if state == kernel.StateRunning {
					syncRuntimeClient(kernelMgr.Client())
				} else if state == kernel.StateStopped || state == kernel.StateDegraded {
					syncRuntimeClient(nil)
				}
			},
		})
		if resolvedExe == "" {
			logMgr.Info("system", fmt.Sprintf("kernel mode=managed (state=stopped, place mihomo binary under %s)", coreDir))
		} else {
			logMgr.Info("system", fmt.Sprintf("kernel mode=managed (exe=%s, mixed_port=%d)", resolvedExe, mixedPort))
		}
	}

	assetsMgr := assets.NewManager(assets.Options{CoreDir: coreDir})
	subFetcher := profile.NewFetcher(netguard.Options{}, profile.DefaultMaxBodyBytes)

	tracker = collector.NewConnTracker(kernelMgr.Client(), st, cfg.PollInterval)
	tracker.SetLogger(logMgr)

	proxyPoller = collector.NewProxyPoller(kernelMgr.Client(), st, cfg.ProxyInterval)
	proxyPoller.SetLogger(logMgr)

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

	probeProxyURL := cfg.ProxyURL
	if mp := kernelMgr.MixedPort(); mp > 0 {
		probeProxyURL = fmt.Sprintf("http://127.0.0.1:%d", mp)
	}
	probeRunner, err := probe.NewRunner(ctx, probeProxyURL, st, tracker.FindChainByHost)
	if err != nil {
		return wrapExitErr(ExitRuntimeErr, "probe runner init failed", err)
	}
	probeRunner.SetLogger(logMgr)

	checker = cfgcheck.NewChecker(cfg, kernelMgr.Client())

	var currentMode atomic.Value
	currentMode.Store("rule")
	refreshMode := func(rctx context.Context) {
		mc := kernelMgr.Client()
		if mc == nil {
			return
		}
		cctx, cancel := context.WithTimeout(rctx, 3*time.Second)
		defer cancel()
		if rc, err := mc.GetConfigs(cctx); err == nil && rc.Mode != "" {
			currentMode.Store(strings.ToLower(rc.Mode))
		}
	}
	refreshMode(ctx)

	var wg sync.WaitGroup
	startBG := func(fn func(context.Context)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn(ctx)
		}()
	}
	// Both collectors are nil-client safe and receive live clients dynamically via OnStateChange.
	startBG(tracker.Run)
	startBG(proxyPoller.Run)
	if kernelMgr.Client() != nil {
		startMihomoLogStream(kernelMgr.Client())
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
	srv := api.NewServerWithDeps(api.Deps{
		Store:         st,
		Tracker:       tracker,
		Proxies:       proxyPoller,
		ProbeRunner:   probeRunner,
		WebDistDir:    cfg.WebDistDir,
		Mihomo:        kernelMgr.Client(),
		MihomoURL:     cfg.MihomoURL,
		Kernel:        kernelMgr,
		Logs:          logMgr,
		PolicyMeta:    policyMetaPtr,
		RepoRules:     repoRules,
		RuleMatcher:   ruleMatcher,
		Checker:       checker,
		Profile:       profilePtr,
		ProfileLoaded: cfg.ProfileLoaded,
		SysProxy:      sysProxyMgr,
		Assets:        assetsMgr,
		Fetcher:       subFetcher,
		DataDir:       dataDir,
		ConfigDir:     configDir,
		Options: api.ServerOptions{
			AuthToken:    authToken,
			AllowDevCORS: cfg.AllowDevCORS,
		},
	})
	httpSrv := api.NewHTTPServer(cfg.ListenAddr, srv.Handler())

	secretState := "unset"
	if cfg.Secret != "" {
		secretState = "loaded"
	}
	webState := "none"
	if cfg.WebDistDir != "" {
		webState = cfg.WebDistDir
	}
	startMsg := fmt.Sprintf("starline %s listening on %s (kernel=%s, secret=%s, token_file=%s, dev_cors=%v, db=%s, logs=%s, web_dist=%s, blacklist=%d)",
		config.Version, dashboardURL, kernelMgr.Mode(), secretState, tokenFile, cfg.AllowDevCORS, cfg.DBPath, cfg.LogDir, webState, redact.BlacklistCount())
	logMgr.Info("system", startMsg)
	fmt.Fprintln(opts.out, startMsg)

	// Bind listener synchronously so startup failures and `--open` race conditions never happen.
	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		stop()
		return wrapExitErr(ExitRuntimeErr, fmt.Sprintf("listen %s failed", cfg.ListenAddr), err)
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- httpSrv.Serve(ln)
	}()

	// Optional Windows system tray (--no-tray skips cleanly for headless/automation).
	var tray *winapp.Tray
	if !opts.serveCfg.noTray {
		tray = winapp.NewTrayWithConfig("starline — Starline 网络工作台", winapp.TrayConfig{
			OnOpenDashboard: func() {
				if err := winapp.OpenAppWindow(dashboardURL); err != nil {
					logMgr.Warn("system", fmt.Sprintf("open dashboard failed: %v", err))
				}
			},
			OnSwitchMode: func(mode string) {
				mc := kernelMgr.Client()
				if mc == nil {
					logMgr.Warn("system", "tray switch mode ignored: kernel client not active")
					return
				}
				mctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				prev, _ := currentMode.Load().(string)
				start := time.Now()
				err := mc.PatchMode(mctx, mode)
				result := "ok"
				errMsg := ""
				if err != nil {
					result = "err"
					errMsg = redact.Text(err.Error())
					logMgr.Warn("system", fmt.Sprintf("tray switch mode to %s failed: %s", mode, errMsg))
				} else {
					currentMode.Store(mode)
					logMgr.Info("system", fmt.Sprintf("tray switched mode: %s -> %s", prev, mode))
				}
				_, _ = st.InsertControlAudit(context.Background(), store.ControlAuditRecord{
					TS:         time.Now().UTC(),
					Actor:      "ui",
					Action:     "tray_set_mode",
					Target:     mode,
					BeforeJSON: fmt.Sprintf(`{"mode":%q}`, prev),
					AfterJSON:  fmt.Sprintf(`{"mode":%q}`, mode),
					Result:     result,
					ElapsedMS:  time.Since(start).Milliseconds(),
					ErrorMsg:   errMsg,
				})
			},
			OnHealthCheck: func() {
				hctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				status, err := kernelMgr.Status(hctx)
				if err != nil || !status.Connected {
					tray.UpdateTooltip(fmt.Sprintf("starline — 内核 %s", status.State))
					logMgr.Warn("system", fmt.Sprintf("tray health check: kernel disconnected (state=%s)", status.State))
					return
				}
				if status.Mode != "" {
					currentMode.Store(strings.ToLower(status.Mode))
				}
				tray.UpdateTooltip(fmt.Sprintf("starline — %s | Mihomo %s", status.Mode, status.Version))
				logMgr.Info("system", fmt.Sprintf("tray health check: ok (mode=%s, version=%s)", status.Mode, status.Version))
			},
			OnOpenLogs: func() {
				if err := winapp.OpenFolder(cfg.LogDir); err != nil {
					logMgr.Warn("system", fmt.Sprintf("open logs folder failed: %v", err))
				}
			},
			OnToggleSysProxy: func() {
				stProxy, err := sysProxyMgr.Status()
				if err != nil {
					logMgr.Warn("system", fmt.Sprintf("tray sysproxy status failed: %v", err))
					return
				}
				if stProxy.Dirty && stProxy.Enabled {
					if err := sysProxyMgr.Disable(); err != nil {
						logMgr.Warn("system", fmt.Sprintf("tray sysproxy disable failed: %v", err))
						return
					}
					logMgr.Info("system", "tray disabled system proxy")
					return
				}
				mp := kernelMgr.MixedPort()
				if mp <= 0 {
					mp = parsePortFromURL(cfg.ProxyURL, kernel.DefaultMixedPort)
				}
				server := fmt.Sprintf("127.0.0.1:%d", mp)
				if err := sysProxyMgr.Enable(server, sysproxy.DefaultBypass); err != nil {
					logMgr.Warn("system", fmt.Sprintf("tray sysproxy enable failed: %v", err))
					return
				}
				logMgr.Info("system", fmt.Sprintf("tray enabled system proxy (%s)", server))
			},
			OnResume: func() {
				logMgr.Info("system", "system resumed from sleep; checking kernel status")
				rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				if status, err := kernelMgr.Status(rctx); err == nil {
					logMgr.Info("system", fmt.Sprintf("post-resume kernel state=%s connected=%v", status.State, status.Connected))
				}
			},
			OnShutdown: func() {
				logMgr.Info("system", "WM_ENDSESSION received; restoring system proxy and shutting down")
				safeDisableSysProxy()
				if kernelMgr.Capabilities().ManageLifecycle {
					sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					_ = kernelMgr.Stop(sctx)
					cancel()
				}
				stop()
			},
			OnQuit: func() {
				logMgr.Info("system", "tray quit requested")
				stop()
			},
			CurrentMode: func() string {
				if v, ok := currentMode.Load().(string); ok {
					return v
				}
				return "rule"
			},
			SysProxyEnabled: func() bool {
				stProxy, err := sysProxyMgr.Status()
				return err == nil && stProxy.Enabled
			},
		})
		if err := tray.Start(); err != nil {
			logMgr.Warn("system", fmt.Sprintf("system tray disabled: %v", err))
			tray = nil
		}
	}

	if opts.serveCfg.open {
		go func() {
			if err := winapp.OpenAppWindow(dashboardURL); err != nil {
				logMgr.Warn("system", fmt.Sprintf("auto-open dashboard failed: %v", err))
			}
		}()
	}

	var serveErr error
	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr = wrapExitErr(ExitRuntimeErr, "http server error", err)
		}
	case <-ctx.Done():
	}

	// Graceful shutdown order:
	// httpSrv.Shutdown(5s) -> stop tray -> restore sysproxy (if owned) -> stop managed kernel
	// -> cancel collectors/probes/logs -> wg.Wait() -> WAL TRUNCATE -> db.Close() -> logs.Close() -> releaseMutex()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = httpSrv.Shutdown(shutdownCtx)
	cancel()

	if tray != nil {
		tray.Stop()
	}

	safeDisableSysProxy()

	if kernelMgr.Capabilities().ManageLifecycle {
		kctx, kcancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := kernelMgr.Stop(kctx); err != nil {
			logMgr.Warn("system", fmt.Sprintf("managed kernel stop on exit warning: %v", err))
		}
		kcancel()
	}

	mihomoLogsMu.Lock()
	if mihomoLogsCancel != nil {
		mihomoLogsCancel()
		mihomoLogsCancel = nil
	}
	mihomoLogsMu.Unlock()

	stop()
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
	case <-time.After(6 * time.Second):
		logMgr.Warn("system", "timed out waiting for collectors to exit; skipping final WAL truncate")
	}

	return serveErr
}
