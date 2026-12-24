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
