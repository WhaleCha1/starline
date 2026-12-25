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
	delayTimeoutCutoffMS = 3500
	minMedianDiffSamples = 3
	liveTargetsCacheTTL  = 15 * time.Second
)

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

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
