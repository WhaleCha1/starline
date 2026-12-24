package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDefaultPathsAndPortableMode(t *testing.T) {
	base := t.TempDir()
	t.Setenv("LOCALAPPDATA", base)
	t.Setenv("STARLINE_PORTABLE", "")
	t.Setenv("STARLINE_DATA_DIR", "")
	t.Setenv("STARLINE_RUN_DIR", "")
	t.Setenv("STARLINE_TOKEN_FILE", "")
	t.Setenv("STARLINE_DB", "")
	t.Setenv("STARLINE_LOG_DIR", "")

	dataDir := DefaultDataDir()
	if runtime.GOOS == "windows" {
		want := filepath.Join(base, "starline")
		if dataDir != want {
			t.Fatalf("DefaultDataDir() = %q, want %q", dataDir, want)
		}
	} else if !strings.HasSuffix(dataDir, "starline") {
		t.Fatalf("DefaultDataDir() = %q, expected suffix 'starline'", dataDir)
	}

	runDir := DefaultRunDir(dataDir)
	if runDir != filepath.Join(dataDir, "run") {
		t.Fatalf("DefaultRunDir() = %q", runDir)
	}
	tokenFile := DefaultTokenFile(runDir)
	if tokenFile != filepath.Join(runDir, "control.token") {
		t.Fatalf("DefaultTokenFile() = %q", tokenFile)
	}
	if defaultDBPath() != filepath.Join(dataDir, "starline.db") {
		t.Fatalf("defaultDBPath() = %q, want under %q", defaultDBPath(), dataDir)
	}

	// STARLINE_PORTABLE=1 switches to exeDir/data.
	t.Setenv("STARLINE_PORTABLE", "1")
	pDir := DefaultDataDir()
	if exe, err := os.Executable(); err == nil {
		want := filepath.Join(filepath.Dir(exe), "data")
		if pDir != want {
			t.Fatalf("portable DefaultDataDir() = %q, want %q", pDir, want)
		}
	}
	cfg := DefaultConfig()
	if !cfg.Portable {
		t.Fatalf("expected cfg.Portable=true when STARLINE_PORTABLE=1")
	}
	if cfg.DataDir != pDir {
		t.Fatalf("cfg.DataDir = %q, want %q", cfg.DataDir, pDir)
	}
}

func TestLoadFlagsAndEnvOverrides(t *testing.T) {
	base := t.TempDir()
	t.Setenv("LOCALAPPDATA", base)
	t.Setenv("STARLINE_DEV_CORS", "")
	t.Setenv("STARLINE_AUTH_TOKEN", "")
	t.Setenv("STARLINE_PORTABLE", "")
	t.Setenv("STARLINE_DATA_DIR", "")
	t.Setenv("STARLINE_MIHOMO_SECRET", "")
	t.Setenv("STARLINE_SECRET", "")

	customTok := filepath.Join(base, "custom.token")
	cfg, err := Load([]string{"--allow-dev-cors", "--token-file", customTok})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.AllowDevCORS {
		t.Fatalf("expected AllowDevCORS=true")
	}
	if cfg.TokenFile != customTok {
		t.Fatalf("TokenFile = %q, want %q", cfg.TokenFile, customTok)
	}

	// Env STARLINE_DEV_CORS=1 also works.
	t.Setenv("STARLINE_DEV_CORS", "1")
	cfg2, err := Load(nil)
	if err != nil {
		t.Fatalf("Load env: %v", err)
	}
	if !cfg2.AllowDevCORS {
		t.Fatalf("expected AllowDevCORS=true via STARLINE_DEV_CORS=1")
	}
	if cfg2.Portable {
		t.Fatalf("expected Portable=false by default")
	}

	// --portable recomputes derived paths when not explicitly overridden.
	t.Setenv("STARLINE_PORTABLE", "")
	t.Setenv("STARLINE_DB", "")
	t.Setenv("STARLINE_LOG_DIR", "")
	t.Setenv("STARLINE_TOKEN_FILE", "")
	cfg3, err := Load([]string{"--portable"})
	if err != nil {
		t.Fatalf("Load --portable: %v", err)
	}
	if !cfg3.Portable {
		t.Fatalf("expected Portable=true with --portable")
	}
	if exe, err := os.Executable(); err == nil {
		wantData := filepath.Join(filepath.Dir(exe), "data")
		if cfg3.DataDir != wantData || cfg3.DBPath != filepath.Join(wantData, "starline.db") {
			t.Fatalf("unexpected portable paths: DataDir=%q DBPath=%q", cfg3.DataDir, cfg3.DBPath)
		}
	}
}

func TestNoBlindClashConfigScan(t *testing.T) {
	fakeAppData := t.TempDir()
	clashDir := filepath.Join(fakeAppData, "my-clash-app")
	if err := os.MkdirAll(clashDir, 0o700); err != nil {
		t.Fatal(err)
	}
	clashFile := filepath.Join(clashDir, "clash-verge.yaml")
	if err := os.WriteFile(clashFile, []byte("secret: should-never-be-auto-read\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APPDATA", fakeAppData)
	t.Setenv("STARLINE_MIHOMO_SECRET", "")
	t.Setenv("STARLINE_SECRET", "")
	t.Setenv("STARLINE_CLASH_CONFIG", "")

	cfg := DefaultConfig()
	if err := ResolvePathsAndSecrets(&cfg); err != nil {
		t.Fatalf("ResolvePathsAndSecrets: %v", err)
	}
	if cfg.Secret != "" {
		t.Fatalf("expected empty Secret when no explicit source is configured, got non-empty secret")
	}
	if cfg.ClashConfigPath != "" {
		t.Fatalf("expected empty ClashConfigPath without blind scan, got %q", cfg.ClashConfigPath)
	}

	// Explicit --clash-config DOES read the secret.
	cfg.ClashConfigPath = clashFile
	if err := ResolvePathsAndSecrets(&cfg); err != nil {
		t.Fatalf("ResolvePathsAndSecrets explicit: %v", err)
	}
	if cfg.Secret != "should-never-be-auto-read" {
		t.Fatalf("expected secret read from explicit ClashConfigPath")
	}
}

func TestProfileSchemaVersionValidation(t *testing.T) {
	dir := t.TempDir()

	writeAndLoad := func(name, content string) (Profile, error) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return LoadProfile(p)
	}

	// Omitted (0) is allowed.
	if _, err := writeAndLoad("v0.yaml", "name: legacy\n"); err != nil {
		t.Fatalf("omitted schema_version should be accepted: %v", err)
	}
	// Version 1 is allowed.
	p, err := writeAndLoad("v1.yaml", "schema_version: 1\nname: current\n")
	if err != nil {
		t.Fatalf("schema_version 1 should be accepted: %v", err)
	}
	if p.SchemaVersion != 1 {
		t.Fatalf("expected SchemaVersion=1, got %d", p.SchemaVersion)
	}
	// Higher version is rejected.
	if _, err := writeAndLoad("v2.yaml", "schema_version: 2\nname: future\n"); err == nil {
		t.Fatalf("expected error for unsupported schema_version 2")
	}
	// Negative version is rejected.
	if _, err := writeAndLoad("neg.yaml", "schema_version: -1\nname: bad\n"); err == nil {
		t.Fatalf("expected error for negative schema_version")
	}
}

func TestTokenFileLifecycle(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "run", "control.token")

	if err := WriteTokenFile(path, "abc123token"); err != nil {
		t.Fatalf("WriteTokenFile: %v", err)
	}
	got, err := ReadTokenFile(path)
	if err != nil {
		t.Fatalf("ReadTokenFile: %v", err)
	}
	if got != "abc123token" {
		t.Fatalf("ReadTokenFile = %q, want %q", got, "abc123token")
	}

	if err := WriteTokenFile(path, "rotated456"); err != nil {
		t.Fatalf("WriteTokenFile overwrite: %v", err)
	}
	got2, err := ReadTokenFile(path)
	if err != nil || got2 != "rotated456" {
		t.Fatalf("ReadTokenFile after overwrite = %q err=%v", got2, err)
	}

	if err := WriteTokenFile(path, ""); err == nil {
		t.Fatalf("expected error for empty token")
	}

	RemoveTokenFile(path)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected token file removed, stat err=%v", err)
	}
	// Removing again is a safe no-op.
	RemoveTokenFile(path)
}
