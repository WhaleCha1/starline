package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPhase1TablesMigrationsAndRetention(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "phase1.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	// Re-open to verify idempotent additive migrations.
	if err := st.migrate(context.Background()); err != nil {
		t.Fatalf("second migrate failed: %v", err)
	}

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Minute)

	// proxy_switches.source default and explicit.
	if err := st.InsertProxySwitch(ctx, ProxySwitchRecord{TS: now, GroupName: "g", FromNode: "a", ToNode: "b"}); err != nil {
		t.Fatalf("InsertProxySwitch default: %v", err)
	}
	if err := st.InsertProxySwitch(ctx, ProxySwitchRecord{TS: now, GroupName: "g", FromNode: "b", ToNode: "c", Source: "api"}); err != nil {
		t.Fatalf("InsertProxySwitch api: %v", err)
	}
	// InsertProxySwitchesBatch (empty no-op + multi-row with default and explicit source).
	if err := st.InsertProxySwitchesBatch(ctx, nil); err != nil {
		t.Fatalf("InsertProxySwitchesBatch empty: %v", err)
	}
	if err := st.InsertProxySwitchesBatch(ctx, []ProxySwitchRecord{
		{TS: now.Add(time.Second), GroupName: "g2", FromNode: "x", ToNode: "y"},
		{TS: now.Add(2 * time.Second), GroupName: "g3", FromNode: "m", ToNode: "n", Source: "cli"},
	}); err != nil {
		t.Fatalf("InsertProxySwitchesBatch: %v", err)
	}
	sws, err := st.QueryProxySwitches(ctx, now.Add(-time.Hour), 10)
	if err != nil || len(sws) != 4 {
		t.Fatalf("QueryProxySwitches: %+v err=%v", sws, err)
	}
	sources := map[string]bool{}
	for _, sw := range sws {
		sources[sw.Source] = true
	}
	if !sources["poller"] || !sources["api"] || !sources["cli"] {
		t.Fatalf("expected poller, api, and cli sources, got %+v", sources)
	}

	// idle_probes.phases_json.
	id, err := st.CreateIdleProbe(ctx, IdleProbe{
		StartedAt:   now,
		WaitSeconds: 75,
		TargetHost:  "www.gstatic.com",
		Status:      "running",
		PhasesJSON:  `{"tcp_dial_ms":1}`,
	})
	if err != nil {
		t.Fatalf("CreateIdleProbe: %v", err)
	}
	probes, err := st.ListIdleProbes(ctx, 10)
	if err != nil || len(probes) != 1 || probes[0].ID != id || !strings.Contains(probes[0].PhasesJSON, "tcp_dial_ms") {
		t.Fatalf("ListIdleProbes: %+v err=%v", probes, err)
	}

	// control_audit redaction.
	if _, err := st.InsertControlAudit(ctx, ControlAuditRecord{
		TS:        now,
		Actor:     "ui",
		Action:    "switch_proxy",
		Target:    "AI-Primary",
		Result:    "err",
		ElapsedMS: 12,
		ErrorMsg:  "token=supersecret ip=203.0.113.7",
	}); err != nil {
		t.Fatalf("InsertControlAudit: %v", err)
	}
	audits, err := st.QueryControlAudit(ctx, now.Add(-time.Hour), "switch_proxy", 10)
	if err != nil || len(audits) != 1 {
		t.Fatalf("QueryControlAudit: %+v err=%v", audits, err)
	}
	if strings.Contains(audits[0].ErrorMsg, "supersecret") || strings.Contains(audits[0].ErrorMsg, "203.0.113.7") {
		t.Fatalf("control_audit failed to redact error: %q", audits[0].ErrorMsg)
	}

	// system_logs insert & filter.
	if _, err := st.InsertSystemLog(ctx, SystemLogRecord{
		TS:      now,
		Source:  "mihomo",
		Level:   "warn",
		Message: "fetch https://example.com/sub-0123abcd.yaml?k=1",
	}); err != nil {
		t.Fatalf("InsertSystemLog: %v", err)
	}
	if _, err := st.InsertSystemLog(ctx, SystemLogRecord{
		TS:      now.AddDate(0, 0, -10),
		Source:  "system",
		Level:   "info",
		Message: "old log",
	}); err != nil {
		t.Fatalf("InsertSystemLog old: %v", err)
	}
	logs, err := st.QuerySystemLogs(ctx, SystemLogFilter{Level: "warn", Limit: 20})
	if err != nil || len(logs) != 1 || strings.Contains(logs[0].Message, "0123abcd") {
		t.Fatalf("QuerySystemLogs: %+v err=%v", logs, err)
	}

	// activity_buckets additive upsert & query.
	b := ActivityBucket{
		BucketTS:         now,
		GroupName:        "__all__",
		UpDelta:          100,
		DownDelta:        200,
		IdleMSMax:        30000,
		DropCount:        1,
		CliffCount:       1,
		DominantTailNode: "tw",
	}
	if err := st.UpsertActivityBuckets(ctx, []ActivityBucket{b}); err != nil {
		t.Fatalf("UpsertActivityBuckets 1: %v", err)
	}
	b2 := ActivityBucket{
		BucketTS:         now,
		GroupName:        "__all__",
		UpDelta:          500,
		DownDelta:        350,
		IdleMSMax:        12000, // smaller than existing 30000; MAX must keep 30000
		DropCount:        2,
		CliffCount:       0,
		DominantTailNode: "", // empty must preserve existing "tw"
	}
	if err := st.UpsertActivityBuckets(ctx, []ActivityBucket{b2}); err != nil {
		t.Fatalf("UpsertActivityBuckets 2: %v", err)
	}
	gotB, err := st.QueryActivityBuckets(ctx, "__all__", now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil || len(gotB) != 1 {
		t.Fatalf("QueryActivityBuckets: %+v err=%v", gotB, err)
	}
	if gotB[0].UpDelta != 600 || gotB[0].DownDelta != 550 || gotB[0].IdleMSMax != 30000 || gotB[0].DropCount != 3 || gotB[0].CliffCount != 1 || gotB[0].DominantTailNode != "tw" {
		t.Fatalf("unexpected additive bucket: %+v", gotB[0])
	}

	// Retention cleanup removes 10d-old system_log while preserving fresh rows.
	rep, err := st.CleanupRetention(ctx, now)
	if err != nil {
		t.Fatalf("CleanupRetention: %v", err)
	}
	if rep.SystemLogs != 1 {
		t.Fatalf("expected 1 old system_log deleted, got %+v", rep)
	}
}

func TestCleanupRetentionIncrementalVacuum(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Minute)

	// 1. Fresh DB uses auto_vacuum=INCREMENTAL and reclaims pages on delete.
	incPath := filepath.Join(t.TempDir(), "inc.db")
	st, err := Open(incPath)
	if err != nil {
		t.Fatalf("Open inc db: %v", err)
	}
	defer st.Close()

	// Insert enough expired system_logs payload to allocate multiple pages.
	bigMsg := strings.Repeat("x", 3000)
	oldTS := now.AddDate(0, 0, -10)
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO system_logs (ts, source, level, message) VALUES (?, 'system', 'info', ?)`)
	if err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	oldStr := FormatTime(oldTS)
	for i := 0; i < 80; i++ {
		if _, err := stmt.ExecContext(ctx, oldStr, bigMsg); err != nil {
			stmt.Close()
			_ = tx.Rollback()
			t.Fatal(err)
		}
	}
	stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var pagesBefore, freelistBefore int
	if err := st.db.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pagesBefore); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&freelistBefore); err != nil {
		t.Fatal(err)
	}

	rep, err := st.CleanupRetention(ctx, now)
	if err != nil {
		t.Fatalf("CleanupRetention inc: %v", err)
	}
	if rep.SystemLogs != 80 {
		t.Fatalf("deleted system_logs=%d, want 80", rep.SystemLogs)
	}

	var pagesAfter, freelistAfter int
	if err := st.db.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pagesAfter); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&freelistAfter); err != nil {
		t.Fatal(err)
	}
	if pagesAfter >= pagesBefore {
		t.Fatalf("expected incremental_vacuum to shrink page_count: before=%d after=%d freelist=%d", pagesBefore, pagesAfter, freelistAfter)
	}
	if freelistAfter != 0 {
		t.Fatalf("expected freelist_count=0 after bounded incremental_vacuum, got %d (pagesBefore=%d pagesAfter=%d freelistBefore=%d)", freelistAfter, pagesBefore, pagesAfter, freelistBefore)
	}

	// Second call with 0 rows deleted succeeds cleanly.
	rep2, err := st.CleanupRetention(ctx, now)
	if err != nil {
		t.Fatalf("CleanupRetention no-op: %v", err)
	}
	if rep2.SystemLogs != 0 {
		t.Fatalf("expected 0 deleted on second cleanup, got %+v", rep2)
	}

	// 2. Older DB with auto_vacuum=NONE must still succeed cleanly.
	legacyPath := filepath.Join(t.TempDir(), "legacy_none.db")
	rawDB, err := sql.Open("sqlite", legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rawDB.Exec("PRAGMA auto_vacuum = NONE; CREATE TABLE t (id INTEGER PRIMARY KEY);"); err != nil {
		_ = rawDB.Close()
		t.Fatal(err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatal(err)
	}

	legacyStore, err := Open(legacyPath)
	if err != nil {
		t.Fatalf("Open legacy none db: %v", err)
	}
	defer legacyStore.Close()

	var autoVac int
	if err := legacyStore.db.QueryRowContext(ctx, "PRAGMA auto_vacuum").Scan(&autoVac); err != nil {
		t.Fatal(err)
	}
	if autoVac != 0 {
		t.Fatalf("expected legacy auto_vacuum=0 (NONE), got %d", autoVac)
	}
	if _, err := legacyStore.InsertSystemLog(ctx, SystemLogRecord{
		TS:      oldTS,
		Source:  "system",
		Level:   "info",
		Message: bigMsg,
	}); err != nil {
		t.Fatal(err)
	}
	lRep, err := legacyStore.CleanupRetention(ctx, now)
	if err != nil {
		t.Fatalf("CleanupRetention legacy NONE should not fail: %v", err)
	}
	if lRep.SystemLogs != 1 {
		t.Fatalf("expected 1 deleted on legacy NONE db, got %+v", lRep)
	}
}

func TestMarkInterruptedIdleProbes(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)

	run1, err := st.CreateIdleProbe(ctx, IdleProbe{StartedAt: now.Add(-2 * time.Minute), WaitSeconds: 60, TargetHost: "a.example", Status: "running"})
	if err != nil {
		t.Fatal(err)
	}
	run2, err := st.CreateIdleProbe(ctx, IdleProbe{StartedAt: now.Add(-time.Minute), WaitSeconds: 90, TargetHost: "b.example", Status: "running"})
	if err != nil {
		t.Fatal(err)
	}
	okID, err := st.CreateIdleProbe(ctx, IdleProbe{StartedAt: now.Add(-5 * time.Minute), FinishedAt: now.Add(-4 * time.Minute), WaitSeconds: 60, TargetHost: "c.example", Status: "ok", Detail: "survived"})
	if err != nil {
		t.Fatal(err)
	}
	errID, err := st.CreateIdleProbe(ctx, IdleProbe{StartedAt: now.Add(-6 * time.Minute), FinishedAt: now.Add(-5 * time.Minute), WaitSeconds: 60, TargetHost: "d.example", Status: "error", Detail: "previous failure"})
	if err != nil {
		t.Fatal(err)
	}

	n, err := st.MarkInterruptedIdleProbes(ctx)
	if err != nil {
		t.Fatalf("MarkInterruptedIdleProbes: %v", err)
	}
	if n != 2 {
		t.Fatalf("updated=%d, want 2", n)
	}

	probes, err := st.ListIdleProbes(ctx, 10)
	if err != nil {
		t.Fatalf("ListIdleProbes: %v", err)
	}
	byID := make(map[int64]IdleProbe, len(probes))
	for _, p := range probes {
		byID[p.ID] = p
	}
	for _, id := range []int64{run1, run2} {
		p := byID[id]
		if p.Status != "error" || p.Detail != "interrupted by restart" || p.FinishedAt.IsZero() {
			t.Fatalf("probe %d not marked interrupted properly: %+v", id, p)
		}
	}
	if byID[okID].Status != "ok" || byID[okID].Detail != "survived" {
		t.Fatalf("ok probe was mutated: %+v", byID[okID])
	}
	if byID[errID].Status != "error" || byID[errID].Detail != "previous failure" {
		t.Fatalf("existing error probe was mutated: %+v", byID[errID])
	}

	n2, err := st.MarkInterruptedIdleProbes(ctx)
	if err != nil || n2 != 0 {
		t.Fatalf("second MarkInterruptedIdleProbes got n=%d err=%v, want 0/nil", n2, err)
	}
}
