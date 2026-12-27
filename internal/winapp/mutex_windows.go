//go:build windows

package winapp

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"

	"golang.org/x/sys/windows"
)

// MutexName returns the port-independent per-user Win32 Named Mutex name.
// It scopes to Local\ (per session) and appends a short SHA-256 hash of the
// current user SID when available, never including a TCP port.
func MutexName() string {
	if tu, err := windows.GetCurrentProcessToken().GetTokenUser(); err == nil && tu != nil && tu.User.Sid != nil {
		sum := sha256.Sum256([]byte(tu.User.Sid.String()))
		return fmt.Sprintf(`Local\starline-singleton-%s`, hex.EncodeToString(sum[:4]))
	}
	return `Local\starline-singleton`
}

// AcquireSingleInstance creates or opens the port-independent Win32 Named Mutex.
// If another serve instance already owns the mutex, alreadyRunning is true and release is nil.
// Only daemon (`serve`) mode should call this; thin CLI subcommands must never acquire it.
func AcquireSingleInstance() (release func(), alreadyRunning bool, err error) {
	return acquireNamedMutex(MutexName())
}

func acquireNamedMutex(name string) (release func(), alreadyRunning bool, err error) {
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, false, err
	}
	handle, err := windows.CreateMutex(nil, false, namePtr)
	if err == windows.ERROR_ALREADY_EXISTS {
		if handle != 0 {
			_ = windows.CloseHandle(handle)
		}
		return nil, true, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("CreateMutex(%s): %w", name, err)
	}
	var once sync.Once
	release = func() {
		once.Do(func() {
			_ = windows.CloseHandle(handle)
		})
	}
	return release, false, nil
}
