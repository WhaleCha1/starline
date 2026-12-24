package autostart

import (
	"errors"
	"strings"
)

const (
	// RegistryKeyPath is the per-user Windows Run registry key (no UAC required).
	RegistryKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`
	// ValueName is the Run registry entry name managed by Starline.
	ValueName = "Starline"
)

// ErrUnsupported indicates launch-at-login is not supported on the current platform.
var ErrUnsupported = errors.New("autostart is not supported on this platform")

// Status describes whether launch-at-login is supported and currently enabled.
type Status struct {
	Supported bool   `json:"supported"`
	Enabled   bool   `json:"enabled"`
	Command   string `json:"command,omitempty"`
}

// Backend abstracts persistent launch-at-login storage so unit tests never touch
// the host registry.
type Backend interface {
	Supported() bool
	Read() (command string, exists bool, err error)
	Write(command string) error
	Delete() error
}

// Manager reads and updates the Starline launch-at-login registration.
type Manager struct {
	backend Backend
}

// New returns a Manager backed by backend, falling back to the platform backend when nil.
func New(backend Backend) *Manager {
	if backend == nil {
		backend = defaultBackend()
	}
	return &Manager{backend: backend}
}

// NewDefault returns a Manager using the current platform's default backend.
func NewDefault() *Manager {
	return New(defaultBackend())
}

// FormatCommand builds the exact Windows Run command line for silent tray startup.
func FormatCommand(exePath string) (string, error) {
	p := strings.TrimSpace(exePath)
	if p == "" {
		return "", errors.New("executable path is required")
	}
	if strings.ContainsAny(p, "\"\x00\r\n") {
		return "", errors.New("executable path contains invalid characters")
	}
	return `"` + p + `" --silent`, nil
}

// Status reports whether autostart is supported and currently enabled.
func (m *Manager) Status() (Status, error) {
	if !m.backend.Supported() {
		return Status{Supported: false}, nil
	}
	cmd, exists, err := m.backend.Read()
	if err != nil {
		return Status{Supported: true}, err
	}
	if !exists || strings.TrimSpace(cmd) == "" {
		return Status{Supported: true, Enabled: false}, nil
	}
	return Status{
		Supported: true,
		Enabled:   true,
		Command:   cmd,
	}, nil
}

// SetEnabled enables or disables launch-at-login using "<exePath>" --silent.
func (m *Manager) SetEnabled(enabled bool, exePath string) error {
	if !m.backend.Supported() {
		return ErrUnsupported
	}
	if !enabled {
		return m.backend.Delete()
	}
	cmd, err := FormatCommand(exePath)
	if err != nil {
		return err
	}
	return m.backend.Write(cmd)
}

// CurrentStatus reads the platform default autostart registration.
func CurrentStatus() (Status, error) {
	return NewDefault().Status()
}

// SetEnabled enables or disables the platform default autostart registration.
func SetEnabled(enabled bool, exePath string) error {
	return NewDefault().SetEnabled(enabled, exePath)
}
