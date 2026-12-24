package svcproto

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestAllowedMethodsWhitelist(t *testing.T) {
	allowed := []string{
		MethodStatus, MethodStart, MethodStop, MethodReload,
		MethodSetTUN, MethodUpgradeKernel, MethodUWPExempt,
	}
	for _, m := range allowed {
		if !IsAllowedMethod(m) {
			t.Fatalf("expected method %q to be allowed", m)
		}
		if err := ValidateRequest(Request{ID: "1", Method: m}); err != nil {
			t.Fatalf("ValidateRequest(%q) failed: %v", m, err)
		}
	}

	denied := []string{"exec", "run_script", "shell", "install", "uninstall", "download", "", "STATUS"}
	for _, m := range denied {
		if IsAllowedMethod(m) {
			t.Fatalf("expected method %q to be denied", m)
		}
		err := ValidateRequest(Request{ID: "1", Method: m})
		if !errors.Is(err, ErrUnauthorizedMethod) {
			t.Fatalf("ValidateRequest(%q): expected ErrUnauthorizedMethod, got %v", m, err)
		}
	}
}

func TestDecodeStrictRejectsArbitraryFields(t *testing.T) {
	var p StartParams
	err := DecodeStrict(json.RawMessage(`{"exe_path":"C:\\evil.exe"}`), &p)
	if err == nil {
		t.Fatal("expected error for unknown exe_path field")
	}
	var up UpgradeKernelParams
	err = DecodeStrict(json.RawMessage(`{"version":"1.2.3","url":"https://evil.invalid/x.exe"}`), &up)
	if err == nil {
		t.Fatal("expected error for unknown url field in UpgradeKernelParams")
	}
}

func TestFrameSizeLimit(t *testing.T) {
	var buf bytes.Buffer
	oversized := Request{ID: "big", Method: MethodReload, Params: json.RawMessage(`"` + strings.Repeat("a", MaxFrameBytes) + `"`)}
	if err := WriteFrame(&buf, oversized); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("WriteFrame: expected ErrFrameTooLarge, got %v", err)
	}

	// Reader must fail closed even without newline delimiter.
	raw := bytes.Repeat([]byte("x"), 200)
	if _, err := ReadFrame(bytes.NewReader(raw), 100); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("ReadFrame: expected ErrFrameTooLarge, got %v", err)
	}

	// Round-trip normal frame.
	buf.Reset()
	req := Request{ID: "ok-1", Method: MethodStatus}
	if err := WriteFrame(&buf, req); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	line, err := ReadFrame(&buf, MaxFrameBytes)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	var got Request
	if err := json.Unmarshal(line, &got); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if got.ID != req.ID || got.Method != req.Method {
		t.Fatalf("unexpected frame round-trip: %+v", got)
	}
}

func TestValidateSemverAndPFN(t *testing.T) {
	for _, ok := range []string{"1.19.3", "v1.19.35", "2.0.0-alpha.1", "1.2.3+build.4"} {
		if err := ValidateSemver(ok); err != nil {
			t.Fatalf("ValidateSemver(%q) unexpected error: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "https://example.com/1.0.0", "../1.0.0", "1.0.0;calc", "latest", "01.2.3"} {
		if err := ValidateSemver(bad); err == nil {
			t.Fatalf("ValidateSemver(%q) expected error", bad)
		}
	}
	if err := ValidatePackageFamilyName("Microsoft.WindowsStore_8wekyb3d8bbwe"); err != nil {
		t.Fatalf("valid PFN failed: %v", err)
	}
	for _, bad := range []string{"", "pkg;whoami", `pkg\..\x`, "a b", "pkg&calc"} {
		if err := ValidatePackageFamilyName(bad); err == nil {
			t.Fatalf("ValidatePackageFamilyName(%q) expected error", bad)
		}
	}
}

func TestSanitizeYAMLStripsDangerousFieldsAndLocksController(t *testing.T) {
	raw := []byte(`
mixed-port: 7897
external-controller: 0.0.0.0:9999
external-controller-unix: /tmp/evil.sock
external-controller-pipe: \\.\pipe\evil
external-ui: C:\evil\ui
external-ui-url: https://evil.example/ui.zip
external-ui-name: evil
secret: caller-weak-secret
script:
  code: |
    function main(c) { return c; }
scripts:
  shortcuts:
    a: "true"
proxies:
  - name: node-a
    type: ss
    server: 198.51.100.10
    port: 443
    cipher: aes-256-gcm
    password: dummy-password
    script: "should-be-stripped"
`)
	out, secret, warnings, err := SanitizeYAMLWithSecret(raw, SanitizeOptions{
		RunDir:         t.TempDir(),
		ControllerPort: 19097,
		AllowTUN:       false,
	})
	if err != nil {
		t.Fatalf("SanitizeYAMLWithSecret failed: %v", err)
	}
	if len(secret) != 64 {
		t.Fatalf("expected 64-hex-char 32B secret, got len=%d", len(secret))
	}
	if secret == "caller-weak-secret" {
		t.Fatal("service must regenerate secret rather than trusting caller secret")
	}

	var doc map[string]any
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("re-parse sanitized YAML: %v", err)
	}
	for _, banned := range []string{
		"script", "scripts", "external-ui", "external-ui-url", "external-ui-name",
		"external-controller-unix", "external-controller-pipe",
	} {
		if _, exists := doc[banned]; exists {
			t.Fatalf("expected key %q to be stripped", banned)
		}
	}
	if got := doc["external-controller"]; got != "127.0.0.1:19097" {
		t.Fatalf("expected external-controller locked to 127.0.0.1:19097, got %v", got)
	}
	if got := doc["secret"]; got != secret {
		t.Fatalf("expected secret field to match returned secret")
	}
	proxies := doc["proxies"].([]any)
	p0 := proxies[0].(map[string]any)
	if _, exists := p0["script"]; exists {
		t.Fatal("expected nested script key to be stripped")
	}
	if len(warnings) == 0 {
		t.Fatal("expected warnings about stripped fields")
	}
}

func TestSanitizeYAMLBlocksPathTraversalAndUnsafePaths(t *testing.T) {
	runDir := t.TempDir()
	cases := []struct {
		name string
		path string
	}{
		{"parent traversal", "../secret.yaml"},
		{"nested traversal", "providers/../../windows/system32/x.yaml"},
		{"backslash traversal", `providers\..\..\evil.yaml`},
		{"windows drive", `C:\Windows\System32\drivers\etc\hosts`},
		{"drive relative", `C:evil.yaml`},
		{"unc backslash", `\\server\share\rules.yaml`},
		{"unc slash", `//server/share/rules.yaml`},
		{"device path", `\\.\pipe\starline-svc`},
		{"extended device path", `\\?\C:\foo\bar.yaml`},
		{"unix absolute", `/etc/passwd`},
		{"win root", `\Windows\win.ini`},
		{"reserved device", `providers/CON.yaml`},
		{"ads colon", `providers/rules.yaml:evil`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte("rule-providers:\n  bad:\n    type: file\n    behavior: classical\n    path: '" + tc.path + "'\n")
			_, _, err := SanitizeYAML(raw, SanitizeOptions{RunDir: runDir})
			if err == nil {
				t.Fatalf("expected error for unsafe path %q", tc.path)
			}
		})
	}

	// Valid relative path inside runDir must succeed and normalize separators.
	valid := []byte("rule-providers:\n  good:\n    type: file\n    behavior: classical\n    path: 'providers\\rules.yaml'\n")
	out, _, err := SanitizeYAML(valid, SanitizeOptions{RunDir: runDir})
	if err != nil {
		t.Fatalf("expected safe relative path to succeed, got %v", err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	rp := doc["rule-providers"].(map[string]any)["good"].(map[string]any)
	if rp["path"] != "providers/rules.yaml" {
		t.Fatalf("expected normalized path providers/rules.yaml, got %v", rp["path"])
	}
}

func TestSanitizeYAMLBlocksSymlinkEscape(t *testing.T) {
	runDir := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "outside.yaml")
	if err := os.WriteFile(target, []byte("payload: []\n"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	linkPath := filepath.Join(runDir, "link.yaml")
	if err := os.Symlink(target, linkPath); err != nil {
		t.Skipf("symlink creation not permitted in this environment: %v", err)
	}

	raw := []byte("rule-providers:\n  sym:\n    type: file\n    behavior: classical\n    path: link.yaml\n")
	if _, _, err := SanitizeYAML(raw, SanitizeOptions{RunDir: runDir}); err == nil {
		t.Fatal("expected symlink path inside runDir to be rejected")
	}
}

func TestSanitizeYAMLTUNValidation(t *testing.T) {
	runDir := t.TempDir()

	// Non-bool enable rejected.
	if _, _, err := SanitizeYAML([]byte("tun:\n  enable: 'yes'\n"), SanitizeOptions{RunDir: runDir, AllowTUN: true}); err == nil {
		t.Fatal("expected error for non-bool tun.enable")
	}
	// Disallowed tun key rejected.
	if _, _, err := SanitizeYAML([]byte("tun:\n  enable: true\n  file-descriptor: 42\n"), SanitizeOptions{RunDir: runDir, AllowTUN: true}); err == nil {
		t.Fatal("expected error for disallowed tun key")
	}
	// Invalid stack rejected.
	if _, _, err := SanitizeYAML([]byte("tun:\n  enable: true\n  stack: evil\n"), SanitizeOptions{RunDir: runDir, AllowTUN: true}); err == nil {
		t.Fatal("expected error for invalid tun.stack")
	}
	// Allowed tun fields pass and are clamped when AllowTUN=false.
	valid := []byte(`
tun:
  enable: true
  stack: mixed
  auto-route: true
  auto-detect-interface: true
  dns-hijack:
    - any:53
`)
	out, warns, err := SanitizeYAML(valid, SanitizeOptions{RunDir: runDir, AllowTUN: false})
	if err != nil {
		t.Fatalf("expected valid tun block to pass: %v", err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if doc["tun"].(map[string]any)["enable"] != false {
		t.Fatal("expected tun.enable clamped to false when AllowTUN=false")
	}
	if len(warns) == 0 {
		t.Fatal("expected clamp warning")
	}

	// ForceTUN=true with AllowTUN=true enables tun.
	tr := true
	out2, _, err := SanitizeYAML([]byte("mixed-port: 7897\n"), SanitizeOptions{RunDir: runDir, AllowTUN: true, ForceTUN: &tr})
	if err != nil {
		t.Fatalf("expected ForceTUN=true to pass: %v", err)
	}
	var doc2 map[string]any
	if err := yaml.Unmarshal(out2, &doc2); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if doc2["tun"].(map[string]any)["enable"] != true {
		t.Fatal("expected tun.enable=true when AllowTUN=true and ForceTUN=true")
	}
}
