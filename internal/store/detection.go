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

	CloseReasonNormal           = "normal"
	CloseReasonSuspectedTimeout = "suspected_timeout"
	CloseReasonIdleRecycle      = "idle_recycle"
	CloseReasonAnomalyDrop      = "anomaly_drop"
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
	AnomalyDropCount      int64
	IdleRecycleCount      int64
	SuspectedTimeoutCount int64
}

// GroupDetectionReport bundles exact window, domain, minute, and per-hop counts
// aligned to a single DetectionConfig + agy_events correlation pass.
type GroupDetectionReport struct {
	ClosedCount           int64
	AnomalyDropCount      int64
	IdleRecycleCount      int64
	SuspectedTimeoutCount int64
	Domains               []GroupDomainStat
	MinuteDrops           []GroupMinuteDrops
	AnomaliesBySecond     map[string]int64
	CandidateStats        map[string]ReliabilityAgg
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
// sorted client error/retry timestamps already scoped to the same host.
func ClassifySessionClose(cs ConnSession, cfg config.DetectionConfig, sortedErrTS []time.Time) CloseClassification {
	return classifyCloseWithEvidence(cs, config.NormalizeDetection(cfg), sortedErrTS)
}

// A retry on an unrelated host is not evidence for this connection. In
// particular, never join two unidentified hosts on their empty strings.
type hostErrors map[string][]time.Time

func classifyNormalizedClose(cs ConnSession, cfg config.DetectionConfig, events hostErrors) CloseClassification {
	var times []time.Time
	if len(events) != 0 {
		times = events[serviceHostKey(cs.Host)]
	}
	return classifyCloseWithEvidence(cs, cfg, times)
}

func classifyCloseWithEvidence(cs ConnSession, cfg config.DetectionConfig, sortedErrTS []time.Time) CloseClassification {
	if IsDirectOrRejectChain(cs.ChainHead, cs.Chain) {
		return CloseClassification{CloseReason: CloseReasonNormal}
	}
	tolMS := int64(cfg.WindowToleranceS) * 1000
	hasErr := HasCorrelatedTimestamp(cs.CloseTS, sortedErrTS, cfg.CorrelationWindowS)

	// A timing window alone cannot establish an interruption. Keep the
	// suspected signal for investigation, without penalizing connection health.
	reason := CloseReasonSuspectedTimeout
	w := matchWindowMS(cs.DurationMS, cs.IdleBeforeCloseMS, cfg.AnomalyWindowsS, tolMS, cfg.MinIdleMS)
	if w == 0 {
		reason = CloseReasonIdleRecycle
		w = matchWindowMS(cs.DurationMS, cs.IdleBeforeCloseMS, cfg.RecycleWindowsS, tolMS, cfg.MinIdleLongMS)
	}
	if w > 0 {
		if hasErr {
			reason = CloseReasonAnomalyDrop
		}
		return CloseClassification{CloseReason: reason, MatchedWindowS: w, CorrelatedError: hasErr}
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

// Load the bounded time range once per read snapshot. ORDER BY ts also
// keeps every host's individual slice sorted for the binary search.
func (s *Store) paddedErrTimestampsQ(ctx context.Context, q sqlQuerier, start, end time.Time, corrWindowS int) (hostErrors, error) {
	if corrWindowS <= 0 {
		return nil, nil
	}
	pad := time.Duration(corrWindowS) * time.Second
	query := "SELECT host, ts FROM agy_events WHERE ts >= ? AND host <> ''"
	args := []any{FormatTime(start.Add(-pad))}
	if !end.IsZero() {
		query += " AND ts <= ?"
		args = append(args, FormatTime(end.Add(pad)))
	}
	rows, err := q.QueryContext(ctx, query+" ORDER BY ts", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out hostErrors
	for rows.Next() {
		var host, raw string
		if err := rows.Scan(&host, &raw); err != nil {
			return nil, err
		}
		key := serviceHostKey(host)
		if ts, err := ParseTime(raw); err == nil && key != "" {
			if out == nil {
				out = make(hostErrors)
			}
			out[key] = append(out[key], ts)
		}
	}
	return out, rows.Err()
}

func (s *Store) queryDetectionCandidateMeta(ctx context.Context, extraClauses []string, extraArgs []any, cfg config.DetectionConfig, needChain bool) ([]ConnSession, error) {
	return s.queryDetectionCandidateMetaQ(ctx, s.reader(), extraClauses, extraArgs, cfg, needChain)
}

func (s *Store) queryDetectionCandidateMetaQ(ctx context.Context, q sqlQuerier, extraClauses []string, extraArgs []any, cfg config.DetectionConfig, needChain bool) ([]ConnSession, error) {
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

	rows, err := q.QueryContext(ctx, query, extraArgs...)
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
	return s.queryDetectionCandidatesQ(ctx, s.reader(), extraClauses, extraArgs, cfg)
}

func (s *Store) queryDetectionCandidatesQ(ctx context.Context, q sqlQuerier, extraClauses []string, extraArgs []any, cfg config.DetectionConfig) ([]ConnSession, error) {
	winCond := sqlAnyDetectionWindowCond("", cfg)
	if winCond == "0" {
		return nil, nil
	}
	clauses := append(append([]string{}, extraClauses...), winCond)
	query := fmt.Sprintf(`
SELECT id, conn_id, host, dst_ip, dst_port, network, process, rule, rule_payload,
       chain_json, chain_head, open_ts, close_ts, duration_ms, last_active_ts,
       idle_before_close_ms, up_bytes, down_bytes, cliff_bucket, is_ai_host, is_transport
FROM conn_sessions
WHERE %s
ORDER BY close_ts DESC, id DESC`, strings.Join(clauses, " AND "))
	return s.scanConnSessionsQ(ctx, q, query, extraArgs...)
}

// QueryOverviewWithDetection returns the requested window without a separate daily cutoff.
func (s *Store) QueryOverviewWithDetection(ctx context.Context, since time.Time, cfg config.DetectionConfig) (OverviewStats, error) {
	result, err := s.QueryDashboardOverview(ctx, since, since, cfg)
	return result.Window, err
}

// DashboardOverview combines two overlapping windows in one SQLite snapshot.
type DashboardOverview struct {
	Window, Today                                  OverviewStats
	TodayUpBytes, TodayDownBytes                   int64
	TodayTransportUpBytes, TodayTransportDownBytes int64
}

func (s *Store) QueryDashboardOverview(ctx context.Context, since, midnight time.Time, cfg config.DetectionConfig) (DashboardOverview, error) {
	cfg = config.NormalizeDetection(cfg)
	// Match timestamp precision in SQLite, including the inclusive boundary.
	since, midnight = since.Truncate(time.Millisecond), midnight.Truncate(time.Millisecond)
	first := since
	if midnight.Before(first) {
		first = midnight
	}
	var result DashboardOverview
	window, today := &result.Window, &result.Today
	err := s.withReadTx(ctx, func(q sqlQuerier) error {
		if err := q.QueryRowContext(ctx, `
SELECT COUNT(*) FILTER (WHERE close_ts >= ?1),
       COALESCE(MAX(duration_ms) FILTER (WHERE close_ts >= ?1 AND is_ai_host = 1), 0),
       COUNT(*) FILTER (WHERE close_ts >= ?2),
       COALESCE(MAX(duration_ms) FILTER (WHERE close_ts >= ?2 AND is_ai_host = 1), 0),
       COALESCE(SUM(up_bytes) FILTER (WHERE close_ts >= ?2 AND is_transport = 0), 0),
       COALESCE(SUM(down_bytes) FILTER (WHERE close_ts >= ?2 AND is_transport = 0), 0),
       COALESCE(SUM(up_bytes) FILTER (WHERE close_ts >= ?2 AND is_transport = 1), 0),
       COALESCE(SUM(down_bytes) FILTER (WHERE close_ts >= ?2 AND is_transport = 1), 0)
FROM conn_sessions WHERE close_ts >= ?3`, FormatTime(since), FormatTime(midnight), FormatTime(first)).Scan(
			&window.ClosedCount, &window.LongestAIDurationMS, &today.ClosedCount, &today.LongestAIDurationMS,
			&result.TodayUpBytes, &result.TodayDownBytes, &result.TodayTransportUpBytes, &result.TodayTransportDownBytes); err != nil {
			return err
		}
		if err := q.QueryRowContext(ctx, `
SELECT COUNT(*) FILTER (WHERE ts >= ?1), COUNT(*) FILTER (WHERE ts >= ?2)
FROM agy_events WHERE ts >= ?3`, FormatTime(since), FormatTime(midnight), FormatTime(first)).Scan(
			&window.AgyRetryCount, &today.AgyRetryCount); err != nil {
			return err
		}
		if window.ClosedCount == 0 && today.ClosedCount == 0 {
			return nil
		}
		cands, err := s.queryDetectionCandidateMetaQ(ctx, q, []string{"close_ts >= ?"}, []any{FormatTime(first)}, cfg, false)
		if err != nil || len(cands) == 0 {
			return err
		}
		errTS, err := s.paddedErrTimestampsQ(ctx, q, first, time.Time{}, cfg.CorrelationWindowS)
		if err != nil {
			return err
		}
		for _, cs := range cands {
			cls := classifyNormalizedClose(cs, cfg, errTS)
			if !cs.CloseTS.Before(since) {
				window.addClose(cls)
			}
			if !cs.CloseTS.Before(midnight) {
				today.addClose(cls)
			}
		}
		return nil
	})
	return result, err
}

func (st *OverviewStats) addClose(cls CloseClassification) {
	switch cls.CloseReason {
	case CloseReasonAnomalyDrop:
		st.AnomalyDropCount++
		st.CliffDropCount++
	case CloseReasonSuspectedTimeout:
		st.SuspectedTimeoutCount++
	case CloseReasonIdleRecycle:
		st.IdleRecycleCount++
	}
}

// SessionsDetectionResult wraps dynamically classified session query results.
type SessionsDetectionResult struct {
	Items                 []ClassifiedSession
	TotalCount            int64
	AnomalyDropCount      int64
	IdleRecycleCount      int64
	SuspectedTimeoutCount int64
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

	err := s.withReadTx(ctx, func(q sqlQuerier) error {
		errTS, err := s.paddedErrTimestampsQ(ctx, q, f.Since, time.Time{}, cfg.CorrelationWindowS)
		if err != nil {
			return err
		}

		var cands []ConnSession
		if f.CliffOnly {
			cands, err = s.queryDetectionCandidatesQ(ctx, q, baseClauses, baseArgs, cfg)
		} else {
			cands, err = s.queryDetectionCandidateMetaQ(ctx, q, baseClauses, baseArgs, cfg, false)
		}
		if err != nil {
			return err
		}
		anomalyItems := make([]ClassifiedSession, 0)
		for _, cs := range cands {
			cls := classifyNormalizedClose(cs, cfg, errTS)
			cs.CliffBucket = alignCliffBucket(cls)
			switch cls.CloseReason {
			case CloseReasonAnomalyDrop:
				res.AnomalyDropCount++
				if f.CliffOnly && len(anomalyItems) < limit {
					anomalyItems = append(anomalyItems, ClassifiedSession{Session: cs, Class: cls})
				}
			case CloseReasonSuspectedTimeout:
				res.SuspectedTimeoutCount++
			case CloseReasonIdleRecycle:
				res.IdleRecycleCount++
			}
		}

		if f.CliffOnly {
			res.TotalCount = res.AnomalyDropCount
			res.Items = anomalyItems
			return nil
		}

		totalCount, err := s.querySessionsCountQ(ctx, q, baseFilter)
		if err != nil {
			return err
		}
		res.TotalCount = totalCount

		rows, err := s.querySessionsQ(ctx, q, baseFilter)
		if err != nil {
			return err
		}
		res.Items = make([]ClassifiedSession, 0, len(rows))
		for _, cs := range rows {
			cls := classifyNormalizedClose(cs, cfg, errTS)
			cs.CliffBucket = alignCliffBucket(cls)
			res.Items = append(res.Items, ClassifiedSession{Session: cs, Class: cls})
		}
		return nil
	})
	return res, err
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
	var bins []HistogramBin
	clauses := []string{"close_ts >= ?"}
	args := []any{FormatTime(since)}
	if h := strings.TrimSpace(host); h != "" {
		like := "%" + strings.ToLower(h) + "%"
		clauses = append(clauses, "LOWER(host) LIKE ?")
		args = append(args, like)
	}
	clauses = appendScopeClause(clauses, scope)

	err := s.withReadTx(ctx, func(q sqlQuerier) error {
		var err error
		bins, err = s.queryHistogramWithScopeQ(ctx, q, since, host, scope)
		if err != nil {
			return err
		}
		for i := range bins {
			kind := classifyHistogramBand(bins[i].MinS, bins[i].MaxS, cfg)
			bins[i].BandKind = kind
			bins[i].CliffDanger = kind == "anomaly"
		}

		errTS, err := s.paddedErrTimestampsQ(ctx, q, since, time.Time{}, cfg.CorrelationWindowS)
		if err != nil {
			return err
		}
		cands, err := s.queryDetectionCandidateMetaQ(ctx, q, clauses, args, cfg, false)
		if err != nil {
			return err
		}
		for _, cs := range cands {
			cls := classifyNormalizedClose(cs, cfg, errTS)
			idx := histogramBinIndex(cs.DurationMS)
			switch cls.CloseReason {
			case CloseReasonAnomalyDrop:
				bins[idx].AnomalyCount++
			case CloseReasonSuspectedTimeout:
				bins[idx].SuspectedTimeoutCount++
			case CloseReasonIdleRecycle:
				bins[idx].RecycleCount++
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return bins, nil
}

// QueryTimelineDropsWithDetection returns dynamically classified conn_drop rows
// for GET /api/timeline (including suspected timeouts and idle recycles).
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
       idle_before_close_ms, up_bytes, down_bytes, cliff_bucket, is_ai_host, is_transport
FROM conn_sessions
WHERE %s
ORDER BY close_ts DESC, id DESC
LIMIT ?`, strings.Join(rowClauses, " AND "))

	var (
		processes []string
		out       []ClassifiedSession
	)
	err := s.withReadTx(ctx, func(q sqlQuerier) error {
		// Collect unique basenames before applying process filter so dropdown options stay intact.
		procRows, err := q.QueryContext(ctx, fmt.Sprintf(`SELECT DISTINCT process FROM conn_sessions WHERE %s AND process != ''`, strings.Join(baseClauses, " AND ")), baseArgs...)
		if err != nil {
			return err
		}
		seenProc := make(map[string]string)
		for procRows.Next() {
			var raw string
			if err := procRows.Scan(&raw); err != nil {
				procRows.Close()
				return err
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
			return procErr
		}
		processes = make([]string, 0, len(seenProc))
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

		rows, err := s.scanConnSessionsQ(ctx, q, query, rowArgs...)
		if err != nil {
			return err
		}
		errTS, err := s.paddedErrTimestampsQ(ctx, q, f.Since, time.Time{}, cfg.CorrelationWindowS)
		if err != nil {
			return err
		}
		out = make([]ClassifiedSession, 0, len(rows))
		for _, cs := range rows {
			cls := classifyNormalizedClose(cs, cfg, errTS)
			cs.CliffBucket = alignCliffBucket(cls)
			out = append(out, ClassifiedSession{Session: cs, Class: cls})
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return out, processes, nil
}

func chainContainsExact(chain []string, target string) bool {
	for _, h := range chain {
		if h == target {
			return true
		}
	}
	return false
}

// QueryGroupStatsWithDetection returns exact SQL window/domain/minute/candidate stats
// with dynamic close classification in a single snapshot scan.
func (s *Store) QueryGroupStatsWithDetection(ctx context.Context, groupName string, start, end time.Time, hostExact string, cfg config.DetectionConfig) (GroupDetectionReport, error) {
	cfg = config.NormalizeDetection(cfg)
	rep := GroupDetectionReport{
		CandidateStats: make(map[string]ReliabilityAgg),
	}
	g := strings.TrimSpace(groupName)
	longMinMS := int64(cfg.LongConnMinS) * 1000
	if longMinMS <= 0 {
		longMinMS = 60000
	}

	clauses := []string{"close_ts >= ?"}
	args := []any{FormatTime(start)}
	if !end.IsZero() {
		clauses = append(clauses, "close_ts <= ?")
		args = append(args, FormatTime(end))
	}
	// CandidateStats intentionally ignores hostExact; only restrict in SQL when no candidate breakdown is needed.
	query := fmt.Sprintf(`
SELECT id, host, rule, rule_payload, chain_json, chain_head, close_ts, duration_ms, idle_before_close_ms, up_bytes, down_bytes
FROM conn_sessions
WHERE %s`, strings.Join(clauses, " AND "))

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

		domByHost := make(map[string]*GroupDomainStat)
		minByKey := make(map[string]*GroupMinuteDrops)
		over60ByHop := make(map[string]int64)
		extraLongByHop := make(map[string]int64)
		anomalyOver60ByHop := make(map[string]int64)

		for rows.Next() {
			var (
				cs                                   ConnSession
				rule, rulePayload, chainJSON, closeS string
			)
			if err := rows.Scan(
				&cs.ID, &cs.Host, &rule, &rulePayload, &chainJSON, &cs.ChainHead,
				&closeS, &cs.DurationMS, &cs.IdleBeforeCloseMS, &cs.UpBytes, &cs.DownBytes,
			); err != nil {
				return err
			}
			validJSON := json.Unmarshal([]byte(chainJSON), &cs.Chain) == nil
			if !validJSON {
				if g != "" {
					continue
				}
				cs.Chain = nil
			}
			if g != "" && !chainContainsExact(cs.Chain, g) {
				continue
			}
			cs.CloseTS, _ = ParseTime(closeS)

			hostMatches := hostExact == "" || cs.Host == hostExact
			var cls CloseClassification
			if hostMatches {
				cls = classifyNormalizedClose(cs, cfg, errTS)
				rep.ClosedCount++
				d := domByHost[cs.Host]
				if d == nil {
					d = &GroupDomainStat{Host: cs.Host}
					domByHost[cs.Host] = d
				}
				d.ClosedCount++
				if rule != "" {
					if rule > d.LastRule {
						d.LastRule = rule
					}
					if rulePayload > d.LastRulePayload {
						d.LastRulePayload = rulePayload
					}
				}

				minKey := ""
				if len(closeS) >= 16 {
					minKey = closeS[:16] + ":00.000Z"
				} else if !cs.CloseTS.IsZero() {
					minKey = FormatTime(cs.CloseTS.UTC().Truncate(time.Minute))
				}
				m := minByKey[minKey]
				if m == nil {
					mt, _ := ParseTime(minKey)
					m = &GroupMinuteDrops{MinuteTS: mt}
					minByKey[minKey] = m
				}
				m.DropCount++

				switch cls.CloseReason {
				case CloseReasonAnomalyDrop:
					rep.AnomalyDropCount++
					d.CliffDrops++
					m.CliffCount++
					// Only the live strip uses second-resolution data. Keep its
					// evidence independent of the capped, recent scrubber marks.
					if !end.IsZero() && end.Sub(start) <= 15*time.Minute {
						if rep.AnomaliesBySecond == nil {
							rep.AnomaliesBySecond = make(map[string]int64)
						}
						rep.AnomaliesBySecond[FormatTime(cs.CloseTS.Truncate(time.Second))]++
					}
				case CloseReasonSuspectedTimeout:
					rep.SuspectedTimeoutCount++
				case CloseReasonIdleRecycle:
					rep.IdleRecycleCount++
				}
			}

			if validJSON && len(cs.Chain) > 0 {
				var hopBuf [8]string
				seenSmall := hopBuf[:0]
				var seenMap map[string]struct{}
				for _, hop := range cs.Chain {
					if hop == "" {
						continue
					}
					if seenMap != nil {
						if _, dup := seenMap[hop]; dup {
							continue
						}
						seenMap[hop] = struct{}{}
					} else {
						dup := false
						for _, prev := range seenSmall {
							if prev == hop {
								dup = true
								break
							}
						}
						if dup {
							continue
						}
						if len(seenSmall) < len(hopBuf) {
							seenSmall = append(seenSmall, hop)
						} else {
							seenMap = make(map[string]struct{}, len(cs.Chain))
							for _, prev := range seenSmall {
								seenMap[prev] = struct{}{}
							}
							seenMap[hop] = struct{}{}
						}
					}

					agg := rep.CandidateStats[hop]
					if agg.Name == "" {
						agg.Name = hop
						agg.ChainHead = hop
					}
					agg.ConnCount++
					agg.SurvivalSampleCount++
					agg.UpBytes += cs.UpBytes
					agg.DownBytes += cs.DownBytes
					if cs.DurationMS >= longMinMS {
						over60ByHop[hop]++
					}
					if hostMatches && cls.CloseReason == CloseReasonSuspectedTimeout {
						agg.SuspectedTimeouts++
					}
					if hostMatches && cls.CloseReason == CloseReasonAnomalyDrop {
						agg.CliffDrops++
						if cs.DurationMS < longMinMS {
							extraLongByHop[hop]++
						} else {
							anomalyOver60ByHop[hop]++
						}
					}
					rep.CandidateStats[hop] = agg
				}
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}

		for hop, agg := range rep.CandidateStats {
			over60 := over60ByHop[hop]
			if agg.ConnCount > 0 {
				agg.Over60sSurvivalPct = math.Round((float64(over60)/float64(agg.ConnCount))*1000) / 10
			}
			extra := extraLongByHop[hop]
			anomalyOver60 := anomalyOver60ByHop[hop]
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
		return nil
	})
	return rep, err
}

// QueryGroupClosedSessionsWithDetection returns classified recent closed sessions for scrubber marks.
func (s *Store) QueryGroupClosedSessionsWithDetection(ctx context.Context, groupName string, start, end time.Time, hostExact string, limit int, cfg config.DetectionConfig) ([]ClassifiedSession, error) {
	cfg = config.NormalizeDetection(cfg)
	var out []ClassifiedSession
	err := s.withReadTx(ctx, func(q sqlQuerier) error {
		rows, err := s.queryGroupClosedSessionsQ(ctx, q, groupName, start, end, hostExact, limit)
		if err != nil {
			return err
		}
		errTS, err := s.paddedErrTimestampsQ(ctx, q, start, end, cfg.CorrelationWindowS)
		if err != nil {
			return err
		}
		out = make([]ClassifiedSession, 0, len(rows))
		for _, cs := range rows {
			cls := classifyNormalizedClose(cs, cfg, errTS)
			cs.CliffBucket = alignCliffBucket(cls)
			out = append(out, ClassifiedSession{Session: cs, Class: cls})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// QueryReliabilityWithDetection computes node reliability aligned to effective DetectionConfig.
func (s *Store) QueryReliabilityWithDetection(ctx context.Context, start, end time.Time, scope string, cfg config.DetectionConfig) ([]ReliabilityAgg, error) {
	return s.queryReliabilityWithDetection(ctx, start, end, scope, cfg, nil)
}

// QueryRoutingFallback returns session statistics for inactive candidates with
// no group-scoped samples. Routing reads live delay separately, so this skips
// the all-node proxy_health scan and P95 calculation.
func (s *Store) QueryRoutingFallback(ctx context.Context, start, end time.Time, names []string, cfg config.DetectionConfig) ([]ReliabilityAgg, error) {
	if len(names) == 0 {
		return nil, nil
	}
	return s.queryReliabilityWithDetection(ctx, start, end, "all", cfg, names)
}

func (s *Store) queryReliabilityWithDetection(ctx context.Context, start, end time.Time, scope string, cfg config.DetectionConfig, fallbackNames []string) ([]ReliabilityAgg, error) {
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

	if fallbackNames != nil {
		// One bind parameter even for subscriptions with thousands of nodes.
		nodes, err := json.Marshal(fallbackNames)
		if err != nil {
			return nil, err
		}
		clauses = append(clauses, "chain_head IN (SELECT value FROM json_each(?))")
		args = append(args, string(nodes))
	}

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

	byNode := make(map[string]*ReliabilityAgg)
	if err := s.withReadTx(ctx, func(q sqlQuerier) error {
		rows, err := q.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		over60ByNode := make(map[string]int64)
		for rows.Next() {
			var head string
			var count, over60, up, down int64
			if err := rows.Scan(&head, &count, &over60, &up, &down); err != nil {
				rows.Close()
				return err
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
			return rErr
		}
		if fallbackNames != nil && len(byNode) == 0 {
			return nil
		}

		errTS, err := s.paddedErrTimestampsQ(ctx, q, start, end, cfg.CorrelationWindowS)
		if err != nil {
			return err
		}
		winCands, err := s.queryDetectionCandidateMetaQ(ctx, q, clauses, args, cfg, false)
		if err != nil {
			return err
		}
		extraLongByNode := make(map[string]int64)
		anomalyOver60ByNode := make(map[string]int64)
		for _, cs := range winCands {
			cls := classifyNormalizedClose(cs, cfg, errTS)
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
			case CloseReasonSuspectedTimeout:
				if agg, ok := byNode[cs.ChainHead]; ok {
					agg.SuspectedTimeouts++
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

		if fallbackNames != nil {
			return nil
		}
		// Attach latency stats from proxy_health.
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
