package events

import (
	"testing"
)

func TestBusPublishReplayAndGapDetection(t *testing.T) {
	b := NewBus(3)
	e1 := b.Publish(TypeKernelState, map[string]string{"state": "starting"})
	e2 := b.Publish(TypeRoutingMode, map[string]string{"mode": "rule"})
	e3 := b.Publish(TypeProfileChanged, map[string]string{"profile_id": "p1"})
	e4 := b.Publish(TypeConfigReloaded, map[string]string{"profile_id": "p1"})

	if e1.ID != 1 || e4.ID != 4 {
		t.Fatalf("unexpected IDs: e1=%d e4=%d", e1.ID, e4.ID)
	}

	// Ring holds [2, 3, 4]; asking since 1 yields [2, 3, 4] with no gap.
	got, gap := b.ReplaySince(1)
	if gap || len(got) != 3 || got[0].ID != e2.ID || got[2].ID != e4.ID {
		t.Fatalf("ReplaySince(1): got=%d gap=%v", len(got), gap)
	}

	// Asking since 0 (fresh client) skips gap check and gets retained events.
	got0, gap0 := b.ReplaySince(0)
	if gap0 || len(got0) != 3 {
		t.Fatalf("ReplaySince(0): got=%d gap=%v", len(got0), gap0)
	}

	// Overwrite more so oldestID jumps past sinceID+1.
	b.Publish(TypeProbeFinished, nil)
	_, gapLate := b.ReplaySince(1)
	if !gapLate {
		t.Fatal("expected gap=true when oldest retained ID > sinceID+1")
	}

	// Filtered replay.
	filtered, _ := b.ReplaySince(0, TypeProfileChanged)
	if len(filtered) != 1 || filtered[0].ID != e3.ID {
		t.Fatalf("expected only e3, got %+v", filtered)
	}
}

func TestBusSubscribeFilterAndDropAccounting(t *testing.T) {
	b := NewBus(16)
	sub, cancel := b.Subscribe(TypeRoutingMode)
	defer cancel()

	b.Publish(TypeKernelState, nil) // filtered out
	for i := 0; i < DefaultSubscriberBufSize+5; i++ {
		b.Publish(TypeRoutingMode, map[string]int{"i": i})
	}
	if dropped := sub.TakeDropped(); dropped != 5 {
		t.Fatalf("expected 5 dropped events, got %d", dropped)
	}
	if b.TotalDropped() != 5 {
		t.Fatalf("expected bus TotalDropped=5, got %d", b.TotalDropped())
	}
	if len(sub.C()) != DefaultSubscriberBufSize {
		t.Fatalf("expected buffered=%d, got %d", DefaultSubscriberBufSize, len(sub.C()))
	}
	cancel()
	// Double cancel and publish after cancel must be safe.
	cancel()
	b.Publish(TypeRoutingMode, nil)
}

func TestBusSnapshotAndClose(t *testing.T) {
	b := NewBus(4)
	b.SetSnapshotFunc(func() any { return map[string]bool{"ok": true} })
	b.Publish(TypeKernelState, nil)
	id, snap := b.Snapshot()
	if id != 1 || snap == nil {
		t.Fatalf("unexpected snapshot: id=%d snap=%v", id, snap)
	}
	sub, _ := b.Subscribe()
	b.Close()
	if _, ok := <-sub.C(); ok {
		t.Fatal("expected subscriber channel closed on Bus.Close")
	}
}
