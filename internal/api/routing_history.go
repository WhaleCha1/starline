package api

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"

	"starline/internal/config"
	"starline/internal/mihomo"
	"starline/internal/store"
)

// Only the live dashboard opts in. A single entry per server limits retention
// when switching groups. Keep live connection, proxy, and delay state outside it.
const routingHistoryTTL = 15 * time.Second

type routingHistoryCache struct {
	entry   atomic.Pointer[routingHistoryEntry]
	flights singleflight.Group
}

type routingHistoryEntry struct {
	key   string
	value routingHistory
}

type routingHistory struct {
	start, end time.Time
	group      store.GroupDetectionReport
	hasGroup   bool
	fallback   map[string]store.ReliabilityAgg
	drops      []store.ClassifiedSession
}

type routingTarget struct {
	Name string
	Leaf string
}

func routingTargets(proxies map[string]mihomo.ProxyInfo, group string) []routingTarget {
	names := proxies[group].All
	targets := make([]routingTarget, len(names))
	for i, name := range names {
		targets[i].Name = name
		if mihomo.IsGroupType(proxies[name].Type) {
			if chain := mihomo.ResolveChain(proxies, name); len(chain) > 0 {
				targets[i].Leaf = chain[len(chain)-1]
			}
		}
	}
	return targets
}

func (t routingTarget) lookup(stats map[string]store.ReliabilityAgg) (store.ReliabilityAgg, bool) {
	a, ok := stats[t.Name]
	if !ok && t.Leaf != "" {
		a, ok = stats[t.Leaf]
	}
	return a, ok
}

func (s *Server) loadRoutingHistory(ctx context.Context, start, end time.Time, group, host, active string, targets []routingTarget, det config.DetectionConfig) (routingHistory, bool) {
	h := routingHistory{start: start, end: end}
	if s.store == nil {
		return h, false
	}
	report, groupErr := s.store.QueryGroupStatsWithDetection(ctx, group, start, end, host, det)
	if groupErr == nil {
		h.group, h.hasGroup = report, true
	}

	var missing []string
	for _, target := range targets {
		if target.Name == active {
			continue
		}
		if _, ok := target.lookup(h.group.CandidateStats); ok {
			continue
		}
		missing = append(missing, target.Name)
		if target.Leaf != "" && target.Leaf != target.Name {
			missing = append(missing, target.Leaf)
		}
	}
	aggs, fallbackErr := s.store.QueryRoutingFallback(ctx, start, end, missing, det)
	h.fallback = make(map[string]store.ReliabilityAgg, len(aggs))
	for _, agg := range aggs {
		h.fallback[agg.Name] = agg
	}
	drops, dropsErr := s.store.QueryGroupClosedSessionsWithDetection(ctx, group, start, end, host, 120, det)
	h.drops = drops
	return h, groupErr == nil && fallbackErr == nil && dropsErr == nil
}

func (s *Server) queryRoutingHistory(ctx context.Context, start, end time.Time, group, host, active string, targets []routingTarget, det config.DetectionConfig, reuse bool) routingHistory {
	load := func(ctx context.Context) (routingHistory, bool) {
		return s.loadRoutingHistory(ctx, start, end, group, host, active, targets, det)
	}
	if !reuse || s.store == nil {
		h, _ := load(ctx)
		return h
	}
	// A changed active node, resolved leaf, or detection setting cannot reuse
	// the previous fallback selection. A connection only scopes history by host.
	key, err := json.Marshal([]any{group, host, active, end.Sub(start), targets, det})
	if err != nil || len(key) > 256<<10 {
		h, _ := load(ctx)
		return h
	}
	return s.routingHistory.get(ctx, string(key), end, load)
}

func (c *routingHistoryCache) get(ctx context.Context, key string, now time.Time, load func(context.Context) (routingHistory, bool)) routingHistory {
	cached := func() *routingHistoryEntry {
		e := c.entry.Load()
		if e != nil && e.key == key && now.Sub(e.value.end) >= 0 && now.Sub(e.value.end) < routingHistoryTTL {
			return e
		}
		return nil
	}
	if e := cached(); e != nil {
		return e.value
	}
	result := c.flights.DoChan(key, func() (any, error) {
		if e := cached(); e != nil {
			return e.value, nil
		}
		// One disconnected browser must not cancel other waiters' shared read.
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), routingHistoryTTL)
		defer cancel()
		h, ok := load(readCtx)
		if ok && len(h.group.Domains) <= 4096 && len(h.group.CandidateStats) <= 4096 {
			c.entry.Store(&routingHistoryEntry{key: key, value: h})
		}
		return h, nil
	})
	select {
	case <-ctx.Done():
		return routingHistory{}
	case r := <-result:
		return r.Val.(routingHistory)
	}
}
