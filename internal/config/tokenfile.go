package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxTokenFileBytes = 8192

func shouldRestrictExistingTokenDir(dir string) bool {
	clean := filepath.Clean(dir)
	if clean == "." || clean == string(filepath.Separator) || clean == filepath.VolumeName(clean)+string(filepath.Separator) {
		return false
	}
	if tmp := os.TempDir(); tmp != "" && strings.EqualFold(clean, filepath.Clean(tmp)) {
		return false
	}
	base := strings.ToLower(filepath.Base(clean))
	return base == "run" || base == "starline"
}

// WriteTokenFile creates the parent directory (0700 if newly created), writes
// token atomically to path with restrictive permissions (0600 on Unix; current
// user SID + SYSTEM only on Windows via explicit SECURITY_ATTRIBUTES), and syncs
// before renaming.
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
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return fmt.Errorf("create token dir: %w", err)
			}
			dirCreated = true
		} else if err != nil {
			return fmt.Errorf("stat token dir: %w", err)
		} else if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("token dir %q must be a regular directory", dir)
		}
		if dirCreated || shouldRestrictExistingTokenDir(dir) {
			if err := restrictDirACL(dir); err != nil {
				return fmt.Errorf("restrict token dir permissions: %w", err)
			}
		}
	}

	tmp, err := createRestrictedTempFile(dir)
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

// ReadTokenFile reads and trims the bearer token from a regular, non-symlink path.
func ReadTokenFile(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", errors.New("token file path is empty")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", fmt.Errorf("token file %s must be a regular non-symlink file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fInfo, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !os.SameFile(info, fInfo) || !fInfo.Mode().IsRegular() {
		return "", fmt.Errorf("token file %s changed or is not a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxTokenFileBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxTokenFileBytes {
		return "", fmt.Errorf("token file %s exceeds maximum size of %d bytes", path, maxTokenFileBytes)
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
