//go:build !windows

package secret

import "errors"

// ErrUnavailable reports that OS-backed DPAPI secret protection is unavailable on non-Windows platforms.
var ErrUnavailable = errors.New("dpapi secret protection is unavailable on this platform (windows only)")

// Available reports whether Windows CurrentUser DPAPI is available.
func Available() bool {
	return false
}

// Protect is unsupported on non-Windows platforms and returns ErrUnavailable.
func Protect(_ []byte) ([]byte, error) {
	return nil, ErrUnavailable
}

// Unprotect is unsupported on non-Windows platforms and returns ErrUnavailable.
func Unprotect(_ []byte) ([]byte, error) {
	return nil, ErrUnavailable
}
