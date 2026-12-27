//go:build windows

package coexist

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

func defaultListProcesses() ([]ProcessInfo, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("CreateToolhelp32Snapshot: %w", err)
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return nil, fmt.Errorf("Process32First: %w", err)
	}

	out := make([]ProcessInfo, 0, 128)
	for {
		name := windows.UTF16ToString(entry.ExeFile[:])
		if name != "" {
			out = append(out, ProcessInfo{
				PID:  int(entry.ProcessID),
				Name: name,
			})
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			if err != windows.ERROR_NO_MORE_FILES {
				return nil, fmt.Errorf("Process32Next: %w", err)
			}
			break
		}
	}
	return out, nil
}
