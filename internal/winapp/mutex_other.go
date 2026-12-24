//go:build !windows

package winapp

// MutexName returns the port-independent singleton identifier.
func MutexName() string {
	return "starline-singleton"
}

// AcquireSingleInstance is a no-op stub on non-Windows platforms.
func AcquireSingleInstance() (release func(), alreadyRunning bool, err error) {
	return func() {}, false, nil
}
