//go:build windows

package winapp

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// FindAppBrowser locates Edge or Chrome on Windows for launching `--app=<url>`.
// Returns an empty string if neither is installed in standard locations or PATH.
func FindAppBrowser() string {
	pf := os.Getenv("ProgramFiles")
	pf86 := os.Getenv("ProgramFiles(x86)")
	localAppData := os.Getenv("LOCALAPPDATA")

	candidates := []string{
		filepath.Join(pf86, "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(pf, "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(pf, "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(pf86, "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(localAppData, "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(localAppData, "Microsoft", "Edge", "Application", "msedge.exe"),
	}
	for _, c := range candidates {
		if c == "" || strings.HasPrefix(c, string(filepath.Separator)) {
			continue
		}
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	for _, name := range []string{"msedge.exe", "chrome.exe"} {
		if p, err := exec.LookPath(name); err == nil && p != "" {
			return p
		}
	}
	return ""
}

// OpenAppWindow launches targetURL in an Edge/Chrome `--app=` standalone window,
// falling back to the system default browser via ShellExecuteW.
func OpenAppWindow(targetURL string) error {
	return OpenBrowserAppWindow(targetURL)
}

// OpenBrowserAppWindow launches targetURL in an Edge/Chrome `--app=` standalone window,
// falling back to the system default browser via ShellExecuteW.
func OpenBrowserAppWindow(targetURL string) error {
	targetURL = strings.TrimSpace(targetURL)
	if targetURL == "" {
		return fmt.Errorf("empty target URL")
	}
	if !strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://") {
		return fmt.Errorf("refusing to open non-HTTP URL")
	}
	if browser := FindAppBrowser(); browser != "" {
		cmd := exec.Command(browser, "--app="+targetURL)
		if err := cmd.Start(); err == nil {
			go func() { _ = cmd.Wait() }()
			return nil
		}
	}
	return shellOpen(targetURL)
}

// OpenFolder opens a local directory in Windows Explorer.
func OpenFolder(dir string) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return fmt.Errorf("empty directory path")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	return shellOpen(abs)
}

func shellOpen(target string) error {
	verbPtr, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	targetPtr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verbPtr, targetPtr, nil, nil, windows.SW_SHOWNORMAL)
}
