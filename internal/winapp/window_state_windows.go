//go:build windows

package winapp

import (
	"log"
	"unsafe"
)

const (
	wpfRestoreToMaximized = 0x0002
	swShowMinimized       = 2
)

// windowPlacement matches Win32 WINDOWPLACEMENT (44 bytes on 32-bit and 64-bit Windows).
type windowPlacement struct {
	Length           uint32
	Flags            uint32
	ShowCmd          uint32
	PtMinPosition    point
	PtMaxPosition    point
	RcNormalPosition winRect
}

func monitorInfoForRect(rc winRect, flag uintptr) (monitorInfo, bool) {
	hMon, _, _ := procMonitorFromRect.Call(uintptr(unsafe.Pointer(&rc)), flag)
	if hMon == 0 {
		return monitorInfo{}, false
	}
	mi := monitorInfo{CbSize: uint32(unsafe.Sizeof(monitorInfo{}))}
	r, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi)))
	if r == 0 {
		return monitorInfo{}, false
	}
	return mi, true
}

func captureWindowState(hwnd uintptr) (WindowState, bool) {
	if hwnd == 0 {
		return WindowState{}, false
	}
	wp := windowPlacement{Length: uint32(unsafe.Sizeof(windowPlacement{}))}
	r, _, _ := procGetWindowPlacement.Call(hwnd, uintptr(unsafe.Pointer(&wp)))
	if r == 0 {
		return WindowState{}, false
	}

	maximized := wp.ShowCmd == swMaximize ||
		(wp.ShowCmd == swShowMinimized && (wp.Flags&wpfRestoreToMaximized) != 0)

	var rect WindowRect
	if !maximized && wp.ShowCmd != swShowMinimized {
		var wr winRect
		if gr, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr))); gr != 0 {
			rect = WindowRect{
				Left:   wr.Left,
				Top:    wr.Top,
				Right:  wr.Right,
				Bottom: wr.Bottom,
			}
		}
	}
	if !rect.valid() {
		rc := wp.RcNormalPosition
		// Convert workspace coordinates from WINDOWPLACEMENT into screen coordinates.
		if mi, ok := monitorInfoForRect(rc, monitorDefaultToNearest); ok {
			offX := mi.RcWork.Left - mi.RcMonitor.Left
			offY := mi.RcWork.Top - mi.RcMonitor.Top
			rc.Left += offX
			rc.Right += offX
			rc.Top += offY
			rc.Bottom += offY
		}
		rect = WindowRect{
			Left:   rc.Left,
			Top:    rc.Top,
			Right:  rc.Right,
			Bottom: rc.Bottom,
		}
	}
	if !rect.valid() {
		return WindowState{}, false
	}
	return WindowState{
		NormalRect: rect,
		Maximized:  maximized,
	}, true
}

func persistWindowState(hwnd uintptr, statePath string) {
	if hwnd == 0 || statePath == "" {
		return
	}
	st, ok := captureWindowState(hwnd)
	if !ok {
		return
	}
	if err := saveWindowStateAtomic(statePath, st); err != nil {
		log.Printf("starline: failed to save window state %q: %v", statePath, err)
	}
}

func restoreWindowState(hwnd uintptr, statePath string) (restored bool, maximized bool) {
	if hwnd == 0 || statePath == "" {
		return false, false
	}
	st, ok := loadWindowState(statePath)
	if !ok {
		return false, false
	}

	raw := winRect{
		Left:   st.NormalRect.Left,
		Top:    st.NormalRect.Top,
		Right:  st.NormalRect.Right,
		Bottom: st.NormalRect.Bottom,
	}
	target := st.NormalRect
	if mi, hasMon := monitorInfoForRect(raw, monitorDefaultToNearest); hasMon {
		work := WindowRect{
			Left:   mi.RcWork.Left,
			Top:    mi.RcWork.Top,
			Right:  mi.RcWork.Right,
			Bottom: mi.RcWork.Bottom,
		}
		dpi := windowDPI(hwnd)
		target = clampWindowRect(
			st.NormalRect,
			work,
			scaleDPI(windowMinWidth, dpi),
			scaleDPI(windowMinHeight, dpi),
		)
	} else if workRC, hasWinMon := monitorWorkArea(hwnd, monitorDefaultToPrimary); hasWinMon {
		work := WindowRect{
			Left:   workRC.Left,
			Top:    workRC.Top,
			Right:  workRC.Right,
			Bottom: workRC.Bottom,
		}
		dpi := windowDPI(hwnd)
		target = clampWindowRect(
			st.NormalRect,
			work,
			scaleDPI(windowMinWidth, dpi),
			scaleDPI(windowMinHeight, dpi),
		)
	}

	procSetWindowPos.Call(
		hwnd, 0,
		uintptr(target.Left),
		uintptr(target.Top),
		uintptr(target.Right-target.Left),
		uintptr(target.Bottom-target.Top),
		swpNoZOrder|swpNoActivate,
	)
	return true, st.Maximized
}
