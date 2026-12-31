package api

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"starline/internal/events"
	"starline/internal/kernel"
	"starline/internal/mihomo"
	"starline/internal/redact"
	"starline/internal/rules"
	"starline/internal/store"
)

// GET /api/config/runtime
func (s *Server) handleRuntimeConfig(w http.ResponseWriter, r *http.Request) {
	caps := kernel.Capabilities{}
	if s.kernel != nil {
		caps = s.kernel.Capabilities()
	}
	storeSelected := false
	if meta := s.currentPolicyMeta(); meta != nil {
		storeSelected = meta.StoreSelected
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

	initialMode := "rule"
	if s.routingModeFn != nil {
		if m := strings.TrimSpace(s.routingModeFn()); m != "" {
			initialMode = m
		}
	}
	resp := RuntimeConfigResponse{
		Mode:           initialMode,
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
	if s.setRoutingModeFn != nil {
		s.setRoutingModeFn(afterMode)
	} else {
		s.publishEvent(events.TypeRoutingMode, map[string]any{
			"mode":     afterMode,
			"previous": prev,
		})
	}
	resp := SetModeResponse{Mode: afterMode, Previous: prev}
	s.writeAudit(ctx, r, "mode.set", afterMode, map[string]string{"mode": prev}, resp, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

type rulesPagedResponse struct {
	RulesResponse
	TotalCount int  `json:"total_count"`
	Offset     int  `json:"offset"`
	Limit      int  `json:"limit,omitempty"`
	Truncated  bool `json:"truncated,omitempty"`
}

// GET /api/rules
func (s *Server) handleRules(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filterGroup := strings.ToLower(strings.TrimSpace(q.Get("group")))
	filterType := strings.ToLower(strings.TrimSpace(q.Get("type")))
	filterQuery := strings.ToLower(strings.TrimSpace(q.Get("q")))

	rawLimit := strings.TrimSpace(q.Get("limit"))
	rawOffset := strings.TrimSpace(q.Get("offset"))
	paged := filterQuery != "" || rawLimit != "" || rawOffset != ""
	limit := 0
	if rawLimit != "" {
		v, err := strconv.Atoi(rawLimit)
		if err != nil || v <= 0 || v > 10000 {
			writeError(w, http.StatusBadRequest, "invalid limit parameter (must be 1..10000)")
			return
		}
		limit = v
	}
	offset := 0
	if rawOffset != "" {
		v, err := strconv.Atoi(rawOffset)
		if err != nil || v < 0 {
			writeError(w, http.StatusBadRequest, "invalid offset parameter (must be >= 0)")
			return
		}
		offset = v
	}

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

	globalSet, profileOverrideSet, ruleTemplate := s.loadRuleLayerSets(ctx)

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
		redactedPayload := redact.Text(rl.Payload)
		if filterQuery != "" &&
			!strings.Contains(strings.ToLower(rl.Type), filterQuery) &&
			!strings.Contains(strings.ToLower(redactedPayload), filterQuery) &&
			!strings.Contains(strings.ToLower(rl.Proxy), filterQuery) {
			continue
		}
		hk := ruleHitKey{
			ruleType: normalizeRuleHitType(rl.Type),
			payload:  strings.ToLower(strings.TrimSpace(rl.Payload)),
		}
		entry := RuleEntry{
			Index:       i,
			Type:        rl.Type,
			Payload:     redactedPayload,
			Proxy:       rl.Proxy,
			Size:        rl.Size,
			HitCount:    hitCounts[hk],
			SourceLayer: classifyRuleSourceLayer(rl.Type, rl.Payload, rl.Proxy, globalSet, profileOverrideSet, ruleTemplate),
		}
		if rl.Extra != nil {
			hc := rl.Extra.HitCount
			mc := rl.Extra.MissCount
			entry.NativeHitCount = &hc
			entry.NativeMissCount = &mc
			entry.HitAt = rl.Extra.HitAt
			entry.MissAt = rl.Extra.MissAt
		}
		entries = append(entries, entry)
	}

	totalCount := len(entries)
	truncated := false
	if offset > 0 {
		if offset >= len(entries) {
			entries = []RuleEntry{}
		} else {
			entries = entries[offset:]
		}
	}
	if limit > 0 && len(entries) > limit {
		entries = entries[:limit]
		truncated = true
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
			if meta := s.currentPolicyMeta(); meta != nil {
				if mp, ok := meta.RuleProviders[name]; ok {
					pi.Path = mp.Path
				}
			}
			providers = append(providers, pi)
		}
	}

	diff := rules.DiffRules(rules.RulesFromMihomo(liveRules), s.repoRules)
	diffCount := ruleDiffCount(diff)
	base := RulesResponse{
		Rules:              entries,
		Providers:          providers,
		LiveVsRepoRuleDiff: diffCount,
		RuleDiff:           &diff,
	}
	if paged {
		writeJSON(w, http.StatusOK, rulesPagedResponse{
			RulesResponse: base,
			TotalCount:    totalCount,
			Offset:        offset,
			Limit:         limit,
			Truncated:     truncated,
		})
		return
	}
	writeJSON(w, http.StatusOK, base)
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

func isValidProviderName(name string) bool {
	if name == "" || len(name) > 128 {
		return false
	}
	if strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// GET /api/providers/proxies
func (s *Server) handleProxyProviders(w http.ResponseWriter, r *http.Request) {
	mc := s.mihomoClient()
	if mc == nil {
		writeError(w, http.StatusServiceUnavailable, "mihomo controller client not configured")
		return
	}
	liveProviders, err := mc.GetProxyProviders(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, redact.Text(err.Error()))
		return
	}
	names := make([]string, 0, len(liveProviders))
	for name := range liveProviders {
		names = append(names, name)
	}
	sort.Strings(names)
	providers := make([]ProxyProviderInfo, 0, len(names))
	for _, name := range names {
		lp := liveProviders[name]
		providers = append(providers, ProxyProviderInfo{
			Name:        name,
			Type:        lp.Type,
			VehicleType: lp.VehicleType,
			ProxyCount:  len(lp.Proxies),
			UpdatedAt:   lp.UpdatedAt,
			TestURL:     redact.Text(lp.TestURL),
		})
	}
	writeJSON(w, http.StatusOK, ProxyProvidersResponse{Providers: providers})
}

// POST /api/providers/proxies/{name}/refresh
func (s *Server) handleRefreshProxyProvider(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	name := strings.TrimSpace(r.PathValue("name"))
	if !isValidProviderName(name) {
		writeError(w, http.StatusBadRequest, "invalid or empty proxy provider name")
		return
	}
	mc := s.mihomoClient()
	if mc == nil {
		writeError(w, http.StatusServiceUnavailable, "mihomo controller client not configured")
		return
	}
	ctx := r.Context()
	if err := mc.UpdateProxyProvider(ctx, name); err != nil {
		s.writeAudit(ctx, r, "provider.proxy.refresh", name, nil, nil, "err", started, err.Error())
		writeError(w, http.StatusBadGateway, redact.Text(err.Error()))
		return
	}
	resp := RefreshProxyProviderResponse{OK: true, Name: name}
	s.writeAudit(ctx, r, "provider.proxy.refresh", name, nil, resp, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

// POST /api/providers/rules/{name}/refresh
func (s *Server) handleRefreshRuleProvider(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	name := strings.TrimSpace(r.PathValue("name"))
	if !isValidProviderName(name) {
		writeError(w, http.StatusBadRequest, "invalid or empty rule provider name")
		return
	}
	mc := s.mihomoClient()
	if mc == nil {
		writeError(w, http.StatusServiceUnavailable, "mihomo controller client not configured")
		return
	}
	ctx := r.Context()
	if err := mc.UpdateRuleProvider(ctx, name); err != nil {
		s.writeAudit(ctx, r, "provider.rule.refresh", name, nil, nil, "err", started, err.Error())
		writeError(w, http.StatusBadGateway, redact.Text(err.Error()))
		return
	}
	resp := RefreshRuleProviderResponse{OK: true, Name: name}
	s.writeAudit(ctx, r, "provider.rule.refresh", name, nil, resp, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

// POST /api/cache/flush
func (s *Server) handleFlushCache(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var req FlushCacheRequest
	if err := decodeJSONBody(w, r, 1024, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	target := strings.ToLower(strings.TrimSpace(req.Target))
	if target == "" {
		target = "all"
	}
	switch target {
	case "dns", "fakeip", "all":
	default:
		writeError(w, http.StatusBadRequest, "invalid target; must be dns, fakeip, or all")
		return
	}
	mc := s.mihomoClient()
	if mc == nil {
		writeError(w, http.StatusServiceUnavailable, "mihomo controller client not configured")
		return
	}
	ctx := r.Context()
	flushed := make([]string, 0, 2)
	var errs []string
	if target == "dns" || target == "all" {
		if err := mc.FlushDNSCache(ctx); err != nil {
			errs = append(errs, "dns: "+redact.Text(err.Error()))
		} else {
			flushed = append(flushed, "dns")
		}
	}
	if target == "fakeip" || target == "all" {
		if err := mc.FlushFakeIPCache(ctx); err != nil {
			errs = append(errs, "fakeip: "+redact.Text(err.Error()))
		} else {
			flushed = append(flushed, "fakeip")
		}
	}
	if len(errs) > 0 {
		errMsg := strings.Join(errs, "; ")
		resp := FlushCacheResponse{OK: false, Target: target, Flushed: flushed, Error: errMsg}
		s.writeAudit(ctx, r, "cache.flush", target, nil, resp, "err", started, errMsg)
		writeJSON(w, http.StatusBadGateway, resp)
		return
	}
	resp := FlushCacheResponse{OK: true, Target: target, Flushed: flushed}
	s.writeAudit(ctx, r, "cache.flush", target, nil, resp, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}
