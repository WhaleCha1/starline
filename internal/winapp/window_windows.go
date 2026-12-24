//go:build windows

package winapp

import (
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

const mainWindowClassName = "starline_main_window"

const (
	windowDefaultWidth  = 1280
	windowDefaultHeight = 840
	windowMinWidth      = 960
	windowMinHeight     = 640

	// Obsidian dark base #0e1117.
	bgRed   uint8 = 0x0E
	bgGreen uint8 = 0x11
	bgBlue  uint8 = 0x17
	// Win32 COLORREF is 0x00BBGGRR.
	bgColorRef uintptr = 0x0017110E

	nativeInitScript = "window.__STARLINE_NATIVE_WINDOW__ = true;"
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
	procSetWindowPos             = modUser32.NewProc("SetWindowPos")
	procReleaseCapture           = modUser32.NewProc("ReleaseCapture")
	procSendMessageW             = modUser32.NewProc("SendMessageW")
	procMonitorFromWindow        = modUser32.NewProc("MonitorFromWindow")
	procGetMonitorInfoW          = modUser32.NewProc("GetMonitorInfoW")
	procGetDpiForWindow          = modUser32.NewProc("GetDpiForWindow")
	procLoadCursorW              = modUser32.NewProc("LoadCursorW")
	procGetWindowThreadProcessId = modUser32.NewProc("GetWindowThreadProcessId")
	procAllowSetForegroundWindow = modUser32.NewProc("AllowSetForegroundWindow")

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

	wmAppShow     = wmApp + 10
	wmAppDestroy  = wmApp + 11
	wmAppNavigate = wmApp + 12
	wmAppNCAction = wmApp + 13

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

// --- Minimal COM vtbl bindings for WebView2 ---

type comUnknownVtbl struct {
	queryInterface edge.ComProc
	addRef         edge.ComProc
	release        edge.ComProc
}

type comUnknown struct {
	vtbl *comUnknownVtbl
}

func (u *comUnknown) release() {
	if u != nil && u.vtbl != nil {
		u.vtbl.release.Call(uintptr(unsafe.Pointer(u)))
	}
}

type wvEventToken struct {
	value int64
}

type wvEnvironmentVtbl struct {
	comUnknownVtbl
	createCoreWebView2Controller     edge.ComProc
	createWebResourceResponse        edge.ComProc
	getBrowserVersionString          edge.ComProc
	addNewBrowserVersionAvailable    edge.ComProc
	removeNewBrowserVersionAvailable edge.ComProc
}

type wvEnvironment struct {
	vtbl *wvEnvironmentVtbl
}

func (e *wvEnvironment) addRef() {
	if e != nil && e.vtbl != nil {
		e.vtbl.addRef.Call(uintptr(unsafe.Pointer(e)))
	}
}

func (e *wvEnvironment) release() {
	if e != nil && e.vtbl != nil {
		e.vtbl.release.Call(uintptr(unsafe.Pointer(e)))
	}
}

func (e *wvEnvironment) createController(hwnd uintptr, handler *wvControllerCompletedHandler) error {
	hr, _, _ := e.vtbl.createCoreWebView2Controller.Call(
		uintptr(unsafe.Pointer(e)),
		hwnd,
		uintptr(unsafe.Pointer(handler)),
	)
	if int32(hr) < 0 {
		return syscall.Errno(hr)
	}
	return nil
}

type wvControllerVtbl struct {
	comUnknownVtbl
	getIsVisible                      edge.ComProc
	putIsVisible                      edge.ComProc
	getBounds                         edge.ComProc
	putBounds                         edge.ComProc
	getZoomFactor                     edge.ComProc
	putZoomFactor                     edge.ComProc
	addZoomFactorChanged              edge.ComProc
	removeZoomFactorChanged           edge.ComProc
	setBoundsAndZoomFactor            edge.ComProc
	moveFocus                         edge.ComProc
	addMoveFocusRequested             edge.ComProc
	removeMoveFocusRequested          edge.ComProc
	addGotFocus                       edge.ComProc
	removeGotFocus                    edge.ComProc
	addLostFocus                      edge.ComProc
	removeLostFocus                   edge.ComProc
	addAcceleratorKeyPressed          edge.ComProc
	removeAcceleratorKeyPressed       edge.ComProc
	getParentWindow                   edge.ComProc
	putParentWindow                   edge.ComProc
	notifyParentWindowPositionChanged edge.ComProc
	close                             edge.ComProc
	getCoreWebView2                   edge.ComProc
}

type wvController struct {
	vtbl *wvControllerVtbl
}

func (c *wvController) close() {
	if c != nil && c.vtbl != nil {
		c.vtbl.close.Call(uintptr(unsafe.Pointer(c)))
	}
}

func (c *wvController) release() {
	if c != nil && c.vtbl != nil {
		c.vtbl.release.Call(uintptr(unsafe.Pointer(c)))
	}
}

func (c *wvController) asEdge() *edge.ICoreWebView2Controller {
	return (*edge.ICoreWebView2Controller)(unsafe.Pointer(c))
}

func (c *wvController) putBounds(r winRect) error {
	hr, _, _ := c.vtbl.putBounds.Call(
		uintptr(unsafe.Pointer(c)),
		uintptr(unsafe.Pointer(&r)),
	)
	if int32(hr) < 0 {
		return syscall.Errno(hr)
	}
	return nil
}

func (c *wvController) putIsVisible(visible bool) error {
	var v uintptr
	if visible {
		v = 1
	}
	hr, _, _ := c.vtbl.putIsVisible.Call(uintptr(unsafe.Pointer(c)), v)
	if int32(hr) < 0 {
		return syscall.Errno(hr)
	}
	return nil
}

func (c *wvController) notifyParentWindowPositionChanged() {
	if c != nil && c.vtbl != nil {
		c.vtbl.notifyParentWindowPositionChanged.Call(uintptr(unsafe.Pointer(c)))
	}
}

type wvWebView2Vtbl struct {
	comUnknownVtbl
	getSettings                            edge.ComProc
	getSource                              edge.ComProc
	navigate                               edge.ComProc
	navigateToString                       edge.ComProc
	addNavigationStarting                  edge.ComProc
	removeNavigationStarting               edge.ComProc
	addContentLoading                      edge.ComProc
	removeContentLoading                   edge.ComProc
	addSourceChanged                       edge.ComProc
	removeSourceChanged                    edge.ComProc
	addHistoryChanged                      edge.ComProc
	removeHistoryChanged                   edge.ComProc
	addNavigationCompleted                 edge.ComProc
	removeNavigationCompleted              edge.ComProc
	addFrameNavigationStarting             edge.ComProc
	removeFrameNavigationStarting          edge.ComProc
	addFrameNavigationCompleted            edge.ComProc
	removeFrameNavigationCompleted         edge.ComProc
	addScriptDialogOpening                 edge.ComProc
	removeScriptDialogOpening              edge.ComProc
	addPermissionRequested                 edge.ComProc
	removePermissionRequested              edge.ComProc
	addProcessFailed                       edge.ComProc
	removeProcessFailed                    edge.ComProc
	addScriptToExecuteOnDocumentCreated    edge.ComProc
	removeScriptToExecuteOnDocumentCreated edge.ComProc
	executeScript                          edge.ComProc
	capturePreview                         edge.ComProc
	reload                                 edge.ComProc
	postWebMessageAsJSON                   edge.ComProc
	postWebMessageAsString                 edge.ComProc
	addWebMessageReceived                  edge.ComProc
	removeWebMessageReceived               edge.ComProc
	callDevToolsProtocolMethod             edge.ComProc
	getBrowserProcessID                    edge.ComProc
	getCanGoBack                           edge.ComProc
	getCanGoForward                        edge.ComProc
	goBack                                 edge.ComProc
	goForward                              edge.ComProc
	getDevToolsProtocolEventReceiver       edge.ComProc
	stop                                   edge.ComProc
	addNewWindowRequested                  edge.ComProc
	removeNewWindowRequested               edge.ComProc
}

type wvWebView2 struct {
	vtbl *wvWebView2Vtbl
}

func (w *wvWebView2) asEdge() *edge.ICoreWebView2 {
	return (*edge.ICoreWebView2)(unsafe.Pointer(w))
}

func (w *wvWebView2) release() {
	if w != nil && w.vtbl != nil {
		w.vtbl.release.Call(uintptr(unsafe.Pointer(w)))
	}
}

func (w *wvWebView2) addWebMessageReceived(h *wvMessageHandler, token *wvEventToken) error {
	hr, _, _ := w.vtbl.addWebMessageReceived.Call(
		uintptr(unsafe.Pointer(w)),
		uintptr(unsafe.Pointer(h)),
		uintptr(unsafe.Pointer(token)),
	)
	if int32(hr) < 0 {
		return syscall.Errno(hr)
	}
	return nil
}

func (w *wvWebView2) addNewWindowRequested(h *wvNewWindowHandler, token *wvEventToken) error {
	hr, _, _ := w.vtbl.addNewWindowRequested.Call(
		uintptr(unsafe.Pointer(w)),
		uintptr(unsafe.Pointer(h)),
		uintptr(unsafe.Pointer(token)),
	)
	if int32(hr) < 0 {
		return syscall.Errno(hr)
	}
	return nil
}

type wvWebMessageArgsVtbl struct {
	comUnknownVtbl
	getSource                edge.ComProc
	getWebMessageAsJSON      edge.ComProc
	tryGetWebMessageAsString edge.ComProc
}

type wvWebMessageArgs struct {
	vtbl *wvWebMessageArgsVtbl
}

func (a *wvWebMessageArgs) getSource() (string, error) {
	var ptr *uint16
	hr, _, _ := a.vtbl.getSource.Call(
		uintptr(unsafe.Pointer(a)),
		uintptr(unsafe.Pointer(&ptr)),
	)
	if int32(hr) < 0 {
		return "", syscall.Errno(hr)
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(ptr))
	return windows.UTF16PtrToString(ptr), nil
}

func (a *wvWebMessageArgs) tryGetMessageAsString() (string, error) {
	var ptr *uint16
	hr, _, _ := a.vtbl.tryGetWebMessageAsString.Call(
		uintptr(unsafe.Pointer(a)),
		uintptr(unsafe.Pointer(&ptr)),
	)
	if int32(hr) < 0 {
		return "", syscall.Errno(hr)
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(ptr))
	return windows.UTF16PtrToString(ptr), nil
}

func (a *wvWebMessageArgs) getMessageAsJSON() (string, error) {
	var ptr *uint16
	hr, _, _ := a.vtbl.getWebMessageAsJSON.Call(
		uintptr(unsafe.Pointer(a)),
		uintptr(unsafe.Pointer(&ptr)),
	)
	if int32(hr) < 0 {
		return "", syscall.Errno(hr)
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(ptr))
	return windows.UTF16PtrToString(ptr), nil
}

type wvNewWindowArgsVtbl struct {
	comUnknownVtbl
	getURI        edge.ComProc
	putNewWindow  edge.ComProc
	getNewWindow  edge.ComProc
	putHandled    edge.ComProc
	getHandled    edge.ComProc
	getUserInit   edge.ComProc
	getDeferral   edge.ComProc
	getWinFeature edge.ComProc
}

type wvNewWindowArgs struct {
	vtbl *wvNewWindowArgsVtbl
}

func (a *wvNewWindowArgs) getURI() (string, error) {
	var ptr *uint16
	hr, _, _ := a.vtbl.getURI.Call(
		uintptr(unsafe.Pointer(a)),
		uintptr(unsafe.Pointer(&ptr)),
	)
	if int32(hr) < 0 {
		return "", syscall.Errno(hr)
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(ptr))
	return windows.UTF16PtrToString(ptr), nil
}

func (a *wvNewWindowArgs) putHandled(handled bool) {
	var v uintptr
	if handled {
		v = 1
	}
	a.vtbl.putHandled.Call(uintptr(unsafe.Pointer(a)), v)
}

// --- COM Callback Handlers ---

type wvControllerCompletedVtbl struct {
	comUnknownVtbl
	invoke edge.ComProc
}

type wvControllerCompletedHandler struct {
	vtbl *wvControllerCompletedVtbl
	win  *nativeWindow
}

type wvMessageHandlerVtbl struct {
	comUnknownVtbl
	invoke edge.ComProc
}

type wvMessageHandler struct {
	vtbl *wvMessageHandlerVtbl
	win  *nativeWindow
}

type wvNewWindowHandlerVtbl struct {
	comUnknownVtbl
	invoke edge.ComProc
}

type wvNewWindowHandler struct {
	vtbl *wvNewWindowHandlerVtbl
	win  *nativeWindow
}

type wvEnvHandler struct {
	win *nativeWindow
}

func (h *wvEnvHandler) EnvironmentCompleted(errorCode webviewloader.HRESULT, createdEnvironment *webviewloader.ICoreWebView2Environment) webviewloader.HRESULT {
	if errorCode < 0 || createdEnvironment == nil {
		h.win.failInit(fmt.Errorf("webview2 environment creation failed: 0x%08x", uint32(errorCode)))
		return 0
	}
	env := (*wvEnvironment)(unsafe.Pointer(createdEnvironment))
	env.addRef()
	h.win.onEnvironmentReady(env)
	return 0
}

var (
	comCallbacksOnce          sync.Once
	wvControllerCompletedFn   wvControllerCompletedVtbl
	wvMessageHandlerFn        wvMessageHandlerVtbl
	wvNewWindowHandlerFn      wvNewWindowHandlerVtbl
	mainWndProcPtr            uintptr
)

func initComCallbacks() {
	comCallbacksOnce.Do(func() {
		queryNoInterface := edge.NewComProc(func(_ uintptr, _ uintptr, out *uintptr) uintptr {
			if out != nil {
				*out = 0
			}
			return eNoInterface
		})
		refOne := edge.NewComProc(func(_ uintptr) uintptr { return 1 })

		wvControllerCompletedFn = wvControllerCompletedVtbl{
			comUnknownVtbl: comUnknownVtbl{queryNoInterface, refOne, refOne},
			invoke: edge.NewComProc(func(this *wvControllerCompletedHandler, hr uintptr, ctrl *wvController) uintptr {
				if this != nil && this.win != nil {
					this.win.onControllerReady(hr, ctrl)
				}
				return 0
			}),
		}
		wvMessageHandlerFn = wvMessageHandlerVtbl{
			comUnknownVtbl: comUnknownVtbl{queryNoInterface, refOne, refOne},
			invoke: edge.NewComProc(func(this *wvMessageHandler, _ *wvWebView2, args *wvWebMessageArgs) uintptr {
				if this != nil && this.win != nil {
					this.win.onWebMessage(args)
				}
				return 0
			}),
		}
		wvNewWindowHandlerFn = wvNewWindowHandlerVtbl{
			comUnknownVtbl: comUnknownVtbl{queryNoInterface, refOne, refOne},
			invoke: edge.NewComProc(func(this *wvNewWindowHandler, _ *wvWebView2, args *wvNewWindowArgs) uintptr {
				if this != nil && this.win != nil {
					this.win.onNewWindowRequested(args)
				}
				return 0
			}),
		}
		mainWndProcPtr = syscall.NewCallback(mainWndProc)
	})
}

// --- Window Command Parsing & Validation ---

type windowCommand struct {
	Cmd  string `json:"cmd"`
	Edge string `json:"edge,omitempty"`
}

func parseWindowCommand(raw string) (windowCommand, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return windowCommand{}, false
	}
	var cmd windowCommand
	if err := json.Unmarshal([]byte(raw), &cmd); err != nil {
		return windowCommand{}, false
	}
	switch cmd.Cmd {
	case "drag", "minimize", "toggle_maximize", "close", "query_state":
		return cmd, true
	case "resize":
		if _, ok := resizeEdgeHitTest(cmd.Edge); !ok {
			return windowCommand{}, false
		}
		return cmd, true
	default:
		return windowCommand{}, false
	}
}

func resizeEdgeHitTest(edgeName string) (uintptr, bool) {
	switch edgeName {
	case "n":
		return htTop, true
	case "s":
		return htBottom, true
	case "e":
		return htRight, true
	case "w":
		return htLeft, true
	case "ne":
		return htTopRight, true
	case "nw":
		return htTopLeft, true
	case "se":
		return htBottomRight, true
	case "sw":
		return htBottomLeft, true
	default:
		return 0, false
	}
}

func isValidHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return (scheme == "http" || scheme == "https") && u.Host != ""
}

func isAllowedBridgeOrigin(sourceURL, appURL string) bool {
	src, err := url.Parse(strings.TrimSpace(sourceURL))
	if err != nil {
		return false
	}
	app, err := url.Parse(strings.TrimSpace(appURL))
	if err != nil {
		return false
	}
	ss := strings.ToLower(src.Scheme)
	if ss != "http" && ss != "https" {
		return false
	}
	return strings.EqualFold(src.Scheme, app.Scheme) && strings.EqualFold(src.Host, app.Host)
}

func scaleDPI(px int32, dpi uint32) int32 {
	if dpi == 0 {
		dpi = 96
	}
	return int32((int64(px)*int64(dpi) + 48) / 96)
}

// --- Native Window Lifecycle ---

type nativeWindow struct {
	hwnd       uintptr
	bgBrush    uintptr
	env        *wvEnvironment
	controller *wvController
	webview    *wvWebView2

	// Keep COM handlers strongly referenced for the entire window lifetime.
	envHandler        *wvEnvHandler
	controllerHandler *wvControllerCompletedHandler
	messageHandler    *wvMessageHandler
	newWindowHandler  *wvNewWindowHandler

	mu            sync.Mutex
	currentURL    string
	pendingURL    string
	destroying    bool
	initDone      bool
	lastMaximized bool
	hasSentState  bool

	readyCh chan error
	doneCh  chan struct{}
}

var (
	nativeWinMu  sync.Mutex
	activeWin    *nativeWindow
	nativeWinMap = map[uintptr]*nativeWindow{}
)

// ShowExistingWindow locates an existing Starline main window (even if hidden
// in the tray) and posts a wake-up message to restore and foreground it.
// Returns true if an existing window was found and signaled.
func ShowExistingWindow() bool {
	cls, err := windows.UTF16PtrFromString(mainWindowClassName)
	if err != nil {
		return false
	}
	hwnd, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(cls)), 0)
	if hwnd == 0 {
		return false
	}
	var pid uint32
	procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid != 0 {
		procAllowSetForegroundWindow.Call(uintptr(pid))
	}
	r, _, _ := procPostMessageW.Call(hwnd, wmAppShow, 0, 0)
	return r != 0
}

// OpenNativeWindow shows or creates the frameless Windows WebView2 window.
// If the WebView2 Runtime is unavailable or initialization fails, it seamlessly
// falls back to OpenBrowserAppWindow(targetURL) and returns nil.
func OpenNativeWindow(targetURL, dataDir string) error {
	targetURL = strings.TrimSpace(targetURL)
	if !isValidHTTPURL(targetURL) {
		return fmt.Errorf("refusing to open invalid URL %q", targetURL)
	}

	nativeWinMu.Lock()
	if w := activeWin; w != nil && w.hwnd != 0 {
		w.mu.Lock()
		changed := w.currentURL != targetURL
		if changed {
			w.pendingURL = targetURL
			w.currentURL = targetURL
		}
		w.mu.Unlock()
		hwnd := w.hwnd
		nativeWinMu.Unlock()
		if changed {
			procPostMessageW.Call(hwnd, wmAppNavigate, 0, 0)
		}
		procPostMessageW.Call(hwnd, wmAppShow, 0, 0)
		return nil
	}
	nativeWinMu.Unlock()

	ver, verErr := webviewloader.GetAvailableCoreWebView2BrowserVersionString("")
	if verErr != nil || strings.TrimSpace(ver) == "" {
		log.Printf("starline: WebView2 runtime unavailable (err=%v, ver=%q); falling back to browser app window", verErr, ver)
		return OpenBrowserAppWindow(targetURL)
	}

	userDataDir := resolveWebView2DataDir(dataDir)
	if err := os.MkdirAll(userDataDir, 0o755); err != nil {
		log.Printf("starline: failed to create WebView2 data dir %q: %v; falling back to browser app window", userDataDir, err)
		return OpenBrowserAppWindow(targetURL)
	}

	initComCallbacks()

	win := &nativeWindow{
		currentURL: targetURL,
		readyCh:    make(chan error, 1),
		doneCh:     make(chan struct{}),
	}
	win.envHandler = &wvEnvHandler{win: win}
	win.controllerHandler = &wvControllerCompletedHandler{vtbl: &wvControllerCompletedFn, win: win}
	win.messageHandler = &wvMessageHandler{vtbl: &wvMessageHandlerFn, win: win}
	win.newWindowHandler = &wvNewWindowHandler{vtbl: &wvNewWindowHandlerFn, win: win}

	nativeWinMu.Lock()
	if w := activeWin; w != nil && w.hwnd != 0 {
		hwnd := w.hwnd
		nativeWinMu.Unlock()
		procPostMessageW.Call(hwnd, wmAppShow, 0, 0)
		return nil
	}
	activeWin = win
	nativeWinMu.Unlock()

	go win.runLoop(userDataDir, targetURL)

	select {
	case err := <-win.readyCh:
		if err != nil {
			log.Printf("starline: WebView2 window init failed: %v; falling back to browser app window", err)
			clearActiveWin(win)
			<-win.doneCh
			return OpenBrowserAppWindow(targetURL)
		}
		return nil
	case <-time.After(15 * time.Second):
		log.Printf("starline: WebView2 window init timed out; falling back to browser app window")
		win.mu.Lock()
		win.destroying = true
		hwnd := win.hwnd
		win.mu.Unlock()
		if hwnd != 0 {
			procPostMessageW.Call(hwnd, wmAppDestroy, 0, 0)
		}
		clearActiveWin(win)
		return OpenBrowserAppWindow(targetURL)
	}
}

// CloseNativeWindow destroys the WebView2 controller and native HWND cleanly.
func CloseNativeWindow() {
	nativeWinMu.Lock()
	w := activeWin
	activeWin = nil
	nativeWinMu.Unlock()
	if w == nil {
		return
	}
	w.mu.Lock()
	w.destroying = true
	hwnd := w.hwnd
	w.mu.Unlock()
	if hwnd != 0 {
		procPostMessageW.Call(hwnd, wmAppDestroy, 0, 0)
	}
	select {
	case <-w.doneCh:
	case <-time.After(3 * time.Second):
	}
}

func clearActiveWin(w *nativeWindow) {
	nativeWinMu.Lock()
	if activeWin == w {
		activeWin = nil
	}
	nativeWinMu.Unlock()
}

func resolveWebView2DataDir(dataDir string) string {
	base := strings.TrimSpace(dataDir)
	if base == "" {
		if lad := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); lad != "" {
			base = filepath.Join(lad, "starline")
		} else {
			base = filepath.Join(os.TempDir(), "starline")
		}
	}
	return filepath.Join(base, "webview2")
}

func (w *nativeWindow) failInit(err error) {
	w.mu.Lock()
	if w.initDone {
		w.mu.Unlock()
		return
	}
	w.initDone = true
	w.destroying = true
	hwnd := w.hwnd
	w.mu.Unlock()

	select {
	case w.readyCh <- err:
	default:
	}
	if hwnd != 0 {
		procPostMessageW.Call(hwnd, wmAppDestroy, 0, 0)
	}
}

func (w *nativeWindow) runLoop(userDataDir, initialURL string) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(w.doneCh)

	coHR, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
	if int32(coHR) == sOK || int32(coHR) == sFalse {
		defer procCoUninitialize.Call()
	}

	hInst, _, _ := procGetModuleHandleW.Call(0)
	clsPtr, err := windows.UTF16PtrFromString(mainWindowClassName)
	if err != nil {
		w.failInit(err)
		return
	}
	titlePtr, err := windows.UTF16PtrFromString("Starline")
	if err != nil {
		w.failInit(err)
		return
	}

	hIcon, _, _ := procLoadIconW.Call(hInst, 1)
	if hIcon == 0 {
		hIcon, _, _ = procLoadIconW.Call(0, idiApplication)
	}
	hCursor, _, _ := procLoadCursorW.Call(0, idcArrow)
	hBrush, _, _ := procCreateSolidBrush.Call(bgColorRef)

	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   mainWndProcPtr,
		HInstance:     hInst,
		HIcon:         hIcon,
		HCursor:       hCursor,
		HbrBackground: hBrush,
		LpszClassName: clsPtr,
		HIconSm:       hIcon,
	}
	atom, _, regErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 && regErr != syscall.Errno(errorClassAlreadyExists) {
		if hBrush != 0 {
			procDeleteObject.Call(hBrush)
		}
		w.failInit(fmt.Errorf("RegisterClassExW failed: %w", regErr))
		return
	}

	hwnd, _, createErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(clsPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		wsOverlappedWindow|wsClipChildren,
		0, 0,
		windowDefaultWidth, windowDefaultHeight,
		0, 0,
		hInst,
		0,
	)
	if hwnd == 0 {
		if hBrush != 0 {
			procDeleteObject.Call(hBrush)
		}
		w.failInit(fmt.Errorf("CreateWindowExW failed: %w", createErr))
		return
	}

	w.bgBrush = hBrush
	w.mu.Lock()
	w.hwnd = hwnd
	aborted := w.destroying
	w.mu.Unlock()

	nativeWinMu.Lock()
	nativeWinMap[hwnd] = w
	nativeWinMu.Unlock()

	if aborted {
		procDestroyWindow.Call(hwnd)
		w.failInit(fmt.Errorf("window creation aborted"))
		return
	}

	applyDWMFrame(hwnd)
	centerAndSizeWindow(hwnd)

	w.mu.Lock()
	w.currentURL = initialURL
	w.mu.Unlock()

	envErr := webviewloader.CreateCoreWebView2EnvironmentWithOptions(
		w.envHandler,
		webviewloader.WithUserDataFolder(userDataDir),
	)
	if envErr != nil {
		w.failInit(fmt.Errorf("CreateCoreWebView2EnvironmentWithOptions failed: %w", envErr))
	}

	var msg winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}

	// Ensure COM objects are released even if WM_APP_DESTROY was bypassed.
	w.cleanupWebView()
}

func (w *nativeWindow) onEnvironmentReady(env *wvEnvironment) {
	w.mu.Lock()
	if w.destroying || w.hwnd == 0 {
		w.mu.Unlock()
		env.release()
		return
	}
	w.env = env
	hwnd := w.hwnd
	w.mu.Unlock()

	if err := env.createController(hwnd, w.controllerHandler); err != nil {
		w.failInit(fmt.Errorf("CreateCoreWebView2Controller failed: %w", err))
	}
}

func (w *nativeWindow) onControllerReady(hr uintptr, ctrl *wvController) {
	if int32(hr) < 0 || ctrl == nil {
		w.failInit(fmt.Errorf("controller creation failed: 0x%08x", uint32(hr)))
		return
	}
	w.mu.Lock()
	if w.destroying || w.hwnd == 0 {
		w.mu.Unlock()
		ctrl.close()
		return
	}
	w.controller = ctrl
	w.controller.vtbl.addRef.Call(uintptr(unsafe.Pointer(ctrl)))
	hwnd := w.hwnd
	initialURL := w.currentURL
	w.mu.Unlock()

	edgeCtrl := ctrl.asEdge()
	if ctrl2 := edgeCtrl.GetICoreWebView2Controller2(); ctrl2 != nil {
		_ = ctrl2.PutDefaultBackgroundColor(edge.COREWEBVIEW2_COLOR{
			A: 255,
			R: bgRed,
			G: bgGreen,
			B: bgBlue,
		})
		(*comUnknown)(unsafe.Pointer(ctrl2)).release()
	}
	if ctrl3 := edgeCtrl.GetICoreWebView2Controller3(); ctrl3 != nil {
		_ = ctrl3.PutBoundsMode(edge.COREWEBVIEW2_BOUNDS_MODE_USE_RAW_PIXELS)
		_ = ctrl3.PutShouldDetectMonitorScaleChanges(false)
		(*comUnknown)(unsafe.Pointer(ctrl3)).release()
	}

	edgeWV, err := edgeCtrl.GetCoreWebView2()
	if err != nil || edgeWV == nil {
		w.failInit(fmt.Errorf("GetCoreWebView2 failed: %v", err))
		return
	}
	wv := (*wvWebView2)(unsafe.Pointer(edgeWV))
	w.mu.Lock()
	w.webview = wv
	w.mu.Unlock()

	if settings, sErr := edgeWV.GetSettings(); sErr == nil && settings != nil {
		_ = settings.PutIsStatusBarEnabled(false)
		_ = settings.PutAreHostObjectsAllowed(false)
		_ = settings.PutAreDevToolsEnabled(true)
		_ = settings.PutIsWebMessageEnabled(true)
		_ = settings.PutAreDefaultContextMenusEnabled(false)
		settings.Release()
	}

	var token wvEventToken
	_ = wv.addWebMessageReceived(w.messageHandler, &token)
	_ = wv.addNewWindowRequested(w.newWindowHandler, &token)
	_ = edgeWV.AddScriptToExecuteOnDocumentCreated(nativeInitScript, nil)

	w.syncBounds()
	_ = ctrl.putIsVisible(true)
	_ = edgeWV.Navigate(initialURL)

	w.mu.Lock()
	alreadyInit := w.initDone
	w.initDone = true
	aborted := w.destroying
	w.mu.Unlock()

	if !aborted {
		procShowWindow.Call(hwnd, swShow)
		procSetForegroundWindow.Call(hwnd)
		w.pushWindowState(false)
	}

	if !alreadyInit {
		select {
		case w.readyCh <- nil:
		default:
		}
	}
}

func (w *nativeWindow) onWebMessage(args *wvWebMessageArgs) {
	if args == nil {
		return
	}
	src, err := args.getSource()
	if err != nil {
		return
	}
	w.mu.Lock()
	allowedURL := w.currentURL
	hwnd := w.hwnd
	w.mu.Unlock()

	if !isAllowedBridgeOrigin(src, allowedURL) || hwnd == 0 {
		return
	}

	raw, err := args.tryGetMessageAsString()
	if err != nil || strings.TrimSpace(raw) == "" {
		raw, err = args.getMessageAsJSON()
		if err != nil {
			return
		}
	}

	cmd, ok := parseWindowCommand(raw)
	if !ok {
		return
	}

	switch cmd.Cmd {
	case "drag":
		// Dispatch outside the COM callback to avoid nesting a modal drag loop.
		procPostMessageW.Call(hwnd, wmAppNCAction, htCaption, 0)
	case "resize":
		if ht, valid := resizeEdgeHitTest(cmd.Edge); valid {
			procPostMessageW.Call(hwnd, wmAppNCAction, ht, 0)
		}
	case "minimize":
		procShowWindow.Call(hwnd, swMinimize)
	case "toggle_maximize":
		if isWindowZoomed(hwnd) {
			procShowWindow.Call(hwnd, swRestore)
		} else {
			procShowWindow.Call(hwnd, swMaximize)
		}
		w.pushWindowState(true)
	case "close":
		procShowWindow.Call(hwnd, swHide)
	case "query_state":
		w.pushWindowState(true)
	}
}

func (w *nativeWindow) onNewWindowRequested(args *wvNewWindowArgs) {
	if args == nil {
		return
	}
	uri, err := args.getURI()
	args.putHandled(true)
	if err != nil || !isValidHTTPURL(uri) {
		return
	}
	go func() {
		if openErr := shellOpen(uri); openErr != nil {
			log.Printf("starline: failed to open external URL in default browser: %v", openErr)
		}
	}()
}

func (w *nativeWindow) syncBounds() {
	w.mu.Lock()
	hwnd := w.hwnd
	ctrl := w.controller
	w.mu.Unlock()
	if hwnd == 0 || ctrl == nil {
		return
	}
	var rc winRect
	r, _, _ := procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	if r == 0 {
		return
	}
	_ = ctrl.putBounds(rc)
}

func (w *nativeWindow) pushWindowState(force bool) {
	w.mu.Lock()
	hwnd := w.hwnd
	wv := w.webview
	if hwnd == 0 || wv == nil || w.destroying {
		w.mu.Unlock()
		return
	}
	maximized := isWindowZoomed(hwnd)
	if !force && w.hasSentState && w.lastMaximized == maximized {
		w.mu.Unlock()
		return
	}
	w.hasSentState = true
	w.lastMaximized = maximized
	w.mu.Unlock()

	script := fmt.Sprintf("window.dispatchEvent(new CustomEvent('starline:window-state',{detail:{maximized:%t}}));", maximized)
	_ = wv.asEdge().ExecuteScript(script, nil)
}

func (w *nativeWindow) cleanupWebView() {
	w.mu.Lock()
	ctrl := w.controller
	wv := w.webview
	env := w.env
	w.controller = nil
	w.webview = nil
	w.env = nil
	w.mu.Unlock()

	if wv != nil {
		wv.release()
	}
	if ctrl != nil {
		ctrl.close()
		ctrl.release()
	}
	if env != nil {
		env.release()
	}
}

// osLParamPointer converts a Win32 lParam that is documented to hold a pointer
// to OS-allocated (non-Go) memory into an unsafe.Pointer.
func osLParamPointer(lParam uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&lParam))
}

func mainWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	nativeWinMu.Lock()
	w := nativeWinMap[hwnd]
	nativeWinMu.Unlock()

	switch uint32(msg) {
	case wmNCCalcSize:
		if wParam != 0 {
			if isWindowZoomed(hwnd) && lParam != 0 {
				params := (*ncCalcSizeParams)(osLParamPointer(lParam))
				if rc, ok := monitorWorkArea(hwnd, monitorDefaultToNearest); ok {
					params.Rgrc[0] = rc
				}
			}
			return 0
		}

	case wmGetMinMaxInfo:
		if lParam != 0 {
			mmi := (*minMaxInfo)(osLParamPointer(lParam))
			dpi := windowDPI(hwnd)
			mmi.PtMinTrackSize.X = scaleDPI(windowMinWidth, dpi)
			mmi.PtMinTrackSize.Y = scaleDPI(windowMinHeight, dpi)
			return 0
		}

	case wmDPIChanged:
		if lParam != 0 {
			suggested := (*winRect)(osLParamPointer(lParam))
			procSetWindowPos.Call(
				hwnd, 0,
				uintptr(suggested.Left),
				uintptr(suggested.Top),
				uintptr(suggested.Right-suggested.Left),
				uintptr(suggested.Bottom-suggested.Top),
				swpNoZOrder|swpNoActivate,
			)
			if w != nil {
				w.syncBounds()
			}
			return 0
		}

	case wmSize:
		if w != nil && wParam != sizeMinimized {
			w.syncBounds()
			w.pushWindowState(false)
		}
		return 0

	case wmMove:
		if w != nil {
			w.mu.Lock()
			ctrl := w.controller
			w.mu.Unlock()
			if ctrl != nil {
				ctrl.notifyParentWindowPositionChanged()
			}
		}
		return 0

	case wmClose:
		procShowWindow.Call(hwnd, swHide)
		return 0

	case wmAppShow:
		if isWindowIconic(hwnd) {
			procShowWindow.Call(hwnd, swRestore)
		} else {
			procShowWindow.Call(hwnd, swShow)
		}
		procSetForegroundWindow.Call(hwnd)
		if w != nil {
			w.syncBounds()
			w.pushWindowState(true)
		}
		return 0

	case wmAppNavigate:
		if w != nil {
			w.mu.Lock()
			nextURL := w.pendingURL
			w.pendingURL = ""
			wv := w.webview
			w.mu.Unlock()
			if nextURL != "" && wv != nil {
				_ = wv.asEdge().Navigate(nextURL)
			}
		}
		return 0

	case wmAppNCAction:
		procReleaseCapture.Call()
		procSendMessageW.Call(hwnd, wmNCLButtonDown, wParam, 0)
		return 0

	case wmAppDestroy:
		if w != nil {
			w.mu.Lock()
			w.destroying = true
			w.mu.Unlock()
			w.cleanupWebView()
		}
		procDestroyWindow.Call(hwnd)
		return 0

	case wmDestroy:
		nativeWinMu.Lock()
		delete(nativeWinMap, hwnd)
		if activeWin == w {
			activeWin = nil
		}
		nativeWinMu.Unlock()
		if w != nil && w.bgBrush != 0 {
			procDeleteObject.Call(w.bgBrush)
			w.bgBrush = 0
		}
		procPostQuitMessage.Call(0)
		return 0
	}

	r, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return r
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
