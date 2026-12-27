package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// TimeFormat is fixed-width UTC RFC3339 with millisecond precision so SQL string
// ordering matches chronological ordering exactly.
const TimeFormat = "2006-01-02T15:04:05.000Z"

func FormatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(TimeFormat)
}

func ParseTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, errors.New("empty timestamp")
	}
	if t, err := time.Parse(TimeFormat, s); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339Nano, s)
}

// CurrentSchemaVersion is the SQLite PRAGMA user_version managed by this binary.
const CurrentSchemaVersion = 7

// Retention policy constants (days).
const (
	RetentionSessionsDays = 30
	RetentionHealthDays   = 14
	RetentionLogsDays     = 7
	RetentionAuditDays    = 90
	RetentionSwitchesDays = 90
)

// ClassifyCliffBucket returns the raw duration-window cliff label for a connection duration.
// Prefer ClassifyTrueCliffBucket / IsTrueCliffDrop to exclude DIRECT/REJECT and non-idle closes.
func ClassifyCliffBucket(durationMS int64) string {
	s := float64(durationMS) / 1000.0
	switch {
	case s >= 55 && s < 65:
		return "59s"
	case s >= 85 && s < 95:
		return "89s"
	case s >= 115 && s < 125:
		return "119s"
	case s >= 175 && s < 185:
		return "179s"
	default:
		return ""
	}
}

// IsDirectOrRejectHead reports whether chainHead represents a non-proxied
// terminal hop (DIRECT, REJECT, REJECT-DROP, PASS, or empty).
func IsDirectOrRejectHead(chainHead string) bool {
	h := strings.ToUpper(strings.TrimSpace(chainHead))
	return h == "" || h == "DIRECT" || h == "REJECT" || h == "REJECT-DROP" || h == "PASS"
}

// IsDirectOrRejectChain reports whether a connection did not traverse a real proxy hop.
func IsDirectOrRejectChain(chainHead string, chain []string) bool {
	h := strings.TrimSpace(chainHead)
	if h == "" && len(chain) > 0 {
		h = strings.TrimSpace(chain[0])
	}
	return IsDirectOrRejectHead(h)
}

// ClassifyTrueCliffBucket returns the cliff label only when:
// (a) the connection traversed a real proxy hop (not DIRECT/REJECT/empty),
// (b) idle_before_close_ms >= 40000 for 59s or >= 45000 for 89s/119s/179s, AND
// (c) duration_ms falls in the cliff window (55-65s, 85-95s, 115-125s, 175-185s).
func ClassifyTrueCliffBucket(durationMS, idleBeforeCloseMS int64, chainHead string, chain []string) string {
	if IsDirectOrRejectChain(chainHead, chain) {
		return ""
	}
	bucket := ClassifyCliffBucket(durationMS)
	switch bucket {
	case "59s":
		if idleBeforeCloseMS >= 40000 {
			return bucket
		}
	case "89s", "119s", "179s":
		if idleBeforeCloseMS >= 45000 {
			return bucket
		}
	}
	return ""
}

// IsTrueCliffDrop reports whether a connection matches the true idle-cliff criteria.
func IsTrueCliffDrop(durationMS, idleBeforeCloseMS int64, chainHead string, chain []string) bool {
	return ClassifyTrueCliffBucket(durationMS, idleBeforeCloseMS, chainHead, chain) != ""
}

func sqlProxyHopCond(alias string) string {
	col := "chain_head"
	if alias != "" {
		col = alias + ".chain_head"
	}
	return fmt.Sprintf("UPPER(TRIM(%s)) NOT IN ('', 'DIRECT', 'REJECT', 'REJECT-DROP', 'PASS')", col)
}

func sqlDirectOrRejectCond(alias string) string {
	col := "chain_head"
	if alias != "" {
		col = alias + ".chain_head"
	}
	return fmt.Sprintf("UPPER(TRIM(%s)) IN ('DIRECT', 'REJECT', 'REJECT-DROP', 'PASS')", col)
}

func sqlTrueCliffCond(alias string) string {
	p := ""
	if alias != "" {
		p = alias + "."
	}
	return fmt.Sprintf(`(%s AND ((%sduration_ms >= 55000 AND %sduration_ms < 65000 AND %sidle_before_close_ms >= 40000) OR (%sduration_ms >= 85000 AND %sduration_ms < 95000 AND %sidle_before_close_ms >= 45000) OR (%sduration_ms >= 115000 AND %sduration_ms < 125000 AND %sidle_before_close_ms >= 45000) OR (%sduration_ms >= 175000 AND %sduration_ms < 185000 AND %sidle_before_close_ms >= 45000)))`,
		sqlProxyHopCond(alias),
		p, p, p,
		p, p, p,
		p, p, p,
		p, p, p,
	)
}

func sqlLongConnCond(alias string) string {
	p := ""
	if alias != "" {
		p = alias + "."
	}
	return fmt.Sprintf("(%sduration_ms >= 60000 OR %s)", p, sqlTrueCliffCond(alias))
}

func computeLongConnStats(total, over60, longSamples int64) (pct float64, shortCount int64) {
	if longSamples > 0 {
		pct = math.Round((float64(over60)/float64(longSamples))*1000) / 10
	}
	shortCount = total - longSamples
	if shortCount < 0 {
		shortCount = 0
	}
	return pct, shortCount
}

func normalizeScope(scope string) string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "proxy":
		return "proxy"
	case "direct":
		return "direct"
	default:
		return "all"
	}
}

func appendScopeClause(clauses []string, scope string) []string {
	switch normalizeScope(scope) {
	case "proxy":
		return append(clauses, sqlProxyHopCond(""))
	case "direct":
		return append(clauses, sqlDirectOrRejectCond(""))
	default:
		return clauses
	}
}

var (
	longConnMu sync.RWMutex

	defaultLongConnDomains = []string{
		"openai.com",
		"chatgpt.com",
		"anthropic.com",
		"claude.ai",
		"githubcopilot.com",
		"cursor.sh",
	}

	watchHosts         map[string]struct{}
	watchHostKeywords  []string
	watchGroupKeywords []string
)

// SetLongConnWatch configures profile-driven long-lived connection watch rules
// used for cliff-drop attribution and activity ring eviction priority.
// Passing all empty slices restores the built-in domain rules.
func SetLongConnWatch(hosts, hostKeywords, groupKeywords []string) {
	hs := make(map[string]struct{}, len(hosts))
	for _, h := range hosts {
		v := strings.ToLower(strings.TrimSpace(h))
		if v != "" {
			hs[v] = struct{}{}
		}
	}
	hks := make([]string, 0, len(hostKeywords))
	for _, k := range hostKeywords {
		v := strings.ToLower(strings.TrimSpace(k))
		if v != "" {
			hks = append(hks, v)
		}
	}
	gks := make([]string, 0, len(groupKeywords))
	for _, k := range groupKeywords {
		v := strings.ToLower(strings.TrimSpace(k))
		if v != "" {
			gks = append(gks, v)
		}
	}
	longConnMu.Lock()
	watchHosts = hs
	watchHostKeywords = hks
	watchGroupKeywords = gks
	longConnMu.Unlock()
}

// LongConnMatcher evaluates configured long-lived connection watch rules against
// a single lock-free snapshot captured per polling tick.
type LongConnMatcher struct {
	domains       []string
	hosts         map[string]struct{}
	hostKeywords  []string
	groupKeywords []string
}

// SnapshotLongConnMatcher captures current watch rules under one RLock.
func SnapshotLongConnMatcher() LongConnMatcher {
	longConnMu.RLock()
	hs, hks, gks := watchHosts, watchHostKeywords, watchGroupKeywords
	longConnMu.RUnlock()
	if len(hs) == 0 && len(hks) == 0 && len(gks) == 0 {
		return LongConnMatcher{domains: defaultLongConnDomains}
	}
	return LongConnMatcher{hosts: hs, hostKeywords: hks, groupKeywords: gks}
}

// Match reports whether host or chain matches the captured watch criteria.
func (m LongConnMatcher) Match(host string, chain []string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h != "" {
		if len(m.domains) > 0 {
			h = strings.TrimSuffix(h, ".")
			for _, domain := range m.domains {
				if prefix, ok := strings.CutSuffix(h, domain); ok && (prefix == "" || strings.HasSuffix(prefix, ".")) {
					return true
				}
			}
			return false
		}
		if _, ok := m.hosts[h]; ok {
			return true
		}
		for _, sub := range m.hostKeywords {
			if strings.Contains(h, sub) {
				return true
			}
		}
	}
	if len(m.groupKeywords) == 0 {
		return false
	}
	for _, c := range chain {
		lower := strings.ToLower(strings.TrimSpace(c))
		for _, sub := range m.groupKeywords {
			if strings.Contains(lower, sub) {
				return true
			}
		}
	}
	return false
}

// IsAIHost reports whether a host or chain matches the configured long-lived
// connection watch criteria (or minimal generic AI-stream defaults when unconfigured).
func IsAIHost(host string, chain []string) bool {
	return SnapshotLongConnMatcher().Match(host, chain)
}

type Store struct {
	db     *sql.DB
	readDB *sql.DB
	path   string
}

func (s *Store) reader() *sql.DB {
	if s.readDB != nil {
		return s.readDB
	}
	return s.db
}

func readPoolSize() int {
	n := runtime.NumCPU()
	if n > 4 {
		n = 4
	}
	if n < 2 {
		n = 2
	}
	return n
}

type sqlQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Store) withReadTx(ctx context.Context, fn func(q sqlQuerier) error) error {
	tx, err := s.reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	return fn(tx)
}

func buildFileURI(path string) string {
	slash := filepath.ToSlash(path)
	if abs, err := filepath.Abs(path); err == nil {
		slash = filepath.ToSlash(abs)
	}
	u := url.URL{Scheme: "file", Path: slash}
	if len(slash) >= 2 && slash[1] == ':' {
		u.Path = "/" + slash
	}
	return u.String()
}

func buildReadOnlyDSN(path string) string {
	return buildFileURI(path) + "?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)&_pragma=cache_size(-8192)&_pragma=temp_store(MEMORY)"
}

func buildWriterDSN(path string, enableWAL bool) string {
	base := buildFileURI(path)
	if enableWAL {
		return base + "?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=cache_size(-8192)&_pragma=temp_store(MEMORY)&_pragma=journal_size_limit(67108864)"
	}
	return base + "?_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=cache_size(-8192)&_pragma=temp_store(MEMORY)&_pragma=journal_size_limit(67108864)"
}

func Open(path string) (*Store, error) {
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		dir := filepath.Dir(path)
		if dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, fmt.Errorf("create db dir: %w", err)
			}
		}
	}

	isBrandNew := false
	dsn := path
	if path == ":memory:" {
		dsn = "file::memory:?cache=shared&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=cache_size(-8192)&_pragma=temp_store(MEMORY)"
	} else if !strings.Contains(path, "?") {
		if info, statErr := os.Stat(path); os.IsNotExist(statErr) || (statErr == nil && info.Size() == 0) {
			isBrandNew = true
			// Set auto_vacuum before journal_mode(WAL) writes the database header.
			dsn = buildWriterDSN(path, false)
		} else {
			dsn = buildWriterDSN(path, true)
		}
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Single writer pool eliminates SQLITE_BUSY write contention under pure-Go SQLite.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if isBrandNew {
		ctx := context.Background()
		if _, err := db.ExecContext(ctx, "PRAGMA auto_vacuum = INCREMENTAL"); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("set PRAGMA auto_vacuum = INCREMENTAL: %w", err)
		}
		if _, err := db.ExecContext(ctx, "PRAGMA journal_mode = WAL"); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("set PRAGMA journal_mode = WAL: %w", err)
		}
	}

	s := &Store{db: db, readDB: db, path: path}
	if err := s.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}

	if s.isFileBacked() && !strings.Contains(path, "?") {
		rdb, err := sql.Open("sqlite", buildReadOnlyDSN(path))
		if err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("open sqlite reader pool: %w", err)
		}
		conns := readPoolSize()
		rdb.SetMaxOpenConns(conns)
		rdb.SetMaxIdleConns(conns)
		if err := rdb.PingContext(context.Background()); err != nil {
			_ = rdb.Close()
			_ = db.Close()
			return nil, fmt.Errorf("ping sqlite reader pool: %w", err)
		}
		s.readDB = rdb
	}
	return s, nil
}

func (s *Store) Path() string {
	return s.path
}

// DBSizeBytes returns the total on-disk size of the SQLite database including WAL and SHM files.
func (s *Store) DBSizeBytes() int64 {
	if s.path == "" || s.path == ":memory:" || strings.HasPrefix(s.path, "file:") {
		return 0
	}
	var total int64
	for _, p := range []string{s.path, s.path + "-wal", s.path + "-shm"} {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			total += info.Size()
		}
	}
	return total
}

func (s *Store) Close() error {
	var readErr error
	if s.readDB != nil && s.readDB != s.db {
		readErr = s.readDB.Close()
	}
	if s.db != nil {
		// Best-effort planner statistics refresh with a short bounded timeout.
		optCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = s.db.ExecContext(optCtx, "PRAGMA optimize")
		cancel()
	}
	var writeErr error
	if s.db != nil {
		writeErr = s.db.Close()
	}
	return errors.Join(readErr, writeErr)
}

// Checkpoint bounds WAL growth (`PASSIVE` periodically, `TRUNCATE` on clean shutdown).
func (s *Store) Checkpoint(ctx context.Context, mode string) error {
	if s.path == ":memory:" || strings.HasPrefix(s.path, "file:") {
		return nil
	}
	if mode != "PASSIVE" && mode != "TRUNCATE" {
		mode = "PASSIVE"
	}
	_, err := s.db.ExecContext(ctx, "PRAGMA wal_checkpoint("+mode+")")
	return err
}

func (s *Store) isFileBacked() bool {
	return s.path != "" && s.path != ":memory:" && !strings.HasPrefix(s.path, "file:")
}

func (s *Store) schemaVersion(ctx context.Context) (int, error) {
	var v int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		return 0, fmt.Errorf("read PRAGMA user_version: %w", err)
	}
	return v, nil
}

func (s *Store) hasUserTables(ctx context.Context) (bool, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`).Scan(&count); err != nil {
		return false, fmt.Errorf("inspect existing tables: %w", err)
	}
	return count > 0, nil
}

func nextMigrationBackupPath(dbPath string, oldVersion int, now time.Time) string {
	base := fmt.Sprintf("%s.pre-v%d.bak", dbPath, oldVersion)
	if _, err := os.Stat(base); os.IsNotExist(err) {
		return base
	}
	ts := now.UTC().Format("20060102T150405")
	withTS := fmt.Sprintf("%s.pre-v%d-%s.bak", dbPath, oldVersion, ts)
	if _, err := os.Stat(withTS); os.IsNotExist(err) {
		return withTS
	}
	for i := 1; ; i++ {
		candidate := fmt.Sprintf("%s.pre-v%d-%s-%d.bak", dbPath, oldVersion, ts, i)
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
	}
}

func (s *Store) backupBeforeMigration(ctx context.Context, oldVersion int) (string, error) {
	bakPath := nextMigrationBackupPath(s.path, oldVersion, time.Now().UTC())
	escaped := strings.ReplaceAll(filepath.ToSlash(bakPath), "'", "''")
	if _, err := s.db.ExecContext(ctx, fmt.Sprintf("VACUUM INTO '%s'", escaped)); err != nil {
		return "", fmt.Errorf("backup db before migration to %s: %w", bakPath, err)
	}
	return bakPath, nil
}

func (s *Store) migrate(ctx context.Context) error {
	return s.runMigrations(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if err := s.migrateBaseSchema(ctx, tx); err != nil {
			return err
		}
		if err := s.migratePhase1(ctx, tx); err != nil {
			return err
		}
		if err := s.migrateV2(ctx, tx); err != nil {
			return err
		}
		if err := s.migrateV3(ctx, tx); err != nil {
			return err
		}
		if err := s.migrateV4(ctx, tx); err != nil {
			return err
		}
		if err := s.migrateV5(ctx, tx); err != nil {
			return err
		}
		if err := s.migrateV6(ctx, tx); err != nil {
			return err
		}
		// v7: older sessions lack inbound metadata. Preserve them as counted
		// traffic rather than inferring transport from an exit name or bare IP.
		return s.ensureColumn(ctx, tx, "conn_sessions", "is_transport", "INTEGER NOT NULL DEFAULT 0")
	})
}

func (s *Store) runMigrations(ctx context.Context, applyFn func(ctx context.Context, tx *sql.Tx) error) error {
	curVersion, err := s.schemaVersion(ctx)
	if err != nil {
		return err
	}
	if curVersion > CurrentSchemaVersion {
		return fmt.Errorf("database schema version %d is newer than supported version %d (refusing to downgrade)", curVersion, CurrentSchemaVersion)
	}
	if curVersion == CurrentSchemaVersion {
		return nil
	}

	if s.isFileBacked() {
		hasTables, err := s.hasUserTables(ctx)
		if err != nil {
			return err
		}
		if hasTables {
			if _, err := s.backupBeforeMigration(ctx, curVersion); err != nil {
				return err
			}
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migration tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := applyFn(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", CurrentSchemaVersion)); err != nil {
		return fmt.Errorf("update PRAGMA user_version: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migration tx: %w", err)
	}
	return nil
}

func (s *Store) migrateBaseSchema(ctx context.Context, tx *sql.Tx) error {
	schema := `
CREATE TABLE IF NOT EXISTS conn_sessions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	conn_id TEXT NOT NULL,
	host TEXT NOT NULL DEFAULT '',
	dst_ip TEXT NOT NULL DEFAULT '',
	dst_port TEXT NOT NULL DEFAULT '',
	network TEXT NOT NULL DEFAULT '',
	process TEXT NOT NULL DEFAULT '',
	rule TEXT NOT NULL DEFAULT '',
	rule_payload TEXT NOT NULL DEFAULT '',
	chain_json TEXT NOT NULL DEFAULT '[]',
	chain_head TEXT NOT NULL DEFAULT '',
	open_ts TEXT NOT NULL,
	close_ts TEXT NOT NULL,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	last_active_ts TEXT NOT NULL,
	idle_before_close_ms INTEGER NOT NULL DEFAULT 0,
	up_bytes INTEGER NOT NULL DEFAULT 0,
	down_bytes INTEGER NOT NULL DEFAULT 0,
	cliff_bucket TEXT NOT NULL DEFAULT '',
	is_ai_host INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_conn_sessions_close_ts ON conn_sessions(close_ts DESC);
CREATE INDEX IF NOT EXISTS idx_conn_sessions_host ON conn_sessions(host);
CREATE INDEX IF NOT EXISTS idx_conn_sessions_chain_head ON conn_sessions(chain_head, close_ts DESC);

CREATE TABLE IF NOT EXISTS proxy_health (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	ts TEXT NOT NULL,
	group_name TEXT NOT NULL DEFAULT '',
	node_name TEXT NOT NULL,
	proxy_type TEXT NOT NULL DEFAULT '',
	alive INTEGER NOT NULL DEFAULT 0,
	delay_ms INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_proxy_health_ts ON proxy_health(ts DESC);
CREATE INDEX IF NOT EXISTS idx_proxy_health_node_ts ON proxy_health(node_name, ts DESC);

CREATE TABLE IF NOT EXISTS proxy_switches (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	ts TEXT NOT NULL,
	group_name TEXT NOT NULL,
	from_node TEXT NOT NULL,
	to_node TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_proxy_switches_ts ON proxy_switches(ts DESC);

CREATE TABLE IF NOT EXISTS agy_events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	ts TEXT NOT NULL,
	source_file TEXT NOT NULL,
	line_no INTEGER NOT NULL,
	level TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL DEFAULT 'agy_retry',
	host TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL,
	detail TEXT NOT NULL,
	UNIQUE(source_file, line_no)
);
CREATE INDEX IF NOT EXISTS idx_agy_events_ts ON agy_events(ts DESC);

CREATE TABLE IF NOT EXISTS idle_probes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	started_at TEXT NOT NULL,
	finished_at TEXT NOT NULL DEFAULT '',
	wait_seconds INTEGER NOT NULL,
	target_host TEXT NOT NULL,
	proxy_chain TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL,
	elapsed_s REAL NOT NULL DEFAULT 0,
	detail TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_idle_probes_started ON idle_probes(started_at DESC);
`
	if _, err := tx.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("migrate sqlite schema: %w", err)
	}
	return nil
}

func (s *Store) migrateV3(ctx context.Context, tx *sql.Tx) error {
	stmts := []string{
		`DROP INDEX IF EXISTS idx_conn_sessions_cliff`,
		`CREATE INDEX IF NOT EXISTS idx_conn_sessions_conn_id ON conn_sessions(conn_id, close_ts DESC, id DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_conn_sessions_close_id ON conn_sessions(close_ts DESC, id DESC)`,
	}
	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrate v3 index: %w", err)
		}
	}
	return nil
}

func (s *Store) migrateV4(ctx context.Context, tx *sql.Tx) error {
	stmts := []string{
		`DROP INDEX IF EXISTS idx_conn_sessions_close_ts`,
		`DROP INDEX IF EXISTS idx_proxy_health_ts`,
		`CREATE INDEX IF NOT EXISTS idx_proxy_health_node_ts_id_delay ON proxy_health(node_name, ts DESC, id DESC, delay_ms)`,
		`CREATE INDEX IF NOT EXISTS idx_proxy_health_ts_delay_node ON proxy_health(ts, delay_ms, node_name)`,
		`CREATE INDEX IF NOT EXISTS idx_system_logs_source_level_id ON system_logs(source, level, id DESC)`,
	}
	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrate v4 index: %w", err)
		}
	}
	// Normalize legacy mixed-case source/level values so index-friendly equality queries match all rows.
	if _, err := tx.ExecContext(ctx, `UPDATE system_logs SET source = LOWER(source), level = LOWER(level) WHERE source != LOWER(source) OR level != LOWER(level)`); err != nil {
		return fmt.Errorf("migrate v4 normalize system_logs: %w", err)
	}
	return nil
}

func (s *Store) SampleCount(ctx context.Context) (int64, error) {
	var total int64
	err := s.reader().QueryRowContext(ctx, `
SELECT
	(SELECT COUNT(*) FROM conn_sessions) +
	(SELECT COUNT(*) FROM proxy_health) +
	(SELECT COUNT(*) FROM proxy_switches) +
	(SELECT COUNT(*) FROM agy_events) +
	(SELECT COUNT(*) FROM idle_probes)`).Scan(&total)
	return total, err
}

func intPtr(v int) *int {
	return &v
}

func nonNilSlice(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}
