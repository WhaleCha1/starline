package events

import (
	"sync"
	"sync/atomic"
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

func TestBusConcurrentPublishSubscribeReplayAndClose(t *testing.T) {
	b := NewBus(32)
	b.SetSnapshotFunc(func() any { return map[string]uint64{"last": b.LastID()} })

	const (
		publishers  = 6
		perPub      = 120
		subscribers = 8
		readers     = 4
	)
	eventTypes := []string{TypeKernelState, TypeRoutingMode, TypeProxySwitched, TypeHealthHeartbeat}

	var (
		wg             sync.WaitGroup
		monotoneFailed atomic.Bool
		closedSubs     atomic.Int64
	)

	// Fast and filtered subscribers churning subscribe/unsubscribe while events flow.
	for i := 0; i < subscribers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for round := 0; round < 5; round++ {
				var sub *Subscriber
				var unsub func()
				if idx%2 == 0 {
					sub, unsub = b.Subscribe(TypeRoutingMode, TypeProxySwitched)
				} else {
					sub, unsub = b.Subscribe()
				}
				var lastID uint64
				seen := 0
				for ev := range sub.C() {
					if ev.ID <= lastID {
						monotoneFailed.Store(true)
					}
					lastID = ev.ID
					seen++
					if round < 4 && seen >= 15 {
						break
					}
				}
				_ = sub.TakeDropped()
				unsub()
				unsub() // idempotent concurrent-safe double cancel
				if round == 4 {
					closedSubs.Add(1)
				}
			}
		}(i)
	}

	// Slow subscriber kept open until Close() to verify drop accounting under contention.
	slowSub, slowUnsub := b.Subscribe()
	defer slowUnsub()

	// Concurrent Snapshot / ReplaySince / LastID readers.
	stopReaders := make(chan struct{})
	var readerWG sync.WaitGroup
	for i := 0; i < readers; i++ {
		readerWG.Add(1)
		go func(idx int) {
			defer readerWG.Done()
			var cursor uint64
			for {
				select {
				case <-stopReaders:
					return
				default:
				}
				snapID, _ := b.Snapshot()
				evs, _ := b.ReplaySince(cursor, eventTypes[idx%len(eventTypes)])
				var prev uint64
				for _, ev := range evs {
					if ev.ID <= prev || ev.ID <= cursor {
						monotoneFailed.Store(true)
					}
					prev = ev.ID
				}
				if snapID > cursor {
					cursor = snapID / 2
				}
			}
		}(i)
	}

	// Concurrent publishers.
	var pubWG sync.WaitGroup
	for p := 0; p < publishers; p++ {
		pubWG.Add(1)
		go func(pid int) {
			defer pubWG.Done()
			for n := 0; n < perPub; n++ {
				b.Publish(eventTypes[(pid+n)%len(eventTypes)], n)
			}
		}(p)
	}
	pubWG.Wait()

	// Close concurrently from two goroutines to verify idempotency.
	var closeWG sync.WaitGroup
	for i := 0; i < 2; i++ {
		closeWG.Add(1)
		go func() {
			defer closeWG.Done()
			b.Close()
		}()
	}
	closeWG.Wait()

	close(stopReaders)
	readerWG.Wait()
	wg.Wait()

	if monotoneFailed.Load() {
		t.Fatal("observed non-monotonic event IDs under concurrent publish/replay/subscribe")
	}

	// Post-close Subscribe must return an already-closed channel; Publish must be a no-op.
	postID := b.LastID()
	if postID == 0 || postID > publishers*perPub {
		t.Fatalf("unexpected LastID=%d (max %d)", postID, publishers*perPub)
	}
	if ev := b.Publish(TypeRoutingMode, "after-close"); ev.ID != 0 {
		t.Fatalf("expected post-close Publish to be a no-op with ID=0, got %d", ev.ID)
	}
	postSub, postUnsub := b.Subscribe()
	defer postUnsub()
	if _, ok := <-postSub.C(); ok {
		t.Fatal("expected post-close Subscribe channel to be closed immediately")
	}

	// Drain slowSub and confirm it terminated cleanly with drop accounting intact.
	drained := 0
	for range slowSub.C() {
		drained++
	}
	if got := uint64(drained) + slowSub.TakeDropped(); got != postID {
		t.Fatalf("slow subscriber drained (%d) + dropped != LastID (%d)", drained, postID)
	}
	if closedSubs.Load() != subscribers {
		t.Fatalf("expected all %d subscribers to exit cleanly, got %d", subscribers, closedSubs.Load())
	}
}
