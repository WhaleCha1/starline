//go:build !windows

package winapp

// TrayConfig configures a Tray icon, menu actions, and OS lifecycle callbacks.
type TrayConfig struct {
	OnOpenDashboard  func()
	OnSwitchMode     func(mode string)
	OnHealthCheck    func()
	OnOpenLogs       func()
	OnQuit           func()
	OnShutdown       func()
	OnResume         func()
	OnToggleSysProxy func()
	CurrentMode      func() string
	SysProxyEnabled  func() bool
}

// Tray is a no-op stub on non-Windows platforms.
type Tray struct{}

// NewTray returns a no-op Tray on non-Windows platforms.
func NewTray(_ string, _ TrayCallbacks) *Tray { return &Tray{} }

// NewTrayWithConfig returns a no-op Tray on non-Windows platforms.
func NewTrayWithConfig(_ string, _ TrayConfig) *Tray { return &Tray{} }

// SetConfig is a no-op on non-Windows platforms.
func (*Tray) SetConfig(TrayConfig) {}

// Start is a no-op on non-Windows platforms.
func (*Tray) Start() error { return nil }

// UpdateTooltip is a no-op on non-Windows platforms.
func (*Tray) UpdateTooltip(string) {}

// SetState is a no-op on non-Windows platforms.
func (*Tray) SetState(TrayState) {}

// Stop is a no-op on non-Windows platforms.
func (*Tray) Stop() {}
