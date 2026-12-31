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
	"starline/internal/redact"
	"starline/internal/store"
)

func TestConnectionProcessFallback(t *testing.T) {
	if got := connectionProcess(mihomo.Metadata{Process: "keep.exe", ProcessPath: `C:\private\other.exe`}); got != "keep.exe" {
		t.Fatalf("expected explicit process preserved, got %q", got)
	}
	if got := connectionProcess(mihomo.Metadata{ProcessPath: `C:\Users\private\Demo.EXE`}); got != "demo.exe" {
		t.Fatalf("expected normalized basename demo.exe, got %q", got)
	}
	if got := connectionProcess(mihomo.Metadata{ProcessPath: `/opt/app/tool.exe`}); got != "tool.exe" {
		t.Fatalf("expected posix basename tool.exe, got %q", got)
	}
	if got := connectionProcess(mihomo.Metadata{ProcessPath: `C:\Users\private\not-an-exe`}); got != "" {
		t.Fatalf("expected non-exe path rejected, got %q", got)
	}
	if got := connectionProcess(mihomo.Metadata{ProcessPath: "C:\\bad\\\x00app.exe"}); got != "" {
		t.Fatalf("expected control char path rejected, got %q", got)
	}
}

func TestConnTrackerIdleAndFlush(t *testing.T) {
	redact.SetRelayGroups([]string{"Relay-Front"})
	redact.SetRelayKeywords([]string{"relay-kw"})
	store.SetLongConnWatch([]string{"api.example.com"}, nil, []string{"AI-"})
	t.Cleanup(func() {
		redact.SetRelayGroups(nil)
		redact.SetRelayKeywords(nil)
		store.SetLongConnWatch(nil, nil, nil)
	})

	tr := NewConnTracker(nil, nil, time.Second)
	t0 := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	// Tick 1: two connections appear (one AI host, one bare-IP relay dialer).
	closed := tr.IngestSnapshot([]mihomo.Connection{
		{
			ID:       "conn-ai",
			Start:    t0.Add(-5 * time.Second).Format(time.RFC3339Nano),
			Upload:   100,
			Download: 200,
			Chains:   []string{"Exit-A", "AI-Auto", "AI-Primary"},
			Metadata: mihomo.Metadata{
				Host:            "api.example.com",
				DestinationIP:   "198.51.100.1",
				DestinationPort: "443",
				Network:         "tcp",
				Process:         "client.exe",
			},
		},
		{
			ID:       "conn-relay",
			Start:    t0.Format(time.RFC3339Nano),
			Upload:   50,
			Download: 50,
			Chains:   []string{"COMPATIBLE", "Relay-Front-Pool", "Relay-Auto", "Relay-Front"},
			Metadata: mihomo.Metadata{
				Host:            "",
				DestinationIP:   "203.0.113.10",
				DestinationPort: "443",
				Network:         "tcp",
			},
		},
	}, t0)
	if len(closed) != 0 {
		t.Fatalf("expected 0 closed on first tick, got %d", len(closed))
	}

	// Ensure bare-IP / relay dst_ip is redacted.
	active := tr.Active(t0)
	if len(active) != 2 {
		t.Fatalf("expected 2 active, got %d", len(active))
	}
	for _, a := range active {
		if a.ID == "conn-relay" && a.DstIP != "" {
			t.Fatalf("expected relay dst_ip to be redacted, got %q", a.DstIP)
		}
	}

	// Tick 2 (+50s): conn-ai has NO byte changes -> idle grows.
	t1 := t0.Add(50 * time.Second)
	closed = tr.IngestSnapshot([]mihomo.Connection{
		{
			ID:       "conn-ai",
			Start:    t0.Add(-5 * time.Second).Format(time.RFC3339Nano),
			Upload:   100,
			Download: 200,
			Chains:   []string{"Exit-A", "AI-Auto", "AI-Primary"},
			Metadata: mihomo.Metadata{Host: "api.example.com"},
		},
	}, t1)
	if len(closed) != 1 || closed[0].ConnID != "conn-relay" {
		t.Fatalf("expected conn-relay to close, got %+v", closed)
	}
	if closed[0].DstIP != "" {
		t.Fatalf("expected closed relay dst_ip redacted, got %q", closed[0].DstIP)
	}

	// Tick 3 (+54s): conn-ai disappears at 59s total duration after 54s idle.
	t2 := t0.Add(54 * time.Second)
	closed = tr.IngestSnapshot(nil, t2)
	if len(closed) != 1 {
		t.Fatalf("expected 1 closed, got %d", len(closed))
	}
	cs := closed[0]
	if cs.DurationMS != 59000 {
		t.Fatalf("expected 59000ms duration, got %d", cs.DurationMS)
	}
	if cs.IdleBeforeCloseMS != 54000 {
		t.Fatalf("expected 54000ms idle, got %d", cs.IdleBeforeCloseMS)
	}
	if cs.CliffBucket != "59s" {
		t.Fatalf("expected 59s cliff bucket, got %q", cs.CliffBucket)
	}
	if cs.ChainHead != "Exit-A" {
		t.Fatalf("expected chain_head Exit-A, got %q", cs.ChainHead)
	}
}

func TestConnTrackerMihomoCounterReset(t *testing.T) {
	tr := NewConnTracker(nil, nil, time.Second)
	t0 := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	tr.IngestSnapshotWithTotals([]mihomo.Connection{
		{
			ID:       "old-1",
			Start:    t0.Add(-59 * time.Second).Format(time.RFC3339Nano),
			Upload:   1000,
			Download: 2000,
			Metadata: mihomo.Metadata{Host: "api.example.com"},
		},
	}, 50000, 100000, t0)

	// Simulate Mihomo restart: global totals drop back down.
	closed := tr.IngestSnapshotWithTotals([]mihomo.Connection{
		{
			ID:       "new-1",
			Start:    t0.Add(time.Second).Format(time.RFC3339Nano),
			Upload:   10,
			Download: 20,
			Metadata: mihomo.Metadata{Host: "stream.example.com"},
		},
	}, 10, 20, t0.Add(time.Second))

	if len(closed) != 0 {
		t.Fatalf("expected 0 bogus drop events on Mihomo counter reset, got %d", len(closed))
	}
	active := tr.Active(t0.Add(time.Second))
	if len(active) != 1 || active[0].ID != "new-1" {
		t.Fatalf("unexpected active after reset: %+v", active)
	}
}

func TestConnTrackerTrueCliffClassification(t *testing.T) {
	tr := NewConnTracker(nil, nil, time.Second)
	s0 := time.Date(2026, 12, 22, 11, 0, 0, 0, time.UTC)
	tr.IngestSnapshot([]mihomo.Connection{
		{ID: "direct-59", Start: s0.Format(time.RFC3339Nano), Chains: []string{"DIRECT"}, Metadata: mihomo.Metadata{Host: "d.example"}},
		{ID: "proxy-59-busy", Start: s0.Format(time.RFC3339Nano), Upload: 100, Chains: []string{"Exit-A", "AI"}, Metadata: mihomo.Metadata{Host: "b.example"}},
		{ID: "proxy-59-true", Start: s0.Format(time.RFC3339Nano), Chains: []string{"Exit-A", "AI"}, Metadata: mihomo.Metadata{Host: "t.example"}},
	}, s0)
	// Bump only proxy-59-busy at s0+58s (so idle at s0+59s = 1s).
	tr.IngestSnapshot([]mihomo.Connection{
		{ID: "direct-59", Start: s0.Format(time.RFC3339Nano), Chains: []string{"DIRECT"}},
		{ID: "proxy-59-busy", Start: s0.Format(time.RFC3339Nano), Upload: 200, Chains: []string{"Exit-A", "AI"}},
		{ID: "proxy-59-true", Start: s0.Format(time.RFC3339Nano), Chains: []string{"Exit-A", "AI"}},
	}, s0.Add(58*time.Second))
	closed := tr.IngestSnapshot(nil, s0.Add(59*time.Second))
	byID := map[string]store.ConnSession{}
	for _, cs := range closed {
		byID[cs.ConnID] = cs
	}
	if byID["direct-59"].CliffBucket != "" {
		t.Fatalf("DIRECT 59s idle=59s must not be cliff: %+v", byID["direct-59"])
	}
	if byID["proxy-59-busy"].CliffBucket != "" {
		t.Fatalf("proxy 59s idle=1s must not be cliff: %+v", byID["proxy-59-busy"])
	}
	if byID["proxy-59-true"].CliffBucket != "59s" {
		t.Fatalf("proxy 59s idle=59s must be 59s cliff: %+v", byID["proxy-59-true"])
	}

	// Verify 89s bucket requires idle >= 45s.
	if store.ClassifyTrueCliffBucket(90000, 44000, "Exit-A", []string{"Exit-A", "AI"}) != "" {
		t.Fatalf("90s proxy with 44s idle must not be cliff")
	}
	if store.ClassifyTrueCliffBucket(90000, 46000, "Exit-A", []string{"Exit-A", "AI"}) != "89s" {
		t.Fatalf("90s proxy with 46s idle must be 89s cliff")
	}
	if store.IsTrueCliffDrop(59000, 58000, "REJECT", []string{"REJECT"}) {
		t.Fatalf("REJECT 59s must not be true cliff")
	}
	if store.IsTrueCliffDrop(59000, 39999, "Exit-A", []string{"Exit-A"}) {
		t.Fatalf("59s with idle 39.999s must not be true cliff")
	}
	if !store.IsTrueCliffDrop(59000, 40000, "Exit-A", []string{"Exit-A"}) {
		t.Fatalf("59s with idle 40s must be true cliff")
	}
}

func TestConnTrackerCurrentRate(t *testing.T) {
	var nilTracker *ConnTracker
	if up, down := nilTracker.CurrentRate(time.Now()); up != 0 || down != 0 {
		t.Fatalf("nil tracker rate = (%d, %d), want (0, 0)", up, down)
	}

	tr := NewConnTracker(nil, nil, time.Second)
	t0 := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

	if up, down := tr.CurrentRate(t0); up != 0 || down != 0 {
		t.Fatalf("initial rate without totals = (%d, %d), want (0, 0)", up, down)
	}

	// Baseline snapshot sets totals without producing a rate yet.
	tr.IngestSnapshotWithTotals(nil, 1000, 2000, t0)
	if up, down := tr.CurrentRate(t0); up != 0 || down != 0 {
		t.Fatalf("baseline rate = (%d, %d), want (0, 0)", up, down)
	}

	// Tick faster than 200ms should not overwrite the baseline window.
	tr.IngestSnapshotWithTotals(nil, 1200, 2400, t0.Add(100*time.Millisecond))
	if up, down := tr.CurrentRate(t0.Add(100 * time.Millisecond)); up != 0 || down != 0 {
		t.Fatalf("sub-200ms rate = (%d, %d), want (0, 0)", up, down)
	}

	// Normal increment across 500ms from baseline t0: +1000 up, +2000 down => 2000, 4000 B/s.
	t1 := t0.Add(500 * time.Millisecond)
	tr.IngestSnapshotWithTotals(nil, 2000, 4000, t1)
	if up, down := tr.CurrentRate(t1); up != 2000 || down != 4000 {
		t.Fatalf("t1 rate = (%d, %d), want (2000, 4000)", up, down)
	}

	// Normal increment across 1s: +500 up, +2000 down => 500, 2000 B/s.
	t2 := t1.Add(time.Second)
	tr.IngestSnapshotWithTotals(nil, 2500, 6000, t2)
	if up, down := tr.CurrentRate(t2); up != 500 || down != 2000 {
		t.Fatalf("t2 rate = (%d, %d), want (500, 2000)", up, down)
	}

	// Wraparound / counter regression resets rates to 0.
	t3 := t2.Add(time.Second)
	tr.IngestSnapshotWithTotals(nil, 100, 200, t3)
	if up, down := tr.CurrentRate(t3); up != 0 || down != 0 {
		t.Fatalf("wraparound rate = (%d, %d), want (0, 0)", up, down)
	}

	// Recovery after wraparound across 1s.
	t4 := t3.Add(time.Second)
	tr.IngestSnapshotWithTotals(nil, 600, 1200, t4)
	if up, down := tr.CurrentRate(t4); up != 500 || down != 1000 {
		t.Fatalf("post-wraparound rate = (%d, %d), want (500, 1000)", up, down)
	}

	// Explicit reset to zero clears rates.
	t5 := t4.Add(time.Second)
	tr.IngestSnapshotWithTotals(nil, 0, 0, t5)
	if up, down := tr.CurrentRate(t5); up != 0 || down != 0 {
		t.Fatalf("zero-reset rate = (%d, %d), want (0, 0)", up, down)
	}

	// Stale timeout: still valid at exactly +5s, zero after >5s.
	t6 := t5.Add(time.Second)
	tr.IngestSnapshotWithTotals(nil, 1000, 2000, t6)
	t7 := t6.Add(time.Second)
	tr.IngestSnapshotWithTotals(nil, 1500, 3000, t7)
	if up, down := tr.CurrentRate(t7.Add(5 * time.Second)); up != 500 || down != 1000 {
		t.Fatalf("rate at +5s = (%d, %d), want (500, 1000)", up, down)
	}
	if up, down := tr.CurrentRate(t7.Add(5*time.Second + time.Millisecond)); up != 0 || down != 0 {
		t.Fatalf("stale rate (>5s) = (%d, %d), want (0, 0)", up, down)
	}
}

func TestConnTrackerGapGuardAndResetLocked(t *testing.T) {
	tr := NewConnTracker(nil, nil, time.Second)
	t0 := time.Date(2026, 12, 24, 11, 0, 0, 0, time.UTC)

	// Baseline snapshot with an active proxy connection.
	tr.IngestSnapshotWithTotals([]mihomo.Connection{
		{
			ID:       "gap-conn",
			Start:    t0.Format(time.RFC3339Nano),
			Upload:   100,
			Download: 200,
			Chains:   []string{"Exit-A", "AI-Primary"},
			Metadata: mihomo.Metadata{Host: "api.example.com"},
		},
	}, 1000, 2000, t0)

	// Simulate sleep/stall gap of 59s (> 10*1s interval) where the connection disappears.
	tGap := t0.Add(59 * time.Second)
	closed := tr.IngestSnapshotWithTotals(nil, 100000, 200000, tGap)
	if len(closed) != 1 {
		t.Fatalf("expected 1 closed connection after gap, got %d", len(closed))
	}
	if closed[0].CliffBucket != "" {
		t.Fatalf("expected empty CliffBucket on sleep/gap tick, got %q", closed[0].CliffBucket)
	}
	if up, down := tr.CurrentRate(tGap); up != 0 || down != 0 {
		t.Fatalf("expected zero rate on gap tick, got (%d, %d)", up, down)
	}

	// Next normal tick after 1s computes clean rate from the post-gap baseline.
	tNext := tGap.Add(time.Second)
	tr.IngestSnapshotWithTotals([]mihomo.Connection{
		{
			ID:       "after-gap",
			Start:    tNext.Format(time.RFC3339Nano),
			Upload:   50,
			Download: 100,
			Chains:   []string{"Exit-A", "AI-Primary"},
			Metadata: mihomo.Metadata{Host: "api.example.com"},
		},
	}, 101000, 202000, tNext)
	if up, down := tr.CurrentRate(tNext); up != 1000 || down != 2000 {
		t.Fatalf("expected post-gap rate (1000, 2000), got (%d, %d)", up, down)
	}

	// Seed version so we can verify SetClient clears it.
	tr.mihomoVersionMu.Lock()
	tr.mihomoVersion = "v1.2.3"
	tr.mihomoVersionMu.Unlock()

	// Switching client pointer must invoke resetLocked (while retaining pending buckets).
	c1 := &mihomo.Client{}
	c2 := &mihomo.Client{}
	tr.SetClient(c1)
	if tr.hasTotals || !tr.lastTotalsAt.IsZero() || tr.currentUpBps != 0 || tr.currentDownBps != 0 {
		t.Fatalf("expected totals reset on client change: hasTotals=%v lastTotalsAt=%v up=%d down=%d", tr.hasTotals, tr.lastTotalsAt, tr.currentUpBps, tr.currentDownBps)
	}
	if len(tr.active) != 0 || len(tr.ring.conns) != 0 {
		t.Fatalf("expected active and ring.conns cleared on client change: active=%d conns=%d", len(tr.active), len(tr.ring.conns))
	}
	if tr.GetMihomoVersion() != "" {
		t.Fatalf("expected mihomoVersion cleared on client change, got %q", tr.GetMihomoVersion())
	}
	if len(tr.ring.pending) == 0 {
		t.Fatalf("expected pending activity buckets preserved across client change")
	}

	// Setting another non-nil client also resets newly populated state.
	tr.IngestSnapshotWithTotals([]mihomo.Connection{
		{ID: "c1-conn", Start: tNext.Format(time.RFC3339Nano), Upload: 10, Download: 20},
	}, 500, 600, tNext.Add(time.Second))
	tr.SetClient(c2)
	if tr.hasTotals || len(tr.active) != 0 || len(tr.ring.conns) != 0 {
		t.Fatalf("expected reset on SetClient(c2)")
	}
	tr.SetClient(nil)
	if tr.Connected() || tr.hasTotals || !tr.lastTotalsAt.IsZero() {
		t.Fatalf("expected reset on SetClient(nil)")
	}
}

func TestConnTrackerPollOnceSynchronous(t *testing.T) {
	var phase atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/version" {
			_, _ = fmt.Fprint(w, `{"version":"v1.18.0"}`)
			return
		}
		if phase.Load() == 0 {
			_, _ = fmt.Fprintf(w, `{"uploadTotal":100,"downloadTotal":200,"connections":[{"id":"sync-1","start":%q,"upload":10,"download":20,"chains":["DIRECT"],"metadata":{"host":"example.com"}}]}`, time.Now().UTC().Add(-2*time.Second).Format(time.RFC3339Nano))
			return
		}
		_, _ = fmt.Fprint(w, `{"uploadTotal":150,"downloadTotal":250,"connections":[]}`)
	}))
	defer srv.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	tr := NewConnTracker(mihomo.NewClient(srv.URL, ""), st, time.Second)
	tr.PollOnce(context.Background())
	phase.Store(1)
	tr.PollOnce(context.Background())

	ov, err := st.QueryOverview(context.Background(), time.Now().UTC().Add(-time.Hour))
	if err != nil {
		t.Fatalf("QueryOverview: %v", err)
	}
	if ov.ClosedCount != 1 {
		t.Fatalf("expected PollOnce to persist 1 closed session synchronously, got %d", ov.ClosedCount)
	}
}

func TestConnTrackerAsyncWriterFlushOnShutdown(t *testing.T) {
	var phase atomic.Int32
	poll3Reached := make(chan struct{})
	var closeOnce atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/version" {
			_, _ = fmt.Fprint(w, `{"version":"v1.18.0"}`)
			return
		}
		switch phase.Add(1) {
		case 1:
			_, _ = fmt.Fprintf(w, `{"uploadTotal":100,"downloadTotal":200,"connections":[{"id":"async-1","start":%q,"upload":10,"download":20,"chains":["Exit-A","AI"],"metadata":{"host":"api.example.com"}}]}`, time.Now().UTC().Add(-2*time.Second).Format(time.RFC3339Nano))
		case 2:
			_, _ = fmt.Fprint(w, `{"uploadTotal":150,"downloadTotal":250,"connections":[]}`)
		default:
			_, _ = fmt.Fprint(w, `{"uploadTotal":150,"downloadTotal":250,"connections":[]}`)
			if closeOnce.CompareAndSwap(false, true) {
				close(poll3Reached)
			}
		}
	}))
	defer srv.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "async.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	tr := NewConnTracker(mihomo.NewClient(srv.URL, ""), st, 20*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		tr.Run(ctx)
	}()

	select {
	case <-poll3Reached:
	case <-time.After(3 * time.Second):
		cancel()
		<-done
		t.Fatalf("timed out waiting for third poll")
	}

	// Enqueue extra pending batches right before canceling to verify shutdown drain flushes them
	// using the bounded drain context after ctx is canceled.
	now := time.Now().UTC()
	for i := 0; i < 10; i++ {
		tr.persistClosedSessions(ctx, []store.ConnSession{{
			ConnID:       fmt.Sprintf("pending-%d", i),
			Host:         "api.example.com",
			Chain:        []string{"Exit-A"},
			ChainHead:    "Exit-A",
			OpenTS:       now.Add(-time.Second),
			CloseTS:      now,
			DurationMS:   1000,
			LastActiveTS: now,
		}})
	}
	cancel()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for ConnTracker.Run shutdown")
	}

	ov, err := st.QueryOverview(context.Background(), now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("QueryOverview: %v", err)
	}
	if ov.ClosedCount != 11 {
		t.Fatalf("expected 11 drained closed sessions (1 polled + 10 pending), got %d", ov.ClosedCount)
	}
}

func TestConnTrackerAsyncWriterFullQueueNonBlocking(t *testing.T) {
	var phase atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/version" {
			_, _ = fmt.Fprint(w, `{"version":"v1.18.0"}`)
			return
		}
		if phase.Load() == 0 {
			_, _ = fmt.Fprintf(w, `{"uploadTotal":10,"downloadTotal":20,"connections":[{"id":"drop-1","start":%q,"upload":1,"download":2,"chains":["DIRECT"],"metadata":{"host":"example.com"}}]}`, time.Now().UTC().Format(time.RFC3339Nano))
			return
		}
		_, _ = fmt.Fprint(w, `{"uploadTotal":20,"downloadTotal":30,"connections":[]}`)
	}))
	defer srv.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "full.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	lm, err := logging.NewManager("", "debug")
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer lm.Close()

	tr := NewConnTracker(mihomo.NewClient(srv.URL, ""), st, time.Second)
	tr.SetLogger(lm)

	// Fill sessionCh completely without starting runSessionWriter.
	ch := make(chan []store.ConnSession, sessionQueueCap)
	for i := 0; i < sessionQueueCap; i++ {
		ch <- []store.ConnSession{{ConnID: fmt.Sprintf("fill-%d", i)}}
	}
	tr.writerMu.Lock()
	tr.sessionCh = ch
	tr.writerMu.Unlock()

	tr.PollOnce(context.Background())
	phase.Store(1)

	start := time.Now()
	tr.PollOnce(context.Background())
	tr.persistClosedSessions(context.Background(), []store.ConnSession{{ConnID: "extra-1"}, {ConnID: "extra-2"}})
	elapsed := time.Since(start)
	if elapsed > 500*time.Millisecond {
		t.Fatalf("tick blocked on full sessionCh: elapsed=%v", elapsed)
	}

	if gotB, gotR := tr.droppedBatches.Load(), tr.droppedRows.Load(); gotB != 2 || gotR != 3 {
		t.Fatalf("dropped stats = (%d batches, %d rows), want (2, 3)", gotB, gotR)
	}
	warns := lm.Query(logging.LogFilter{Source: "collector", Level: "warn"})
	if len(warns) != 1 {
		t.Fatalf("expected rate-limited drop warn to emit once, got %d (%+v)", len(warns), warns)
	}
}
