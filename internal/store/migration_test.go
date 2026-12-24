package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMigrationNewDBSetsUserVersion(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "fresh.db")

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open fresh db: %v", err)
	}
	defer st.Close()

	ver, err := st.schemaVersion(context.Background())
	if err != nil {
		t.Fatalf("schemaVersion: %v", err)
	}
	if ver != CurrentSchemaVersion {
		t.Fatalf("got user_version=%d, want %d", ver, CurrentSchemaVersion)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".bak") {
			t.Fatalf("unexpected backup file for fresh DB: %s", e.Name())
		}
	}
}

func TestMigrationLegacyDBCreatesBackupAndUpgrades(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "legacy.db")

	// Seed a legacy v0 DB without phase1 tables or new columns.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	seedSQL := `
CREATE TABLE proxy_switches (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	ts TEXT NOT NULL,
	group_name TEXT NOT NULL,
	from_node TEXT NOT NULL,
	to_node TEXT NOT NULL
);
CREATE TABLE idle_probes (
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
INSERT INTO proxy_switches (ts, group_name, from_node, to_node)
VALUES ('2026-01-01T00:00:00.000Z', 'Default', 'NodeA', 'NodeB');
PRAGMA user_version = 0;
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
		t.Fatalf("Open legacy db: %v", err)
	}
	ctx := context.Background()

	ver, err := st.schemaVersion(ctx)
	if err != nil {
		t.Fatalf("schemaVersion: %v", err)
	}
	if ver != CurrentSchemaVersion {
		t.Fatalf("got user_version=%d, want %d", ver, CurrentSchemaVersion)
	}

	// Verify existing row preserved and new source default applied.
	sws, err := st.QueryProxySwitches(ctx, time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), 10)
	if err != nil || len(sws) != 1 {
		t.Fatalf("QueryProxySwitches: %+v err=%v", sws, err)
	}
	if sws[0].FromNode != "NodeA" || sws[0].ToNode != "NodeB" || sws[0].Source != "poller" {
		t.Fatalf("unexpected migrated row: %+v", sws[0])
	}

	// Verify backup snapshot exists and retains legacy schema (no source column).
	bakPath := dbPath + ".pre-v0.bak"
	if _, err := os.Stat(bakPath); err != nil {
		t.Fatalf("expected backup snapshot at %s: %v", bakPath, err)
	}
	bakDB, err := sql.Open("sqlite", bakPath)
	if err != nil {
		t.Fatal(err)
	}
	var bakVer int
	if err := bakDB.QueryRow("PRAGMA user_version").Scan(&bakVer); err != nil {
		_ = bakDB.Close()
		t.Fatal(err)
	}
	if bakVer != 0 {
		_ = bakDB.Close()
		t.Fatalf("expected backup user_version=0, got %d", bakVer)
	}
	var bakCount int
	if err := bakDB.QueryRow("SELECT COUNT(*) FROM proxy_switches").Scan(&bakCount); err != nil {
		_ = bakDB.Close()
		t.Fatal(err)
	}
	if bakCount != 1 {
		_ = bakDB.Close()
		t.Fatalf("expected 1 row in backup, got %d", bakCount)
	}
	_ = bakDB.Close()

	// Verify reopening does NOT overwrite the existing backup and creates no new backup.
	origInfo, err := os.Stat(bakPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen v1 db: %v", err)
	}
	_ = st2.Close()

	// Verify same-second backup collision never overwrites original .pre-v0.bak.
	p1 := nextMigrationBackupPath(dbPath, 0, time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC))
	if p1 == bakPath {
		t.Fatalf("nextMigrationBackupPath returned existing path %s", p1)
	}
	if err := os.WriteFile(p1, []byte("snap1"), 0o600); err != nil {
		t.Fatal(err)
	}
	p2 := nextMigrationBackupPath(dbPath, 0, time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC))
	if p2 == bakPath || p2 == p1 {
		t.Fatalf("nextMigrationBackupPath collided: p1=%s p2=%s", p1, p2)
	}
	afterInfo, err := os.Stat(bakPath)
	if err != nil {
		t.Fatal(err)
	}
	if afterInfo.Size() != origInfo.Size() || !afterInfo.ModTime().Equal(origInfo.ModTime()) {
		t.Fatalf("existing backup was unexpectedly modified")
	}
}

func TestMigrationRejectsNewerSchemaVersion(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "future.db")

	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rawDB.Exec("PRAGMA user_version = 99"); err != nil {
		_ = rawDB.Close()
		t.Fatal(err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := Open(dbPath)
	if err == nil {
		_ = st.Close()
		t.Fatalf("expected Open to reject database with user_version=99")
	}
	if !strings.Contains(err.Error(), "99") {
		t.Fatalf("expected version number in error, got: %v", err)
	}
}
