package diagbundle

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"starline/internal/redact"
)

func TestIsAllowedEntry(t *testing.T) {
	allowed := []string{
		"manifest.json",
		"health.json",
		"detection.json",
		"profiles_summary.json",
		"histogram.json",
		"reliability.json",
		"assets.json",
		"logs/app.jsonl",
		"logs/starline-2026-12-24.jsonl",
	}
	for _, name := range allowed {
		if !IsAllowedEntry(name) {
			t.Errorf("expected %q to be allowed", name)
		}
	}

	denied := []string{
		"active.yaml",
		"last_good.yaml",
		"config.yaml",
		"control.token",
		"sysproxy-state.json",
		"starline.db",
		"secret.dpapi",
		"logs/../../secret.jsonl",
		"logs/sub/app.jsonl",
		"logs/app.txt",
		"logs/config.yaml",
		"logs/.jsonl",
		"logs/",
		"foo.json",
	}
	for _, name := range denied {
		if IsAllowedEntry(name) {
			t.Errorf("expected %q to be denied", name)
		}
	}
}

func TestBuildWhitelistAndRedaction(t *testing.T) {
	redact.SetBlacklist([]string{"fake-blacklist-secret"})
	t.Cleanup(func() { redact.SetBlacklist(nil) })

	logDir := t.TempDir()

	// Allowed .jsonl log containing fake secrets, subscription URLs, and public IPs.
	jsonlLog := strings.Join([]string{
		`{"ts":"2026-12-24T04:00:00Z","level":"error","message":"fetch https://user:pass@sub.example.com/sub/abcdef123456?token=my_query_tok failed from 203.0.113.42","token":"json_tok_val","url":"https://secret.example.com/private"}`,
		`plain log Bearer super_secret_bearer_999 ip=198.51.100.7 fake-blacklist-secret`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(logDir, "runtime.jsonl"), []byte(jsonlLog), 0o600); err != nil {
		t.Fatal(err)
	}

	// Disallowed files inside logDir that MUST NEVER appear in the zip.
	if err := os.WriteFile(filepath.Join(logDir, "active.yaml"), []byte("secret: raw_yaml_secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logDir, "control.token"), []byte("raw_control_token_123456"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logDir, "notes.txt"), []byte("should_be_ignored"), 0o600); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(logDir, "nested")
	if err := os.Mkdir(subDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "nested.jsonl"), []byte(`{"x":"nested_must_skip"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	zipBytes, err := Build(Input{
		Version:     "0.3.0-test",
		GeneratedAt: time.Date(2026, 12, 24, 4, 10, 0, 0, time.UTC),
		Health: map[string]any{
			"ok":     true,
			"detail": "connected via 203.0.113.88 Bearer health_bearer_secret",
			"token":  "health_token_leak",
		},
		Detection: map[string]any{
			"preset": "long_conn",
			"secret": "detect_secret_leak",
		},
		ProfilesSummary: []ProfileSummary{
			{
				ID:            "p1",
				Name:          "Primary",
				Kind:          "remote",
				Active:        true,
				HasURL:        true,
				Status:        "ok",
				LastUpdatedAt: "2026-12-24T04:00:00Z",
				LastError:     "fetch https://example.com/sub-abc12345678.yaml?token=prof_tok failed at 198.51.100.9",
				UploadBytes:   1024,
				DownloadBytes: 2048,
				TotalBytes:    10240,
				Warnings:      []string{"skipped script fake-blacklist-secret"},
			},
		},
		Histogram: map[string]any{
			"buckets": []map[string]any{{"label": "0-30s", "count": 5}},
		},
		Reliability: map[string]any{
			"nodes": []map[string]any{{"name": "node-a", "alive": true}},
		},
		Assets: map[string]any{
			"geoip":        "ok",
			"content_yaml": "raw_yaml_must_redact",
		},
		LogDir: logDir,
		LogFiles: map[string][]byte{
			"../evil.jsonl": []byte("evil_traversal"),
			"extra.yaml":    []byte("evil_yaml"),
		},
	})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}

	entries := make(map[string]string, len(zr.File))
	for _, f := range zr.File {
		if !IsAllowedEntry(f.Name) {
			t.Fatalf("non-whitelisted zip entry found: %q", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open %s: %v", f.Name, err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read %s: %v", f.Name, err)
		}
		entries[f.Name] = string(data)
	}

	for _, required := range []string{
		EntryManifest,
		EntryHealth,
		EntryDetection,
		EntryProfilesSummary,
		EntryHistogram,
		EntryReliability,
		EntryAssets,
		"logs/runtime.jsonl",
	} {
		if _, ok := entries[required]; !ok {
			t.Errorf("missing required entry %q", required)
		}
	}

	forbiddenSubstrings := []string{
		"user:pass@",
		"abcdef123456",
		"my_query_tok",
		"json_tok_val",
		"https://secret.example.com/private",
		"super_secret_bearer_999",
		"fake-blacklist-secret",
		"203.0.113.42",
		"198.51.100.7",
		"203.0.113.88",
		"health_bearer_secret",
		"health_token_leak",
		"detect_secret_leak",
		"abc12345678",
		"prof_tok",
		"198.51.100.9",
		"raw_yaml_secret",
		"raw_control_token_123456",
		"should_be_ignored",
		"nested_must_skip",
		"raw_yaml_must_redact",
		"evil_traversal",
		"evil_yaml",
	}
	for name, content := range entries {
		for _, bad := range forbiddenSubstrings {
			if strings.Contains(content, bad) {
				t.Errorf("entry %q leaked forbidden substring %q:\n%s", name, bad, content)
			}
		}
	}

	// Verify manifest.json structure and version.
	var m Manifest
	if err := json.Unmarshal([]byte(entries[EntryManifest]), &m); err != nil {
		t.Fatalf("manifest.json invalid JSON: %v", err)
	}
	if m.Version != "0.3.0-test" || m.OS == "" || m.GeneratedAt != "2026-12-24T04:10:00Z" {
		t.Fatalf("unexpected manifest: %+v", m)
	}

	// Verify all JSON entries remain valid JSON after sanitization.
	for _, name := range []string{EntryHealth, EntryDetection, EntryProfilesSummary, EntryHistogram, EntryReliability, EntryAssets} {
		if !json.Valid([]byte(entries[name])) {
			t.Errorf("entry %q is not valid JSON:\n%s", name, entries[name])
		}
	}

	// Verify first JSONL line stays valid JSON after redaction.
	firstLine := strings.Split(entries["logs/runtime.jsonl"], "\n")[0]
	if !json.Valid([]byte(firstLine)) {
		t.Errorf("redacted JSONL line is not valid JSON: %s", firstLine)
	}
}

func TestLogTailTruncation(t *testing.T) {
	var buf strings.Builder
	for i := 0; i < 50; i++ {
		buf.WriteString(`{"seq":` + string(rune('0'+i%10)) + `,"msg":"line payload padding 1234567890"}` + "\n")
	}
	data, err := Build(Input{
		Version:         "1.0.0",
		MaxLogFileBytes: 256,
		LogFiles: map[string][]byte{
			"big.jsonl": []byte(buf.String()),
		},
	})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if f.Name == "logs/big.jsonl" {
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			_ = rc.Close()
			if len(b) > 256 {
				t.Fatalf("expected truncated log <= 256 bytes, got %d", len(b))
			}
			first := strings.Split(string(b), "\n")[0]
			if !strings.HasPrefix(first, "{") {
				t.Fatalf("expected tail to align on line boundary, got %q", first)
			}
			return
		}
	}
	t.Fatalf("logs/big.jsonl missing from archive")
}

func TestBuildRecordsSkippedLogsAndRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.jsonl")
	if err := os.WriteFile(outside, []byte(`{"msg":"outside-secret"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "sym.jsonl")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "good.jsonl"), []byte(`{"msg":"hello"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	unreadable := filepath.Join(dir, "locked.jsonl")
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		if err := os.WriteFile(unreadable, []byte(`{"msg":"nope"}`+"\n"), 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(unreadable, 0o600) })
	}

	data, err := Build(Input{
		Version: "1.0.0",
		LogDir:  dir,
	})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	entries := make(map[string]string, len(zr.File))
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		entries[f.Name] = string(b)
	}
	if _, leaked := entries["logs/sym.jsonl"]; leaked {
		t.Fatal("symlink log entry must not be included")
	}
	if strings.Contains(entries[EntryManifest], "outside-secret") {
		t.Fatal("outside secret leaked into manifest")
	}
	var m Manifest
	if err := json.Unmarshal([]byte(entries[EntryManifest]), &m); err != nil {
		t.Fatalf("manifest unmarshal: %v", err)
	}
	joined := strings.Join(m.SkippedLogs, "\n")
	if !strings.Contains(joined, "sym.jsonl") {
		t.Fatalf("expected sym.jsonl in skipped_logs, got %v", m.SkippedLogs)
	}
	if runtime.GOOS != "windows" && os.Geteuid() != 0 && !strings.Contains(joined, "locked.jsonl") {
		t.Fatalf("expected locked.jsonl in skipped_logs, got %v", m.SkippedLogs)
	}
}
