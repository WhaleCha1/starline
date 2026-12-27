package coreinstall

import (
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

func reparse(info os.FileInfo) bool {
	attr, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return !ok || attr.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

// MoveFile never replaces the destination. Unlike hard links, it also works
// on FAT/exFAT portable drives. The parent roots stay open throughout.
func moveNoReplace(core *os.Root, tmp string) error {
	from, err := windows.UTF16PtrFromString(filepath.Join(core.Name(), tmp))
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(filepath.Join(core.Name(), target))
	if err != nil {
		return err
	}
	return windows.MoveFile(from, to)
}
