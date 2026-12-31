package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"starline/internal/assignment"
	"starline/internal/store"
)

type UsageResponse struct {
	Window string `json:"window"`
	By     string `json:"by"`
	Scope  string `json:"scope"`
	Since  string `json:"since"`
	Until  string `json:"until"`
	store.UsageSummary
}

// usageOnlyServiceHosts extends service-level traffic attribution with exact,
// non-shared API hosts without widening assignment.Catalog routing scopes.
var usageOnlyServiceHosts = map[string]string{
	"aicode.googleapis.com":           "antigravity",
	"daily-cloudcode-pa.googleapis.com": "antigravity",
	"cloudcode-pa.googleapis.com":     "antigravity",
	"jetski-webchannel.googleapis.com": "antigravity",
	"antigravity.google":              "antigravity",
	"antigravity.google.com":          "antigravity",
}

func usageServiceHostMap() map[string]string {
	hosts := make(map[string]string, len(usageOnlyServiceHosts)+8)
	for host, id := range usageOnlyServiceHosts {
		hosts[host] = id
	}
	for _, svc := range assignment.Catalog {
		for _, host := range svc.Hosts {
			hosts[host] = svc.ID
		}
	}
	return hosts
}

func (s *Server) handleUsage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	window, duration, err := parseWindowStrict(q.Get("window"), "24h", 24*time.Hour)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid usage window")
		return
	}
	by := q.Get("by")
	switch by {
	case "":
		by = "app"
	case "app", "group", "service":
	default:
		writeError(w, http.StatusBadRequest, "by must be app, service or group")
		return
	}
	limit := 20
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 100 {
			writeError(w, http.StatusBadRequest, "limit must be between 1 and 100")
			return
		}
	}
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "store not configured")
		return
	}
	var hosts map[string]string
	if by == "service" {
		hosts = usageServiceHostMap()
	}
	ctx := r.Context()
	until := time.Now().UTC()
	since := until.Add(-duration)
	summary, err := s.store.QueryUsage(ctx, since, until, s.effectiveDetection(ctx).Effective, by, limit, hosts)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot read usage history")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, UsageResponse{
		Window: window, By: by, Scope: "closed_sessions",
		Since: store.FormatTime(since), Until: store.FormatTime(until),
		UsageSummary: summary,
	})
}
