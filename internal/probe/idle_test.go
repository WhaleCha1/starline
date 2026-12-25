package probe

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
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
