package store

import (
	"context"
	"strings"
	"time"

	"starline/internal/config"
)

type ServiceHistory struct {
	Suspected int64 `json:"suspected"`
	Total     int64 `json:"total"`
	Anomaly   int64 `json:"anomaly"`
	Idle      int64 `json:"idle"`
}

func (h *ServiceHistory) addClose(cls CloseClassification) {
	h.Total++
	switch cls.CloseReason {
	case CloseReasonAnomalyDrop:
		h.Anomaly++
	case CloseReasonSuspectedTimeout:
		h.Suspected++
	case CloseReasonIdleRecycle:
		h.Idle++
	}
}

// Use the close timestamp index and match only whole DNS names, with or
// without a single terminal dot. Never use the free-text host/IP search here.
func serviceSessionFilter(hosts []string, since, end time.Time) (string, []any) {
	args := []any{FormatTime(since), FormatTime(end)}
	var pairs []string
	for _, host := range hosts {
		host = strings.TrimSuffix(strings.TrimSpace(host), ".")
		if host != "" {
			pairs = append(pairs, "?,?")
			args = append(args, host, host+".")
		}
	}
	if len(pairs) == 0 {
		return "", nil
	}
	return "close_ts BETWEEN ? AND ? AND host COLLATE NOCASE IN (" + strings.Join(pairs, ",") + ")", args
}

// ServiceHistory counts closed sessions across all routes. Match only exact
// service entry points, unlike the free-text host/IP search in SessionFilter.
func (s *Store) ServiceHistory(ctx context.Context, hosts []string, since time.Time, cfg config.DetectionConfig) (ServiceHistory, error) {
	var history ServiceHistory
	end := time.Now()
	filter, args := serviceSessionFilter(hosts, since, end)
	if filter == "" {
		return history, nil
	}

	// Stream just the fields used by the classifier in one pass, without a
	// page limit or decoding stored chains and process details.
	cfg = config.NormalizeDetection(cfg)
	query := `SELECT host, chain_head, close_ts, duration_ms, idle_before_close_ms
FROM conn_sessions WHERE ` + filter
	err := s.withReadTx(ctx, func(q sqlQuerier) error {
		errTS, err := s.paddedErrTimestampsQ(ctx, q, since, end, cfg.CorrelationWindowS)
		if err != nil {
			return err
		}
		rows, err := q.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var cs ConnSession
			var closeTS string
			if err := rows.Scan(&cs.Host, &cs.ChainHead, &closeTS, &cs.DurationMS, &cs.IdleBeforeCloseMS); err != nil {
				return err
			}
			cs.CloseTS, err = ParseTime(closeTS)
			if err != nil {
				return err
			}
			history.addClose(classifyNormalizedClose(cs, cfg, errTS))
		}
		return rows.Err()
	})
	if err != nil {
		return ServiceHistory{}, err
	}
	return history, nil
}
