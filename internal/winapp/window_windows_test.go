//go:build windows && amd64

package winapp

import (
	"os"
	"strings"
	"testing"
	"time"
	"unsafe"
)

func TestNativeWindowStructSizes(t *testing.T) {
	if got := unsafe.Sizeof(winRect{}); got != 16 {
		t.Errorf("RECT size = %d, want 16", got)
	}
	if got := unsafe.Sizeof(ncCalcSizeParams{}); got != 56 {
		t.Errorf("NCCALCSIZE_PARAMS size = %d, want 56", got)
	}
	if got := unsafe.Sizeof(monitorInfo{}); got != 40 {
		t.Errorf("MONITORINFO size = %d, want 40", got)
	}
	if got := unsafe.Sizeof(minMaxInfo{}); got != 40 {
		t.Errorf("MINMAXINFO size = %d, want 40", got)
	}
	if got := unsafe.Sizeof(dwmMargins{}); got != 16 {
		t.Errorf("MARGINS size = %d, want 16", got)
	}
	if got := unsafe.Sizeof(windowPlacement{}); got != 44 {
		t.Errorf("WINDOWPLACEMENT size = %d, want 44", got)
	}
}

func TestParseWindowCommandAllowlist(t *testing.T) {
	valid := []struct {
		raw  string
		cmd  string
		edge string
	}{
		{`{"cmd":"drag"}`, "drag", ""},
		{`{"cmd":"minimize"}`, "minimize", ""},
		{`{"cmd":"toggle_maximize"}`, "toggle_maximize", ""},
		{`{"cmd":"close"}`, "close", ""},
		{`{"cmd":"query_state"}`, "query_state", ""},
		{`{"cmd":"resize","edge":"n"}`, "resize", "n"},
		{`{"cmd":"resize","edge":"se"}`, "resize", "se"},
		{`{"cmd":"resize","edge":"nw"}`, "resize", "nw"},
	}
	for _, tc := range valid {
		got, ok := parseWindowCommand(tc.raw)
		if !ok {
			t.Errorf("parseWindowCommand(%q) rejected, want accepted", tc.raw)
			continue
		}
		if got.Cmd != tc.cmd || got.Edge != tc.edge {
			t.Errorf("parseWindowCommand(%q) = %+v, want cmd=%q edge=%q", tc.raw, got, tc.cmd, tc.edge)
		}
	}

	invalid := []string{
		"",
		"not-json",
		`{}`,
		`{"cmd":"eval","code":"alert(1)"}`,
		`{"cmd":"exec"}`,
		`{"cmd":"resize"}`,
		`{"cmd":"resize","edge":"center"}`,
		`{"cmd":"resize","edge":"N"}`,
	}
	for _, raw := range invalid {
		if got, ok := parseWindowCommand(raw); ok {
			t.Errorf("parseWindowCommand(%q) accepted as %+v, want rejected", raw, got)
		}
	}
}

func TestResizeEdgeHitTest(t *testing.T) {
	cases := map[string]uintptr{
		"n":  htTop,
		"s":  htBottom,
		"e":  htRight,
		"w":  htLeft,
		"ne": htTopRight,
		"nw": htTopLeft,
		"se": htBottomRight,
		"sw": htBottomLeft,
	}
	for edge, want := range cases {
		got, ok := resizeEdgeHitTest(edge)
		if !ok || got != want {
			t.Errorf("resizeEdgeHitTest(%q) = (%d, %v), want (%d, true)", edge, got, ok, want)
		}
	}
	if _, ok := resizeEdgeHitTest("invalid"); ok {
		t.Errorf("resizeEdgeHitTest(invalid) returned ok=true")
	}
}

func TestBridgeOriginAndURLChecks(t *testing.T) {
	if !isAllowedBridgeOrigin("http://127.0.0.1:9099/", "http://127.0.0.1:9099") {
		t.Errorf("expected same origin to be allowed")
	}
	if !isAllowedBridgeOrigin("http://127.0.0.1:9099/settings?tab=core", "http://127.0.0.1:9099") {
		t.Errorf("expected sub-path of same origin to be allowed")
	}
	if isAllowedBridgeOrigin("http://127.0.0.1:9999/", "http://127.0.0.1:9099") {
		t.Errorf("expected mismatched port to be rejected")
	}
	if isAllowedBridgeOrigin("https://evil.example/", "http://127.0.0.1:9099") {
		t.Errorf("expected external origin to be rejected")
	}
	if isAllowedBridgeOrigin("javascript:alert(1)", "http://127.0.0.1:9099") {
		t.Errorf("expected javascript scheme to be rejected")
	}

	if !isValidHTTPURL("http://127.0.0.1:9099") || !isValidHTTPURL("https://example.com/a") {
		t.Errorf("expected http/https URLs to be valid")
	}
	for _, bad := range []string{"", "file:///C:/windows/win.ini", "javascript:alert(1)", "ms-settings:about", "http://"} {
		if isValidHTTPURL(bad) {
			t.Errorf("expected %q to be rejected", bad)
		}
	}
}

func TestScaleDPI(t *testing.T) {
	if got := scaleDPI(1280, 96); got != 1280 {
		t.Errorf("scaleDPI(1280, 96) = %d, want 1280", got)
	}
	if got := scaleDPI(1280, 144); got != 1920 {
		t.Errorf("scaleDPI(1280, 144) = %d, want 1920", got)
	}
	if got := scaleDPI(960, 0); got != 960 {
		t.Errorf("scaleDPI(960, 0) = %d, want 960", got)
	}
	if got := scaleDPI(1280, 192); got != 2560 {
		t.Errorf("scaleDPI(1280, 192) = %d, want 2560", got)
	}
}

func TestNCCalcSizeAndMinMaxInfo(t *testing.T) {
	const fakeHWND uintptr = 0x12345678
	if got := mainWndProc(fakeHWND, wmNCCalcSize, 1, 0); got != 0 {
		t.Errorf("WM_NCCALCSIZE(wParam=1) = %d, want 0", got)
	}

	var mmi minMaxInfo
	if got := mainWndProc(fakeHWND, wmGetMinMaxInfo, 0, uintptr(unsafe.Pointer(&mmi))); got != 0 {
		t.Errorf("WM_GETMINMAXINFO = %d, want 0", got)
	}
	if mmi.PtMinTrackSize.X < windowMinWidth || mmi.PtMinTrackSize.Y < windowMinHeight {
		t.Errorf("unexpected min track size: %+v", mmi.PtMinTrackSize)
	}
}

func TestEnsureWebView2BrowserArgsEnv(t *testing.T) {
	t.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", "")
	ensureWebView2BrowserArgsEnv()
	if got := os.Getenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS"); got != DefaultWebView2BrowserArgs {
		t.Errorf("env after default = %q, want %q", got, DefaultWebView2BrowserArgs)
	}

	const custom = "--disable-gpu"
	t.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", custom)
	ensureWebView2BrowserArgsEnv()
	if got := os.Getenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS"); got != custom {
		t.Errorf("env after custom override = %q, want %q", got, custom)
	}
}

func TestSuspendIdempotentAndStaleRecreate(t *testing.T) {
	w := &nativeWindow{
		hwnd:    0x1234,
		baseURL: "http://127.0.0.1:9099",
		wvState: wvStateCreating,
		wvGen:   1,
		readyCh: make(chan error, 1),
	}

	// Suspend before initial ready must unblock readyCh and advance generation.
	w.suspendWebView()
	select {
	case err := <-w.readyCh:
		if err != nil {
			t.Fatalf("readyCh err = %v, want nil", err)
		}
	default:
		t.Fatalf("expected readyCh to be signaled on early suspend")
	}

	genAfterFirst := w.wvGen
	lastDestroyFirst := w.lastDestroy
	if w.wvState != wvStateSuspended || !w.wvHidden {
		t.Fatalf("unexpected state after suspend: state=%d hidden=%v", w.wvState, w.wvHidden)
	}
	if genAfterFirst != 2 {
		t.Fatalf("wvGen = %d, want 2", genAfterFirst)
	}

	// Second suspend must be a no-op (no double bump or lastDestroy overwrite).
	time.Sleep(5 * time.Millisecond)
	w.suspendWebView()
	if w.wvGen != genAfterFirst {
		t.Errorf("idempotent suspend bumped wvGen: got %d, want %d", w.wvGen, genAfterFirst)
	}
	if !w.lastDestroy.Equal(lastDestroyFirst) {
		t.Errorf("idempotent suspend changed lastDestroy: got %v, want %v", w.lastDestroy, lastDestroyFirst)
	}

	// Stale recreate message while hidden or with old generation must be ignored.
	w.recreateScheduled = true
	w.handleRecreateMessage(genAfterFirst - 1)
	if !w.recreateScheduled {
		t.Errorf("stale generation cleared recreateScheduled")
	}
	w.handleRecreateMessage(genAfterFirst)
	if w.recreateScheduled {
		t.Errorf("current generation while hidden should clear recreateScheduled")
	}
	if w.wvState != wvStateSuspended {
		t.Errorf("expected wvStateSuspended, got %d", w.wvState)
	}
}

func TestMinimizePreservesDocumentAndOnlySignalsTransitions(t *testing.T) {
	var events []bool
	SetWindowVisibilityHandler(func(visible bool) { events = append(events, visible) })
	defer SetWindowVisibilityHandler(nil)

	w := &nativeWindow{wvState: wvStateReady, wvGen: 3}
	w.setMinimized(false)
	w.setMinimized(true)
	w.setMinimized(true)
	w.setMinimized(false)
	w.wvHidden = true
	w.setMinimized(true)
	if len(events) != 2 || events[0] || !events[1] {
		t.Fatalf("visibility transitions = %v, want [false true]", events)
	}
	if w.wvState != wvStateReady || w.wvGen != 3 || w.wvMinimized {
		t.Fatal("minimizing must preserve the live document")
	}
}

func TestWindowVisibilityHandler(t *testing.T) {
	var events []bool
	SetWindowVisibilityHandler(func(visible bool) {
		events = append(events, visible)
	})
	defer SetWindowVisibilityHandler(nil)

	w := &nativeWindow{
		hwnd:    0x1234,
		baseURL: "http://127.0.0.1:9099",
		wvState: wvStateReady,
		wvGen:   1,
		readyCh: make(chan error, 1),
	}

	w.suspendWebView()
	if len(events) != 1 || events[0] != false {
		t.Fatalf("events after suspend = %v, want [false]", events)
	}
	// Idempotent second suspend must not fire duplicate callback.
	w.suspendWebView()
	if len(events) != 1 {
		t.Fatalf("events after duplicate suspend = %v, want [false]", events)
	}

	// Clearing the handler must stop future notifications.
	SetWindowVisibilityHandler(nil)
	w.wvHidden = false
	w.wvState = wvStateReady
	w.suspendWebView()
	if len(events) != 1 {
		t.Fatalf("events after clearing handler = %v, want [false]", events)
	}
}

func TestHandleProcessFailedGuardsAndLimit(t *testing.T) {
	now := time.Now()
	w := &nativeWindow{
		hwnd:    0x1234,
		baseURL: "http://127.0.0.1:9099",
		wvState: wvStateReady,
		wvGen:   5,
		readyCh: make(chan error, 1),
	}

	// Non-rebuild kind must leave state untouched.
	w.handleProcessFailed(processFailedRenderProcessUnresponsive, 5)
	if w.wvState != wvStateReady || w.wvGen != 5 {
		t.Fatalf("unresponsive kind mutated state: state=%d gen=%d", w.wvState, w.wvGen)
	}

	// Stale generation must leave state untouched.
	w.handleProcessFailed(processFailedRenderProcessExited, 4)
	if w.wvState != wvStateReady || w.wvGen != 5 {
		t.Fatalf("stale generation mutated state: state=%d gen=%d", w.wvState, w.wvGen)
	}

	// Hidden window must leave state untouched.
	w.wvHidden = true
	w.handleProcessFailed(processFailedRenderProcessExited, 5)
	if w.wvState != wvStateReady || w.wvGen != 5 {
		t.Fatalf("hidden window mutated state: state=%d gen=%d", w.wvState, w.wvGen)
	}
	w.wvHidden = false

	// Reaching max retries inside rolling window must suspend without scheduling rebuild.
	w.crashHistory = []time.Time{
		now.Add(-20 * time.Second),
		now.Add(-10 * time.Second),
		now.Add(-2 * time.Second),
	}
	w.handleProcessFailed(processFailedGPUProcessExited, 5)
	if w.wvState != wvStateSuspended {
		t.Fatalf("expected wvStateSuspended after crash limit, got %d", w.wvState)
	}
	if w.recreateScheduled {
		t.Fatalf("expected recreateScheduled=false after crash limit")
	}
	if w.wvGen != 6 {
		t.Fatalf("wvGen = %d, want 6", w.wvGen)
	}
}

func TestDefaultTrayTooltip(t *testing.T) {
	tray := NewTrayWithConfig("", TrayConfig{})
	if tray.tooltip == "" {
		t.Fatalf("expected non-empty default tooltip")
	}
	if strings.Contains(tray.tooltip, "Clash") || strings.Contains(tray.tooltip, "Mihomo") {
		t.Fatalf("default tooltip still contains stale branding: %q", tray.tooltip)
	}
	if !strings.Contains(tray.tooltip, "Starline") {
		t.Fatalf("default tooltip missing Starline branding: %q", tray.tooltip)
	}
}
