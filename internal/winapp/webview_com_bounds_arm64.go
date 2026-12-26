//go:build windows && arm64

package winapp

import (
	"syscall"
	"unsafe"
)

// On Windows ARM64 (AAPCS64 little-endian), a 16-byte integer aggregate RECT
// passed by value is placed directly in two 64-bit registers (X1, X2).
func (c *wvController) putBounds(r winRect) error {
	lo := uint64(uint32(r.Left)) | (uint64(uint32(r.Top)) << 32)
	hi := uint64(uint32(r.Right)) | (uint64(uint32(r.Bottom)) << 32)
	hr, _, _ := c.vtbl.putBounds.Call(
		uintptr(unsafe.Pointer(c)),
		uintptr(lo),
		uintptr(hi),
	)
	if int32(hr) < 0 {
		return syscall.Errno(hr)
	}
	return nil
}
