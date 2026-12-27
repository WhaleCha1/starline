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

// --- Native Window Lifecycle ---

type wvLifecycleState uint8

const (
	wvStateIdle wvLifecycleState = iota
	wvStateCreating
	wvStateReady
	wvStateSuspended
)

type nativeWindow struct {
	hwnd       uintptr
	bgBrush    uintptr
	env        *wvEnvironment
	controller *wvController
	webview    *wvWebView2

	// Keep COM handlers strongly referenced while registered or in flight.
	envHandler           *wvEnvHandler
	controllerHandler    *wvControllerCompletedHandler
	inFlightEnvHandlers  map[*wvEnvHandler]struct{}
	inFlightCtrlHandlers map[*wvControllerCompletedHandler]struct{}
	messageHandler       *wvMessageHandler
	newWindowHandler     *wvNewWindowHandler
	processFailedHandler *wvProcessFailedHandler

	mu                sync.Mutex
	userDataDir       string
	statePath         string
	restoreMaximized  bool
	baseURL           string
	currentURL        string
	pendingURL        string
	wvState           wvLifecycleState
	wvGen             uintptr
	wvHidden          bool
	wvMinimized       bool
	recreateScheduled bool
	lastDestroy       time.Time
	lastTrimAt        time.Time
	crashHistory      []time.Time
	destroying        bool
	initDone          bool
	lastMaximized     bool
	hasSentState      bool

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
		changed := w.baseURL != targetURL
		if changed {
			w.baseURL = targetURL
			w.currentURL = targetURL
			w.pendingURL = targetURL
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

	ensureWebView2BrowserArgsEnv()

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
		userDataDir:          userDataDir,
		statePath:            windowStatePath(dataDir),
		baseURL:              targetURL,
		currentURL:           targetURL,
		inFlightEnvHandlers:  map[*wvEnvHandler]struct{}{},
		inFlightCtrlHandlers: map[*wvControllerCompletedHandler]struct{}{},
		readyCh:              make(chan error, 1),
		doneCh:               make(chan struct{}),
	}
	win.messageHandler = &wvMessageHandler{vtbl: &wvMessageHandlerFn, win: win}
	win.newWindowHandler = &wvNewWindowHandler{vtbl: &wvNewWindowHandlerFn, win: win}
	win.processFailedHandler = &wvProcessFailedHandler{vtbl: &wvProcessFailedFn, win: win}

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

func ensureWebView2BrowserArgsEnv() {
	existing := os.Getenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS")
	if strings.TrimSpace(existing) == "" {
		_ = os.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", ResolveWebView2BrowserArgs(existing))
	}
}

func resolveWebView2DataDir(dataDir string) string {
	return filepath.Join(resolveAppDataDir(dataDir), "webview2")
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
	if restored, maximized := restoreWindowState(hwnd, w.statePath); restored {
		w.mu.Lock()
		w.restoreMaximized = maximized
		w.mu.Unlock()
	} else {
		centerAndSizeWindow(hwnd)
	}

	w.mu.Lock()
	w.userDataDir = userDataDir
	w.baseURL = initialURL
	w.currentURL = initialURL
	w.mu.Unlock()

	w.startWebViewCreation()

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

func (w *nativeWindow) startWebViewCreation() {
	w.mu.Lock()
	if w.destroying || w.hwnd == 0 || w.wvHidden || w.wvState == wvStateCreating || w.wvState == wvStateReady {
		w.mu.Unlock()
		return
	}
	w.wvGen++
	gen := w.wvGen
	w.wvState = wvStateCreating
	w.recreateScheduled = false
	userDataDir := w.userDataDir
	alreadyInit := w.initDone
	envHandler := &wvEnvHandler{win: w, gen: gen}
	w.envHandler = envHandler
	if w.inFlightEnvHandlers == nil {
		w.inFlightEnvHandlers = map[*wvEnvHandler]struct{}{}
	}
	w.inFlightEnvHandlers[envHandler] = struct{}{}
	w.mu.Unlock()

	ensureWebView2BrowserArgsEnv()

	envErr := webviewloader.CreateCoreWebView2EnvironmentWithOptions(
		envHandler,
		webviewloader.WithUserDataFolder(userDataDir),
	)
	if envErr != nil {
		w.mu.Lock()
		delete(w.inFlightEnvHandlers, envHandler)
		w.mu.Unlock()
		w.handleCreateFailure(fmt.Errorf("CreateCoreWebView2EnvironmentWithOptions failed: %w", envErr), alreadyInit)
	}
}

func (w *nativeWindow) onEnvironmentFailed(gen uintptr, err error) {
	w.mu.Lock()
	if w.destroying || w.wvHidden || gen != w.wvGen || w.wvState != wvStateCreating {
		w.mu.Unlock()
		return
	}
	alreadyInit := w.initDone
	w.mu.Unlock()
	w.handleCreateFailure(err, alreadyInit)
}

func (w *nativeWindow) onEnvironmentReady(gen uintptr, env *wvEnvironment) {
	w.mu.Lock()
	if w.destroying || w.hwnd == 0 || w.wvHidden || gen != w.wvGen || w.wvState != wvStateCreating {
		w.mu.Unlock()
		env.release()
		return
	}
	w.env = env
	hwnd := w.hwnd
	alreadyInit := w.initDone
	ctrlHandler := &wvControllerCompletedHandler{vtbl: &wvControllerCompletedFn, win: w, gen: gen}
	w.controllerHandler = ctrlHandler
	if w.inFlightCtrlHandlers == nil {
		w.inFlightCtrlHandlers = map[*wvControllerCompletedHandler]struct{}{}
	}
	w.inFlightCtrlHandlers[ctrlHandler] = struct{}{}
	w.mu.Unlock()

	if err := env.createController(hwnd, ctrlHandler); err != nil {
		w.mu.Lock()
		delete(w.inFlightCtrlHandlers, ctrlHandler)
		w.mu.Unlock()
		w.handleCreateFailure(fmt.Errorf("CreateCoreWebView2Controller failed: %w", err), alreadyInit)
	}
}

func (w *nativeWindow) onControllerReady(gen uintptr, hr uintptr, ctrl *wvController) {
	w.mu.Lock()
	stale := w.destroying || w.hwnd == 0 || w.wvHidden || gen != w.wvGen || w.wvState != wvStateCreating
	alreadyInit := w.initDone
	w.mu.Unlock()

	if int32(hr) < 0 || ctrl == nil {
		if !stale {
			w.handleCreateFailure(fmt.Errorf("controller creation failed: 0x%08x", uint32(hr)), alreadyInit)
		}
		return
	}
	if stale {
		ctrl.close()
		return
	}

	ctrl.vtbl.addRef.Call(uintptr(unsafe.Pointer(ctrl)))
	w.mu.Lock()
	if w.destroying || w.hwnd == 0 || w.wvHidden || gen != w.wvGen || w.wvState != wvStateCreating {
		w.mu.Unlock()
		ctrl.close()
		ctrl.release()
		return
	}
	w.controller = ctrl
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
		// Keep WebView2's automatic per-monitor scale. The v1.0.23 binding
		// passes a pointer instead of a double to PutRasterizationScale.
		_ = ctrl3.PutBoundsMode(edge.COREWEBVIEW2_BOUNDS_MODE_USE_RAW_PIXELS)
		(*comUnknown)(unsafe.Pointer(ctrl3)).release()
	}

	edgeWV, err := edgeCtrl.GetCoreWebView2()
	if err != nil || edgeWV == nil {
		w.handleCreateFailure(fmt.Errorf("GetCoreWebView2 failed: %v", err), alreadyInit)
		return
	}
	wv := (*wvWebView2)(unsafe.Pointer(edgeWV))
	w.mu.Lock()
	if w.destroying || w.hwnd == 0 || w.wvHidden || gen != w.wvGen || w.wvState != wvStateCreating {
		w.mu.Unlock()
		wv.release()
		return
	}
	w.webview = wv
	w.mu.Unlock()

	if settings, sErr := edgeWV.GetSettings(); sErr == nil && settings != nil {
		_ = settings.PutIsStatusBarEnabled(false)
		_ = settings.PutAreHostObjectsAllowed(false)
		_ = settings.PutAreDevToolsEnabled(os.Getenv("STARLINE_DEVTOOLS") == "1")
		_ = settings.PutIsWebMessageEnabled(true)
		_ = settings.PutAreDefaultContextMenusEnabled(false)
		settings.Release()
	}

	var token wvEventToken
	_ = wv.addWebMessageReceived(w.messageHandler, &token)
	_ = wv.addNewWindowRequested(w.newWindowHandler, &token)
	if err := wv.addProcessFailed(w.processFailedHandler, &token); err != nil {
		log.Printf("starline: failed to register WebView2 ProcessFailed handler: %v", err)
	}
	_ = edgeWV.AddScriptToExecuteOnDocumentCreated(nativeInitScript, nil)

	w.syncBounds()
	_ = ctrl.putIsVisible(true)
	_ = edgeWV.Navigate(initialURL)

	w.mu.Lock()
	if gen != w.wvGen || w.wvState != wvStateCreating {
		w.mu.Unlock()
		return
	}
	w.wvState = wvStateReady
	w.wvMinimized = false
	alreadyInit = w.initDone
	w.initDone = true
	aborted := w.destroying || w.wvHidden
	showCmd := uintptr(swShow)
	if !aborted && w.restoreMaximized {
		showCmd = swMaximize
		w.restoreMaximized = false
	}
	w.mu.Unlock()

	if !aborted {
		procShowWindow.Call(hwnd, showCmd)
		if !alreadyInit {
			procSetForegroundWindow.Call(hwnd)
		}
		notifyWindowVisibility(true)
		w.pushWindowState(true)
	}

	if !alreadyInit {
		select {
		case w.readyCh <- nil:
		default:
		}
	}
}

func (w *nativeWindow) handleCreateFailure(err error, alreadyInit bool) {
	if !alreadyInit {
		w.failInit(err)
		return
	}
	log.Printf("starline: WebView2 recreate failed (will retry on next open): %v", err)
	w.mu.Lock()
	ctrl := w.controller
	wv := w.webview
	env := w.env
	w.controller = nil
	w.webview = nil
	w.env = nil
	w.envHandler = nil
	w.controllerHandler = nil
	w.recreateScheduled = false
	if !w.destroying {
		w.wvState = wvStateSuspended
		w.lastDestroy = time.Now()
	}
	w.mu.Unlock()
	releaseWebViewCOM(wv, ctrl, env)
	if wv != nil || ctrl != nil || env != nil {
		w.mu.Lock()
		w.lastDestroy = time.Now()
		w.mu.Unlock()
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
	allowedURL := w.baseURL
	if allowedURL == "" {
		allowedURL = w.currentURL
	}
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
		// Route through WM_CLOSE outside the COM callback so WebView2 teardown is safe.
		procPostMessageW.Call(hwnd, wmClose, 0, 0)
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

func (w *nativeWindow) onProcessFailed(args *wvProcessFailedArgs) {
	kind := processFailedUnknownProcessExited
	if args != nil {
		if k, err := args.getProcessFailedKind(); err == nil {
			kind = k
		} else {
			log.Printf("starline: WebView2 ProcessFailed kind query failed: %v", err)
		}
	}
	log.Printf("starline: WebView2 process failed (kind=%d %s)", kind, ProcessFailedKindName(kind))

	w.mu.Lock()
	if w.destroying || w.wvHidden || w.hwnd == 0 {
		w.mu.Unlock()
		return
	}
	hwnd := w.hwnd
	gen := w.wvGen
	w.mu.Unlock()

	// Defer teardown and rebuild outside the COM callback to avoid re-entrancy.
	procPostMessageW.Call(hwnd, wmAppProcessFailed, uintptr(kind), gen)
}

func (w *nativeWindow) handleProcessFailed(kind uint32, gen uintptr) {
	if DecideProcessFailedRecovery(kind) != ProcessFailedRebuild {
		return
	}
	now := time.Now()
	w.mu.Lock()
	if w.destroying || w.hwnd == 0 || w.wvHidden || gen != w.wvGen || w.wvState == wvStateSuspended || w.wvState == wvStateCreating {
		w.mu.Unlock()
		return
	}
	allow, updated, delay := RecordProcessFailedAttempt(w.crashHistory, now)
	w.crashHistory = updated
	w.wvGen++
	nextGen := w.wvGen
	w.wvState = wvStateSuspended
	ctrl := w.controller
	wv := w.webview
	env := w.env
	w.controller = nil
	w.webview = nil
	w.env = nil
	w.envHandler = nil
	w.controllerHandler = nil
	w.hasSentState = false
	w.recreateScheduled = allow
	w.lastDestroy = now
	hwnd := w.hwnd
	baseURL := w.baseURL
	w.mu.Unlock()

	if wv != nil {
		if src, err := wv.asEdge().GetSource(); err == nil && isAllowedBridgeOrigin(src, baseURL) {
			w.mu.Lock()
			if w.baseURL == baseURL {
				w.currentURL = src
			}
			w.mu.Unlock()
		}
	}

	releaseWebViewCOM(wv, ctrl, env)
	if wv != nil || ctrl != nil || env != nil {
		w.mu.Lock()
		w.lastDestroy = time.Now()
		w.mu.Unlock()
	}

	if !allow {
		log.Printf("starline: WebView2 auto-recovery limit reached (%d failures in %s); waiting for manual reopen", WebView2ProcessFailedMaxRetries, WebView2ProcessFailedWindow)
		return
	}

	log.Printf("starline: scheduling WebView2 rebuild in %s (attempt %d/%d)", delay, len(updated), WebView2ProcessFailedMaxRetries)
	w.scheduleRecreate(hwnd, nextGen, delay)
}

func (w *nativeWindow) saveWindowState() {
	w.mu.Lock()
	hwnd := w.hwnd
	statePath := w.statePath
	w.mu.Unlock()
	persistWindowState(hwnd, statePath)
}

// Minimizing keeps the document and its drafts alive. WebView2 needs an
// explicit visibility change to pause page polling and event streams.
func (w *nativeWindow) setMinimized(minimized bool) {
	w.mu.Lock()
	if w.wvState != wvStateReady || w.destroying || w.wvHidden || w.wvMinimized == minimized {
		w.mu.Unlock()
		return
	}
	w.wvMinimized = minimized
	ctrl := w.controller
	w.mu.Unlock()

	if ctrl != nil {
		if err := ctrl.putIsVisible(!minimized); err != nil {
			log.Printf("starline: set WebView2 visibility: %v", err)
		}
	}
	notifyWindowVisibility(!minimized)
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

func (w *nativeWindow) trimProcessWorkingSet() {
	now := time.Now()
	w.mu.Lock()
	if !ShouldTrimWorkingSet(w.lastTrimAt, now) {
		w.mu.Unlock()
		return
	}
	w.lastTrimAt = now
	w.mu.Unlock()

	if procSetProcessWorkingSet.Find() != nil {
		return
	}
	hProc, _, _ := procGetCurrentProcess.Call()
	if hProc == 0 {
		return
	}
	const trimSize = ^uintptr(0)
	procSetProcessWorkingSet.Call(hProc, trimSize, trimSize)
}

func (w *nativeWindow) suspendWebView() {
	w.mu.Lock()
	if w.destroying {
		w.mu.Unlock()
		return
	}
	w.wvHidden = true
	w.recreateScheduled = false
	alreadySuspended := w.wvState == wvStateSuspended && w.controller == nil && w.webview == nil && w.env == nil
	if alreadySuspended {
		w.mu.Unlock()
		return
	}
	w.wvGen++
	w.wvState = wvStateSuspended
	ctrl := w.controller
	wv := w.webview
	env := w.env
	w.controller = nil
	w.webview = nil
	w.env = nil
	w.envHandler = nil
	w.controllerHandler = nil
	w.hasSentState = false
	baseURL := w.baseURL
	needInitialReady := !w.initDone
	if needInitialReady {
		w.initDone = true
	}
	w.lastDestroy = time.Now()
	w.mu.Unlock()

	if wv != nil {
		if src, err := wv.asEdge().GetSource(); err == nil && isAllowedBridgeOrigin(src, baseURL) {
			w.mu.Lock()
			if w.baseURL == baseURL {
				w.currentURL = src
			}
			w.mu.Unlock()
		}
	}

	releaseWebViewCOM(wv, ctrl, env)
	if wv != nil || ctrl != nil || env != nil {
		w.mu.Lock()
		w.lastDestroy = time.Now()
		w.mu.Unlock()
	}

	w.trimProcessWorkingSet()
	notifyWindowVisibility(false)

	if needInitialReady {
		select {
		case w.readyCh <- nil:
		default:
		}
	}
}

func (w *nativeWindow) ensureWebViewActive() {
	w.mu.Lock()
	if w.destroying || w.hwnd == 0 {
		w.mu.Unlock()
		return
	}
	w.wvHidden = false
	if w.wvState == wvStateReady && w.controller != nil {
		w.mu.Unlock()
		w.syncBounds()
		w.pushWindowState(true)
		return
	}
	if w.wvState == wvStateCreating {
		w.mu.Unlock()
		w.syncBounds()
		return
	}
	if w.recreateScheduled {
		w.mu.Unlock()
		return
	}
	remaining := RemainingRebuildCooldown(w.lastDestroy, time.Now())
	if remaining <= 0 {
		w.mu.Unlock()
		w.startWebViewCreation()
		return
	}
	w.recreateScheduled = true
	gen := w.wvGen
	hwnd := w.hwnd
	w.mu.Unlock()

	w.scheduleRecreate(hwnd, gen, remaining)
}

func (w *nativeWindow) scheduleRecreate(hwnd, gen uintptr, delay time.Duration) {
	go func() {
		time.Sleep(delay)
		procPostMessageW.Call(hwnd, wmAppRecreate, gen, 0)
	}()
}

func (w *nativeWindow) handleRecreateMessage(gen uintptr) {
	w.mu.Lock()
	if w.destroying || w.hwnd == 0 || w.wvHidden || w.wvState != wvStateSuspended || gen != w.wvGen {
		if gen == w.wvGen {
			w.recreateScheduled = false
		}
		w.mu.Unlock()
		return
	}
	remaining := RemainingRebuildCooldown(w.lastDestroy, time.Now())
	if remaining > 0 {
		hwnd := w.hwnd
		w.recreateScheduled = true
		w.mu.Unlock()
		w.scheduleRecreate(hwnd, gen, remaining)
		return
	}
	w.recreateScheduled = false
	w.mu.Unlock()

	w.startWebViewCreation()
}

func (w *nativeWindow) cleanupWebView() {
	w.mu.Lock()
	w.wvGen++
	w.recreateScheduled = false
	w.wvState = wvStateIdle
	ctrl := w.controller
	wv := w.webview
	env := w.env
	w.controller = nil
	w.webview = nil
	w.env = nil
	w.envHandler = nil
	w.controllerHandler = nil
	w.mu.Unlock()

	releaseWebViewCOM(wv, ctrl, env)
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
		if w != nil {
			w.setMinimized(wParam == sizeMinimized)
			if wParam == sizeMinimized {
				return 0
			}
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
		if w != nil {
			w.saveWindowState()
		}
		procShowWindow.Call(hwnd, swHide)
		if w != nil {
			w.suspendWebView()
		}
		return 0

	case 0x007E: // WM_DISPLAYCHANGE
		clampWindowToNearestMonitor(hwnd)
		if w != nil {
			w.syncBounds()
		}
		return 0

	case wmAppShow:
		clampWindowToNearestMonitor(hwnd)
		if isWindowIconic(hwnd) {
			procShowWindow.Call(hwnd, swRestore)
		} else {
			procShowWindow.Call(hwnd, swShow)
		}
		procSetForegroundWindow.Call(hwnd)
		notifyWindowVisibility(true)
		if w != nil {
			w.ensureWebViewActive()
		}
		return 0

	case wmAppRecreate:
		if w != nil {
			w.handleRecreateMessage(wParam)
		}
		return 0

	case wmAppProcessFailed:
		if w != nil {
			w.handleProcessFailed(uint32(wParam), lParam)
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
			hidden := w.wvHidden
			w.destroying = true
			w.mu.Unlock()
			// Hidden windows already persisted their pre-hide placement in WM_CLOSE.
			if !hidden {
				w.saveWindowState()
			}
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
		notifyWindowVisibility(false)
		procPostQuitMessage.Call(0)
		return 0
	}

	r, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return r
}
