package logging

import (
	"slices"
	"testing"
	"time"
)

func TestSummaryWindowAndCoverage(t *testing.T) {
	m, err := NewManager("", "silent")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	start := time.Date(2026, 2, 13, 23, 58, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	if result := m.Summarize(LogFilter{}, start, end, time.Hour); result.Earliest != nil || !result.Truncated || result.Buckets == nil {
		t.Fatal(result)
	}
	add := func(ts time.Time, source, level string) {
		m.Emit(source, level, "event", func(e *Entry) { e.TS = ts.Format(time.RFC3339Nano) })
	}
	add(start.Add(-time.Minute), "previous", "info")
	add(start, "system", "warn")
	add(start.Add(time.Minute), "system", "warn")
	add(start.Add(2*time.Minute).In(time.FixedZone("test", 3600)), "system", "error")
	add(start.Add(2*time.Minute), "kernel", "warn")
	add(start.Add(2*time.Minute), "kernel", "error")
	add(end, "kernel", "warn")
	add(end.Add(time.Millisecond), "future", "warn")
	filter := LogFilter{Level: "warn", Limit: 1}
	got := m.Summarize(filter, start, end, 5*time.Minute)
	midnight := start.Add(2 * time.Minute)
	want := []LogBucket{
		{start.Truncate(5 * time.Minute), "system", "warn", 2},
		{midnight, "kernel", "error", 1},
		{midnight, "kernel", "warn", 1},
		{midnight, "system", "error", 1},
		{end.Truncate(5 * time.Minute), "kernel", "warn", 1},
	}
	if got.Total != 6 || got.Truncated || got.Earliest == nil || !got.Earliest.Equal(start.Add(-time.Minute)) || !slices.Equal(got.Buckets, want) {
		t.Fatalf("unexpected summary: %+v", got)
	}
	daily := m.Summarize(LogFilter{Source: "system"}, start.Add(-time.Hour), end, 24*time.Hour)
	if !daily.Truncated || daily.Total != 3 || len(daily.Buckets) != 2 || !daily.Buckets[1].Start.Equal(midnight) {
		t.Fatal(daily)
	}
}

func TestSummaryAfterRingEviction(t *testing.T) {
	m, err := NewManager("", "silent")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	start := time.Now().UTC().Add(-time.Hour)
	m.Info("old", "evicted", func(e *Entry) { e.TS = start.Format(time.RFC3339Nano) })
	for i := 0; i < RingBufferCapacity; i++ {
		m.Warn("system", "entry")
	}
	got := m.Summarize(LogFilter{}, start, time.Now(), time.Hour)
	if !got.Truncated || got.Total != RingBufferCapacity || got.DroppedCount != 0 {
		t.Fatal(got)
	}
}
