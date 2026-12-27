package api

import (
	"cmp"
	"net/http"
	"slices"
	"strings"
	"time"

	"starline/internal/collector"
	"starline/internal/logging"
	"starline/internal/store"
)

type warningPattern struct {
	Category string    `json:"category"`
	Source   string    `json:"source"`
	Process  string    `json:"process,omitempty"`
	Count    int       `json:"count"`
	LastSeen time.Time `json:"last_seen"`
}

// Only count live paths with an identifiable outer group and proxy exit.
// Matching exit labels cannot establish a shared IP or a shared bottleneck.
type livePathCounts struct {
	Groups      int `json:"groups"`
	Exits       int `json:"exits"`
	SharedExits int `json:"shared_exits"`
}

func countLivePaths(active []collector.ActiveConnection) *livePathCounts {
	groups := map[string]bool{}
	exits := map[string]map[string]bool{}
	for _, c := range active {
		if c.IsTransport || len(c.Chain) < 2 {
			continue
		}
		exit, group := c.Chain[0], c.Chain[len(c.Chain)-1]
		if group == "" || group == exit || store.IsDirectOrRejectHead(exit) || strings.EqualFold(exit, "COMPATIBLE") {
			continue
		}
		groups[group] = true
		if exits[exit] == nil {
			exits[exit] = map[string]bool{}
		}
		exits[exit][group] = true
	}
	out := &livePathCounts{Groups: len(groups), Exits: len(exits)}
	for _, g := range exits {
		if len(g) > 1 {
			out.SharedExits++
		}
	}
	return out
}

type networkDiagnosis struct {
	LivePaths *livePathCounts `json:"live_paths,omitempty"`
	Window    string          `json:"window"`
	Since     time.Time       `json:"since"`
	Until     time.Time       `json:"until"`
	Earliest  string          `json:"earliest"`
	store.UsageCounts
	WarningCount      int              `json:"warning_count"`
	ErrorCount        int              `json:"error_count"`
	LogsTruncated     bool             `json:"logs_truncated"`
	LogEarliest       *time.Time       `json:"log_earliest"`
	LogDroppedCount   uint64           `json:"log_dropped_count"`
	Patterns          []warningPattern `json:"patterns"`
	PatternsScope     string           `json:"patterns_scope"`
	PatternsTruncated bool             `json:"patterns_truncated"`
	Connected         *bool            `json:"connected,omitempty"`
	SystemProxy       string           `json:"system_proxy,omitempty"`
	ActiveCount       *int             `json:"active_count,omitempty"`
	TUNEnabled        *bool            `json:"tun_enabled,omitempty"`
}

// Only fixed labels leave this endpoint. A message may contain URLs, hosts,
// paths, tokens and upstream names even after regular log redaction.
func warningCategory(message string) string {
	m := strings.ToLower(message)
	switch {
	case strings.Contains(m, "dns resolve"), strings.Contains(m, "no such host"), strings.Contains(m, "failed to resolve"), strings.Contains(m, "dns lookup"):
		return "dns"
	case strings.Contains(m, "certificate"), strings.Contains(m, "tls handshake"):
		return "tls"
	case strings.Contains(m, "timeout"), strings.Contains(m, "deadline exceeded"), strings.Contains(m, "timed out"):
		if strings.Contains(m, "dial direct ") {
			return "direct_timeout"
		}
		if strings.Contains(m, "dial ") {
			return "dial_timeout"
		}
		return "timeout"
	case strings.Contains(m, "connection refused"), strings.Contains(m, "actively refused"):
		return "refused"
	case strings.Contains(m, "connection reset"), strings.Contains(m, "forcibly closed"):
		return "reset"
	case strings.Contains(m, "unreachable"), strings.Contains(m, "no route to host"):
		return "unreachable"
	default:
		return "other"
	}
}

func warningSource(source string) string {
	switch source {
	case "mihomo", "collector", "system", "probe", "audit", "service", "kernel", "scheduler", "profile", "updater", "api", "assets", "network", "sysproxy":
		return source
	}
	return "other"
}

func (s *Server) handleNetworkDiagnosis(w http.ResponseWriter, r *http.Request) {
	window, span, err := parseWindowStrict(r.URL.Query().Get("window"), "24h", 24*time.Hour)
	if err != nil {
		writeError(w, 400, "invalid window")
		return
	}
	if s.store == nil {
		writeError(w, 503, "store not configured")
		return
	}
	ctx := r.Context()
	now := time.Now().UTC()
	since := now.Add(-span)
	u, err := s.store.QueryUsage(ctx, since, now, s.effectiveDetection(ctx).Effective, "", 0, nil)
	if err != nil {
		writeError(w, 500, "cannot summarize sessions")
		return
	}
	out := networkDiagnosis{Window: window, Since: since, Until: now, Earliest: u.Earliest, UsageCounts: u.Total, PatternsScope: "retained_warnings", Patterns: []warningPattern{}}
	var active []collector.ActiveConnection
	if r.URL.Path == "/api/diagnostics/network" {
		connected, tun := s.isMihomoConnected(ctx), s.kernelTUNEnabled()
		out.Connected, out.TUNEnabled, out.SystemProxy = &connected, &tun, s.proxyOwnership()
		if s.tracker != nil {
			active = s.tracker.Active(now)
			out.LivePaths = countLivePaths(active)
			n := len(active)
			out.ActiveCount = &n
		}
	}
	type key struct{ category, source, id string }
	counts := map[key]warningPattern{}
	ids := map[string]bool{}
	// Cap ID cardinality independently of the number of log entries.
	summary := s.logs.VisitWarnings(ctx, since, now, func(ts time.Time, e logging.Entry) {
		if e.Level == "error" {
			out.ErrorCount++
		} else {
			out.WarningCount++
		}
		id := e.ConnID
		if id != "" && !ids[id] {
			if len(ids) < 256 && len(id) <= 128 {
				ids[id] = true
			} else {
				id = ""
				out.PatternsTruncated = true
			}
		}
		k := key{warningCategory(e.Message), warningSource(e.Source), id}
		p := counts[k]
		p.Count++
		if ts.After(p.LastSeen) {
			p.LastSeen = ts
		}
		counts[k] = p
	})
	out.LogEarliest, out.LogsTruncated, out.LogDroppedCount = summary.Earliest, summary.Truncated, summary.DroppedCount
	keys := make([]string, 0, len(ids))
	for id := range ids {
		keys = append(keys, id)
	}
	processes, err := s.store.WarningProcesses(ctx, keys, since, now)
	if err != nil {
		writeError(w, 500, "cannot correlate warnings")
		return
	}
	if len(ids) > 0 && s.tracker != nil {
		if active == nil {
			active = s.tracker.Active(now)
		}
		for _, c := range active {
			if ids[c.ID] {
				if _, old := processes[c.ID]; old {
					processes[c.ID] = ""
				} else {
					processes[c.ID] = store.UsageProcess(c.Process)
				}
			}
		}
	}
	merged := map[key]warningPattern{}
	for k, p := range counts {
		k.id = processes[k.id]
		prev := merged[k]
		p.Count += prev.Count
		if prev.LastSeen.After(p.LastSeen) {
			p.LastSeen = prev.LastSeen
		}
		p.Category, p.Source, p.Process = k.category, k.source, k.id
		merged[k] = p
	}
	for _, p := range merged {
		out.Patterns = append(out.Patterns, p)
	}
	slices.SortFunc(out.Patterns, func(a, b warningPattern) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), b.LastSeen.Compare(a.LastSeen), cmp.Compare(a.Source, b.Source), cmp.Compare(a.Category, b.Category), cmp.Compare(a.Process, b.Process))
	})
	if len(out.Patterns) > 20 {
		out.PatternsTruncated = true
		out.Patterns = out.Patterns[:20]
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, out)
}
