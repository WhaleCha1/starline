package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"starline/internal/redact"
)

const (
	MaxSystemLogRows                 = 50000
	retentionDeleteBatchSize         = 2000
	retentionIncrementalVacuumPages  = 2048
	retentionIncrementalVacuumSteps  = 16
	retentionBatchYield              = 5 * time.Millisecond
)

// ControlAuditRecord logs every mutating control action (including dry_run).
type ControlAuditRecord struct {
	ID         int64
	TS         time.Time
	TraceID    string
	Actor      string // "ui" | "cli" | "system"
	Action     string
	Target     string
	BeforeJSON string
	AfterJSON  string
	Result     string // "ok" | "err" | "dry_run"
	ElapsedMS  int64
	ErrorMsg   string
}

// SystemLogRecord persists warn/error entries and system lifecycle info events.
type SystemLogRecord struct {
	ID         int64
	TS         time.Time
	Source     string // "collector" | "mihomo" | "system" | "probe" | "audit"
	Level      string // "debug" | "info" | "warn" | "error"
	TraceID    string
	ConnID     string
	GroupName  string
	Message    string
	FieldsJSON string
}

// SystemLogFilter filters persisted system_logs queries.
type SystemLogFilter struct {
	Since     time.Time
	Source    string
	Level     string
	Query     string
	ConnID    string
	GroupName string
	SinceID   int64
	Limit     int
}

// ActivityBucket stores 60s aggregated activity metrics for a group (or "__all__").
type ActivityBucket struct {
	BucketTS         time.Time
	GroupName        string
	UpDelta          int64
	DownDelta        int64
	IdleMSMax        int64
	DropCount        int64
	CliffCount       int64
	DominantTailNode string
}

// RetentionReport summarizes rows removed by CleanupRetention.
type RetentionReport struct {
	ConnSessions    int64
	ActivityBuckets int64
	AgyEvents       int64
	ProxyHealth     int64
	ProxySwitches   int64
	SystemLogs      int64
	ControlAudit    int64
	IdleProbes      int64
}

func (s *Store) migratePhase1(ctx context.Context, tx *sql.Tx) error {
	schema := `
CREATE TABLE IF NOT EXISTS control_audit (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	ts TEXT NOT NULL,
	trace_id TEXT NOT NULL DEFAULT '',
	actor TEXT NOT NULL DEFAULT 'ui',
	action TEXT NOT NULL,
	target TEXT NOT NULL DEFAULT '',
	before_json TEXT NOT NULL DEFAULT '',
	after_json TEXT NOT NULL DEFAULT '',
	result TEXT NOT NULL DEFAULT 'ok',
	elapsed_ms INTEGER NOT NULL DEFAULT 0,
	error_msg TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_control_audit_ts ON control_audit(ts DESC);
CREATE INDEX IF NOT EXISTS idx_control_audit_action ON control_audit(action, ts DESC);

CREATE TABLE IF NOT EXISTS system_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	ts TEXT NOT NULL,
	source TEXT NOT NULL DEFAULT 'system',
	level TEXT NOT NULL DEFAULT 'info',
	trace_id TEXT NOT NULL DEFAULT '',
	conn_id TEXT NOT NULL DEFAULT '',
	group_name TEXT NOT NULL DEFAULT '',
	message TEXT NOT NULL DEFAULT '',
	fields_json TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS idx_system_logs_ts ON system_logs(ts DESC);
CREATE INDEX IF NOT EXISTS idx_system_logs_source_level ON system_logs(source, level, ts DESC);

CREATE TABLE IF NOT EXISTS activity_buckets (
	bucket_ts TEXT NOT NULL,
	group_name TEXT NOT NULL,
	up_delta INTEGER NOT NULL DEFAULT 0,
	down_delta INTEGER NOT NULL DEFAULT 0,
	idle_ms_max INTEGER NOT NULL DEFAULT 0,
	drop_count INTEGER NOT NULL DEFAULT 0,
	cliff_count INTEGER NOT NULL DEFAULT 0,
	dominant_tail_node TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (bucket_ts, group_name)
);
CREATE INDEX IF NOT EXISTS idx_activity_buckets_group_ts ON activity_buckets(group_name, bucket_ts DESC);

CREATE TABLE IF NOT EXISTS app_settings (
	key TEXT PRIMARY KEY,
	value_json TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
`
	if _, err := tx.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("migrate phase1 tables: %w", err)
	}
	if err := s.ensureColumn(ctx, tx, "proxy_switches", "source", "TEXT NOT NULL DEFAULT 'poller'"); err != nil {
		return err
	}
	if err := s.ensureColumn(ctx, tx, "idle_probes", "phases_json", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	return nil
}

func (s *Store) ensureColumn(ctx context.Context, tx *sql.Tx, table, column, definition string) error {
	rows, err := tx.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return fmt.Errorf("inspect table %s: %w", table, err)
	}

	found := false
	for rows.Next() {
		var cid int
		var name, ctype string
		var notNull int
		var dflt any
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk); err != nil {
			_ = rows.Close()
			return err
		}
		if strings.EqualFold(name, column) {
			found = true
			break
		}
	}
	rowErr := rows.Err()
	_ = rows.Close()
	if rowErr != nil {
		return rowErr
	}
	if found {
		return nil
	}
	_, err = tx.ExecContext(ctx, fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, definition))
	if err != nil {
		return fmt.Errorf("add column %s.%s: %w", table, column, err)
	}
	return nil
}

func (s *Store) InsertControlAudit(ctx context.Context, r ControlAuditRecord) (int64, error) {
	ts := r.TS
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	actor := strings.TrimSpace(r.Actor)
	if actor == "" {
		actor = "ui"
	}
	result := strings.TrimSpace(r.Result)
	if result == "" {
		result = "ok"
	}
	res, err := s.db.ExecContext(ctx, `
INSERT INTO control_audit (ts, trace_id, actor, action, target, before_json, after_json, result, elapsed_ms, error_msg)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		FormatTime(ts),
		redact.Text(r.TraceID),
		actor,
		r.Action,
		redact.Text(r.Target),
		redact.Text(r.BeforeJSON),
		redact.Text(r.AfterJSON),
		result,
		r.ElapsedMS,
		redact.Text(r.ErrorMsg),
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) QueryControlAudit(ctx context.Context, since time.Time, action string, limit int) ([]ControlAuditRecord, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	clauses := []string{"ts >= ?"}
	args := []any{FormatTime(since)}
	if a := strings.TrimSpace(action); a != "" {
		clauses = append(clauses, "action = ?")
		args = append(args, a)
	}
	args = append(args, limit)
	query := fmt.Sprintf(`
SELECT id, ts, trace_id, actor, action, target, before_json, after_json, result, elapsed_ms, error_msg
FROM control_audit
WHERE %s
ORDER BY ts DESC, id DESC
LIMIT ?`, strings.Join(clauses, " AND "))

	rows, err := s.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]ControlAuditRecord, 0)
	for rows.Next() {
		var r ControlAuditRecord
		var tsStr string
		if err := rows.Scan(&r.ID, &tsStr, &r.TraceID, &r.Actor, &r.Action, &r.Target, &r.BeforeJSON, &r.AfterJSON, &r.Result, &r.ElapsedMS, &r.ErrorMsg); err != nil {
			return nil, err
		}
		r.TS, _ = ParseTime(tsStr)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) InsertSystemLog(ctx context.Context, r SystemLogRecord) (int64, error) {
	ts := r.TS
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	fieldsJSON := r.FieldsJSON
	if fieldsJSON == "" {
		fieldsJSON = "{}"
	}
	res, err := s.db.ExecContext(ctx, `
INSERT INTO system_logs (ts, source, level, trace_id, conn_id, group_name, message, fields_json)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		FormatTime(ts),
		strings.ToLower(strings.TrimSpace(r.Source)),
		strings.ToLower(strings.TrimSpace(r.Level)),
		redact.Text(r.TraceID),
		r.ConnID,
		redact.Text(r.GroupName),
		redact.Text(r.Message),
		redact.Text(fieldsJSON),
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) InsertSystemLogsBatch(ctx context.Context, recs []SystemLogRecord) error {
	if len(recs) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO system_logs (ts, source, level, trace_id, conn_id, group_name, message, fields_json)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, r := range recs {
		ts := r.TS
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		fieldsJSON := r.FieldsJSON
		if fieldsJSON == "" {
			fieldsJSON = "{}"
		}
		if _, err := stmt.ExecContext(
			ctx,
			FormatTime(ts),
			strings.ToLower(strings.TrimSpace(r.Source)),
			strings.ToLower(strings.TrimSpace(r.Level)),
			redact.Text(r.TraceID),
			r.ConnID,
			redact.Text(r.GroupName),
			redact.Text(r.Message),
			redact.Text(fieldsJSON),
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) QuerySystemLogs(ctx context.Context, f SystemLogFilter) ([]SystemLogRecord, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	clauses := []string{"1=1"}
	args := make([]any, 0, 8)
	if !f.Since.IsZero() {
		clauses = append(clauses, "ts >= ?")
		args = append(args, FormatTime(f.Since))
	}
	if src := strings.ToLower(strings.TrimSpace(f.Source)); src != "" && src != "all" {
		clauses = append(clauses, "source = ?")
		args = append(args, src)
	}
	if lvl := strings.ToLower(strings.TrimSpace(f.Level)); lvl != "" && lvl != "all" {
		switch lvl {
		case "error":
			clauses = append(clauses, "level = 'error'")
		case "warn", "warning":
			clauses = append(clauses, "level IN ('warn', 'warning', 'error')")
		case "info":
			clauses = append(clauses, "level IN ('info', 'warn', 'warning', 'error')")
		}
	}
	if cid := strings.TrimSpace(f.ConnID); cid != "" {
		clauses = append(clauses, "conn_id = ?")
		args = append(args, cid)
	}
	if g := strings.TrimSpace(f.GroupName); g != "" {
		clauses = append(clauses, "group_name = ?")
		args = append(args, g)
	}
	if f.SinceID > 0 {
		clauses = append(clauses, "id > ?")
		args = append(args, f.SinceID)
	}
	if q := strings.ToLower(strings.TrimSpace(f.Query)); q != "" {
		like := "%" + q + "%"
		clauses = append(clauses, "(LOWER(message) LIKE ? OR LOWER(group_name) LIKE ? OR LOWER(trace_id) LIKE ?)")
		args = append(args, like, like, like)
	}
	args = append(args, limit)
	query := fmt.Sprintf(`
SELECT id, ts, source, level, trace_id, conn_id, group_name, message, fields_json
FROM system_logs
WHERE %s
ORDER BY id DESC
LIMIT ?`, strings.Join(clauses, " AND "))

	rows, err := s.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]SystemLogRecord, 0)
	for rows.Next() {
		var r SystemLogRecord
		var tsStr string
		if err := rows.Scan(&r.ID, &tsStr, &r.Source, &r.Level, &r.TraceID, &r.ConnID, &r.GroupName, &r.Message, &r.FieldsJSON); err != nil {
			return nil, err
		}
		r.TS, _ = ParseTime(tsStr)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) UpsertActivityBuckets(ctx context.Context, buckets []ActivityBucket) error {
	if len(buckets) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO activity_buckets (
	bucket_ts, group_name, up_delta, down_delta, idle_ms_max, drop_count, cliff_count, dominant_tail_node
) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(bucket_ts, group_name) DO UPDATE SET
	up_delta = activity_buckets.up_delta + excluded.up_delta,
	down_delta = activity_buckets.down_delta + excluded.down_delta,
	idle_ms_max = MAX(activity_buckets.idle_ms_max, excluded.idle_ms_max),
	drop_count = activity_buckets.drop_count + excluded.drop_count,
	cliff_count = activity_buckets.cliff_count + excluded.cliff_count,
	dominant_tail_node = CASE WHEN excluded.dominant_tail_node != '' THEN excluded.dominant_tail_node ELSE activity_buckets.dominant_tail_node END`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, b := range buckets {
		if _, err := stmt.ExecContext(
			ctx,
			FormatTime(b.BucketTS.UTC().Truncate(time.Minute)),
			b.GroupName,
			b.UpDelta,
			b.DownDelta,
			b.IdleMSMax,
			b.DropCount,
			b.CliffCount,
			b.DominantTailNode,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) QueryActivityBuckets(ctx context.Context, groupName string, start, end time.Time) ([]ActivityBucket, error) {
	if strings.TrimSpace(groupName) == "" {
		groupName = "__all__"
	}
	rows, err := s.reader().QueryContext(ctx, `
SELECT bucket_ts, group_name, up_delta, down_delta, idle_ms_max, drop_count, cliff_count, dominant_tail_node
FROM activity_buckets
WHERE group_name = ? AND bucket_ts >= ? AND bucket_ts <= ?
ORDER BY bucket_ts ASC`, groupName, FormatTime(start), FormatTime(end))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]ActivityBucket, 0)
	for rows.Next() {
		var b ActivityBucket
		var tsStr string
		if err := rows.Scan(&tsStr, &b.GroupName, &b.UpDelta, &b.DownDelta, &b.IdleMSMax, &b.DropCount, &b.CliffCount, &b.DominantTailNode); err != nil {
			return nil, err
		}
		b.BucketTS, _ = ParseTime(tsStr)
		out = append(out, b)
	}
	return out, rows.Err()
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (s *Store) deleteBatched(ctx context.Context, table, whereClause string, args ...any) (int64, error) {
	query := fmt.Sprintf(`DELETE FROM %s WHERE rowid IN (SELECT rowid FROM %s WHERE %s LIMIT ?)`, table, table, whereClause)
	batchArgs := make([]any, 0, len(args)+1)
	batchArgs = append(batchArgs, args...)
	batchArgs = append(batchArgs, retentionDeleteBatchSize)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		res, err := s.db.ExecContext(ctx, query, batchArgs...)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
		if n == 0 || n < int64(retentionDeleteBatchSize) {
			break
		}
		// Briefly yield the sole writer connection so live telemetry inserts are not starved.
		if err := sleepWithContext(ctx, retentionBatchYield); err != nil {
			return total, err
		}
	}
	return total, nil
}

// CleanupRetention enforces retention windows per PHASE1_DESIGN §7 using bounded
// batched deletes to avoid long write locks:
// conn_sessions/activity_buckets/agy_events: 30d; proxy_health: 14d;
// system_logs: 7d and 50k rows max; proxy_switches/control_audit/idle_probes: 90d.
func (s *Store) CleanupRetention(ctx context.Context, now time.Time) (RetentionReport, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var rep RetentionReport

	d30 := FormatTime(now.AddDate(0, 0, -RetentionSessionsDays))
	d14 := FormatTime(now.AddDate(0, 0, -RetentionHealthDays))
	d7 := FormatTime(now.AddDate(0, 0, -RetentionLogsDays))
	d90 := FormatTime(now.AddDate(0, 0, -RetentionAuditDays))
	dSwitch := FormatTime(now.AddDate(0, 0, -RetentionSwitchesDays))

	var err error
	if rep.ConnSessions, err = s.deleteBatched(ctx, "conn_sessions", "close_ts < ?", d30); err != nil {
		return rep, err
	}
	if rep.ActivityBuckets, err = s.deleteBatched(ctx, "activity_buckets", "bucket_ts < ?", d30); err != nil {
		return rep, err
	}
	if rep.AgyEvents, err = s.deleteBatched(ctx, "agy_events", "ts < ?", d30); err != nil {
		return rep, err
	}
	if rep.ProxyHealth, err = s.deleteBatched(ctx, "proxy_health", "ts < ?", d14); err != nil {
		return rep, err
	}
	if rep.ProxySwitches, err = s.deleteBatched(ctx, "proxy_switches", "ts < ?", dSwitch); err != nil {
		return rep, err
	}
	nAge, err := s.deleteBatched(ctx, "system_logs", "ts < ?", d7)
	if err != nil {
		return rep, err
	}
	rep.SystemLogs = nAge

	var cutoffID int64
	capErr := s.db.QueryRowContext(ctx, `SELECT id FROM system_logs ORDER BY id DESC LIMIT 1 OFFSET ?`, MaxSystemLogRows).Scan(&cutoffID)
	if capErr != nil && !errors.Is(capErr, sql.ErrNoRows) {
		return rep, capErr
	}
	if capErr == nil {
		nCap, err := s.deleteBatched(ctx, "system_logs", "id <= ?", cutoffID)
		if err != nil {
			return rep, err
		}
		rep.SystemLogs += nCap
	}

	if rep.ControlAudit, err = s.deleteBatched(ctx, "control_audit", "ts < ?", d90); err != nil {
		return rep, err
	}
	if rep.IdleProbes, err = s.deleteBatched(ctx, "idle_probes", "started_at < ?", d90); err != nil {
		return rep, err
	}
	totalDeleted := rep.ConnSessions + rep.ActivityBuckets + rep.AgyEvents +
		rep.ProxyHealth + rep.ProxySwitches + rep.SystemLogs + rep.ControlAudit + rep.IdleProbes
	if totalDeleted > 0 {
		s.incrementalVacuumBestEffort(ctx, retentionIncrementalVacuumPages)
	}
	return rep, nil
}

func (s *Store) incrementalVacuumBestEffort(ctx context.Context, maxPages int) {
	if maxPages <= 0 || ctx.Err() != nil {
		return
	}
	var autoVac int
	if err := s.db.QueryRowContext(ctx, "PRAGMA auto_vacuum").Scan(&autoVac); err != nil || autoVac != 2 {
		// Older DBs without auto_vacuum=INCREMENTAL (2) cannot reclaim pages incrementally.
		return
	}
	// Drain result rows because SQLite/modernc steps OP_IncrVacuum once per row;
	// ExecContext would stop after reclaiming only a single page.
	for step := 0; step < retentionIncrementalVacuumSteps; step++ {
		if ctx.Err() != nil {
			return
		}
		var freelist int
		if err := s.db.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&freelist); err != nil || freelist <= 0 {
			return
		}
		rows, err := s.db.QueryContext(ctx, fmt.Sprintf("PRAGMA incremental_vacuum(%d)", maxPages))
		if err != nil {
			return
		}
		for rows.Next() {
		}
		_ = rows.Close()
		var after int
		if err := s.db.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&after); err != nil || after <= 0 || after >= freelist {
			return
		}
		if step+1 < retentionIncrementalVacuumSteps {
			if err := sleepWithContext(ctx, retentionBatchYield); err != nil {
				return
			}
		}
	}
}
