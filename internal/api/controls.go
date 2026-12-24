package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"starline/internal/cfgcheck"
	"starline/internal/kernel"
	"starline/internal/logging"
	"starline/internal/mihomo"
	"starline/internal/redact"
	"starline/internal/rules"
	"starline/internal/store"
)

const (
	maxDelayConcurrency = 8
	defaultDelayPreset  = "gstatic_204"
)

// Preset whitelist for latency tests — arbitrary URLs are strictly forbidden (SSRF defense).
var delayPresetURLs = map[string]string{
	"gstatic_204":    "https://www.gstatic.com/generate_204",
	"cloudflare_204": "https://cp.cloudflare.com/generate_204",
}

type quickProbePreset struct {
	Key   string
	Label string
	URL   string
}

const quickProbeTimeout = 3 * time.Second

// Strict whitelist for POST /api/probe/quick (arbitrary URLs are forbidden).
var quickProbePresets = []quickProbePreset{
	{Key: "gstatic_204", Label: "Google 204", URL: "https://www.gstatic.com/generate_204"},
	{Key: "cloudflare_204", Label: "Cloudflare 204", URL: "https://cp.cloudflare.com/generate_204"},
	{Key: "github_204", Label: "GitHub", URL: "https://github.com/robots.txt"},
}

func (s *Server) resolveMixedProxyURL(ctx context.Context) string {
	if mc := s.mihomoClient(); mc != nil {
		cctx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
		rc, err := mc.GetConfigs(cctx)
		cancel()
		if err == nil && rc.MixedPort > 0 {
			return fmt.Sprintf("http://127.0.0.1:%d", rc.MixedPort)
		}
	}
	if s.probeRun != nil {
		if pu := s.probeRun.ProxyURL(); pu != "" {
			return pu
		}
	}
	return ""
}

// POST /api/probe/quick
func (s *Server) handleQuickProbe(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var req QuickProbeRequest
	if err := decodeJSONBody(w, r, 4096, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body (only presets allowed; custom url is forbidden)")
		return
	}

	presetByKey := make(map[string]quickProbePreset, len(quickProbePresets))
	for _, p := range quickProbePresets {
		presetByKey[p.Key] = p
	}

	selected := make([]quickProbePreset, 0, len(quickProbePresets))
	if len(req.Presets) == 0 {
		selected = append(selected, quickProbePresets...)
	} else {
		seen := make(map[string]bool, len(req.Presets))
		for _, raw := range req.Presets {
			key := strings.TrimSpace(raw)
			p, ok := presetByKey[key]
			if !ok {
				writeError(w, http.StatusBadRequest, "invalid preset; allowed values: gstatic_204, cloudflare_204, github_204")
				return
			}
			if !seen[key] {
				seen[key] = true
				selected = append(selected, p)
			}
		}
	}

	ctx := r.Context()
	rawProxyURL := s.resolveMixedProxyURL(ctx)
	if rawProxyURL == "" {
		results := make([]QuickProbeResult, len(selected))
		for i, p := range selected {
			results[i] = QuickProbeResult{
				Preset:    p.Key,
				Label:     p.Label,
				URL:       p.URL,
				OK:        false,
				LatencyMS: 0,
				Error:     "未检测到本地代理端口，请先启动 Mihomo/Clash 内核",
			}
		}
		out := QuickProbeResponse{
			CheckedAt: store.FormatTime(time.Now().UTC()),
			ProxyURL:  "",
			ElapsedMS: time.Since(started).Milliseconds(),
			Results:   results,
		}
		s.writeAudit(ctx, r, "probe.quick", "unavailable", map[string]any{"count": len(results)}, map[string]any{"ok_count": 0, "elapsed_ms": out.ElapsedMS}, "err", started, "local mixed proxy URL unavailable")
		writeJSON(w, http.StatusOK, out)
		return
	}
	parsedProxy, err := url.Parse(rawProxyURL)
	if err != nil || (parsedProxy.Scheme != "http" && parsedProxy.Scheme != "https" && parsedProxy.Scheme != "socks5" && parsedProxy.Scheme != "socks5h") || parsedProxy.Host == "" {
		results := make([]QuickProbeResult, len(selected))
		for i, p := range selected {
			results[i] = QuickProbeResult{
				Preset:    p.Key,
				Label:     p.Label,
				URL:       p.URL,
				OK:        false,
				LatencyMS: 0,
				Error:     "本地代理地址格式无效，请检查 Mihomo 端口配置",
			}
		}
		out := QuickProbeResponse{
			CheckedAt: store.FormatTime(time.Now().UTC()),
			ProxyURL:  "",
			ElapsedMS: time.Since(started).Milliseconds(),
			Results:   results,
		}
		s.writeAudit(ctx, r, "probe.quick", "invalid_proxy", map[string]any{"count": len(results)}, map[string]any{"ok_count": 0, "elapsed_ms": out.ElapsedMS}, "err", started, "invalid local mixed proxy URL")
		writeJSON(w, http.StatusOK, out)
		return
	}
	sanitizedProxy := (&url.URL{Scheme: parsedProxy.Scheme, Host: parsedProxy.Host}).String()

	transport := &http.Transport{
		Proxy:                 http.ProxyURL(parsedProxy),
		DisableKeepAlives:     true,
		TLSHandshakeTimeout:   quickProbeTimeout,
		ResponseHeaderTimeout: quickProbeTimeout,
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Transport: transport,
		Timeout:   quickProbeTimeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	results := make([]QuickProbeResult, len(selected))
	var wg sync.WaitGroup
	for i, preset := range selected {
		wg.Add(1)
		go func(idx int, p quickProbePreset) {
			defer wg.Done()
			targetURL := p.URL
			if s.quickProbeOverrides != nil {
				if override, ok := s.quickProbeOverrides[p.Key]; ok && override != "" {
					targetURL = override
				}
			}
			t0 := time.Now()
			pctx, cancel := context.WithTimeout(ctx, quickProbeTimeout)
			defer cancel()

			hreq, err := http.NewRequestWithContext(pctx, http.MethodGet, targetURL, nil)
			if err != nil {
				results[idx] = QuickProbeResult{
					Preset:    p.Key,
					Label:     p.Label,
					URL:       p.URL,
					OK:        false,
					LatencyMS: time.Since(t0).Milliseconds(),
					Error:     redact.Text(err.Error()),
				}
				return
			}
			hreq.Header.Set("User-Agent", "starline-quick-probe/0.2")
			resp, err := client.Do(hreq)
			lat := time.Since(t0).Milliseconds()
			if err != nil {
				results[idx] = QuickProbeResult{
					Preset:    p.Key,
					Label:     p.Label,
					URL:       p.URL,
					OK:        false,
					LatencyMS: lat,
					Error:     redact.Text(err.Error()),
				}
				return
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			ok := resp.StatusCode >= 200 && resp.StatusCode < 400
			item := QuickProbeResult{
				Preset:     p.Key,
				Label:      p.Label,
				URL:        p.URL,
				OK:         ok,
				StatusCode: resp.StatusCode,
				LatencyMS:  lat,
			}
			if !ok {
				item.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
			}
			results[idx] = item
		}(i, preset)
	}
	wg.Wait()

	out := QuickProbeResponse{
		CheckedAt: store.FormatTime(time.Now().UTC()),
		ProxyURL:  sanitizedProxy,
		ElapsedMS: time.Since(started).Milliseconds(),
		Results:   results,
	}
	okCount := 0
	for _, item := range results {
		if item.OK {
			okCount++
		}
	}
	s.writeAudit(ctx, r, "probe.quick", sanitizedProxy, map[string]any{"count": len(results)}, map[string]any{"ok_count": okCount, "elapsed_ms": out.ElapsedMS}, "ok", started, "")
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) mihomoClient() *mihomo.Client {
	if s.kernel != nil {
		return s.kernel.Client()
	}
	return s.mihomo
}

// PUT /api/proxies/{group}
func (s *Server) handleSwitchProxy(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	group := strings.TrimSpace(r.PathValue("group"))
	if unesc, err := url.PathUnescape(group); err == nil && unesc != "" {
		group = unesc
	}
	if group == "" {
		writeError(w, http.StatusBadRequest, "group name is required")
		return
	}

	var req SwitchProxyRequest
	if err := decodeJSONBody(w, r, 4096, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	target := strings.TrimSpace(req.Target)
	if target == "" {
		writeError(w, http.StatusBadRequest, "target is required")
		return
	}

	mc := s.mihomoClient()
	if mc == nil {
		writeError(w, http.StatusServiceUnavailable, "mihomo controller client not configured")
		return
	}

	ctx := r.Context()
	beforeMap, _ := mc.Proxies(ctx)
	previous := ""
	if info, ok := beforeMap[group]; ok {
		previous = info.Now
	}

	if err := mc.SwitchProxy(ctx, group, target); err != nil {
		s.writeAudit(ctx, r, "proxy.switch", group, map[string]string{"now": previous}, map[string]string{"target": target}, "err", started, err.Error())
		writeError(w, http.StatusBadGateway, redact.Text(err.Error()))
		return
	}

	// Mandatory authoritative read-back after switch.
	afterMap, err := mc.Proxies(ctx)
	if err != nil {
		s.writeAudit(ctx, r, "proxy.switch", group, map[string]string{"now": previous}, map[string]string{"target": target}, "err", started, err.Error())
		writeError(w, http.StatusBadGateway, "switch sent but read-back failed: "+redact.Text(err.Error()))
		return
	}
	afterInfo, ok := afterMap[group]
	if !ok {
		s.writeAudit(ctx, r, "proxy.switch", group, map[string]string{"now": previous}, nil, "err", started, "group missing after switch")
		writeError(w, http.StatusNotFound, "group not found after switch")
		return
	}

	// Prevent ProxyPoller from double-recording this switch 60s later.
	if s.proxies != nil {
		s.proxies.RecordExpectedSwitch(group, afterInfo.Now)
	}
	if s.store != nil && previous != afterInfo.Now {
		_ = s.store.InsertProxySwitch(ctx, store.ProxySwitchRecord{
			TS:        time.Now().UTC(),
			GroupName: group,
			FromNode:  previous,
			ToNode:    afterInfo.Now,
			Source:    "api",
		})
	}

	closedConns := 0
	if req.CloseConns && s.tracker != nil {
		active := s.tracker.Active(time.Now().UTC())
		for _, c := range active {
			for _, hop := range c.Chain {
				if hop == group {
					if err := mc.CloseConnection(ctx, c.ID); err == nil {
						closedConns++
					}
					break
				}
			}
		}
	}

	storeSelected := false
	if s.policyMeta != nil {
		storeSelected = s.policyMeta.StoreSelected
	}
	resp := SwitchProxyResponse{
		Group:         group,
		Now:           afterInfo.Now,
		Previous:      previous,
		Fixed:         afterInfo.Fixed,
		StoreSelected: storeSelected,
		ClosedConns:   closedConns,
		ElapsedMS:     time.Since(started).Milliseconds(),
	}
	s.writeAudit(ctx, r, "proxy.switch", group, map[string]string{"now": previous}, resp, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

// DELETE /api/proxies/{group}/fixed
func (s *Server) handleUnpinProxy(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	group := strings.TrimSpace(r.PathValue("group"))
	if unesc, err := url.PathUnescape(group); err == nil && unesc != "" {
		group = unesc
	}
	if group == "" {
		writeError(w, http.StatusBadRequest, "group name is required")
		return
	}

	mc := s.mihomoClient()
	if mc == nil {
		writeError(w, http.StatusServiceUnavailable, "mihomo controller client not configured")
		return
	}

	ctx := r.Context()
	beforeMap, _ := mc.Proxies(ctx)
	beforeFixed := ""
	if info, ok := beforeMap[group]; ok {
		beforeFixed = info.Fixed
	}

	if err := mc.UnpinProxy(ctx, group); err != nil {
		s.writeAudit(ctx, r, "proxy.unpin", group, map[string]string{"fixed": beforeFixed}, nil, "err", started, err.Error())
		writeError(w, http.StatusBadGateway, redact.Text(err.Error()))
		return
	}

	afterMap, err := mc.Proxies(ctx)
	if err != nil {
		s.writeAudit(ctx, r, "proxy.unpin", group, map[string]string{"fixed": beforeFixed}, nil, "err", started, err.Error())
		writeError(w, http.StatusBadGateway, "unpin sent but read-back failed: "+redact.Text(err.Error()))
		return
	}
	afterInfo := afterMap[group]
	if afterInfo.Fixed != "" {
		msg := "fixed lock still active after unpin"
		s.writeAudit(ctx, r, "proxy.unpin", group, map[string]string{"fixed": beforeFixed}, map[string]string{"fixed": afterInfo.Fixed}, "err", started, msg)
		writeError(w, http.StatusConflict, msg)
		return
	}

	resp := UnpinProxyResponse{
		Group:     group,
		Now:       afterInfo.Now,
		Fixed:     afterInfo.Fixed,
		ElapsedMS: time.Since(started).Milliseconds(),
	}
	s.writeAudit(ctx, r, "proxy.unpin", group, map[string]string{"fixed": beforeFixed}, resp, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

// POST /api/proxies/delay
func (s *Server) handleProxyDelay(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	// Reject any unknown field (especially arbitrary `url`) to block SSRF.
	var req DelayTestRequest
	if err := decodeJSONBody(w, r, 4096, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body (only group, name, preset, timeout_ms allowed; custom url is forbidden)")
		return
	}
	preset := strings.TrimSpace(req.Preset)
	if preset == "" {
		preset = defaultDelayPreset
	}
	testURL, ok := delayPresetURLs[preset]
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid preset; allowed values: gstatic_204, cloudflare_204")
		return
	}
	timeoutMS := req.TimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = 5000
	}
	if timeoutMS < 500 {
		timeoutMS = 500
	}
	if timeoutMS > 15000 {
		timeoutMS = 15000
	}

	mc := s.mihomoClient()
	if mc == nil {
		writeError(w, http.StatusServiceUnavailable, "mihomo controller client not configured")
		return
	}

	ctx := r.Context()
	targets := make([]string, 0)
	groupLabel := strings.TrimSpace(req.Group)
	if single := strings.TrimSpace(req.Name); single != "" {
		targets = append(targets, single)
	} else if groupLabel != "" {
		proxyMap, err := mc.Proxies(ctx)
		if err != nil {
			writeError(w, http.StatusBadGateway, redact.Text(err.Error()))
			return
		}
		info, exists := proxyMap[groupLabel]
		if !exists {
			writeError(w, http.StatusNotFound, "group not found")
			return
		}
		targets = append(targets, info.All...)
	} else {
		writeError(w, http.StatusBadRequest, "either group or name is required")
		return
	}

	if len(targets) == 0 {
		writeJSON(w, http.StatusOK, DelayTestResponse{Results: []DelayTestItem{}, ElapsedMS: 0})
		return
	}

	results := make([]DelayTestItem, len(targets))
	sem := make(chan struct{}, maxDelayConcurrency)
	var wg sync.WaitGroup
	for i, name := range targets {
		wg.Add(1)
		go func(idx int, nodeName string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[idx] = DelayTestItem{Name: nodeName, Alive: false, Error: "cancelled"}
				return
			}
			delay, err := mc.GetProxyDelay(ctx, nodeName, testURL, timeoutMS)
			if err != nil {
				results[idx] = DelayTestItem{Name: nodeName, DelayMS: 0, Alive: false, Error: redact.Text(err.Error())}
				return
			}
			results[idx] = DelayTestItem{Name: nodeName, DelayMS: delay, Alive: delay > 0}
		}(i, name)
	}
	wg.Wait()

	// Persist delay outcomes into proxy_health.
	if s.store != nil {
		now := time.Now().UTC()
		healthRecs := make([]store.ProxyHealthRecord, 0, len(results))
		for _, res := range results {
			healthRecs = append(healthRecs, store.ProxyHealthRecord{
				TS:        now,
				GroupName: groupLabel,
				NodeName:  res.Name,
				Alive:     res.Alive,
				DelayMS:   res.DelayMS,
			})
		}
		_ = s.store.InsertProxyHealthBatch(ctx, healthRecs)
	}

	resp := DelayTestResponse{
		Results:   results,
		ElapsedMS: time.Since(started).Milliseconds(),
	}
	targetLabel := groupLabel
	if targetLabel == "" {
		targetLabel = strings.TrimSpace(req.Name)
	}
	s.writeAudit(ctx, r, "proxy.delay", targetLabel, map[string]any{"preset": preset, "count": len(targets)}, map[string]any{"tested": len(results), "elapsed_ms": resp.ElapsedMS}, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

// DELETE /api/connections/{id}
func (s *Server) handleCloseConnection(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "connection id is required")
		return
	}
	mc := s.mihomoClient()
	if mc == nil {
		writeError(w, http.StatusServiceUnavailable, "mihomo controller client not configured")
		return
	}
	ctx := r.Context()
	if err := mc.CloseConnection(ctx, id); err != nil {
		s.writeAudit(ctx, r, "conn.close", id, nil, nil, "err", started, err.Error())
		writeError(w, http.StatusBadGateway, redact.Text(err.Error()))
		return
	}
	s.writeAudit(ctx, r, "conn.close", id, nil, map[string]any{"closed": true}, "ok", started, "")
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "closed": true})
}

// POST /api/connections/close
func (s *Server) handleCloseConnectionsBulk(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var req CloseConnectionsRequest
	if err := decodeJSONBody(w, r, 4096, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	scope := strings.ToLower(strings.TrimSpace(req.Scope))
	val := strings.TrimSpace(req.Value)

	switch scope {
	case "all":
		if !req.DryRun && req.Confirm != "close_all" {
			s.writeAudit(r.Context(), r, "conn.close_bulk", "all", req, nil, "err", started, "missing confirm=close_all")
			writeError(w, http.StatusBadRequest, "scope=all requires confirm=\"close_all\"")
			return
		}
	case "host", "group", "process":
		if val == "" {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("scope=%s requires non-empty value", scope))
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "invalid scope; must be all, host, group, or process")
		return
	}

	ctx := r.Context()
	active := s.tracker.Active(time.Now().UTC())
	valLower := strings.ToLower(val)
	matched := make([]CloseConnectionPreview, 0)
	for _, c := range active {
		hit := false
		switch scope {
		case "all":
			hit = true
		case "host":
			hit = strings.Contains(strings.ToLower(c.Host), valLower)
		case "process":
			hit = strings.Contains(strings.ToLower(c.Process), valLower)
		case "group":
			for _, hop := range c.Chain {
				if hop == val {
					hit = true
					break
				}
			}
		}
		if hit {
			matched = append(matched, CloseConnectionPreview{
				ID:      c.ID,
				Host:    c.Host,
				Process: c.Process,
				Chain:   c.Chain,
			})
		}
	}

	preview := matched
	if len(preview) > 50 {
		preview = preview[:50]
	}

	target := scope
	if val != "" {
		target = scope + ":" + val
	}

	if req.DryRun {
		resp := CloseConnectionsResponse{
			MatchedCount: len(matched),
			ClosedCount:  0,
			DryRun:       true,
			Preview:      preview,
		}
		s.writeAudit(ctx, r, "conn.close_bulk", target, map[string]any{"scope": scope, "value": val, "dry_run": true}, map[string]int{"matched_count": len(matched)}, "dry_run", started, "")
		writeJSON(w, http.StatusOK, resp)
		return
	}

	mc := s.mihomoClient()
	if mc == nil {
		writeError(w, http.StatusServiceUnavailable, "mihomo controller client not configured")
		return
	}
	closed := 0
	for _, m := range matched {
		if err := mc.CloseConnection(ctx, m.ID); err == nil {
			closed++
		}
	}
	resp := CloseConnectionsResponse{
		MatchedCount: len(matched),
		ClosedCount:  closed,
		Preview:      preview,
	}
	s.writeAudit(ctx, r, "conn.close_bulk", target, map[string]any{"scope": scope, "value": val}, resp, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

// GET /api/config/runtime
func (s *Server) handleRuntimeConfig(w http.ResponseWriter, r *http.Request) {
	caps := kernel.Capabilities{}
	if s.kernel != nil {
		caps = s.kernel.Capabilities()
	}
	storeSelected := false
	if s.policyMeta != nil {
		storeSelected = s.policyMeta.StoreSelected
	}

	hasValidate := false
	hasDeploy := false
	if s.checker != nil {
		hasValidate = s.checker.HasValidateScript()
		hasDeploy = s.checker.HasDeployScript()
	}

	var dbSizeBytes int64
	if s.store != nil {
		dbSizeBytes = s.store.DBSizeBytes()
	}

	resp := RuntimeConfigResponse{
		Mode:           "rule",
		ControllerAddr: redact.Text(s.mihomoURL),
		StoreSelected:  storeSelected,
		DBSizeBytes:    dbSizeBytes,
		ProfileName:    s.profile.Name,
		ProfileLoaded:  s.profileLoaded,
		Retention: RetentionPolicyDTO{
			SessionsDays: store.RetentionSessionsDays,
			HealthDays:   store.RetentionHealthDays,
			LogsDays:     store.RetentionLogsDays,
			AuditDays:    store.RetentionAuditDays,
		},
		Capabilities: caps,
		UI: RuntimeUIConfig{
			DefaultGroup:      s.profile.UI.DefaultGroup,
			ProbeTargets:      nonNilStrings(s.profile.UI.ProbeTargets),
			HostFilterChips:   nonNilStrings(s.profile.UI.HostFilterChips),
			ZashboardURL:      redact.Text(s.profile.UI.ZashboardURL),
			NoiseGroups:       nonNilStrings(s.profile.Classification.NoiseGroups),
			NoiseHosts:        nonNilStrings(s.profile.Classification.NoiseHosts),
			HasValidateScript: hasValidate,
			HasDeployScript:   hasDeploy,
			ProfileName:       s.profile.Name,
			ProfileLoaded:     s.profileLoaded,
		},
	}
	if s.logs != nil {
		resp.LogLevel = s.logs.Level()
	}
	if mc := s.mihomoClient(); mc != nil {
		if rc, err := mc.GetConfigs(r.Context()); err == nil {
			resp.Mode = rc.Mode
			resp.MixedPort = rc.MixedPort
			if rc.MixedPort > 0 {
				resp.MixedProxyURL = fmt.Sprintf("http://127.0.0.1:%d", rc.MixedPort)
			}
			resp.TUNEnabled = rc.TUNEnabled
			if resp.LogLevel == "" {
				resp.LogLevel = normalizeAPILogLevel(rc.LogLevel)
			}
		}
	}
	if resp.MixedProxyURL == "" && s.probeRun != nil {
		resp.MixedProxyURL = s.probeRun.ProxyURL()
	}
	writeJSON(w, http.StatusOK, resp)
}

func nonNilStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func profileExampleExists() bool {
	starts := make([]string, 0, 2)
	if cwd, err := os.Getwd(); err == nil && cwd != "" {
		starts = append(starts, cwd)
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		starts = append(starts, filepath.Dir(exe))
	}
	for _, start := range starts {
		dir := start
		for i := 0; i < 4; i++ {
			candidate := filepath.Join(dir, "starline.profile.example.yaml")
			if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
				return true
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	return false
}

// GET /api/profile/discover (read-only, sanitized onboarding helper)
func (s *Server) handleProfileDiscover(w http.ResponseWriter, r *http.Request) {
	proxyMap := s.proxies.Snapshot()
	groupMetaMap, nodeMetaMap, _ := s.proxyMetaMap()
	graph := s.buildGroupGraph(r.Context(), proxyMap, groupMetaMap, nodeMetaMap)
	groupNames := s.sortedGroupNamesWithGraph(proxyMap, groupMetaMap, &graph, true)

	bizGroups := make([]string, 0, 6)
	bizTotal := 0
	for _, g := range groupNames {
		info := proxyMap[g]
		gm := groupMetaMap[g]
		hasProvider := len(gm.Use) > 0 || info.ProviderName != ""
		if graph.tier(g, info.Type, hasProvider) == "business" {
			bizTotal++
			if len(bizGroups) < 6 {
				bizGroups = append(bizGroups, redact.Text(g))
			}
		}
	}

	suggested := ""
	if dg := strings.TrimSpace(s.profile.UI.DefaultGroup); dg != "" {
		if _, ok := proxyMap[dg]; ok {
			suggested = redact.Text(dg)
		}
	}
	if suggested == "" && len(bizGroups) > 0 {
		suggested = bizGroups[0]
	}

	exampleAvail := profileExampleExists()
	hint := "未检测到 starline.profile.yaml，当前以零配置通用模式运行；可按需创建以启用隔离策略与自定义探测目标。"
	if s.profileLoaded {
		hint = "已加载个性化 Profile，可随时在 starline.profile.yaml 中调整默认分组、隔离策略与探测目标。"
	} else if exampleAvail {
		hint = "未加载个性化 Profile；可复制 starline.profile.example.yaml 为 starline.profile.yaml 并填入建议分组。"
	}

	writeJSON(w, http.StatusOK, ProfileDiscoverResponse{
		ProfileLoaded:              s.profileLoaded,
		ExampleAvailable:           exampleAvail,
		SuggestedDefaultGroup:      suggested,
		DetectedBusinessGroups:     bizGroups,
		DetectedBusinessGroupCount: bizTotal,
		DetectedGroupCount:         len(groupNames),
		ConfigHint:                 hint,
	})
}

// PUT /api/mode
func (s *Server) handleSetMode(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var req SetModeRequest
	if err := decodeJSONBody(w, r, 1024, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	switch mode {
	case "rule", "global", "direct":
	default:
		writeError(w, http.StatusBadRequest, "invalid mode; must be rule, global, or direct")
		return
	}

	mc := s.mihomoClient()
	if mc == nil {
		writeError(w, http.StatusServiceUnavailable, "mihomo controller client not configured")
		return
	}
	ctx := r.Context()
	prev := ""
	if rc, err := mc.GetConfigs(ctx); err == nil {
		prev = rc.Mode
	}
	if err := mc.PatchMode(ctx, mode); err != nil {
		s.writeAudit(ctx, r, "mode.set", mode, map[string]string{"mode": prev}, nil, "err", started, err.Error())
		writeError(w, http.StatusBadGateway, redact.Text(err.Error()))
		return
	}
	// Authoritative read-back.
	afterMode := mode
	if rc, err := mc.GetConfigs(ctx); err == nil && rc.Mode != "" {
		afterMode = rc.Mode
	}
	resp := SetModeResponse{Mode: afterMode, Previous: prev}
	s.writeAudit(ctx, r, "mode.set", afterMode, map[string]string{"mode": prev}, resp, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

// GET /api/rules
func (s *Server) handleRules(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filterGroup := strings.ToLower(strings.TrimSpace(q.Get("group")))
	filterType := strings.ToLower(strings.TrimSpace(q.Get("type")))

	mc := s.mihomoClient()
	if mc == nil {
		writeError(w, http.StatusServiceUnavailable, "mihomo controller client not configured")
		return
	}
	ctx := r.Context()
	liveRules, err := mc.GetRules(ctx)
	if err != nil {
		writeError(w, http.StatusBadGateway, redact.Text(err.Error()))
		return
	}

	type ruleHitKey struct {
		ruleType string
		payload  string
	}
	normalizeRuleHitType := func(raw string) string {
		return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(raw), "-", ""))
	}
	hitCounts := make(map[ruleHitKey]int)
	if s.tracker != nil {
		for _, c := range s.tracker.Active(time.Now().UTC()) {
			k := ruleHitKey{
				ruleType: normalizeRuleHitType(c.Rule),
				payload:  strings.ToLower(strings.TrimSpace(c.RulePayload)),
			}
			hitCounts[k]++
		}
	}

	entries := make([]RuleEntry, 0, len(liveRules))
	for i, rl := range liveRules {
		if filterGroup != "" && !strings.Contains(strings.ToLower(rl.Proxy), filterGroup) {
			continue
		}
		if filterType != "" && !strings.EqualFold(rl.Type, filterType) {
			continue
		}
		hk := ruleHitKey{
			ruleType: normalizeRuleHitType(rl.Type),
			payload:  strings.ToLower(strings.TrimSpace(rl.Payload)),
		}
		entries = append(entries, RuleEntry{
			Index:    i,
			Type:     rl.Type,
			Payload:  redact.Text(rl.Payload),
			Proxy:    rl.Proxy,
			Size:     rl.Size,
			HitCount: hitCounts[hk],
		})
	}

	providers := make([]RuleProviderInfo, 0)
	if liveProviders, err := mc.GetRuleProviders(ctx); err == nil {
		names := make([]string, 0, len(liveProviders))
		for name := range liveProviders {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			lp := liveProviders[name]
			pi := RuleProviderInfo{
				Name:        name,
				Type:        lp.Type,
				Behavior:    lp.Behavior,
				Format:      lp.Format,
				VehicleType: lp.VehicleType,
				RuleCount:   lp.RuleCount,
				UpdatedAt:   lp.UpdatedAt,
			}
			if s.policyMeta != nil {
				if mp, ok := s.policyMeta.RuleProviders[name]; ok {
					pi.Path = mp.Path
				}
			}
			providers = append(providers, pi)
		}
	}

	diff := rules.DiffRules(rules.RulesFromMihomo(liveRules), s.repoRules)
	diffCount := ruleDiffCount(diff)
	writeJSON(w, http.StatusOK, RulesResponse{
		Rules:              entries,
		Providers:          providers,
		LiveVsRepoRuleDiff: diffCount,
		RuleDiff:           &diff,
	})
}

// GET /api/rules/match
func (s *Server) handleRulesMatch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	target := strings.TrimSpace(q.Get("target"))
	if target == "" {
		writeError(w, http.StatusBadRequest, "target query parameter is required")
		return
	}
	port := 0
	if rawPort := strings.TrimSpace(q.Get("port")); rawPort != "" {
		p, err := strconv.Atoi(rawPort)
		if err != nil || p < 0 || p > 65535 {
			writeError(w, http.StatusBadRequest, "invalid port parameter")
			return
		}
		port = p
	}
	network := strings.ToLower(strings.TrimSpace(q.Get("network")))

	var liveRuleStrings []string
	if mc := s.mihomoClient(); mc != nil {
		if lr, err := mc.GetRules(r.Context()); err == nil {
			liveRuleStrings = rules.RulesFromMihomo(lr)
		}
	}

	matcher := s.ruleMatcher
	if matcher == nil {
		matcher = rules.NewMatcher("")
	}
	mr := matcher.Match(target, port, network, liveRuleStrings, s.repoRules)

	var ruleEntry *RuleEntry
	var chain []string
	if mr.Matched {
		ruleEntry = &RuleEntry{
			Index:   mr.RuleIndex,
			Type:    mr.RuleType,
			Payload: redact.Text(mr.RulePayload),
			Proxy:   mr.Proxy,
		}
		if s.proxies != nil {
			chain = mihomo.ResolveChain(s.proxies.Snapshot(), mr.Proxy)
		}
	}

	var liveConnMatch *LiveConnectionMatch
	if s.tracker != nil {
		tLower := strings.ToLower(target)
		for _, c := range s.tracker.Active(time.Now().UTC()) {
			if strings.EqualFold(c.Host, tLower) {
				liveConnMatch = &LiveConnectionMatch{
					ID:    c.ID,
					Host:  c.Host,
					Rule:  c.Rule,
					Chain: c.Chain,
				}
				break
			}
		}
	}

	explanation := ""
	if !mr.Matched {
		explanation = "未命中任何可离线求值规则"
	} else if mr.Exact {
		explanation = fmt.Sprintf("精确命中规则 #%d (%s -> %s)，前序无跳过规则", mr.RuleIndex, mr.RuleType, mr.Proxy)
	} else {
		explanation = fmt.Sprintf("降级为不确定 (ambiguous)：命中规则 #%d (%s -> %s) 之前存在 %d 条无法离线求值规则", mr.RuleIndex, mr.RuleType, mr.Proxy, len(mr.PriorSkippedRules))
	}

	diff := mr.LiveVsRepoRuleDiff
	writeJSON(w, http.StatusOK, RuleMatchResponse{
		Target:              mr.Target,
		Port:                mr.Port,
		Network:             mr.Network,
		Matched:             mr.Matched,
		Exact:               mr.Exact,
		Confidence:          mr.Confidence,
		Rule:                ruleEntry,
		Chain:               chain,
		PriorSkippedRules:   mr.PriorSkippedRules,
		LiveConnectionMatch: liveConnMatch,
		LiveVsRepoRuleDiff:  ruleDiffCount(diff),
		RuleDiff:            &diff,
		Source:              mr.Source,
		Explanation:         explanation,
	})
}

func parseLogFilter(r *http.Request) logging.LogFilter {
	q := r.URL.Query()
	var sinceID int64
	if raw := strings.TrimSpace(q.Get("since_id")); raw != "" {
		sinceID, _ = strconv.ParseInt(raw, 10, 64)
	}
	limit := parseLimit(q.Get("limit"), 200, logging.RingBufferCapacity)
	return logging.LogFilter{
		Source:  strings.TrimSpace(q.Get("source")),
		Level:   strings.TrimSpace(q.Get("level")),
		Query:   strings.TrimSpace(q.Get("q")),
		ConnID:  strings.TrimSpace(q.Get("conn_id")),
		Group:   strings.TrimSpace(q.Get("group")),
		SinceID: sinceID,
		Limit:   limit,
	}
}

func toLogDTO(e logging.Entry) LogEnvelopeDTO {
	return LogEnvelopeDTO{
		ID:      e.ID,
		TS:      e.TS,
		Source:  e.Source,
		Level:   e.Level,
		Message: e.Message,
		TraceID: e.TraceID,
		ConnID:  e.ConnID,
		Group:   e.Group,
		Fields:  e.Fields,
	}
}

// GET /api/logs
func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	if s.logs == nil {
		writeJSON(w, http.StatusOK, LogsResponse{Logs: []LogEnvelopeDTO{}, DroppedCount: 0, Level: "info"})
		return
	}
	entries := s.logs.Query(parseLogFilter(r))
	out := make([]LogEnvelopeDTO, 0, len(entries))
	for _, e := range entries {
		out = append(out, toLogDTO(e))
	}
	writeJSON(w, http.StatusOK, LogsResponse{
		Logs:         out,
		DroppedCount: s.logs.DroppedCount(),
		Level:        s.logs.Level(),
	})
}

// GET /api/logs/stream (SSE, Flusher, 15s keepalive `: ping\n\n`, clean disconnect)
func (s *Server) handleLogsStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming not supported")
		return
	}
	if s.logs == nil {
		writeError(w, http.StatusServiceUnavailable, "log manager not configured")
		return
	}

	filter := parseLogFilter(r)
	ch, unsub, droppedFn := s.logs.Subscribe(filter)
	defer unsub()

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	// Send initial comment so client detects live stream immediately.
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()
	var lastDropped uint64

	for {
		select {
		case <-r.Context().Done():
			return
		case entry, open := <-ch:
			if !open {
				return
			}
			if d := droppedFn(); d > lastDropped {
				lastDropped = d
				_, _ = fmt.Fprintf(w, "event: dropped\ndata: {\"dropped_count\":%d}\n\n", d)
			}
			b, err := json.Marshal(toLogDTO(entry))
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "id: %d\ndata: %s\n\n", entry.ID, b)
			flusher.Flush()
		case <-keepalive.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

// PUT /api/system/log-level
func (s *Server) handleSetLogLevel(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var req SetLogLevelRequest
	if err := decodeJSONBody(w, r, 1024, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	lvl := normalizeAPILogLevel(req.Level)
	switch lvl {
	case "debug", "info", "warn", "error":
	default:
		writeError(w, http.StatusBadRequest, "invalid log level; must be debug, info, warn, or error")
		return
	}

	prev := ""
	if s.logs != nil {
		prev = s.logs.Level()
		if err := s.logs.SetLevel(lvl); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if req.SyncMihomo {
		if mc := s.mihomoClient(); mc != nil {
			if err := mc.PatchLogLevel(r.Context(), lvl); err != nil {
				s.writeAudit(r.Context(), r, "system.log_level", lvl, map[string]string{"level": prev}, nil, "err", started, err.Error())
				writeError(w, http.StatusBadGateway, redact.Text(err.Error()))
				return
			}
		}
	}

	resp := SetLogLevelResponse{Level: lvl, SyncMihomo: req.SyncMihomo}
	s.writeAudit(r.Context(), r, "system.log_level", lvl, map[string]string{"level": prev}, resp, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

// POST /api/system/cleanup
func (s *Server) handleSystemCleanup(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "store not configured")
		return
	}
	var req struct{}
	if err := decodeJSONBody(w, r, 1024, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	ctx := r.Context()
	rep, err := s.store.CleanupRetention(ctx, time.Now().UTC())
	if err != nil {
		s.writeAudit(ctx, r, "system.cleanup", "sqlite", nil, nil, "err", started, err.Error())
		writeError(w, http.StatusInternalServerError, redact.Text(err.Error()))
		return
	}
	_ = s.store.Checkpoint(ctx, "PASSIVE")
	total := rep.ConnSessions + rep.ActivityBuckets + rep.AgyEvents + rep.ProxyHealth + rep.SystemLogs + rep.ControlAudit + rep.IdleProbes
	deleted := SystemCleanupDeleted{
		ConnSessions:    rep.ConnSessions,
		ActivityBuckets: rep.ActivityBuckets,
		AgyEvents:       rep.AgyEvents,
		ProxyHealth:     rep.ProxyHealth,
		SystemLogs:      rep.SystemLogs,
		ControlAudit:    rep.ControlAudit,
		IdleProbes:      rep.IdleProbes,
	}
	auditID := s.writeAudit(ctx, r, "system.cleanup", "sqlite", nil, map[string]any{
		"deleted":       deleted,
		"total_deleted": total,
	}, "ok", started, "")
	writeJSON(w, http.StatusOK, SystemCleanupResponse{
		OK:           true,
		Deleted:      deleted,
		TotalDeleted: total,
		DBSizeBytes:  s.store.DBSizeBytes(),
		ElapsedMS:    time.Since(started).Milliseconds(),
		AuditID:      auditID,
	})
}

// POST /api/config/check
func (s *Server) handleConfigCheck(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.checker == nil {
		writeError(w, http.StatusServiceUnavailable, "config checker not configured")
		return
	}
	ctx := r.Context()
	res, err := s.checker.Check(ctx)
	if err != nil {
		var ce *cfgcheck.CooldownError
		if errors.As(err, &ce) {
			cooldownS := int(ce.RetryAfter.Seconds())
			if cooldownS < 1 {
				cooldownS = 1
			}
			dto := toConfigCheckDTO(ce.Cached, cooldownS)
			w.Header().Set("Retry-After", strconv.Itoa(cooldownS))
			writeJSON(w, http.StatusTooManyRequests, dto)
			return
		}
		s.writeAudit(ctx, r, "config.check", "repo", nil, nil, "err", started, err.Error())
		writeError(w, http.StatusInternalServerError, redact.Text(err.Error()))
		return
	}

	dto := toConfigCheckDTO(res, 0)
	resultStr := "ok"
	if !dto.MihomoSyntaxOK || !dto.ValidatorOK || dto.FailCount > 0 {
		resultStr = "err"
	}
	s.writeAudit(ctx, r, "config.check", "repo", nil, map[string]any{
		"mihomo_syntax_ok": dto.MihomoSyntaxOK,
		"validator_ok":     dto.ValidatorOK,
		"pass_count":       dto.PassCount,
		"warn_count":       dto.WarnCount,
		"fail_count":       dto.FailCount,
	}, resultStr, started, dto.ErrorSummary)
	writeJSON(w, http.StatusOK, dto)
}

// POST /api/config/publish
func (s *Server) handleConfigPublish(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var req ConfigPublishRequest
	if err := decodeJSONBody(w, r, 1024, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	if req.Confirm != "publish" {
		s.writeAudit(r.Context(), r, "config.publish", "remote_sub", req, nil, "err", started, "missing confirm=publish")
		writeError(w, http.StatusBadRequest, "publish requires confirm=\"publish\"")
		return
	}
	if s.checker == nil {
		writeError(w, http.StatusServiceUnavailable, "config checker not configured")
		return
	}

	skipFetch := true
	if req.SkipFetch != nil {
		skipFetch = *req.SkipFetch
	}

	ctx := r.Context()
	pubRes, err := s.checker.Publish(ctx, skipFetch)
	if err != nil {
		if errors.Is(err, cfgcheck.ErrUnsupported) {
			auditID := s.writeAudit(ctx, r, "config.publish", "remote_sub", map[string]bool{"skip_fetch": skipFetch}, pubRes, "err", started, err.Error())
			writeJSON(w, http.StatusNotImplemented, ConfigPublishResponse{
				OK:           false,
				AuditID:      auditID,
				ErrorSummary: redact.Text(err.Error()),
			})
			return
		}
		if errors.Is(err, cfgcheck.ErrCheckFailed) {
			auditID := s.writeAudit(ctx, r, "config.publish", "remote_sub", map[string]bool{"skip_fetch": skipFetch}, pubRes, "err", started, err.Error())
			writeJSON(w, http.StatusConflict, ConfigPublishResponse{
				OK:           false,
				HTTPStatus:   pubRes.HTTPStatus,
				Bytes:        pubRes.Bytes,
				RuleCount:    pubRes.RuleCount,
				AuditID:      auditID,
				ErrorSummary: redact.Text(err.Error()),
			})
			return
		}
		var ce *cfgcheck.CooldownError
		if errors.As(err, &ce) {
			writeError(w, http.StatusTooManyRequests, redact.Text(err.Error()))
			return
		}
		auditID := s.writeAudit(ctx, r, "config.publish", "remote_sub", map[string]bool{"skip_fetch": skipFetch}, pubRes, "err", started, err.Error())
		writeJSON(w, http.StatusBadGateway, ConfigPublishResponse{
			OK:           false,
			HTTPStatus:   pubRes.HTTPStatus,
			Bytes:        pubRes.Bytes,
			RuleCount:    pubRes.RuleCount,
			AuditID:      auditID,
			ErrorSummary: redact.Text(pubRes.ErrorSummary),
		})
		return
	}

	auditID := s.writeAudit(ctx, r, "config.publish", "remote_sub", map[string]bool{"skip_fetch": skipFetch}, pubRes, "ok", started, "")
	writeJSON(w, http.StatusOK, ConfigPublishResponse{
		OK:         pubRes.OK,
		HTTPStatus: pubRes.HTTPStatus,
		Bytes:      pubRes.Bytes,
		RuleCount:  pubRes.RuleCount,
		AuditID:    auditID,
	})
}

func ruleDiffCount(d rules.RuleDiff) int {
	n := len(d.OnlyInLive) + len(d.OnlyInRepo)
	if n > 0 {
		return n
	}
	diff := d.LiveCount - d.RepoCount
	if diff < 0 {
		return -diff
	}
	return diff
}

func toConfigCheckDTO(res cfgcheck.CheckResult, cooldownS int) ConfigCheckResponse {
	invs := make([]InvariantDTO, 0, len(res.Invariants))
	for _, iv := range res.Invariants {
		invs = append(invs, InvariantDTO{
			ID:     iv.ID,
			Name:   iv.Title,
			Status: iv.Status,
			Detail: redact.Text(iv.Message),
		})
	}
	var diffs []ConfigDiffEntry
	if res.DiffSummary != nil {
		ds := res.DiffSummary
		for _, g := range ds.MissingInLive {
			diffs = append(diffs, ConfigDiffEntry{Section: "proxy-groups", Key: g, Change: "added", Summary: "仅存在于仓库配置，待发布至运行态"})
		}
		for _, g := range ds.ExtraInLive {
			diffs = append(diffs, ConfigDiffEntry{Section: "proxy-groups", Key: g, Change: "removed", Summary: "仅存在于运行态，仓库配置已移除"})
		}
		for _, msg := range ds.CacheDivergences {
			diffs = append(diffs, ConfigDiffEntry{Section: "store-selected", Key: "cache", Change: "modified", Summary: redact.Text(msg)})
		}
		if !ds.RuleDiff.InSync {
			diffs = append(diffs, ConfigDiffEntry{
				Section: "rules",
				Key:     "count",
				Change:  "modified",
				Summary: fmt.Sprintf("live=%d vs repo=%d", ds.RuleDiff.LiveCount, ds.RuleDiff.RepoCount),
			})
		}
	}
	rd := res.LiveVsRepoRuleDiff
	return ConfigCheckResponse{
		MihomoSyntaxOK:     res.MihomoSyntaxOK,
		ValidatorOK:        res.ValidatorOK,
		PassCount:          res.PassCount,
		WarnCount:          res.WarnCount,
		FailCount:          res.FailCount,
		Invariants:         invs,
		LiveVsRepoRuleDiff: ruleDiffCount(rd),
		RuleDiff:           &rd,
		DiffSummary:        diffs,
		CheckedAt:          res.CheckedAt,
		CooldownS:          cooldownS,
		ErrorSummary:       redact.Text(res.ErrorSummary),
	}
}

func normalizeAPILogLevel(lvl string) string {
	switch strings.ToLower(strings.TrimSpace(lvl)) {
	case "debug":
		return "debug"
	case "info":
		return "info"
	case "warn", "warning":
		return "warn"
	case "error", "err":
		return "error"
	default:
		return strings.ToLower(strings.TrimSpace(lvl))
	}
}
