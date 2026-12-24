//go:build !windows

package autostart

type unsupportedBackend struct{}

func defaultBackend() Backend {
	return unsupportedBackend{}
}

func (unsupportedBackend) Supported() bool {
	return false
}

func (unsupportedBackend) Read() (string, bool, error) {
	return "", false, nil
}

func (unsupportedBackend) Write(string) error {
	return ErrUnsupported
}

func (unsupportedBackend) Delete() error {
	return ErrUnsupported
}
