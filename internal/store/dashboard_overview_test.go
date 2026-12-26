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
		{ConnID: "before", CloseTS: midnight.Add(-time.Second), DurationMS: 60000, IdleBeforeCloseMS: 55000, ChainHead: "proxy", UpBytes: 500, IsAIHost: true},
		{ConnID: "midnight", CloseTS: midnight, DurationMS: 90000, IdleBeforeCloseMS: 90000, ChainHead: "proxy", UpBytes: 2, DownBytes: 5, IsAIHost: true},
		{ConnID: "last", CloseTS: latest, DurationMS: 120000, IdleBeforeCloseMS: 120000, ChainHead: "proxy", UpBytes: 3, DownBytes: 7},
	}
	if err := st.InsertConnSessions(ctx, records); err != nil {
		t.Fatal(err)
	}
	// This error is outside today's reporting window but inside the correlation pad.
	if _, err := st.InsertAgyEvents(ctx, []AgyEvent{{TS: midnight.Add(-time.Second), SourceFile: "x", LineNo: 1}}); err != nil {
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
