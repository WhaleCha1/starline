//go:build windows && amd64

package winapp

import (
	"sync/atomic"
	"testing"
	"time"
	"unsafe"
)

func TestWin32StructSizes(t *testing.T) {
	if got := unsafe.Sizeof(notifyIconData{}); got != 976 {
		t.Errorf("NOTIFYICONDATAW size = %d, want 976", got)
	}
	if got := unsafe.Sizeof(wndClassExW{}); got != 80 {
		t.Errorf("WNDCLASSEXW size = %d, want 80", got)
	}
	if got := unsafe.Sizeof(winMsg{}); got != 48 {
		t.Errorf("MSG size = %d, want 48", got)
	}
}

func TestFindAppBrowserNoPanic(t *testing.T) {
	_ = FindAppBrowser()
}

func TestCopyUTF16Truncation(t *testing.T) {
	var buf [6]uint16
	copyUTF16(buf[:], "abcdefghij")
	if buf[5] != 0 {
		t.Errorf("expected null terminator at last index, got %d", buf[5])
	}
	if buf[0] != 'a' || buf[4] != 'e' {
		t.Errorf("unexpected truncated content: %v", buf)
	}
}

func TestTrayPowerAndShutdownBroadcasts(t *testing.T) {
	const fakeHWND uintptr = 0xDEADBEEF

	var shutdownCalls atomic.Int32
	resumeCh := make(chan struct{}, 4)

	tray := NewTrayWithConfig("starline test", TrayConfig{
		OnShutdown: func() {
			shutdownCalls.Add(1)
		},
		OnResume: func() {
			resumeCh <- struct{}{}
		},
		OnToggleSysProxy: func() {},
	})

	trayRegMu.Lock()
	activeTrays[fakeHWND] = tray
	trayRegMu.Unlock()
	defer func() {
		trayRegMu.Lock()
		delete(activeTrays, fakeHWND)
		trayRegMu.Unlock()
	}()

	// WM_QUERYENDSESSION must return TRUE (1) to permit shutdown.
	if got := trayWndProc(fakeHWND, wmQueryEndSession, 0, 0); got != 1 {
		t.Fatalf("WM_QUERYENDSESSION returned %d, want 1", got)
	}

	// WM_ENDSESSION with wParam=0 (cancelled shutdown) must not invoke OnShutdown.
	if got := trayWndProc(fakeHWND, wmEndSession, 0, 0); got != 0 {
		t.Fatalf("WM_ENDSESSION(0) returned %d, want 0", got)
	}
	if shutdownCalls.Load() != 0 {
		t.Fatalf("OnShutdown called on cancelled WM_ENDSESSION")
	}

	// WM_ENDSESSION with wParam=1 must invoke OnShutdown synchronously and at most once.
	if got := trayWndProc(fakeHWND, wmEndSession, 1, 0); got != 0 {
		t.Fatalf("WM_ENDSESSION(1) returned %d, want 0", got)
	}
	if shutdownCalls.Load() != 1 {
		t.Fatalf("OnShutdown count = %d, want 1", shutdownCalls.Load())
	}
	// Duplicate WM_ENDSESSION must remain idempotent.
	_ = trayWndProc(fakeHWND, wmEndSession, 1, 0)
	if shutdownCalls.Load() != 1 {
		t.Fatalf("duplicate WM_ENDSESSION called OnShutdown again: %d", shutdownCalls.Load())
	}

	// WM_POWERBROADCAST with resume events must trigger OnResume and return TRUE (1).
	for _, ev := range []uintptr{pbtAPMResumeAutomatic, pbtAPMResumeSuspend} {
		if got := trayWndProc(fakeHWND, wmPowerBroadcast, ev, 0); got != 1 {
			t.Fatalf("WM_POWERBROADCAST(%#x) returned %d, want 1", ev, got)
		}
		select {
		case <-resumeCh:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for OnResume on event %#x", ev)
		}
	}

	// Unrelated power broadcast event should not trigger OnResume.
	if got := trayWndProc(fakeHWND, wmPowerBroadcast, 0x0004 /* PBT_APMSUSPEND */, 0); got != 1 {
		t.Fatalf("WM_POWERBROADCAST(suspend) returned %d, want 1", got)
	}
	select {
	case <-resumeCh:
		t.Fatalf("unexpected OnResume call on unrelated WM_POWERBROADCAST")
	case <-time.After(50 * time.Millisecond):
	}
}
