package probe

import (
	"encoding/json"
	"strings"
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
