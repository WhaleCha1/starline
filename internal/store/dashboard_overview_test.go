package store

import (
	"testing"
	"time"

	"starline/internal/config"
)

func TestDashboardOverviewWindowBoundaries(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	midnight := time.Date(2026, 12, 28, 0, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))
	latest := midnight.Add(time.Hour)
	records := []ConnSession{
		{ConnID: "before", Host: "api.example", CloseTS: midnight.Add(-time.Second), DurationMS: 60000, IdleBeforeCloseMS: 55000, ChainHead: "proxy", UpBytes: 500, IsAIHost: true},
		{ConnID: "midnight", Host: "api.example", CloseTS: midnight, DurationMS: 90000, IdleBeforeCloseMS: 90000, ChainHead: "proxy", UpBytes: 2, DownBytes: 5, IsAIHost: true},
		{ConnID: "last", CloseTS: latest, DurationMS: 120000, IdleBeforeCloseMS: 120000, ChainHead: "proxy", UpBytes: 3, DownBytes: 7},
	}
	if err := st.InsertConnSessions(ctx, records); err != nil {
		t.Fatal(err)
	}
	// This error is outside today's reporting window but inside the correlation pad.
	if _, err := st.InsertAgyEvents(ctx, []AgyEvent{{TS: midnight.Add(-time.Second), Host: "api.example", SourceFile: "x", LineNo: 1}}); err != nil {
		t.Fatal(err)
	}
	today := OverviewStats{ClosedCount: 2, LongestAIDurationMS: 90000, AnomalyDropCount: 1, CliffDropCount: 1, IdleRecycleCount: 1}
	long := today
	long.ClosedCount++
	long.AnomalyDropCount++
	long.CliffDropCount++
	long.AgyRetryCount++
	for _, tc := range []struct {
		since time.Time
		want  OverviewStats
	}{
		{midnight.Add(-time.Hour), long},
		{midnight, today},
		{latest.Add(time.Microsecond), OverviewStats{ClosedCount: 1, IdleRecycleCount: 1}},
		{latest.Add(time.Millisecond), OverviewStats{}},
	} {
		got, err := st.QueryDashboardOverview(ctx, tc.since, midnight, config.DefaultDetection())
		if err != nil || got.Window != tc.want || got.Today != today || got.TodayUpBytes != 5 || got.TodayDownBytes != 12 {
			t.Errorf("since %s: got %+v, want window %+v today %+v, err=%v", tc.since, got, tc.want, today, err)
		}
	}
}

func TestTimeoutEvidenceMatchesExactHostAndWindow(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	at := time.Now().UTC().Truncate(time.Second)
	var rows []ConnSession
	for _, h := range []string{"APP.Example.", "sub.app.example", "unrelated.example", ""} {
		rows = append(rows, ConnSession{ConnID: h, Host: h, Chain: []string{"Proxy", "Group"}, CloseTS: at, DurationMS: 110523, IdleBeforeCloseMS: 59998, CliffBucket: "59s"})
	}
	if err := st.InsertConnSessions(ctx, rows); err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertAgyEvents(ctx, []AgyEvent{
		{TS: at.Add(time.Second), Host: "app.example", LineNo: 1},
		{TS: at, Host: "", LineNo: 2},
		{TS: at.Add(-30 * time.Second), Host: "unrelated.example", LineNo: 3},
	}); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultDetection()
	since := at.Add(-time.Minute)
	f := SessionFilter{Since: since}
	res, err := st.QuerySessionsWithDetection(ctx, f, cfg)
	if err != nil || res.TotalCount != 4 || res.AnomalyDropCount != 1 || res.SuspectedTimeoutCount != 3 || res.IdleRecycleCount != 0 {
		t.Fatalf("mixed closes: %+v, %v", res, err)
	}
	for _, item := range res.Items {
		if item.Session.Host == "APP.Example." {
			continue
		}
		if item.Class.CloseReason != CloseReasonSuspectedTimeout || item.Class.MatchedWindowS != 60 || item.Class.CorrelatedError || item.Session.CliffBucket != "" {
			t.Fatalf("unrelated host or raw bucket was treated as evidence: %+v", item)
		}
	}
	f.CliffOnly = true
	confirmed, err := st.QuerySessionsWithDetection(ctx, f, cfg)
	if err != nil || confirmed.TotalCount != 1 || len(confirmed.Items) != 1 || confirmed.Items[0].Session.Host != "APP.Example." || !confirmed.Items[0].Class.CorrelatedError {
		t.Fatalf("confirmed only: %+v, %v", confirmed, err)
	}
	rep, err := st.QueryGroupStatsWithDetection(ctx, "Group", since, at, "", cfg)
	if err != nil || rep.AnomaliesBySecond[FormatTime(at)] != 1 || rep.SuspectedTimeoutCount != 3 {
		t.Fatalf("live activity: %+v, %v", rep, err)
	}
}
