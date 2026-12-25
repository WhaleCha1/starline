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
