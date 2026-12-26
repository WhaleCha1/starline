package collector

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"starline/internal/mihomo"
	"starline/internal/store"
)

func TestProxyPollerGroupDedupAndHeartbeat(t *testing.T) {
	poller := NewProxyPoller(nil, nil, time.Minute)
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	mk := func(delay int, alive bool) map[string]mihomo.ProxyInfo {
		return map[string]mihomo.ProxyInfo{
			"AI": {
				Name: "AI", Type: "Selector", Now: "NodeA", Alive: alive,
				History: []mihomo.DelayHistory{{Time: t0.Format(time.RFC3339), Delay: delay}},
			},
		}
	}

	recs, _ := poller.ingestProxies(mk(100, true), t0, t0)
	if len(recs) != 1 {
		t.Fatalf("first poll want 1 record, got %d", len(recs))
	}
	// Minor jitter (<15ms) within 5m heartbeat must be suppressed.
	recs, _ = poller.ingestProxies(mk(108, true), t0.Add(time.Minute), t0.Add(time.Minute))
	if len(recs) != 0 {
		t.Fatalf("unchanged group within heartbeat want 0 records, got %d", len(recs))
	}
	// >=15ms jump emits immediately.
	recs, _ = poller.ingestProxies(mk(125, true), t0.Add(2*time.Minute), t0.Add(2*time.Minute))
	if len(recs) != 1 {
		t.Fatalf("delay jump want 1 record, got %d", len(recs))
	}
	// 5m heartbeat emits even with identical state.
	recs, _ = poller.ingestProxies(mk(125, true), t0.Add(7*time.Minute), t0.Add(7*time.Minute))
	if len(recs) != 1 {
		t.Fatalf("heartbeat want 1 record, got %d", len(recs))
	}
}

func TestAgyTailerOversizedLineAndYearRollover(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "cli-20261231_235900.log")
	huge := append([]byte("I1231 23:59:59.000000   100 server.go:1] "), bytes.Repeat([]byte("A"), 400*1024)...)
	huge = append(huge, '\n')
	nextLine := []byte("E0101 00:01:02.000000   100 client.go:42] Post \"https://api.example.com/v1\": unexpected EOF\n")
	if err := os.WriteFile(logPath, append(huge, nextLine...), 0o600); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	tailer := NewAgyTailer(dir, st, time.Second, 10, 0)
	tailer.ScanOnce(context.Background())

	evs, err := st.QueryAgyEvents(context.Background(), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), "", 10)
	if err != nil || len(evs) != 1 {
		t.Fatalf("expected 1 event after oversized line, got len=%d err=%v", len(evs), err)
	}
	want := time.Date(2027, time.January, 1, 0, 1, 2, 0, time.Local)
	if !evs[0].TS.Equal(want) {
		t.Fatalf("expected Dec 31 -> Jan 1 rollover to %s, got %s", want, evs[0].TS)
	}
	// Verify reverse rollover (Jan 1 file with Dec 31 line).
	evRev, ok := ParseAgyLineWithOptions("cli-20270101_000010.log", 1, `E1231 23:59:58.000000   100 client.go:1] unexpected EOF`, 2027, time.UTC, nil, "")
	if !ok || evRev.TS.Year() != 2026 || evRev.TS.Month() != time.December {
		t.Fatalf("expected reverse rollover to 2026-12, got ok=%v ts=%v", ok, evRev.TS)
	}
	// Verify cursor offset matches exact file size even though the oversized line was truncated in memory.
	tailer.mu.RLock()
	cur := tailer.cursors["cli-20261231_235900.log"]
	tailer.mu.RUnlock()
	if cur == nil || cur.offset != int64(len(huge)+len(nextLine)) || cur.lineNo != 2 {
		t.Fatalf("unexpected cursor after huge line: %+v want offset=%d line=2", cur, len(huge)+len(nextLine))
	}
}

func TestActivityRingPendingCapAndNodePrune(t *testing.T) {
	a := newActivityStore()
	base := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)

	for i := 0; i < MaxPendingBucketMinutes+25; i++ {
		minTS := base.Add(time.Duration(i) * time.Minute).Unix()
		a.recordBucket(minTS, AllGroupsKey, 10, 20, 1000, false, "", "n1")
	}
	if len(a.pending) != MaxPendingBucketMinutes {
		t.Fatalf("expected pending capped at %d, got %d", MaxPendingBucketMinutes, len(a.pending))
	}
	if _, exists := a.pending[base.Unix()]; exists {
		t.Fatalf("expected oldest minute bucket evicted")
	}
	// Stale bucket older than oldest retained must be ignored.
	a.recordBucket(base.Add(-time.Minute).Unix(), AllGroupsKey, 1, 1, 1, false, "", "n1")
	if len(a.pending) != MaxPendingBucketMinutes {
		t.Fatalf("stale insert broke cap: %d", len(a.pending))
	}

	// Simulate full intern table with only one actively referenced tail node.
	keptID := a.internNode("active-node")
	gr := a.getOrCreateGroup(AllGroupsKey)
	gr.pushOrMerge(groupRingSlot{tsSec: uint32(base.Unix()), tailNodeID: keptID, state: ActivityStateDownload})
	for i := len(a.nodeNames); i < math.MaxUint16; i++ {
		name := fmt.Sprintf("old-%d", i)
		a.nodeIDs[name] = uint16(i)
		a.nodeNames = append(a.nodeNames, name)
	}
	newID := a.internNode("brand-new-node")
	if newID == 0 || a.nodeName(newID) != "brand-new-node" {
		t.Fatalf("expected internNode to prune unused entries and assign valid id, got %d (%q)", newID, a.nodeName(newID))
	}
	if a.nodeName(gr.slots[0].tailNodeID) != "active-node" {
		t.Fatalf("expected referenced slot tailNode remapped to active-node, got %q", a.nodeName(gr.slots[0].tailNodeID))
	}
}

func TestConnTrackerPreExistingConnZeroDeltaBaseline(t *testing.T) {
	tr := NewConnTracker(nil, nil, time.Second)
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	// Connection opened 1 hour ago with 5 GiB cumulative counters.
	tr.IngestSnapshot([]mihomo.Connection{
		{
			ID:       "old-big",
			Start:    t0.Add(-time.Hour).Format(time.RFC3339Nano),
			Upload:   2 << 30,
			Download: 3 << 30,
			Chains:   []string{"Exit-A", "AI-Primary"},
			Metadata: mihomo.Metadata{Host: "api.example.com"},
		},
	}, t0)

	series := tr.GroupActivity("AI-Primary", 15*time.Minute, t0)
	if len(series.Segments) != 1 || series.Segments[0].UpDelta != 0 || series.Segments[0].DownDelta != 0 {
		t.Fatalf("expected zero delta baseline for pre-existing conn, got %+v", series.Segments)
	}

	// Next tick records only incremental delta.
	t1 := t0.Add(time.Second)
	tr.IngestSnapshot([]mihomo.Connection{
		{
			ID:       "old-big",
			Start:    t0.Add(-time.Hour).Format(time.RFC3339Nano),
			Upload:   (2 << 30) + 123,
			Download: (3 << 30) + 456,
			Chains:   []string{"Exit-A", "AI-Primary"},
			Metadata: mihomo.Metadata{Host: "api.example.com"},
		},
	}, t1)

	series = tr.GroupActivity("AI-Primary", 15*time.Minute, t1)
	last := series.Segments[len(series.Segments)-1]
	if last.UpDelta != 123 || last.DownDelta != 456 {
		t.Fatalf("expected incremental delta (123, 456), got (%d, %d)", last.UpDelta, last.DownDelta)
	}
}
