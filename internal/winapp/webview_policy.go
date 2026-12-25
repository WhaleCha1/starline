package winapp

import (
	"strings"
	"time"
)

// DefaultWebView2BrowserArgs caps WebView2 caches and disables unused browser
// features to keep resident and disk footprint small for a desktop dashboard.
const DefaultWebView2BrowserArgs = "--disk-cache-size=10485760 --media-cache-size=1048576 --disable-features=msWebOOUI,msPdfOOUI,Translate,BackForwardCache"

// WebView2RebuildCooldown guards against EBWebView UserData directory lock
// contention when the window is closed and immediately reopened.
const WebView2RebuildCooldown = 220 * time.Millisecond

// WorkingSetTrimCooldown throttles SetProcessWorkingSetSize calls across rapid
// close/reopen cycles.
const WorkingSetTrimCooldown = 1500 * time.Millisecond

// WebView2 ProcessFailed auto-recovery bounds to prevent infinite crash loops.
const (
	WebView2ProcessFailedWindow       = 60 * time.Second
	WebView2ProcessFailedMaxRetries   = 3
	WebView2ProcessFailedBaseCooldown = 2 * time.Second
)

// COREWEBVIEW2_PROCESS_FAILED_KIND values from WebView2.h.
const (
	processFailedBrowserProcessExited       uint32 = 0
	processFailedRenderProcessExited        uint32 = 1
	processFailedRenderProcessUnresponsive  uint32 = 2
	processFailedFrameRenderProcessExited   uint32 = 3
	processFailedUtilityProcessExited       uint32 = 4
	processFailedSandboxHelperProcessExited uint32 = 5
	processFailedGPUProcessExited           uint32 = 6
	processFailedPPAPIPluginProcessExited   uint32 = 7
	processFailedPPAPIBrokerProcessExited   uint32 = 8
	processFailedUnknownProcessExited       uint32 = 9
)

// ProcessFailedRecoveryAction classifies how the native window reacts to a
// WebView2 ProcessFailed event.
type ProcessFailedRecoveryAction uint8

const (
	ProcessFailedIgnore ProcessFailedRecoveryAction = iota
	ProcessFailedRebuild
)

// ProcessFailedKindName returns a readable name for a COREWEBVIEW2_PROCESS_FAILED_KIND value.
func ProcessFailedKindName(kind uint32) string {
	switch kind {
	case processFailedBrowserProcessExited:
		return "browser_process_exited"
	case processFailedRenderProcessExited:
		return "render_process_exited"
	case processFailedRenderProcessUnresponsive:
		return "render_process_unresponsive"
	case processFailedFrameRenderProcessExited:
		return "frame_render_process_exited"
	case processFailedUtilityProcessExited:
		return "utility_process_exited"
	case processFailedSandboxHelperProcessExited:
		return "sandbox_helper_process_exited"
	case processFailedGPUProcessExited:
		return "gpu_process_exited"
	case processFailedPPAPIPluginProcessExited:
		return "ppapi_plugin_process_exited"
	case processFailedPPAPIBrokerProcessExited:
		return "ppapi_broker_process_exited"
	case processFailedUnknownProcessExited:
		return "unknown_process_exited"
	default:
		return "unrecognized_process_failed"
	}
}

// DecideProcessFailedRecovery returns whether the WebView2 instance should be
// rebuilt after the given process failure kind. Browser, main-frame renderer,
// and GPU exits trigger a bounded auto-rebuild; transient or subframe events
// are logged only.
func DecideProcessFailedRecovery(kind uint32) ProcessFailedRecoveryAction {
	switch kind {
	case processFailedBrowserProcessExited,
		processFailedRenderProcessExited,
		processFailedGPUProcessExited:
		return ProcessFailedRebuild
	default:
		return ProcessFailedIgnore
	}
}

// RecordProcessFailedAttempt prunes stale timestamps outside the rolling crash
// window and decides whether another auto-rebuild is allowed, returning the
// updated attempt history and backoff delay.
func RecordProcessFailedAttempt(history []time.Time, now time.Time) (allow bool, updated []time.Time, delay time.Duration) {
	cutoff := now.Add(-WebView2ProcessFailedWindow)
	updated = make([]time.Time, 0, len(history)+1)
	for _, ts := range history {
		if ts.After(now) {
			continue
		}
		if ts.After(cutoff) {
			updated = append(updated, ts)
		}
	}
	if len(updated) >= WebView2ProcessFailedMaxRetries {
		return false, updated, 0
	}
	attempt := len(updated)
	updated = append(updated, now)
	delay = WebView2ProcessFailedBaseCooldown << uint(attempt)
	if delay < WebView2RebuildCooldown {
		delay = WebView2RebuildCooldown
	}
	return true, updated, delay
}

// ResolveWebView2BrowserArgs returns existingEnv untouched when non-empty so
// user overrides take precedence; otherwise it returns DefaultWebView2BrowserArgs.
func ResolveWebView2BrowserArgs(existingEnv string) string {
	if strings.TrimSpace(existingEnv) != "" {
		return existingEnv
	}
	return DefaultWebView2BrowserArgs
}

// RemainingRebuildCooldown returns how long to wait before recreating the
// WebView2 environment/controller after the previous teardown completed.
func RemainingRebuildCooldown(lastDestroy time.Time, now time.Time) time.Duration {
	if lastDestroy.IsZero() {
		return 0
	}
	elapsed := now.Sub(lastDestroy)
	if elapsed < 0 {
		return WebView2RebuildCooldown
	}
	if elapsed >= WebView2RebuildCooldown {
		return 0
	}
	return WebView2RebuildCooldown - elapsed
}

// ShouldTrimWorkingSet reports whether enough time has elapsed since lastTrim
// to invoke a process working-set trim.
func ShouldTrimWorkingSet(lastTrim time.Time, now time.Time) bool {
	if lastTrim.IsZero() {
		return true
	}
	elapsed := now.Sub(lastTrim)
	return elapsed < 0 || elapsed >= WorkingSetTrimCooldown
}
