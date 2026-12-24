//go:build !windows

package netwatch

// registerOS is a no-op stub on non-Windows platforms.
func (w *Watcher) registerOS() (func(), error) {
	return func() {}, nil
}
