package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"starline/internal/config"
	"starline/internal/events"
	"starline/internal/kernel"
	"starline/internal/redact"
)

const appStateMixedPortKey = "mixed_port"

func (s *Server) buildKernelStatusResponse(r *http.Request) KernelStatusResponse {
	if s.kernel == nil {
		return KernelStatusResponse{
			Status: kernel.Status{
				State: kernel.StateStopped,
				Error: "kernel manager not configured",
			},
		}
	}
	st, _ := s.kernel.Status(r.Context())
	st.Error = redact.Text(st.Error)
	st.LastError = redact.Text(st.LastError)
	if pc, ok := s.kernel.(interface{ PortPolicy() (string, int, bool) }); ok {
		strat, pref, shifted := pc.PortPolicy()
		if st.PortStrategy == "" {
			st.PortStrategy = strat
		}
		if st.PreferredPort <= 0 {
			st.PreferredPort = pref
		}
		if !st.PortAutoShifted && shifted {
			st.PortAutoShifted = shifted
		}
	}
	proxyURL := s.currentProxyURL()
	if st.MixedPort > 0 {
		proxyURL = fmt.Sprintf("http://127.0.0.1:%d", st.MixedPort)
	}
	return KernelStatusResponse{
		Status:        st,
		MixedProxyURL: proxyURL,
		Capabilities:  s.kernel.Capabilities(),
	}
}

func (s *Server) writeKernelErr(w http.ResponseWriter, err error) {
	var portErr kernel.ErrPortInUse
	if errors.As(err, &portErr) {
		writeJSON(w, http.StatusConflict, PortInUseErrorResponse{
			Error: redact.Text(err.Error()),
			Code:  "port_in_use",
			Port:  portErr.Port,
		})
		return
	}
	if errors.Is(err, kernel.ErrUnsupported) {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if errors.Is(err, kernel.ErrKernelNotFound) {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, redact.Text(err.Error()))
}

// GET /api/kernel/status
func (s *Server) handleKernelStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.buildKernelStatusResponse(r))
}

// POST /api/kernel/start
func (s *Server) handleKernelStart(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.kernel == nil {
		writeError(w, http.StatusServiceUnavailable, "kernel manager not configured")
		return
	}
	ctx := r.Context()
	if err := s.kernel.Start(ctx); err != nil {
		s.writeAudit(ctx, r, "kernel.start", "managed", nil, nil, "err", started, err.Error())
		s.writeKernelErr(w, err)
		return
	}
	resp := s.buildKernelStatusResponse(r)
	if resp.MixedProxyURL != "" {
		s.setCurrentProxyURL(resp.MixedProxyURL)
	}
	if resp.MixedPort > 0 {
		s.syncOwnedSysProxy(resp.MixedPort)
	}
	s.refreshCollectorsFromKernel(ctx)
	s.writeAudit(ctx, r, "kernel.start", "managed", nil, map[string]any{"state": resp.State, "mixed_port": resp.MixedPort, "port_auto_shifted": resp.PortAutoShifted}, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) currentPolicyMeta() *config.PolicyMeta {
	return s.policyMeta.Load()
}

func (s *Server) reloadPolicyMeta() {
	if s.kernel == nil {
		return
	}
	activePath := strings.TrimSpace(s.kernel.ActiveConfigPath())
	if activePath == "" {
		return
	}
	meta, err := config.LoadPolicyMeta(activePath)
	if err != nil {
		return
	}
	s.policyMeta.Store(&meta)
}

func (s *Server) refreshCollectorsFromKernel(ctx context.Context) {
	s.invalidateLiveTargets()
	s.reloadPolicyMeta()
	if s.refreshCollectorsFn != nil {
		s.refreshCollectorsFn(ctx)
		return
	}
	if s.kernel == nil {
		return
	}
	mc := s.kernel.Client()
	if s.tracker != nil {
		s.tracker.SetClient(mc)
	}
	if s.proxies != nil {
		s.proxies.SetClient(mc)
	}
	if s.checker != nil {
		s.checker.SetClient(mc)
	}
	if mc == nil {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	if s.tracker != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.tracker.PollOnce(pctx)
		}()
	}
	if s.proxies != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.proxies.PollOnce(pctx)
		}()
	}
	wg.Wait()
}

// POST /api/kernel/stop
func (s *Server) handleKernelStop(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.kernel == nil {
		writeError(w, http.StatusServiceUnavailable, "kernel manager not configured")
		return
	}
	ctx := r.Context()
	if err := s.kernel.Stop(ctx); err != nil {
		s.writeAudit(ctx, r, "kernel.stop", "managed", nil, nil, "err", started, err.Error())
		s.writeKernelErr(w, err)
		return
	}
	resp := s.buildKernelStatusResponse(r)
	s.refreshCollectorsFromKernel(ctx)
	s.writeAudit(ctx, r, "kernel.stop", "managed", nil, map[string]any{"state": resp.State}, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

// POST /api/kernel/restart
func (s *Server) handleKernelRestart(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.kernel == nil {
		writeError(w, http.StatusServiceUnavailable, "kernel manager not configured")
		return
	}
	ctx := r.Context()
	if err := s.kernel.Stop(ctx); err != nil && !errors.Is(err, kernel.ErrUnsupported) {
		s.writeAudit(ctx, r, "kernel.restart", "managed", nil, nil, "err", started, err.Error())
		s.writeKernelErr(w, err)
		return
	}
	if err := s.kernel.Start(ctx); err != nil {
		s.writeAudit(ctx, r, "kernel.restart", "managed", nil, nil, "err", started, err.Error())
		s.writeKernelErr(w, err)
		return
	}
	resp := s.buildKernelStatusResponse(r)
	if resp.MixedProxyURL != "" {
		s.setCurrentProxyURL(resp.MixedProxyURL)
	}
	if resp.MixedPort > 0 {
		s.syncOwnedSysProxy(resp.MixedPort)
	}
	s.refreshCollectorsFromKernel(ctx)
	s.writeAudit(ctx, r, "kernel.restart", "managed", nil, map[string]any{"state": resp.State, "mixed_port": resp.MixedPort, "port_auto_shifted": resp.PortAutoShifted}, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

// POST /api/kernel/reload
func (s *Server) handleKernelReload(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.kernel == nil {
		writeError(w, http.StatusServiceUnavailable, "kernel manager not configured")
		return
	}
	var req KernelReloadRequest
	if err := decodeJSONBody(w, r, 4096, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	targetPath := strings.TrimSpace(req.Path)
	if targetPath != "" && isMaliciousImportPath(targetPath) {
		writeError(w, http.StatusBadRequest, "invalid or forbidden config path")
		return
	}
	ctx := r.Context()
	s.apply.Lock()
	defer s.apply.Unlock()

	if targetPath == "" {
		targetPath = s.kernel.ActiveConfigPath()
	}
	if targetPath == "" {
		writeError(w, http.StatusBadRequest, "no active configuration available to reload")
		return
	}
	if err := s.kernel.ReloadConfig(ctx, targetPath); err != nil {
		s.publishEvent(events.TypeConfigReloaded, map[string]any{"reloaded": false, "error": redact.Text(err.Error())})
		s.writeAudit(ctx, r, "kernel.reload", "active", nil, nil, "err", started, err.Error())
		s.writeKernelErr(w, err)
		return
	}
	resp := s.buildKernelStatusResponse(r)
	s.refreshCollectorsFromKernel(ctx)
	s.publishEvent(events.TypeConfigReloaded, map[string]any{"reloaded": true})
	s.writeAudit(ctx, r, "kernel.reload", "active", nil, map[string]any{"state": resp.State}, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

// POST /api/kernel/switch-port
func (s *Server) handleKernelSwitchPort(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.kernel == nil {
		writeError(w, http.StatusServiceUnavailable, "kernel manager not configured")
		return
	}
	var req KernelSwitchPortRequest
	if err := decodeJSONBody(w, r, 4096, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, "switching mixed-port requires explicit confirm=true")
		return
	}
	if req.Port < 1 || req.Port > 65535 {
		writeError(w, http.StatusBadRequest, "port must be between 1 and 65535")
		return
	}
	ctx := r.Context()
	prevPort := s.kernel.MixedPort()
	if err := s.kernel.SwitchMixedPort(ctx, req.Port); err != nil {
		s.writeAudit(ctx, r, "kernel.switch_port", strconv.Itoa(req.Port), map[string]any{"port": prevPort}, map[string]any{"port": req.Port}, "err", started, err.Error())
		s.writeKernelErr(w, err)
		return
	}

	newProxyURL := fmt.Sprintf("http://127.0.0.1:%d", req.Port)
	s.setCurrentProxyURL(newProxyURL)

	if s.store != nil {
		if err := s.store.SetAppState(ctx, appStateMixedPortKey, strconv.Itoa(req.Port)); err != nil && s.logs != nil {
			s.logs.Warn("system", "persist legacy mixed_port warning: "+redact.Text(err.Error()))
		}
		strat, _, _ := s.readPortPolicy()
		if cfg, lerr := LoadAutomationConfig(ctx, s.store); lerr != nil {
			if s.logs != nil {
				s.logs.Warn("system", "load automation config on switch-port warning: "+redact.Text(lerr.Error()))
			}
		} else {
			strat = cfg.PortStrategy
			cfg.PreferredPort = req.Port
			if serr := saveAutomationConfig(ctx, s.store, cfg); serr != nil && s.logs != nil {
				s.logs.Warn("system", "persist preferred_port on switch-port warning: "+redact.Text(serr.Error()))
			}
		}
		if pc, ok := s.kernel.(interface{ SetPortPolicy(string, int) }); ok {
			pc.SetPortPolicy(strat, req.Port)
		}
	} else if pc, ok := s.kernel.(interface{ SetPortPolicy(string, int) }); ok {
		strat, _, _ := s.readPortPolicy()
		pc.SetPortPolicy(strat, req.Port)
	}

	sysProxyUpdated := s.syncOwnedSysProxy(req.Port)
	s.refreshCollectorsFromKernel(ctx)

	resp := KernelSwitchPortResponse{
		OK:              true,
		Port:            req.Port,
		MixedProxyURL:   newProxyURL,
		SysProxyUpdated: sysProxyUpdated,
	}
	s.writeAudit(ctx, r, "kernel.switch_port", strconv.Itoa(req.Port), map[string]any{"port": prevPort}, resp, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

// POST /api/rollback
func (s *Server) handleRollback(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.kernel == nil {
		writeError(w, http.StatusServiceUnavailable, "kernel manager not configured")
		return
	}
	ctx := r.Context()
	s.apply.Lock()
	defer s.apply.Unlock()

	if err := s.kernel.Rollback(ctx); err != nil {
		s.writeAudit(ctx, r, "config.rollback", "last_good", nil, nil, "err", started, err.Error())
		s.writeKernelErr(w, err)
		return
	}
	s.refreshCollectorsFromKernel(ctx)
	st, _ := s.kernel.Status(ctx)
	st.Error = redact.Text(st.Error)
	st.LastError = redact.Text(st.LastError)
	resp := RollbackResponse{
		OK:               true,
		ActiveConfigPath: st.ActiveConfigPath,
		LastGoodPath:     st.LastGoodPath,
		Status:           st,
	}
	s.writeAudit(ctx, r, "config.rollback", "last_good", nil, map[string]any{"ok": true}, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}
