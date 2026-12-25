package api

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"starline/internal/collector"
	"starline/internal/config"
	"starline/internal/mihomo"
	"starline/internal/redact"
)

const (
	delayHealthOKMaxMS   = 300
	delayHealthWarnMaxMS = 600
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
