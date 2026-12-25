//go:build windows

package netwatch

import (
	"fmt"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const afUnspec = 0

var (
	modIphlpapi                 = windows.NewLazySystemDLL("iphlpapi.dll")
	procNotifyIpInterfaceChange = modIphlpapi.NewProc("NotifyIpInterfaceChange")
	procCancelMibChangeNotify2  = modIphlpapi.NewProc("CancelMibChangeNotify2")

	callbackOnce sync.Once
	callbackPtr  uintptr

	registryMu sync.RWMutex
	registry   = make(map[uintptr]*Watcher)
	nextToken  atomic.Uintptr
)

func initCallback() {
	callbackOnce.Do(func() {
		callbackPtr = syscall.NewCallback(ipInterfaceChangeCallback)
	})
}

// ipInterfaceChangeCallback runs on a Win32 threadpool thread owned by IP Helper.
// It must remain strictly non-blocking: only perform a fast RWMutex lookup and
// non-blocking Trigger(). Suspend/resume callers can likewise invoke w.Trigger()
// safely from power broadcast handlers without blocking the UI/message loop.
func ipInterfaceChangeCallback(callerContext, row, notificationType uintptr) uintptr {
	_ = row
	_ = notificationType

	registryMu.RLock()
	w := registry[callerContext]
	registryMu.RUnlock()
	if w != nil {
		w.Trigger()
	}
	return 0
}

func (w *Watcher) registerOS() (func(), error) {
	initCallback()

	token := nextToken.Add(1)
	registryMu.Lock()
	registry[token] = w
	registryMu.Unlock()

	var handle windows.Handle
	r1, _, _ := procNotifyIpInterfaceChange.Call(
		uintptr(afUnspec),
		callbackPtr,
		token,
		0, // InitialNotification = FALSE
		uintptr(unsafe.Pointer(&handle)),
	)
	if r1 != 0 {
		registryMu.Lock()
		delete(registry, token)
		registryMu.Unlock()
		return nil, fmt.Errorf("NotifyIpInterfaceChange failed: NETIO_STATUS=%d", r1)
	}

	var cancelOnce sync.Once
	cancel := func() {
		cancelOnce.Do(func() {
			if handle != 0 {
				// CancelMibChangeNotify2 blocks until any active callback completes.
				_, _, _ = procCancelMibChangeNotify2.Call(uintptr(handle))
				handle = 0
			}
			registryMu.Lock()
			delete(registry, token)
			registryMu.Unlock()
		})
	}
	return cancel, nil
}
