package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"starline/internal/apply"
	"starline/internal/events"
	"starline/internal/logging"
	"starline/internal/mihomo"
	"starline/internal/store"
)

type sseFrame struct {
	ID    string
	Event string
	Data  string
}

func readSSEFrames(t *testing.T, body *bufio.Reader, count int, timeout time.Duration) []sseFrame {
	t.Helper()
	type result struct {
		frames []sseFrame
		err    error
	}
	ch := make(chan result, 1)
	go func() {
		var frames []sseFrame
		var cur sseFrame
		for len(frames) < count {
			line, err := body.ReadString('\n')
			if err != nil {
				ch <- result{frames: frames, err: err}
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				if cur.ID != "" || cur.Event != "" || cur.Data != "" {
					frames = append(frames, cur)
					cur = sseFrame{}
				}
				continue
			}
			if strings.HasPrefix(line, ":") {
				continue
			}
			if v, ok := strings.CutPrefix(line, "id:"); ok {
				cur.ID = strings.TrimSpace(v)
			} else if v, ok := strings.CutPrefix(line, "event:"); ok {
				cur.Event = strings.TrimSpace(v)
			} else if v, ok := strings.CutPrefix(line, "data:"); ok {
				cur.Data = strings.TrimSpace(v)
			}
		}
		ch <- result{frames: frames}
	}()

	select {
	case res := <-ch:
		if res.err != nil {
			t.Fatalf("readSSEFrames error after %d frames: %v", len(res.frames), res.err)
		}
		return res.frames
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for %d SSE frames", count)
		return nil
	}
}

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestEventsSSEUnavailableWhenBusNil(t *testing.T) {
	srv := NewServerWithDeps(Deps{Options: ServerOptions{AuthToken: "tok"}})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/events", nil)
	req.Header.Set("Authorization", "Bearer tok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
}

func TestEventsSSERequiresAuth(t *testing.T) {
	bus := events.NewBus(16)
	srv := NewServerWithDeps(Deps{EventBus: bus, Options: ServerOptions{AuthToken: "tok"}})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
}

func TestEventsSSESnapshotReplayFilterAndLive(t *testing.T) {
	bus := events.NewBus(16)
	bus.SetSnapshotFunc(func() any {
		return map[string]any{"mode": "rule"}
	})
	e1 := bus.Publish(events.TypeRoutingMode, map[string]any{"mode": "global"})
	_ = bus.Publish(events.TypeProxySwitched, map[string]any{"group": "AI", "now": "JP"})
	e3 := bus.Publish(events.TypeRoutingMode, map[string]any{"mode": "rule"})

	srv := NewServerWithDeps(Deps{EventBus: bus, Options: ServerOptions{AuthToken: "tok"}})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Test Last-Event-ID replay + types filter + live event.
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/events?types=routing_mode", nil)
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Last-Event-ID", strconv.FormatUint(e1.ID, 10))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	reader := bufio.NewReader(resp.Body)

	// Expect replayed e3 BEFORE snapshot (e2 filtered out by types=routing_mode), strictly monotonic IDs.
	frames := readSSEFrames(t, reader, 2, 2*time.Second)
	if frames[0].Event != events.TypeRoutingMode || frames[0].ID != strconv.FormatUint(e3.ID, 10) {
		t.Fatalf("frame[0] = %+v, want routing_mode id=%d", frames[0], e3.ID)
	}
	if frames[1].Event != events.TypeSnapshot || frames[1].ID != strconv.FormatUint(e3.ID, 10) {
		t.Fatalf("frame[1] = %+v, want snapshot id=%d", frames[1], e3.ID)
	}

	// Non-matching live event is skipped; matching live event is delivered.
	bus.Publish(events.TypeProxySwitched, map[string]any{"group": "AI", "now": "SG"})
	e5 := bus.Publish(events.TypeRoutingMode, map[string]any{"mode": "direct"})

	live := readSSEFrames(t, reader, 1, 2*time.Second)
	if live[0].Event != events.TypeRoutingMode || live[0].ID != strconv.FormatUint(e5.ID, 10) {
		t.Fatalf("live[0] = %+v, want routing_mode id=%d", live[0], e5.ID)
	}
}

func TestEventsSSEReplayGapAndStaleCursor(t *testing.T) {
	bus := events.NewBus(4)
	for i := 0; i < 8; i++ {
		bus.Publish(events.TypeHealthHeartbeat, map[string]any{"n": i})
	}
	srv := NewServerWithDeps(Deps{EventBus: bus, Options: ServerOptions{AuthToken: "tok"}})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Replay gap: since_id=1 when ring only holds 5..8 -> dropped(replay_gap, last_id=8) + replayed 5..8 + snapshot(id=8).
	ctx1, cancel1 := context.WithCancel(context.Background())
	req1, _ := http.NewRequestWithContext(ctx1, http.MethodGet, ts.URL+"/api/events?since_id=1", nil)
	req1.Header.Set("Authorization", "Bearer tok")
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatal(err)
	}
	frames1 := readSSEFrames(t, bufio.NewReader(resp1.Body), 6, 2*time.Second)
	cancel1()
	_ = resp1.Body.Close()

	if frames1[0].Event != "dropped" || !strings.Contains(frames1[0].Data, `"replay_gap"`) || !strings.Contains(frames1[0].Data, `"last_id":8`) {
		t.Fatalf("frame[0] = %+v, want dropped replay_gap with last_id=8", frames1[0])
	}
	for i := 0; i < 4; i++ {
		wantID := strconv.Itoa(5 + i)
		if frames1[1+i].Event != events.TypeHealthHeartbeat || frames1[1+i].ID != wantID {
			t.Fatalf("replayed frame[%d] = %+v, want health id=%s", 1+i, frames1[1+i], wantID)
		}
	}
	if frames1[5].Event != events.TypeSnapshot || frames1[5].ID != "8" {
		t.Fatalf("frame[5] = %+v, want snapshot id=8", frames1[5])
	}

	// Stale cursor: since_id=999 > snapID=8 (and query since_id overrides Last-Event-ID=5).
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	req2, _ := http.NewRequestWithContext(ctx2, http.MethodGet, ts.URL+"/api/events?since_id=999", nil)
	req2.Header.Set("Authorization", "Bearer tok")
	req2.Header.Set("Last-Event-ID", "5")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	r2 := bufio.NewReader(resp2.Body)
	frames2 := readSSEFrames(t, r2, 2, 2*time.Second)
	if frames2[0].Event != "dropped" || !strings.Contains(frames2[0].Data, `"stale_cursor"`) || !strings.Contains(frames2[0].Data, `"last_id":8`) {
		t.Fatalf("frame[0] = %+v, want dropped stale_cursor with last_id=8", frames2[0])
	}
	if frames2[1].Event != events.TypeSnapshot || frames2[1].ID != "8" {
		t.Fatalf("frame[1] = %+v, want snapshot id=8", frames2[1])
	}
	eNext := bus.Publish(events.TypeRoutingMode, map[string]any{"mode": "global"})
	live := readSSEFrames(t, r2, 1, 2*time.Second)
	if live[0].ID != strconv.FormatUint(eNext.ID, 10) {
		t.Fatalf("live after stale cursor = %+v, want id=%d", live[0], eNext.ID)
	}
}

func TestEventsSSEOverflowAndBusClose(t *testing.T) {
	bus := events.NewBus(8)
	srv := NewServerWithDeps(Deps{EventBus: bus, Options: ServerOptions{AuthToken: "tok"}})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Overflow emits dropped(reason=overflow, dropped_count>0) when subscriber queue saturates.
	// Block inside Snapshot() (which runs AFTER Subscribe) so the queue deterministically overflows
	// before the SSE loop starts draining sub.C().
	snapEntered := make(chan struct{}, 1)
	releaseSnap := make(chan struct{})
	bus.SetSnapshotFunc(func() any {
		select {
		case snapEntered <- struct{}{}:
		default:
		}
		<-releaseSnap
		return map[string]any{"ready": true}
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/events", nil)
	req.Header.Set("Authorization", "Bearer tok")
	type respRes struct {
		resp *http.Response
		err  error
	}
	respCh := make(chan respRes, 1)
	go func() {
		r, e := http.DefaultClient.Do(req)
		respCh <- respRes{resp: r, err: e}
	}()
	select {
	case <-snapEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Snapshot hook")
	}
	for i := 0; i < events.DefaultSubscriberBufSize+5; i++ {
		bus.Publish(events.TypeHealthHeartbeat, map[string]any{"n": i})
	}
	close(releaseSnap)

	rr := <-respCh
	if rr.err != nil {
		t.Fatal(rr.err)
	}
	defer rr.resp.Body.Close()
	reader := bufio.NewReader(rr.resp.Body)
	init := readSSEFrames(t, reader, 1, 2*time.Second)
	if init[0].Event != events.TypeSnapshot {
		t.Fatalf("expected initial snapshot, got %+v", init[0])
	}
	// Snapshot has released, so sub.C() may already have drained an entry before trigger runs.
	// Publish trigger to guarantee TakeDropped() fires promptly if needed, and verify dropped_count >= 5.
	bus.Publish(events.TypeHealthHeartbeat, map[string]any{"n": "trigger"})
	ovFrame := readSSEFrames(t, reader, 1, 2*time.Second)
	var ovPayload struct {
		Reason       string `json:"reason"`
		DroppedCount int    `json:"dropped_count"`
	}
	if err := json.Unmarshal([]byte(ovFrame[0].Data), &ovPayload); err != nil {
		t.Fatalf("decode overflow dropped payload %q: %v", ovFrame[0].Data, err)
	}
	if ovFrame[0].Event != "dropped" || ovPayload.Reason != "overflow" || ovPayload.DroppedCount < 5 {
		t.Fatalf("expected overflow dropped frame with dropped_count>=5, got frame=%+v payload=%+v", ovFrame[0], ovPayload)
	}

	// 2. Bus.Close terminates active SSE stream cleanly.
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		for {
			if _, err := reader.Read(buf); err != nil {
				return
			}
		}
	}()
	bus.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE handler did not terminate after Bus.Close()")
	}
}

func TestLogsStreamHonorsSinceIDAndLastEventID(t *testing.T) {
	logs, err := logging.NewManager(t.TempDir(), "info")
	if err != nil {
		t.Fatal(err)
	}
	defer logs.Close()

	srv := NewServerWithDeps(Deps{Logs: logs, Options: ServerOptions{AuthToken: "tok"}})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Empty ring with since_id > 0 emits stale_cursor with last_id:0.
	ctx0, cancel0 := context.WithCancel(context.Background())
	req0, _ := http.NewRequestWithContext(ctx0, http.MethodGet, ts.URL+"/api/logs/stream?since_id=50", nil)
	req0.Header.Set("Authorization", "Bearer tok")
	resp0, err := http.DefaultClient.Do(req0)
	if err != nil {
		t.Fatal(err)
	}
	emptyFrames := readSSEFrames(t, bufio.NewReader(resp0.Body), 1, 2*time.Second)
	cancel0()
	_ = resp0.Body.Close()
	if emptyFrames[0].Event != "dropped" || !strings.Contains(emptyFrames[0].Data, `"stale_cursor"`) || !strings.Contains(emptyFrames[0].Data, `"last_id":0`) {
		t.Fatalf("empty ring stale_cursor = %+v", emptyFrames[0])
	}

	e1 := logs.Emit("system", "info", "first")
	e2 := logs.Emit("system", "info", "second")
	e3 := logs.Emit("system", "info", "third")

	// Case 1: query ?since_id=<e1.ID>
	ctx1, cancel1 := context.WithCancel(context.Background())
	req1, _ := http.NewRequestWithContext(ctx1, http.MethodGet, fmt.Sprintf("%s/api/logs/stream?since_id=%d", ts.URL, e1.ID), nil)
	req1.Header.Set("Authorization", "Bearer tok")
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatal(err)
	}
	frames1 := readSSEFrames(t, bufio.NewReader(resp1.Body), 2, 2*time.Second)
	cancel1()
	_ = resp1.Body.Close()

	if frames1[0].ID != strconv.FormatInt(e2.ID, 10) || frames1[1].ID != strconv.FormatInt(e3.ID, 10) {
		t.Fatalf("query since_id replay = %+v, want IDs %d,%d", frames1, e2.ID, e3.ID)
	}

	// Case 2: Last-Event-ID header + live dedup
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	req2, _ := http.NewRequestWithContext(ctx2, http.MethodGet, ts.URL+"/api/logs/stream", nil)
	req2.Header.Set("Authorization", "Bearer tok")
	req2.Header.Set("Last-Event-ID", strconv.FormatInt(e2.ID, 10))
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	r2 := bufio.NewReader(resp2.Body)
	replay := readSSEFrames(t, r2, 1, 2*time.Second)
	if replay[0].ID != strconv.FormatInt(e3.ID, 10) {
		t.Fatalf("Last-Event-ID replay = %+v, want ID %d", replay[0], e3.ID)
	}
	e4 := logs.Emit("system", "info", "fourth")
	live := readSSEFrames(t, r2, 1, 2*time.Second)
	if live[0].ID != strconv.FormatInt(e4.ID, 10) {
		t.Fatalf("live after Last-Event-ID = %+v, want ID %d", live[0], e4.ID)
	}

	// Case 3: stale_cursor (> latestID) resets cursor so subsequent live entries still arrive.
	ctx3, cancel3 := context.WithCancel(context.Background())
	defer cancel3()
	req3, _ := http.NewRequestWithContext(ctx3, http.MethodGet, ts.URL+"/api/logs/stream?since_id=999999", nil)
	req3.Header.Set("Authorization", "Bearer tok")
	resp3, err := http.DefaultClient.Do(req3)
	if err != nil {
		t.Fatal(err)
	}
	defer resp3.Body.Close()
	r3 := bufio.NewReader(resp3.Body)
	staleFrames := readSSEFrames(t, r3, 1, 2*time.Second)
	wantLast := fmt.Sprintf(`"last_id":%d`, e4.ID)
	if staleFrames[0].Event != "dropped" || !strings.Contains(staleFrames[0].Data, `"stale_cursor"`) || !strings.Contains(staleFrames[0].Data, wantLast) {
		t.Fatalf("logs stale_cursor = %+v, want %s", staleFrames[0], wantLast)
	}
	e5 := logs.Emit("system", "info", "fifth")
	afterStale := readSSEFrames(t, r3, 1, 2*time.Second)
	if afterStale[0].ID != strconv.FormatInt(e5.ID, 10) {
		t.Fatalf("live after logs stale_cursor = %+v, want ID %d", afterStale[0], e5.ID)
	}

	// Case 4: replay_gap when ring wraps past since_id.
	for i := 0; i < logging.RingBufferCapacity+10; i++ {
		logs.Emit("system", "info", fmt.Sprintf("fill-%d", i))
	}
	ctx4, cancel4 := context.WithCancel(context.Background())
	req4, _ := http.NewRequestWithContext(ctx4, http.MethodGet, fmt.Sprintf("%s/api/logs/stream?since_id=%d", ts.URL, e1.ID), nil)
	req4.Header.Set("Authorization", "Bearer tok")
	resp4, err := http.DefaultClient.Do(req4)
	if err != nil {
		t.Fatal(err)
	}
	gapFrames := readSSEFrames(t, bufio.NewReader(resp4.Body), 1, 2*time.Second)
	cancel4()
	_ = resp4.Body.Close()
	if gapFrames[0].Event != "dropped" || !strings.Contains(gapFrames[0].Data, `"replay_gap"`) || !strings.Contains(gapFrames[0].Data, `"last_id":`) {
		t.Fatalf("logs replay_gap = %+v", gapFrames[0])
	}
}

func TestSetLogLevelCallsSetLogStreamLevel(t *testing.T) {
	var patchedLevel atomic.Value
	mockMihomo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch && r.URL.Path == "/configs" {
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			patchedLevel.Store(body["log-level"])
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.NotFound(w, r)
	}))
	defer mockMihomo.Close()

	var streamLvl string
	srv := NewServerWithDeps(Deps{
		Mihomo: mihomo.NewClient(mockMihomo.URL, ""),
		SetLogStreamLevel: func(l string) {
			streamLvl = l
		},
		Options: ServerOptions{AuthToken: "tok"},
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/system/log-level", bytes.NewBufferString(`{"level":"debug","sync_mihomo":true}`))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if streamLvl != "debug" {
		t.Fatalf("SetLogStreamLevel got %q, want debug", streamLvl)
	}
	if got, _ := patchedLevel.Load().(string); got != "debug" {
		t.Fatalf("mihomo patched log-level = %q, want debug", got)
	}
}

func TestProviderRefreshAndCacheFlushEndpoints(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	mockMihomo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/providers/rules/ads":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/cache/dns/flush":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/cache/fakeip/flush":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockMihomo.Close()

	srv := NewServerWithDeps(Deps{
		Mihomo:  mihomo.NewClient(mockMihomo.URL, ""),
		Options: ServerOptions{AuthToken: "tok"},
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	doReq := func(method, path, body string) *http.Response {
		t.Helper()
		var rdr *strings.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		} else {
			rdr = strings.NewReader("")
		}
		req, _ := http.NewRequest(method, ts.URL+path, rdr)
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// Valid rule provider refresh.
	r1 := doReq(http.MethodPost, "/api/providers/rules/ads/refresh", "{}")
	r1.Body.Close()
	if r1.StatusCode != http.StatusOK {
		t.Fatalf("refresh ads status = %d, want 200", r1.StatusCode)
	}

	// Invalid rule provider name (contains ..).
	r2 := doReq(http.MethodPost, "/api/providers/rules/a..b/refresh", "{}")
	r2.Body.Close()
	if r2.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid provider status = %d, want 400", r2.StatusCode)
	}

	// Cache flush default (all).
	r3 := doReq(http.MethodPost, "/api/cache/flush", "{}")
	var flushResp FlushCacheResponse
	_ = json.NewDecoder(r3.Body).Decode(&flushResp)
	r3.Body.Close()
	if r3.StatusCode != http.StatusOK || !flushResp.OK || flushResp.Target != "all" || len(flushResp.Flushed) != 2 {
		t.Fatalf("flush all got status=%d resp=%+v", r3.StatusCode, flushResp)
	}

	// Cache flush invalid target.
	r4 := doReq(http.MethodPost, "/api/cache/flush", `{"target":"bgp"}`)
	r4.Body.Close()
	if r4.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid flush target status = %d, want 400", r4.StatusCode)
	}

	mu.Lock()
	joined := strings.Join(calls, ",")
	mu.Unlock()
	for _, want := range []string{"PUT /providers/rules/ads", "POST /cache/dns/flush", "POST /cache/fakeip/flush"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected call %q in %q", want, joined)
		}
	}
}

func TestHealthDropCountersAndRulesNativeExtra(t *testing.T) {
	st := newTestStore(t)
	bus := events.NewBus(4)
	sub, unsub := bus.Subscribe()
	defer unsub()
	for i := 0; i < events.DefaultSubscriberBufSize+5; i++ {
		bus.Publish(events.TypeHealthHeartbeat, i)
	}
	if bus.TotalDropped() == 0 {
		t.Fatal("expected bus.TotalDropped() > 0")
	}
	_ = sub

	mockMihomo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rules":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"rules": []map[string]any{
					{
						"type":    "DomainSuffix",
						"payload": "example.com",
						"proxy":   "DIRECT",
						"extra": map[string]any{
							"hitCount":  42,
							"missCount": 7,
							"hitAt":     "2026-12-25T08:00:00Z",
							"missAt":    "2026-12-25T07:59:00Z",
						},
					},
					{
						"type":    "Match",
						"payload": "",
						"proxy":   "Proxy",
					},
				},
			})
		case "/providers/rules":
			_ = json.NewEncoder(w).Encode(map[string]any{"providers": map[string]any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockMihomo.Close()

	coord := apply.NewCoordinator(bus)
	srv := NewServerWithDeps(Deps{
		Store:    st,
		EventBus: bus,
		Apply:    coord,
		Mihomo:   mihomo.NewClient(mockMihomo.URL, ""),
		Options:  ServerOptions{AuthToken: "tok"},
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Health drop counters.
	hreq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/health", nil)
	hreq.Header.Set("Authorization", "Bearer tok")
	hresp, err := http.DefaultClient.Do(hreq)
	if err != nil {
		t.Fatal(err)
	}
	var health HealthResponse
	_ = json.NewDecoder(hresp.Body).Decode(&health)
	hresp.Body.Close()
	if hresp.StatusCode != http.StatusOK || health.EventBusDropped != bus.TotalDropped() {
		t.Fatalf("health = %+v, want event_bus_dropped=%d", health, bus.TotalDropped())
	}

	// Rules native extra fields.
	rreq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/rules", nil)
	rreq.Header.Set("Authorization", "Bearer tok")
	rresp, err := http.DefaultClient.Do(rreq)
	if err != nil {
		t.Fatal(err)
	}
	var rulesResp RulesResponse
	_ = json.NewDecoder(rresp.Body).Decode(&rulesResp)
	rresp.Body.Close()
	if rresp.StatusCode != http.StatusOK || len(rulesResp.Rules) != 2 {
		t.Fatalf("rules status=%d len=%d", rresp.StatusCode, len(rulesResp.Rules))
	}
	r0 := rulesResp.Rules[0]
	if r0.NativeHitCount == nil || *r0.NativeHitCount != 42 || r0.NativeMissCount == nil || *r0.NativeMissCount != 7 {
		t.Fatalf("rule[0] native counters = %+v", r0)
	}
	if r0.HitAt != "2026-12-25T08:00:00Z" || r0.MissAt != "2026-12-25T07:59:00Z" {
		t.Fatalf("rule[0] timestamps = %+v", r0)
	}
	r1 := rulesResp.Rules[1]
	if r1.NativeHitCount != nil || r1.NativeMissCount != nil {
		t.Fatalf("rule[1] without extra should omit native counters, got %+v", r1)
	}
}

func TestSetModeAndSwitchProxyEmitEvents(t *testing.T) {
	bus := events.NewBus(16)
	sub, unsub := bus.Subscribe(events.TypeRoutingMode, events.TypeProxySwitched)
	defer unsub()

	mockMihomo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/configs":
			_ = json.NewEncoder(w).Encode(map[string]any{"mode": "global"})
		case r.Method == http.MethodPatch && r.URL.Path == "/configs":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut && r.URL.Path == "/proxies/AI":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/proxies":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"proxies": map[string]any{
					"AI": map[string]any{"name": "AI", "type": "Selector", "now": "JP-1", "all": []string{"JP-1", "SG-1"}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockMihomo.Close()

	srv := NewServerWithDeps(Deps{
		EventBus: bus,
		Mihomo:   mihomo.NewClient(mockMihomo.URL, ""),
		Options:  ServerOptions{AuthToken: "tok"},
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	mreq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/mode", strings.NewReader(`{"mode":"global"}`))
	mreq.Header.Set("Authorization", "Bearer tok")
	mreq.Header.Set("Content-Type", "application/json")
	mresp, err := http.DefaultClient.Do(mreq)
	if err != nil {
		t.Fatal(err)
	}
	mresp.Body.Close()
	if mresp.StatusCode != http.StatusOK {
		t.Fatalf("mode status = %d, want 200", mresp.StatusCode)
	}

	preq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/proxies/AI", strings.NewReader(`{"target":"JP-1"}`))
	preq.Header.Set("Authorization", "Bearer tok")
	preq.Header.Set("Content-Type", "application/json")
	presp, err := http.DefaultClient.Do(preq)
	if err != nil {
		t.Fatal(err)
	}
	presp.Body.Close()
	if presp.StatusCode != http.StatusOK {
		t.Fatalf("switch status = %d, want 200", presp.StatusCode)
	}

	got := map[string]bool{}
	for i := 0; i < 2; i++ {
		select {
		case ev := <-sub.C():
			got[ev.Type] = true
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for event %d", i)
		}
	}
	if !got[events.TypeRoutingMode] || !got[events.TypeProxySwitched] {
		t.Fatalf("got events = %v, want routing_mode and proxy_switched", got)
	}
}
