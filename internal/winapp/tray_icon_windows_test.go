//go:build windows

package winapp

import "testing"

func TestCreateTrayIconForState_EmbeddedPNGsDecodeCleanly(t *testing.T) {
	states := []TrayState{TrayStateOffline, TrayStateOnline, TrayStateWarn}
	for _, st := range states {
		hIcon, owned := createTrayIconForState(st)
		if hIcon == 0 {
			t.Fatalf("createTrayIconForState(%d) returned zero HICON", st)
		}
		if !owned {
			t.Fatalf("createTrayIconForState(%d) fell back to system icon instead of embedded PNG", st)
		}
		procDestroyIcon.Call(hIcon)
	}
}
