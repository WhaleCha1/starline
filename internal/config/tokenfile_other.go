//go:build !windows

package config

import "os"

func restrictDirACL(path string) error {
	return os.Chmod(path, 0o700)
}

func restrictFileACL(path string) error {
	return os.Chmod(path, 0o600)
}

func createRestrictedTempFile(dir string) (*os.File, error) {
	return os.CreateTemp(dir, ".control.token.*")
}
