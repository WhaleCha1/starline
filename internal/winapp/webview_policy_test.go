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
