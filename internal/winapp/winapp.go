package winapp

import (
	"net"
	"net/url"
	"strconv"
	"strings"
)

// TrayCallbacks defines the UI actions triggered from the Windows system tray menu.
// Callbacks are executed off the Win32 message-loop thread so long-running work
// never blocks tray responsiveness.
type TrayCallbacks struct {
	OnOpenDashboard func()
	OnSwitchMode    func(mode string)
	OnHealthCheck   func()
	OnOpenLogs      func()
	OnQuit          func()
	CurrentMode     func() string
}

// ExtractPort parses the TCP port from a listen address or URL string.
// Returns defaultPort if empty or unparseable.
func ExtractPort(addr string, defaultPort int) int {
	raw := strings.TrimSpace(addr)
	if raw == "" {
		return defaultPort
	}
	if strings.Contains(raw, "://") {
		if u, err := url.Parse(raw); err == nil {
			if p := u.Port(); p != "" {
				if n, err := strconv.Atoi(p); err == nil && n > 0 && n <= 65535 {
					return n
				}
			}
		}
	}
	_, portStr, err := net.SplitHostPort(raw)
	if err != nil {
		// Handle bare ":9099" or "9099".
		if strings.HasPrefix(raw, ":") {
			portStr = strings.TrimPrefix(raw, ":")
		} else {
			portStr = raw
		}
	}
	n, err := strconv.Atoi(portStr)
	if err != nil || n <= 0 || n > 65535 {
		return defaultPort
	}
	return n
}

// ModeLabel returns the localized tray menu label for a Mihomo mode.
func ModeLabel(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "rule":
		return "规则 (rule)"
	case "global":
		return "全局 (global)"
	case "direct":
		return "直连 (direct)"
	default:
		return mode
	}
}
