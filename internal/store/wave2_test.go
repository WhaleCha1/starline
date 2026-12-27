package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"starline/internal/config"
)

func TestSchemaV4IndexesAndCacheSize(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "v4.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	ver, err := st.schemaVersion(ctx)
	if err != nil || ver != CurrentSchemaVersion {
		t.Fatalf("user_version=%d err=%v, want %d", ver, err, CurrentSchemaVersion)
	}

	var cacheSize int
	if err := st.db.QueryRowContext(ctx, "PRAGMA cache_size").Scan(&cacheSize); err != nil {
		t.Fatal(err)
	}
	if cacheSize != -8192 {
		t.Fatalf("writer cache_size=%d, want -8192", cacheSize)
	}
	if err := st.reader().QueryRowContext(ctx, "PRAGMA cache_size").Scan(&cacheSize); err != nil {
		t.Fatal(err)
	}
	if cacheSize != -8192 {
		t.Fatalf("reader cache_size=%d, want -8192", cacheSize)
	}

	rows, err := st.reader().QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type='index'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	idxs := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		idxs[name] = true
	}
	for _, dropped := range []string{"idx_conn_sessions_close_ts", "idx_proxy_health_ts"} {
		if idxs[dropped] {
			t.Fatalf("expected redundant index %s to be dropped in v4", dropped)
		}
	}
	for _, added := range []string{"idx_proxy_health_node_ts_id_delay", "idx_proxy_health_ts_delay_node", "idx_system_logs_source_level_id"} {
		if !idxs[added] {
			t.Fatalf("expected covering index %s to exist in v4", added)
		}
	}
}

func TestQuerySystemLogsNormalizedUsesIndex(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "syslog_v4.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Now().UTC()

	if _, err := st.InsertSystemLog(ctx, SystemLogRecord{TS: now, Source: "MiHomo", Level: "ERROR", Message: "boom"}); err != nil {
		t.Fatal(err)
	}
	rows, err := st.QuerySystemLogs(ctx, SystemLogFilter{Source: "MIHOMO", Level: "error", Limit: 10})
	if err != nil || len(rows) != 1 || rows[0].Source != "mihomo" || rows[0].Level != "error" {
		t.Fatalf("unexpected rows: %+v err=%v", rows, err)
	}

	planRows, err := st.reader().QueryContext(ctx, `EXPLAIN QUERY PLAN SELECT id FROM system_logs WHERE source = ? AND level = 'error' ORDER BY id DESC LIMIT 10`, "mihomo")
	if err != nil {
		t.Fatal(err)
	}
	defer planRows.Close()
	var detailBuf strings.Builder
	for planRows.Next() {
		var id, parent, notused int
		var detail string
		if err := planRows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		detailBuf.WriteString(detail)
	}
	if !strings.Contains(detailBuf.String(), "idx_system_logs_source_level_id") {
		t.Fatalf("expected query plan to use idx_system_logs_source_level_id, got %q", detailBuf.String())
	}
}

func TestQueryProxyDelayStatsExactAndBounded(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "delay_stats.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	// 1. Exact case (<= 2048).
	recs := make([]ProxyHealthRecord, 0, 2500)
	for i := 1; i <= 100; i++ {
		recs = append(recs, ProxyHealthRecord{
			TS: now.Add(-time.Duration(i) * time.Second), GroupName: "G", NodeName: "Small", Alive: true, DelayMS: i,
		})
	}
	// 2. Large case (> 2048) uses a bounded reservoir for P95 and all samples for AVG.
	for i := 1; i <= 2500; i++ {
		recs = append(recs, ProxyHealthRecord{
			TS: now.Add(-time.Duration(i) * time.Second), GroupName: "G", NodeName: "Big", Alive: true, DelayMS: 100,
		})
	}
	if err := st.InsertProxyHealthBatch(ctx, recs); err != nil {
		t.Fatal(err)
	}
	stats, err := st.queryProxyDelayStats(ctx, now.Add(-time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	if stats["Small"].avg != 50.5 || stats["Small"].p95 != 95 {
		t.Fatalf("Small stats=%+v, want avg=50.5 p95=95", stats["Small"])
	}
	if stats["Big"].avg != 100 || stats["Big"].p95 != 100 {
		t.Fatalf("Big stats=%+v, want avg=100 p95=100", stats["Big"])
	}

	// Verify recent fast-path + fallback in QueryProxyHistoryBatch.
	oldTS := now.Add(-10 * 24 * time.Hour)
	if err := st.InsertProxyHealthBatch(ctx, []ProxyHealthRecord{
		{TS: oldTS, GroupName: "G", NodeName: "OldOnly", Alive: true, DelayMS: 180},
	}); err != nil {
		t.Fatal(err)
	}
	hist, err := st.QueryProxyHistoryBatch(ctx, []string{"Small", "OldOnly"}, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hist["Small"]) != 5 || len(hist["OldOnly"]) != 1 || hist["OldOnly"][0].Delay != 180 {
		t.Fatalf("unexpected batch history: %+v", hist)
	}
}

func TestQueryGroupStatsSinglePassHostFilterAndCandidates(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	base := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Minute)

	sessions := []ConnSession{
		{
			ConnID: "1", Host: "a.example.com", Rule: "DomainSuffix", RulePayload: "a.example.com",
			Chain: []string{"Node-A", "AI-Primary"}, ChainHead: "Node-A",
			OpenTS: base.Add(-60 * time.Second), CloseTS: base, DurationMS: 59500,
			LastActiveTS: base.Add(-55 * time.Second), IdleBeforeCloseMS: 55000, UpBytes: 100, DownBytes: 200,
		},
		{
			ConnID: "2", Host: "b.example.com", Rule: "DomainSuffix", RulePayload: "b.example.com",
			Chain: []string{"Node-B", "AI-Primary"}, ChainHead: "Node-B",
			OpenTS: base.Add(-120 * time.Second), CloseTS: base.Add(10 * time.Second), DurationMS: 120000,
			LastActiveTS: base.Add(5 * time.Second), IdleBeforeCloseMS: 5000, UpBytes: 300, DownBytes: 400,
		},
	}
	if err := st.InsertConnSessions(ctx, sessions); err != nil {
		t.Fatal(err)
	}

	if _, err := st.InsertAgyEvents(ctx, []AgyEvent{{TS: base, Host: "a.example.com"}}); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultDetection()
	rep, err := st.QueryGroupStatsWithDetection(ctx, "AI-Primary", base.Add(-time.Hour), base.Add(time.Hour), "a.example.com", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if rep.ClosedCount != 1 || rep.AnomalyDropCount != 1 {
		t.Fatalf("expected host-filtered closed=1 anomaly=1, got %+v", rep)
	}
	if len(rep.Domains) != 1 || rep.Domains[0].Host != "a.example.com" || rep.Domains[0].CliffDrops != 1 {
		t.Fatalf("unexpected Domains: %+v", rep.Domains)
	}
	// CandidateStats intentionally covers all hosts inside the group, while cliff attribution follows hostExact.
	if rep.CandidateStats["Node-A"].ConnCount != 1 || rep.CandidateStats["Node-A"].CliffDrops != 1 {
		t.Fatalf("unexpected Node-A candidate stat: %+v", rep.CandidateStats["Node-A"])
	}
	if rep.CandidateStats["Node-B"].ConnCount != 1 || rep.CandidateStats["Node-B"].CliffDrops != 0 {
		t.Fatalf("unexpected Node-B candidate stat: %+v", rep.CandidateStats["Node-B"])
	}
}
