package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"starline/internal/store"
)

func TestComputePhases(t *testing.T) {
	base := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	ph := ComputePhases(
		base,
		base.Add(2*time.Millisecond),
		base.Add(35*time.Millisecond),
		base.Add(110*time.Millisecond),
		base.Add(112*time.Millisecond),
		base.Add(200*time.Millisecond),
		75,
		75.2,
	)

	if ph.TCPDialMS == nil || *ph.TCPDialMS != 2.0 {
		t.Fatalf("tcp_dial_ms = %v, want 2.0", ph.TCPDialMS)
	}
	if ph.ConnectMS == nil || *ph.ConnectMS != 35.0 {
		t.Fatalf("connect_ms = %v, want 35.0", ph.ConnectMS)
	}
	if ph.TLSMS == nil || *ph.TLSMS != 75.0 {
		t.Fatalf("tls_ms = %v, want 75.0", ph.TLSMS)
	}
	if ph.FirstRespMS == nil || *ph.FirstRespMS != 88.0 {
		t.Fatalf("first_resp_ms = %v, want 88.0", ph.FirstRespMS)
	}
	if ph.SilentTargetS == nil || *ph.SilentTargetS != 75 {
		t.Fatalf("silent_target_s = %v, want 75", ph.SilentTargetS)
	}
	if ph.SilentElapsedS == nil || *ph.SilentElapsedS != 75.2 {
		t.Fatalf("silent_elapsed_s = %v, want 75.2", ph.SilentElapsedS)
	}
}

func TestComputePhasesUnmeasuredAreNull(t *testing.T) {
	ph := ComputePhases(time.Time{}, time.Time{}, time.Time{}, time.Time{}, time.Time{}, time.Time{}, 60, 0)
	raw := ph.marshal()
	if !strings.Contains(raw, `"tcp_dial_ms":null`) || !strings.Contains(raw, `"connect_ms":null`) || !strings.Contains(raw, `"silent_elapsed_s":null`) {
		t.Fatalf("expected unmeasured phases to serialize as null, got %s", raw)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
}

func TestRunnerSetProxyURLConcurrent(t *testing.T) {
	r, err := NewRunner(context.Background(), "http://127.0.0.1:7897", nil, nil)
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	if got := r.ProxyURL(); got != "http://127.0.0.1:7897" {
		t.Fatalf("initial ProxyURL = %q, want http://127.0.0.1:7897", got)
	}

	// Sanitization and invalid update handling.
	r.SetProxyURL("http://user:pass@127.0.0.1:17897?token=secret")
	if got := r.ProxyURL(); got != "http://127.0.0.1:17897" {
		t.Fatalf("sanitized ProxyURL = %q, want http://127.0.0.1:17897", got)
	}
	r.SetProxyURL("")
	r.SetProxyURL("not-a-url")
	r.SetProxyURL("://bad")
	if got := r.ProxyURL(); got != "http://127.0.0.1:17897" {
		t.Fatalf("invalid SetProxyURL must preserve previous URL, got %q", got)
	}

	var nilRunner *Runner
	nilRunner.SetProxyURL("http://127.0.0.1:9999")
	if got := nilRunner.ProxyURL(); got != "" {
		t.Fatalf("nil Runner ProxyURL = %q, want empty", got)
	}

	// Concurrent reads and writes under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				port := 10000 + (id*200+j)%5000
				r.SetProxyURL(fmt.Sprintf("http://127.0.0.1:%d", port))
			}
		}(i)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				got := r.ProxyURL()
				if !strings.HasPrefix(got, "http://127.0.0.1:") {
					t.Errorf("unexpected concurrent ProxyURL: %q", got)
				}
			}
		}()
	}
	wg.Wait()
}

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func waitForProbeStatus(t *testing.T, st *store.Store, id int64, timeout time.Duration) store.IdleProbe {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		probes, err := st.ListIdleProbes(context.Background(), 20)
		if err != nil {
			t.Fatalf("ListIdleProbes: %v", err)
		}
		for _, p := range probes {
			if p.ID == id && p.Status != "running" {
				return p
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for probe #%d to reach terminal status", id)
	return store.IdleProbe{}
}

func TestRunnerShortCircuitsOnConnectionClose(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Connection", "close")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	st := openTestStore(t)
	r, err := NewRunner(context.Background(), "", st, nil)
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	defer r.Stop()
	r.dialTargetURL = func(string) string { return srv.URL + "/generate_204" }

	started := time.Now()
	p, err := r.Start(context.Background(), 30, "example.com")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	got := waitForProbeStatus(t, st, p.ID, 3*time.Second)
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("expected immediate short-circuit, took %v", elapsed)
	}
	if got.Status != "error" {
		t.Fatalf("status = %q, want error (not dropped)", got.Status)
	}
	if !strings.Contains(got.Detail, "Connection: close") {
		t.Fatalf("detail %q missing Connection: close", got.Detail)
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("expected 1 request, got %d", n)
	}
}

func TestRunnerConcurrencyCapAndCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	st := openTestStore(t)
	r, err := NewRunner(context.Background(), "", st, nil)
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	defer r.Stop()
	r.dialTargetURL = func(string) string { return srv.URL + "/generate_204" }

	var ids []int64
	for i := 0; i < MaxConcurrentProbes; i++ {
		p, err := r.Start(context.Background(), 60, "example.com")
		if err != nil {
			t.Fatalf("Start #%d failed: %v", i+1, err)
		}
		ids = append(ids, p.ID)
	}

	if _, err := r.Start(context.Background(), 60, "example.com"); !errors.Is(err, ErrTooManyProbes) {
		t.Fatalf("expected ErrTooManyProbes, got %v", err)
	}

	// Cancelling one active probe frees a slot for a new probe.
	if !r.Cancel(ids[0]) {
		t.Fatalf("Cancel(%d) returned false", ids[0])
	}
	got := waitForProbeStatus(t, st, ids[0], 3*time.Second)
	if got.Status != "error" {
		t.Fatalf("cancelled probe status = %q, want error", got.Status)
	}

	var p5 store.IdleProbe
	deadline := time.Now().Add(2 * time.Second)
	for {
		p5, err = r.Start(context.Background(), 60, "example.com")
		if err == nil {
			break
		}
		if !errors.Is(err, ErrTooManyProbes) || time.Now().After(deadline) {
			t.Fatalf("expected freed slot after Cancel, got %v", err)
		}
		time.Sleep(15 * time.Millisecond)
	}
	if p5.ID == 0 {
		t.Fatal("expected non-zero probe ID for replacement probe")
	}
}

func TestRunnerStopDrainsActiveProbes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	st := openTestStore(t)
	r, err := NewRunner(context.Background(), "", st, nil)
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	r.dialTargetURL = func(string) string { return srv.URL + "/generate_204" }

	p1, err := r.Start(context.Background(), 60, "example.com")
	if err != nil {
		t.Fatalf("Start p1: %v", err)
	}
	p2, err := r.Start(context.Background(), 60, "example.com")
	if err != nil {
		t.Fatalf("Start p2: %v", err)
	}

	// Give probes a moment to reach Step 2 silent wait.
	time.Sleep(80 * time.Millisecond)
	if !r.Running() {
		t.Fatal("expected a running probe before shutdown")
	}

	stopStart := time.Now()
	r.Stop()
	// Idempotent second Stop.
	r.Stop()
	if r.Running() {
		t.Fatal("drained runner still reports active probes")
	}
	if elapsed := time.Since(stopStart); elapsed > 3*time.Second {
		t.Fatalf("Stop took too long: %v", elapsed)
	}

	// Both probes must already have persisted terminal status when Stop returns.
	probes, err := st.ListIdleProbes(context.Background(), 20)
	if err != nil {
		t.Fatalf("ListIdleProbes: %v", err)
	}
	seen := map[int64]string{}
	for _, p := range probes {
		seen[p.ID] = p.Status
	}
	for _, id := range []int64{p1.ID, p2.ID} {
		if status := seen[id]; status != "error" {
			t.Fatalf("probe #%d status after Stop = %q, want error", id, status)
		}
	}

	if _, err := r.Start(context.Background(), 60, "example.com"); !errors.Is(err, ErrRunnerStopped) {
		t.Fatalf("expected ErrRunnerStopped after Stop, got %v", err)
	}
}

func TestNormalizeParamsRejectsLocalSuffixes(t *testing.T) {
	for _, host := range []string{"api.localhost", "foo.bar.localhost", "router.home.arpa", "svc.internal", "printer.local"} {
		if _, _, err := NormalizeParams(60, host); err == nil {
			t.Errorf("NormalizeParams(%q) succeeded, want error", host)
		}
	}
}

func TestRunnerDoesNotFollowRedirects(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/secret", http.StatusFound)
	}))
	defer redirector.Close()

	st := openTestStore(t)
	r, err := NewRunner(context.Background(), "", st, nil)
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	defer r.Stop()
	r.dialTargetURL = func(string) string { return redirector.URL + "/generate_204" }

	p, err := r.Start(context.Background(), 10, "example.com")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Immediately cancel once the initial redirect response has settled so the test is fast.
	time.Sleep(80 * time.Millisecond)
	r.Cancel(p.ID)
	_ = waitForProbeStatus(t, st, p.ID, 3*time.Second)

	if hits := targetHits.Load(); hits != 0 {
		t.Fatalf("expected idle probe not to follow redirects, target got %d hits", hits)
	}
}
