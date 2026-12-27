package store

import (
	"path/filepath"
	"testing"
	"time"
)

// v6 stored no inbound type. A COMPATIBLE hop alone must never cause
// previously visible traffic to disappear after a database upgrade.
func TestTransportMigrationPreservesLegacyBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "traffic.db")
	old, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	now := time.Now().UTC()
	if err := old.InsertConnSessions(ctx, []ConnSession{{ConnID: "legacy", Chain: []string{"COMPATIBLE", "relay"}, CloseTS: now, UpBytes: 512, DownBytes: 1024}}); err != nil {
		old.Close()
		t.Fatal(err)
	}
	if _, err := old.db.ExecContext(ctx, "ALTER TABLE conn_sessions DROP COLUMN is_transport; PRAGMA user_version = 6"); err != nil {
		old.Close()
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	records, err := st.QuerySessions(ctx, SessionFilter{Since: now})
	if err != nil || len(records) != 1 || records[0].IsTransport {
		t.Fatalf("legacy session: %+v %v", records, err)
	}
	up, down, err := st.QueryTrafficSince(ctx, now)
	if err != nil || up != 512 || down != 1024 {
		t.Fatalf("legacy bytes: %d/%d %v", up, down, err)
	}
}
