//go:build windows && amd64

package winapp

import (
	"syscall"
	"unsafe"
)

// On Windows x64, structs larger than 8 bytes (RECT is 16 bytes) passed by value
// are passed via a pointer to caller-allocated memory.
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
