package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"starline/internal/apply"
	"starline/internal/kernel"
	"starline/internal/redact"
	"starline/internal/store"
	"starline/internal/svcmgr"
	"starline/internal/svcproto"
	"starline/internal/sysproxy"
)

const (
	// AppStateAutomationConfigKey is the SQLite app_state key storing AutomationConfig JSON.
	AppStateAutomationConfigKey = "automation_config"

	// DefaultAutomationUpdateIntervalMin is the default subscription auto-update interval (12h).
	DefaultAutomationUpdateIntervalMin = 720

	maxAutomationUpdateIntervalMin     = 7 * 24 * 60
	defaultServicePollTimeout          = 15 * time.Second
	defaultServiceConnectTimeout       = 10 * time.Second
	defaultServicePollInterval         = 250 * time.Millisecond
	defaultServiceUninstallTUNTimeout  = 8 * time.Second
	defaultServiceUninstallStopTimeout = 10 * time.Second
)

// AutomationConfig represents the persisted automatic strategy settings.
type AutomationConfig struct {
	PortStrategy             string `json:"port_strategy"`
	PreferredPort            int    `json:"preferred_port"`
	AutoStartKernel          bool   `json:"auto_start_kernel"`
	AutoUpdateProfiles       bool   `json:"auto_update_profiles"`
	DefaultUpdateIntervalMin int    `json:"default_update_interval_min"`
	LaunchAtLogin            bool   `json:"launch_at_login"`
	AutoEnableSysProxy       bool   `json:"auto_enable_sysproxy"`
	AutoEnableTUN            bool   `json:"auto_enable_tun"`
}

// DefaultAutomationConfig returns the default automation settings.
func DefaultAutomationConfig() AutomationConfig {
	return AutomationConfig{
		PortStrategy:             kernel.PortStrategyAutoFallback,
		PreferredPort:            kernel.DefaultMixedPort,
		AutoStartKernel:          true,
		AutoUpdateProfiles:       true,
		DefaultUpdateIntervalMin: DefaultAutomationUpdateIntervalMin,
		LaunchAtLogin:            false,
		AutoEnableSysProxy:       false,
		AutoEnableTUN:            false,
	}
}

// LoadAutomationConfig loads automation_config from SQLite app_state, falling back
// to defaults for missing or invalid fields. If automation_config is absent and a
// legacy mixed_port key exists, that port seeds PreferredPort.
func LoadAutomationConfig(ctx context.Context, st *store.Store) (AutomationConfig, error) {
	cfg := DefaultAutomationConfig()
	if st == nil {
		return cfg, nil
	}
	raw, found, err := st.GetAppState(ctx, AppStateAutomationConfigKey)
	if err != nil {
		return cfg, err
	}
	if !found || strings.TrimSpace(raw) == "" {
		if legacy, ok, lErr := st.GetAppState(ctx, appStateMixedPortKey); lErr == nil && ok {
			if p, pErr := strconv.Atoi(strings.TrimSpace(legacy)); pErr == nil && p >= 1 && p <= 65535 {
				cfg.PreferredPort = p
			}
		}
		return cfg, nil
	}

	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return DefaultAutomationConfig(), err
	}
	cfg.PortStrategy = kernel.NormalizePortStrategy(cfg.PortStrategy)
	if cfg.PreferredPort < 1 || cfg.PreferredPort > 65535 {
		cfg.PreferredPort = kernel.DefaultMixedPort
	}
	if cfg.DefaultUpdateIntervalMin < 0 || cfg.DefaultUpdateIntervalMin > maxAutomationUpdateIntervalMin {
		cfg.DefaultUpdateIntervalMin = DefaultAutomationUpdateIntervalMin
	}
	return cfg, nil
}

func saveAutomationConfig(ctx context.Context, st *store.Store, cfg AutomationConfig) error {
	if st == nil {
		return errors.New("store not configured")
	}
	encoded, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return st.SetAppState(ctx, AppStateAutomationConfigKey, string(encoded))
}

func parseStrictPortStrategy(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case kernel.PortStrategyAutoFallback:
		return kernel.PortStrategyAutoFallback, nil
	case kernel.PortStrategyStrict:
		return kernel.PortStrategyStrict, nil
	default:
		return "", errors.New("port_strategy must be auto_fallback or strict")
	}
}

func (s *Server) resolveExePath() string {
	if p := strings.TrimSpace(s.exePath); p != "" {
		return p
	}
	if exe, err := os.Executable(); err == nil {
		return exe
	}
	return ""
}

func (s *Server) buildAutomationResponse(ctx context.Context) (AutomationSettingsResponse, error) {
	cfg, err := LoadAutomationConfig(ctx, s.store)
	if err != nil {
		cfg = DefaultAutomationConfig()
	}
	resp := AutomationSettingsResponse{
		PortStrategy:             cfg.PortStrategy,
		PreferredPort:            cfg.PreferredPort,
		AutoStartKernel:          cfg.AutoStartKernel,
		AutoUpdateProfiles:       cfg.AutoUpdateProfiles,
		DefaultUpdateIntervalMin: cfg.DefaultUpdateIntervalMin,
		LaunchAtLogin:            cfg.LaunchAtLogin,
		LaunchAtLoginSupported:   false,
		AutoEnableSysProxy:       cfg.AutoEnableSysProxy,
		AutoEnableTUN:            !s.portable && cfg.AutoEnableTUN,
	}
	if s.autostart != nil {
		if st, stErr := s.autostart.Status(); stErr == nil {
			resp.LaunchAtLoginSupported = st.Supported
			if st.Supported {
				resp.LaunchAtLogin = st.Enabled
			}
		}
	}
	return resp, nil
}

// GET /api/settings/automation
func (s *Server) handleGetAutomationSettings(w http.ResponseWriter, r *http.Request) {
	resp, err := s.buildAutomationResponse(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, redact.Text(err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// PUT /api/settings/automation
func (s *Server) handlePutAutomationSettings(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "store not configured")
		return
	}
	var req UpdateAutomationSettingsRequest
	if err := decodeJSONBody(w, r, 8192, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body: "+redact.Text(err.Error()))
		return
	}

	ctx := r.Context()
	cfg, _ := LoadAutomationConfig(ctx, s.store)
	before := cfg
	if s.portable && req.AutoEnableTUN != nil && *req.AutoEnableTUN {
		writePortableServiceError(w)
		return
	}

	if req.PortStrategy != nil {
		strategy, err := parseStrictPortStrategy(*req.PortStrategy)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		cfg.PortStrategy = strategy
	}
	if req.PreferredPort != nil {
		if *req.PreferredPort < 1 || *req.PreferredPort > 65535 {
			writeError(w, http.StatusBadRequest, "preferred_port must be between 1 and 65535")
			return
		}
		cfg.PreferredPort = *req.PreferredPort
	}
	if req.AutoStartKernel != nil {
		cfg.AutoStartKernel = *req.AutoStartKernel
	}
	if req.AutoUpdateProfiles != nil {
		cfg.AutoUpdateProfiles = *req.AutoUpdateProfiles
	}
	if req.DefaultUpdateIntervalMin != nil {
		if *req.DefaultUpdateIntervalMin < 0 || *req.DefaultUpdateIntervalMin > maxAutomationUpdateIntervalMin {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("default_update_interval_min must be between 0 and %d", maxAutomationUpdateIntervalMin))
			return
		}
		cfg.DefaultUpdateIntervalMin = *req.DefaultUpdateIntervalMin
	}
	if req.LaunchAtLogin != nil {
		if s.autostart == nil {
			writeError(w, http.StatusBadRequest, "launch_at_login is not available")
			return
		}
		st, stErr := s.autostart.Status()
		if stErr != nil {
			s.writeAudit(ctx, r, "settings.automation.update", AppStateAutomationConfigKey, before, req, "err", started, stErr.Error())
			writeError(w, http.StatusInternalServerError, redact.Text(stErr.Error()))
			return
		}
		if !st.Supported {
			writeError(w, http.StatusBadRequest, "launch_at_login is not supported on this platform")
			return
		}
		if err := s.autostart.SetEnabled(*req.LaunchAtLogin, s.resolveExePath()); err != nil {
			s.writeAudit(ctx, r, "settings.automation.update", AppStateAutomationConfigKey, before, req, "err", started, err.Error())
			writeError(w, http.StatusInternalServerError, "failed to update launch_at_login: "+redact.Text(err.Error()))
			return
		}
		cfg.LaunchAtLogin = *req.LaunchAtLogin
	}
	if req.AutoEnableSysProxy != nil {
		cfg.AutoEnableSysProxy = *req.AutoEnableSysProxy
	}
	if req.AutoEnableTUN != nil {
		cfg.AutoEnableTUN = *req.AutoEnableTUN
	}

	if err := saveAutomationConfig(ctx, s.store, cfg); err != nil {
		s.writeAudit(ctx, r, "settings.automation.update", AppStateAutomationConfigKey, before, cfg, "err", started, err.Error())
		writeError(w, http.StatusInternalServerError, redact.Text(err.Error()))
		return
	}

	if (req.PortStrategy != nil || req.PreferredPort != nil) && s.kernel != nil {
		if pc, ok := s.kernel.(interface{ SetPortPolicy(string, int) }); ok {
			pc.SetPortPolicy(cfg.PortStrategy, cfg.PreferredPort)
		}
	}
	if req.AutoUpdateProfiles != nil && s.profileScheduler != nil {
		s.profileScheduler.SetEnabled(cfg.AutoUpdateProfiles)
	}

	resp, _ := s.buildAutomationResponse(ctx)
	s.writeAudit(ctx, r, "settings.automation.update", AppStateAutomationConfigKey, before, resp, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

func isLoopbackProxyServer(server string) bool {
	s := strings.TrimSpace(server)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "http://"), "https://")
	host, portStr, err := net.SplitHostPort(s)
	if err != nil {
		return false
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p < 1 || p > 65535 {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) syncOwnedSysProxy(port int) bool {
	if s.sysProxy == nil || port < 1 || port > 65535 {
		return false
	}
	st, err := s.sysProxy.Status()
	if err != nil || !st.Owned || !st.Dirty || !st.Enabled || strings.TrimSpace(st.AutoConfigURL) != "" {
		return false
	}
	if !isLoopbackProxyServer(st.Server) {
		return false
	}
	newServer := fmt.Sprintf("127.0.0.1:%d", port)
	if st.Server == newServer {
		return false
	}
	if err := s.sysProxy.Enable(newServer, st.Bypass); err != nil {
		return false
	}
	return true
}

// SetCurrentProxyURL updates the server's tracked mixed proxy URL safely.
func (s *Server) SetCurrentProxyURL(pu string) {
	s.setCurrentProxyURL(pu)
}

func (s *Server) readPortPolicy() (strategy string, preferredPort int, autoShifted bool) {
	if s.kernel != nil {
		if pc, ok := s.kernel.(interface{ PortPolicy() (string, int, bool) }); ok {
			strategy, preferredPort, autoShifted = pc.PortPolicy()
		}
		if preferredPort <= 0 {
			preferredPort = s.kernel.MixedPort()
		}
	}
	if preferredPort <= 0 {
		preferredPort = kernel.DefaultMixedPort
	}
	if strategy == "" {
		strategy = kernel.PortStrategyAutoFallback
	}
	return strategy, preferredPort, autoShifted
}

// POST /api/kernel/restore-preferred-port
func (s *Server) handleKernelRestorePreferredPort(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.kernel == nil {
		writeError(w, http.StatusServiceUnavailable, "kernel manager not configured")
		return
	}
	ctx := r.Context()
	strategy, preferredPort, autoShifted := s.readPortPolicy()
	if preferredPort < 1 || preferredPort > 65535 {
		preferredPort = kernel.DefaultMixedPort
	}

	prevPort := s.kernel.MixedPort()
	if !autoShifted && prevPort == preferredPort {
		proxyURL := fmt.Sprintf("http://127.0.0.1:%d", preferredPort)
		s.setCurrentProxyURL(proxyURL)
		writeJSON(w, http.StatusOK, RestorePreferredPortResponse{
			OK:              true,
			Port:            preferredPort,
			MixedProxyURL:   proxyURL,
			SysProxyUpdated: false,
		})
		return
	}

	if err := s.kernel.SwitchMixedPort(ctx, preferredPort); err != nil {
		s.writeAudit(ctx, r, "kernel.restore_preferred_port", strconv.Itoa(preferredPort), map[string]any{"port": prevPort}, map[string]any{"port": preferredPort}, "err", started, err.Error())
		var portErr kernel.ErrPortInUse
		if errors.As(err, &portErr) {
			writeJSON(w, http.StatusConflict, RestorePreferredPortResponse{
				OK:    false,
				Port:  portErr.Port,
				Code:  "port_in_use",
				Error: redact.Text(err.Error()),
			})
			return
		}
		s.writeKernelErr(w, err)
		return
	}

	newProxyURL := fmt.Sprintf("http://127.0.0.1:%d", preferredPort)
	s.setCurrentProxyURL(newProxyURL)
	if s.store != nil {
		if err := s.store.SetAppState(ctx, appStateMixedPortKey, strconv.Itoa(preferredPort)); err != nil && s.logs != nil {
			s.logs.Warn("system", "persist legacy mixed_port on restore warning: "+redact.Text(err.Error()))
		}
		if cfg, lerr := LoadAutomationConfig(ctx, s.store); lerr == nil {
			strategy = cfg.PortStrategy
			cfg.PreferredPort = preferredPort
			if serr := saveAutomationConfig(ctx, s.store, cfg); serr != nil && s.logs != nil {
				s.logs.Warn("system", "persist preferred_port on restore warning: "+redact.Text(serr.Error()))
			}
		} else if s.logs != nil {
			s.logs.Warn("system", "load automation config on restore warning: "+redact.Text(lerr.Error()))
		}
	}
	if pc, ok := s.kernel.(interface{ SetPortPolicy(string, int) }); ok {
		pc.SetPortPolicy(strategy, preferredPort)
	}
	sysProxyUpdated := s.syncOwnedSysProxy(preferredPort)
	s.refreshCollectorsFromKernel(ctx)

	resp := RestorePreferredPortResponse{
		OK:              true,
		Port:            preferredPort,
		MixedProxyURL:   newProxyURL,
		SysProxyUpdated: sysProxyUpdated,
	}
	s.writeAudit(ctx, r, "kernel.restore_preferred_port", strconv.Itoa(preferredPort), map[string]any{"port": prevPort}, resp, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

func serviceConnectAttemptTimeout(remaining time.Duration) time.Duration {
	if remaining > 0 && remaining < defaultServiceConnectTimeout {
		return remaining
	}
	return defaultServiceConnectTimeout
}

func (s *Server) pollServiceConnect(ctx context.Context) bool {
	if s.serviceConnectFn == nil {
		return false
	}
	timeout := s.servicePollTimeout
	if timeout <= 0 {
		timeout = defaultServicePollTimeout
	}
	interval := s.servicePollInterval
	if interval <= 0 {
		interval = defaultServicePollInterval
	}

	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false
		}
		cctx, cancel := context.WithTimeout(ctx, serviceConnectAttemptTimeout(remaining))
		connected, err := s.serviceConnectFn(cctx)
		cancel()
		if err == nil && connected {
			s.setServiceAvailable(true)
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(interval):
		}
	}
}

func (s *Server) findActiveProfileID(ctx context.Context) (string, error) {
	if s.store == nil {
		return "", nil
	}
	return s.store.GetActiveProfileID(ctx)
}

func (s *Server) findActiveProfile(ctx context.Context) (store.ProfileRecord, bool, error) {
	id, err := s.findActiveProfileID(ctx)
	if err != nil || id == "" {
		return store.ProfileRecord{}, false, err
	}
	rec, err := s.store.GetProfile(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return store.ProfileRecord{}, false, nil
		}
		return store.ProfileRecord{}, false, err
	}
	return rec, true, nil
}

func writeFileAtomic0600(targetPath string, data []byte) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".active-*.yaml")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (s *Server) pushActiveConfigToKernel(ctx context.Context) error {
	if s.kernel == nil || s.kernel.Mode() == "external" || !s.kernel.Capabilities().ManageLifecycle {
		return nil
	}
	s.apply.Lock()
	defer s.apply.Unlock()

	rec, found, err := s.findActiveProfile(ctx)
	if err != nil || !found || len(rec.ContentYAMLEnc) == 0 {
		return err
	}
	ov, err := s.store.GetProfileOverride(ctx, rec.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	compiled, err := s.compileProfile(ctx, rec, ov)
	if err != nil {
		return err
	}

	activePath := s.kernel.ActiveConfigPath()
	if activePath == "" {
		activePath = filepath.Join(s.resolveConfigDir(), "active.yaml")
	}

	st, _ := s.kernel.Status(ctx)
	activeDir := filepath.Dir(activePath)
	isServiceColdStart := s.kernel.Mode() == "service" && !(st.State == kernel.StateRunning && st.Connected)
	if isServiceColdStart {
		prevBytes, prevErr := os.ReadFile(activePath)
		hadPrev := prevErr == nil
		_, err = s.apply.ApplyYAMLLocked(ctx, apply.StagedRequest{
			ProfileID: rec.ID,
			YAML:      compiled.YAML,
			ConfigDir: activeDir,
			Commit: func(actx context.Context) error {
				if wErr := writeFileAtomic0600(activePath, compiled.YAML); wErr != nil {
					return wErr
				}
				return s.kernel.Start(actx)
			},
			Rollback: func(_ context.Context) error {
				if hadPrev {
					return writeFileAtomic0600(activePath, prevBytes)
				}
				if rmErr := os.Remove(activePath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
					return rmErr
				}
				return nil
			},
		})
		if err != nil {
			return err
		}
	} else {
		needsStart := s.kernel.Mode() != "service" && st.State != kernel.StateRunning && st.State != kernel.StateStarting
		req := apply.StagedRequest{
			ProfileID: rec.ID,
			YAML:      compiled.YAML,
			ConfigDir: activeDir,
			Kernel:    s.kernel,
		}
		if needsStart {
			req.Commit = func(actx context.Context) error {
				return s.kernel.Start(actx)
			}
		}
		if _, err := s.apply.ApplyYAMLLocked(ctx, req); err != nil {
			return err
		}
	}

	after, _ := s.kernel.Status(ctx)
	if after.MixedPort > 0 {
		s.setCurrentProxyURL(fmt.Sprintf("http://127.0.0.1:%d", after.MixedPort))
		s.syncOwnedSysProxy(after.MixedPort)
	}
	s.refreshCollectorsFromKernel(ctx)
	return nil
}

// AutoStartActiveProfile compiles the active profile and starts the managed or service
// kernel according to port_strategy. It never modifies a system proxy not owned by Starline.
func (s *Server) AutoStartActiveProfile(ctx context.Context) error {
	if s.kernel == nil || s.kernel.Mode() == "external" || !s.kernel.Capabilities().ManageLifecycle {
		return nil
	}
	if s.kernel.Mode() == "service" {
		if st, err := s.kernel.Status(ctx); err == nil && st.State == kernel.StateRunning && st.Connected {
			if st.MixedPort > 0 {
				s.setCurrentProxyURL(fmt.Sprintf("http://127.0.0.1:%d", st.MixedPort))
				s.syncOwnedSysProxy(st.MixedPort)
			}
			s.refreshCollectorsFromKernel(ctx)
			return nil
		}
	}
	return s.pushActiveConfigToKernel(ctx)
}

// ApplyStartupTakeover optionally enables TUN and/or the system proxy after the
// startup kernel is ready. Both switches default to false, and every action is
// strictly conflict-immune so external kernels, Wintun adapters, or foreign
// system proxies are never overwritten.
func (s *Server) ApplyStartupTakeover(ctx context.Context, cfg AutomationConfig) {
	if !s.portable && cfg.AutoEnableTUN {
		s.applyStartupTUN(ctx)
	}
	if cfg.AutoEnableSysProxy {
		s.applyStartupSysProxy()
	}
}

func (s *Server) logStartupTakeover(level, msg string) {
	if s.logs != nil {
		s.logs.Emit("system", level, msg)
	}
}

func (s *Server) applyStartupTUN(ctx context.Context) {
	if !s.isServiceAvailable() || s.kernel == nil || !s.kernel.Capabilities().ManageTUN {
		s.logStartupTakeover("warn", "startup takeover: skipped enabling TUN because privileged service is unavailable")
		return
	}
	if s.kernel.Mode() == "service" && s.managedKernelPID() == 0 {
		cctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		_, _ = s.kernel.Status(cctx)
		cancel()
	}
	prev := s.kernelTUNEnabled()
	coSt := s.detectCoexistence()
	if len(coSt.ExternalKernels) > 0 || (coSt.HasWintunAdapter && !prev) {
		s.logStartupTakeover("warn", fmt.Sprintf("startup takeover: skipped enabling TUN due to conflict (external_kernels=%v, has_wintun_adapter=%v)", coSt.ExternalKernels, coSt.HasWintunAdapter))
		return
	}
	if prev {
		s.logStartupTakeover("info", "startup takeover: TUN is already enabled")
		return
	}
	if err := s.kernel.SetTUN(ctx, true); err != nil {
		s.logStartupTakeover("warn", "startup takeover: failed to enable TUN: "+redact.Text(err.Error()))
		return
	}
	s.refreshCollectorsFromKernel(ctx)
	s.logStartupTakeover("info", "startup takeover: enabled TUN automatically")
}

func (s *Server) applyStartupSysProxy() {
	if s.sysProxy == nil {
		s.logStartupTakeover("warn", "startup takeover: skipped enabling system proxy because sysproxy manager is unavailable")
		return
	}
	st, err := s.sysProxy.Status()
	if err != nil {
		s.logStartupTakeover("warn", "startup takeover: skipped enabling system proxy (status error): "+redact.Text(err.Error()))
		return
	}
	if !st.Supported {
		s.logStartupTakeover("warn", "startup takeover: skipped enabling system proxy because platform is unsupported")
		return
	}
	if st.Enabled && !st.Dirty {
		s.logStartupTakeover("warn", fmt.Sprintf("startup takeover: skipped enabling system proxy because external proxy is active (%s)", redact.Text(st.Server)))
		return
	}
	server := s.expectedProxyServer()
	if server == "" || !isValidLoopbackServer(server) {
		s.logStartupTakeover("warn", "startup takeover: skipped enabling system proxy because no valid loopback proxy server is available")
		return
	}
	bypass := strings.TrimSpace(st.Bypass)
	if !st.Dirty || bypass == "" {
		bypass = sysproxy.DefaultBypass
	}
	if err := s.sysProxy.Enable(server, bypass); err != nil {
		s.logStartupTakeover("warn", "startup takeover: failed to enable system proxy: "+redact.Text(err.Error()))
		return
	}
	s.logStartupTakeover("info", fmt.Sprintf("startup takeover: enabled system proxy (%s)", server))
}

// ReloadActiveProfile recompiles and atomically reloads the currently active profile.
// Used by profile.Scheduler after a background subscription refresh receives new content.
func (s *Server) ReloadActiveProfile(ctx context.Context, profileID string) error {
	if s.store == nil {
		return errors.New("store not configured")
	}
	s.apply.Lock()
	defer s.apply.Unlock()

	rec, err := s.store.GetProfile(ctx, profileID)
	if err != nil {
		return err
	}
	if !rec.Active {
		return nil
	}
	_, _, err = s.compileAndApplyProfile(ctx, rec)
	return err
}

// POST /api/service/install
func (s *Server) handleServiceInstall(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var req ServiceConfirmRequest
	if err := decodeJSONBody(w, r, 4096, &req, true); err != nil {
		writeJSON(w, http.StatusBadRequest, ServiceInstallResponse{
			OK:    false,
			Error: "invalid JSON request body",
			Code:  "invalid_request",
		})
		return
	}
	if !req.Confirm {
		writeJSON(w, http.StatusBadRequest, ServiceInstallResponse{
			OK:    false,
			Error: "service installation requires explicit confirm=true",
			Code:  "confirm_required",
		})
		return
	}
	ctx := r.Context()
	if s.serviceInstaller == nil {
		msg := "service installer not configured"
		s.writeAudit(ctx, r, "service.install", "starline-svc", nil, nil, "err", started, msg)
		writeJSON(w, http.StatusConflict, ServiceInstallResponse{
			OK:    false,
			Error: msg,
			Code:  "service_installer_unavailable",
		})
		return
	}

	if err := s.serviceInstaller.Install(ctx, svcmgr.InstallOptions{DataDir: s.dataDir}); err != nil {
		s.writeAudit(ctx, r, "service.install", "starline-svc", nil, nil, "err", started, err.Error())
		switch {
		case errors.Is(err, svcmgr.ErrCancelled):
			writeJSON(w, http.StatusConflict, ServiceInstallResponse{
				OK:    false,
				Error: "已取消管理员授权，未安装增强服务",
				Code:  "uac_cancelled",
			})
		case errors.Is(err, svcmgr.ErrUnsupportedPlatform):
			writeJSON(w, http.StatusBadRequest, ServiceInstallResponse{
				OK:    false,
				Error: redact.Text(err.Error()),
				Code:  "unsupported_platform",
			})
		case errors.Is(err, svcmgr.ErrBinaryNotFound):
			writeJSON(w, http.StatusConflict, ServiceInstallResponse{
				OK:    false,
				Error: "未找到 starline-svc.exe 或 mihomo.exe，请先补全核心文件",
				Code:  "binary_not_found",
			})
		default:
			writeJSON(w, http.StatusInternalServerError, ServiceInstallResponse{
				OK:    false,
				Error: redact.Text(err.Error()),
				Code:  "install_failed",
			})
		}
		return
	}

	connected := s.pollServiceConnect(ctx)
	message := "增强服务已安装，正在等待服务管道就绪，可稍后点击「重新连接服务」"
	if connected {
		if pushErr := s.pushActiveConfigToKernel(ctx); pushErr != nil {
			message = "增强服务已安装并连接（推送当前配置时出现提示：" + redact.Text(pushErr.Error()) + "）"
			if s.logs != nil {
				s.logs.Warn("service", "push active config after service install failed: "+redact.Text(pushErr.Error()))
			}
		} else {
			message = "增强服务已安装并连接，可直接开启 TUN 增强模式"
		}
	}

	stResp := s.buildServiceStatusResponse(ctx)
	s.writeAudit(ctx, r, "service.install", "starline-svc", nil, map[string]any{"installed": true, "connected": connected}, "ok", started, "")
	writeJSON(w, http.StatusOK, ServiceInstallResponse{
		OK:            true,
		Installed:     true,
		Connected:     connected,
		ServiceStatus: &stResp,
		Message:       message,
	})
}

func (s *Server) enrichServiceStatus(resp *ServiceStatusResponse) {
	if resp == nil {
		return
	}
	resp.CanUpgradeKernel = false
	if resp.Available && s.kernel != nil {
		if capReader, ok := s.kernel.(interface{ SupportsUpgradeKernel() bool }); ok {
			resp.CanUpgradeKernel = capReader.SupportsUpgradeKernel()
		}
		if vr, ok := s.kernel.(interface{ ServiceVersion() string }); ok {
			resp.ServiceVersion = vr.ServiceVersion()
		}
		if pr, ok := s.kernel.(interface{ ProtocolVersion() int }); ok {
			if pv := pr.ProtocolVersion(); pv > 0 {
				resp.ProtocolVersion = pv
			}
		}
	}
	if resp.Available && resp.Connected && resp.Mode == "service" && resp.ProtocolVersion == 0 {
		resp.ProtocolVersion = svcproto.ProtocolVersion
	}
}

// POST /api/service/uninstall
func (s *Server) handleServiceUninstall(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var req ServiceConfirmRequest
	if err := decodeJSONBody(w, r, 4096, &req, true); err != nil {
		writeJSON(w, http.StatusBadRequest, ServiceUninstallResponse{
			OK:    false,
			Error: "invalid JSON request body",
			Code:  "invalid_request",
		})
		return
	}
	if !req.Confirm {
		writeJSON(w, http.StatusBadRequest, ServiceUninstallResponse{
			OK:    false,
			Error: "service uninstall requires explicit confirm=true",
			Code:  "confirm_required",
		})
		return
	}
	ctx := r.Context()
	if s.serviceInstaller == nil {
		msg := "service installer not configured"
		s.writeAudit(ctx, r, "service.uninstall", "starline-svc", nil, nil, "err", started, msg)
		writeJSON(w, http.StatusConflict, ServiceUninstallResponse{
			OK:    false,
			Error: msg,
			Code:  "service_installer_unavailable",
		})
		return
	}

	// Safely disable TUN and stop the service-managed kernel before elevating uninstall,
	// tracking each step separately so cancellation/missing binary restores connectivity even if Stop failed.
	wasRunning := false
	disabledTUNForUninstall := false
	stoppedForUninstall := false
	if s.kernel != nil && s.kernel.Mode() == "service" {
		if st, stErr := s.kernel.Status(ctx); stErr == nil {
			wasRunning = st.State == kernel.StateRunning || st.Connected
		}
		if s.kernelTUNEnabled() {
			tunCtx, tunCancel := context.WithTimeout(ctx, defaultServiceUninstallTUNTimeout)
			if tunErr := s.kernel.SetTUN(tunCtx, false); tunErr == nil {
				disabledTUNForUninstall = true
			}
			tunCancel()
		}
		stopCtx, stopCancel := context.WithTimeout(ctx, defaultServiceUninstallStopTimeout)
		if stopErr := s.kernel.Stop(stopCtx); stopErr == nil {
			stoppedForUninstall = true
		}
		stopCancel()
	}
	restoreServiceKernel := func() {
		if (!stoppedForUninstall && !disabledTUNForUninstall) || s.kernel == nil || s.kernel.Mode() != "service" {
			return
		}
		rctx, rcancel := context.WithTimeout(context.WithoutCancel(ctx), defaultServiceUninstallStopTimeout)
		defer rcancel()
		if stoppedForUninstall && wasRunning {
			if err := s.kernel.Start(rctx); err != nil {
				if s.logs != nil {
					s.logs.Warn("service", "restore kernel after cancelled uninstall failed: "+redact.Text(err.Error()))
				}
				return
			}
		}
		if disabledTUNForUninstall {
			if err := s.kernel.SetTUN(rctx, true); err != nil && s.logs != nil {
				s.logs.Warn("service", "restore TUN after cancelled uninstall failed: "+redact.Text(err.Error()))
			}
		}
		s.refreshCollectorsFromKernel(rctx)
	}

	if err := s.serviceInstaller.Uninstall(ctx); err != nil {
		s.writeAudit(ctx, r, "service.uninstall", "starline-svc", nil, nil, "err", started, err.Error())
		switch {
		case errors.Is(err, svcmgr.ErrCancelled):
			restoreServiceKernel()
			writeJSON(w, http.StatusConflict, ServiceUninstallResponse{
				OK:    false,
				Error: "已取消管理员授权，未卸载增强服务",
				Code:  "uac_cancelled",
			})
		case errors.Is(err, svcmgr.ErrUnsupportedPlatform):
			restoreServiceKernel()
			writeJSON(w, http.StatusBadRequest, ServiceUninstallResponse{
				OK:    false,
				Error: redact.Text(err.Error()),
				Code:  "unsupported_platform",
			})
		case errors.Is(err, svcmgr.ErrBinaryNotFound):
			restoreServiceKernel()
			writeJSON(w, http.StatusConflict, ServiceUninstallResponse{
				OK:    false,
				Error: "未找到 starline-svc.exe，请检查安装目录",
				Code:  "binary_not_found",
			})
		default:
			writeJSON(w, http.StatusInternalServerError, ServiceUninstallResponse{
				OK:    false,
				Error: redact.Text(err.Error()),
				Code:  "uninstall_failed",
			})
		}
		return
	}

	if s.serviceDisconnectFn != nil {
		s.serviceDisconnectFn(ctx)
	}
	s.setServiceAvailable(false)
	s.refreshCollectorsFromKernel(ctx)

	stResp := s.buildServiceStatusResponse(ctx)
	s.writeAudit(ctx, r, "service.uninstall", "starline-svc", nil, map[string]any{"uninstalled": true}, "ok", started, "")
	writeJSON(w, http.StatusOK, ServiceUninstallResponse{
		OK:            true,
		Uninstalled:   true,
		ServiceStatus: &stResp,
		Message:       "已卸载增强服务并平滑切回普通用户态内核",
	})
}

// POST /api/service/reconnect
func (s *Server) handleServiceReconnect(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	ctx := r.Context()

	var connected bool
	var connectErr error
	if s.serviceConnectFn != nil {
		cctx, cancel := context.WithTimeout(ctx, defaultServiceConnectTimeout)
		connected, connectErr = s.serviceConnectFn(cctx)
		cancel()
		if connected {
			s.setServiceAvailable(true)
			s.refreshCollectorsFromKernel(ctx)
		}
	} else if s.kernel != nil && s.kernel.Mode() == "service" {
		cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		st, err := s.kernel.Status(cctx)
		cancel()
		connected = err == nil && st.Connected
		connectErr = err
	}

	stResp := s.buildServiceStatusResponse(ctx)
	message := "暂未检测到运行中的 starline-svc 服务管道"
	if connected {
		message = "已成功连接增强服务"
	} else if connectErr != nil {
		message = "未能连接增强服务：" + redact.Text(connectErr.Error())
	}

	ok := connectErr == nil
	resLabel := "ok"
	errMsg := ""
	if connectErr != nil {
		resLabel = "err"
		errMsg = connectErr.Error()
	}
	s.writeAudit(ctx, r, "service.reconnect", "starline-svc", nil, map[string]any{"connected": connected}, resLabel, started, errMsg)
	writeJSON(w, http.StatusOK, ServiceReconnectResponse{
		OK:            ok,
		Connected:     connected,
		ServiceStatus: &stResp,
		Message:       message,
	})
}
