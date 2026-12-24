//go:build windows && amd64

package winapp

import (
	"testing"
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
