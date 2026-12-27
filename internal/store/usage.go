package store

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"

	"starline/internal/config"
	"starline/internal/website"
)

// UsageProcess keeps paths, command lines and malformed labels out of reports.
// An empty result means the executable name wasn't observed reliably.
func UsageProcess(process string) string {
	return website.NormalizeProcess(process)
}

// AIClient identifies the application, never the destination of a request.
// Shared runtimes and fuzzy matches would attribute unrelated traffic.
func AIClient(process string) string {
	switch name := UsageProcess(process); name {
	case "codex.exe", "claude.exe", "chatgpt.exe", "antigravity.exe", "cursor.exe", "gemini.exe":
		return strings.TrimSuffix(name, ".exe")
	}
	return ""
}

type UsageCounts struct {
	ClosedCount           int64 `json:"closed_count"`
	UpBytes               int64 `json:"up_bytes"`
	DownBytes             int64 `json:"down_bytes"`
	AnomalyDropCount      int64 `json:"anomaly_drop_count"`
	IdleRecycleCount      int64 `json:"idle_recycle_count"`
	SuspectedTimeoutCount int64 `json:"suspected_timeout_count"`
}

type UsageRow struct {
	Key      string `json:"key"`
	Evidence string `json:"evidence"`
	UsageCounts
}

type UsageSummary struct {
	Earliest  string      `json:"earliest"`
	Total     UsageCounts `json:"total"`
	Rows      []UsageRow  `json:"rows"`
	Truncated bool        `json:"truncated"`
}

func (c *UsageCounts) add(cs *ConnSession, reason string) {
	c.ClosedCount++
	c.UpBytes += cs.UpBytes
	c.DownBytes += cs.DownBytes
	switch reason {
	case CloseReasonAnomalyDrop:
		c.AnomalyDropCount++
	case CloseReasonIdleRecycle:
		c.IdleRecycleCount++
	case CloseReasonSuspectedTimeout:
		c.SuspectedTimeoutCount++
	}
}

type usageLabel struct{ key, evidence string }

func usageBucket(by, value, host, head string, serviceHosts map[string]string) usageLabel {
	switch by {
	case "app":
		if name := UsageProcess(value); name != "" {
			return usageLabel{name, "process"}
		}
	case "service":
		if id := serviceHosts[serviceHostKey(host)]; id != "" {
			return usageLabel{id, "exact_host"}
		}
		if id := AIClient(value); id != "" {
			return usageLabel{id + ".exe", "ai_client"}
		}
	case "group":
		// Mihomo stores the exit first. A lone exit is not a policy group.
		if value != "" && len(value) <= 512 && strings.IndexFunc(value, unicode.IsControl) == -1 && !strings.Contains(value, "://") {
			return usageLabel{value, "outer_group"}
		}
		head = strings.ToUpper(strings.TrimSpace(head))
		if head != "" && IsDirectOrRejectHead(head) {
			return usageLabel{head, "terminal"}
		}
	}
	return usageLabel{"unknown", "unknown"}
}

// QueryUsage streams closed sessions in one snapshot. Totals cover the full
// window, including rows outside the top N. A session's lifetime bytes are
// attributed to its close time. An empty dimension requests only the totals.
func (s *Store) QueryUsage(ctx context.Context, since, until time.Time, cfg config.DetectionConfig, by string, limit int, serviceHosts map[string]string) (UsageSummary, error) {
	result := UsageSummary{Rows: []UsageRow{}}
	field := "''"
	switch by {
	case "":
	case "app", "service":
		field = "process"
	case "group":
		field = `CASE WHEN json_valid(chain_json) THEN
			CASE WHEN json_array_length(chain_json) > 1 THEN json_extract(chain_json,'$[#-1]') END
		END`
	default:
		return result, errors.New("invalid usage dimension")
	}
	if until.Before(since) || limit < 0 || (by != "" && limit == 0) {
		return result, errors.New("invalid usage bounds")
	}
	cfg = config.NormalizeDetection(cfg)
	buckets := make(map[usageLabel]*UsageCounts)
	query := `SELECT close_ts, host, chain_head, duration_ms, idle_before_close_ms,
		up_bytes, down_bytes, COALESCE(` + field + `, '')
		FROM conn_sessions WHERE close_ts BETWEEN ? AND ? AND is_transport = 0`
	err := s.withReadTx(ctx, func(q sqlQuerier) error {
		errTS, err := s.paddedErrTimestampsQ(ctx, q, since, until, cfg.CorrelationWindowS)
		if err != nil {
			return err
		}
		rows, err := q.QueryContext(ctx, query, FormatTime(since), FormatTime(until))
		if err != nil {
			return err
		}
		defer rows.Close()
		var cs ConnSession
		var closed, value string
		for rows.Next() {
			if err := rows.Scan(&closed, &cs.Host, &cs.ChainHead, &cs.DurationMS,
				&cs.IdleBeforeCloseMS, &cs.UpBytes, &cs.DownBytes, &value); err != nil {
				return err
			}
			if result.Earliest == "" || closed < result.Earliest {
				result.Earliest = closed
			}
			// The classifier only needs wall time to correlate client errors.
			if len(errTS) > 0 {
				cs.CloseTS, err = ParseTime(closed)
				if err != nil {
					return err
				}
			}
			reason := classifyNormalizedClose(cs, cfg, errTS).CloseReason
			result.Total.add(&cs, reason)
			if by == "" {
				continue
			}
			label := usageBucket(by, value, cs.Host, cs.ChainHead, serviceHosts)
			counts := buckets[label]
			if counts == nil {
				counts = new(UsageCounts)
				buckets[label] = counts
			}
			counts.add(&cs, reason)
		}
		return rows.Err()
	})
	if err != nil {
		return UsageSummary{}, err
	}
	for label, counts := range buckets {
		result.Rows = append(result.Rows, UsageRow{label.key, label.evidence, *counts})
	}
	slices.SortFunc(result.Rows, func(a, b UsageRow) int {
		return cmp.Or(cmp.Compare(b.UpBytes+b.DownBytes, a.UpBytes+a.DownBytes),
			cmp.Compare(a.Key, b.Key), cmp.Compare(a.Evidence, b.Evidence))
	})
	if len(result.Rows) > limit {
		result.Rows = result.Rows[:limit]
		result.Truncated = true
	}
	return result, nil
}
