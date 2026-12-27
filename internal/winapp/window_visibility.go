package winapp

import "sync"

var (
	windowVisibilityMu sync.RWMutex
	windowVisibilityFn func(visible bool)
)

// SetWindowVisibilityHandler registers an optional callback invoked when the
// native window becomes visible (true) or minimizes, hides to tray, suspends WebView2 or
// closes (false). Pass nil to clear the handler. Safe to call concurrently.
// Implementations should be fast and non-blocking because the callback may run
// on the native window message-loop thread.
func SetWindowVisibilityHandler(fn func(visible bool)) {
	windowVisibilityMu.Lock()
	windowVisibilityFn = fn
	windowVisibilityMu.Unlock()
}

func notifyWindowVisibility(visible bool) {
	windowVisibilityMu.RLock()
	fn := windowVisibilityFn
	windowVisibilityMu.RUnlock()
	if fn != nil {
		fn(visible)
	}
}
