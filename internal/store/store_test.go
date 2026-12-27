package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestStoreCRUDAndQueries(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)

	sessions := []ConnSession{
		{
			ConnID:            "c1",
			Host:              "api.example.com",
			DstPort:           "443",
			Network:           "tcp",
			Process:           "client.exe",
			Rule:              "DomainSuffix",
			RulePayload:       "example.com",
			Chain:             []string{"Exit-A", "AI-Auto", "AI-Primary"},
			ChainHead:         "Exit-A",
			OpenTS:            now.Add(-60 * time.Second),
			CloseTS:           now.Add(-1 * time.Second),
			DurationMS:        59200,
			LastActiveTS:      now.Add(-58 * time.Second),
			IdleBeforeCloseMS: 57000,
			UpBytes:           1024,
			DownBytes:         4096,
			CliffBucket:       ClassifyCliffBucket(59200),
			IsAIHost:          true,
		},
		{
			ConnID:            "c2",
			Host:              "stream.example.com",
			DstPort:           "443",
			Network:           "tcp",
			Process:           "client.exe",
			Chain:             []string{"Exit-A", "AI-Primary"},
			ChainHead:         "Exit-A",
			OpenTS:            now.Add(-200 * time.Second),
			CloseTS:           now.Add(-2 * time.Second),
			DurationMS:        198000,
			LastActiveTS:      now.Add(-5 * time.Second),
			IdleBeforeCloseMS: 3000,
			UpBytes:           500,
			DownBytes:         9000,
			CliffBucket:       ClassifyCliffBucket(198000),
			IsAIHost:          true,
		},
	}
	if err := st.InsertConnSessions(ctx, sessions); err != nil {
		t.Fatalf("InsertConnSessions: %v", err)
	}

	if sessions[0].CliffBucket != "59s" {
		t.Fatalf("expected 59s cliff bucket, got %q", sessions[0].CliffBucket)
	}
	if sessions[1].CliffBucket != "" {
		t.Fatalf("expected empty cliff bucket, got %q", sessions[1].CliffBucket)
	}

	// Dedup agy_events on (source_file, line_no).
	ev := AgyEvent{
		TS:         now.Add(-30 * time.Second),
		SourceFile: "cli-20261222_011823.log",
		LineNo:     874,
		Level:      "I",
		Kind:       "agy_retry",
		Host:       "api.example.com",
		Title:      "machine_generate.go 流重试",
		Detail:     "attempt 1 failed",
	}
	n1, err := st.InsertAgyEvents(ctx, []AgyEvent{ev})
	if err != nil || n1 != 1 {
		t.Fatalf("first InsertAgyEvents: n=%d err=%v", n1, err)
	}
	n2, err := st.InsertAgyEvents(ctx, []AgyEvent{ev})
	if err != nil || n2 != 0 {
		t.Fatalf("duplicate InsertAgyEvents should ignore: n=%d err=%v", n2, err)
	}

	// Proxy health & switches.
	if err := st.InsertProxyHealthBatch(ctx, []ProxyHealthRecord{
		{TS: now.Add(-60 * time.Second), GroupName: "Exit-A", NodeName: "Exit-A", ProxyType: "VLESS", Alive: true, DelayMS: 200},
		{TS: now.Add(-30 * time.Second), GroupName: "Exit-A", NodeName: "Exit-A", ProxyType: "VLESS", Alive: true, DelayMS: 400},
	}); err != nil {
		t.Fatalf("InsertProxyHealthBatch: %v", err)
	}
	if err := st.InsertProxySwitch(ctx, ProxySwitchRecord{
		TS:        now.Add(-10 * time.Second),
		GroupName: "AI-Primary",
		FromNode:  "A",
		ToNode:    "B",
	}); err != nil {
		t.Fatalf("InsertProxySwitch: %v", err)
	}

	since := now.Add(-1 * time.Hour)
	ov, err := st.QueryOverview(ctx, since)
	if err != nil {
		t.Fatalf("QueryOverview: %v", err)
	}
	if ov.ClosedCount != 2 || ov.CliffDropCount != 1 || ov.AgyRetryCount != 1 || ov.LongestAIDurationMS != 198000 {
		t.Fatalf("unexpected overview: %+v", ov)
	}

	cliffOnly, err := st.QuerySessions(ctx, SessionFilter{Since: since, CliffOnly: true, Limit: 50})
	if err != nil || len(cliffOnly) != 1 || cliffOnly[0].ConnID != "c1" {
		t.Fatalf("unexpected cliffOnly sessions: len=%d err=%v", len(cliffOnly), err)
	}

	bins, err := st.QueryHistogram(ctx, since, "")
	if err != nil || len(bins) != 9 {
		t.Fatalf("QueryHistogram len=%d err=%v", len(bins), err)
	}
	if bins[2].Label != "55-65s" || bins[2].Count != 1 || !bins[2].CliffDanger {
		t.Fatalf("unexpected 55-65s bin: %+v", bins[2])
	}
	if bins[8].Label != "185s+" || bins[8].Count != 1 || bins[8].MaxS != nil {
		t.Fatalf("unexpected 185s+ bin: %+v", bins[8])
	}

	rel, err := st.QueryReliability(ctx, since)
	if err != nil || len(rel) != 1 {
		t.Fatalf("QueryReliability len=%d err=%v", len(rel), err)
	}
	if rel[0].Over60sSurvivalPct != 50.0 || rel[0].CliffDrops != 1 || rel[0].AvgDelayMS != 300 || rel[0].P95DelayMS != 400 {
		t.Fatalf("unexpected reliability agg: %+v", rel[0])
	}
}

func TestLongConnWatchProfileOverride(t *testing.T) {
	t.Cleanup(func() { SetLongConnWatch(nil, nil, nil) })
	SetLongConnWatch(nil, nil, nil)
	if !IsAIHost("CLAUDE.AI.", nil) || IsAIHost("notopenai.com", nil) || IsAIHost("claude.ai.example", nil) {
		t.Fatal("built-in watch rules must respect DNS label boundaries")
	}

	if !IsAIHost("api.openai.com", nil) {
		t.Fatalf("expected generic default openai.com match")
	}
	if IsAIHost("custom-watch.example.net", []string{"WatchGroup"}) {
		t.Fatalf("expected custom host not matched before profile watch")
	}

	SetLongConnWatch(
		[]string{"exact.example.org"},
		[]string{"custom-watch"},
		[]string{"watchgroup"},
	)
	if !IsAIHost("exact.example.org", nil) {
		t.Fatalf("expected exact host match")
	}
	if !IsAIHost("sub.custom-watch.example.net", nil) {
		t.Fatalf("expected host keyword match")
	}
	if !IsAIHost("other.example.com", []string{"My-WatchGroup"}) {
		t.Fatalf("expected group keyword match")
	}
}

func TestTrueCliffOnReadAndExactCountsNo200Cap(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "true_cliff.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Minute)
	start := now.Add(-1 * time.Hour)

	// 1. Insert historical false-positive rows (stale cliff_bucket='59s' in SQLite)
	//    plus one true 59s cliff and one true 89s cliff.
	rows := []ConnSession{
		{
			ConnID: "fp-direct", Host: "direct.example.com",
			Chain: []string{"DIRECT"}, ChainHead: "DIRECT",
			OpenTS: now.Add(-2 * time.Minute), CloseTS: now.Add(-1 * time.Minute), LastActiveTS: now.Add(-2 * time.Minute),
			DurationMS: 59000, IdleBeforeCloseMS: 57000, CliffBucket: "59s",
		},
		{
			ConnID: "fp-reject", Host: "ads.example.com",
			Chain: []string{"REJECT"}, ChainHead: "REJECT",
			OpenTS: now.Add(-2 * time.Minute), CloseTS: now.Add(-1 * time.Minute), LastActiveTS: now.Add(-2 * time.Minute),
			DurationMS: 59000, IdleBeforeCloseMS: 57000, CliffBucket: "59s",
		},
		{
			ConnID: "fp-short-idle", Host: "busy.example.com",
			Chain: []string{"Exit-A", "AI-Primary"}, ChainHead: "Exit-A",
			OpenTS: now.Add(-2 * time.Minute), CloseTS: now.Add(-1 * time.Minute), LastActiveTS: now.Add(-61 * time.Second),
			DurationMS: 59000, IdleBeforeCloseMS: 1100, CliffBucket: "59s", IsAIHost: true,
		},
		{
			ConnID: "fp-90-under-45s", Host: "almost.example.com",
			Chain: []string{"Exit-A", "AI-Primary"}, ChainHead: "Exit-A",
			OpenTS: now.Add(-3 * time.Minute), CloseTS: now.Add(-1 * time.Minute), LastActiveTS: now.Add(-104 * time.Second),
			DurationMS: 90000, IdleBeforeCloseMS: 44000, CliffBucket: "89s", IsAIHost: true,
		},
		{
			ConnID: "true-59", Host: "api.example.com",
			Chain: []string{"Exit-A", "AI-Primary"}, ChainHead: "Exit-A",
			OpenTS: now.Add(-2 * time.Minute), CloseTS: now.Add(-1 * time.Minute), LastActiveTS: now.Add(-117 * time.Second),
			DurationMS: 59000, IdleBeforeCloseMS: 57000, CliffBucket: "59s", IsAIHost: true,
		},
		{
			ConnID: "true-89", Host: "api.example.com",
			Chain: []string{"Exit-A", "AI-Primary"}, ChainHead: "Exit-A",
			OpenTS: now.Add(-3 * time.Minute), CloseTS: now.Add(-1 * time.Minute), LastActiveTS: now.Add(-106 * time.Second),
			DurationMS: 90000, IdleBeforeCloseMS: 46000, CliffBucket: "89s", IsAIHost: true,
		},
	}

	// 2. Add 225 ordinary proxy sessions to exceed the legacy 200-row limit.
	for i := 0; i < 225; i++ {
		rows = append(rows, ConnSession{
			ConnID:            "bulk-" + time.Duration(i).String(),
			Host:              "bulk.example.com",
			Chain:             []string{"Exit-A", "AI-Primary"},
			ChainHead:         "Exit-A",
			OpenTS:            now.Add(-2 * time.Minute),
			CloseTS:           now.Add(-30 * time.Second),
			LastActiveTS:      now.Add(-31 * time.Second),
			DurationMS:        20000,
			IdleBeforeCloseMS: 1000,
		})
	}
	if err := st.InsertConnSessions(ctx, rows); err != nil {
		t.Fatalf("InsertConnSessions: %v", err)
	}

	if sz := st.DBSizeBytes(); sz <= 0 {
		t.Fatalf("expected DBSizeBytes > 0 for on-disk db, got %d", sz)
	}

	// Total: 231 rows (229 proxy, 2 direct/reject). True cliffs: exactly 2 (true-59, true-89).
	ov, err := st.QueryOverview(ctx, start)
	if err != nil {
		t.Fatalf("QueryOverview: %v", err)
	}
	if ov.ClosedCount != 231 || ov.CliffDropCount != 2 {
		t.Fatalf("unexpected overview: got closed=%d cliff=%d, want 231/2", ov.ClosedCount, ov.CliffDropCount)
	}

	// Scope counts.
	allCnt, err := st.QuerySessionsCount(ctx, SessionFilter{Since: start, Scope: "all"})
	if err != nil || allCnt != 231 {
		t.Fatalf("all count=%d err=%v, want 231", allCnt, err)
	}
	proxyCnt, err := st.QuerySessionsCount(ctx, SessionFilter{Since: start, Scope: "proxy"})
	if err != nil || proxyCnt != 229 {
		t.Fatalf("proxy count=%d err=%v, want 229", proxyCnt, err)
	}
	directCnt, err := st.QuerySessionsCount(ctx, SessionFilter{Since: start, Scope: "direct"})
	if err != nil || directCnt != 2 {
		t.Fatalf("direct count=%d err=%v, want 2", directCnt, err)
	}

	// CliffOnly returns strictly true cliffs.
	cliffs, err := st.QuerySessions(ctx, SessionFilter{Since: start, CliffOnly: true, Limit: 50})
	if err != nil || len(cliffs) != 2 {
		t.Fatalf("cliffOnly len=%d err=%v, want 2", len(cliffs), err)
	}

	// Group window stats exceed 200 without truncation.
	gStats, err := st.QueryGroupWindowStats(ctx, "AI-Primary", start, now, "")
	if err != nil {
		t.Fatalf("QueryGroupWindowStats: %v", err)
	}
	if gStats.ClosedCount != 229 || gStats.CliffCount != 2 {
		t.Fatalf("unexpected group stats: %+v, want 229/2", gStats)
	}

	candStats, err := st.QueryGroupCandidateStats(ctx, "AI-Primary", start, now)
	if err != nil {
		t.Fatalf("QueryGroupCandidateStats: %v", err)
	}
	if candStats["Exit-A"].ConnCount != 229 || candStats["Exit-A"].CliffDrops != 2 {
		t.Fatalf("unexpected candidate stats: %+v", candStats["Exit-A"])
	}

	minDrops, err := st.QueryGroupMinuteDrops(ctx, "AI-Primary", start, now)
	if err != nil {
		t.Fatalf("QueryGroupMinuteDrops: %v", err)
	}
	var sumDrops, sumCliffs int64
	for _, m := range minDrops {
		sumDrops += m.DropCount
		sumCliffs += m.CliffCount
	}
	if sumDrops != 229 || sumCliffs != 2 {
		t.Fatalf("minute drops mismatch: drops=%d cliffs=%d, want 229/2", sumDrops, sumCliffs)
	}

	// Direct row stored stale cliff_bucket='59s' in SQLite, must read back as "" without mutating DB.
	fp, err := st.FindSessionByConnID(ctx, "fp-direct")
	if err != nil || fp == nil || fp.CliffBucket != "" {
		t.Fatalf("expected fp-direct cliff recomputed to empty on read, got %+v err=%v", fp, err)
	}
	var rawBucket string
	if err := st.db.QueryRowContext(ctx, `SELECT cliff_bucket FROM conn_sessions WHERE conn_id = 'fp-direct'`).Scan(&rawBucket); err != nil {
		t.Fatalf("raw query: %v", err)
	}
	if rawBucket != "59s" {
		t.Fatalf("historical DB row must not be mutated, got raw cliff_bucket=%q", rawBucket)
	}
}

func TestLongConnSurvivalStatsAndHelpers(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "long_conn.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	start := now.Add(-1 * time.Hour)

	if has, err := st.HasAnySessions(ctx); err != nil || has {
		t.Fatalf("expected HasAnySessions=false on fresh DB, got %v err=%v", has, err)
	}
	if has, err := st.HasAnyProbes(ctx); err != nil || has {
		t.Fatalf("expected HasAnyProbes=false on fresh DB, got %v err=%v", has, err)
	}

	// Step 1: 5 short 2s connections -> long_conn_sample_count=0, long_conn_survival_pct=0, short_conn_count=5.
	var shorts []ConnSession
	for i := 0; i < 5; i++ {
		shorts = append(shorts, ConnSession{
			ConnID: "short-" + string(rune('0'+i)), Host: "api.example.com",
			Chain: []string{"Exit-A", "AI-Primary"}, ChainHead: "Exit-A",
			OpenTS: now.Add(-5 * time.Second), CloseTS: now.Add(-3 * time.Second), LastActiveTS: now.Add(-3 * time.Second),
			DurationMS: 2000, IdleBeforeCloseMS: 200, UpBytes: 100, DownBytes: 250,
		})
	}
	if err := st.InsertConnSessions(ctx, shorts); err != nil {
		t.Fatalf("InsertConnSessions shorts: %v", err)
	}
	if has, err := st.HasAnySessions(ctx); err != nil || !has {
		t.Fatalf("expected HasAnySessions=true, got %v err=%v", has, err)
	}
	up, down, err := st.QueryTrafficSince(ctx, start)
	if err != nil || up != 500 || down != 1250 {
		t.Fatalf("QueryTrafficSince got up=%d down=%d err=%v, want 500/1250", up, down, err)
	}

	rel1, err := st.QueryReliabilityRange(ctx, start, time.Time{}, "all")
	if err != nil || len(rel1) != 1 {
		t.Fatalf("QueryReliabilityRange: len=%d err=%v", len(rel1), err)
	}
	if rel1[0].LongConnSampleCount != 0 || rel1[0].LongConnSurvivalPct != 0 || rel1[0].ShortConnCount != 5 {
		t.Fatalf("shorts only: got %+v, want long_samples=0 pct=0 short=5", rel1[0])
	}
	cand1, err := st.QueryGroupCandidateStats(ctx, "AI-Primary", start, now)
	if err != nil {
		t.Fatalf("QueryGroupCandidateStats: %v", err)
	}
	if cand1["Exit-A"].LongConnSampleCount != 0 || cand1["Exit-A"].LongConnSurvivalPct != 0 || cand1["Exit-A"].ShortConnCount != 5 {
		t.Fatalf("shorts only candidate: got %+v, want long_samples=0 pct=0 short=5", cand1["Exit-A"])
	}

	// Step 2: add 1 true 59s cliff + 1 survived 120s -> long_conn_sample_count=2, long_conn_survival_pct=50, short_conn_count=5.
	if err := st.InsertConnSessions(ctx, []ConnSession{
		{
			ConnID: "cliff-59", Host: "api.example.com",
			Chain: []string{"Exit-A", "AI-Primary"}, ChainHead: "Exit-A",
			OpenTS: now.Add(-60 * time.Second), CloseTS: now.Add(-1 * time.Second), LastActiveTS: now.Add(-56 * time.Second),
			DurationMS: 59000, IdleBeforeCloseMS: 55000, CliffBucket: "59s", IsAIHost: true,
		},
		{
			ConnID: "survived-120", Host: "api.example.com",
			Chain: []string{"Exit-A", "AI-Primary"}, ChainHead: "Exit-A",
			OpenTS: now.Add(-121 * time.Second), CloseTS: now.Add(-1 * time.Second), LastActiveTS: now.Add(-2 * time.Second),
			DurationMS: 120000, IdleBeforeCloseMS: 1000, IsAIHost: true,
		},
	}); err != nil {
		t.Fatalf("InsertConnSessions long: %v", err)
	}

	rel2, err := st.QueryReliabilityRange(ctx, start, time.Time{}, "all")
	if err != nil || len(rel2) != 1 {
		t.Fatalf("QueryReliabilityRange 2: len=%d err=%v", len(rel2), err)
	}
	if rel2[0].LongConnSampleCount != 2 || rel2[0].LongConnSurvivalPct != 50.0 || rel2[0].ShortConnCount != 5 || rel2[0].ConnCount != 7 {
		t.Fatalf("mixed conns: got %+v, want total=7 long_samples=2 pct=50 short=5", rel2[0])
	}
	cand2, err := st.QueryGroupCandidateStats(ctx, "AI-Primary", start, now)
	if err != nil {
		t.Fatalf("QueryGroupCandidateStats 2: %v", err)
	}
	if cand2["Exit-A"].LongConnSampleCount != 2 || cand2["Exit-A"].LongConnSurvivalPct != 50.0 || cand2["Exit-A"].ShortConnCount != 5 {
		t.Fatalf("mixed candidate: got %+v, want long_samples=2 pct=50 short=5", cand2["Exit-A"])
	}
}
