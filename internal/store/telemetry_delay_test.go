package store

import (
	"context"
	"testing"
	"time"
)

func TestProxyDelayStatsPeriodicSamples(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(4095 * time.Second)
	var records []ProxyHealthRecord
	for i := 0; i < 4096; i++ {
		ts := start.Add(time.Duration(i) * time.Second)
		// A fixed stride of two always sees the same half of each sequence.
		records = append(records,
			ProxyHealthRecord{TS: ts, NodeName: "alternating", DelayMS: 10 + (i%2)*890},
			ProxyHealthRecord{TS: ts, NodeName: "opposite", DelayMS: 400 - (i%2)*300},
			// The second half must still be sampled after the reservoir fills.
			ProxyHealthRecord{TS: ts, NodeName: "tail", DelayMS: 10 + (i/2048)*890},
		)
		if i < 20 {
			records = append(records, ProxyHealthRecord{TS: ts, NodeName: "small", DelayMS: i + 1})
		}
	}
	records = append(records,
		ProxyHealthRecord{TS: start.Add(-time.Second), NodeName: "small", DelayMS: 9999},
		ProxyHealthRecord{TS: end.Add(time.Second), NodeName: "small", DelayMS: 9999},
		ProxyHealthRecord{TS: start, NodeName: "invalid", DelayMS: 0},
		ProxyHealthRecord{TS: end, NodeName: "invalid", DelayMS: -1},
	)
	if err := st.InsertProxyHealthBatch(ctx, records); err != nil {
		t.Fatal(err)
	}
	stats, err := st.queryProxyDelayStats(ctx, start, end)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]delayStats{
		"alternating": {avg: 455, p95: 900},
		"opposite":    {avg: 250, p95: 400},
		"tail":        {avg: 455, p95: 900},
		"small":       {avg: 10.5, p95: 19},
	}
	if len(stats) != len(want) {
		t.Fatalf("unexpected nodes: %v", stats)
	}
	for node, expected := range want {
		if got := stats[node]; got != expected {
			t.Errorf("%s: got %+v, want %+v", node, got, expected)
		}
	}
}
