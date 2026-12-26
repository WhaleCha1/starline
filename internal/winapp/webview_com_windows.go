//go:build windows

package winapp

import (
	"fmt"
	"sync"
	"syscall"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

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

func (w *wvWebView2) addProcessFailed(h *wvProcessFailedHandler, token *wvEventToken) error {
	hr, _, _ := w.vtbl.addProcessFailed.Call(
		uintptr(unsafe.Pointer(w)),
		uintptr(unsafe.Pointer(h)),
		uintptr(unsafe.Pointer(token)),
	)
	if int32(hr) < 0 {
		return syscall.Errno(hr)
	}
	return nil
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

type wvProcessFailedArgsVtbl struct {
	comUnknownVtbl
	getProcessFailedKind edge.ComProc
}

type wvProcessFailedArgs struct {
	vtbl *wvProcessFailedArgsVtbl
}

func (a *wvProcessFailedArgs) getProcessFailedKind() (uint32, error) {
	kind := ^uint32(0)
	hr, _, _ := a.vtbl.getProcessFailedKind.Call(
		uintptr(unsafe.Pointer(a)),
		uintptr(unsafe.Pointer(&kind)),
	)
	if int32(hr) < 0 {
		return 0, syscall.Errno(hr)
	}
	if kind == ^uint32(0) {
		return 0, fmt.Errorf("unknown process failed kind")
	}
	return kind, nil
}

// --- COM Callback Handlers ---

type wvControllerCompletedVtbl struct {
	comUnknownVtbl
	invoke edge.ComProc
}

type wvControllerCompletedHandler struct {
	vtbl *wvControllerCompletedVtbl
	win  *nativeWindow
	gen  uintptr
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

type wvProcessFailedHandlerVtbl struct {
	comUnknownVtbl
	invoke edge.ComProc
}

type wvProcessFailedHandler struct {
	vtbl *wvProcessFailedHandlerVtbl
	win  *nativeWindow
}

type wvEnvHandler struct {
	win *nativeWindow
	gen uintptr
}

func (h *wvEnvHandler) EnvironmentCompleted(errorCode webviewloader.HRESULT, createdEnvironment *webviewloader.ICoreWebView2Environment) webviewloader.HRESULT {
	h.win.mu.Lock()
	delete(h.win.inFlightEnvHandlers, h)
	h.win.mu.Unlock()
	if errorCode < 0 || createdEnvironment == nil {
		h.win.onEnvironmentFailed(h.gen, fmt.Errorf("webview2 environment creation failed: 0x%08x", uint32(errorCode)))
		return 0
	}
	env := (*wvEnvironment)(unsafe.Pointer(createdEnvironment))
	env.addRef()
	h.win.onEnvironmentReady(h.gen, env)
	return 0
}

var (
	comCallbacksOnce        sync.Once
	wvControllerCompletedFn wvControllerCompletedVtbl
	wvMessageHandlerFn      wvMessageHandlerVtbl
	wvNewWindowHandlerFn    wvNewWindowHandlerVtbl
	wvProcessFailedFn       wvProcessFailedHandlerVtbl
	mainWndProcPtr          uintptr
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
					this.win.mu.Lock()
					delete(this.win.inFlightCtrlHandlers, this)
					this.win.mu.Unlock()
					this.win.onControllerReady(this.gen, hr, ctrl)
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
		wvProcessFailedFn = wvProcessFailedHandlerVtbl{
			comUnknownVtbl: comUnknownVtbl{queryNoInterface, refOne, refOne},
			invoke: edge.NewComProc(func(this *wvProcessFailedHandler, _ *wvWebView2, args *wvProcessFailedArgs) uintptr {
				if this != nil && this.win != nil {
					this.win.onProcessFailed(args)
				}
				return 0
			}),
		}
		mainWndProcPtr = syscall.NewCallback(mainWndProc)
	})
}

func syncWebViewRasterizationScale(hwnd uintptr, ctrl *wvController) {
	if hwnd == 0 || ctrl == nil {
		return
	}
	if ctrl3 := ctrl.asEdge().GetICoreWebView2Controller3(); ctrl3 != nil {
		_ = ctrl3.PutRasterizationScale(rasterizationScaleForDPI(windowDPI(hwnd)))
		(*comUnknown)(unsafe.Pointer(ctrl3)).release()
	}
}

func releaseWebViewCOM(wv *wvWebView2, ctrl *wvController, env *wvEnvironment) {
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
