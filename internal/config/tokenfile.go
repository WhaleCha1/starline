package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// WriteTokenFile creates the parent directory (0700 if newly created), writes
// token atomically to path with restrictive permissions (0600 on Unix; current
// user SID + SYSTEM only on Windows), and syncs before renaming.
func WriteTokenFile(path, token string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("token file path is empty")
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return errors.New("auth token is empty")
	}

	dir := filepath.Dir(path)
	dirCreated := false
	if dir != "" && dir != "." {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return fmt.Errorf("create token dir: %w", err)
			}
			dirCreated = true
		} else if err != nil {
			return fmt.Errorf("stat token dir: %w", err)
		}
		if dirCreated {
			if err := restrictDirACL(dir); err != nil {
				return fmt.Errorf("restrict token dir permissions: %w", err)
			}
		}
	}

	tmp, err := os.CreateTemp(dir, ".control.token.*")
	if err != nil {
		return fmt.Errorf("create temp token file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp token file: %w", err)
	}
	if err := restrictFileACL(tmpPath); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("restrict temp token file ACL: %w", err)
	}
	if _, err := tmp.WriteString(token + "\n"); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp token file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp token file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp token file: %w", err)
	}

	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename token file: %w", err)
	}
	cleanup = false

	// Re-apply restrictive permissions after rename to handle platforms/filesystems
	// where rename semantics may inherit directory defaults.
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("chmod token file: %w", err)
	}
	if err := restrictFileACL(path); err != nil {
		return fmt.Errorf("restrict token file ACL: %w", err)
	}
	return nil
}

// ReadTokenFile reads and trims the bearer token from path.
func ReadTokenFile(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", errors.New("token file path is empty")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(data))
	if token == "" {
		return "", fmt.Errorf("token file %s is empty", path)
	}
	return token, nil
}

// RemoveTokenFile removes the token file on daemon shutdown (best effort).
func RemoveTokenFile(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	_ = os.Remove(path)
}
