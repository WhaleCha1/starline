//go:build windows

package svcmgr

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	platformUACSupported = true

	seeMaskNoCloseProcess = 0x00000040
	waitTimeoutCode       = uint32(windows.WAIT_TIMEOUT)
	waitObject0           = uint32(windows.WAIT_OBJECT_0)
)

var (
	modShell32          = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteExW = modShell32.NewProc("ShellExecuteExW")
)

type shellExecuteInfoW struct {
	cbSize       uint32
	fMask        uint32
	hwnd         windows.Handle
	lpVerb       *uint16
	lpFile       *uint16
	lpParameters *uint16
	lpDirectory  *uint16
	nShow        int32
	hInstApp     windows.Handle
	lpIDList     uintptr
	lpClass      *uint16
	hkeyClass    windows.Handle
	dwHotKey     uint32
	hIcon        windows.Handle
	hProcess     windows.Handle
}

func isReparsePoint(path string) (bool, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return false, nil
		}
		return false, err
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0, nil
}

func defaultStagedSvcPath() string {
	pd := strings.TrimSpace(os.Getenv("ProgramData"))
	if pd == "" {
		pd = `C:\ProgramData`
	}
	return filepath.Join(pd, "starline", "bin", "starline-svc.exe")
}

type defaultElevator struct{}

func (defaultElevator) RunElevated(ctx context.Context, exePath string, args []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	verbPtr, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	filePtr, err := windows.UTF16PtrFromString(exePath)
	if err != nil {
		return fmt.Errorf("encode executable path: %w", err)
	}
	params := joinEscapedWinArgs(args)
	paramsPtr, err := windows.UTF16PtrFromString(params)
	if err != nil {
		return fmt.Errorf("encode parameters: %w", err)
	}
	dirPtr, err := windows.UTF16PtrFromString(filepath.Dir(exePath))
	if err != nil {
		return fmt.Errorf("encode working directory: %w", err)
	}

	sei := shellExecuteInfoW{
		fMask:        seeMaskNoCloseProcess,
		lpVerb:       verbPtr,
		lpFile:       filePtr,
		lpParameters: paramsPtr,
		lpDirectory:  dirPtr,
		nShow:        windows.SW_HIDE,
	}
	sei.cbSize = uint32(unsafe.Sizeof(sei))

	r1, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	runtime.KeepAlive(verbPtr)
	runtime.KeepAlive(filePtr)
	runtime.KeepAlive(paramsPtr)
	runtime.KeepAlive(dirPtr)
	runtime.KeepAlive(&sei)
	if r1 == 0 {
		if errors.Is(callErr, windows.ERROR_CANCELLED) {
			return ErrCancelled
		}
		return fmt.Errorf("ShellExecuteExW(runas) failed: %w", callErr)
	}
	if sei.hProcess == 0 {
		return nil
	}
	defer func() { _ = windows.CloseHandle(sei.hProcess) }()

	// Wait for the elevated starline-svc command to exit so callers observe completion accurately.
	for {
		event, werr := windows.WaitForSingleObject(sei.hProcess, 100)
		if werr != nil {
			return fmt.Errorf("wait elevated process: %w", werr)
		}
		if event == waitObject0 {
			break
		}
		if event == waitTimeoutCode {
			if err := ctx.Err(); err != nil {
				return err
			}
			continue
		}
		return fmt.Errorf("unexpected WaitForSingleObject status: %d", event)
	}

	var exitCode uint32
	if err := windows.GetExitCodeProcess(sei.hProcess, &exitCode); err != nil {
		return fmt.Errorf("get elevated process exit code: %w", err)
	}
	if exitCode != 0 {
		return fmt.Errorf("elevated starline-svc exited with code %d", exitCode)
	}
	return nil
}
