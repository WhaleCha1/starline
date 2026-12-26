package collector

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"starline/internal/logging"
	"starline/internal/mihomo"
	"starline/internal/redact"
	"starline/internal/store"
)

func TestConnTrackerStaleSetClientIgnored(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var enteredOnce sync.Once

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/version" {
			_, _ = fmt.Fprint(w, `{"version":"v1.19.0"}`)
			return
		}
		enteredOnce.Do(func() { close(entered) })
		<-release
		_, _ = fmt.Fprintf(w, `{"uploadTotal":100,"downloadTotal":200,"connections":[{"id":"stale-1","start":%q,"upload":10,"download":20,"chains":["Exit-A"],"metadata":{"host":"api.example.com"}}]}`,
			time.Now().UTC().Add(-2*time.Second).Format(time.RFC3339Nano))
	}))
	defer srv.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "stale_conn.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	oldClient := mihomo.NewClient(srv.URL, "")
	tr := NewConnTracker(oldClient, st, time.Second)

	done := make(chan struct{})
	go func() {
		defer close(done)
		tr.PollOnce(context.Background())
	}()

	<-entered
	tr.SetClient(nil)
	close(release)
	<-done

	if tr.Connected() {
		t.Fatalf("expected stale poll not to mark tracker connected after SetClient(nil)")
	}
	if active := tr.Active(time.Now().UTC()); len(active) != 0 {
		t.Fatalf("expected 0 active connections after stale poll, got %+v", active)
	}
	if v := tr.GetMihomoVersion(); v != "" {
		t.Fatalf("expected empty mihomoVersion after stale poll, got %q", v)
	}
	ov, err := st.QueryOverview(context.Background(), time.Now().UTC().Add(-time.Hour))
	if err != nil || ov.ClosedCount != 0 {
		t.Fatalf("expected 0 persisted sessions, got %+v err=%v", ov, err)
	}
}

func TestConnTrackerConcurrentPollOnceSerialized(t *testing.T) {
	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	var seq atomic.Int64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/version" {
			_, _ = fmt.Fprint(w, `{"version":"v1.19.0"}`)
			return
		}
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
		n := seq.Add(1)
		inFlight.Add(-1)
		_, _ = fmt.Fprintf(w, `{"uploadTotal":%d,"downloadTotal":%d,"connections":[{"id":"c1","start":%q,"upload":%d,"download":%d,"chains":["DIRECT"],"metadata":{"host":"example.com"}}]}`,
			n*100, n*200, time.Now().UTC().Add(-time.Second).Format(time.RFC3339Nano), n*10, n*20)
	}))
	defer srv.Close()

	tr := NewConnTracker(mihomo.NewClient(srv.URL, ""), nil, time.Second)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				tr.PollOnce(context.Background())
			}
		}()
	}
	wg.Wait()

	if maxInFlight.Load() > 1 {
		t.Fatalf("expected pollMu to serialize HTTP polls, maxInFlight=%d", maxInFlight.Load())
	}
}

func TestProxyPollerStaleSetClientIgnored(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var enteredOnce sync.Once

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enteredOnce.Do(func() { close(entered) })
		<-release
		_, _ = fmt.Fprint(w, `{"proxies":{"AI":{"name":"AI","type":"Selector","now":"Node-A","all":["Node-A"],"alive":true,"history":[{"time":"2026-12-26T00:00:00Z","delay":120}]}}}`)
	}))
	defer srv.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "stale_proxy.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	pp := NewProxyPoller(mihomo.NewClient(srv.URL, ""), st, time.Minute)
	done := make(chan struct{})
	go func() {
		defer close(done)
		pp.PollOnce(context.Background())
	}()

	<-entered
	pp.SetClient(nil)
	close(release)
	<-done

	if snap := pp.Snapshot(); len(snap) != 0 {
		t.Fatalf("expected empty snapshot after stale poll, got %+v", snap)
	}
	count, err := st.SampleCount(context.Background())
	if err != nil || count != 0 {
		t.Fatalf("expected 0 DB rows after stale poll, got count=%d err=%v", count, err)
	}
}

func TestConnTrackerZeroTotalsResetAndRelayDstIPRedaction(t *testing.T) {
	redact.SetRelayGroups([]string{"Relay-Front"})
	t.Cleanup(func() {
		redact.SetRelayGroups(nil)
	})

	tr := NewConnTracker(nil, nil, time.Second)
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	tr.IngestSnapshotWithTotals([]mihomo.Connection{
		{
			ID:       "r1",
			Start:    t0.Add(-59 * time.Second).Format(time.RFC3339Nano),
			Upload:   500,
			Download: 1000,
			Chains:   []string{"DIRECT"},
			Metadata: mihomo.Metadata{Host: "api.example.com", DestinationIP: "198.51.100.1"},
		},
	}, 500, 1000, t0)

	// Updating chain to traverse a relay group must clear previously stored dstIP.
	tr.IngestSnapshotWithTotals([]mihomo.Connection{
		{
			ID:       "r1",
			Start:    t0.Add(-59 * time.Second).Format(time.RFC3339Nano),
			Upload:   600,
			Download: 1200,
			Chains:   []string{"Exit-A", "Relay-Front"},
			Metadata: mihomo.Metadata{Host: "api.example.com", DestinationIP: "198.51.100.1"},
		},
	}, 600, 1200, t0.Add(time.Second))

	active := tr.Active(t0.Add(time.Second))
	if len(active) != 1 || active[0].DstIP != "" {
		t.Fatalf("expected dstIP redacted after chain entered relay group, got %+v", active)
	}

	// Zeroed totals after non-zero traffic (restarted kernel with no traffic yet)
	// must clear active baseline without emitting bogus drop/cliff events.
	closed := tr.IngestSnapshotWithTotals(nil, 0, 0, t0.Add(2*time.Second))
	if len(closed) != 0 {
		t.Fatalf("expected 0 closed sessions on zero-total reset, got %+v", closed)
	}
	if active := tr.Active(t0.Add(2 * time.Second)); len(active) != 0 {
		t.Fatalf("expected 0 active connections after zero-total reset, got %+v", active)
	}
}

func TestAgyTailerCursorRetainedOnInsertFailure(t *testing.T) {
	dir := t.TempDir()
	errFile := filepath.Join(dir, "cli-20261226_010000.log")
	okFile := filepath.Join(dir, "cli-20261226_020000.log")
	errLine := "E1226 01:00:00.000000   100 client.go:1] Post \"https://api.example.com/v1\": unexpected EOF\n"
	okLine := "I1226 02:00:00.000000   100 server.go:1] healthy startup message\n"

	if err := os.WriteFile(errFile, []byte(errLine), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(okFile, []byte(okLine), 0o600); err != nil {
		t.Fatal(err)
	}

	dbPath := filepath.Join(t.TempDir(), "agy_retry.db")
	stClosed, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := stClosed.Close(); err != nil {
		t.Fatal(err)
	}

	lm, err := logging.NewManager("", "debug")
	if err != nil {
		t.Fatal(err)
	}
	defer lm.Close()

	tailer := NewAgyTailer(dir, stClosed, time.Second, 10, 64)
	tailer.SetLogger(lm)
	tailer.ScanOnce(context.Background())

	tailer.mu.RLock()
	_, errFileCommitted := tailer.cursors["cli-20261226_010000.log"]
	okCur, okFileCommitted := tailer.cursors["cli-20261226_020000.log"]
	tailer.mu.RUnlock()

	if errFileCommitted {
		t.Fatalf("expected cursor NOT committed for file with failed InsertAgyEvents")
	}
	if !okFileCommitted || okCur.offset == 0 {
		t.Fatalf("expected cursor committed for non-event file, got ok=%v cur=%+v", okFileCommitted, okCur)
	}
	if agyLogs := lm.Query(logging.LogFilter{Source: "agy"}); len(agyLogs) != 0 {
		t.Fatalf("expected no agy log emitted when InsertAgyEvents failed, got %+v", agyLogs)
	}

	// Reopen DB and re-scan -> previously failed event must be persisted cleanly.
	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()

	tailer.store = st2
	tailer.ScanOnce(context.Background())

	events, err := st2.QueryAgyEvents(context.Background(), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), "", 10)
	if err != nil || len(events) != 1 {
		t.Fatalf("expected 1 recovered agy_event on retry scan, got len=%d err=%v", len(events), err)
	}
	if agyLogs := lm.Query(logging.LogFilter{Source: "agy"}); len(agyLogs) != 1 {
		t.Fatalf("expected 1 agy log after successful retry, got %d", len(agyLogs))
	}
}
