//go:build windows

package secret

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

const cryptprotectUIForbidden = 0x1

var (
	modCrypt32             = windows.NewLazySystemDLL("crypt32.dll")
	modKernel32            = windows.NewLazySystemDLL("kernel32.dll")
	procCryptProtectData   = modCrypt32.NewProc("CryptProtectData")
	procCryptUnprotectData = modCrypt32.NewProc("CryptUnprotectData")
	procLocalFree          = modKernel32.NewProc("LocalFree")
)

// ErrUnavailable reports that OS-backed DPAPI secret protection is unavailable.
var ErrUnavailable = errors.New("dpapi secret protection is unavailable on this platform")

type dataBlob struct {
	cbData uint32
	pbData *byte
}

func checkDPAPILength(n int) error {
	if n > math.MaxUint32 {
		return errors.New("dpapi input exceeds uint32 maximum length")
	}
	return nil
}

func wipeAndFreeBlob(blob *dataBlob) {
	if blob == nil || blob.pbData == nil {
		return
	}
	if blob.cbData > 0 {
		clear(unsafe.Slice(blob.pbData, blob.cbData))
	}
	_, _, _ = procLocalFree.Call(uintptr(unsafe.Pointer(blob.pbData)))
	blob.pbData = nil
	blob.cbData = 0
}

// Available reports whether Windows CurrentUser DPAPI is available.
func Available() bool {
	return true
}

// Protect encrypts plaintext using Windows CurrentUser DPAPI via pure syscall (zero CGO).
// Empty input returns an empty non-nil slice.
func Protect(plaintext []byte) ([]byte, error) {
	if len(plaintext) == 0 {
		return []byte{}, nil
	}
	if err := checkDPAPILength(len(plaintext)); err != nil {
		return nil, err
	}
	inBlob := dataBlob{
		cbData: uint32(len(plaintext)),
		pbData: &plaintext[0],
	}
	var outBlob dataBlob
	r1, _, callErr := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(&inBlob)),
		0, // ppszDataDescr
		0, // pOptionalEntropy
		0, // pvReserved
		0, // pPromptStruct
		uintptr(cryptprotectUIForbidden),
		uintptr(unsafe.Pointer(&outBlob)),
	)
	runtime.KeepAlive(plaintext)
	if r1 == 0 {
		if callErr != nil && callErr != windows.ERROR_SUCCESS {
			return nil, fmt.Errorf("dpapi CryptProtectData: %w", callErr)
		}
		return nil, errors.New("dpapi CryptProtectData failed")
	}
	defer wipeAndFreeBlob(&outBlob)
	out := make([]byte, outBlob.cbData)
	if outBlob.cbData > 0 && outBlob.pbData != nil {
		copy(out, unsafe.Slice(outBlob.pbData, outBlob.cbData))
	}
	return out, nil
}

// Unprotect decrypts ciphertext previously sealed by Protect under the same Windows user.
// Empty input returns an empty non-nil slice.
func Unprotect(ciphertext []byte) ([]byte, error) {
	if len(ciphertext) == 0 {
		return []byte{}, nil
	}
	if err := checkDPAPILength(len(ciphertext)); err != nil {
		return nil, err
	}
	inBlob := dataBlob{
		cbData: uint32(len(ciphertext)),
		pbData: &ciphertext[0],
	}
	var outBlob dataBlob
	r1, _, callErr := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(&inBlob)),
		0, // ppszDataDescr
		0, // pOptionalEntropy
		0, // pvReserved
		0, // pPromptStruct
		uintptr(cryptprotectUIForbidden),
		uintptr(unsafe.Pointer(&outBlob)),
	)
	runtime.KeepAlive(ciphertext)
	if r1 == 0 {
		if callErr != nil && callErr != windows.ERROR_SUCCESS {
			return nil, fmt.Errorf("dpapi CryptUnprotectData: %w", callErr)
		}
		return nil, errors.New("dpapi CryptUnprotectData failed")
	}
	defer wipeAndFreeBlob(&outBlob)
	out := make([]byte, outBlob.cbData)
	if outBlob.cbData > 0 && outBlob.pbData != nil {
		copy(out, unsafe.Slice(outBlob.pbData, outBlob.cbData))
	}
	return out, nil
}
