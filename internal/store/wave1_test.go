package store

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"starline/internal/config"
)

func TestOpenSpecialPathCharacters(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "dir #1 %20 test")
	dbPath := filepath.Join(dir, "star#line%db.sqlite")

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open(%q): %v", dbPath, err)
	}
	defer st.Close()

	ctx := context.Background()
	var fk, busyTimeout, autoVac int
	var journalMode string
	if err := st.db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journalMode); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx, "PRAGMA auto_vacuum").Scan(&autoVac); err != nil {
		t.Fatal(err)
	}
	if fk != 1 {
		t.Fatalf("expected foreign_keys=1, got %d", fk)
	}
	if busyTimeout != 5000 {
		t.Fatalf("expected busy_timeout=5000, got %d", busyTimeout)
	}
	if !strings.EqualFold(journalMode, "wal") {
		t.Fatalf("expected journal_mode=wal, got %q", journalMode)
	}
	if autoVac != 2 {
		t.Fatalf("expected auto_vacuum=2 (INCREMENTAL), got %d", autoVac)
	}

	// Verify writer and read-only reader pool both operate cleanly on the encoded URI.
	now := time.Now().UTC().Truncate(time.Millisecond)
	if err := st.InsertProxySwitch(ctx, ProxySwitchRecord{
		TS:        now,
		GroupName: "AI",
		FromNode:  "A",
		ToNode:    "B",
	}); err != nil {
		t.Fatalf("InsertProxySwitch: %v", err)
	}
	sws, err := st.QueryProxySwitches(ctx, now.Add(-time.Minute), 10)
	if err != nil || len(sws) != 1 {
		t.Fatalf("QueryProxySwitches: got len=%d err=%v", len(sws), err)
	}

	// Re-open existing DB at the same special-character path.
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	st2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("re-Open(%q): %v", dbPath, err)
	}
	defer st2.Close()
	if err := st2.db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("re-open expected foreign_keys=1, got %d err=%v", fk, err)
	}
}

func TestCleanupRetentionProxySwitchesAndMultiStepVacuum(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "retention.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Minute)

	// Seed 2 expired (>90d) and 1 fresh proxy_switches row.
	if err := st.InsertProxySwitchesBatch(ctx, []ProxySwitchRecord{
		{TS: now.AddDate(0, 0, -95), GroupName: "AI", FromNode: "A", ToNode: "B"},
		{TS: now.AddDate(0, 0, -91), GroupName: "AI", FromNode: "B", ToNode: "C"},
		{TS: now.AddDate(0, 0, -10), GroupName: "AI", FromNode: "C", ToNode: "D"},
	}); err != nil {
		t.Fatalf("InsertProxySwitchesBatch: %v", err)
	}

	// Seed >1.2 MiB (>300 4KB pages, exceeding the old 200-page limit) of expired system_logs.
	bigMsg := strings.Repeat("z", 3500)
	oldStr := FormatTime(now.AddDate(0, 0, -10))
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO system_logs (ts, source, level, message) VALUES (?, 'system', 'info', ?)`)
	if err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	for i := 0; i < 360; i++ {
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

	var pagesBefore int
	if err := st.db.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pagesBefore); err != nil {
		t.Fatal(err)
	}

	rep, err := st.CleanupRetention(ctx, now)
	if err != nil {
		t.Fatalf("CleanupRetention: %v", err)
	}
	if rep.ProxySwitches != 2 {
		t.Fatalf("deleted proxy_switches=%d, want 2", rep.ProxySwitches)
	}
	if rep.SystemLogs != 360 {
		t.Fatalf("deleted system_logs=%d, want 360", rep.SystemLogs)
	}
	remaining, err := st.QueryProxySwitches(ctx, now.AddDate(-1, 0, 0), 10)
	if err != nil || len(remaining) != 1 || remaining[0].ToNode != "D" {
		t.Fatalf("remaining proxy_switches=%+v err=%v", remaining, err)
	}

	var pagesAfter, freelistAfter int
	if err := st.db.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pagesAfter); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&freelistAfter); err != nil {
		t.Fatal(err)
	}
	if pagesBefore-pagesAfter < 250 {
		t.Fatalf("expected >250 pages reclaimed (before=%d after=%d)", pagesBefore, pagesAfter)
	}
	if freelistAfter != 0 {
		t.Fatalf("expected freelist_count=0 after vacuum, got %d", freelistAfter)
	}
}

func TestDetectionSnapshotConsistencyConcurrentWrites(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "snap.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := config.DefaultDetection()
	base := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)

	var wg sync.WaitGroup
	// Concurrent writer continuously inserting 59s anomaly drops, 90s recycles, and agy_events.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 60; i++ {
			ts := base.Add(time.Duration(i) * time.Second)
			batch := []ConnSession{
				{
					ConnID:            "a",
					Host:              "api.example.com",
					Chain:             []string{"Exit-A", "AI-Primary"},
					ChainHead:         "Exit-A",
					OpenTS:            ts.Add(-60 * time.Second),
					CloseTS:           ts,
					DurationMS:        59500,
					LastActiveTS:      ts.Add(-55 * time.Second),
					IdleBeforeCloseMS: 55000,
					IsAIHost:          true,
				},
				{
					ConnID:            "r",
					Host:              "stream.example.com",
					Chain:             []string{"Exit-B", "AI-Primary"},
					ChainHead:         "Exit-B",
					OpenTS:            ts.Add(-90 * time.Second),
					CloseTS:           ts,
					DurationMS:        90000,
					LastActiveTS:      ts.Add(-60 * time.Second),
					IdleBeforeCloseMS: 60000,
					IsAIHost:          true,
				},
			}
			if err := st.InsertConnSessions(ctx, batch); err != nil {
				t.Errorf("InsertConnSessions: %v", err)
				return
			}
			if i%5 == 0 {
				_, _ = st.InsertAgyEvents(ctx, []AgyEvent{{
					TS:         ts,
					SourceFile: "cli-test.log",
					LineNo:     i + 1,
					Level:      "E",
					Kind:       "agy_retry",
					Host:       "stream.example.com",
					Title:      "retry",
					Detail:     "EOF",
				}})
			}
		}
	}()

	// Concurrent readers checking cross-query snapshot invariants.
	since := base.Add(-time.Hour)
	for r := 0; r < 3; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				ov, err := st.QueryOverviewWithDetection(ctx, since, cfg)
				if err != nil {
					t.Errorf("QueryOverviewWithDetection: %v", err)
					return
				}
				if ov.AnomalyDropCount+ov.IdleRecycleCount > ov.ClosedCount {
					t.Errorf("overview invariant violated: anomaly=%d recycle=%d closed=%d", ov.AnomalyDropCount, ov.IdleRecycleCount, ov.ClosedCount)
				}

				sr, err := st.QuerySessionsWithDetection(ctx, SessionFilter{Since: since, Limit: 50}, cfg)
				if err != nil {
					t.Errorf("QuerySessionsWithDetection: %v", err)
					return
				}
				if sr.AnomalyDropCount+sr.IdleRecycleCount > sr.TotalCount {
					t.Errorf("sessions invariant violated: anomaly=%d recycle=%d total=%d", sr.AnomalyDropCount, sr.IdleRecycleCount, sr.TotalCount)
				}

				bins, err := st.QueryHistogramWithDetection(ctx, since, "", "all", cfg)
				if err != nil {
					t.Errorf("QueryHistogramWithDetection: %v", err)
					return
				}
				for _, b := range bins {
					if b.AnomalyCount+b.RecycleCount > b.Count {
						t.Errorf("histogram bin %s invariant violated: anomaly=%d recycle=%d count=%d", b.Label, b.AnomalyCount, b.RecycleCount, b.Count)
					}
				}

				rep, err := st.QueryGroupStatsWithDetection(ctx, "AI-Primary", since, time.Time{}, "", cfg)
				if err != nil {
					t.Errorf("QueryGroupStatsWithDetection: %v", err)
					return
				}
				var domCliffs int64
				for _, d := range rep.Domains {
					domCliffs += d.CliffDrops
				}
				if domCliffs != rep.AnomalyDropCount {
					t.Errorf("group domain cliffs=%d != anomaly=%d", domCliffs, rep.AnomalyDropCount)
				}
				if rep.AnomalyDropCount+rep.IdleRecycleCount > rep.ClosedCount {
					t.Errorf("group invariant violated: anomaly=%d recycle=%d closed=%d", rep.AnomalyDropCount, rep.IdleRecycleCount, rep.ClosedCount)
				}

				aggs, err := st.QueryReliabilityWithDetection(ctx, since, time.Time{}, "proxy", cfg)
				if err != nil {
					t.Errorf("QueryReliabilityWithDetection: %v", err)
					return
				}
				for _, agg := range aggs {
					if agg.AnomalyDrops+agg.IdleRecycles > agg.ConnCount {
						t.Errorf("reliability %s invariant violated: anomaly=%d recycle=%d count=%d", agg.Name, agg.AnomalyDrops, agg.IdleRecycles, agg.ConnCount)
					}
				}
			}
		}()
	}
	wg.Wait()
}
