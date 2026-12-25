package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"starline/internal/config"
)

const (
	AppSettingDetectionKey = "detection"

	CloseReasonNormal      = "normal"
	CloseReasonIdleRecycle = "idle_recycle"
	CloseReasonAnomalyDrop = "anomaly_drop"
)

// CloseClassification captures the dynamic Layer-1 outcome for a closed proxy connection.
type CloseClassification struct {
	CloseReason     string
	MatchedWindowS  int
	CorrelatedError bool
}

// ClassifiedSession pairs a ConnSession with its dynamically computed CloseClassification.
type ClassifiedSession struct {
	Session ConnSession
	Class   CloseClassification
}

// DetectionCounts holds honest split counts for closed proxy sessions.
type DetectionCounts struct {
	AnomalyDropCount int64
	IdleRecycleCount int64
}

// GroupDetectionReport bundles exact window, domain, minute, and per-hop counts
// aligned to a single DetectionConfig + agy_events correlation pass.
type GroupDetectionReport struct {
	ClosedCount      int64
	AnomalyDropCount int64
	IdleRecycleCount int64
	Domains          []GroupDomainStat
	MinuteDrops      []GroupMinuteDrops
	CandidateStats   map[string]ReliabilityAgg
}

func (s *Store) GetAppSetting(ctx context.Context, key string) (valueJSON string, updatedAt time.Time, found bool, err error) {
	var updStr string
	err = s.reader().QueryRowContext(ctx, `SELECT value_json, updated_at FROM app_settings WHERE key = ?`, key).Scan(&valueJSON, &updStr)
	if errors.Is(err, sql.ErrNoRows) {
		return "", time.Time{}, false, nil
	}
	if err != nil {
		return "", time.Time{}, false, err
	}
	updatedAt, _ = ParseTime(updStr)
	return valueJSON, updatedAt, true, nil
}

func (s *Store) SetAppSetting(ctx context.Context, key, valueJSON string) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO app_settings (key, value_json, updated_at)
VALUES (?, ?, ?)
ON CONFLICT(key) DO UPDATE SET
	value_json = excluded.value_json,
	updated_at = excluded.updated_at`,
		key, valueJSON, FormatTime(time.Now().UTC()))
	return err
}

func (s *Store) DeleteAppSetting(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM app_settings WHERE key = ?`, key)
	return err
}

// HasCorrelatedTimestamp reports whether any timestamp in sorted lies within
// [ts - corrWindowS, ts + corrWindowS]. Returns false when corrWindowS <= 0.
func HasCorrelatedTimestamp(ts time.Time, sorted []time.Time, corrWindowS int) bool {
	if corrWindowS <= 0 || len(sorted) == 0 || ts.IsZero() {
		return false
	}
	win := time.Duration(corrWindowS) * time.Second
	lo := ts.Add(-win)
	hi := ts.Add(win)
	idx := sort.Search(len(sorted), func(i int) bool {
		return !sorted[i].Before(lo)
	})
	return idx < len(sorted) && !sorted[idx].After(hi)
}

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func matchWindowMS(durationMS, idleMS int64, windows []int, tolMS, minIdleMS int64) int {
	if len(windows) == 0 || idleMS < minIdleMS {
		return 0
	}
	bestW := 0
	var bestDist int64 = math.MaxInt64
	for _, w := range windows {
		wMS := int64(w) * 1000
		durDist := absInt64(durationMS - wMS)
		idleDist := absInt64(idleMS - wMS)
		durHit := durDist <= tolMS
		idleHit := idleDist <= tolMS
		if !durHit && !idleHit {
			continue
		}
		dist := durDist
		if !durHit || (idleHit && idleDist < dist) {
			dist = idleDist
		}
		if bestW == 0 || dist < bestDist || (dist == bestDist && w < bestW) {
			bestW = w
			bestDist = dist
		}
	}
	return bestW
}

// ClassifySessionClose classifies a closed connection dynamically against cfg and
// sorted client error/retry timestamps (agy_events).
func ClassifySessionClose(cs ConnSession, cfg config.DetectionConfig, sortedErrTS []time.Time) CloseClassification {
	if IsDirectOrRejectChain(cs.ChainHead, cs.Chain) {
		return CloseClassification{CloseReason: CloseReasonNormal}
	}
	cfg = config.NormalizeDetection(cfg)
	tolMS := int64(cfg.WindowToleranceS) * 1000
	hasErr := HasCorrelatedTimestamp(cs.CloseTS, sortedErrTS, cfg.CorrelationWindowS)

	if w := matchWindowMS(cs.DurationMS, cs.IdleBeforeCloseMS, cfg.AnomalyWindowsS, tolMS, cfg.MinIdleMS); w > 0 {
		return CloseClassification{
			CloseReason:     CloseReasonAnomalyDrop,
			MatchedWindowS:  w,
			CorrelatedError: hasErr,
		}
	}
	if w := matchWindowMS(cs.DurationMS, cs.IdleBeforeCloseMS, cfg.RecycleWindowsS, tolMS, cfg.MinIdleLongMS); w > 0 {
		if hasErr {
			return CloseClassification{
				CloseReason:     CloseReasonAnomalyDrop,
				MatchedWindowS:  w,
				CorrelatedError: true,
			}
		}
		return CloseClassification{
			CloseReason:     CloseReasonIdleRecycle,
			MatchedWindowS:  w,
			CorrelatedError: false,
		}
	}
	return CloseClassification{
		CloseReason:     CloseReasonNormal,
		MatchedWindowS:  0,
		CorrelatedError: hasErr,
	}
}

func alignCliffBucket(cls CloseClassification) string {
	if cls.CloseReason == CloseReasonAnomalyDrop && cls.MatchedWindowS > 0 {
		return fmt.Sprintf("%ds", cls.MatchedWindowS-1)
	}
	return ""
}

func sqlWindowCondFor(alias string, windows []int, tolMS, minIdleMS int64) string {
	if len(windows) == 0 {
		return ""
	}
	p := ""
	if alias != "" {
		p = alias + "."
	}
	parts := make([]string, 0, len(windows))
	for _, w := range windows {
		wMS := int64(w) * 1000
		lo := wMS - tolMS
		if lo < 0 {
			lo = 0
		}
		hi := wMS + tolMS
		parts = append(parts, fmt.Sprintf("((%sduration_ms >= %d AND %sduration_ms <= %d) OR (%sidle_before_close_ms >= %d AND %sidle_before_close_ms <= %d))",
			p, lo, p, hi, p, lo, p, hi))
	}
	return fmt.Sprintf("(%sidle_before_close_ms >= %d AND (%s))", p, minIdleMS, strings.Join(parts, " OR "))
}

func sqlAnyDetectionWindowCond(alias string, cfg config.DetectionConfig) string {
	cfg = config.NormalizeDetection(cfg)
	tolMS := int64(cfg.WindowToleranceS) * 1000
	aCond := sqlWindowCondFor(alias, cfg.AnomalyWindowsS, tolMS, cfg.MinIdleMS)
	rCond := sqlWindowCondFor(alias, cfg.RecycleWindowsS, tolMS, cfg.MinIdleLongMS)
	switch {
	case aCond != "" && rCond != "":
		return fmt.Sprintf("(%s AND (%s OR %s))", sqlProxyHopCond(alias), aCond, rCond)
	case aCond != "":
		return fmt.Sprintf("(%s AND %s)", sqlProxyHopCond(alias), aCond)
	case rCond != "":
		return fmt.Sprintf("(%s AND %s)", sqlProxyHopCond(alias), rCond)
	default:
		return "0"
	}
}

// QueryAgyEventTimestamps returns sorted UTC timestamps for all agy_events in [start, end].
func (s *Store) QueryAgyEventTimestamps(ctx context.Context, start, end time.Time) ([]time.Time, error) {
	clauses := []string{"ts >= ?"}
	args := []any{FormatTime(start)}
	if !end.IsZero() {
		clauses = append(clauses, "ts <= ?")
		args = append(args, FormatTime(end))
	}
	query := fmt.Sprintf(`SELECT ts FROM agy_events WHERE %s ORDER BY ts ASC`, strings.Join(clauses, " AND "))
	rows, err := s.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]time.Time, 0)
	for rows.Next() {
		var tsStr string
		if err := rows.Scan(&tsStr); err != nil {
			return nil, err
		}
		if t, err := ParseTime(tsStr); err == nil {
			out = append(out, t)
		}
	}
	return out, rows.Err()
}

func (s *Store) paddedErrTimestamps(ctx context.Context, start, end time.Time, corrWindowS int) ([]time.Time, error) {
	if corrWindowS <= 0 {
		return nil, nil
	}
	pad := time.Duration(corrWindowS) * time.Second
	errStart := start.Add(-pad)
	var errEnd time.Time
	if !end.IsZero() {
		errEnd = end.Add(pad)
	}
	return s.QueryAgyEventTimestamps(ctx, errStart, errEnd)
}

func (s *Store) queryDetectionCandidateMeta(ctx context.Context, extraClauses []string, extraArgs []any, cfg config.DetectionConfig, needChain bool) ([]ConnSession, error) {
	winCond := sqlAnyDetectionWindowCond("", cfg)
	if winCond == "0" {
		return nil, nil
	}
	clauses := append(append([]string{}, extraClauses...), winCond)
	chainExpr := "''"
	if needChain {
		chainExpr = "chain_json"
	}
	query := fmt.Sprintf(`
SELECT id, host, %s, chain_head, close_ts, duration_ms, idle_before_close_ms
FROM conn_sessions
WHERE %s`, chainExpr, strings.Join(clauses, " AND "))

	rows, err := s.reader().QueryContext(ctx, query, extraArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]ConnSession, 0)
	for rows.Next() {
		var cs ConnSession
		var chainJSON, closeStr string
		if err := rows.Scan(&cs.ID, &cs.Host, &chainJSON, &cs.ChainHead, &closeStr, &cs.DurationMS, &cs.IdleBeforeCloseMS); err != nil {
			return nil, err
		}
		if needChain && chainJSON != "" {
			_ = json.Unmarshal([]byte(chainJSON), &cs.Chain)
		}
		cs.CloseTS, _ = ParseTime(closeStr)
		out = append(out, cs)
	}
	return out, rows.Err()
}

func (s *Store) queryDetectionCandidates(ctx context.Context, extraClauses []string, extraArgs []any, cfg config.DetectionConfig) ([]ConnSession, error) {
	winCond := sqlAnyDetectionWindowCond("", cfg)
	if winCond == "0" {
		return nil, nil
	}
	clauses := append(append([]string{}, extraClauses...), winCond)
	query := fmt.Sprintf(`
SELECT id, conn_id, host, dst_ip, dst_port, network, process, rule, rule_payload,
       chain_json, chain_head, open_ts, close_ts, duration_ms, last_active_ts,
       idle_before_close_ms, up_bytes, down_bytes, cliff_bucket, is_ai_host
FROM conn_sessions
WHERE %s
ORDER BY close_ts DESC, id DESC`, strings.Join(clauses, " AND "))
	return s.scanConnSessions(ctx, query, extraArgs...)
}

// QueryOverviewWithDetection computes exact overview totals with dynamic
// anomaly_drop / idle_recycle classification. CliffDropCount aligns to AnomalyDropCount.
func (s *Store) QueryOverviewWithDetection(ctx context.Context, since time.Time, cfg config.DetectionConfig) (OverviewStats, error) {
	cfg = config.NormalizeDetection(cfg)
	sinceStr := FormatTime(since)
	var st OverviewStats
	if err := s.reader().QueryRowContext(ctx, `
SELECT
	COUNT(*),
	COALESCE(MAX(CASE WHEN is_ai_host = 1 THEN duration_ms ELSE 0 END), 0)
FROM conn_sessions
WHERE close_ts >= ?`, sinceStr).Scan(&st.ClosedCount, &st.LongestAIDurationMS); err != nil {
		return st, err
	}
	if err := s.reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM agy_events WHERE ts >= ?`, sinceStr).Scan(&st.AgyRetryCount); err != nil {
		return st, err
	}
	errTS, err := s.paddedErrTimestamps(ctx, since, time.Time{}, cfg.CorrelationWindowS)
	if err != nil {
		return st, err
	}
	cands, err := s.queryDetectionCandidateMeta(ctx, []string{"close_ts >= ?"}, []any{sinceStr}, cfg, false)
	if err != nil {
		return st, err
	}
	for _, cs := range cands {
		cls := ClassifySessionClose(cs, cfg, errTS)
		switch cls.CloseReason {
		case CloseReasonAnomalyDrop:
			st.AnomalyDropCount++
		case CloseReasonIdleRecycle:
			st.IdleRecycleCount++
		}
	}
	st.CliffDropCount = st.AnomalyDropCount
	return st, nil
}

// SessionsDetectionResult wraps dynamically classified session query results.
type SessionsDetectionResult struct {
	Items            []ClassifiedSession
	TotalCount       int64
	AnomalyDropCount int64
	IdleRecycleCount int64
}

// QuerySessionsWithDetection returns classified sessions and honest split counts
// matching the filter scope/host/chain/window. When CliffOnly is true, only
// dynamic anomaly_drop sessions are included.
func (s *Store) QuerySessionsWithDetection(ctx context.Context, f SessionFilter, cfg config.DetectionConfig) (SessionsDetectionResult, error) {
	cfg = config.NormalizeDetection(cfg)
	var res SessionsDetectionResult
	limit := f.Limit
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}

	baseFilter := f
	baseFilter.CliffOnly = false
	baseClauses, baseArgs := buildSessionWhere(baseFilter)

	errTS, err := s.paddedErrTimestamps(ctx, f.Since, time.Time{}, cfg.CorrelationWindowS)
	if err != nil {
		return res, err
	}

	var cands []ConnSession
	if f.CliffOnly {
		cands, err = s.queryDetectionCandidates(ctx, baseClauses, baseArgs, cfg)
	} else {
		cands, err = s.queryDetectionCandidateMeta(ctx, baseClauses, baseArgs, cfg, false)
	}
	if err != nil {
		return res, err
	}
	anomalyItems := make([]ClassifiedSession, 0)
	for _, cs := range cands {
		cls := ClassifySessionClose(cs, cfg, errTS)
		cs.CliffBucket = alignCliffBucket(cls)
		switch cls.CloseReason {
		case CloseReasonAnomalyDrop:
			res.AnomalyDropCount++
			if f.CliffOnly && len(anomalyItems) < limit {
				anomalyItems = append(anomalyItems, ClassifiedSession{Session: cs, Class: cls})
			}
		case CloseReasonIdleRecycle:
			res.IdleRecycleCount++
		}
	}

	if f.CliffOnly {
		res.TotalCount = res.AnomalyDropCount
		res.Items = anomalyItems
		return res, nil
	}

	totalCount, err := s.QuerySessionsCount(ctx, baseFilter)
	if err != nil {
		return res, err
	}
	res.TotalCount = totalCount

	rows, err := s.QuerySessions(ctx, baseFilter)
	if err != nil {
		return res, err
	}
	res.Items = make([]ClassifiedSession, 0, len(rows))
	for _, cs := range rows {
		cls := ClassifySessionClose(cs, cfg, errTS)
		cs.CliffBucket = alignCliffBucket(cls)
		res.Items = append(res.Items, ClassifiedSession{Session: cs, Class: cls})
	}
	return res, nil
}

// TimelineDropFilter filters conn_drop rows for GET /api/timeline.
type TimelineDropFilter struct {
	Since   time.Time
	Host    string
	Scope   string
	Process string
	MinS    *int
	MaxS    *int
	Limit   int
}

func basenameOf(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if idx := strings.LastIndexAny(s, `/\`); idx >= 0 && idx+1 < len(s) {
		return s[idx+1:]
	}
	return s
}

func escapeLikePattern(s string) string {
	r := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")
	return r.Replace(s)
}

func bucketOverlapsWindows(minS int, maxS *int, windows []int, tolS int) bool {
	for _, w := range windows {
		lo := w - tolS
		if lo < 0 {
			lo = 0
		}
		hi := w + tolS
		if lo == hi {
			if w >= minS && (maxS == nil || w < *maxS) {
				return true
			}
			continue
		}
		if maxS == nil {
			if hi > minS {
				return true
			}
		} else if lo < *maxS && hi > minS {
			return true
		}
	}
	return false
}

func classifyHistogramBand(minS int, maxS *int, cfg config.DetectionConfig) string {
	if bucketOverlapsWindows(minS, maxS, cfg.AnomalyWindowsS, cfg.WindowToleranceS) {
		return "anomaly"
	}
	if bucketOverlapsWindows(minS, maxS, cfg.RecycleWindowsS, cfg.WindowToleranceS) {
		return "recycle"
	}
	return "normal"
}

func histogramBinIndex(durationMS int64) int {
	switch {
	case durationMS < 30000:
		return 0
	case durationMS < 55000:
		return 1
	case durationMS < 65000:
		return 2
	case durationMS < 85000:
		return 3
	case durationMS < 95000:
		return 4
	case durationMS < 115000:
		return 5
	case durationMS < 125000:
		return 6
	case durationMS < 185000:
		return 7
	default:
		return 8
	}
}

// QueryHistogramWithDetection returns duration histogram buckets enriched with
// dynamic band_kind ("anomaly" | "recycle" | "normal") and honest per-bucket
// anomaly_count / recycle_count totals driven by cfg.
func (s *Store) QueryHistogramWithDetection(ctx context.Context, since time.Time, host, scope string, cfg config.DetectionConfig) ([]HistogramBin, error) {
	cfg = config.NormalizeDetection(cfg)
	bins, err := s.QueryHistogramWithScope(ctx, since, host, scope)
	if err != nil {
		return nil, err
	}
	for i := range bins {
		kind := classifyHistogramBand(bins[i].MinS, bins[i].MaxS, cfg)
		bins[i].BandKind = kind
		bins[i].CliffDanger = kind == "anomaly"
	}

	clauses := []string{"close_ts >= ?"}
	args := []any{FormatTime(since)}
	if h := strings.TrimSpace(host); h != "" {
		like := "%" + strings.ToLower(h) + "%"
		clauses = append(clauses, "LOWER(host) LIKE ?")
		args = append(args, like)
	}
	clauses = appendScopeClause(clauses, scope)

	errTS, err := s.paddedErrTimestamps(ctx, since, time.Time{}, cfg.CorrelationWindowS)
	if err != nil {
		return nil, err
	}
	cands, err := s.queryDetectionCandidateMeta(ctx, clauses, args, cfg, false)
	if err != nil {
		return nil, err
	}
	for _, cs := range cands {
		cls := ClassifySessionClose(cs, cfg, errTS)
		idx := histogramBinIndex(cs.DurationMS)
		switch cls.CloseReason {
		case CloseReasonAnomalyDrop:
			bins[idx].AnomalyCount++
		case CloseReasonIdleRecycle:
			bins[idx].RecycleCount++
		}
	}
	return bins, nil
}

// QueryTimelineDropsWithDetection returns dynamically classified conn_drop rows
// for GET /api/timeline (including both anomaly_drop and idle_recycle rows).
func (s *Store) QueryTimelineDropsWithDetection(ctx context.Context, since time.Time, host, scope string, limit int, cfg config.DetectionConfig) ([]ClassifiedSession, error) {
	items, _, err := s.QueryTimelineDropsFiltered(ctx, TimelineDropFilter{
		Since: since,
		Host:  host,
		Scope: scope,
		Limit: limit,
	}, cfg)
	return items, err
}

// QueryTimelineDropsFiltered returns dynamically classified conn_drop rows matching f
// along with the sorted unique executable basenames observed before applying f.Process.
func (s *Store) QueryTimelineDropsFiltered(ctx context.Context, f TimelineDropFilter, cfg config.DetectionConfig) ([]ClassifiedSession, []string, error) {
	cfg = config.NormalizeDetection(cfg)
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	hasDurFilter := f.MinS != nil || f.MaxS != nil
	winCond := sqlAnyDetectionWindowCond("", cfg)

	baseClauses := []string{"close_ts >= ?"}
	baseArgs := []any{FormatTime(f.Since)}
	baseClauses = appendScopeClause(baseClauses, f.Scope)
	if h := strings.TrimSpace(f.Host); h != "" {
		like := "%" + strings.ToLower(h) + "%"
		if hasDurFilter {
			baseClauses = append(baseClauses, "LOWER(host) LIKE ?")
		} else if winCond != "0" {
			baseClauses = append(baseClauses, "LOWER(host) LIKE ? AND ("+winCond+" OR duration_ms >= 5000)")
		} else {
			baseClauses = append(baseClauses, "LOWER(host) LIKE ? AND duration_ms >= 5000")
		}
		baseArgs = append(baseArgs, like)
	} else if !hasDurFilter {
		if winCond != "0" {
			baseClauses = append(baseClauses, "("+winCond+" OR (is_ai_host = 1 AND duration_ms >= 30000))")
		} else {
			baseClauses = append(baseClauses, "(is_ai_host = 1 AND duration_ms >= 30000)")
		}
	}
	if f.MinS != nil {
		baseClauses = append(baseClauses, "duration_ms >= ?")
		baseArgs = append(baseArgs, int64(*f.MinS)*1000)
	}
	if f.MaxS != nil {
		baseClauses = append(baseClauses, "duration_ms < ?")
		baseArgs = append(baseArgs, int64(*f.MaxS)*1000)
	}

	// Collect unique basenames before applying process filter so dropdown options stay intact.
	procRows, err := s.reader().QueryContext(ctx, fmt.Sprintf(`SELECT DISTINCT process FROM conn_sessions WHERE %s AND process != ''`, strings.Join(baseClauses, " AND ")), baseArgs...)
	if err != nil {
		return nil, nil, err
	}
	seenProc := make(map[string]string)
	for procRows.Next() {
		var raw string
		if err := procRows.Scan(&raw); err != nil {
			procRows.Close()
			return nil, nil, err
		}
		bn := basenameOf(raw)
		if bn == "" {
			continue
		}
		key := strings.ToLower(bn)
		if _, exists := seenProc[key]; !exists {
			seenProc[key] = bn
		}
	}
	procErr := procRows.Err()
	procRows.Close()
	if procErr != nil {
		return nil, nil, procErr
	}
	processes := make([]string, 0, len(seenProc))
	for _, bn := range seenProc {
		processes = append(processes, bn)
	}
	sort.Slice(processes, func(i, j int) bool {
		li := strings.ToLower(processes[i])
		lj := strings.ToLower(processes[j])
		if li != lj {
			return li < lj
		}
		return processes[i] < processes[j]
	})

	rowClauses := append([]string{}, baseClauses...)
	rowArgs := append([]any{}, baseArgs...)
	if proc := strings.ToLower(basenameOf(f.Process)); proc != "" {
		esc := escapeLikePattern(proc)
		rowClauses = append(rowClauses, `(LOWER(process) = ? OR LOWER(process) LIKE ? ESCAPE '!' OR LOWER(process) LIKE ? ESCAPE '!')`)
		rowArgs = append(rowArgs, proc, `%\`+esc, `%/`+esc)
	}
	rowArgs = append(rowArgs, limit)
	query := fmt.Sprintf(`
SELECT id, conn_id, host, dst_ip, dst_port, network, process, rule, rule_payload,
       chain_json, chain_head, open_ts, close_ts, duration_ms, last_active_ts,
       idle_before_close_ms, up_bytes, down_bytes, cliff_bucket, is_ai_host
FROM conn_sessions
WHERE %s
ORDER BY close_ts DESC, id DESC
LIMIT ?`, strings.Join(rowClauses, " AND "))

	rows, err := s.scanConnSessions(ctx, query, rowArgs...)
	if err != nil {
		return nil, nil, err
	}
	errTS, err := s.paddedErrTimestamps(ctx, f.Since, time.Time{}, cfg.CorrelationWindowS)
	if err != nil {
		return nil, nil, err
	}
	out := make([]ClassifiedSession, 0, len(rows))
	for _, cs := range rows {
		cls := ClassifySessionClose(cs, cfg, errTS)
		cs.CliffBucket = alignCliffBucket(cls)
		out = append(out, ClassifiedSession{Session: cs, Class: cls})
	}
	return out, processes, nil
}

// QueryGroupStatsWithDetection returns exact SQL window/domain/minute/candidate stats
// with dynamic anomaly_drop / idle_recycle classification.
func (s *Store) QueryGroupStatsWithDetection(ctx context.Context, groupName string, start, end time.Time, hostExact string, cfg config.DetectionConfig) (GroupDetectionReport, error) {
	cfg = config.NormalizeDetection(cfg)
	rep := GroupDetectionReport{
		CandidateStats: make(map[string]ReliabilityAgg),
	}
	clauses, args := buildGroupWindowWhere(groupName, start, end, hostExact)

	// 1. Exact total closed count.
	if err := s.reader().QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM conn_sessions WHERE %s`, strings.Join(clauses, " AND ")), args...).Scan(&rep.ClosedCount); err != nil {
		return rep, err
	}

	// 2. Domain stats baseline (counts + rule info).
	domRows, err := s.reader().QueryContext(ctx, fmt.Sprintf(`
SELECT
	host,
	COUNT(*),
	COALESCE(MAX(CASE WHEN rule != '' THEN rule END), ''),
	COALESCE(MAX(CASE WHEN rule != '' THEN rule_payload END), '')
FROM conn_sessions
WHERE %s
GROUP BY host`, strings.Join(clauses, " AND ")), args...)
	if err != nil {
		return rep, err
	}
	domByHost := make(map[string]*GroupDomainStat)
	for domRows.Next() {
		var d GroupDomainStat
		if err := domRows.Scan(&d.Host, &d.ClosedCount, &d.LastRule, &d.LastRulePayload); err != nil {
			domRows.Close()
			return rep, err
		}
		cp := d
		domByHost[d.Host] = &cp
	}
	domErr := domRows.Err()
	domRows.Close()
	if domErr != nil {
		return rep, domErr
	}

	// 3. Per-minute drop baseline.
	minRows, err := s.reader().QueryContext(ctx, fmt.Sprintf(`
SELECT
	substr(close_ts, 1, 16) || ':00.000Z' AS minute_ts,
	COUNT(*)
FROM conn_sessions
WHERE %s
GROUP BY minute_ts
ORDER BY minute_ts ASC`, strings.Join(clauses, " AND ")), args...)
	if err != nil {
		return rep, err
	}
	minByKey := make(map[string]*GroupMinuteDrops)
	for minRows.Next() {
		var minStr string
		var m GroupMinuteDrops
		if err := minRows.Scan(&minStr, &m.DropCount); err != nil {
			minRows.Close()
			return rep, err
		}
		m.MinuteTS, _ = ParseTime(minStr)
		cp := m
		minByKey[minStr] = &cp
	}
	minErr := minRows.Err()
	minRows.Close()
	if minErr != nil {
		return rep, minErr
	}

	// 4. Candidate stats baseline by chain hop.
	longMinMS := int64(cfg.LongConnMinS) * 1000
	if longMinMS <= 0 {
		longMinMS = 60000
	}
	candClauses := []string{"cs.close_ts >= ?", "json_valid(cs.chain_json)"}
	candArgs := []any{FormatTime(start)}
	if !end.IsZero() {
		candClauses = append(candClauses, "cs.close_ts <= ?")
		candArgs = append(candArgs, FormatTime(end))
	}
	if g := strings.TrimSpace(groupName); g != "" {
		candClauses = append(candClauses, "EXISTS (SELECT 1 FROM json_each(cs.chain_json) WHERE value = ?)")
		candArgs = append(candArgs, g)
	}
	candRows, err := s.reader().QueryContext(ctx, fmt.Sprintf(`
SELECT
	hop,
	COUNT(*),
	COALESCE(SUM(CASE WHEN duration_ms >= %d THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(up_bytes), 0),
	COALESCE(SUM(down_bytes), 0)
FROM (
	SELECT DISTINCT cs.id AS sid, je.value AS hop, cs.duration_ms, cs.up_bytes, cs.down_bytes
	FROM conn_sessions cs, json_each(cs.chain_json) je
	WHERE %s AND je.value != ''
)
GROUP BY hop`, longMinMS, strings.Join(candClauses, " AND ")), candArgs...)
	if err != nil {
		return rep, err
	}
	over60ByHop := make(map[string]int64)
	longSetByHop := make(map[string]map[int64]struct{})
	anomalyOver60SetByHop := make(map[string]map[int64]struct{})
	for candRows.Next() {
		var hop string
		var count, over60, up, down int64
		if err := candRows.Scan(&hop, &count, &over60, &up, &down); err != nil {
			candRows.Close()
			return rep, err
		}
		over60ByHop[hop] = over60
		pct := 0.0
		if count > 0 {
			pct = math.Round((float64(over60)/float64(count))*1000) / 10
		}
		longPct, shortCount := computeLongConnStats(count, over60, over60)
		rep.CandidateStats[hop] = ReliabilityAgg{
			Name:                hop,
			ChainHead:           hop,
			ConnCount:           count,
			SurvivalSampleCount: count,
			Over60sSurvivalPct:  pct,
			LongConnSampleCount: over60,
			LongConnSurvivalPct: longPct,
			ShortConnCount:      shortCount,
			UpBytes:             up,
			DownBytes:           down,
		}
	}
	cErr := candRows.Err()
	candRows.Close()
	if cErr != nil {
		return rep, cErr
	}

	// 5. Dynamic classification pass over window-matching proxy sessions.
	errTS, err := s.paddedErrTimestamps(ctx, start, end, cfg.CorrelationWindowS)
	if err != nil {
		return rep, err
	}
	winCands, err := s.queryDetectionCandidateMeta(ctx, clauses, args, cfg, true)
	if err != nil {
		return rep, err
	}
	for _, cs := range winCands {
		cls := ClassifySessionClose(cs, cfg, errTS)
		switch cls.CloseReason {
		case CloseReasonAnomalyDrop:
			rep.AnomalyDropCount++
			if d, ok := domByHost[cs.Host]; ok {
				d.CliffDrops++
			}
			minKey := FormatTime(cs.CloseTS.UTC().Truncate(time.Minute))
			if m, ok := minByKey[minKey]; ok {
				m.CliffCount++
			}
			seenHop := make(map[string]struct{}, len(cs.Chain))
			for _, hop := range cs.Chain {
				if hop == "" {
					continue
				}
				if _, dup := seenHop[hop]; dup {
					continue
				}
				seenHop[hop] = struct{}{}
				if agg, ok := rep.CandidateStats[hop]; ok {
					agg.CliffDrops++
					if cs.DurationMS < longMinMS {
						if longSetByHop[hop] == nil {
							longSetByHop[hop] = make(map[int64]struct{})
						}
						longSetByHop[hop][cs.ID] = struct{}{}
					} else {
						if anomalyOver60SetByHop[hop] == nil {
							anomalyOver60SetByHop[hop] = make(map[int64]struct{})
						}
						anomalyOver60SetByHop[hop][cs.ID] = struct{}{}
					}
					rep.CandidateStats[hop] = agg
				}
			}
		case CloseReasonIdleRecycle:
			rep.IdleRecycleCount++
		}
	}
	// Recompute LongConnSampleCount & LongConnSurvivalPct:
	// denominator includes anomaly drops < longMinMS; numerator excludes anomaly drops >= longMinMS.
	for hop, agg := range rep.CandidateStats {
		extra := int64(len(longSetByHop[hop]))
		anomalyOver60 := int64(len(anomalyOver60SetByHop[hop]))
		if extra == 0 && anomalyOver60 == 0 {
			continue
		}
		over60 := over60ByHop[hop]
		survived := over60 - anomalyOver60
		if survived < 0 {
			survived = 0
		}
		longSamples := over60 + extra
		longPct, shortCount := computeLongConnStats(agg.ConnCount, survived, longSamples)
		agg.LongConnSampleCount = longSamples
		agg.LongConnSurvivalPct = longPct
		agg.ShortConnCount = shortCount
		rep.CandidateStats[hop] = agg
	}

	rep.Domains = make([]GroupDomainStat, 0, len(domByHost))
	for _, d := range domByHost {
		rep.Domains = append(rep.Domains, *d)
	}
	minKeys := make([]string, 0, len(minByKey))
	for k := range minByKey {
		minKeys = append(minKeys, k)
	}
	sort.Strings(minKeys)
	rep.MinuteDrops = make([]GroupMinuteDrops, 0, len(minKeys))
	for _, k := range minKeys {
		rep.MinuteDrops = append(rep.MinuteDrops, *minByKey[k])
	}
	return rep, nil
}

// QueryGroupClosedSessionsWithDetection returns classified recent closed sessions for scrubber marks.
func (s *Store) QueryGroupClosedSessionsWithDetection(ctx context.Context, groupName string, start, end time.Time, hostExact string, limit int, cfg config.DetectionConfig) ([]ClassifiedSession, error) {
	cfg = config.NormalizeDetection(cfg)
	rows, err := s.QueryGroupClosedSessions(ctx, groupName, start, end, hostExact, limit)
	if err != nil {
		return nil, err
	}
	errTS, err := s.paddedErrTimestamps(ctx, start, end, cfg.CorrelationWindowS)
	if err != nil {
		return nil, err
	}
	out := make([]ClassifiedSession, 0, len(rows))
	for _, cs := range rows {
		cls := ClassifySessionClose(cs, cfg, errTS)
		cs.CliffBucket = alignCliffBucket(cls)
		out = append(out, ClassifiedSession{Session: cs, Class: cls})
	}
	return out, nil
}

// QueryReliabilityWithDetection computes node reliability aligned to effective DetectionConfig.
func (s *Store) QueryReliabilityWithDetection(ctx context.Context, start, end time.Time, scope string, cfg config.DetectionConfig) ([]ReliabilityAgg, error) {
	cfg = config.NormalizeDetection(cfg)
	longMinMS := int64(cfg.LongConnMinS) * 1000
	if longMinMS <= 0 {
		longMinMS = 60000
	}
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
	COALESCE(SUM(CASE WHEN duration_ms >= %d THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(up_bytes), 0),
	COALESCE(SUM(down_bytes), 0)
FROM conn_sessions
WHERE %s
GROUP BY chain_head`, longMinMS, strings.Join(clauses, " AND "))

	rows, err := s.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	byNode := make(map[string]*ReliabilityAgg)
	over60ByNode := make(map[string]int64)
	for rows.Next() {
		var head string
		var count, over60, up, down int64
		if err := rows.Scan(&head, &count, &over60, &up, &down); err != nil {
			rows.Close()
			return nil, err
		}
		over60ByNode[head] = over60
		pct := 0.0
		if count > 0 {
			pct = math.Round((float64(over60)/float64(count))*1000) / 10
		}
		longPct, shortCount := computeLongConnStats(count, over60, over60)
		byNode[head] = &ReliabilityAgg{
			Name:                head,
			ChainHead:           head,
			ConnCount:           count,
			SurvivalSampleCount: count,
			Over60sSurvivalPct:  pct,
			LongConnSampleCount: over60,
			LongConnSurvivalPct: longPct,
			ShortConnCount:      shortCount,
			UpBytes:             up,
			DownBytes:           down,
		}
	}
	rErr := rows.Err()
	rows.Close()
	if rErr != nil {
		return nil, rErr
	}

	errTS, err := s.paddedErrTimestamps(ctx, start, end, cfg.CorrelationWindowS)
	if err != nil {
		return nil, err
	}
	winCands, err := s.queryDetectionCandidateMeta(ctx, clauses, args, cfg, false)
	if err != nil {
		return nil, err
	}
	extraLongByNode := make(map[string]int64)
	anomalyOver60ByNode := make(map[string]int64)
	for _, cs := range winCands {
		cls := ClassifySessionClose(cs, cfg, errTS)
		switch cls.CloseReason {
		case CloseReasonAnomalyDrop:
			if agg, ok := byNode[cs.ChainHead]; ok {
				agg.CliffDrops++
				agg.AnomalyDrops++
				if cs.DurationMS < longMinMS {
					extraLongByNode[cs.ChainHead]++
				} else {
					anomalyOver60ByNode[cs.ChainHead]++
				}
			}
		case CloseReasonIdleRecycle:
			if agg, ok := byNode[cs.ChainHead]; ok {
				agg.IdleRecycles++
			}
		}
	}
	for node, agg := range byNode {
		extra := extraLongByNode[node]
		anomalyOver60 := anomalyOver60ByNode[node]
		if extra == 0 && anomalyOver60 == 0 {
			continue
		}
		over60 := over60ByNode[node]
		survived := over60 - anomalyOver60
		if survived < 0 {
			survived = 0
		}
		longSamples := over60 + extra
		longPct, shortCount := computeLongConnStats(agg.ConnCount, survived, longSamples)
		agg.LongConnSampleCount = longSamples
		agg.LongConnSurvivalPct = longPct
		agg.ShortConnCount = shortCount
	}

	// Attach latency stats from proxy_health.
	delayMap, err := s.queryProxyDelayStats(ctx, start, end)
	if err != nil {
		return nil, err
	}
	applyProxyDelayStats(byNode, delayMap, scope)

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

// ResolveEffectiveDetection resolves standard defaults -> profile.Detection -> SQLite app_settings.
func (s *Store) ResolveEffectiveDetection(ctx context.Context, profileDet *config.DetectionConfig) (effective, defaults, base config.DetectionConfig, overriddenKeys []string, source string) {
	defaults = config.DefaultDetection()
	base, err := config.ResolveProfileDetection(profileDet)
	if err != nil {
		base = defaults
	}
	source = "default"
	if profileDet != nil {
		source = "profile"
	}
	effective = config.CloneDetection(base)
	if s != nil {
		raw, _, found, gerr := s.GetAppSetting(ctx, AppSettingDetectionKey)
		if gerr == nil && found && strings.TrimSpace(raw) != "" {
			var patch config.DetectionPatch
			if jerr := json.Unmarshal([]byte(raw), &patch); jerr == nil {
				if merged, merr := config.ApplyDetectionPatch(base, patch); merr == nil {
					effective = merged
					source = "ui"
				}
			}
		}
	}
	overriddenKeys = config.DetectionOverriddenKeys(base, effective)
	return effective, defaults, base, overriddenKeys, source
}
