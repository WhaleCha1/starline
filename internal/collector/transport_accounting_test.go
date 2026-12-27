package collector

import (
	"testing"
	"time"

	"starline/internal/mihomo"
)

func TestTransportEvidenceAndRawTrace(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	tr := NewConnTracker(nil, nil, time.Second)
	conns := []mihomo.Connection{
		{ID: "relay", Metadata: mihomo.Metadata{Type: "Inner"}, Chains: []string{"other", "front"}, Upload: 104},
		{ID: "route", Metadata: mihomo.Metadata{Type: "Inner"}, Rule: "Match", Upload: 50},
		{ID: "legacy", Chains: []string{"COMPATIBLE", "front"}, Upload: 40},
		{ID: "udp", Metadata: mihomo.Metadata{Type: "inner", Network: "udp"}, Upload: 19},
	}
	tr.IngestSnapshot(conns, now)
	sum := tr.ActiveSummary(now)
	if sum.Count != 4 || sum.UpBytes != 90 || sum.TransportUpBytes != 123 {
		t.Fatalf("wrong attribution: %+v", sum)
	}
	// Incomplete subsequent snapshots must not undo explicit type evidence.
	conns[0].Metadata.Type = ""
	conns[0].Upload += 12
	tr.IngestSnapshot(conns, now.Add(time.Second))
	var all, front int64
	for _, b := range tr.ring.drainBuckets(now, true) {
		switch b.GroupName {
		case AllGroupsKey:
			all += b.UpDelta
		case "front":
			front += b.UpDelta
		}
	}
	if all != 90 || front != 40 {
		t.Fatalf("rollups include internal bytes: %d/%d", all, front)
	}
	trace, ok := tr.ConnActivity("relay", time.Minute, now.Add(2*time.Second))
	var raw int64
	for _, seg := range trace.Segments {
		raw += seg.UpDelta
	}
	if !ok || raw != 116 {
		t.Fatalf("raw trace: %v %d", ok, raw)
	}
	conns[0].Upload = 7
	conns[0].Metadata.Type = "Tun"
	tr.IngestSnapshot(conns, now.Add(2*time.Second))
	if sum := tr.ActiveSummary(now); sum.UpBytes != 97 || sum.TransportUpBytes != 19 {
		t.Fatalf("reused ID retained attribution: %+v", sum)
	}
}

func TestKernelCounterEpoch(t *testing.T) {
	tr := NewConnTracker(nil, nil, time.Second)
	t0 := time.Unix(1800000000, 0).UTC()
	tr.IngestSnapshotWithTotals(nil, 100, 101, t0)
	fast := t0.Add(100 * time.Millisecond)
	tr.IngestSnapshotWithTotals(nil, 110, 120, fast)
	if k := tr.ActiveSummary(fast).Kernel; k.UpBytes != 110 || k.DownBytes != 120 || k.EpochObservedAt != t0 || k.ObservedAt != fast {
		t.Fatalf("raw sample lagged rate baseline: %+v", k)
	}
	if k := tr.ActiveSummary(fast.Add(6 * time.Second)).Kernel; !k.ObservedAt.IsZero() {
		t.Fatalf("exposed stale sample: %+v", k)
	}
	reset := t0.Add(time.Second)
	tr.IngestSnapshotWithTotals(nil, 0, 0, reset)
	if k := tr.ActiveSummary(reset).Kernel; k.UpBytes != 0 || k.DownBytes != 0 || k.EpochObservedAt != reset || k.ObservedAt != reset {
		t.Fatalf("counter reset epoch: %+v", k)
	}
	tr.SetClient(nil)
	if k := tr.ActiveSummary(reset).Kernel; !k.ObservedAt.IsZero() {
		t.Fatalf("exposed counters after client reset: %+v", k)
	}
}
