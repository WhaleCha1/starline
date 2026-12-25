package api

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"starline/internal/collector"
	"starline/internal/config"
	"starline/internal/mihomo"
	"starline/internal/redact"
	"starline/internal/store"
)

const (
	delayHealthOKMaxMS   = 300
	delayHealthWarnMaxMS = 600
	delayTimeoutCutoffMS = 3500
	minMedianDiffSamples = 3
	liveTargetsCacheTTL  = 15 * time.Second
)

// groupGraph holds structural policy graph facts used to classify groups into
// "business", "infra", or "pool" without hardcoding personal group names.
type groupGraph struct {
	infraOverride    map[string]struct{}
	poolOverride     map[string]struct{}
	priorityOverride map[string]struct{}
	directDialerDep  map[string]struct{}
	dialerClosure    map[string]struct{}
	ruleTargets      map[string]bool
	referencedBy     map[string][]string
}

func makeNameSet(items []string) map[string]struct{} {
	set := make(map[string]struct{}, len(items))
	for _, raw := range items {
		if s := strings.TrimSpace(raw); s != "" {
			set[s] = struct{}{}
		}
	}
	return set
}

// extractRuleTarget parses the target policy/group name from a Clash/Mihomo rule string.
// Returns "" for empty lines, comments, or malformed rules.
func extractRuleTarget(raw string) string {
	line := strings.TrimSpace(raw)
	if line == "" || strings.HasPrefix(line, "#") {
		return ""
	}
	parts := strings.Split(line, ",")
	for len(parts) > 0 {
		last := strings.TrimSpace(parts[len(parts)-1])
		if last == "" {
			parts = parts[:len(parts)-1]
			continue
		}
		lower := strings.ToLower(last)
		if lower == "no-resolve" || lower == "src" {
			parts = parts[:len(parts)-1]
			continue
		}
		if len(parts) < 2 {
			return ""
		}
		return last
	}
	return ""
}

func buildGroupGraph(
	proxyMap map[string]mihomo.ProxyInfo,
	groupMeta map[string]config.ProxyGroupMeta,
	nodeMeta map[string]config.ProxyNodeMeta,
	ruleTargets map[string]bool,
	classify config.ProfileClassify,
) groupGraph {
	g := groupGraph{
		infraOverride:    makeNameSet(classify.InfraGroups),
		poolOverride:     makeNameSet(classify.PoolGroups),
		priorityOverride: makeNameSet(classify.PriorityGroups),
		directDialerDep:  make(map[string]struct{}),
		dialerClosure:    make(map[string]struct{}),
		ruleTargets:      ruleTargets,
		referencedBy:     make(map[string][]string),
	}
	if g.ruleTargets == nil {
		g.ruleTargets = map[string]bool{}
	}

	addDialer := func(dep string) {
		d := strings.TrimSpace(dep)
		if d == "" {
			return
		}
		if info, ok := proxyMap[d]; ok && mihomo.IsGroupType(info.Type) {
			g.directDialerDep[d] = struct{}{}
			g.dialerClosure[d] = struct{}{}
		}
	}
	for _, info := range proxyMap {
		addDialer(info.DialerProxy)
	}
	for _, nm := range nodeMeta {
		addDialer(nm.DialerProxy)
	}

	// Record group -> child group parent edges.
	for name, info := range proxyMap {
		if !mihomo.IsGroupType(info.Type) {
			continue
		}
		for _, member := range info.All {
			if cInfo, ok := proxyMap[member]; ok && mihomo.IsGroupType(cInfo.Type) && member != name {
				g.referencedBy[member] = append(g.referencedBy[member], name)
			}
		}
	}

	// Fixed-point propagation: a group joins dialerClosure if it is NOT directly
	// targeted by a top-level rule, has at least one parent, and ALL its parents
	// are already in dialerClosure. Shared pools referenced by business groups stay out.
	changed := true
	for changed {
		changed = false
		for name, parents := range g.referencedBy {
			if name == "GLOBAL" || len(parents) == 0 {
				continue
			}
			if _, already := g.dialerClosure[name]; already {
				continue
			}
			if g.ruleTargets[name] {
				continue
			}
			allInDialer := true
			for _, p := range parents {
				if _, ok := g.dialerClosure[p]; !ok {
					allInDialer = false
					break
				}
			}
			if allInDialer {
				g.dialerClosure[name] = struct{}{}
				changed = true
			}
		}
	}

	return g
}

// tier categorizes policy groups into "business", "infra", or "pool".
// Explicit profile overrides win first; structural graph rules handle unconfigured groups.
// Unknown/new Selector groups default to "business" so they are never hidden.
func (g *groupGraph) tier(name, groupType string, hasProviderUse bool) string {
	if _, ok := g.infraOverride[name]; ok {
		return "infra"
	}
	if _, ok := g.poolOverride[name]; ok {
		return "pool"
	}
	if _, ok := g.priorityOverride[name]; ok {
		return "business"
	}
	if name == "GLOBAL" {
		return "infra"
	}
	if _, ok := g.directDialerDep[name]; ok {
		return "infra"
	}
	if g.ruleTargets[name] {
		return "business"
	}
	if _, ok := g.dialerClosure[name]; ok {
		return "infra"
	}
	isAuto := groupType == "URLTest" || groupType == "Fallback" || groupType == "LoadBalance"
	if isAuto {
		// Fallback with explicit members (no provider use) referenced by another group
		// is typically an internal failover helper.
		if groupType == "Fallback" && !hasProviderUse && len(g.referencedBy[name]) > 0 {
			return "infra"
		}
		return "pool"
	}
	return "business"
}

func (s *Server) invalidateLiveTargets() {
	s.liveTargetsMu.Lock()
	s.liveTargets = nil
	s.liveTargetsExp = time.Time{}
	s.liveTargetsMu.Unlock()
}

func (s *Server) collectRuleTargets(ctx context.Context) map[string]bool {
	targets := make(map[string]bool)
	for _, rl := range s.repoRules {
		if t := extractRuleTarget(rl); t != "" {
			targets[t] = true
		}
	}
	if len(targets) > 0 {
		return targets
	}
	mc := s.mihomoClient()
	if mc == nil {
		return targets
	}
	now := time.Now()
	s.liveTargetsMu.Lock()
	if s.liveTargets != nil && now.Before(s.liveTargetsExp) {
		cached := s.liveTargets
		s.liveTargetsMu.Unlock()
		return cached
	}
	s.liveTargetsMu.Unlock()

	liveTargets := make(map[string]bool)
	rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	liveRules, err := mc.GetRules(rctx)
	if err != nil {
		// Do not cache empty results on transient controller errors.
		return liveTargets
	}
	for _, rl := range liveRules {
		if t := strings.TrimSpace(rl.Proxy); t != "" {
			liveTargets[t] = true
		}
	}
	s.liveTargetsMu.Lock()
	s.liveTargets = liveTargets
	s.liveTargetsExp = time.Now().Add(liveTargetsCacheTTL)
	s.liveTargetsMu.Unlock()
	return liveTargets
}

func (s *Server) buildGroupGraph(
	ctx context.Context,
	proxyMap map[string]mihomo.ProxyInfo,
	groupMeta map[string]config.ProxyGroupMeta,
	nodeMeta map[string]config.ProxyNodeMeta,
) groupGraph {
	return buildGroupGraph(proxyMap, groupMeta, nodeMeta, s.collectRuleTargets(ctx), s.profile.Classification)
}

func tierSortRank(tier string) int {
	switch tier {
	case "business":
		return 0
	case "infra":
		return 1
	case "pool":
		return 2
	default:
		return 3
	}
}

func (s *Server) sortedGroupNamesWithGraph(
	proxyMap map[string]mihomo.ProxyInfo,
	groupMeta map[string]config.ProxyGroupMeta,
	graph *groupGraph,
	excludeHidden bool,
) []string {
	prio := s.profile.Classification.PriorityGroups
	priorityIdx := make(map[string]int, len(prio))
	for i, name := range prio {
		if n := strings.TrimSpace(name); n != "" {
			if _, exists := priorityIdx[n]; !exists {
				priorityIdx[n] = i
			}
		}
	}
	names := make([]string, 0, len(proxyMap))
	rankByName := make(map[string]int, len(proxyMap))
	for name, info := range proxyMap {
		if !mihomo.IsGroupType(info.Type) {
			continue
		}
		if excludeHidden && info.Hidden {
			continue
		}
		names = append(names, name)
		gm := groupMeta[name]
		hasProvider := len(gm.Use) > 0 || info.ProviderName != ""
		rankByName[name] = tierSortRank(graph.tier(name, info.Type, hasProvider))
	}
	sort.Slice(names, func(i, j int) bool {
		pi, iOK := priorityIdx[names[i]]
		pj, jOK := priorityIdx[names[j]]
		switch {
		case iOK && jOK:
			return pi < pj
		case iOK:
			return true
		case jOK:
			return false
		}
		ri, rj := rankByName[names[i]], rankByName[names[j]]
		if ri != rj {
			return ri < rj
		}
		return names[i] < names[j]
	})
	return names
}

// classifyDelayHealth applies the built-in default latency threshold.
func classifyDelayHealth(alive bool, delayMS int) string {
	return classifyDelayHealthWithConfig(alive, delayMS, config.DefaultDetection())
}

// classifyDelayHealthWithConfig applies a single consistent latency health threshold
// from effective DetectionConfig across KPI, Col 1, Col 2, and Col 3.
func classifyDelayHealthWithConfig(alive bool, delayMS int, cfg config.DetectionConfig) string {
	if !alive {
		return "err"
	}
	if delayMS <= 0 {
		return "unknown"
	}
	okMax := cfg.DelayOkMS
	warnMax := cfg.DelayWarnMS
	if okMax <= 0 {
		okMax = delayHealthOKMaxMS
	}
	if warnMax <= okMax {
		warnMax = delayHealthWarnMaxMS
	}
	if delayMS < okMax {
		return "ok"
	}
	if delayMS <= warnMax {
		return "warn"
	}
	return "err"
}

func computeMedian(sortedVals []int) float64 {
	n := len(sortedVals)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return float64(sortedVals[n/2])
	}
	return math.Round((float64(sortedVals[n/2-1]+sortedVals[n/2])/2.0)*10) / 10
}

func buildSemanticHops(hopTree []HopNode) []SemanticHop {
	return buildSemanticHopsWithConfig(hopTree, config.DefaultDetection())
}

func buildSemanticHopsWithConfig(hopTree []HopNode, cfg config.DetectionConfig) []SemanticHop {
	if len(hopTree) == 0 {
		return nil
	}
	var linear []HopNode
	cur := &hopTree[0]
	for cur != nil {
		linear = append(linear, *cur)
		if len(cur.Children) == 0 {
			break
		}
		cur = &cur.Children[0]
	}

	type concreteEntry struct {
		node               HopNode
		inheritedDelayMS   int
		inheritedDelayFrom bool
	}
	concrete := make([]concreteEntry, 0, len(linear))
	pendingGroupDelay := 0
	for _, n := range linear {
		if mihomo.IsGroupType(n.Type) {
			if n.DelayMS > 0 {
				pendingGroupDelay = n.DelayMS
			}
			continue
		}
		ce := concreteEntry{node: n}
		if n.DelayMS <= 0 && pendingGroupDelay > 0 {
			ce.inheritedDelayMS = pendingGroupDelay
			ce.inheritedDelayFrom = true
		}
		pendingGroupDelay = 0
		concrete = append(concrete, ce)
	}
	if len(concrete) == 0 {
		last := linear[len(linear)-1]
		return []SemanticHop{{
			Role:        "group",
			Label:       "策略组",
			Name:        last.Name,
			Type:        last.Type,
			Alive:       last.Alive,
			DelayMS:     last.DelayMS,
			DelayHealth: classifyDelayHealthWithConfig(last.Alive, last.DelayMS, cfg),
		}}
	}

	hops := make([]SemanticHop, 0, len(concrete))
	for i, ce := range concrete {
		n := ce.node
		role := "relay"
		label := "前置"
		if i == 0 {
			upperName := strings.ToUpper(strings.TrimSpace(n.Name))
			lowerType := strings.ToLower(strings.TrimSpace(n.Type))
			switch {
			case upperName == "DIRECT" || lowerType == "direct":
				role = "direct"
				label = "直连"
			case upperName == "REJECT" || strings.HasPrefix(lowerType, "reject"):
				role = "direct"
				label = "拦截"
			default:
				role = "egress"
				label = "落地"
			}
		} else if i > 1 {
			label = fmt.Sprintf("前置 %d", i)
		}
		delayMS := n.DelayMS
		inherited := false
		if ce.inheritedDelayFrom {
			delayMS = ce.inheritedDelayMS
			inherited = true
		}
		hops = append(hops, SemanticHop{
			Role:           role,
			Label:          label,
			Name:           n.Name,
			Type:           n.Type,
			Alive:          n.Alive,
			DelayMS:        delayMS,
			DelayHealth:    classifyDelayHealthWithConfig(n.Alive, delayMS, cfg),
			DelayInherited: inherited,
		})
	}
	return hops
}

func chainContains(chain []string, group string) bool {
	if group == "" {
		return true
	}
	for _, hop := range chain {
		if hop == group {
			return true
		}
	}
	return false
}

func findMatchingIsolationRule(groupName string, rules []config.IsolationRule) (config.IsolationRule, bool) {
	for _, rule := range rules {
		for _, g := range rule.Groups {
			if strings.TrimSpace(g) == groupName {
				return rule, true
			}
		}
	}
	return config.IsolationRule{}, false
}

// classifyIsolation evaluates the active chain strictly against declarative profile rules.
// When no rule matches the group, it reports "unknown" (or "direct" for DIRECT/REJECT).
func classifyIsolation(
	groupName string,
	chain []string,
	proxyMap map[string]mihomo.ProxyInfo,
	groupMeta map[string]config.ProxyGroupMeta,
	isoRules []config.IsolationRule,
) (status string, ruleName string) {
	if len(chain) == 0 {
		return "unknown", ""
	}
	last := strings.ToUpper(strings.TrimSpace(chain[len(chain)-1]))
	if last == "DIRECT" || last == "REJECT" {
		return "direct", ""
	}

	rule, matched := findMatchingIsolationRule(groupName, isoRules)
	if !matched {
		return "unknown", ""
	}
	displayName := strings.TrimSpace(rule.Name)
	if displayName == "" {
		displayName = strings.TrimSpace(rule.ID)
	}
	if displayName == "" {
		displayName = "isolation"
	}

	allowed := makeNameSet(rule.AllowedProxies)
	hasAllowed := len(allowed) > 0
	for _, g := range rule.Groups {
		if gn := strings.TrimSpace(g); gn != "" {
			allowed[gn] = struct{}{}
		}
	}

	forbiddenAll := false
	forbiddenProviders := make(map[string]struct{}, len(rule.ForbiddenProviders))
	for _, fp := range rule.ForbiddenProviders {
		v := strings.TrimSpace(fp)
		if v == "*" {
			forbiddenAll = true
		} else if v != "" {
			forbiddenProviders[strings.ToLower(v)] = struct{}{}
		}
	}
	hasForbidden := forbiddenAll || len(forbiddenProviders) > 0
	if !hasAllowed && !hasForbidden {
		return "unknown", ""
	}

	checkProvider := func(prov string) bool {
		p := strings.ToLower(strings.TrimSpace(prov))
		if p == "" {
			return false
		}
		if forbiddenAll {
			return true
		}
		_, hit := forbiddenProviders[p]
		return hit
	}

	if hasForbidden {
		if gm, ok := groupMeta[groupName]; ok {
			for _, u := range gm.Use {
				if checkProvider(u) {
					return "mixed", displayName
				}
			}
		}
	}

	for _, hop := range chain {
		if hop == groupName {
			continue
		}
		if hasForbidden {
			if info, ok := proxyMap[hop]; ok && checkProvider(info.ProviderName) {
				return "mixed", displayName
			}
			if gm, ok := groupMeta[hop]; ok {
				for _, u := range gm.Use {
					if checkProvider(u) {
						return "mixed", displayName
					}
				}
			}
		}
		if hasAllowed {
			if _, ok := allowed[hop]; !ok {
				return "mixed", displayName
			}
		}
	}

	return "isolated", displayName
}

func latestDelayFromProxy(proxyMap map[string]mihomo.ProxyInfo, name string) int {
	hist := mihomo.EffectiveHistory(proxyMap, name)
	for i := len(hist) - 1; i >= 0; i-- {
		if hist[i].Delay > 0 {
			return hist[i].Delay
		}
	}
	return 0
}

func (s *Server) proxyMetaMap() (map[string]config.ProxyGroupMeta, map[string]config.ProxyNodeMeta, bool) {
	groups := make(map[string]config.ProxyGroupMeta)
	nodes := make(map[string]config.ProxyNodeMeta)
	if s.policyMeta == nil {
		return groups, nodes, false
	}
	for _, g := range s.policyMeta.ProxyGroups {
		groups[g.Name] = g
	}
	for _, n := range s.policyMeta.Proxies {
		nodes[n.Name] = n
	}
	return groups, nodes, s.policyMeta.StoreSelected
}

func (s *Server) buildHopTree(proxyMap map[string]mihomo.ProxyInfo, nodeMeta map[string]config.ProxyNodeMeta, name string, visited map[string]bool, depth int) []HopNode {
	if name == "" || depth > 6 || visited[name] {
		return nil
	}
	visited[name] = true
	defer delete(visited, name)

	info, ok := proxyMap[name]
	nodeType := ""
	alive := false
	delay := 0
	dialerProxy := ""
	if ok {
		nodeType = info.Type
		alive = info.Alive
		delay = latestDelayFromProxy(proxyMap, name)
		dialerProxy = info.DialerProxy
	}
	if dialerProxy == "" {
		if nm, has := nodeMeta[name]; has {
			dialerProxy = nm.DialerProxy
			if nodeType == "" {
				nodeType = nm.Type
			}
		}
	}

	node := HopNode{
		Name:        name,
		Type:        nodeType,
		Alive:       alive,
		DelayMS:     delay,
		DialerProxy: dialerProxy,
	}

	// Expand dialer-proxy hop first (the real underlay transport chain).
	if dialerProxy != "" {
		children := s.buildHopTree(proxyMap, nodeMeta, dialerProxy, visited, depth+1)
		node.Children = append(node.Children, children...)
	} else if ok && mihomo.IsGroupType(info.Type) && info.Now != "" {
		// Expand currently selected child inside a nested policy group.
		children := s.buildHopTree(proxyMap, nodeMeta, info.Now, visited, depth+1)
		node.Children = append(node.Children, children...)
	}

	return []HopNode{node}
}

// proxyAttention determines whether a policy group has a meaningful store-selected
// cache divergence (only valid on Selector groups, never URLTest/Fallback/LoadBalance)
// and collects human-readable attention reasons for UI warning badges/tooltips.
func proxyAttention(info mihomo.ProxyInfo, gm config.ProxyGroupMeta, delay int, delayHealth string) (bool, []string) {
	isSelector := strings.EqualFold(strings.TrimSpace(info.Type), "Selector")
	cacheDiverged := isSelector && gm.ConfiguredFirst != "" && info.Now != "" && gm.ConfiguredFirst != info.Now
	var reasons []string
	if f := strings.TrimSpace(info.Fixed); f != "" {
		reasons = append(reasons, fmt.Sprintf("已锁定节点: %s", f))
	}
	if cacheDiverged {
		reasons = append(reasons, fmt.Sprintf("运行态偏离 YAML 首选: %s", gm.ConfiguredFirst))
	}
	if !info.Alive {
		reasons = append(reasons, "探测离线")
	} else if delayHealth == "err" && delay > 0 {
		reasons = append(reasons, fmt.Sprintf("延迟偏高 (%dms)", delay))
	}
	return cacheDiverged, reasons
}

func (s *Server) handleRouting(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	reqGroup := strings.TrimSpace(q.Get("group"))
	connID := strings.TrimSpace(q.Get("conn_id"))
	rawWindow := strings.TrimSpace(q.Get("window"))
	dateStr := strings.TrimSpace(q.Get("date"))

	now := time.Now().UTC()
	var (
		winLabel string
		dur      time.Duration
		winStart time.Time
		winEnd   time.Time
		isDay    bool
	)
	if dateStr != "" {
		if parsed, err := time.Parse("2006-01-02", dateStr); err == nil {
			isDay = true
			winLabel = dateStr
			winStart = time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 0, 0, 0, 0, time.UTC)
			winEnd = winStart.Add(24*time.Hour - time.Millisecond)
			dur = 24 * time.Hour
		}
	}
	if !isDay {
		winLabel, dur = parseWindow(rawWindow, "15m", 15*time.Minute)
		winStart = now.Add(-dur)
		winEnd = now
	}

	proxyMap := s.proxies.Snapshot()
	groupMetaMap, nodeMetaMap, storeSelected := s.proxyMetaMap()
	graph := s.buildGroupGraph(r.Context(), proxyMap, groupMetaMap, nodeMetaMap)
	activeConns := s.tracker.Active(now)

	var selectedConn *collector.ActiveConnection
	if connID != "" {
		for i := range activeConns {
			if activeConns[i].ID == connID {
				selectedConn = &activeConns[i]
				break
			}
		}
		if selectedConn == nil && s.store != nil {
			if cs, err := s.store.FindSessionByConnID(r.Context(), connID); err == nil && cs != nil {
				selectedConn = &collector.ActiveConnection{
					ID:          cs.ConnID,
					Host:        cs.Host,
					DstIP:       cs.DstIP,
					DstPort:     cs.DstPort,
					Network:     cs.Network,
					Process:     cs.Process,
					Rule:        cs.Rule,
					RulePayload: cs.RulePayload,
					Chain:       cs.Chain,
					OpenTS:      cs.OpenTS,
					DurationMS:  cs.DurationMS,
					IdleMS:      cs.IdleBeforeCloseMS,
					UpBytes:     cs.UpBytes,
					DownBytes:   cs.DownBytes,
					IsAIHost:    cs.IsAIHost,
				}
			}
		}
	}

	// Pick target group: explicit query param > selected connection's top policy group >
	// profile UI default_group > profile priority_groups > first business group > first group.
	groupName := reqGroup
	if groupName == "" && selectedConn != nil && len(selectedConn.Chain) > 0 {
		for i := len(selectedConn.Chain) - 1; i >= 0; i-- {
			if info, ok := proxyMap[selectedConn.Chain[i]]; ok && mihomo.IsGroupType(info.Type) {
				groupName = selectedConn.Chain[i]
				break
			}
		}
		if groupName == "" {
			groupName = selectedConn.Chain[len(selectedConn.Chain)-1]
		}
	}
	if groupName == "" && s.profile.UI.DefaultGroup != "" {
		if _, ok := proxyMap[s.profile.UI.DefaultGroup]; ok {
			groupName = s.profile.UI.DefaultGroup
		}
	}
	if groupName == "" {
		for _, g := range s.profile.Classification.PriorityGroups {
			if _, ok := proxyMap[g]; ok {
				groupName = g
				break
			}
		}
	}
	if groupName == "" && len(proxyMap) > 0 {
		names := s.sortedGroupNamesWithGraph(proxyMap, groupMetaMap, &graph, true)
		if len(names) == 0 {
			names = s.sortedGroupNamesWithGraph(proxyMap, groupMetaMap, &graph, false)
		}
		if len(names) > 0 {
			groupName = names[0]
		}
	}

	// Exact SQL reliability lookup over [winStart, winEnd] with dynamic detection config.
	det := s.effectiveDetection(r.Context()).Effective
	relByName := make(map[string]store.ReliabilityAgg)
	groupCandStats := make(map[string]store.ReliabilityAgg)
	var groupRep store.GroupDetectionReport
	var hasGroupRep bool
	if s.store != nil {
		if aggs, err := s.store.QueryReliabilityWithDetection(r.Context(), winStart, winEnd, "all", det); err == nil {
			for _, a := range aggs {
				relByName[a.Name] = a
			}
		}
		if groupName != "" {
			hostExact := ""
			if selectedConn != nil {
				hostExact = selectedConn.Host
			}
			if rep, err := s.store.QueryGroupStatsWithDetection(r.Context(), groupName, winStart, winEnd, hostExact, det); err == nil {
				groupRep = rep
				hasGroupRep = true
				groupCandStats = rep.CandidateStats
			}
		}
	}

	var groupInfo *RoutingGroupInfo
	candidates := make([]RoutingCandidate, 0)
	resolvedChain := []string{}
	currentDelay := 0
	delayHealth := "unknown"
	var avgDelayDiff *float64
	var medianDelayMS *float64
	var medianDelayDiffMS *float64
	delaySampleCount := 0

	if pInfo, ok := proxyMap[groupName]; ok {
		resolvedChain = mihomo.ResolveChain(proxyMap, groupName)
		currentDelay = latestDelayFromProxy(proxyMap, groupName)
		delayHealth = classifyDelayHealthWithConfig(pInfo.Alive, currentDelay, det)
		gm := groupMetaMap[groupName]
		hasProviderUse := len(gm.Use) > 0 || pInfo.ProviderName != ""
		cacheDiverged, _ := proxyAttention(pInfo, gm, currentDelay, delayHealth)
		groupInfo = &RoutingGroupInfo{
			Name:            groupName,
			Type:            pInfo.Type,
			Tier:            graph.tier(groupName, pInfo.Type, hasProviderUse),
			Now:             pInfo.Now,
			Fixed:           pInfo.Fixed,
			ConfiguredFirst: gm.ConfiguredFirst,
			CacheDiverged:   cacheDiverged,
			StoreSelected:   storeSelected,
			DelayMS:         currentDelay,
			DelayHealth:     delayHealth,
			Alive:           pInfo.Alive,
		}

		// Compute honest p50 delay baseline excluding 0ms and >=3500ms timeout samples.
		baselineNode := groupName
		if len(resolvedChain) > 0 {
			baselineNode = resolvedChain[len(resolvedChain)-1]
		}
		var samples []int
		if s.store != nil {
			if vals, err := s.store.QueryProxyDelaySamples(r.Context(), baselineNode, winStart, winEnd, delayTimeoutCutoffMS); err == nil && len(vals) > 0 {
				samples = vals
			} else if baselineNode != groupName {
				if vals, err := s.store.QueryProxyDelaySamples(r.Context(), groupName, winStart, winEnd, delayTimeoutCutoffMS); err == nil && len(vals) > 0 {
					samples = vals
				}
			}
		}
		if len(samples) == 0 {
			for _, h := range mihomo.EffectiveHistory(proxyMap, groupName) {
				if h.Delay > 0 && h.Delay < delayTimeoutCutoffMS {
					samples = append(samples, h.Delay)
				}
			}
			sort.Ints(samples)
		}
		delaySampleCount = len(samples)
		if delaySampleCount > 0 {
			med := computeMedian(samples)
			medianDelayMS = &med
			if delaySampleCount >= minMedianDiffSamples && currentDelay > 0 && currentDelay < delayTimeoutCutoffMS {
				diff := math.Round((float64(currentDelay)-med)*10) / 10
				medianDelayDiffMS = &diff
			}
		}

		for _, candName := range pInfo.All {
			cInfo, cOK := proxyMap[candName]
			cType := ""
			cAlive := false
			cDelay := 0
			if cOK {
				cType = cInfo.Type
				cAlive = cInfo.Alive
				cDelay = latestDelayFromProxy(proxyMap, candName)
			}
			isActive := candName == pInfo.Now
			// Prefer group-scoped SQL stats for exact window consistency with KPIs;
			// only fall back to global reliability on inactive backup candidates.
			rel, hasGroupStat := groupCandStats[candName]
			if !hasGroupStat && cOK && mihomo.IsGroupType(cInfo.Type) {
				if chain := mihomo.ResolveChain(proxyMap, candName); len(chain) > 0 {
					leaf := chain[len(chain)-1]
					if leaf != candName {
						if leafStat, has := groupCandStats[leaf]; has {
							rel = leafStat
							hasGroupStat = true
						}
					}
				}
			}
			if !hasGroupStat && !isActive {
				rel = relByName[candName]
				if rel.ConnCount == 0 && cOK && mihomo.IsGroupType(cInfo.Type) {
					if chain := mihomo.ResolveChain(proxyMap, candName); len(chain) > 0 {
						leaf := chain[len(chain)-1]
						if leaf != candName {
							if leafRel, has := relByName[leaf]; has {
								rel = leafRel
							}
						}
					}
				}
			}
			cand := RoutingCandidate{
				Name:                candName,
				Type:                cType,
				IsActive:            isActive,
				Alive:               cAlive,
				DelayMS:             cDelay,
				DelayHealth:         classifyDelayHealthWithConfig(cAlive, cDelay, det),
				Over60sSurvivalPct:  rel.Over60sSurvivalPct,
				SurvivalSampleCount: rel.SurvivalSampleCount,
				LongConnSampleCount: rel.LongConnSampleCount,
				LongConnSurvivalPct: rel.LongConnSurvivalPct,
				ShortConnCount:      rel.ShortConnCount,
				CliffDrops:          rel.CliffDrops,
			}
			if isActive {
				cand.HopTree = s.buildHopTree(proxyMap, nodeMetaMap, candName, map[string]bool{groupName: true}, 0)
				cand.SemanticHops = buildSemanticHopsWithConfig(cand.HopTree, det)
				if rel.AvgDelayMS > 0 && cDelay > 0 && cDelay < delayTimeoutCutoffMS {
					diff := math.Round((float64(cDelay)-rel.AvgDelayMS)*10) / 10
					avgDelayDiff = &diff
				}
			}
			candidates = append(candidates, cand)
		}
	}

	// Count active connections, max idle, and aggregate top domains for this group (or selected conn).
	type domainAgg struct {
		host            string
		activeCount     int
		closedCount     int64
		cliffDrops      int64
		lastRule        string
		lastRulePayload string
	}
	domainMap := make(map[string]*domainAgg)
	getDomain := func(rawHost string) *domainAgg {
		h := strings.TrimSpace(redact.Text(rawHost))
		if h == "" {
			h = "(bare-ip)"
		}
		if d, ok := domainMap[h]; ok {
			return d
		}
		d := &domainAgg{host: h}
		domainMap[h] = d
		return d
	}

	activeForScope := 0
	var maxIdleActive int64
	for _, c := range activeConns {
		matched := false
		if selectedConn != nil {
			matched = c.ID == selectedConn.ID
		} else {
			matched = chainContains(c.Chain, groupName)
		}
		if matched {
			activeForScope++
			if c.IdleMS > maxIdleActive {
				maxIdleActive = c.IdleMS
			}
			d := getDomain(c.Host)
			d.activeCount++
			if c.Rule != "" {
				d.lastRule = c.Rule
				d.lastRulePayload = redact.Text(c.RulePayload)
			}
		}
	}

	// Exact SQL window stats & domain aggregation over [winStart, winEnd] (zero 200-cap!).
	var dropCount, cliffCount, idleRecycleCount int64
	scrubberMarks := make([]ScrubberMark, 0)
	hostExactFilter := ""
	if selectedConn != nil {
		hostExactFilter = selectedConn.Host
	}
	if s.store != nil {
		if !hasGroupRep {
			if rep, err := s.store.QueryGroupStatsWithDetection(r.Context(), groupName, winStart, winEnd, hostExactFilter, det); err == nil {
				groupRep = rep
				hasGroupRep = true
			}
		}
		if hasGroupRep {
			dropCount = groupRep.ClosedCount
			cliffCount = groupRep.AnomalyDropCount
			idleRecycleCount = groupRep.IdleRecycleCount
			for _, ds := range groupRep.Domains {
				dom := getDomain(ds.Host)
				dom.closedCount += ds.ClosedCount
				dom.cliffDrops += ds.CliffDrops
				if dom.lastRule == "" && ds.LastRule != "" {
					dom.lastRule = ds.LastRule
					dom.lastRulePayload = redact.Text(ds.LastRulePayload)
				}
			}
		}
	}

	// Build Activity series: hot 1s ring for live conn or <=15m today; cold 60s buckets for history.
	var activity collector.ActivitySeries
	if connID != "" {
		if ser, ok := s.tracker.ConnActivity(connID, minDuration(dur, 15*time.Minute), now); ok {
			activity = ser
		} else {
			activity = collector.ActivitySeries{
				Scope:       "conn",
				ResolutionS: 1,
				Bucketed:    false,
				WindowStart: store.FormatTime(now.Add(-minDuration(dur, 15*time.Minute))),
				WindowEnd:   store.FormatTime(now),
				Segments:    []collector.ActivitySegment{},
			}
		}
	} else {
		useCold := isDay || dur > 15*time.Minute
		if useCold && s.store != nil {
			buckets, err := s.store.QueryActivityBuckets(r.Context(), groupName, winStart, winEnd)
			var minDrops []store.GroupMinuteDrops
			var minErr error
			if hasGroupRep {
				minDrops = groupRep.MinuteDrops
			} else {
				minDrops, minErr = s.store.QueryGroupMinuteDrops(r.Context(), groupName, winStart, winEnd)
			}
			if (err == nil && (len(buckets) > 0 || isDay)) || (minErr == nil && len(minDrops) > 0) {
				segByTS := make(map[string]*collector.ActivitySegment, len(buckets)+len(minDrops))
				var maxIdle int64
				for _, b := range buckets {
					if b.IdleMSMax > maxIdle {
						maxIdle = b.IdleMSMax
					}
					tsKey := store.FormatTime(b.BucketTS.UTC().Truncate(time.Minute))
					st := "idle"
					if b.UpDelta > 0 || b.DownDelta > 0 {
						if b.UpDelta > b.DownDelta {
							st = "upload"
						} else {
							st = "download"
						}
					}
					// Reset stale drop/cliff counts; overlay exact true SQL counts below.
					segByTS[tsKey] = &collector.ActivitySegment{
						TS:        tsKey,
						State:     st,
						UpDelta:   b.UpDelta,
						DownDelta: b.DownDelta,
						IdleMS:    b.IdleMSMax,
						TailNode:  b.DominantTailNode,
					}
				}
				if minErr == nil {
					for _, md := range minDrops {
						tsKey := store.FormatTime(md.MinuteTS.UTC().Truncate(time.Minute))
						seg, ok := segByTS[tsKey]
						if !ok {
							seg = &collector.ActivitySegment{TS: tsKey, State: "idle"}
							segByTS[tsKey] = seg
						}
						seg.DropCount = md.DropCount
						seg.CliffCount = md.CliffCount
						if md.DropCount > 0 {
							seg.State = "drop"
						}
					}
				}
				segs := make([]collector.ActivitySegment, 0, len(segByTS))
				for _, seg := range segByTS {
					segs = append(segs, *seg)
				}
				sort.Slice(segs, func(i, j int) bool { return segs[i].TS < segs[j].TS })
				activity = collector.ActivitySeries{
					Scope:       "group",
					ResolutionS: 60,
					Bucketed:    true,
					MaxIdleMS:   maxIdle,
					WindowStart: store.FormatTime(winStart),
					WindowEnd:   store.FormatTime(winEnd),
					Segments:    segs,
				}
			}
		}
		if activity.Scope == "" {
			activity = s.tracker.GroupActivity(groupName, minDuration(dur, 15*time.Minute), now)
		}
	}
	if maxIdleActive > activity.MaxIdleMS {
		activity.MaxIdleMS = maxIdleActive
	}
	// Guarantee ActivityStrip header counters stay strictly aligned with KPIs.
	activity.ActiveCount = activeForScope
	activity.DropCount = dropCount
	activity.CliffCount = cliffCount

	// Collect scrubber marks within [winStart, winEnd] (capped visually at 120 drop marks).
	if s.store != nil {
		if drops, err := s.store.QueryGroupClosedSessionsWithDetection(r.Context(), groupName, winStart, winEnd, hostExactFilter, 120, det); err == nil {
			for _, item := range drops {
				d := item.Session
				cls := item.Class
				sev := "info"
				label := fmt.Sprintf("%s 断开 (%.0fs)", redact.Text(d.Host), float64(d.DurationMS)/1000.0)
				switch cls.CloseReason {
				case store.CloseReasonAnomalyDrop:
					sev = "error"
					label = fmt.Sprintf("%s 异常中断 %ds", redact.Text(d.Host), cls.MatchedWindowS)
				case store.CloseReasonIdleRecycle:
					sev = "info"
					label = fmt.Sprintf("%s 空闲回收 %ds", redact.Text(d.Host), cls.MatchedWindowS)
				}
				scrubberMarks = append(scrubberMarks, ScrubberMark{
					TS:       store.FormatTime(d.CloseTS),
					Kind:     "conn_drop",
					Label:    label,
					Severity: sev,
				})
			}
		}
		if switches, err := s.store.QueryProxySwitches(r.Context(), winStart, 100); err == nil {
			for _, sw := range switches {
				if isDay && sw.TS.After(winEnd) {
					continue
				}
				if groupName != "" && sw.GroupName != groupName {
					continue
				}
				if len(scrubberMarks) < 160 {
					scrubberMarks = append(scrubberMarks, ScrubberMark{
						TS:       store.FormatTime(sw.TS),
						Kind:     "proxy_switch",
						Label:    fmt.Sprintf("%s: %s → %s", sw.GroupName, sw.FromNode, sw.ToNode),
						Severity: "info",
					})
				}
			}
		}
		if agyEvents, err := s.store.QueryAgyEvents(r.Context(), winStart, "", 80); err == nil {
			for _, ev := range agyEvents {
				if isDay && ev.TS.After(winEnd) {
					continue
				}
				if len(scrubberMarks) < 200 {
					scrubberMarks = append(scrubberMarks, ScrubberMark{
						TS:       store.FormatTime(ev.TS),
						Kind:     "agy_retry",
						Label:    redact.Text(ev.Title),
						Severity: "warn",
					})
				}
			}
		}
	}
	sort.Slice(scrubberMarks, func(i, j int) bool { return scrubberMarks[i].TS < scrubberMarks[j].TS })

	// Build top_domains sorted by cliff_drops > active_count > closed_count > host (top 5).
	topDomains := make([]RoutingTopDomain, 0, len(domainMap))
	for _, d := range domainMap {
		topDomains = append(topDomains, RoutingTopDomain{
			Host:            d.host,
			ActiveCount:     d.activeCount,
			ClosedCount:     d.closedCount,
			CliffDrops:      d.cliffDrops,
			LastRule:        d.lastRule,
			LastRulePayload: d.lastRulePayload,
		})
	}
	sort.Slice(topDomains, func(i, j int) bool {
		if topDomains[i].CliffDrops != topDomains[j].CliffDrops {
			return topDomains[i].CliffDrops > topDomains[j].CliffDrops
		}
		if topDomains[i].ActiveCount != topDomains[j].ActiveCount {
			return topDomains[i].ActiveCount > topDomains[j].ActiveCount
		}
		if topDomains[i].ClosedCount != topDomains[j].ClosedCount {
			return topDomains[i].ClosedCount > topDomains[j].ClosedCount
		}
		return topDomains[i].Host < topDomains[j].Host
	})
	if len(topDomains) > 5 {
		topDomains = topDomains[:5]
	}

	// Rule match snippet for Col 2.
	var ruleMatch *RoutingRuleMatch
	if selectedConn != nil && selectedConn.Rule != "" {
		ruleMatch = &RoutingRuleMatch{
			Type:       selectedConn.Rule,
			Payload:    redact.Text(selectedConn.RulePayload),
			Proxy:      groupName,
			Exact:      true,
			Confidence: "exact",
		}
	}

	isolation, isoRuleName := classifyIsolation(groupName, resolvedChain, proxyMap, groupMetaMap, s.profile.Isolation)
	rationale := buildRationaleWithRecycle(groupName, groupInfo, resolvedChain, isolation, isoRuleName, winLabel, dropCount, cliffCount, idleRecycleCount, selectedConn)

	writeJSON(w, http.StatusOK, RoutingResponse{
		Rationale:       rationale,
		IsolationStatus: isolation,
		RuleMatch:       ruleMatch,
		TopDomains:      topDomains,
		Group:           groupInfo,
		Candidates:      candidates,
		Kpis: RoutingKpis{
			CurrentDelayMS:    currentDelay,
			DelayHealth:       delayHealth,
			MedianDelayMS:     medianDelayMS,
			DelaySampleCount:  delaySampleCount,
			MedianDelayDiffMS: medianDelayDiffMS,
			AvgDelayDiffMS:    avgDelayDiff,
			ActiveCount:       activeForScope,
			MaxIdleMS:         activity.MaxIdleMS,
			DropCount:         dropCount,
			CliffCount:        cliffCount,
			ClosedCount:       dropCount,
			CliffDropCount:    cliffCount,
			AnomalyDropCount:  cliffCount,
			IdleRecycleCount:  idleRecycleCount,
		},
		Activity:      activity,
		ScrubberMarks: scrubberMarks,
	})
}

func buildRationale(groupName string, info *RoutingGroupInfo, chain []string, isolation, isoRuleName, winLabel string, drops, cliffs int64, conn *collector.ActiveConnection) string {
	return buildRationaleWithRecycle(groupName, info, chain, isolation, isoRuleName, winLabel, drops, cliffs, 0, conn)
}

func buildRationaleWithRecycle(groupName string, info *RoutingGroupInfo, chain []string, isolation, isoRuleName, winLabel string, drops, anomalyDrops, idleRecycles int64, conn *collector.ActiveConnection) string {
	var parts []string
	if conn != nil {
		host := redact.Text(conn.Host)
		if host == "" {
			host = "(bare-ip)"
		}
		parts = append(parts, fmt.Sprintf("连接 %s 经由 %s", host, strings.Join(chain, " › ")))
	} else if info != nil && len(chain) > 0 {
		parts = append(parts, fmt.Sprintf("%s 当前走 %s", groupName, strings.Join(chain, " › ")))
	} else if groupName != "" {
		parts = append(parts, fmt.Sprintf("策略组 %s 当前无实时快照", groupName))
	} else {
		parts = append(parts, "尚未检测到活跃策略组")
	}

	if info != nil {
		if info.Fixed != "" {
			parts = append(parts, fmt.Sprintf("已锁定节点 %s（自动故障转移已暂停）", info.Fixed))
		}
		if info.CacheDiverged && info.ConfiguredFirst != "" {
			parts = append(parts, fmt.Sprintf("运行态缓存偏离 YAML 首选 %s", info.ConfiguredFirst))
		}
	}

	switch isolation {
	case "isolated":
		if isoRuleName != "" {
			parts = append(parts, fmt.Sprintf("满足「%s」隔离策略", isoRuleName))
		}
	case "mixed":
		if isoRuleName != "" {
			parts = append(parts, fmt.Sprintf("警告：链路违反「%s」隔离策略", isoRuleName))
		} else {
			parts = append(parts, "警告：链路混入非允许出口节点")
		}
	case "direct":
		parts = append(parts, "当前为直连/拦截规则")
	}

	if anomalyDrops > 0 {
		if idleRecycles > 0 {
			parts = append(parts, fmt.Sprintf("窗口 %s 内发生 %d 次异常中断，另含 %d 次空闲回收（总断开 %d 次）", winLabel, anomalyDrops, idleRecycles, drops))
		} else {
			parts = append(parts, fmt.Sprintf("窗口 %s 内发生 %d 次异常中断（总断开 %d 次）", winLabel, anomalyDrops, drops))
		}
	} else if idleRecycles > 0 {
		parts = append(parts, fmt.Sprintf("窗口 %s 内断开 %d 次，无异常中断（含 %d 次空闲回收）", winLabel, drops, idleRecycles))
	} else if drops > 0 {
		parts = append(parts, fmt.Sprintf("窗口 %s 内断开 %d 次，无异常中断", winLabel, drops))
	} else {
		parts = append(parts, fmt.Sprintf("窗口 %s 内稳定无断连", winLabel))
	}
	return strings.Join(parts, "；")
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
