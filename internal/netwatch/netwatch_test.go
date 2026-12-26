package netwatch

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestWatcherDebounceCoalescesBursts(t *testing.T) {
	var calls atomic.Int32
	fired := make(chan struct{}, 4)

	w := New(120*time.Millisecond, func() {
		calls.Add(1)
		select {
		case fired <- struct{}{}:
		default:
		}
	})
	if err := w.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer w.Stop()

	// Fire a burst of raw events well within the debounce window (spacing 10ms << 120ms debounce).
	for i := 0; i < 4; i++ {
		w.Trigger()
		time.Sleep(10 * time.Millisecond)
	}

	select {
	case <-fired:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for debounced callback")
	}

	// Ensure no extra callbacks fire for the coalesced burst.
	select {
	case <-fired:
		t.Fatalf("expected single coalesced callback, got extra call (total=%d)", calls.Load())
	case <-time.After(200 * time.Millisecond):
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("expected 1 coalesced callback, got %d", got)
	}

	// A second burst after quiescence fires a second callback.
	w.Trigger()
	select {
	case <-fired:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for second debounced callback")
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("expected 2 total callbacks, got %d", got)
	}
}

func TestWatcherStopIsIdempotentAndCancelsPending(t *testing.T) {
	var calls atomic.Int32
	fired := make(chan struct{}, 2)
	w := New(150*time.Millisecond, func() {
		calls.Add(1)
		select {
		case fired <- struct{}{}:
		default:
		}
	})

	// Stop before Start is a safe no-op.
	w.Stop()

	if err := w.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Idempotent second Start.
	if err := w.Start(); err != nil {
		t.Fatalf("second Start: %v", err)
	}

	w.Trigger()

	// Concurrent Stop calls must be completely safe and idempotent.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.Stop()
		}()
	}
	wg.Wait()

	// Wait past the debounce window to confirm pending event was cancelled.
	select {
	case <-fired:
		t.Fatalf("expected pending callback to be cancelled by Stop, got %d", calls.Load())
	case <-time.After(220 * time.Millisecond):
	}

	// Post-stop Trigger is ignored safely.
	w.Trigger()
	w.Stop()
}

func TestWatcherDefaultDebounce(t *testing.T) {
	w := New(0, nil)
	if w.debounce != DefaultDebounce {
		t.Fatalf("expected DefaultDebounce %v, got %v", DefaultDebounce, w.debounce)
	}
	if w.maxWait != DefaultMaxWait {
		t.Fatalf("expected DefaultMaxWait %v, got %v", DefaultMaxWait, w.maxWait)
	}
}

func TestWatcherMaxWaitPreventsStarvation(t *testing.T) {
	var calls atomic.Int32
	fired := make(chan time.Time, 8)

	debounce := 80 * time.Millisecond
	maxWait := 200 * time.Millisecond
	w := NewWithMaxWait(debounce, maxWait, func() {
		calls.Add(1)
		select {
		case fired <- time.Now():
		default:
		}
	})
	if err := w.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer w.Stop()

	stopSend := make(chan struct{})
	done := make(chan struct{})
	start := time.Now()
	go func() {
		defer close(done)
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			w.Trigger()
			select {
			case <-stopSend:
				return
			case <-ticker.C:
			}
			if time.Since(start) > 1500*time.Millisecond {
				return
			}
		}
	}()

	select {
	case fireAt := <-fired:
		close(stopSend)
		elapsed := fireAt.Sub(start)
		// Allow generous upper headroom for loaded CI runners while still proving continuous
		// triggers cannot starve the callback indefinitely (well under the 1.5s sender lifetime).
		if elapsed > maxWait+600*time.Millisecond {
			t.Fatalf("continuous events starved callback for %v (maxWait=%v)", elapsed, maxWait)
		}
		if elapsed < debounce/2 {
			t.Fatalf("callback fired far too early: %v (debounce=%v)", elapsed, debounce)
		}
	case <-time.After(2 * time.Second):
		close(stopSend)
		t.Fatal("timed out waiting for maxWait-capped callback during continuous events")
	}

	if got := calls.Load(); got < 1 {
		t.Fatalf("expected at least 1 callback within maxWait, got %d", got)
	}
	<-done
}

func TestWatcherConcurrentStartStopNoDeadlock(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var canceled atomic.Bool

	w := New(50*time.Millisecond, nil)
	w.registerOSFn = func() (func(), error) {
		close(entered)
		<-release
		return func() { canceled.Store(true) }, nil
	}

	startDone := make(chan error, 1)
	go func() {
		startDone <- w.Start()
	}()

	<-entered
	stopDone := make(chan struct{})
	go func() {
		w.Stop()
		close(stopDone)
	}()

	// Wait briefly until Stop() has flipped running=false inside w.mu.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		w.mu.Lock()
		running := w.running
		w.mu.Unlock()
		if !running {
			break
		}
		time.Sleep(time.Millisecond)
	}
	close(release)

	select {
	case err := <-startDone:
		if err != nil {
			t.Fatalf("Start returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Start did not return after release")
	}

	select {
	case <-stopDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop deadlocked waiting on doneCh when racing with Start")
	}

	if !canceled.Load() {
		t.Fatal("expected cancelOS cleanup to run when Stop raced with Start")
	}
}
