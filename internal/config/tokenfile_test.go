package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTokenFileSymlinkAndSizeGuards(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(target, []byte("top-secret\n"), 0o600); err != nil {
		t.Fatalf("write target: %v", err)
	}

	linkPath := filepath.Join(dir, "control.token")
	if err := os.Symlink(target, linkPath); err != nil {
		t.Skipf("symlink not permitted: %v", err)
	}
	if _, err := ReadTokenFile(linkPath); err == nil {
		t.Fatal("expected ReadTokenFile to reject symlink")
	}

	linkDir := filepath.Join(dir, "run-link")
	if err := os.Symlink(dir, linkDir); err == nil {
		if err := WriteTokenFile(filepath.Join(linkDir, "control.token"), "tok"); err == nil {
			t.Fatal("expected WriteTokenFile to reject symlinked directory")
		}
	}

	bigPath := filepath.Join(dir, "big.token")
	if err := os.WriteFile(bigPath, []byte(strings.Repeat("a", maxTokenFileBytes+1)), 0o600); err != nil {
		t.Fatalf("write big.token: %v", err)
	}
	if _, err := ReadTokenFile(bigPath); err == nil {
		t.Fatal("expected ReadTokenFile to reject oversized file")
	}

	runDir := filepath.Join(dir, "run")
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatalf("mkdir runDir: %v", err)
	}
	tokPath := filepath.Join(runDir, "control.token")
	if err := WriteTokenFile(tokPath, "valid-token"); err != nil {
		t.Fatalf("WriteTokenFile existing run dir: %v", err)
	}
	got, err := ReadTokenFile(tokPath)
	if err != nil || got != "valid-token" {
		t.Fatalf("ReadTokenFile = %q, err=%v", got, err)
	}
}
