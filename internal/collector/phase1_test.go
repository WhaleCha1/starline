package collector

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"starline/internal/logging"
	"starline/internal/mihomo"
	"starline/internal/store"
)

func TestProxyPollerRecordExpectedSwitchDedupe(t *testing.T) {
	poller := NewProxyPoller(nil, nil, 60*time.Second)
	t0 := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	snapA := func() map[string]mihomo.ProxyInfo {
		return map[string]mihomo.ProxyInfo{
			"AI-Primary": {Name: "AI-Primary", Type: "Selector", Now: "Exit-A", Alive: true},
		}
	}
	snapB := func() map[string]mihomo.ProxyInfo {
		return map[string]mihomo.ProxyInfo{
			"AI-Primary": {Name: "AI-Primary", Type: "Selector", Now: "Exit-B", Alive: true},
		}
	}

	// Initial baseline: A.
	_, sw := poller.ingestProxies(snapA(), t0, t0)
	if len(sw) != 0 {
		t.Fatalf("expected 0 switches on baseline, got %d", len(sw))
	}

	// Control-plane API switches to B at t0+10s and notifies poller.
	apiAt := t0.Add(10 * time.Second)
	poller.recordExpectedSwitchAt("AI-Primary", "Exit-B", apiAt)

	// In-flight poll started at t0+9s (before API switch finished) still sees A -> must NOT emit bogus switch B->A!
	_, sw = poller.ingestProxies(snapA(), t0.Add(9*time.Second), t0.Add(11*time.Second))
	if len(sw) != 0 {
		t.Fatalf("expected 0 switches for stale in-flight poll, got %+v", sw)
	}

	// Next regular poll at t0+60s sees B -> must NOT double-write A->B!
	_, sw = poller.ingestProxies(snapB(), t0.Add(60*time.Second), t0.Add(60*time.Second))
	if len(sw) != 0 {
		t.Fatalf("expected 0 duplicate switches after RecordExpectedSwitch, got %+v", sw)
	}

	// Genuine external UI switch B->A at t0+120s MUST still be detected with source="poller"!
	_, sw = poller.ingestProxies(snapA(), t0.Add(120*time.Second), t0.Add(120*time.Second))
	if len(sw) != 1 {
		t.Fatalf("expected 1 external switch, got %+v", sw)
	}
	if sw[0].FromNode != "Exit-B" || sw[0].ToNode != "Exit-A" || sw[0].Source != "poller" {
		t.Fatalf("unexpected external switch record: %+v", sw[0])
	}
}

func TestActivityRingMemoryAndAIConnectionRetention(t *testing.T) {
	store.SetLongConnWatch([]string{"api.example.com"}, nil, []string{"AI-"})
	t.Cleanup(func() { store.SetLongConnWatch(nil, nil, nil) })

	peak := PeakSlotMemoryBytes()
	const limit = 2 * 1024 * 1024
	if peak > limit {
		t.Fatalf("peak ring slot memory %d exceeds 2MB limit (%d)", peak, limit)
	}

	tr := NewConnTracker(nil, nil, time.Second)
	t0 := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	conns := make([]mihomo.Connection, 0, 80)
	// Add 10 AI connections first.
	for i := 0; i < 10; i++ {
		conns = append(conns, mihomo.Connection{
			ID:       fmt.Sprintf("ai-%d", i),
			Start:    t0.Add(-10 * time.Second).Format(time.RFC3339Nano),
			Upload:   100,
			Download: 200,
			Chains:   []string{"Exit-A", "AI-Primary"},
			Metadata: mihomo.Metadata{Host: "api.example.com"},
		})
	}
	// Add 70 non-AI connections (exceeds cap of 64).
	for i := 0; i < 70; i++ {
		conns = append(conns, mihomo.Connection{
			ID:       fmt.Sprintf("web-%d", i),
			Start:    t0.Add(-time.Duration(i) * time.Second).Format(time.RFC3339Nano),
			Upload:   50,
			Download: 50,
			Chains:   []string{"Edge-1", "Edge-Pool"},
			Metadata: mihomo.Metadata{Host: "example.com"},
		})
	}

	tr.IngestSnapshot(conns, t0)

	if got := len(tr.ring.conns); got > MaxTrackedConnRings {
		t.Fatalf("expected ring conn count <= %d, got %d", MaxTrackedConnRings, got)
	}
	// Every AI connection MUST survive eviction.
	for i := 0; i < 10; i++ {
		if _, ok := tr.ConnActivity(fmt.Sprintf("ai-%d", i), 15*time.Minute, t0); !ok {
			t.Fatalf("expected AI connection ai-%d to be retained", i)
		}
	}
}

func TestActivityBucketsFlushToSQLite(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	tr := NewConnTracker(nil, st, time.Second)
	t0 := time.Date(2026, 12, 22, 10, 0, 5, 0, time.UTC)

	tr.IngestSnapshot([]mihomo.Connection{
		{
			ID:       "c1",
			Start:    t0.Format(time.RFC3339Nano),
			Upload:   100,
			Download: 500,
			Chains:   []string{"Exit-A", "AI-Auto", "AI-Primary"},
			Metadata: mihomo.Metadata{Host: "api.example.com"},
		},
	}, t0)

	// Idle for 59s then drop.
	t1 := t0.Add(59 * time.Second)
	tr.IngestSnapshot(nil, t1)

	ctx := context.Background()
	if err := tr.FlushActivityBuckets(ctx, t1.Add(time.Minute), false); err != nil {
		t.Fatalf("FlushActivityBuckets: %v", err)
	}

	allRows, err := st.QueryActivityBuckets(ctx, AllGroupsKey, t0.Add(-time.Minute), t1.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("QueryActivityBuckets(__all__): %v", err)
	}
	if len(allRows) == 0 {
		t.Fatalf("expected __all__ activity bucket row")
	}
	var totalDrops, totalCliffs int64
	var maxIdle int64
	var tail string
	for _, b := range allRows {
		totalDrops += b.DropCount
		totalCliffs += b.CliffCount
		if b.IdleMSMax > maxIdle {
			maxIdle = b.IdleMSMax
		}
		if b.DominantTailNode != "" {
			tail = b.DominantTailNode
		}
	}
	if totalDrops != 1 || totalCliffs != 1 {
		t.Fatalf("expected 1 drop and 1 cliff, got drops=%d cliffs=%d", totalDrops, totalCliffs)
	}
	if maxIdle != 59000 {
		t.Fatalf("expected idle_ms_max=59000, got %d", maxIdle)
	}
	if tail != "Exit-A" {
		t.Fatalf("expected dominant_tail_node=Exit-A, got %q", tail)
	}

	aiSeries := tr.GroupActivity("AI-Primary", 15*time.Minute, t1)
	if aiSeries.Scope != "group" || aiSeries.ResolutionS != 1 || aiSeries.Bucketed {
		t.Fatalf("unexpected group series metadata: %+v", aiSeries)
	}
	if len(aiSeries.Segments) == 0 {
		t.Fatalf("expected non-empty AI-Primary segments")
	}
}

func TestLogStreamReconnectAndWarnErrorPersistence(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintln(w, `{"type":"info","payload":"normal connection"}`)
		_, _ = fmt.Fprintln(w, `{"type":"warning","payload":"dial timeout 203.0.113.99"}`)
		_, _ = fmt.Fprintln(w, `{"type":"error","payload":"stream failed /sub-deadbeef.yaml"}`)
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		<-r.Context().Done()
	}))
	defer srv.Close()

	dbPath := filepath.Join(t.TempDir(), "logs.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	lm, err := logging.NewManager("", "debug")
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	lm.AttachStore(st)

	client := mihomo.NewClient(srv.URL, "")
	ls := NewLogStream(client, lm, "debug")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ls.Run(ctx)
	}()

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if len(lm.Query(logging.LogFilter{Source: "mihomo"})) >= 3 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	<-done
	_ = lm.Close()

	if hits.Load() < 2 {
		t.Fatalf("expected LogStream reconnect after HTTP 500, hits=%d", hits.Load())
	}
	ringEntries := lm.Query(logging.LogFilter{Source: "mihomo"})
	if len(ringEntries) != 3 {
		t.Fatalf("expected all 3 mihomo log entries in ring buffer, got %d", len(ringEntries))
	}

	dbRows, err := st.QuerySystemLogs(context.Background(), store.SystemLogFilter{Source: "mihomo", Limit: 50})
	if err != nil {
		t.Fatalf("QuerySystemLogs: %v", err)
	}
	if len(dbRows) != 2 {
		t.Fatalf("expected ONLY warn/error (2 rows) persisted to SQLite, got %d (%+v)", len(dbRows), dbRows)
	}
	for _, row := range dbRows {
		if row.Level != "warn" && row.Level != "error" {
			t.Fatalf("unexpected persisted level %q", row.Level)
		}
	}
}

func TestFlushActivityBucketsZeroLossAndAdditiveRestart(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "flush.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	t0 := time.Date(2026, 12, 24, 12, 0, 5, 0, time.UTC)
	tr1 := NewConnTracker(nil, st, time.Second)
	tr1.IngestSnapshot([]mihomo.Connection{
		{
			ID:       "c1",
			Start:    t0.Format(time.RFC3339Nano),
			Upload:   100,
			Download: 300,
			Chains:   []string{"Exit-A", "AI-Primary"},
			Metadata: mihomo.Metadata{Host: "api.example.com"},
		},
	}, t0)

	// Cancelled context simulates a transient DB write failure -> pending buckets MUST stay intact.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := tr1.FlushActivityBuckets(canceledCtx, t0.Add(time.Minute), false); err == nil {
		t.Fatalf("expected FlushActivityBuckets error on canceled ctx")
	}

	// Retry succeeds and persists the retained bucket cleanly.
	ctx := context.Background()
	if err := tr1.FlushActivityBuckets(ctx, t0.Add(time.Minute), false); err != nil {
		t.Fatalf("retry FlushActivityBuckets: %v", err)
	}

	// Simulate restart in the SAME minute with a fresh ConnTracker writing to the same DB.
	tr2 := NewConnTracker(nil, st, time.Second)
	tr2.IngestSnapshot([]mihomo.Connection{
		{
			ID:       "c2",
			Start:    t0.Add(10 * time.Second).Format(time.RFC3339Nano),
			Upload:   250,
			Download: 700,
			Chains:   []string{"Exit-B", "AI-Primary"},
			Metadata: mihomo.Metadata{Host: "api.example.com"},
		},
	}, t0.Add(10*time.Second))
	tr2.IngestSnapshot(nil, t0.Add(69*time.Second)) // 59s idle cliff in next minute bucket
	if err := tr2.FlushActivityBuckets(ctx, t0.Add(2*time.Minute), true); err != nil {
		t.Fatalf("tr2 FlushActivityBuckets: %v", err)
	}

	rows, err := st.QueryActivityBuckets(ctx, AllGroupsKey, t0.Add(-time.Minute), t0.Add(3*time.Minute))
	if err != nil {
		t.Fatalf("QueryActivityBuckets: %v", err)
	}
	if len(rows) == 0 {
		t.Fatalf("expected rows for __all__")
	}
	firstMin := rows[0]
	if firstMin.UpDelta != 350 || firstMin.DownDelta != 1000 {
		t.Fatalf("expected additive same-minute totals (350, 1000), got (%d, %d)", firstMin.UpDelta, firstMin.DownDelta)
	}

	// Verify concurrent tick delta subtraction during commitFlushedBuckets.
	tr3 := NewConnTracker(nil, st, time.Second)
	m := t0.Add(5 * time.Minute)
	tr3.ring.recordBucket(m.Truncate(time.Minute).Unix(), AllGroupsKey, 100, 200, 5000, false, "", "Exit-A")
	snaps := tr3.ring.snapshotBuckets(m.Add(time.Minute), false)
	if len(snaps) != 1 {
		t.Fatalf("expected 1 snapshot, got %d", len(snaps))
	}
	// Simulate concurrent tick arriving before commit.
	tr3.ring.recordBucket(m.Truncate(time.Minute).Unix(), AllGroupsKey, 40, 60, 2000, true, "59s", "Exit-B")
	tr3.ring.commitFlushedBuckets(snaps)
	agg := tr3.ring.pending[m.Truncate(time.Minute).Unix()][AllGroupsKey]
	if agg == nil {
		t.Fatalf("expected residual pending agg after concurrent tick")
	}
	if agg.upDelta != 40 || agg.downDelta != 60 || agg.dropCount != 1 || agg.cliffCount != 1 || agg.dominantTail() != "Exit-B" {
		t.Fatalf("unexpected residual agg: up=%d down=%d drop=%d cliff=%d tail=%q", agg.upDelta, agg.downDelta, agg.dropCount, agg.cliffCount, agg.dominantTail())
	}
}

func TestProxyPollerClientResetExpectedTTLAndBatchSwitches(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 13, 0, 0, 0, time.UTC)
	poller := NewProxyPoller(nil, nil, 60*time.Second)

	snapA := map[string]mihomo.ProxyInfo{
		"G1": {Name: "G1", Type: "Selector", Now: "A", Alive: true},
	}
	poller.ingestProxies(snapA, t0, t0)
	poller.recordExpectedSwitchAt("G1", "B", t0.Add(2*time.Second))

	// Past expectedSwitchTTL (10s), stale lastExpectedAt entry must be cleaned up.
	snapC := map[string]mihomo.ProxyInfo{
		"G1": {Name: "G1", Type: "Selector", Now: "C", Alive: true},
	}
	_, sw := poller.ingestProxies(snapC, t0.Add(time.Second), t0.Add(15*time.Second))
	if len(sw) != 1 || sw[0].FromNode != "B" || sw[0].ToNode != "C" {
		t.Fatalf("expected expired expectedSwitch to allow B->C switch, got %+v", sw)
	}
	if len(poller.lastExpectedAt) != 0 {
		t.Fatalf("expected expired lastExpectedAt deleted, got %+v", poller.lastExpectedAt)
	}

	// SetClient change / nil must clear lastNow, lastExpectedAt, latest.
	poller.recordExpectedSwitchAt("G1", "D", t0.Add(20*time.Second))
	poller.SetClient(&mihomo.Client{})
	if len(poller.lastNow) != 0 || len(poller.lastExpectedAt) != 0 || len(poller.latest) != 0 {
		t.Fatalf("expected poller state cleared on client change")
	}

	// End-to-end batch switch persistence via tick().
	var phase atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if phase.Load() == 0 {
			_, _ = fmt.Fprint(w, `{"proxies":{"G1":{"name":"G1","type":"Selector","now":"N1","alive":true},"G2":{"name":"G2","type":"Selector","now":"M1","alive":true}}}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"proxies":{"G1":{"name":"G1","type":"Selector","now":"N2","alive":true},"G2":{"name":"G2","type":"Selector","now":"M2","alive":true}}}`)
	}))
	defer srv.Close()

	dbPath := filepath.Join(t.TempDir(), "switches.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	poller2 := NewProxyPoller(mihomo.NewClient(srv.URL, ""), st, time.Minute)
	poller2.PollOnce(context.Background())
	phase.Store(1)
	poller2.PollOnce(context.Background())

	got, err := st.QueryProxySwitches(context.Background(), time.Now().UTC().Add(-time.Hour), 20)
	if err != nil {
		t.Fatalf("QueryProxySwitches: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 batched switches, got %d (%+v)", len(got), got)
	}
}

func TestActivityRingRecordConnTickDedupAndOverflow(t *testing.T) {
	ring := newActivityStore()
	t0 := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)

	// Overflow chain (>8 unique groups) must attribute to every unique group without panicking.
	chain := []string{"Node-0", "G1", "G2", "G1", "G3", "G4", "G5", "G6", "G7", "G8", "G9", "G10", "  "}
	ring.recordConnTick("conn-ovf", true, false, t0, t0, 10, 20, 0, false, "", chain)
	for i := 1; i <= 10; i++ {
		g := fmt.Sprintf("G%d", i)
		if ring.groups[g] == nil {
			t.Fatalf("expected overflow group %s recorded", g)
		}
	}

	// Single-hop chain attributes to __all__ and the single hop.
	ring.recordConnTick("conn-1hop", false, false, t0, t0, 5, 5, 0, false, "", []string{"DIRECT"})
	if ring.groups["DIRECT"] == nil {
		t.Fatalf("expected single-hop DIRECT recorded")
	}

	// Steady-state 4-hop chain should not allocate in recordConnTick.
	typical := []string{"Exit-A", "AI-Auto", "AI-Primary", "AI-Auto"}
	ring.recordConnTick("conn-fast", true, false, t0, t0, 1, 1, 0, false, "", typical)
	allocs := testing.AllocsPerRun(100, func() {
		ring.recordConnTick("conn-fast", true, false, t0, t0, 10, 20, 0, false, "", typical)
	})
	if allocs > 0 {
		t.Fatalf("expected 0 allocs in steady-state recordConnTick for typical chain, got %.2f", allocs)
	}
}

func TestProxyPollerLeafThrottlingAndPrune(t *testing.T) {
	poller := NewProxyPoller(nil, nil, 60*time.Second)
	t0 := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)

	makeSnap := func(leafAlive bool, leafDelay int, includeTemp bool) map[string]mihomo.ProxyInfo {
		m := map[string]mihomo.ProxyInfo{
			"AI-Group": {
				Name:    "AI-Group",
				Type:    "Selector",
				Now:     "Leaf-1",
				Alive:   true,
				History: []mihomo.DelayHistory{{Delay: 80}},
			},
			"Leaf-1": {
				Name:    "Leaf-1",
				Type:    "Shadowsocks",
				Alive:   leafAlive,
				History: []mihomo.DelayHistory{{Delay: leafDelay}},
			},
		}
		if includeTemp {
			m["Temp-Group"] = mihomo.ProxyInfo{
				Name:    "Temp-Group",
				Type:    "Selector",
				Now:     "Leaf-Temp",
				Alive:   true,
				History: []mihomo.DelayHistory{{Delay: 50}},
			}
			m["Leaf-Temp"] = mihomo.ProxyInfo{
				Name:    "Leaf-Temp",
				Type:    "Vmess",
				Alive:   true,
				History: []mihomo.DelayHistory{{Delay: 50}},
			}
		}
		return m
	}

	countByName := func(recs []store.ProxyHealthRecord) map[string]int {
		out := make(map[string]int, len(recs))
		for _, r := range recs {
			out[r.NodeName]++
		}
		return out
	}

	// Poll 1 (t0): initial baseline -> group + both leaves recorded.
	recs, _ := poller.ingestProxies(makeSnap(true, 100, true), t0, t0)
	cnt := countByName(recs)
	if cnt["AI-Group"] != 1 || cnt["Leaf-1"] != 1 || cnt["Temp-Group"] != 1 || cnt["Leaf-Temp"] != 1 {
		t.Fatalf("t0 expected all entries recorded, got %+v", cnt)
	}
	poller.recordExpectedSwitchAt("Temp-Group", "Leaf-Temp", t0)

	// Poll 2 (+60s): unchanged AI-Group & small Leaf-1 drift (+10ms < 15ms) -> both skipped.
	// Temp-Group & Leaf-Temp removed -> pruned from internal maps!
	t1 := t0.Add(60 * time.Second)
	recs, _ = poller.ingestProxies(makeSnap(true, 110, false), t1, t1)
	cnt = countByName(recs)
	if cnt["AI-Group"] != 0 || cnt["Leaf-1"] != 0 {
		t.Fatalf("t1 expected AI-Group=0 Leaf-1=0 (deduplicated within 5m), got %+v", cnt)
	}
	if _, ok := poller.lastNow["Temp-Group"]; ok {
		t.Fatalf("expected deleted Temp-Group pruned from lastNow")
	}
	if _, ok := poller.lastExpectedAt["Temp-Group"]; ok {
		t.Fatalf("expected deleted Temp-Group pruned from lastExpectedAt")
	}
	if _, ok := poller.lastHealthState["Temp-Group"]; ok {
		t.Fatalf("expected deleted Temp-Group pruned from lastHealthState")
	}
	if _, ok := poller.lastHealthState["Leaf-Temp"]; ok {
		t.Fatalf("expected deleted Leaf-Temp pruned from lastHealthState")
	}

	// Poll 3 (+120s): +14ms from baseline 100 -> still skipped (no baseline creep!).
	t2 := t0.Add(120 * time.Second)
	recs, _ = poller.ingestProxies(makeSnap(true, 114, false), t2, t2)
	cnt = countByName(recs)
	if cnt["AI-Group"] != 0 || cnt["Leaf-1"] != 0 {
		t.Fatalf("t2 expected AI-Group=0 Leaf-1=0, got %+v", cnt)
	}

	// Poll 4 (+180s): +15ms from baseline 100 -> MUST record Leaf-1 and reset baseline to (115, t3).
	t3 := t0.Add(180 * time.Second)
	recs, _ = poller.ingestProxies(makeSnap(true, 115, false), t3, t3)
	cnt = countByName(recs)
	if cnt["AI-Group"] != 0 || cnt["Leaf-1"] != 1 {
		t.Fatalf("t3 expected AI-Group=0 Leaf-1=1 (delay >=15ms), got %+v", cnt)
	}

	// Poll 5 (+240s): alive flips true -> false -> MUST record Leaf-1 immediately.
	t4 := t0.Add(240 * time.Second)
	recs, _ = poller.ingestProxies(makeSnap(false, 115, false), t4, t4)
	cnt = countByName(recs)
	if cnt["AI-Group"] != 0 || cnt["Leaf-1"] != 1 {
		t.Fatalf("t4 expected AI-Group=0 Leaf-1=1 (alive change), got %+v", cnt)
	}

	// Poll 6 (+4m59s after t4 = +539s after t0): AI-Group hits 5m heartbeat since t0; Leaf-1 still skipped.
	t5 := t4.Add(5*time.Minute - time.Second)
	recs, _ = poller.ingestProxies(makeSnap(false, 115, false), t5, t5)
	cnt = countByName(recs)
	if cnt["AI-Group"] != 1 || cnt["Leaf-1"] != 0 {
		t.Fatalf("t5 expected AI-Group=1 (5m heartbeat) Leaf-1=0 (before 5m heartbeat), got %+v", cnt)
	}

	// Poll 7 (+5m00s after t4 = +1s after t5): Leaf-1 hits 5m heartbeat; AI-Group skipped (just recorded at t5).
	t6 := t4.Add(5 * time.Minute)
	recs, _ = poller.ingestProxies(makeSnap(false, 115, false), t6, t6)
	cnt = countByName(recs)
	if cnt["AI-Group"] != 0 || cnt["Leaf-1"] != 1 {
		t.Fatalf("t6 expected AI-Group=0 Leaf-1=1 (5m heartbeat), got %+v", cnt)
	}

	// SetClient clears lastHealthState as well.
	poller.SetClient(&mihomo.Client{})
	if len(poller.lastHealthState) != 0 {
		t.Fatalf("expected lastHealthState cleared on SetClient, got %+v", poller.lastHealthState)
	}
}
