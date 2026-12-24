package netwatch

import (
	"sync"
	"time"
)

// DefaultDebounce is the default quiet window before invoking onChange after interface churn.
const DefaultDebounce = 1500 * time.Millisecond

// Watcher monitors host network interface changes and invokes onChange after a debounce window.
type Watcher struct {
	debounce time.Duration
	onChange func()

	mu       sync.Mutex
	running  bool
	notifyCh chan struct{}
	stopCh   chan struct{}
	doneCh   chan struct{}
	cancelOS func()
}

// New constructs a Watcher with the given debounce duration and change callback.
// If debounce <= 0, DefaultDebounce (1.5s) is used.
func New(debounce time.Duration, onChange func()) *Watcher {
	if debounce <= 0 {
		debounce = DefaultDebounce
	}
	return &Watcher{
		debounce: debounce,
		onChange: onChange,
	}
}

// Start begins listening for OS network interface changes and starts the debounce loop.
// Calling Start on an already-running Watcher is a no-op.
func (w *Watcher) Start() error {
	w.mu.Lock()
	if w.running {
		w.mu.Unlock()
		return nil
	}
	notifyCh := make(chan struct{}, 1)
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	w.notifyCh = notifyCh
	w.stopCh = stopCh
	w.doneCh = doneCh
	w.running = true
	w.mu.Unlock()

	cancelOS, err := w.registerOS()
	if err != nil {
		w.mu.Lock()
		w.running = false
		w.notifyCh = nil
		w.stopCh = nil
		w.doneCh = nil
		w.cancelOS = nil
		w.mu.Unlock()
		close(stopCh)
		close(doneCh)
		return err
	}

	w.mu.Lock()
	if !w.running {
		// Stop raced with Start before cancelOS was assigned.
		w.mu.Unlock()
		if cancelOS != nil {
			cancelOS()
		}
		return nil
	}
	w.cancelOS = cancelOS
	w.mu.Unlock()

	go w.runLoop(notifyCh, stopCh, doneCh)
	return nil
}

// Stop unregisters OS notifications, stops the debounce loop, and waits for any
// in-flight callback to complete. Stop is idempotent and safe to call concurrently.
func (w *Watcher) Stop() {
	w.mu.Lock()
	if !w.running {
		w.mu.Unlock()
		return
	}
	w.running = false
	cancelOS := w.cancelOS
	stopCh := w.stopCh
	doneCh := w.doneCh
	w.cancelOS = nil
	w.notifyCh = nil
	w.stopCh = nil
	w.doneCh = nil
	w.mu.Unlock()

	if cancelOS != nil {
		cancelOS()
	}
	if stopCh != nil {
		close(stopCh)
	}
	if doneCh != nil {
		<-doneCh
	}
}

// Trigger feeds a raw interface-change event into the debouncer.
// It is non-blocking and safe to call from OS callbacks or unit tests.
func (w *Watcher) Trigger() {
	w.mu.Lock()
	ch := w.notifyCh
	w.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (w *Watcher) runLoop(notifyCh, stopCh, doneCh chan struct{}) {
	defer close(doneCh)

	var timer *time.Timer
	var timerCh <-chan time.Time

	stopTimer := func() {
		if timer == nil {
			return
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timerCh = nil
	}
	defer stopTimer()

	for {
		select {
		case <-stopCh:
			return
		case <-notifyCh:
			if timer == nil {
				timer = time.NewTimer(w.debounce)
			} else {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(w.debounce)
			}
			timerCh = timer.C
		case <-timerCh:
			timerCh = nil
			select {
			case <-stopCh:
				return
			default:
			}
			if w.onChange != nil {
				w.onChange()
			}
		}
	}
}
