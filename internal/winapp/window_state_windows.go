//go:build windows

package winapp

import (
	"log"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wpfRestoreToMaximized = 0x0002
	swShowMinimized       = 2
	mdtEffectiveDPI       = 0
)

var (
	modShcore            = windows.NewLazySystemDLL("shcore.dll")
	procGetDpiForMonitor = modShcore.NewProc("GetDpiForMonitor")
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

func monitorInfoForRect(rc winRect, flag uintptr) (uintptr, monitorInfo, bool) {
	hMon, _, _ := procMonitorFromRect.Call(uintptr(unsafe.Pointer(&rc)), flag)
	if hMon == 0 {
		return 0, monitorInfo{}, false
	}
	mi := monitorInfo{CbSize: uint32(unsafe.Sizeof(monitorInfo{}))}
	r, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi)))
	if r == 0 {
		return 0, monitorInfo{}, false
	}
	return hMon, mi, true
}

func primaryMonitorInfo() (monitorInfo, bool) {
	origin := winRect{Left: 0, Top: 0, Right: 1, Bottom: 1}
	_, mi, ok := monitorInfoForRect(origin, monitorDefaultToPrimary)
	return mi, ok
}

func monitorEffectiveDPI(hMon uintptr, fallbackHWND uintptr) uint32 {
	if hMon != 0 && procGetDpiForMonitor.Find() == nil {
		var dpiX, dpiY uint32
		hr, _, _ := procGetDpiForMonitor.Call(
			hMon,
			mdtEffectiveDPI,
			uintptr(unsafe.Pointer(&dpiX)),
			uintptr(unsafe.Pointer(&dpiY)),
		)
		if int32(hr) >= 0 && dpiX > 0 {
			return dpiX
		}
	}
	return windowDPI(fallbackHWND)
}

// workspaceRectToScreen converts Win32 WINDOWPLACEMENT.rcNormalPosition workspace
// coordinates (relative to the primary monitor's work area) to virtual-screen coordinates.
func workspaceRectToScreen(rc, primaryMon, primaryWork WindowRect) WindowRect {
	offX := primaryWork.Left - primaryMon.Left
	offY := primaryWork.Top - primaryMon.Top
	return WindowRect{
		Left:   rc.Left + offX,
		Top:    rc.Top + offY,
		Right:  rc.Right + offX,
		Bottom: rc.Bottom + offY,
	}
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
		rc := WindowRect{
			Left:   wp.RcNormalPosition.Left,
			Top:    wp.RcNormalPosition.Top,
			Right:  wp.RcNormalPosition.Right,
			Bottom: wp.RcNormalPosition.Bottom,
		}
		if mi, ok := primaryMonitorInfo(); ok {
			rc = workspaceRectToScreen(
				rc,
				WindowRect{Left: mi.RcMonitor.Left, Top: mi.RcMonitor.Top, Right: mi.RcMonitor.Right, Bottom: mi.RcMonitor.Bottom},
				WindowRect{Left: mi.RcWork.Left, Top: mi.RcWork.Top, Right: mi.RcWork.Right, Bottom: mi.RcWork.Bottom},
			)
		}
		rect = rc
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
	if hMon, mi, hasMon := monitorInfoForRect(raw, monitorDefaultToNearest); hasMon {
		work := WindowRect{
			Left:   mi.RcWork.Left,
			Top:    mi.RcWork.Top,
			Right:  mi.RcWork.Right,
			Bottom: mi.RcWork.Bottom,
		}
		dpi := monitorEffectiveDPI(hMon, hwnd)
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

func clampWindowToNearestMonitor(hwnd uintptr) {
	if hwnd == 0 || isWindowZoomed(hwnd) || isWindowIconic(hwnd) {
		return
	}
	var wr winRect
	if r, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr))); r == 0 {
		return
	}
	cur := WindowRect{Left: wr.Left, Top: wr.Top, Right: wr.Right, Bottom: wr.Bottom}
	if !cur.valid() {
		return
	}
	hMon, mi, ok := monitorInfoForRect(wr, monitorDefaultToNearest)
	if !ok {
		return
	}
	work := WindowRect{Left: mi.RcWork.Left, Top: mi.RcWork.Top, Right: mi.RcWork.Right, Bottom: mi.RcWork.Bottom}
	dpi := monitorEffectiveDPI(hMon, hwnd)
	clamped := clampWindowRect(cur, work, scaleDPI(windowMinWidth, dpi), scaleDPI(windowMinHeight, dpi))
	if clamped == cur {
		return
	}
	procSetWindowPos.Call(
		hwnd, 0,
		uintptr(clamped.Left),
		uintptr(clamped.Top),
		uintptr(clamped.Right-clamped.Left),
		uintptr(clamped.Bottom-clamped.Top),
		swpNoZOrder|swpNoActivate,
	)
}
