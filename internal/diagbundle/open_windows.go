//go:build windows

package diagbundle

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// openRegularNoFollow opens path with FILE_FLAG_OPEN_REPARSE_POINT and rejects reparse points or non-regular files.
func openRegularNoFollow(path string) (*os.File, os.FileInfo, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !linfo.Mode().IsRegular() || linfo.Mode()&os.ModeSymlink != 0 {
		return nil, nil, errors.New("not a regular file")
	}
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, nil, err
	}
	h, err := windows.CreateFile(
		p16,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return nil, nil, err
	}
	var bh windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &bh); err != nil {
		_ = windows.CloseHandle(h)
		return nil, nil, err
	}
	if bh.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || bh.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		_ = windows.CloseHandle(h)
		return nil, nil, errors.New("reparse point or directory rejected")
	}
	f := os.NewFile(uintptr(h), path)
	finfo, err := f.Stat()
	if err != nil || !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		_ = f.Close()
		return nil, nil, errors.New("not a regular file")
	}
	return f, finfo, nil
}
