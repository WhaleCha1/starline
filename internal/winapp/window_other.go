//go:build !windows

package winapp

// ShowExistingWindow is unsupported on non-Windows platforms.
func ShowExistingWindow() bool { return false }

// OpenNativeWindow falls back to OpenAppWindow on non-Windows platforms.
func OpenNativeWindow(targetURL, dataDir string) error {
	return OpenAppWindow(targetURL)
}

// CloseNativeWindow is a no-op on non-Windows platforms.
func CloseNativeWindow() {}
