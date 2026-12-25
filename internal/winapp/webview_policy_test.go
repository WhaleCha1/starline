package winapp

import (
	"testing"
	"time"
)

func TestResolveWebView2BrowserArgs(t *testing.T) {
	if got := ResolveWebView2BrowserArgs(""); got != DefaultWebView2BrowserArgs {
		t.Fatalf("empty env = %q, want default %q", got, DefaultWebView2BrowserArgs)
	}
	if got := ResolveWebView2BrowserArgs("   \t "); got != DefaultWebView2BrowserArgs {
		t.Fatalf("whitespace env = %q, want default %q", got, DefaultWebView2BrowserArgs)
	}

	custom := "--disable-gpu --proxy-server=http://127.0.0.1:7890"
	if got := ResolveWebView2BrowserArgs(custom); got != custom {
		t.Fatalf("custom env = %q, want %q untouched", got, custom)
	}
}

func TestRemainingRebuildCooldown(t *testing.T) {
	now := time.Date(2026, 12, 25, 1, 0, 0, 0, time.UTC)

	if got := RemainingRebuildCooldown(time.Time{}, now); got != 0 {
		t.Errorf("zero lastDestroy = %v, want 0", got)
	}
	if got := RemainingRebuildCooldown(now.Add(-50*time.Millisecond), now); got != 170*time.Millisecond {
		t.Errorf("50ms elapsed = %v, want 170ms", got)
	}
	if got := RemainingRebuildCooldown(now.Add(-WebView2RebuildCooldown), now); got != 0 {
		t.Errorf("exact cooldown elapsed = %v, want 0", got)
	}
	if got := RemainingRebuildCooldown(now.Add(-500*time.Millisecond), now); got != 0 {
		t.Errorf("500ms elapsed = %v, want 0", got)
	}
	if got := RemainingRebuildCooldown(now.Add(100*time.Millisecond), now); got != WebView2RebuildCooldown {
		t.Errorf("future lastDestroy = %v, want %v", got, WebView2RebuildCooldown)
	}
}

func TestShouldTrimWorkingSet(t *testing.T) {
	now := time.Date(2026, 12, 25, 1, 0, 0, 0, time.UTC)

	if !ShouldTrimWorkingSet(time.Time{}, now) {
		t.Errorf("zero lastTrim should allow trim")
	}
	if ShouldTrimWorkingSet(now.Add(-1499*time.Millisecond), now) {
		t.Errorf("1499ms elapsed should be throttled")
	}
	if !ShouldTrimWorkingSet(now.Add(-WorkingSetTrimCooldown), now) {
		t.Errorf("exact cooldown elapsed should allow trim")
	}
	if !ShouldTrimWorkingSet(now.Add(100*time.Millisecond), now) {
		t.Errorf("clock skew (future lastTrim) should allow trim")
	}
}

func TestDecideProcessFailedRecovery(t *testing.T) {
	rebuildKinds := []uint32{
		processFailedBrowserProcessExited,
		processFailedRenderProcessExited,
		processFailedGPUProcessExited,
	}
	for _, k := range rebuildKinds {
		if got := DecideProcessFailedRecovery(k); got != ProcessFailedRebuild {
			t.Errorf("DecideProcessFailedRecovery(%d %s) = %d, want ProcessFailedRebuild", k, ProcessFailedKindName(k), got)
		}
	}

	ignoreKinds := []uint32{
		processFailedRenderProcessUnresponsive,
		processFailedFrameRenderProcessExited,
		processFailedUtilityProcessExited,
		processFailedSandboxHelperProcessExited,
		processFailedPPAPIPluginProcessExited,
		processFailedPPAPIBrokerProcessExited,
		processFailedUnknownProcessExited,
		99,
	}
	for _, k := range ignoreKinds {
		if got := DecideProcessFailedRecovery(k); got != ProcessFailedIgnore {
			t.Errorf("DecideProcessFailedRecovery(%d %s) = %d, want ProcessFailedIgnore", k, ProcessFailedKindName(k), got)
		}
	}
}

func TestRecordProcessFailedAttempt(t *testing.T) {
	base := time.Date(2026, 12, 25, 2, 0, 0, 0, time.UTC)
	var history []time.Time

	wantDelays := []time.Duration{
		WebView2ProcessFailedBaseCooldown,
		WebView2ProcessFailedBaseCooldown * 2,
		WebView2ProcessFailedBaseCooldown * 4,
	}
	for i, wantDelay := range wantDelays {
		allow, next, delay := RecordProcessFailedAttempt(history, base.Add(time.Duration(i)*time.Second))
		if !allow {
			t.Fatalf("attempt %d should be allowed", i+1)
		}
		if delay != wantDelay {
			t.Errorf("attempt %d delay = %v, want %v", i+1, delay, wantDelay)
		}
		history = next
	}

	// Fourth failure inside the rolling window must be blocked.
	allow, next, delay := RecordProcessFailedAttempt(history, base.Add(10*time.Second))
	if allow {
		t.Fatalf("4th failure within window should be blocked")
	}
	if delay != 0 {
		t.Errorf("blocked delay = %v, want 0", delay)
	}
	if len(next) != WebView2ProcessFailedMaxRetries {
		t.Errorf("blocked history len = %d, want %d", len(next), WebView2ProcessFailedMaxRetries)
	}

	// After the rolling window elapses, stale failures are pruned and recovery resumes.
	allow, next, delay = RecordProcessFailedAttempt(next, base.Add(WebView2ProcessFailedWindow+5*time.Second))
	if !allow {
		t.Fatalf("failure after rolling window should be allowed")
	}
	if delay != WebView2ProcessFailedBaseCooldown {
		t.Errorf("post-window delay = %v, want %v", delay, WebView2ProcessFailedBaseCooldown)
	}
	if len(next) != 1 {
		t.Errorf("post-window history len = %d, want 1", len(next))
	}

	// Future timestamps (clock skew) are ignored safely.
	allow, next, _ = RecordProcessFailedAttempt([]time.Time{base.Add(time.Hour)}, base)
	if !allow || len(next) != 1 {
		t.Errorf("clock skew handling failed: allow=%v len=%d", allow, len(next))
	}
}
