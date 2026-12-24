package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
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
const CurrentSchemaVersion = 2

// Retention policy constants (days).
const (
	RetentionSessionsDays = 30
	RetentionHealthDays   = 14
	RetentionLogsDays     = 7
	RetentionAuditDays    = 90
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

	defaultLongConnHostKeywords = []string{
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
// Passing all empty slices restores the minimal generic default host keywords.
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

// IsAIHost reports whether a host or chain matches the configured long-lived
// connection watch criteria (or minimal generic AI-stream defaults when unconfigured).
func IsAIHost(host string, chain []string) bool {
	h := strings.ToLower(strings.TrimSpace(host))

	longConnMu.RLock()
	hs := watchHosts
	hks := watchHostKeywords
	gks := watchGroupKeywords
	longConnMu.RUnlock()

	if len(hs) == 0 && len(hks) == 0 && len(gks) == 0 {
		hks = defaultLongConnHostKeywords
	}

	if h != "" {
		if _, ok := hs[h]; ok {
			return true
		}
		for _, sub := range hks {
			if strings.Contains(h, sub) {
				return true
			}
		}
	}
	for _, c := range chain {
		lower := strings.ToLower(strings.TrimSpace(c))
		for _, sub := range gks {
			if strings.Contains(lower, sub) {
				return true
			}
		}
	}
	return false
}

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
}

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

type HistogramBin struct {
	Label        string
	MinS         int
	MaxS         *int
	Count        int64
	CliffDanger  bool
	BandKind     string
	AnomalyCount int64
	RecycleCount int64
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

type Store struct {
	db   *sql.DB
	path string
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

	dsn := path
	if path == ":memory:" {
		dsn = "file::memory:?cache=shared&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"
	} else if !strings.Contains(path, "?") {
		dsn = path + "?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Single writer/reader pool eliminates SQLITE_BUSY contention under pure-Go SQLite.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	s := &Store{db: db, path: path}
	if err := s.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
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
	return s.db.Close()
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
CREATE INDEX IF NOT EXISTS idx_conn_sessions_cliff ON conn_sessions(cliff_bucket, close_ts DESC);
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
	if _, err := s.db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("migrate sqlite schema: %w", err)
	}
	if err := s.migratePhase1(ctx); err != nil {
		return err
	}
	if err := s.migrateV2(ctx); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", CurrentSchemaVersion)); err != nil {
		return fmt.Errorf("update PRAGMA user_version: %w", err)
	}
	return nil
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
	idle_before_close_ms, up_bytes, down_bytes, cliff_bucket, is_ai_host
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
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
		if cs.IsAIHost || IsAIHost(cs.Host, cs.Chain) {
			aiFlag = 1
		}
		if _, err := stmt.ExecContext(
			ctx,
			cs.ConnID, cs.Host, cs.DstIP, cs.DstPort, cs.Network, cs.Process, cs.Rule, cs.RulePayload,
			string(chainBytes), chainHead,
			FormatTime(cs.OpenTS), FormatTime(cs.CloseTS), cs.DurationMS,
			FormatTime(cs.LastActiveTS), cs.IdleBeforeCloseMS,
			cs.UpBytes, cs.DownBytes, cs.CliffBucket, aiFlag,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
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

func (s *Store) ListIdleProbes(ctx context.Context, limit int) ([]IdleProbe, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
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

func (s *Store) SampleCount(ctx context.Context) (int64, error) {
	var total int64
	err := s.db.QueryRowContext(ctx, `
SELECT
	(SELECT COUNT(*) FROM conn_sessions) +
	(SELECT COUNT(*) FROM proxy_health) +
	(SELECT COUNT(*) FROM proxy_switches) +
	(SELECT COUNT(*) FROM agy_events) +
	(SELECT COUNT(*) FROM idle_probes)`).Scan(&total)
	return total, err
}

type OverviewStats struct {
	ClosedCount         int64
	CliffDropCount      int64
	AnomalyDropCount    int64
	IdleRecycleCount    int64
	AgyRetryCount       int64
	LongestAIDurationMS int64
}

func (s *Store) QueryOverview(ctx context.Context, since time.Time) (OverviewStats, error) {
	sinceStr := FormatTime(since)
	var st OverviewStats
	query := fmt.Sprintf(`
SELECT
	COUNT(*),
	COALESCE(SUM(CASE WHEN %s THEN 1 ELSE 0 END), 0),
	COALESCE(MAX(CASE WHEN is_ai_host = 1 THEN duration_ms ELSE 0 END), 0)
FROM conn_sessions
WHERE close_ts >= ?`, sqlTrueCliffCond(""))
	err := s.db.QueryRowContext(ctx, query, sinceStr).Scan(&st.ClosedCount, &st.CliffDropCount, &st.LongestAIDurationMS)
	if err != nil {
		return st, err
	}
	if err := s.db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM agy_events WHERE ts >= ?`, sinceStr).Scan(&st.AgyRetryCount); err != nil {
		return st, err
	}
	return st, nil
}

// QueryTrafficSince returns cumulative upload and download bytes for sessions closed at or after since.
func (s *Store) QueryTrafficSince(ctx context.Context, since time.Time) (upBytes, downBytes int64, err error) {
	err = s.db.QueryRowContext(ctx, `
SELECT COALESCE(SUM(up_bytes), 0), COALESCE(SUM(down_bytes), 0)
FROM conn_sessions
WHERE close_ts >= ?`, FormatTime(since)).Scan(&upBytes, &downBytes)
	return upBytes, downBytes, err
}

// HasAnySessions reports whether conn_sessions contains at least one row.
func (s *Store) HasAnySessions(ctx context.Context) (bool, error) {
	var exists int
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conn_sessions LIMIT 1)`).Scan(&exists)
	return exists != 0, err
}

// HasAnyProbes reports whether idle_probes contains at least one row.
func (s *Store) HasAnyProbes(ctx context.Context) (bool, error) {
	var exists int
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM idle_probes LIMIT 1)`).Scan(&exists)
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
	clauses, args := buildSessionWhere(f)
	query := fmt.Sprintf(`SELECT COUNT(*) FROM conn_sessions WHERE %s`, strings.Join(clauses, " AND "))
	var total int64
	if err := s.db.QueryRowContext(ctx, query, args...).Scan(&total); err != nil {
		return 0, err
	}
	return total, nil
}

func (s *Store) QuerySessions(ctx context.Context, f SessionFilter) ([]ConnSession, error) {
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
       idle_before_close_ms, up_bytes, down_bytes, cliff_bucket, is_ai_host
FROM conn_sessions
WHERE %s
ORDER BY close_ts DESC, id DESC
LIMIT ?`, strings.Join(clauses, " AND "))

	return s.scanConnSessions(ctx, query, args...)
}

func (s *Store) scanConnSessions(ctx context.Context, query string, args ...any) ([]ConnSession, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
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
			&cs.IdleBeforeCloseMS, &cs.UpBytes, &cs.DownBytes, &cs.CliffBucket, &aiInt,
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

func intPtr(v int) *int {
	return &v
}

func (s *Store) QueryHistogram(ctx context.Context, since time.Time, host string) ([]HistogramBin, error) {
	return s.QueryHistogramWithScope(ctx, since, host, "all")
}

func (s *Store) QueryHistogramWithScope(ctx context.Context, since time.Time, host, scope string) ([]HistogramBin, error) {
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
	if err := s.db.QueryRowContext(ctx, query, args...).Scan(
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

	rows, err := s.db.QueryContext(ctx, query, args...)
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
	rows, err := s.db.QueryContext(ctx, `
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
       idle_before_close_ms, up_bytes, down_bytes, cliff_bucket, is_ai_host
FROM conn_sessions
WHERE %s
ORDER BY close_ts DESC, id DESC
LIMIT ?`, strings.Join(clauses, " AND "))

	return s.scanConnSessions(ctx, query, args...)
}

func (s *Store) QueryReliability(ctx context.Context, since time.Time) ([]ReliabilityAgg, error) {
	return s.QueryReliabilityRange(ctx, since, time.Time{}, "all")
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

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byNode := make(map[string]*ReliabilityAgg)
	for rows.Next() {
		var head string
		var count, over60, longSamples, cliffs, up, down int64
		if err := rows.Scan(&head, &count, &over60, &longSamples, &cliffs, &up, &down); err != nil {
			return nil, err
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
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Collect latency samples per node_name from proxy_health.
	dClauses := []string{"ts >= ?", "delay_ms > 0"}
	dArgs := []any{sinceStr}
	if !end.IsZero() {
		dClauses = append(dClauses, "ts <= ?")
		dArgs = append(dArgs, FormatTime(end))
	}
	dQuery := fmt.Sprintf(`SELECT node_name, delay_ms FROM proxy_health WHERE %s`, strings.Join(dClauses, " AND "))
	dRows, err := s.db.QueryContext(ctx, dQuery, dArgs...)
	if err != nil {
		return nil, err
	}
	defer dRows.Close()

	delays := make(map[string][]int)
	for dRows.Next() {
		var node string
		var delay int
		if err := dRows.Scan(&node, &delay); err != nil {
			return nil, err
		}
		delays[node] = append(delays[node], delay)
	}
	if err := dRows.Err(); err != nil {
		return nil, err
	}

	for node, vals := range delays {
		if len(vals) == 0 {
			continue
		}
		sort.Ints(vals)
		var sum int64
		for _, v := range vals {
			sum += int64(v)
		}
		avg := math.Round((float64(sum)/float64(len(vals)))*10) / 10
		p95Idx := int(math.Ceil(0.95*float64(len(vals)))) - 1
		if p95Idx < 0 {
			p95Idx = 0
		}
		if p95Idx >= len(vals) {
			p95Idx = len(vals) - 1
		}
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
		agg.AvgDelayMS = avg
		agg.P95DelayMS = float64(vals[p95Idx])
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
	if err := s.db.QueryRowContext(ctx, query, args...).Scan(&st.ClosedCount, &st.CliffCount); err != nil {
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

	rows, err := s.db.QueryContext(ctx, query, args...)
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

	rows, err := s.db.QueryContext(ctx, query, args...)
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

	rows, err := s.db.QueryContext(ctx, query, args...)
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
	if limit <= 0 || limit > 500 {
		limit = 120
	}
	clauses, args := buildGroupWindowWhere(groupName, start, end, hostExact)
	args = append(args, limit)
	query := fmt.Sprintf(`
SELECT id, conn_id, host, dst_ip, dst_port, network, process, rule, rule_payload,
       chain_json, chain_head, open_ts, close_ts, duration_ms, last_active_ts,
       idle_before_close_ms, up_bytes, down_bytes, cliff_bucket, is_ai_host
FROM conn_sessions
WHERE %s
ORDER BY close_ts DESC, id DESC
LIMIT ?`, strings.Join(clauses, " AND "))
	return s.scanConnSessions(ctx, query, args...)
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
       idle_before_close_ms, up_bytes, down_bytes, cliff_bucket, is_ai_host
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

func (s *Store) QueryProxyHistory(ctx context.Context, nodeName string, limit int) ([]DelayPoint, error) {
	if limit <= 0 || limit > 200 {
		limit = 60
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT ts, delay_ms
FROM proxy_health
WHERE node_name = ? AND delay_ms > 0
ORDER BY ts DESC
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

// QueryProxyDelaySamples returns non-timeout positive delay samples (0 < delay_ms < maxDelayMS)
// sorted ascending for nodeName within [start, end].
func (s *Store) QueryProxyDelaySamples(ctx context.Context, nodeName string, start, end time.Time, maxDelayMS int) ([]int, error) {
	if strings.TrimSpace(nodeName) == "" {
		return nil, nil
	}
	if maxDelayMS <= 0 {
		maxDelayMS = 3500
	}
	rows, err := s.db.QueryContext(ctx, `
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

func nonNilSlice(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}
