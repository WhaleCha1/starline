package api

import (
	"context"
	"math"
	"slices"
	"time"

	"starline/internal/assignment"
	"starline/internal/config"
	"starline/internal/store"
)

const comparisonMinimum = 20

type serviceComparison struct {
	ChangedAt      time.Time   `json:"changed_at"`
	PreviousGroup  string      `json:"previous_group"`
	WindowSeconds  int64       `json:"window_seconds"`
	MinimumSamples int         `json:"minimum_samples"`
	Hosts          []hostTrend `json:"hosts"`
}

type hostTrend struct {
	store.HostComparison
	Trend string `json:"trend"`
}

// Use the first day after the change and the same duration before it.
// Keep the reference point fixed so the comparison never drifts to a later day.
func comparisonWindow(a store.Assignment, now time.Time) time.Duration {
	elapsed := now.Sub(a.ChangedAt)
	if a.Kind != "service" || store.IsDirectOrRejectHead(a.Group) || store.IsDirectOrRejectHead(a.PreviousGroup) || a.Group == a.PreviousGroup || elapsed < time.Second || elapsed > 7*24*time.Hour {
		return 0
	}
	for _, host := range a.Hosts {
		if slices.Contains(a.PreviousHosts, host) {
			return min(elapsed.Truncate(time.Second), 24*time.Hour)
		}
	}
	return 0
}

// Wilson score bounds serve as a conservative display filter. Sessions can
// cluster in time, so this is not a test of causality or of node quality.
func anomalyBounds(h store.ServiceHistory) (float64, float64) {
	const z = 1.96
	n := float64(h.Total)
	p := float64(h.Anomaly) / n
	center := (p + z*z/(2*n)) / (1 + z*z/n)
	margin := z * math.Sqrt(p*(1-p)/n+z*z/(4*n*n)) / (1 + z*z/n)
	return center - margin, center + margin
}

func anomalyTrend(before, after store.ServiceHistory) string {
	if min(before.Total, after.Total) < comparisonMinimum {
		return "insufficient"
	}
	low, high := anomalyBounds(before)
	nextLow, nextHigh := anomalyBounds(after)
	switch {
	case nextHigh < low:
		return "lower"
	case nextLow > high:
		return "higher"
	default:
		return "unclear"
	}
}

func (s *Server) compareService(ctx context.Context, a store.Assignment, now time.Time, cfg config.DetectionConfig) *serviceComparison {
	window := comparisonWindow(a, now)
	if window == 0 {
		return nil
	}
	rows, err := s.store.CompareServiceGroups(ctx, a, window, cfg)
	if err != nil || len(rows) == 0 {
		return nil
	}
	c := &serviceComparison{ChangedAt: a.ChangedAt, PreviousGroup: a.PreviousGroup, WindowSeconds: int64(window / time.Second), MinimumSamples: comparisonMinimum}
	for _, row := range rows {
		c.Hosts = append(c.Hosts, hostTrend{row, anomalyTrend(row.Before, row.After)})
	}
	return c
}

// Doctor lists only catalog IDs. Expensive session scans stay on demand.
func (s *Server) recentServiceChanges(ctx context.Context, id string, now time.Time) []string {
	rules, err := s.store.Assignments(ctx, id)
	if err != nil {
		return nil
	}
	ids := []string{}
	for _, a := range rules {
		if comparisonWindow(a, now) > 0 && len(assignment.ServiceHosts(a.Target)) > 0 {
			ids = append(ids, a.Target)
		}
	}
	return ids
}
