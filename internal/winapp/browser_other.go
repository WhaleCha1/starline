//go:build !windows

package winapp

import "fmt"

// FindAppBrowser returns empty on non-Windows platforms.
func FindAppBrowser() string { return "" }

// OpenAppWindow is unsupported on non-Windows platforms.
func OpenAppWindow(targetURL string) error {
	return OpenBrowserAppWindow(targetURL)
}

// OpenBrowserAppWindow is unsupported on non-Windows platforms.
func OpenBrowserAppWindow(targetURL string) error {
	return fmt.Errorf("OpenBrowserAppWindow is only supported on Windows")
}

// OpenFolder is unsupported on non-Windows platforms.
func OpenFolder(dir string) error {
	return fmt.Errorf("OpenFolder is only supported on Windows")
}
