package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestListProfileSummariesAndGetActiveProfileID(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	// No profiles yet.
	activeID, err := st.GetActiveProfileID(ctx)
	if err != nil || activeID != "" {
		t.Fatalf("expected empty active ID, got %q err=%v", activeID, err)
	}

	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	profiles := []ProfileRecord{
		{
			ID:             "p-both",
			Name:           "Both",
			Kind:           ProfileKindRemote,
			URLEnc:         []byte("enc-url"),
			ContentYAMLEnc: []byte("enc-yaml"),
			Active:         false,
			UpdatedAt:      now,
		},
		{
			ID:             "p-url-only",
			Name:           "URLOnly",
			Kind:           ProfileKindRemote,
			URLEnc:         []byte("enc-url-2"),
			ContentYAMLEnc: []byte{}, // empty slice -> HasContent=false
			Active:         false,
			UpdatedAt:      now.Add(time.Minute),
		},
		{
			ID:             "p-content-only",
			Name:           "ContentOnly",
			Kind:           ProfileKindLocal,
			URLEnc:         nil,
			ContentYAMLEnc: []byte("local-yaml"),
			Active:         true,
			UpdatedAt:      now.Add(-time.Minute),
		},
	}
	for _, p := range profiles {
		if err := st.UpsertProfile(ctx, p); err != nil {
			t.Fatalf("UpsertProfile(%s): %v", p.ID, err)
		}
	}

	activeID, err = st.GetActiveProfileID(ctx)
	if err != nil || activeID != "p-content-only" {
		t.Fatalf("got active ID %q err=%v, want p-content-only", activeID, err)
	}

	full, err := st.ListProfiles(ctx)
	if err != nil {
		t.Fatalf("ListProfiles: %v", err)
	}
	summaries, err := st.ListProfileSummaries(ctx)
	if err != nil {
		t.Fatalf("ListProfileSummaries: %v", err)
	}
	if len(summaries) != len(full) {
		t.Fatalf("len mismatch: summaries=%d full=%d", len(summaries), len(full))
	}

	wantFlags := map[string][2]bool{
		"p-both":         {true, true},
		"p-url-only":     {true, false},
		"p-content-only": {false, true},
	}
	for i := range full {
		if summaries[i].ID != full[i].ID {
			t.Fatalf("order mismatch at %d: got %s want %s", i, summaries[i].ID, full[i].ID)
		}
		if summaries[i].URLEnc != nil || summaries[i].ContentYAMLEnc != nil {
			t.Fatalf("summary %s leaked BLOB slices: url=%v yaml=%v", summaries[i].ID, summaries[i].URLEnc, summaries[i].ContentYAMLEnc)
		}
		flags := wantFlags[summaries[i].ID]
		if summaries[i].HasURL != flags[0] || summaries[i].HasContent != flags[1] {
			t.Fatalf("summary %s flags=(%v,%v), want (%v,%v)", summaries[i].ID, summaries[i].HasURL, summaries[i].HasContent, flags[0], flags[1])
		}
	}
}

func TestQueryProxyHistoryBatchParity(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	base := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	var recs []ProxyHealthRecord
	for i := 0; i < 10; i++ {
		ts := base.Add(time.Duration(i) * time.Minute)
		recs = append(recs,
			ProxyHealthRecord{TS: ts, GroupName: "G1", NodeName: "NodeA", Alive: true, DelayMS: 100 + i},
			ProxyHealthRecord{TS: ts, GroupName: "G1", NodeName: "NodeB", Alive: true, DelayMS: 200 + i},
		)
	}
	// Tie timestamp + zero delay (must be excluded).
	recs = append(recs,
		ProxyHealthRecord{TS: base.Add(9 * time.Minute), GroupName: "G1", NodeName: "NodeA", Alive: true, DelayMS: 199},
		ProxyHealthRecord{TS: base.Add(10 * time.Minute), GroupName: "G1", NodeName: "NodeA", Alive: false, DelayMS: 0},
	)
	if err := st.InsertProxyHealthBatch(ctx, recs); err != nil {
		t.Fatalf("InsertProxyHealthBatch: %v", err)
	}

	empty, err := st.QueryProxyHistoryBatch(ctx, []string{"", ""}, 5)
	if err != nil || len(empty) != 0 {
		t.Fatalf("expected empty map, got %+v err=%v", empty, err)
	}

	nodes := []string{"NodeA", "NodeB", "NodeA", "Missing"}
	batch, err := st.QueryProxyHistoryBatch(ctx, nodes, 4)
	if err != nil {
		t.Fatalf("QueryProxyHistoryBatch: %v", err)
	}
	if _, ok := batch["Missing"]; ok {
		t.Fatalf("did not expect Missing key in batch result")
	}

	for _, name := range []string{"NodeA", "NodeB"} {
		single, err := st.QueryProxyHistory(ctx, name, 4)
		if err != nil {
			t.Fatalf("QueryProxyHistory(%s): %v", name, err)
		}
		if !reflect.DeepEqual(batch[name], single) {
			t.Fatalf("parity mismatch for %s:\nbatch:  %+v\nsingle: %+v", name, batch[name], single)
		}
		if len(single) != 4 {
			t.Fatalf("expected 4 points for %s, got %d", name, len(single))
		}
	}
}

func TestDualPoolConcurrentReadsAndAutoVacuum(t *testing.T) {
	mem, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open memory: %v", err)
	}
	if mem.readDB != mem.db {
		t.Fatalf("expected :memory: store to share readDB == db")
	}
	_ = mem.Close()

	// Include spaces in directory path to verify URI escaping in buildReadOnlyDSN.
	dir := filepath.Join(t.TempDir(), "starline db dir")
	dbPath := filepath.Join(dir, "state.db")

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open file db: %v", err)
	}
	defer st.Close()

	if st.readDB == nil || st.readDB == st.db {
		t.Fatalf("expected file-backed store to open separate readDB pool")
	}

	ctx := context.Background()

	// Brand-new DB must have auto_vacuum = INCREMENTAL (2).
	var autoVacuum int
	if err := st.db.QueryRowContext(ctx, "PRAGMA auto_vacuum").Scan(&autoVacuum); err != nil {
		t.Fatalf("PRAGMA auto_vacuum: %v", err)
	}
	if autoVacuum != 2 {
		t.Fatalf("got auto_vacuum=%d, want 2 (INCREMENTAL)", autoVacuum)
	}

	// Reader pool must reject writes.
	if _, err := st.readDB.ExecContext(ctx, `INSERT INTO app_state (key, value, updated_at) VALUES ('k', 'v', '2026-01-01T00:00:00.000Z')`); err == nil {
		t.Fatalf("expected write on readDB to fail")
	}

	// Concurrent reads while writing batches.
	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	now := time.Now().UTC()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			err := st.InsertConnSessions(ctx, []ConnSession{{
				ConnID:       "conc",
				Host:         "example.com",
				ChainHead:    "Exit-A",
				Chain:        []string{"Exit-A"},
				OpenTS:       now.Add(-time.Minute),
				CloseTS:      now,
				LastActiveTS: now,
				DurationMS:   60000,
			}})
			if err != nil {
				errCh <- err
				return
			}
		}
	}()

	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				if _, err := st.SampleCount(ctx); err != nil {
					errCh <- err
					return
				}
				if _, err := st.QueryOverview(ctx, now.Add(-time.Hour)); err != nil {
					errCh <- err
					return
				}
			}
		}()
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent read/write error: %v", err)
	}
}

func TestMigrationV2ToV3UpdatesIndexesWithoutDroppingColumn(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "v2.db")

	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	seedSQL := `
CREATE TABLE conn_sessions (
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
CREATE INDEX idx_conn_sessions_cliff ON conn_sessions(cliff_bucket, close_ts DESC);
PRAGMA user_version = 2;
`
	if _, err := rawDB.Exec(seedSQL); err != nil {
		_ = rawDB.Close()
		t.Fatal(err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open v2 db: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	ver, err := st.schemaVersion(ctx)
	if err != nil || ver != CurrentSchemaVersion {
		t.Fatalf("got user_version=%d err=%v, want %d", ver, err, CurrentSchemaVersion)
	}

	rows, err := st.reader().QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type='index' AND tbl_name='conn_sessions'`)
	if err != nil {
		t.Fatal(err)
	}
	indexes := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		indexes[name] = true
	}
	rows.Close()

	if indexes["idx_conn_sessions_cliff"] {
		t.Fatalf("expected idx_conn_sessions_cliff to be dropped")
	}
	if !indexes["idx_conn_sessions_conn_id"] {
		t.Fatalf("expected idx_conn_sessions_conn_id to exist")
	}
	if !indexes["idx_conn_sessions_close_id"] {
		t.Fatalf("expected idx_conn_sessions_close_id to exist")
	}

	// Verify cliff_bucket column is preserved.
	var hasCliffCol bool
	cRows, err := st.reader().QueryContext(ctx, `PRAGMA table_info(conn_sessions)`)
	if err != nil {
		t.Fatal(err)
	}
	for cRows.Next() {
		var cid, notNull, pk int
		var name, ctype string
		var dflt any
		if err := cRows.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk); err != nil {
			cRows.Close()
			t.Fatal(err)
		}
		if name == "cliff_bucket" {
			hasCliffCol = true
		}
	}
	cRows.Close()
	if !hasCliffCol {
		t.Fatalf("expected cliff_bucket column to be preserved")
	}
}

func TestCleanupRetentionBatchedAndSystemLogsCap(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	now := time.Now().UTC().Truncate(time.Minute)
	old35 := now.AddDate(0, 0, -35)
	fresh := now.Add(-time.Hour)

	// Insert > retentionDeleteBatchSize (2505) expired conn_sessions plus 2 fresh rows.
	const expiredSessions = 2505
	oldSessions := make([]ConnSession, 0, expiredSessions+2)
	for i := 0; i < expiredSessions; i++ {
		oldSessions = append(oldSessions, ConnSession{
			ConnID:       "old",
			Host:         "old.example",
			OpenTS:       old35.Add(-time.Minute),
			CloseTS:      old35,
			LastActiveTS: old35,
		})
	}
	for i := 0; i < 2; i++ {
		oldSessions = append(oldSessions, ConnSession{
			ConnID:       "fresh",
			Host:         "fresh.example",
			OpenTS:       fresh.Add(-time.Minute),
			CloseTS:      fresh,
			LastActiveTS: fresh,
		})
	}
	if err := st.InsertConnSessions(ctx, oldSessions); err != nil {
		t.Fatalf("InsertConnSessions: %v", err)
	}

	// Insert 1 expired and 1 fresh activity_bucket (composite PK without id column).
	if err := st.UpsertActivityBuckets(ctx, []ActivityBucket{
		{BucketTS: old35, GroupName: "__all__", UpDelta: 1},
		{BucketTS: fresh, GroupName: "__all__", UpDelta: 2},
	}); err != nil {
		t.Fatalf("UpsertActivityBuckets: %v", err)
	}

	// Seed MaxSystemLogRows + 5 fresh system_logs using a single transaction to stay fast.
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO system_logs (ts, source, level, message) VALUES (?, 'system', 'info', 'm')`)
	if err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	freshStr := FormatTime(fresh)
	for i := 0; i < MaxSystemLogRows+5; i++ {
		if _, err := stmt.ExecContext(ctx, freshStr); err != nil {
			stmt.Close()
			_ = tx.Rollback()
			t.Fatal(err)
		}
	}
	stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	rep, err := st.CleanupRetention(ctx, now)
	if err != nil {
		t.Fatalf("CleanupRetention: %v", err)
	}
	if rep.ConnSessions != expiredSessions {
		t.Fatalf("deleted conn_sessions=%d, want %d", rep.ConnSessions, expiredSessions)
	}
	if rep.ActivityBuckets != 1 {
		t.Fatalf("deleted activity_buckets=%d, want 1", rep.ActivityBuckets)
	}
	if rep.SystemLogs != 5 {
		t.Fatalf("deleted system_logs=%d, want 5", rep.SystemLogs)
	}

	var remSessions, remBuckets, remLogs int64
	if err := st.reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM conn_sessions`).Scan(&remSessions); err != nil {
		t.Fatal(err)
	}
	if err := st.reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM activity_buckets`).Scan(&remBuckets); err != nil {
		t.Fatal(err)
	}
	if err := st.reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM system_logs`).Scan(&remLogs); err != nil {
		t.Fatal(err)
	}
	if remSessions != 2 || remBuckets != 1 || remLogs != MaxSystemLogRows {
		t.Fatalf("remaining mismatch: sessions=%d buckets=%d logs=%d, want 2/1/%d", remSessions, remBuckets, remLogs, MaxSystemLogRows)
	}
}
