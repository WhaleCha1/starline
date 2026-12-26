//go:build windows

package winapp

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modDwmapi = windows.NewLazySystemDLL("dwmapi.dll")
	modOle32  = windows.NewLazySystemDLL("ole32.dll")

	procFindWindowW              = modUser32.NewProc("FindWindowW")
	procShowWindow               = modUser32.NewProc("ShowWindow")
	procIsZoomed                 = modUser32.NewProc("IsZoomed")
	procIsIconic                 = modUser32.NewProc("IsIconic")
	procGetClientRect            = modUser32.NewProc("GetClientRect")
	procGetWindowRect            = modUser32.NewProc("GetWindowRect")
	procGetWindowPlacement       = modUser32.NewProc("GetWindowPlacement")
	procSetWindowPos             = modUser32.NewProc("SetWindowPos")
	procReleaseCapture           = modUser32.NewProc("ReleaseCapture")
	procSendMessageW             = modUser32.NewProc("SendMessageW")
	procMonitorFromWindow        = modUser32.NewProc("MonitorFromWindow")
	procMonitorFromRect          = modUser32.NewProc("MonitorFromRect")
	procGetMonitorInfoW          = modUser32.NewProc("GetMonitorInfoW")
	procGetDpiForWindow          = modUser32.NewProc("GetDpiForWindow")
	procLoadCursorW              = modUser32.NewProc("LoadCursorW")
	procGetWindowThreadProcessId = modUser32.NewProc("GetWindowThreadProcessId")
	procAllowSetForegroundWindow = modUser32.NewProc("AllowSetForegroundWindow")

	procGetCurrentProcess    = modKernel32.NewProc("GetCurrentProcess")
	procSetProcessWorkingSet = modKernel32.NewProc("SetProcessWorkingSetSize")

	procCreateSolidBrush = modGdi32.NewProc("CreateSolidBrush")
	procDeleteObject     = modGdi32.NewProc("DeleteObject")

	procDwmExtendFrameIntoClientArea = modDwmapi.NewProc("DwmExtendFrameIntoClientArea")
	procDwmSetWindowAttribute        = modDwmapi.NewProc("DwmSetWindowAttribute")

	procCoInitializeEx = modOle32.NewProc("CoInitializeEx")
	procCoUninitialize = modOle32.NewProc("CoUninitialize")
)

const (
	wsOverlappedWindow = 0x00CF0000
	wsClipChildren     = 0x02000000

	wmSize          = 0x0005
	wmMove          = 0x0003
	wmGetMinMaxInfo = 0x0024
	wmNCCalcSize    = 0x0083
	wmNCLButtonDown = 0x00A1
	wmDPIChanged    = 0x02E0

	wmAppShow          = wmApp + 10
	wmAppDestroy       = wmApp + 11
	wmAppNavigate      = wmApp + 12
	wmAppNCAction      = wmApp + 13
	wmAppRecreate      = wmApp + 14
	wmAppProcessFailed = wmApp + 15

	sizeMinimized = 1

	swHide     = 0
	swShow     = 5
	swMinimize = 6
	swRestore  = 9
	swMaximize = 3

	swpNoSize       = 0x0001
	swpNoMove       = 0x0002
	swpNoZOrder     = 0x0004
	swpFrameChanged = 0x0020
	swpNoActivate   = 0x0010

	htCaption     = 2
	htLeft        = 10
	htRight       = 11
	htTop         = 12
	htTopLeft     = 13
	htTopRight    = 14
	htBottom      = 15
	htBottomLeft  = 16
	htBottomRight = 17

	idcArrow = 32512

	monitorDefaultToPrimary = 1
	monitorDefaultToNearest = 2

	dwmwaUseImmersiveDarkMode   = 20
	dwmwaWindowCornerPreference = 33
	dwmwcpRound                 = 2

	coinitApartmentThreaded = 0x2
	errorClassAlreadyExists = 1410
	sOK                     = 0
	sFalse                  = 1
	eNoInterface            = 0x80004002
)

type winRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type ncCalcSizeParams struct {
	Rgrc  [3]winRect
	Lppos uintptr
}

type monitorInfo struct {
	CbSize    uint32
	RcMonitor winRect
	RcWork    winRect
	DwFlags   uint32
}

type minMaxInfo struct {
	PtReserved     point
	PtMaxSize      point
	PtMaxPosition  point
	PtMinTrackSize point
	PtMaxTrackSize point
}

type dwmMargins struct {
	CxLeftWidth    int32
	CxRightWidth   int32
	CyTopHeight    int32
	CyBottomHeight int32
}

func scaleDPI(px int32, dpi uint32) int32 {
	if dpi == 0 {
		dpi = 96
	}
	return int32((int64(px)*int64(dpi) + 48) / 96)
}

func rasterizationScaleForDPI(dpi uint32) float64 {
	if dpi == 0 {
		dpi = 96
	}
	return float64(dpi) / 96.0
}

// osLParamPointer converts a Win32 lParam that is documented to hold a pointer
// to OS-allocated (non-Go) memory into an unsafe.Pointer.
func osLParamPointer(lParam uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&lParam))
}

func isWindowZoomed(hwnd uintptr) bool {
	r, _, _ := procIsZoomed.Call(hwnd)
	return r != 0
}

func isWindowIconic(hwnd uintptr) bool {
	r, _, _ := procIsIconic.Call(hwnd)
	return r != 0
}

func windowDPI(hwnd uintptr) uint32 {
	if procGetDpiForWindow.Find() == nil {
		if r, _, _ := procGetDpiForWindow.Call(hwnd); r > 0 {
			return uint32(r)
		}
	}
	return 96
}

func monitorWorkArea(hwnd uintptr, flag uintptr) (winRect, bool) {
	hMon, _, _ := procMonitorFromWindow.Call(hwnd, flag)
	if hMon == 0 {
		return winRect{}, false
	}
	mi := monitorInfo{CbSize: uint32(unsafe.Sizeof(monitorInfo{}))}
	r, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi)))
	if r == 0 {
		return winRect{}, false
	}
	return mi.RcWork, true
}

func applyDWMFrame(hwnd uintptr) {
	margins := dwmMargins{CxLeftWidth: 0, CxRightWidth: 0, CyTopHeight: 1, CyBottomHeight: 0}
	if procDwmExtendFrameIntoClientArea.Find() == nil {
		procDwmExtendFrameIntoClientArea.Call(hwnd, uintptr(unsafe.Pointer(&margins)))
	}
	if procDwmSetWindowAttribute.Find() == nil {
		var dark int32 = 1
		procDwmSetWindowAttribute.Call(hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&dark)), unsafe.Sizeof(dark))
		var round int32 = dwmwcpRound
		procDwmSetWindowAttribute.Call(hwnd, dwmwaWindowCornerPreference, uintptr(unsafe.Pointer(&round)), unsafe.Sizeof(round))
	}
	procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoZOrder|swpFrameChanged)
}

func centerAndSizeWindow(hwnd uintptr) {
	dpi := windowDPI(hwnd)
	w := scaleDPI(windowDefaultWidth, dpi)
	h := scaleDPI(windowDefaultHeight, dpi)
	x, y := int32(100), int32(100)

	if work, ok := monitorWorkArea(hwnd, monitorDefaultToPrimary); ok {
		workW := work.Right - work.Left
		workH := work.Bottom - work.Top
		if workW > 0 && w > workW {
			w = workW
		}
		if workH > 0 && h > workH {
			h = workH
		}
		x = work.Left + (workW-w)/2
		y = work.Top + (workH-h)/2
	}

	procSetWindowPos.Call(
		hwnd, 0,
		uintptr(x), uintptr(y),
		uintptr(w), uintptr(h),
		swpNoZOrder|swpNoActivate,
	)
}
