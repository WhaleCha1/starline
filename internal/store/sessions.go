package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"
)

type ConnSession struct {
	ID                int64
	ConnID            string
	Host              string
	DstIP             string
	DstPort           string
	Network           string
	Process           string
	Rule              string
	RulePayload       string
	Chain             []string
	ChainHead         string
	OpenTS            time.Time
	CloseTS           time.Time
	DurationMS        int64
	LastActiveTS      time.Time
	IdleBeforeCloseMS int64
	UpBytes           int64
	DownBytes         int64
	CliffBucket       string
	IsAIHost          bool
	IsTransport       bool
}

type HistogramBin struct {
	Label                 string
	MinS                  int
	MaxS                  *int
	Count                 int64
	CliffDanger           bool
	BandKind              string
	AnomalyCount          int64
	RecycleCount          int64
	SuspectedTimeoutCount int64
}

func (s *Store) InsertConnSessions(ctx context.Context, sessions []ConnSession) error {
	if len(sessions) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO conn_sessions (
	conn_id, host, dst_ip, dst_port, network, process, rule, rule_payload,
	chain_json, chain_head, open_ts, close_ts, duration_ms, last_active_ts,
	idle_before_close_ms, up_bytes, down_bytes, cliff_bucket, is_ai_host, is_transport
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, cs := range sessions {
		chainBytes, _ := json.Marshal(nonNilSlice(cs.Chain))
		chainHead := cs.ChainHead
		if chainHead == "" && len(cs.Chain) > 0 {
			chainHead = cs.Chain[0]
		}
		aiFlag := 0
		if !cs.IsTransport && (cs.IsAIHost || IsAIHost(cs.Host, cs.Chain)) {
			aiFlag = 1
		}
		if _, err := stmt.ExecContext(
			ctx,
			cs.ConnID, cs.Host, cs.DstIP, cs.DstPort, cs.Network, cs.Process, cs.Rule, cs.RulePayload,
			string(chainBytes), chainHead,
			FormatTime(cs.OpenTS), FormatTime(cs.CloseTS), cs.DurationMS,
			FormatTime(cs.LastActiveTS), cs.IdleBeforeCloseMS,
			cs.UpBytes, cs.DownBytes, cs.CliffBucket, aiFlag, cs.IsTransport,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type OverviewStats struct {
	ClosedCount           int64
	CliffDropCount        int64
	AnomalyDropCount      int64
	IdleRecycleCount      int64
	SuspectedTimeoutCount int64
	AgyRetryCount         int64
	LongestAIDurationMS   int64
}

func (s *Store) QueryOverview(ctx context.Context, since time.Time) (OverviewStats, error) {
	sinceStr := FormatTime(since)
	var st OverviewStats
	err := s.withReadTx(ctx, func(q sqlQuerier) error {
		query := fmt.Sprintf(`
SELECT
	COUNT(*),
	COALESCE(SUM(CASE WHEN %s THEN 1 ELSE 0 END), 0),
	COALESCE(MAX(CASE WHEN is_ai_host = 1 THEN duration_ms ELSE 0 END), 0)
FROM conn_sessions
WHERE close_ts >= ?`, sqlTrueCliffCond(""))
		if err := q.QueryRowContext(ctx, query, sinceStr).Scan(&st.ClosedCount, &st.CliffDropCount, &st.LongestAIDurationMS); err != nil {
			return err
		}
		return q.QueryRowContext(ctx, `
SELECT COUNT(*) FROM agy_events WHERE ts >= ?`, sinceStr).Scan(&st.AgyRetryCount)
	})
	return st, err
}

// QueryTrafficSince returns cumulative non-transport upload and download bytes for sessions closed at or after since.
func (s *Store) QueryTrafficSince(ctx context.Context, since time.Time) (upBytes, downBytes int64, err error) {
	err = s.reader().QueryRowContext(ctx, `
SELECT COALESCE(SUM(up_bytes), 0), COALESCE(SUM(down_bytes), 0)
FROM conn_sessions
WHERE close_ts >= ? AND is_transport = 0`, FormatTime(since)).Scan(&upBytes, &downBytes)
	return upBytes, downBytes, err
}

// HasAnySessions reports whether conn_sessions contains at least one row.
func (s *Store) HasAnySessions(ctx context.Context) (bool, error) {
	var exists int
	err := s.reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conn_sessions LIMIT 1)`).Scan(&exists)
	return exists != 0, err
}

type SessionFilter struct {
	Since     time.Time
	Host      string
	Chain     string
	Scope     string // "all" (default) | "proxy" | "direct"
	CliffOnly bool
	Limit     int
}

func buildSessionWhere(f SessionFilter) ([]string, []any) {
	clauses := []string{"close_ts >= ?"}
	args := []any{FormatTime(f.Since)}
	if host := strings.TrimSpace(f.Host); host != "" {
		like := "%" + strings.ToLower(host) + "%"
		clauses = append(clauses, "(LOWER(host) LIKE ? OR LOWER(dst_ip) LIKE ?)")
		args = append(args, like, like)
	}
	if chain := strings.TrimSpace(f.Chain); chain != "" {
		like := "%" + strings.ToLower(chain) + "%"
		clauses = append(clauses, "LOWER(chain_json) LIKE ?")
		args = append(args, like)
	}
	clauses = appendScopeClause(clauses, f.Scope)
	if f.CliffOnly {
		clauses = append(clauses, sqlTrueCliffCond(""))
	}
	return clauses, args
}

func (s *Store) QuerySessionsCount(ctx context.Context, f SessionFilter) (int64, error) {
	return s.querySessionsCountQ(ctx, s.reader(), f)
}

func (s *Store) querySessionsCountQ(ctx context.Context, q sqlQuerier, f SessionFilter) (int64, error) {
	clauses, args := buildSessionWhere(f)
	query := fmt.Sprintf(`SELECT COUNT(*) FROM conn_sessions WHERE %s`, strings.Join(clauses, " AND "))
	var total int64
	if err := q.QueryRowContext(ctx, query, args...).Scan(&total); err != nil {
		return 0, err
	}
	return total, nil
}

func (s *Store) QuerySessions(ctx context.Context, f SessionFilter) ([]ConnSession, error) {
	return s.querySessionsQ(ctx, s.reader(), f)
}

func (s *Store) querySessionsQ(ctx context.Context, q sqlQuerier, f SessionFilter) ([]ConnSession, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	clauses, args := buildSessionWhere(f)
	args = append(args, limit)

	query := fmt.Sprintf(`
SELECT id, conn_id, host, dst_ip, dst_port, network, process, rule, rule_payload,
       chain_json, chain_head, open_ts, close_ts, duration_ms, last_active_ts,
       idle_before_close_ms, up_bytes, down_bytes, cliff_bucket, is_ai_host, is_transport
FROM conn_sessions
WHERE %s
ORDER BY close_ts DESC, id DESC
LIMIT ?`, strings.Join(clauses, " AND "))

	return s.scanConnSessionsQ(ctx, q, query, args...)
}

func (s *Store) scanConnSessions(ctx context.Context, query string, args ...any) ([]ConnSession, error) {
	return s.scanConnSessionsQ(ctx, s.reader(), query, args...)
}

func (s *Store) scanConnSessionsQ(ctx context.Context, q sqlQuerier, query string, args ...any) ([]ConnSession, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]ConnSession, 0)
	for rows.Next() {
		var cs ConnSession
		var chainJSON, openStr, closeStr, lastActiveStr string
		var aiInt int
		if err := rows.Scan(
			&cs.ID, &cs.ConnID, &cs.Host, &cs.DstIP, &cs.DstPort, &cs.Network,
			&cs.Process, &cs.Rule, &cs.RulePayload, &chainJSON, &cs.ChainHead,
			&openStr, &closeStr, &cs.DurationMS, &lastActiveStr,
			&cs.IdleBeforeCloseMS, &cs.UpBytes, &cs.DownBytes, &cs.CliffBucket, &aiInt, &cs.IsTransport,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(chainJSON), &cs.Chain)
		if cs.Chain == nil {
			cs.Chain = []string{}
		}
		cs.OpenTS, _ = ParseTime(openStr)
		cs.CloseTS, _ = ParseTime(closeStr)
		cs.LastActiveTS, _ = ParseTime(lastActiveStr)
		cs.IsAIHost = aiInt != 0
		// Always compute true idle-cliff classification on read without mutating historical rows.
		cs.CliffBucket = ClassifyTrueCliffBucket(cs.DurationMS, cs.IdleBeforeCloseMS, cs.ChainHead, cs.Chain)
		out = append(out, cs)
	}
	return out, rows.Err()
}

func (s *Store) QueryHistogram(ctx context.Context, since time.Time, host string) ([]HistogramBin, error) {
	return s.QueryHistogramWithScope(ctx, since, host, "all")
}

func (s *Store) QueryHistogramWithScope(ctx context.Context, since time.Time, host, scope string) ([]HistogramBin, error) {
	return s.queryHistogramWithScopeQ(ctx, s.reader(), since, host, scope)
}

func (s *Store) queryHistogramWithScopeQ(ctx context.Context, q sqlQuerier, since time.Time, host, scope string) ([]HistogramBin, error) {
	bins := []HistogramBin{
		{Label: "0-30s", MinS: 0, MaxS: intPtr(30), CliffDanger: false},
		{Label: "30-55s", MinS: 30, MaxS: intPtr(55), CliffDanger: false},
		{Label: "55-65s", MinS: 55, MaxS: intPtr(65), CliffDanger: true},
		{Label: "65-85s", MinS: 65, MaxS: intPtr(85), CliffDanger: false},
		{Label: "85-95s", MinS: 85, MaxS: intPtr(95), CliffDanger: true},
		{Label: "95-115s", MinS: 95, MaxS: intPtr(115), CliffDanger: false},
		{Label: "115-125s", MinS: 115, MaxS: intPtr(125), CliffDanger: true},
		{Label: "125-185s", MinS: 125, MaxS: intPtr(185), CliffDanger: false},
		{Label: "185s+", MinS: 185, MaxS: nil, CliffDanger: false},
	}

	clauses := []string{"close_ts >= ?"}
	args := []any{FormatTime(since)}
	if h := strings.TrimSpace(host); h != "" {
		like := "%" + strings.ToLower(h) + "%"
		clauses = append(clauses, "LOWER(host) LIKE ?")
		args = append(args, like)
	}
	clauses = appendScopeClause(clauses, scope)
	query := fmt.Sprintf(`
SELECT
	SUM(CASE WHEN duration_ms < 30000 THEN 1 ELSE 0 END),
	SUM(CASE WHEN duration_ms >= 30000 AND duration_ms < 55000 THEN 1 ELSE 0 END),
	SUM(CASE WHEN duration_ms >= 55000 AND duration_ms < 65000 THEN 1 ELSE 0 END),
	SUM(CASE WHEN duration_ms >= 65000 AND duration_ms < 85000 THEN 1 ELSE 0 END),
	SUM(CASE WHEN duration_ms >= 85000 AND duration_ms < 95000 THEN 1 ELSE 0 END),
	SUM(CASE WHEN duration_ms >= 95000 AND duration_ms < 115000 THEN 1 ELSE 0 END),
	SUM(CASE WHEN duration_ms >= 115000 AND duration_ms < 125000 THEN 1 ELSE 0 END),
	SUM(CASE WHEN duration_ms >= 125000 AND duration_ms < 185000 THEN 1 ELSE 0 END),
	SUM(CASE WHEN duration_ms >= 185000 THEN 1 ELSE 0 END)
FROM conn_sessions
WHERE %s`, strings.Join(clauses, " AND "))

	var c [9]sql.NullInt64
	if err := q.QueryRowContext(ctx, query, args...).Scan(
		&c[0], &c[1], &c[2], &c[3], &c[4], &c[5], &c[6], &c[7], &c[8],
	); err != nil {
		return nil, err
	}
	for i := range bins {
		if c[i].Valid {
			bins[i].Count = c[i].Int64
		}
	}
	return bins, nil
}

func (s *Store) QueryTimelineDrops(ctx context.Context, since time.Time, host string, limit int) ([]ConnSession, error) {
	return s.QueryTimelineDropsWithScope(ctx, since, host, "all", limit)
}

func (s *Store) QueryTimelineDropsWithScope(ctx context.Context, since time.Time, host, scope string, limit int) ([]ConnSession, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	trueCliff := sqlTrueCliffCond("")
	clauses := []string{"close_ts >= ?"}
	args := []any{FormatTime(since)}
	clauses = appendScopeClause(clauses, scope)
	if h := strings.TrimSpace(host); h != "" {
		like := "%" + strings.ToLower(h) + "%"
		clauses = append(clauses, "LOWER(host) LIKE ? AND ("+trueCliff+" OR duration_ms >= 5000)")
		args = append(args, like)
	} else {
		clauses = append(clauses, "("+trueCliff+" OR (is_ai_host = 1 AND duration_ms >= 30000))")
	}
	args = append(args, limit)
	query := fmt.Sprintf(`
SELECT id, conn_id, host, dst_ip, dst_port, network, process, rule, rule_payload,
       chain_json, chain_head, open_ts, close_ts, duration_ms, last_active_ts,
       idle_before_close_ms, up_bytes, down_bytes, cliff_bucket, is_ai_host, is_transport
FROM conn_sessions
WHERE %s
ORDER BY close_ts DESC, id DESC
LIMIT ?`, strings.Join(clauses, " AND "))

	return s.scanConnSessions(ctx, query, args...)
}

type GroupWindowStats struct {
	ClosedCount int64
	CliffCount  int64
}

type GroupDomainStat struct {
	Host            string
	ClosedCount     int64
	CliffDrops      int64
	LastRule        string
	LastRulePayload string
}

type GroupMinuteDrops struct {
	MinuteTS   time.Time
	DropCount  int64
	CliffCount int64
}

func buildGroupWindowWhere(groupName string, start, end time.Time, hostExact string) ([]string, []any) {
	clauses := []string{"close_ts >= ?"}
	args := []any{FormatTime(start)}
	if !end.IsZero() {
		clauses = append(clauses, "close_ts <= ?")
		args = append(args, FormatTime(end))
	}
	if g := strings.TrimSpace(groupName); g != "" {
		clauses = append(clauses, "json_valid(chain_json) AND EXISTS (SELECT 1 FROM json_each(chain_json) WHERE value = ?)")
		args = append(args, g)
	}
	if hostExact != "" {
		clauses = append(clauses, "host = ?")
		args = append(args, hostExact)
	}
	return clauses, args
}

// QueryGroupWindowStats returns exact SQL COUNT(*) totals for a group (or host) over [start, end]
// with zero row truncation and true idle-cliff classification.
func (s *Store) QueryGroupWindowStats(ctx context.Context, groupName string, start, end time.Time, hostExact string) (GroupWindowStats, error) {
	clauses, args := buildGroupWindowWhere(groupName, start, end, hostExact)
	query := fmt.Sprintf(`
SELECT
	COUNT(*),
	COALESCE(SUM(CASE WHEN %s THEN 1 ELSE 0 END), 0)
FROM conn_sessions
WHERE %s`, sqlTrueCliffCond(""), strings.Join(clauses, " AND "))

	var st GroupWindowStats
	if err := s.reader().QueryRowContext(ctx, query, args...).Scan(&st.ClosedCount, &st.CliffCount); err != nil {
		return st, err
	}
	return st, nil
}

// QueryGroupDomainStats aggregates exact closed_count and true cliff_drops per host over [start, end].
func (s *Store) QueryGroupDomainStats(ctx context.Context, groupName string, start, end time.Time, hostExact string) ([]GroupDomainStat, error) {
	clauses, args := buildGroupWindowWhere(groupName, start, end, hostExact)
	query := fmt.Sprintf(`
SELECT
	host,
	COUNT(*),
	COALESCE(SUM(CASE WHEN %s THEN 1 ELSE 0 END), 0),
	COALESCE(MAX(CASE WHEN rule != '' THEN rule END), ''),
	COALESCE(MAX(CASE WHEN rule != '' THEN rule_payload END), '')
FROM conn_sessions
WHERE %s
GROUP BY host`, sqlTrueCliffCond(""), strings.Join(clauses, " AND "))

	rows, err := s.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]GroupDomainStat, 0)
	for rows.Next() {
		var d GroupDomainStat
		if err := rows.Scan(&d.Host, &d.ClosedCount, &d.CliffDrops, &d.LastRule, &d.LastRulePayload); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// QueryGroupCandidateStats computes exact SQL connection/survival/cliff totals for every hop
// traversed inside sessions that passed through groupName during [start, end].
func (s *Store) QueryGroupCandidateStats(ctx context.Context, groupName string, start, end time.Time) (map[string]ReliabilityAgg, error) {
	clauses := []string{"cs.close_ts >= ?", "json_valid(cs.chain_json)"}
	args := []any{FormatTime(start)}
	if !end.IsZero() {
		clauses = append(clauses, "cs.close_ts <= ?")
		args = append(args, FormatTime(end))
	}
	if g := strings.TrimSpace(groupName); g != "" {
		clauses = append(clauses, "EXISTS (SELECT 1 FROM json_each(cs.chain_json) WHERE value = ?)")
		args = append(args, g)
	}
	query := fmt.Sprintf(`
SELECT
	hop,
	COUNT(*),
	COALESCE(SUM(CASE WHEN duration_ms >= 60000 THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN %s THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN %s THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(up_bytes), 0),
	COALESCE(SUM(down_bytes), 0)
FROM (
	SELECT DISTINCT cs.id AS sid, je.value AS hop, cs.duration_ms, cs.idle_before_close_ms, cs.chain_head, cs.up_bytes, cs.down_bytes
	FROM conn_sessions cs, json_each(cs.chain_json) je
	WHERE %s AND je.value != ''
)
GROUP BY hop`, sqlLongConnCond(""), sqlTrueCliffCond(""), strings.Join(clauses, " AND "))

	rows, err := s.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]ReliabilityAgg)
	for rows.Next() {
		var hop string
		var count, over60, longSamples, cliffs, up, down int64
		if err := rows.Scan(&hop, &count, &over60, &longSamples, &cliffs, &up, &down); err != nil {
			return nil, err
		}
		pct := 0.0
		if count > 0 {
			pct = math.Round((float64(over60)/float64(count))*1000) / 10
		}
		longPct, shortCount := computeLongConnStats(count, over60, longSamples)
		out[hop] = ReliabilityAgg{
			Name:                hop,
			ChainHead:           hop,
			ConnCount:           count,
			SurvivalSampleCount: count,
			Over60sSurvivalPct:  pct,
			LongConnSampleCount: longSamples,
			LongConnSurvivalPct: longPct,
			ShortConnCount:      shortCount,
			CliffDrops:          cliffs,
			UpBytes:             up,
			DownBytes:           down,
		}
	}
	return out, rows.Err()
}

// QueryGroupMinuteDrops computes exact per-minute drop and true cliff counts over [start, end].
func (s *Store) QueryGroupMinuteDrops(ctx context.Context, groupName string, start, end time.Time) ([]GroupMinuteDrops, error) {
	clauses, args := buildGroupWindowWhere(groupName, start, end, "")
	query := fmt.Sprintf(`
SELECT
	substr(close_ts, 1, 16) || ':00.000Z' AS minute_ts,
	COUNT(*),
	COALESCE(SUM(CASE WHEN %s THEN 1 ELSE 0 END), 0)
FROM conn_sessions
WHERE %s
GROUP BY minute_ts
ORDER BY minute_ts ASC`, sqlTrueCliffCond(""), strings.Join(clauses, " AND "))

	rows, err := s.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]GroupMinuteDrops, 0)
	for rows.Next() {
		var minStr string
		var m GroupMinuteDrops
		if err := rows.Scan(&minStr, &m.DropCount, &m.CliffCount); err != nil {
			return nil, err
		}
		m.MinuteTS, _ = ParseTime(minStr)
		out = append(out, m)
	}
	return out, rows.Err()
}

// QueryGroupClosedSessions returns the most recent sessions matching exact group membership over [start, end].
func (s *Store) QueryGroupClosedSessions(ctx context.Context, groupName string, start, end time.Time, hostExact string, limit int) ([]ConnSession, error) {
	return s.queryGroupClosedSessionsQ(ctx, s.reader(), groupName, start, end, hostExact, limit)
}

func (s *Store) queryGroupClosedSessionsQ(ctx context.Context, q sqlQuerier, groupName string, start, end time.Time, hostExact string, limit int) ([]ConnSession, error) {
	if limit <= 0 || limit > 500 {
		limit = 120
	}
	clauses, args := buildGroupWindowWhere(groupName, start, end, hostExact)
	args = append(args, limit)
	query := fmt.Sprintf(`
SELECT id, conn_id, host, dst_ip, dst_port, network, process, rule, rule_payload,
       chain_json, chain_head, open_ts, close_ts, duration_ms, last_active_ts,
       idle_before_close_ms, up_bytes, down_bytes, cliff_bucket, is_ai_host, is_transport
FROM conn_sessions
WHERE %s
ORDER BY close_ts DESC, id DESC
LIMIT ?`, strings.Join(clauses, " AND "))
	return s.scanConnSessionsQ(ctx, q, query, args...)
}

// FindSessionByConnID returns the most recent closed session matching a Mihomo conn_id, if present.
func (s *Store) FindSessionByConnID(ctx context.Context, connID string) (*ConnSession, error) {
	cid := strings.TrimSpace(connID)
	if cid == "" {
		return nil, nil
	}
	sessions, err := s.scanConnSessions(ctx, `
SELECT id, conn_id, host, dst_ip, dst_port, network, process, rule, rule_payload,
       chain_json, chain_head, open_ts, close_ts, duration_ms, last_active_ts,
       idle_before_close_ms, up_bytes, down_bytes, cliff_bucket, is_ai_host, is_transport
FROM conn_sessions
WHERE conn_id = ?
ORDER BY close_ts DESC, id DESC
LIMIT 1`, cid)
	if err != nil {
		return nil, err
	}
	if len(sessions) == 0 {
		return nil, nil
	}
	return &sessions[0], nil
}
