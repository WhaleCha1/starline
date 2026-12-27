package store

import (
	"fmt"
	"testing"
	"time"

	"starline/internal/config"
)

func TestUsageWindowAndEvidence(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	start := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	proxy := []string{"private exit", "relay", "Work"}
	records := []ConnSession{
		{CloseTS: start.Add(-time.Millisecond), UpBytes: 10000},
		{CloseTS: end.Add(time.Millisecond), UpBytes: 10000},
		{CloseTS: start, Host: "API.OPENAI.COM.", Process: "CODEX.exe", Chain: proxy, DurationMS: 60000, IdleBeforeCloseMS: 59000, UpBytes: 100},
		{CloseTS: end, Process: "codex.exe", Chain: proxy, DurationMS: 60000, IdleBeforeCloseMS: 59000, DownBytes: 40},
		{CloseTS: end, Host: "notapi.openai.com", Process: "node.exe", Chain: []string{"DIRECT"}, UpBytes: 1},
		{CloseTS: end, Host: "api.openai.com.example", Process: "notcodex.exe", Chain: []string{"private exit"}, IdleBeforeCloseMS: 90000, DurationMS: 90000, UpBytes: 1},
		{CloseTS: end, Host: "api.openai.com", Process: "codex.exe", Chain: proxy, IsTransport: true, UpBytes: 10000},
	}
	if err := st.InsertConnSessions(ctx, records); err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertAgyEvents(ctx, []AgyEvent{{TS: start.Add(-time.Second), Host: "api.openai.com", SourceFile: "demo", LineNo: 1}}); err != nil {
		t.Fatal(err)
	}
	want := UsageCounts{ClosedCount: 4, UpBytes: 102, DownBytes: 40, AnomalyDropCount: 1, SuspectedTimeoutCount: 1, IdleRecycleCount: 1}
	for _, tc := range []struct {
		by        string
		limit     int
		keys      []string
		evidence  []string
		truncated bool
	}{
		{"", 0, nil, nil, false},
		{"app", 1, []string{"codex.exe"}, []string{"process"}, true},
		{"service", 3, []string{"chatgpt", "codex.exe", "unknown"}, []string{"exact_host", "ai_client", "unknown"}, false},
		{"group", 3, []string{"Work", "DIRECT", "unknown"}, []string{"outer_group", "terminal", "unknown"}, false},
	} {
		got, err := st.QueryUsage(ctx, start, end, config.DefaultDetection(), tc.by, tc.limit, map[string]string{"api.openai.com": "chatgpt"})
		if err != nil || got.Earliest != FormatTime(start) || got.Total != want || got.Truncated != tc.truncated || len(got.Rows) != len(tc.keys) {
			t.Fatalf("by=%q got %+v, err=%v", tc.by, got, err)
		}
		for i, row := range got.Rows {
			if row.Key != tc.keys[i] || row.Evidence != tc.evidence[i] {
				t.Errorf("by=%q row %d: %+v", tc.by, i, row)
			}
		}
		if tc.by == "service" && (got.Rows[0].AnomalyDropCount != 1 || got.Rows[1].SuspectedTimeoutCount != 1 || got.Rows[2].IdleRecycleCount != 1) {
			t.Errorf("classification lost: %+v", got.Rows)
		}
	}
}

func TestUsageNoSessionPageCap(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	end := time.Now()
	records := make([]ConnSession, 1010)
	for i := range records {
		records[i] = ConnSession{ConnID: fmt.Sprint(i), CloseTS: end, Process: "demo.exe", UpBytes: 1}
	}
	if err := st.InsertConnSessions(t.Context(), records); err != nil {
		t.Fatal(err)
	}
	got, err := st.QueryUsage(t.Context(), end.Add(-time.Minute), end, config.DefaultDetection(), "app", 1, nil)
	if err != nil || got.Truncated || got.Total.ClosedCount != 1010 || len(got.Rows) != 1 || got.Rows[0].UpBytes != 1010 {
		t.Fatalf("usage %+v err=%v", got, err)
	}
}
