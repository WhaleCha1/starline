//go:build !windows

package sysproxy

type unsupportedBackend struct{}

// DefaultBackend returns a no-op backend on non-Windows platforms.
func DefaultBackend() RegistryBackend {
	return unsupportedBackend{}
}

func (unsupportedBackend) Supported() bool               { return false }
func (unsupportedBackend) Read() (ProxySettings, error)  { return ProxySettings{}, ErrUnsupported }
func (unsupportedBackend) Write(_ ProxySettings) error   { return ErrUnsupported }
func (unsupportedBackend) Notify() error                 { return ErrUnsupported }

func isTransientRenameErr(error) bool { return false }
