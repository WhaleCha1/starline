package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"starline/internal/events"
	"starline/internal/mihomo"
	"starline/internal/redact"
	"starline/internal/store"
)

const (
	maxDelayConcurrency     = 8
	defaultDelayPreset      = "gstatic_204"
	maxFrozenConns          = 256
	teardownMaxWorkers      = 8
	teardownSnapshotTimeout = 1200 * time.Millisecond
	teardownCloseTimeout    = 650 * time.Millisecond
	teardownPassTimeout     = 1500 * time.Millisecond
	teardownFollowUpDelay   = 80 * time.Millisecond
	bulkCloseOverallTimeout = 5 * time.Second
)

type frozenConnEvidence struct {
	ID      string
	Start   string
	Host    string
	DstIP   string
	DstPort string
}

func matchesFrozenEvidence(ev frozenConnEvidence, live mihomo.Connection) bool {
	return ev.ID != "" &&
		ev.ID == live.ID &&
		ev.Start == live.Start &&
		ev.Host == live.Metadata.Host &&
		ev.DstIP == live.Metadata.DestinationIP &&
		ev.DstPort == live.Metadata.DestinationPort
}

func (s *Server) freezeAffectedConnections(ctx context.Context, mc *mihomo.Client, group, previous string) map[string]frozenConnEvidence {
	if group == "" {
		return nil
	}
	snapCtx, cancel := context.WithTimeout(ctx, teardownSnapshotTimeout)
	defer cancel()

	snap, err := mc.Connections(snapCtx)
	if err != nil {
		if s.logs != nil {
			s.logs.Warn("proxy", "freeze connections before switch failed: "+redact.Text(err.Error()))
		}
		return nil
	}
	if len(snap.Connections) == 0 {
		return nil
	}

	// Only match connections whose chain traverses `group`. Even when `previous`
	// is non-empty, `previous` alone is never sufficient so unrelated groups
	// sharing the same relay or exit node are never torn down.
	_ = previous
	frozen := make(map[string]frozenConnEvidence)
	for _, c := range snap.Connections {
		if len(frozen) >= maxFrozenConns {
			break
		}
		if c.ID == "" || !chainContains(c.Chains, group) {
			continue
		}
		frozen[c.ID] = frozenConnEvidence{
			ID:      c.ID,
			Start:   c.Start,
			Host:    c.Metadata.Host,
			DstIP:   c.Metadata.DestinationIP,
			DstPort: c.Metadata.DestinationPort,
		}
	}
	return frozen
}

func (s *Server) teardownFrozenConnections(ctx context.Context, mc *mihomo.Client, frozen map[string]frozenConnEvidence) int {
	if len(frozen) == 0 {
		return 0
	}

	overallCtx, overallCancel := context.WithTimeout(ctx, teardownPassTimeout)
	defer overallCancel()

	pending := make(map[string]frozenConnEvidence, len(frozen))
	for id, ev := range frozen {
		pending[id] = ev
	}

	closedTotal := 0
	runPass := func() int {
		snapCtx, snapCancel := context.WithTimeout(overallCtx, teardownSnapshotTimeout)
		snap, err := mc.Connections(snapCtx)
		snapCancel()
		if err != nil {
			if s.logs != nil {
				s.logs.Warn("proxy", "verify connections after switch failed: "+redact.Text(err.Error()))
			}
			return 0
		}

		toClose := make([]string, 0)
		liveMatched := make(map[string]frozenConnEvidence)
		for _, live := range snap.Connections {
			ev, ok := pending[live.ID]
			if !ok {
				continue
			}
			if !matchesFrozenEvidence(ev, live) {
				continue
			}
			toClose = append(toClose, live.ID)
			liveMatched[live.ID] = ev
		}
		if len(toClose) == 0 {
			return 0
		}

		workers := teardownMaxWorkers
		if len(toClose) < workers {
			workers = len(toClose)
		}
		jobs := make(chan string, len(toClose))
		for _, id := range toClose {
			jobs <- id
		}
		close(jobs)

		var mu sync.Mutex
		var wg sync.WaitGroup
		succeeded := make(map[string]struct{}, len(toClose))
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for id := range jobs {
					if overallCtx.Err() != nil {
						return
					}
					cctx, cancel := context.WithTimeout(overallCtx, teardownCloseTimeout)
					err := mc.CloseConnection(cctx, id)
					cancel()
					if err == nil {
						mu.Lock()
						succeeded[id] = struct{}{}
						mu.Unlock()
					}
				}
			}()
		}
		wg.Wait()

		nextPending := make(map[string]frozenConnEvidence, len(liveMatched)-len(succeeded))
		for id, ev := range liveMatched {
			if _, ok := succeeded[id]; ok {
				closedTotal++
				continue
			}
			nextPending[id] = ev
		}
		pending = nextPending
		return len(pending)
	}

	retries := runPass()
	if retries == 0 || overallCtx.Err() != nil {
		return closedTotal
	}

	// Single quick follow-up check for stragglers that failed to close on pass 1.
	timer := time.NewTimer(teardownFollowUpDelay)
	defer timer.Stop()
	select {
	case <-timer.C:
		runPass()
	case <-overallCtx.Done():
	}
	return closedTotal
}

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
	if pu := s.currentProxyURL(); pu != "" {
		return pu
	}
	if mc := s.mihomoClient(); mc != nil {
		cctx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
		rc, err := mc.GetConfigs(cctx)
		cancel()
		if err == nil && rc.MixedPort > 0 {
			return fmt.Sprintf("http://127.0.0.1:%d", rc.MixedPort)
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
	previous := ""
	foundPrev := false
	if s.proxies != nil {
		if snap := s.proxies.Snapshot(); snap != nil {
			if info, ok := snap[group]; ok {
				previous = info.Now
				foundPrev = true
			}
		}
	}
	if !foundPrev {
		if beforeMap, err := mc.Proxies(ctx); err == nil {
			if info, ok := beforeMap[group]; ok {
				previous = info.Now
			}
		}
	}

	var frozen map[string]frozenConnEvidence
	if req.CloseConns {
		frozen = s.freezeAffectedConnections(ctx, mc, group, previous)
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
	if req.CloseConns {
		closedConns = s.teardownFrozenConnections(ctx, mc, frozen)
	}

	storeSelected := false
	if meta := s.currentPolicyMeta(); meta != nil {
		storeSelected = meta.StoreSelected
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
	s.publishEvent(events.TypeProxySwitched, map[string]any{
		"group":        group,
		"now":          afterInfo.Now,
		"previous":     previous,
		"fixed":        afterInfo.Fixed,
		"closed_conns": closedConns,
	})
	s.writeAudit(ctx, r, "proxy.switch", group, map[string]string{"now": previous}, resp, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

// DELETE /api/proxies/{group}/fixed
func (s *Server) handleUnpinProxy(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	group := strings.TrimSpace(r.PathValue("group"))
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
	s.publishEvent(events.TypeProxySwitched, map[string]any{
		"group":    group,
		"now":      afterInfo.Now,
		"fixed":    afterInfo.Fixed,
		"unpinned": true,
	})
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
				return
			}
			nodeCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMS)*time.Millisecond+500*time.Millisecond)
			delay, err := mc.GetProxyDelay(nodeCtx, nodeName, testURL, timeoutMS)
			cancel()
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				results[idx] = DelayTestItem{Name: nodeName, DelayMS: 0, Alive: false, Error: redact.Text(err.Error())}
				return
			}
			results[idx] = DelayTestItem{Name: nodeName, DelayMS: delay, Alive: delay > 0}
		}(i, name)
	}
	wg.Wait()

	// Persist completed (non-cancelled) delay outcomes into proxy_health.
	if s.store != nil && ctx.Err() == nil {
		now := time.Now().UTC()
		healthRecs := make([]store.ProxyHealthRecord, 0, len(results))
		for _, res := range results {
			if res.Name == "" {
				continue
			}
			healthRecs = append(healthRecs, store.ProxyHealthRecord{
				TS:        now,
				GroupName: groupLabel,
				NodeName:  res.Name,
				Alive:     res.Alive,
				DelayMS:   res.DelayMS,
			})
		}
		if len(healthRecs) > 0 {
			_ = s.store.InsertProxyHealthBatch(ctx, healthRecs)
		}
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
	if len(matched) > 0 {
		overallCtx, overallCancel := context.WithTimeout(ctx, bulkCloseOverallTimeout)
		defer overallCancel()

		workers := teardownMaxWorkers
		if len(matched) < workers {
			workers = len(matched)
		}
		jobs := make(chan string, len(matched))
		for _, m := range matched {
			jobs <- m.ID
		}
		close(jobs)

		var closedCount atomic.Int64
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for id := range jobs {
					if overallCtx.Err() != nil {
						return
					}
					cctx, cancel := context.WithTimeout(overallCtx, teardownCloseTimeout)
					err := mc.CloseConnection(cctx, id)
					cancel()
					if err == nil {
						closedCount.Add(1)
					}
				}
			}()
		}
		wg.Wait()
		closed = int(closedCount.Load())
	}
	resp := CloseConnectionsResponse{
		MatchedCount: len(matched),
		ClosedCount:  closed,
		Preview:      preview,
	}
	s.writeAudit(ctx, r, "conn.close_bulk", target, map[string]any{"scope": scope, "value": val}, resp, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}
