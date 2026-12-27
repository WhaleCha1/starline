package store

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"starline/internal/config"
	"starline/internal/website"
)

type HostComparison struct {
	Host   string         `json:"host"`
	Before ServiceHistory `json:"before"`
	After  ServiceHistory `json:"after"`
}

func serviceHostKey(host string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
}

// CompareServiceGroups counts complete sessions in equal windows on either
// side of a service edit. Sessions have no profile ID, so demand evidence of
// the exact domain rule and the actual outer group on each side.
func (s *Store) CompareServiceGroups(ctx context.Context, a Assignment, window time.Duration, cfg config.DetectionConfig) ([]HostComparison, error) {
	if a.Kind != "service" || a.ChangedAt.IsZero() || window <= 0 || a.Group == a.PreviousGroup ||
		IsDirectOrRejectHead(a.Group) || IsDirectOrRejectHead(a.PreviousGroup) {
		return nil, nil
	}
	previous := make(map[string]bool, len(a.PreviousHosts))
	for _, h := range a.PreviousHosts {
		previous[serviceHostKey(h)] = true
	}
	var hosts []string
	var result []HostComparison
	for _, h := range a.Hosts {
		host := serviceHostKey(h)
		if previous[host] && website.ValidHost(host) {
			delete(previous, host)
			hosts = append(hosts, host)
			result = append(result, HostComparison{Host: host})
		}
	}
	if len(hosts) == 0 {
		return nil, nil
	}
	start, end := a.ChangedAt.Add(-window), a.ChangedAt.Add(window)
	filter, args := serviceSessionFilter(hosts, start, end)
	query := `SELECT host, rule_payload, chain_head, chain_json, open_ts, close_ts, duration_ms, idle_before_close_ms
FROM conn_sessions WHERE ` + filter + ` AND rule = 'DOMAIN' COLLATE NOCASE AND open_ts >= ? AND open_ts <= close_ts`
	args = append(args, FormatTime(start))
	cfg = config.NormalizeDetection(cfg)
	err := s.withReadTx(ctx, func(q sqlQuerier) error {
		errTS, err := s.paddedErrTimestampsQ(ctx, q, start, end, cfg.CorrelationWindowS)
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
			var chain []byte
			var opened, closed string
			if err := rows.Scan(&cs.Host, &cs.RulePayload, &cs.ChainHead, &chain, &opened, &closed, &cs.DurationMS, &cs.IdleBeforeCloseMS); err != nil {
				return err
			}
			host := serviceHostKey(cs.Host)
			i := slices.Index(hosts, host)
			if i < 0 || serviceHostKey(cs.RulePayload) != host || cs.DurationMS < 0 || cs.IdleBeforeCloseMS < 0 {
				continue
			}
			open, openErr := ParseTime(opened)
			closeTime, closeErr := ParseTime(closed)
			if openErr != nil || closeErr != nil || open.Before(start) || closeTime.After(end) || open.After(closeTime) {
				continue
			}
			cs.CloseTS = closeTime
			group, counts := a.PreviousGroup, &result[i].Before
			if open.After(a.ChangedAt) {
				group, counts = a.Group, &result[i].After
			} else if !closeTime.Before(a.ChangedAt) {
				continue // Crosses or touches the swap, so attribution is ambiguous.
			}
			if json.Unmarshal(chain, &cs.Chain) != nil || len(cs.Chain) < 2 || cs.Chain[0] != cs.ChainHead ||
				cs.Chain[len(cs.Chain)-1] != group || slices.ContainsFunc(cs.Chain, IsDirectOrRejectHead) {
				continue
			}
			counts.addClose(classifyNormalizedClose(cs, cfg, errTS))
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
