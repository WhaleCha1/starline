//go:build !windows

package winapp

// Tray is a no-op stub on non-Windows platforms.
type Tray struct{}

// NewTray returns a no-op Tray on non-Windows platforms.
func NewTray(_ string, _ TrayCallbacks) *Tray { return &Tray{} }

// Start is a no-op on non-Windows platforms.
func (*Tray) Start() error { return nil }

// UpdateTooltip is a no-op on non-Windows platforms.
func (*Tray) UpdateTooltip(string) {}

// Stop is a no-op on non-Windows platforms.
func (*Tray) Stop() {}
