//go:build windows

package winapp

import (
	_ "embed"
	"fmt"
	"log"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

//go:embed assets/tray_offline.png
var trayIconOfflinePNG []byte

//go:embed assets/tray_online.png
var trayIconOnlinePNG []byte

//go:embed assets/tray_warn.png
var trayIconWarnPNG []byte

var (
	modUser32   = windows.NewLazySystemDLL("user32.dll")
	modShell32  = windows.NewLazySystemDLL("shell32.dll")
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")
	modGdi32    = windows.NewLazySystemDLL("gdi32.dll")

	procRegisterClassExW         = modUser32.NewProc("RegisterClassExW")
	procUnregisterClassW         = modUser32.NewProc("UnregisterClassW")
	procCreateWindowExW          = modUser32.NewProc("CreateWindowExW")
	procDestroyWindow            = modUser32.NewProc("DestroyWindow")
	procDefWindowProcW           = modUser32.NewProc("DefWindowProcW")
	procGetMessageW              = modUser32.NewProc("GetMessageW")
	procTranslateMessage         = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW         = modUser32.NewProc("DispatchMessageW")
	procPostMessageW             = modUser32.NewProc("PostMessageW")
	procPostQuitMessage          = modUser32.NewProc("PostQuitMessage")
	procRegisterWindowMessage    = modUser32.NewProc("RegisterWindowMessageW")
	procLoadIconW                = modUser32.NewProc("LoadIconW")
	procDestroyIcon              = modUser32.NewProc("DestroyIcon")
	procCreateIconFromResourceEx = modUser32.NewProc("CreateIconFromResourceEx")
	procCreatePopupMenu          = modUser32.NewProc("CreatePopupMenu")
	procDestroyMenu              = modUser32.NewProc("DestroyMenu")
	procAppendMenuW              = modUser32.NewProc("AppendMenuW")
	procSetMenuDefaultItem       = modUser32.NewProc("SetMenuDefaultItem")
	procTrackPopupMenu           = modUser32.NewProc("TrackPopupMenu")
	procGetCursorPos             = modUser32.NewProc("GetCursorPos")
	procSetForegroundWindow      = modUser32.NewProc("SetForegroundWindow")

	procShellNotifyIconW = modShell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW = modKernel32.NewProc("GetModuleHandleW")
)

const (
	wmNull            = 0x0000
	wmDestroy         = 0x0002
	wmClose           = 0x0010
	wmQueryEndSession = 0x0011
	wmEndSession      = 0x0016
	wmPowerBroadcast  = 0x0218
	wmApp             = 0x8000
	wmTrayCallback    = wmApp + 1
	wmTrayTip         = wmApp + 2
	wmTrayIcon        = wmApp + 3
	wmTrayRetry       = wmApp + 4

	trayRetryBaseDelay = time.Second
	trayRetryMaxDelay  = 15 * time.Second

	pbtAPMResumeSuspend   = 0x0007
	pbtAPMResumeAutomatic = 0x0012

	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmContextMenu   = 0x007B

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
	nifInfo    = 0x00000010

	niifInfo = 0x00000001

	mfString    = 0x00000000
	mfChecked   = 0x00000008
	mfPopup     = 0x00000010
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmReturnCmd   = 0x0100

	idiApplication = 32512

	// Hidden top-level window styles (no WS_VISIBLE, zero flash, receives
	// WM_POWERBROADCAST and WM_QUERYENDSESSION / WM_ENDSESSION broadcasts).
	wsPopup        = 0x80000000
	wsExToolWindow = 0x00000080

	biRGB       = 0
	dibRGBColor = 0

	trayIconID = 1

	cmdOpenDashboard  = 1001
	cmdModeRule       = 1002
	cmdModeGlobal     = 1003
	cmdModeDirect     = 1004
	cmdHealthCheck    = 1005
	cmdOpenLogs       = 1006
	cmdQuit           = 1007
	cmdToggleSysProxy = 1008

	// trayOpenDebounce matches Windows' default 500ms double-click window so a
	// double-click (WM_LBUTTONUP + WM_LBUTTONDBLCLK + WM_LBUTTONUP) fires
	// OnOpenDashboard cleanly once while keeping single-click instant.
	trayOpenDebounce = 500 * time.Millisecond
)

// TrayConfig configures a Tray icon, menu actions, and OS lifecycle callbacks.
// Callbacks run off the Win32 message-loop thread except OnShutdown, which runs
// synchronously during WM_ENDSESSION so cleanup completes before process exit.
type TrayConfig struct {
	OnOpenDashboard  func()
	OnSwitchMode     func(mode string)
	OnHealthCheck    func()
	OnOpenLogs       func()
	OnQuit           func()
	OnShutdown       func()
	OnResume         func()
	OnToggleSysProxy func()
	CurrentMode      func() string
	SysProxyEnabled  func() bool
}

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type point struct {
	X int32
	Y int32
}

type winMsg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

// notifyIconData matches Win32 NOTIFYICONDATAW (976 bytes on amd64).
type notifyIconData struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         windows.GUID
	HBalloonIcon     uintptr
}

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

type iconInfo struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  uintptr
	HbmColor uintptr
}

var (
	trayRegMu   sync.RWMutex
	activeTrays = map[uintptr]*Tray{}
	wndProcOnce sync.Once
	wndProcPtr  uintptr
)

func getWndProc() uintptr {
	wndProcOnce.Do(func() {
		wndProcPtr = syscall.NewCallback(trayWndProc)
	})
	return wndProcPtr
}

func trayWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	trayRegMu.RLock()
	t := activeTrays[hwnd]
	trayRegMu.RUnlock()

	if t != nil {
		if t.taskbarCreatedMsg != 0 && uint32(msg) == t.taskbarCreatedMsg {
			if !t.addNotifyIcon() {
				t.scheduleIconRetry()
			}
			return 0
		}
		switch uint32(msg) {
		case wmTrayCallback:
			ev := uint32(lParam & 0xFFFF)
			switch ev {
			case wmLButtonDblClk, wmLButtonUp:
				t.invokeOpenDashboard()
			case wmRButtonUp, wmContextMenu:
				t.showMenu()
			}
			return 0
		case wmTrayTip:
			t.mu.Lock()
			tip := t.pendingTip
			t.mu.Unlock()
			t.modifyTip(tip)
			return 0
		case wmTrayIcon:
			t.mu.Lock()
			state := t.state
			t.mu.Unlock()
			t.modifyIcon(state)
			return 0
		case wmTrayRetry:
			t.mu.Lock()
			t.retryScheduled = false
			added := t.iconAdded
			stopped := t.stopped
			t.mu.Unlock()
			if !stopped && !added {
				if !t.addNotifyIcon() {
					t.scheduleIconRetry()
				}
			}
			return 0
		case wmQueryEndSession:
			return 1
		case wmEndSession:
			if wParam != 0 {
				t.invokeShutdown()
			}
			return 0
		case wmPowerBroadcast:
			if wParam == pbtAPMResumeAutomatic || wParam == pbtAPMResumeSuspend {
				if fn := t.config().OnResume; fn != nil {
					go fn()
				}
				return 1
			}
			return 1
		case wmClose:
			procDestroyWindow.Call(hwnd)
			return 0
		case wmDestroy:
			t.deleteNotifyIcon()
			trayRegMu.Lock()
			delete(activeTrays, hwnd)
			trayRegMu.Unlock()
			t.mu.Lock()
			t.hwnd = 0
			t.iconAdded = false
			t.mu.Unlock()
			procPostQuitMessage.Call(0)
			return 0
		}
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return ret
}

// Tray hosts a pure-Go Win32 Shell_NotifyIconW system tray icon on a dedicated
// LockOSThread goroutine backed by a hidden top-level HWND for OS broadcasts.
type Tray struct {
	hwnd              uintptr
	hIcon             uintptr
	icons             [3]uintptr
	ownsIcons         [3]bool
	hInstance         uintptr
	className         string
	taskbarCreatedMsg uint32

	mu             sync.Mutex
	cfg            TrayConfig
	shutdownDone   bool
	lastOpenAt     time.Time
	tooltip        string
	pendingTip     string
	state          TrayState
	iconAdded      bool
	retryScheduled bool
	retryAttempt   int
	started        bool
	stopped        bool
	doneCh         chan struct{}
}

// NewTray creates a new Tray controller with initial tooltip text and legacy TrayCallbacks.
func NewTray(tooltip string, cb TrayCallbacks) *Tray {
	return NewTrayWithConfig(tooltip, TrayConfig{
		OnOpenDashboard: cb.OnOpenDashboard,
		OnSwitchMode:    cb.OnSwitchMode,
		OnHealthCheck:   cb.OnHealthCheck,
		OnOpenLogs:      cb.OnOpenLogs,
		OnQuit:          cb.OnQuit,
		CurrentMode:     cb.CurrentMode,
	})
}

// NewTrayWithConfig creates a new Tray controller with full lifecycle callbacks.
func NewTrayWithConfig(tooltip string, cfg TrayConfig) *Tray {
	if tooltip == "" {
		tooltip = "Starline — 网络路由工作台"
	}
	return &Tray{
		cfg:     cfg,
		tooltip: tooltip,
	}
}

// SetConfig replaces the tray callbacks safely at runtime.
func (t *Tray) SetConfig(cfg TrayConfig) {
	t.mu.Lock()
	t.cfg = cfg
	t.mu.Unlock()
}

func (t *Tray) config() TrayConfig {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cfg
}

func (t *Tray) invokeOpenDashboard() {
	now := time.Now()
	t.mu.Lock()
	if !t.lastOpenAt.IsZero() && now.Sub(t.lastOpenAt) < trayOpenDebounce {
		t.mu.Unlock()
		return
	}
	t.lastOpenAt = now
	fn := t.cfg.OnOpenDashboard
	t.mu.Unlock()
	if fn != nil {
		go fn()
	}
}

func (t *Tray) invokeShutdown() {
	t.mu.Lock()
	if t.shutdownDone {
		t.mu.Unlock()
		return
	}
	t.shutdownDone = true
	fn := t.cfg.OnShutdown
	t.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// Start launches the Win32 message-loop thread and registers the tray icon.
func (t *Tray) Start() error {
	t.mu.Lock()
	if t.started {
		t.mu.Unlock()
		return nil
	}
	t.started = true
	t.doneCh = make(chan struct{})
	t.mu.Unlock()

	readyCh := make(chan error, 1)
	go t.run(readyCh)
	return <-readyCh
}

// UpdateTooltip safely updates the tray icon hover tooltip text.
func (t *Tray) UpdateTooltip(text string) {
	t.mu.Lock()
	if !t.started || t.stopped || t.hwnd == 0 {
		t.tooltip = text
		t.mu.Unlock()
		return
	}
	t.tooltip = text
	t.pendingTip = text
	hwnd := t.hwnd
	t.mu.Unlock()
	procPostMessageW.Call(hwnd, wmTrayTip, 0, 0)
}

// SetState safely updates the tray icon variant (offline / online / warn).
func (t *Tray) SetState(state TrayState) {
	if state > TrayStateWarn {
		state = TrayStateOffline
	}
	t.mu.Lock()
	if t.state == state {
		t.mu.Unlock()
		return
	}
	t.state = state
	if !t.started || t.stopped || t.hwnd == 0 {
		t.mu.Unlock()
		return
	}
	hwnd := t.hwnd
	t.mu.Unlock()
	procPostMessageW.Call(hwnd, wmTrayIcon, 0, 0)
}

// Stop removes the tray icon and shuts down the message-loop goroutine cleanly.
func (t *Tray) Stop() {
	t.mu.Lock()
	if !t.started || t.stopped {
		t.mu.Unlock()
		return
	}
	t.stopped = true
	hwnd := t.hwnd
	doneCh := t.doneCh
	t.mu.Unlock()

	if hwnd != 0 {
		procPostMessageW.Call(hwnd, wmClose, 0, 0)
	}
	select {
	case <-doneCh:
	case <-time.After(3 * time.Second):
	}
}

func (t *Tray) scheduleIconRetry() {
	t.mu.Lock()
	if t.stopped || t.iconAdded || t.retryScheduled || t.hwnd == 0 || t.doneCh == nil {
		t.mu.Unlock()
		return
	}
	t.retryScheduled = true
	attempt := t.retryAttempt
	t.retryAttempt++
	shift := attempt
	if shift > 4 {
		shift = 4
	}
	delay := trayRetryBaseDelay << uint(shift)
	if delay > trayRetryMaxDelay {
		delay = trayRetryMaxDelay
	}
	hwnd := t.hwnd
	doneCh := t.doneCh
	t.mu.Unlock()

	go func() {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-doneCh:
			return
		case <-timer.C:
		}
		t.mu.Lock()
		stillActive := !t.stopped && t.hwnd == hwnd && !t.iconAdded
		if !stillActive {
			t.retryScheduled = false
		}
		t.mu.Unlock()
		if stillActive {
			procPostMessageW.Call(hwnd, wmTrayRetry, 0, 0)
		}
	}()
}

func (t *Tray) run(readyCh chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(t.doneCh)

	hInst, _, _ := procGetModuleHandleW.Call(0)
	t.hInstance = hInst
	t.className = fmt.Sprintf("starline_tray_%d", time.Now().UnixNano())

	classPtr, err := windows.UTF16PtrFromString(t.className)
	if err != nil {
		readyCh <- err
		return
	}
	tbMsgName, _ := windows.UTF16PtrFromString("TaskbarCreated")
	tbMsg, _, _ := procRegisterWindowMessage.Call(uintptr(unsafe.Pointer(tbMsgName)))
	t.taskbarCreatedMsg = uint32(tbMsg)

	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   getWndProc(),
		HInstance:     hInst,
		LpszClassName: classPtr,
	}
	atom, _, regErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		readyCh <- fmt.Errorf("RegisterClassExW failed: %w", regErr)
		return
	}
	defer procUnregisterClassW.Call(uintptr(unsafe.Pointer(classPtr)), hInst)

	titlePtr, _ := windows.UTF16PtrFromString("starline-tray")
	hwnd, _, createErr := procCreateWindowExW.Call(
		wsExToolWindow,
		uintptr(unsafe.Pointer(classPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		wsPopup,
		0, 0, 0, 0,
		0,
		0,
		hInst,
		0,
	)
	if hwnd == 0 {
		readyCh <- fmt.Errorf("CreateWindowExW failed: %w", createErr)
		return
	}

	t.mu.Lock()
	t.hwnd = hwnd
	t.mu.Unlock()

	trayRegMu.Lock()
	activeTrays[hwnd] = t
	trayRegMu.Unlock()

	t.icons[TrayStateOffline], t.ownsIcons[TrayStateOffline] = createTrayIconForState(TrayStateOffline)
	t.icons[TrayStateOnline], t.ownsIcons[TrayStateOnline] = createTrayIconForState(TrayStateOnline)
	t.icons[TrayStateWarn], t.ownsIcons[TrayStateWarn] = createTrayIconForState(TrayStateWarn)
	t.mu.Lock()
	initState := t.state
	t.mu.Unlock()
	t.hIcon = t.iconForState(initState)
	defer func() {
		for i := range t.icons {
			if t.ownsIcons[i] && t.icons[i] != 0 {
				procDestroyIcon.Call(t.icons[i])
				t.icons[i] = 0
				t.ownsIcons[i] = false
			}
		}
		t.hIcon = 0
		trayRegMu.Lock()
		delete(activeTrays, hwnd)
		trayRegMu.Unlock()
		t.mu.Lock()
		if t.hwnd == hwnd {
			t.hwnd = 0
		}
		t.iconAdded = false
		t.mu.Unlock()
	}()

	// Keep the hidden message window alive even if Explorer isn't ready yet on
	// logon so WM_ENDSESSION / WM_POWERBROADCAST still deliver, retrying NIM_ADD.
	if !t.addNotifyIcon() {
		log.Printf("starline: Shell_NotifyIconW(NIM_ADD) failed; keeping hidden message window alive and retrying")
		t.scheduleIconRetry()
	}

	readyCh <- nil

	var msg winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func (t *Tray) addNotifyIcon() bool {
	t.mu.Lock()
	hwnd := t.hwnd
	tip := t.tooltip
	state := t.state
	t.mu.Unlock()
	if hwnd == 0 {
		return false
	}
	t.hIcon = t.iconForState(state)

	nid := notifyIconData{
		CbSize:           uint32(unsafe.Sizeof(notifyIconData{})),
		HWnd:             hwnd,
		UID:              trayIconID,
		UFlags:           nifMessage | nifIcon | nifTip,
		UCallbackMessage: wmTrayCallback,
		HIcon:            t.hIcon,
	}
	copyUTF16(nid.SzTip[:], tip)
	ret, _, _ := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	ok := ret != 0
	t.mu.Lock()
	t.iconAdded = ok
	if ok {
		t.retryAttempt = 0
		t.retryScheduled = false
	}
	t.mu.Unlock()
	return ok
}

func (t *Tray) iconForState(state TrayState) uintptr {
	if int(state) < len(t.icons) && t.icons[state] != 0 {
		return t.icons[state]
	}
	return t.icons[TrayStateOffline]
}

func (t *Tray) modifyIcon(state TrayState) {
	t.mu.Lock()
	hwnd := t.hwnd
	t.mu.Unlock()
	if hwnd == 0 {
		return
	}
	hIcon := t.iconForState(state)
	if hIcon == 0 {
		return
	}
	t.hIcon = hIcon
	nid := notifyIconData{
		CbSize: uint32(unsafe.Sizeof(notifyIconData{})),
		HWnd:   hwnd,
		UID:    trayIconID,
		UFlags: nifIcon,
		HIcon:  hIcon,
	}
	if ret, _, _ := procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid))); ret == 0 {
		t.mu.Lock()
		t.iconAdded = false
		t.mu.Unlock()
		if !t.addNotifyIcon() {
			t.scheduleIconRetry()
		}
	}
}

func (t *Tray) modifyTip(tip string) {
	t.mu.Lock()
	hwnd := t.hwnd
	t.mu.Unlock()
	if hwnd == 0 {
		return
	}
	nid := notifyIconData{
		CbSize: uint32(unsafe.Sizeof(notifyIconData{})),
		HWnd:   hwnd,
		UID:    trayIconID,
		UFlags: nifTip,
	}
	copyUTF16(nid.SzTip[:], tip)
	if ret, _, _ := procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid))); ret == 0 {
		t.mu.Lock()
		t.iconAdded = false
		t.mu.Unlock()
		if !t.addNotifyIcon() {
			t.scheduleIconRetry()
		}
	}
}

func (t *Tray) deleteNotifyIcon() {
	t.mu.Lock()
	hwnd := t.hwnd
	t.mu.Unlock()
	if hwnd == 0 {
		return
	}
	nid := notifyIconData{
		CbSize: uint32(unsafe.Sizeof(notifyIconData{})),
		HWnd:   hwnd,
		UID:    trayIconID,
	}
	procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

func (t *Tray) showMenu() {
	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hMenu)

	hModeMenu, _, _ := procCreatePopupMenu.Call()
	if hModeMenu != 0 {
		defer procDestroyMenu.Call(hModeMenu)
	}

	cfg := t.config()
	curMode := ""
	if cfg.CurrentMode != nil {
		curMode = cfg.CurrentMode()
	}

	appendItem(hMenu, mfString, cmdOpenDashboard, "打开工作台")
	procSetMenuDefaultItem.Call(hMenu, cmdOpenDashboard, 0)
	procAppendMenuW.Call(hMenu, mfSeparator, 0, 0)

	if cfg.OnToggleSysProxy != nil {
		flags := uintptr(mfString)
		if cfg.SysProxyEnabled != nil && cfg.SysProxyEnabled() {
			flags |= mfChecked
		}
		appendItem(hMenu, flags, cmdToggleSysProxy, "系统代理")
	}

	if hModeMenu != 0 {
		appendModeItem(hModeMenu, cmdModeRule, "rule", curMode)
		appendModeItem(hModeMenu, cmdModeGlobal, "global", curMode)
		appendModeItem(hModeMenu, cmdModeDirect, "direct", curMode)
		appendItem(hMenu, mfPopup, hModeMenu, "切换模式")
	}

	appendItem(hMenu, mfString, cmdHealthCheck, "健康检查")
	appendItem(hMenu, mfString, cmdOpenLogs, "打开日志目录")
	procAppendMenuW.Call(hMenu, mfSeparator, 0, 0)
	appendItem(hMenu, mfString, cmdQuit, "退出")

	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))

	// Win32 requirement: foreground window before TrackPopupMenu and WM_NULL after
	// so clicking outside dismisses the popup menu cleanly.
	procSetForegroundWindow.Call(t.hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(
		hMenu,
		tpmRightButton|tpmReturnCmd,
		uintptr(pt.X),
		uintptr(pt.Y),
		0,
		t.hwnd,
		0,
	)
	procPostMessageW.Call(t.hwnd, wmNull, 0, 0)

	switch uint32(cmd) {
	case cmdOpenDashboard:
		if cfg.OnOpenDashboard != nil {
			go cfg.OnOpenDashboard()
		}
	case cmdToggleSysProxy:
		if cfg.OnToggleSysProxy != nil {
			go cfg.OnToggleSysProxy()
		}
	case cmdModeRule:
		if cfg.OnSwitchMode != nil {
			go cfg.OnSwitchMode("rule")
		}
	case cmdModeGlobal:
		if cfg.OnSwitchMode != nil {
			go cfg.OnSwitchMode("global")
		}
	case cmdModeDirect:
		if cfg.OnSwitchMode != nil {
			go cfg.OnSwitchMode("direct")
		}
	case cmdHealthCheck:
		if cfg.OnHealthCheck != nil {
			go cfg.OnHealthCheck()
		}
	case cmdOpenLogs:
		if cfg.OnOpenLogs != nil {
			go cfg.OnOpenLogs()
		}
	case cmdQuit:
		if cfg.OnQuit != nil {
			go cfg.OnQuit()
		}
	}
}

func appendModeItem(hMenu, id uintptr, mode, curMode string) {
	flags := uintptr(mfString)
	if mode == curMode {
		flags |= mfChecked
	}
	appendItem(hMenu, flags, id, ModeLabel(mode))
}

func appendItem(hMenu, flags, id uintptr, text string) {
	p, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return
	}
	procAppendMenuW.Call(hMenu, flags, id, uintptr(unsafe.Pointer(p)))
}

func copyUTF16(dst []uint16, s string) {
	encoded, err := windows.UTF16FromString(s)
	if err != nil {
		return
	}
	if len(encoded) > len(dst) {
		copy(dst[:len(dst)-1], encoded[:len(dst)-1])
		dst[len(dst)-1] = 0
		return
	}
	copy(dst, encoded)
}

// createTrayIconForState decodes an embedded 32x32 RGBA PNG into a native Win32 HICON
// using CreateIconFromResourceEx (Vista+ native PNG icon support, full alpha anti-aliasing).
// Falls back to the standard system application icon if User32 decoding fails.
func createTrayIconForState(state TrayState) (uintptr, bool) {
	var data []byte
	switch state {
	case TrayStateOnline:
		data = trayIconOnlinePNG
	case TrayStateWarn:
		data = trayIconWarnPNG
	default:
		data = trayIconOfflinePNG
	}
	if len(data) > 0 {
		const iconVersion = 0x00030000
		hIcon, _, _ := procCreateIconFromResourceEx.Call(
			uintptr(unsafe.Pointer(&data[0])),
			uintptr(len(data)),
			1,           // fIcon = TRUE
			iconVersion, // dwVer = 0x00030000
			0,           // cxDesired = actual PNG width (32px HiDPI)
			0,           // cyDesired = actual PNG height (32px HiDPI)
			0,           // LR_DEFAULTCOLOR
		)
		if hIcon != 0 {
			return hIcon, true
		}
	}
	h, _, _ := procLoadIconW.Call(0, idiApplication)
	return h, false
}
