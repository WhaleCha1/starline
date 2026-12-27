package api

import (
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"starline/internal/assets"
	"starline/internal/config"
	"starline/internal/diagbundle"
	"starline/internal/events"
	"starline/internal/kernel"
	"starline/internal/redact"
	"starline/internal/sysproxy"
)

func (s *Server) expectedProxyServer() string {
	if s.kernel != nil && s.kernel.MixedPort() > 0 {
		return fmt.Sprintf("127.0.0.1:%d", s.kernel.MixedPort())
	}
	pu := s.currentProxyURL()
	if pu == "" {
		return ""
	}
	pu = strings.TrimPrefix(pu, "http://")
	pu = strings.TrimPrefix(pu, "https://")
	if idx := strings.IndexByte(pu, '/'); idx >= 0 {
		pu = pu[:idx]
	}
	return pu
}

func isValidLoopbackServer(raw string) bool {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimPrefix(s, "https://")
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

// GET /api/sysproxy
func (s *Server) handleGetSysProxy(w http.ResponseWriter, r *http.Request) {
	if s.sysProxy == nil {
		writeJSON(w, http.StatusOK, SysProxyStatusResponse{
			Status:         sysproxy.Status{Supported: false},
			ExpectedServer: s.expectedProxyServer(),
		})
		return
	}
	st, err := s.sysProxy.Status()
	if err != nil {
		writeError(w, http.StatusInternalServerError, redact.Text(err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, SysProxyStatusResponse{
		Status:         st,
		ExpectedServer: s.expectedProxyServer(),
	})
}

// POST /api/sysproxy
func (s *Server) handlePostSysProxy(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.sysProxy == nil {
		writeError(w, http.StatusServiceUnavailable, "system proxy manager not configured")
		return
	}
	var req SysProxyActionRequest
	if err := decodeJSONBody(w, r, 4096, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	ctx := r.Context()

	s.tunMu.Lock()
	defer s.tunMu.Unlock()
	var recoveredPtr *bool
	var opErr error
	switch action {
	case "enable":
		if s.kernel != nil {
			st, stErr := s.kernel.Status(r.Context())
			if stErr == nil && (st.State == kernel.StateStopped || st.State == kernel.StateDegraded) {
				writeJSON(w, http.StatusConflict, map[string]any{
					"error": "内核尚未启动，请先导入配置并启动内核后再开启系统代理",
					"code":  "kernel_not_running",
				})
				return
			}
		}
		server := strings.TrimSpace(req.Server)
		if server == "" {
			server = s.expectedProxyServer()
		}
		if server == "" || !isValidLoopbackServer(server) {
			writeError(w, http.StatusBadRequest, "valid loopback proxy server (host:port) is required")
			return
		}
		server = strings.TrimPrefix(strings.TrimPrefix(server, "http://"), "https://")
		bypass := strings.TrimSpace(req.Bypass)
		if bypass == "" {
			bypass = sysproxy.DefaultBypass
		}
		opErr = s.sysProxy.Enable(server, bypass)
	case "disable":
		opErr = s.sysProxy.Disable()
	case "recover":
		rec, err := s.sysProxy.RecoverIfDirty()
		recoveredPtr = &rec
		opErr = err
	default:
		writeError(w, http.StatusBadRequest, "action must be enable, disable, or recover")
		return
	}

	if opErr != nil {
		s.writeAudit(ctx, r, "sysproxy."+action, action, nil, nil, "err", started, opErr.Error())
		if opErr == sysproxy.ErrUnsupported {
			writeError(w, http.StatusBadRequest, opErr.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, redact.Text(opErr.Error()))
		return
	}

	st, _ := s.sysProxy.Status()
	resp := SysProxyActionResponse{
		OK:             true,
		Action:         action,
		Recovered:      recoveredPtr,
		Status:         st,
		ExpectedServer: s.expectedProxyServer(),
	}
	s.publishProxyState(action, st)
	s.writeAudit(ctx, r, "sysproxy."+action, action, nil, map[string]any{"enabled": st.Enabled, "dirty": st.Dirty}, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) publishProxyState(action string, st sysproxy.Status) {
	if s.publishSysProxyStateFn != nil {
		s.publishSysProxyStateFn(st)
	} else {
		s.publishEvent(events.TypeSysProxyState, map[string]any{
			"action":    action,
			"enabled":   st.Enabled,
			"owned":     st.Owned,
			"dirty":     st.Dirty,
			"server":    st.Server,
			"supported": st.Supported,
		})
	}
}

// POST /api/diag/export
func (s *Server) handleDiagExport(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	ctx := r.Context()
	now := time.Now().UTC()

	health := map[string]any{
		"ok":      true,
		"version": config.Version,
		"uptime":  int64(time.Since(s.startedAt).Seconds()),
	}
	if s.tracker != nil {
		health["mihomo_connected"] = s.tracker.Connected()
	}
	if s.kernel != nil {
		if st, err := s.kernel.Status(ctx); err == nil {
			health["kernel_state"] = st.State
			health["kernel_mode"] = st.Mode
			health["kernel_version"] = st.Version
			health["mixed_port"] = st.MixedPort
			health["restart_count"] = st.RestartCount
		}
	}

	det := s.effectiveDetection(ctx)

	var summaries []diagbundle.ProfileSummary
	var hist any
	var rel any
	if s.store != nil {
		if recs, err := s.store.ListProfileSummaries(ctx); err == nil {
			summaries = make([]diagbundle.ProfileSummary, 0, len(recs))
			for _, rec := range recs {
				status := "ready"
				if rec.LastError != "" {
					status = "error"
				} else if !rec.HasContent {
					status = "empty"
				}
				ps := diagbundle.ProfileSummary{
					ID:            rec.ID,
					Name:          rec.Name,
					Kind:          rec.Kind,
					Active:        rec.Active,
					HasURL:        rec.HasURL,
					Status:        status,
					LastError:     redact.Text(rec.LastError),
					UploadBytes:   rec.UploadBytes,
					DownloadBytes: rec.DownloadBytes,
					TotalBytes:    rec.TotalBytes,
					Warnings:      rec.Warnings,
				}
				if !rec.LastUpdatedAt.IsZero() {
					ps.LastUpdatedAt = rec.LastUpdatedAt.Format(time.RFC3339)
				}
				if !rec.ExpireAt.IsZero() {
					ps.ExpireAt = rec.ExpireAt.Format(time.RFC3339)
				}
				summaries = append(summaries, ps)
			}
		}
		if bins, err := s.store.QueryHistogramWithDetection(ctx, now.Add(-24*time.Hour), "", "", det.Effective); err == nil {
			hist = bins
		}
		if aggs, err := s.store.QueryReliabilityWithDetection(ctx, now.Add(-24*time.Hour), time.Time{}, "", det.Effective); err == nil {
			rel = aggs
		}
	}

	var assetsStatus any
	if s.assets != nil {
		raw := s.assets.Status()
		sanitized := make([]assets.AssetStatus, len(raw))
		copy(sanitized, raw)
		for i := range sanitized {
			sanitized[i].Path = sanitized[i].FileName
		}
		assetsStatus = sanitized
	}
	logDir := ""
	if s.logs != nil {
		logDir = s.logs.LogDir()
	}

	in := diagbundle.Input{
		Version:         config.Version,
		GeneratedAt:     now,
		Health:          health,
		Detection:       det,
		ProfilesSummary: summaries,
		Histogram:       hist,
		Reliability:     rel,
		Assets:          assetsStatus,
		LogDir:          logDir,
	}
	data, err := diagbundle.Build(in)
	if err != nil {
		s.writeAudit(ctx, r, "diag.export", "zip", nil, nil, "err", started, err.Error())
		writeError(w, http.StatusInternalServerError, "failed to build diagnostic bundle: "+redact.Text(err.Error()))
		return
	}

	filename := fmt.Sprintf("starline-diag-%s.zip", now.Format("20060102-150405"))
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
	s.writeAudit(ctx, r, "diag.export", filename, nil, map[string]any{"bytes": len(data)}, "ok", started, "")
}

// GET /api/assets/status
func (s *Server) handleGetAssetsStatus(w http.ResponseWriter, r *http.Request) {
	if s.assets == nil {
		writeJSON(w, http.StatusOK, AssetsStatusResponse{Assets: []assets.AssetStatus{}})
		return
	}
	list := s.assets.Status()
	if list == nil {
		list = []assets.AssetStatus{}
	}
	writeJSON(w, http.StatusOK, AssetsStatusResponse{
		Assets: list,
		Dir:    s.assets.CoreDir(),
	})
}

// POST /api/assets/sync
func (s *Server) handleSyncAssets(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.assets == nil {
		writeError(w, http.StatusServiceUnavailable, "assets manager not configured")
		return
	}
	ctx := r.Context()
	if err := s.assets.Sync(ctx, nil); err != nil {
		s.writeAudit(ctx, r, "assets.sync", "geo", nil, nil, "err", started, err.Error())
		if err == assets.ErrSyncInProgress {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusBadGateway, redact.Text(err.Error()))
		return
	}
	list := s.assets.Status()
	if list == nil {
		list = []assets.AssetStatus{}
	}
	s.writeAudit(ctx, r, "assets.sync", "geo", nil, map[string]any{"count": len(list)}, "ok", started, "")
	writeJSON(w, http.StatusOK, AssetsSyncResponse{
		OK:     true,
		Assets: list,
		Dir:    s.assets.CoreDir(),
	})
}
