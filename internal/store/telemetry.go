package store

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

type ProxyHealthRecord struct {
	TS        time.Time
	GroupName string
	NodeName  string
	ProxyType string
	Alive     bool
	DelayMS   int
}

type ProxySwitchRecord struct {
	ID        int64
	TS        time.Time
	GroupName string
	FromNode  string
	ToNode    string
	Source    string // "poller" (default) | "api" | "cli"
}

type AgyEvent struct {
	ID         int64
	TS         time.Time
	SourceFile string
	LineNo     int
	Level      string
	Kind       string
	Host       string
	Title      string
	Detail     string
}

type IdleProbe struct {
	ID          int64
	StartedAt   time.Time
	FinishedAt  time.Time
	WaitSeconds int
	TargetHost  string
	ProxyChain  string
	Status      string
	ElapsedS    float64
	Detail      string
	PhasesJSON  string
}

type DelayPoint struct {
	Time  string
	Delay int
}

type ReliabilityAgg struct {
	Name                string
	ChainHead           string
	ConnCount           int64
	SurvivalSampleCount int64
	Over60sSurvivalPct  float64
	LongConnSampleCount int64
	LongConnSurvivalPct float64
	ShortConnCount      int64
	CliffDrops          int64
	AnomalyDrops        int64
	IdleRecycles        int64
	AvgDelayMS          float64
	P95DelayMS          float64
	UpBytes             int64
	DownBytes           int64
}

func (s *Store) InsertProxyHealthBatch(ctx context.Context, records []ProxyHealthRecord) error {
	if len(records) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO proxy_health (ts, group_name, node_name, proxy_type, alive, delay_ms)
VALUES (?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, r := range records {
		alive := 0
		if r.Alive {
			alive = 1
		}
		if _, err := stmt.ExecContext(ctx, FormatTime(r.TS), r.GroupName, r.NodeName, r.ProxyType, alive, r.DelayMS); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) InsertProxySwitch(ctx context.Context, rec ProxySwitchRecord) error {
	src := strings.TrimSpace(rec.Source)
	if src == "" {
		src = "poller"
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO proxy_switches (ts, group_name, from_node, to_node, source)
VALUES (?, ?, ?, ?, ?)`, FormatTime(rec.TS), rec.GroupName, rec.FromNode, rec.ToNode, src)
	return err
}

func (s *Store) InsertProxySwitchesBatch(ctx context.Context, recs []ProxySwitchRecord) error {
	if len(recs) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO proxy_switches (ts, group_name, from_node, to_node, source)
VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, rec := range recs {
		src := strings.TrimSpace(rec.Source)
		if src == "" {
			src = "poller"
		}
		if _, err := stmt.ExecContext(ctx, FormatTime(rec.TS), rec.GroupName, rec.FromNode, rec.ToNode, src); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) InsertAgyEvents(ctx context.Context, events []AgyEvent) (int64, error) {
	if len(events) == 0 {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `
INSERT OR IGNORE INTO agy_events (ts, source_file, line_no, level, kind, host, title, detail)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()

	var inserted int64
	for _, ev := range events {
		res, err := stmt.ExecContext(ctx, FormatTime(ev.TS), ev.SourceFile, ev.LineNo, ev.Level, ev.Kind, ev.Host, ev.Title, ev.Detail)
		if err != nil {
			return inserted, err
		}
		if n, err := res.RowsAffected(); err == nil {
			inserted += n
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return inserted, nil
}

func (s *Store) CreateIdleProbe(ctx context.Context, p IdleProbe) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
INSERT INTO idle_probes (started_at, finished_at, wait_seconds, target_host, proxy_chain, status, elapsed_s, detail, phases_json)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		FormatTime(p.StartedAt), FormatTime(p.FinishedAt), p.WaitSeconds, p.TargetHost, p.ProxyChain, p.Status, p.ElapsedS, p.Detail, p.PhasesJSON)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) UpdateIdleProbe(ctx context.Context, p IdleProbe) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE idle_probes
SET finished_at = ?, proxy_chain = ?, status = ?, elapsed_s = ?, detail = ?, phases_json = ?
WHERE id = ?`,
		FormatTime(p.FinishedAt), p.ProxyChain, p.Status, p.ElapsedS, p.Detail, p.PhasesJSON, p.ID)
	return err
}

func (s *Store) MarkOrphanProbesError(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE idle_probes
SET status = 'error', finished_at = ?, detail = 'daemon restarted while probe was running'
WHERE status = 'running'`, FormatTime(time.Now()))
	return err
}

// MarkInterruptedIdleProbes marks leftover running idle_probes rows as error
// with detail "interrupted by restart" and returns the number of rows updated.
func (s *Store) MarkInterruptedIdleProbes(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
UPDATE idle_probes
SET status = 'error', finished_at = ?, detail = 'interrupted by restart'
WHERE status = 'running'`, FormatTime(time.Now().UTC()))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) ListIdleProbes(ctx context.Context, limit int) ([]IdleProbe, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.reader().QueryContext(ctx, `
SELECT id, started_at, finished_at, wait_seconds, target_host, proxy_chain, status, elapsed_s, detail, phases_json
FROM idle_probes
ORDER BY started_at DESC, id DESC
LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]IdleProbe, 0)
	now := time.Now().UTC()
	for rows.Next() {
		var p IdleProbe
		var started, finished string
		if err := rows.Scan(&p.ID, &started, &finished, &p.WaitSeconds, &p.TargetHost, &p.ProxyChain, &p.Status, &p.ElapsedS, &p.Detail, &p.PhasesJSON); err != nil {
			return nil, err
		}
		p.StartedAt, _ = ParseTime(started)
		if finished != "" {
			p.FinishedAt, _ = ParseTime(finished)
		}
		if p.Status == "running" && !p.StartedAt.IsZero() {
			p.ElapsedS = math.Round(now.Sub(p.StartedAt).Seconds()*10) / 10
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) HasAnyProbes(ctx context.Context) (bool, error) {
	var exists int
	err := s.reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM idle_probes LIMIT 1)`).Scan(&exists)
	return exists != 0, err
}

func (s *Store) QueryAgyEvents(ctx context.Context, since time.Time, host string, limit int) ([]AgyEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	clauses := []string{"ts >= ?"}
	args := []any{FormatTime(since)}
	if h := strings.TrimSpace(host); h != "" {
		like := "%" + strings.ToLower(h) + "%"
		clauses = append(clauses, "(LOWER(host) LIKE ? OR LOWER(detail) LIKE ?)")
		args = append(args, like, like)
	}
	args = append(args, limit)
	query := fmt.Sprintf(`
SELECT id, ts, source_file, line_no, level, kind, host, title, detail
FROM agy_events
WHERE %s
ORDER BY ts DESC, id DESC
LIMIT ?`, strings.Join(clauses, " AND "))

	rows, err := s.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]AgyEvent, 0)
	for rows.Next() {
		var ev AgyEvent
		var tsStr string
		if err := rows.Scan(&ev.ID, &tsStr, &ev.SourceFile, &ev.LineNo, &ev.Level, &ev.Kind, &ev.Host, &ev.Title, &ev.Detail); err != nil {
			return nil, err
		}
		ev.TS, _ = ParseTime(tsStr)
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (s *Store) QueryProxySwitches(ctx context.Context, since time.Time, limit int) ([]ProxySwitchRecord, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := s.reader().QueryContext(ctx, `
SELECT id, ts, group_name, from_node, to_node, source
FROM proxy_switches
WHERE ts >= ?
ORDER BY ts DESC, id DESC
LIMIT ?`, FormatTime(since), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]ProxySwitchRecord, 0)
	for rows.Next() {
		var r ProxySwitchRecord
		var tsStr string
		if err := rows.Scan(&r.ID, &tsStr, &r.GroupName, &r.FromNode, &r.ToNode, &r.Source); err != nil {
			return nil, err
		}
		r.TS, _ = ParseTime(tsStr)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) QueryReliability(ctx context.Context, since time.Time) ([]ReliabilityAgg, error) {
	return s.QueryReliabilityRange(ctx, since, time.Time{}, "all")
}

type delayStats struct {
	avg float64
	p95 float64
}

func (s *Store) queryProxyDelayStats(ctx context.Context, start, end time.Time) (map[string]delayStats, error) {
	return s.queryProxyDelayStatsQ(ctx, s.reader(), start, end)
}

const maxDelayStatsSamplesPerNode = 2048

func (s *Store) queryProxyDelayStatsQ(ctx context.Context, q sqlQuerier, start, end time.Time) (map[string]delayStats, error) {
	dClauses := []string{"ts >= ?", "delay_ms > 0"}
	dArgs := []any{FormatTime(start)}
	if !end.IsZero() {
		dClauses = append(dClauses, "ts <= ?")
		dArgs = append(dArgs, FormatTime(end))
	}
	whereSQL := strings.Join(dClauses, " AND ")

	// 1. Exact COUNT and AVG directly in SQL using covering index idx_proxy_health_ts_delay_node.
	aggQuery := fmt.Sprintf(`SELECT node_name, COUNT(*), AVG(delay_ms) FROM proxy_health WHERE %s GROUP BY node_name`, whereSQL)
	aggRows, err := q.QueryContext(ctx, aggQuery, dArgs...)
	if err != nil {
		return nil, err
	}
	type nodeAgg struct {
		count  int64
		avg    float64
		stride int64
		seen   int64
	}
	stats := make(map[string]*nodeAgg)
	for aggRows.Next() {
		var node string
		var count int64
		var avg float64
		if err := aggRows.Scan(&node, &count, &avg); err != nil {
			aggRows.Close()
			return nil, err
		}
		if count <= 0 {
			continue
		}
		stride := int64(1)
		if count > maxDelayStatsSamplesPerNode {
			stride = (count + maxDelayStatsSamplesPerNode - 1) / maxDelayStatsSamplesPerNode
		}
		stats[node] = &nodeAgg{
			count:  count,
			avg:    math.Round(avg*10) / 10,
			stride: stride,
		}
	}
	aggErr := aggRows.Err()
	aggRows.Close()
	if aggErr != nil {
		return nil, aggErr
	}
	if len(stats) == 0 {
		return map[string]delayStats{}, nil
	}

	// 2. Bounded P95 sampling over the same covering index (exact when count <= 2048).
	sampleQuery := fmt.Sprintf(`SELECT node_name, delay_ms FROM proxy_health WHERE %s`, whereSQL)
	dRows, err := q.QueryContext(ctx, sampleQuery, dArgs...)
	if err != nil {
		return nil, err
	}
	delays := make(map[string][]int, len(stats))
	for dRows.Next() {
		var node string
		var delay int
		if err := dRows.Scan(&node, &delay); err != nil {
			dRows.Close()
			return nil, err
		}
		na := stats[node]
		if na == nil {
			continue
		}
		idx := na.seen
		na.seen++
		if na.stride == 1 || (idx%na.stride == 0 && len(delays[node]) < maxDelayStatsSamplesPerNode) {
			delays[node] = append(delays[node], delay)
		}
	}
	dErr := dRows.Err()
	dRows.Close()
	if dErr != nil {
		return nil, dErr
	}

	out := make(map[string]delayStats, len(stats))
	for node, na := range stats {
		vals := delays[node]
		if len(vals) == 0 {
			out[node] = delayStats{avg: na.avg}
			continue
		}
		sort.Ints(vals)
		p95Idx := int(math.Ceil(0.95*float64(len(vals)))) - 1
		if p95Idx < 0 {
			p95Idx = 0
		}
		if p95Idx >= len(vals) {
			p95Idx = len(vals) - 1
		}
		out[node] = delayStats{avg: na.avg, p95: float64(vals[p95Idx])}
	}
	return out, nil
}

func applyProxyDelayStats(byNode map[string]*ReliabilityAgg, stats map[string]delayStats, scope string) {
	for node, st := range stats {
		agg, ok := byNode[node]
		if !ok {
			if normalizeScope(scope) != "all" {
				// Do not emit unattributed proxy_health rows for direct/proxy filtered tables.
				continue
			}
			agg = &ReliabilityAgg{
				Name:      node,
				ChainHead: node,
			}
			byNode[node] = agg
		}
		agg.AvgDelayMS = st.avg
		agg.P95DelayMS = st.p95
	}
}

func (s *Store) QueryReliabilityRange(ctx context.Context, start, end time.Time, scope string) ([]ReliabilityAgg, error) {
	sinceStr := FormatTime(start)
	clauses := []string{"close_ts >= ?", "chain_head != ''"}
	args := []any{sinceStr}
	if !end.IsZero() {
		clauses = append(clauses, "close_ts <= ?")
		args = append(args, FormatTime(end))
	}
	clauses = appendScopeClause(clauses, scope)

	query := fmt.Sprintf(`
SELECT
	chain_head,
	COUNT(*),
	COALESCE(SUM(CASE WHEN duration_ms >= 60000 THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN %s THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN %s THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(up_bytes), 0),
	COALESCE(SUM(down_bytes), 0)
FROM conn_sessions
WHERE %s
GROUP BY chain_head`, sqlLongConnCond(""), sqlTrueCliffCond(""), strings.Join(clauses, " AND "))

	byNode := make(map[string]*ReliabilityAgg)
	if err := s.withReadTx(ctx, func(q sqlQuerier) error {
		rows, err := q.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var head string
			var count, over60, longSamples, cliffs, up, down int64
			if err := rows.Scan(&head, &count, &over60, &longSamples, &cliffs, &up, &down); err != nil {
				rows.Close()
				return err
			}
			pct := 0.0
			if count > 0 {
				pct = math.Round((float64(over60)/float64(count))*1000) / 10
			}
			longPct, shortCount := computeLongConnStats(count, over60, longSamples)
			byNode[head] = &ReliabilityAgg{
				Name:                head,
				ChainHead:           head,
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
		rErr := rows.Err()
		rows.Close()
		if rErr != nil {
			return rErr
		}

		delayMap, err := s.queryProxyDelayStatsQ(ctx, q, start, end)
		if err != nil {
			return err
		}
		applyProxyDelayStats(byNode, delayMap, scope)
		return nil
	}); err != nil {
		return nil, err
	}

	out := make([]ReliabilityAgg, 0, len(byNode))
	for _, agg := range byNode {
		out = append(out, *agg)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ConnCount != out[j].ConnCount {
			return out[i].ConnCount > out[j].ConnCount
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (s *Store) QueryProxyHistory(ctx context.Context, nodeName string, limit int) ([]DelayPoint, error) {
	if limit <= 0 || limit > 200 {
		limit = 60
	}
	rows, err := s.reader().QueryContext(ctx, `
SELECT ts, delay_ms
FROM proxy_health
WHERE node_name = ? AND delay_ms > 0
ORDER BY ts DESC, id DESC
LIMIT ?`, nodeName, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	tmp := make([]DelayPoint, 0)
	for rows.Next() {
		var dp DelayPoint
		if err := rows.Scan(&dp.Time, &dp.Delay); err != nil {
			return nil, err
		}
		tmp = append(tmp, dp)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Reverse to ascending chronological order for sparklines.
	for i, j := 0, len(tmp)-1; i < j; i, j = i+1, j-1 {
		tmp[i], tmp[j] = tmp[j], tmp[i]
	}
	return tmp, nil
}

const proxyHistoryFastLookback = 48 * time.Hour

// QueryProxyHistoryBatch fetches recent delay history for multiple nodes in a single SQL query.
// Results per node are ordered chronologically (ascending), matching QueryProxyHistory.
func (s *Store) QueryProxyHistoryBatch(ctx context.Context, nodeNames []string, limitPerNode int) (map[string][]DelayPoint, error) {
	if limitPerNode <= 0 || limitPerNode > 200 {
		limitPerNode = 60
	}
	unique := make([]string, 0, len(nodeNames))
	seen := make(map[string]struct{}, len(nodeNames))
	for _, n := range nodeNames {
		if n == "" {
			continue
		}
		if _, dup := seen[n]; dup {
			continue
		}
		seen[n] = struct{}{}
		unique = append(unique, n)
	}
	out := make(map[string][]DelayPoint, len(unique))
	if len(unique) == 0 {
		return out, nil
	}

	queryBatch := func(q sqlQuerier, nodes []string, since string) (map[string][]DelayPoint, error) {
		placeholders := make([]string, len(nodes))
		args := make([]any, 0, len(nodes)+2)
		for i, n := range nodes {
			placeholders[i] = "?"
			args = append(args, n)
		}
		tsClause := ""
		if since != "" {
			tsClause = " AND ts >= ?"
			args = append(args, since)
		}
		args = append(args, limitPerNode)

		query := fmt.Sprintf(`
SELECT node_name, ts, delay_ms
FROM (
	SELECT node_name, ts, delay_ms,
	       ROW_NUMBER() OVER (PARTITION BY node_name ORDER BY ts DESC, id DESC) AS rn
	FROM proxy_health
	WHERE node_name IN (%s) AND delay_ms > 0%s
)
WHERE rn <= ?
ORDER BY node_name ASC, rn DESC`, strings.Join(placeholders, ","), tsClause)

		rows, err := q.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		res := make(map[string][]DelayPoint, len(nodes))
		for rows.Next() {
			var node string
			var dp DelayPoint
			if err := rows.Scan(&node, &dp.Time, &dp.Delay); err != nil {
				return nil, err
			}
			res[node] = append(res[node], dp)
		}
		return res, rows.Err()
	}

	sinceStr := FormatTime(time.Now().UTC().Add(-proxyHistoryFastLookback))
	err := s.withReadTx(ctx, func(q sqlQuerier) error {
		recent, err := queryBatch(q, unique, sinceStr)
		if err != nil {
			return err
		}
		var fallback []string
		for _, n := range unique {
			pts := recent[n]
			if len(pts) >= limitPerNode {
				out[n] = pts
			} else {
				fallback = append(fallback, n)
			}
		}
		if len(fallback) == 0 {
			return nil
		}
		older, err := queryBatch(q, fallback, "")
		if err != nil {
			return err
		}
		for n, pts := range older {
			out[n] = pts
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// QueryProxyDelaySamples returns non-timeout positive delay samples (0 < delay_ms < maxDelayMS)
// sorted ascending for nodeName within [start, end].
func (s *Store) QueryProxyDelaySamples(ctx context.Context, nodeName string, start, end time.Time, maxDelayMS int) ([]int, error) {
	if strings.TrimSpace(nodeName) == "" {
		return nil, nil
	}
	if maxDelayMS <= 0 {
		maxDelayMS = 3500
	}
	rows, err := s.reader().QueryContext(ctx, `
SELECT delay_ms
FROM proxy_health
WHERE node_name = ? AND ts >= ? AND ts <= ? AND delay_ms > 0 AND delay_ms < ?
ORDER BY delay_ms ASC`, nodeName, FormatTime(start), FormatTime(end), maxDelayMS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []int
	for rows.Next() {
		var d int
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
