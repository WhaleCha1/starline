package svcproto

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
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
	for _, ok := range []string{"1.19.3", "v1.19.35", "2.0.0-alpha.1", "1.2.3+build.4", "V1.2.3-alpha.01+build.42"} {
		if err := ValidateSemver(ok); err != nil {
			t.Fatalf("ValidateSemver(%q) unexpected error: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "https://example.com/1.0.0", "../1.0.0", "1.0.0;calc", "latest", "01.2.3", "1.2", "1.2.3-alpha..1", "1.2.3\n", "18446744073709551616.2.3"} {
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

	// ForceTUN=true with AllowTUN=true enables tun, fills Windows defaults, and injects minimal DNS.
	tr := true
	out2, warns2, err := SanitizeYAML([]byte("mixed-port: 7897\n"), SanitizeOptions{RunDir: runDir, AllowTUN: true, ForceTUN: &tr})
	if err != nil {
		t.Fatalf("expected ForceTUN=true to pass: %v", err)
	}
	var doc2 map[string]any
	if err := yaml.Unmarshal(out2, &doc2); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	tun2 := doc2["tun"].(map[string]any)
	if tun2["enable"] != true || tun2["stack"] != "mixed" || tun2["auto-route"] != true || tun2["auto-detect-interface"] != true {
		t.Fatalf("expected Windows TUN defaults, got %#v", tun2)
	}
	hijack, ok := tun2["dns-hijack"].([]any)
	if !ok || len(hijack) != 2 || hijack[0] != "any:53" || hijack[1] != "tcp://any:53" {
		t.Fatalf("expected default dns-hijack [any:53 tcp://any:53], got %#v", tun2["dns-hijack"])
	}
	dns2 := doc2["dns"].(map[string]any)
	if dns2["enable"] != true || dns2["enhanced-mode"] != "fake-ip" || dns2["fake-ip-range"] != "198.18.0.1/16" {
		t.Fatalf("expected minimal default dns block, got %#v", dns2)
	}
	ns2, ok := dns2["nameserver"].([]any)
	if !ok || len(ns2) != 2 || ns2[0] != "223.5.5.5" || ns2[1] != "119.29.29.29" {
		t.Fatalf("expected default nameservers, got %#v", dns2["nameserver"])
	}
	if len(warns2) == 0 {
		t.Fatal("expected warning for injected default dns")
	}
}

func TestSanitizeYAMLTUNPreservesCustomDNSAndTUNFields(t *testing.T) {
	runDir := t.TempDir()
	tr := true

	// Existing dns.enable: true and valid custom tun fields must NOT be overwritten.
	raw := []byte(`
mixed-port: 7897
tun:
  enable: false
  stack: gvisor
  auto-route: false
  dns-hijack:
    - 198.18.0.2:53
dns:
  enable: true
  enhanced-mode: redir-host
  nameserver:
    - https://dns.quad9.net/dns-query
  fallback:
    - https://1.1.1.1/dns-query
`)
	out, _, err := SanitizeYAML(raw, SanitizeOptions{RunDir: runDir, AllowTUN: true, ForceTUN: &tr})
	if err != nil {
		t.Fatalf("SanitizeYAML failed: %v", err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	tun := doc["tun"].(map[string]any)
	if tun["enable"] != true {
		t.Fatalf("expected ForceTUN to enable tun")
	}
	if tun["stack"] != "gvisor" || tun["auto-route"] != false {
		t.Fatalf("expected custom tun fields preserved, got %#v", tun)
	}
	if tun["auto-detect-interface"] != true {
		t.Fatalf("expected missing auto-detect-interface filled true, got %#v", tun)
	}
	hijack := tun["dns-hijack"].([]any)
	if len(hijack) != 1 || hijack[0] != "198.18.0.2:53" {
		t.Fatalf("expected custom dns-hijack preserved, got %#v", hijack)
	}
	dns := doc["dns"].(map[string]any)
	if dns["enable"] != true || dns["enhanced-mode"] != "redir-host" {
		t.Fatalf("expected custom dns preserved, got %#v", dns)
	}
	if _, hasFakeIP := dns["fake-ip-range"]; hasFakeIP {
		t.Fatalf("must not inject fake-ip-range into enabled custom dns: %#v", dns)
	}
	ns := dns["nameserver"].([]any)
	if len(ns) != 1 || ns[0] != "https://dns.quad9.net/dns-query" {
		t.Fatalf("expected custom nameserver preserved, got %#v", ns)
	}

	// dns.enable: false gets safely enabled with minimal defaults.
	rawDisabledDNS := []byte(`
mixed-port: 7897
dns:
  enable: false
`)
	outDisabled, _, err := SanitizeYAML(rawDisabledDNS, SanitizeOptions{RunDir: runDir, AllowTUN: true, ForceTUN: &tr})
	if err != nil {
		t.Fatalf("SanitizeYAML disabled dns failed: %v", err)
	}
	var docDisabled map[string]any
	if err := yaml.Unmarshal(outDisabled, &docDisabled); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	dnsDisabled := docDisabled["dns"].(map[string]any)
	if dnsDisabled["enable"] != true || dnsDisabled["enhanced-mode"] != "fake-ip" || dnsDisabled["fake-ip-range"] != "198.18.0.1/16" {
		t.Fatalf("expected disabled dns safely populated, got %#v", dnsDisabled)
	}
	nsDisabled := dnsDisabled["nameserver"].([]any)
	if len(nsDisabled) != 2 || nsDisabled[0] != "223.5.5.5" {
		t.Fatalf("expected default nameservers filled, got %#v", nsDisabled)
	}

	// Dangerous fields and path traversal must still be rejected with ForceTUN=true.
	badTraversal := []byte("rule-providers:\n  x:\n    type: file\n    path: ../escape.yaml\n")
	if _, _, err := SanitizeYAML(badTraversal, SanitizeOptions{RunDir: runDir, AllowTUN: true, ForceTUN: &tr}); err == nil {
		t.Fatal("expected traversal YAML rejected even with ForceTUN=true")
	}
	badTUNKey := []byte("tun:\n  enable: true\n  file-descriptor: 9\n")
	if _, _, err := SanitizeYAML(badTUNKey, SanitizeOptions{RunDir: runDir, AllowTUN: true, ForceTUN: &tr}); err == nil {
		t.Fatal("expected disallowed tun key rejected even with ForceTUN=true")
	}
}

func TestSanitizeYAMLAllowsProxyTransportPathsWhileBlockingFilesystemTraversal(t *testing.T) {
	runDir := t.TempDir()
	raw := []byte(`
mixed-port: 7897
proxies:
  - name: ws-node
    type: vmess
    server: 198.51.100.1
    port: 443
    uuid: 00000000-0000-0000-0000-000000000001
    alterId: 0
    cipher: auto
    network: ws
    ws-opts:
      path: "/"
      headers:
        Host: example.com
  - name: http-node
    type: vmess
    server: 198.51.100.2
    port: 80
    uuid: 00000000-0000-0000-0000-000000000002
    alterId: 0
    cipher: auto
    network: http
    http-opts:
      path:
        - "/"
        - "/api/v1"
  - name: h2-node
    type: vless
    server: 198.51.100.3
    port: 443
    uuid: 00000000-0000-0000-0000-000000000003
    network: h2
    h2-opts:
      path: "/h2ray"
rule-providers:
  safe_rules:
    type: http
    behavior: domain
    url: https://example.com/rules.yaml
    path: ./rules/safe.yaml
`)
	out, _, err := SanitizeYAML(raw, SanitizeOptions{RunDir: runDir})
	if err != nil {
		t.Fatalf("expected valid ws/http/h2 transport paths to pass SanitizeYAML, got: %v", err)
	}
	if !strings.Contains(string(out), "path: /") || !strings.Contains(string(out), "/h2ray") {
		t.Fatalf("expected proxy transport paths preserved in sanitized YAML:\n%s", string(out))
	}

	// Control characters in transport path must still be rejected.
	badCtrl := []byte("proxies:\n  - name: bad\n    type: vmess\n    ws-opts:\n      path: \"/ws\\x00bad\"\n")
	if _, _, err := SanitizeYAML(badCtrl, SanitizeOptions{RunDir: runDir}); err == nil {
		t.Fatal("expected null byte in ws-opts.path to be rejected")
	}

	// Absolute filesystem path in rule-providers must still be rejected.
	badProvider := []byte("rule-providers:\n  evil:\n    type: file\n    path: /etc/passwd\n")
	if _, _, err := SanitizeYAML(badProvider, SanitizeOptions{RunDir: runDir}); err == nil {
		t.Fatal("expected absolute path in rule-providers to be rejected")
	}
}

func TestSanitizeYAMLRejectsAliasBombsAndExcessiveStructure(t *testing.T) {
	runDir := t.TempDir()

	// 1. Exponential billion-laughs alias bomb (< 1 KiB).
	var bomb strings.Builder
	bomb.WriteString("a0: &a0 [x, x]\n")
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&bomb, "a%d: &a%d [*a%d, *a%d]\n", i, i, i-1, i-1)
	}
	if _, _, err := SanitizeYAML([]byte(bomb.String()), SanitizeOptions{RunDir: runDir}); err == nil || !strings.Contains(err.Error(), CodeSanitizeRejected) {
		t.Fatalf("expected sanitize_rejected for exponential alias bomb, got: %v", err)
	}

	// 2. Recursive/cyclic alias.
	cyclic := []byte("a: &a [*a]\n")
	if _, _, err := SanitizeYAML(cyclic, SanitizeOptions{RunDir: runDir}); err == nil || !strings.Contains(err.Error(), CodeSanitizeRejected) {
		t.Fatalf("expected sanitize_rejected for recursive alias, got: %v", err)
	}

	// 3. Merge-key exponential bomb.
	var mergeBomb strings.Builder
	mergeBomb.WriteString("m0: &m0\n  x: 1\n  y: 2\n")
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&mergeBomb, "m%d: &m%d\n  <<: [*m%d, *m%d]\n", i, i, i-1, i-1)
	}
	if _, _, err := SanitizeYAML([]byte(mergeBomb.String()), SanitizeOptions{RunDir: runDir}); err == nil || !strings.Contains(err.Error(), CodeSanitizeRejected) {
		t.Fatalf("expected sanitize_rejected for merge-key alias bomb, got: %v", err)
	}

	// 4. Excessive alias count (> maxYAMLAliases).
	var manyAliases strings.Builder
	manyAliases.WriteString("base: &base 1\nitems:\n")
	for i := 0; i <= maxYAMLAliases; i++ {
		manyAliases.WriteString("  - *base\n")
	}
	if _, _, err := SanitizeYAML([]byte(manyAliases.String()), SanitizeOptions{RunDir: runDir}); err == nil || !strings.Contains(err.Error(), CodeSanitizeRejected) {
		t.Fatalf("expected sanitize_rejected for excessive alias count, got: %v", err)
	}

	// 5. Deep nesting (> maxYAMLDepth).
	deep := strings.Repeat("[", maxYAMLDepth+1) + "1" + strings.Repeat("]", maxYAMLDepth+1)
	deepYAML := []byte("root: " + deep + "\n")
	if _, _, err := SanitizeYAML(deepYAML, SanitizeOptions{RunDir: runDir}); err == nil || !strings.Contains(err.Error(), CodeSanitizeRejected) {
		t.Fatalf("expected sanitize_rejected for deep nesting, got: %v", err)
	}

	// 6. Excessive raw AST node count (> maxYAMLNodes).
	var hugeAST strings.Builder
	hugeAST.WriteString("items:\n")
	for i := 0; i < maxYAMLNodes+1; i++ {
		hugeAST.WriteString("  - 1\n")
	}
	if _, _, err := SanitizeYAML([]byte(hugeAST.String()), SanitizeOptions{RunDir: runDir}); err == nil || !strings.Contains(err.Error(), CodeSanitizeRejected) {
		t.Fatalf("expected sanitize_rejected for excessive AST node count, got: %v", err)
	}

	// 7. Legitimate anchor reuse still passes.
	validAnchored := []byte(`
proxy-groups:
  - name: G1
    type: select
    proxies: &shared
      - DIRECT
      - REJECT
  - name: G2
    type: select
    proxies: *shared
`)
	if _, _, err := SanitizeYAML(validAnchored, SanitizeOptions{RunDir: runDir}); err != nil {
		t.Fatalf("expected legitimate anchored YAML to pass, got: %v", err)
	}
}

func TestSanitizeYAMLWindowsInterfaceNames(t *testing.T) {
	runDir := t.TempDir()

	validIfaces := []string{
		"Ethernet 2",
		"Local Area Connection",
		"本地连接",
		"WLAN",
		"以太网 2",
		"eth_0-1.test",
		strings.Repeat("网", 64),
	}
	for _, name := range validIfaces {
		t.Run("accept/"+name, func(t *testing.T) {
			raw := fmt.Sprintf("tun:\n  enable: true\n  device: %q\n  include-interface:\n    - %q\n  exclude-interface:\n    - %q\n", name, name, name)
			if _, _, err := SanitizeYAML([]byte(raw), SanitizeOptions{RunDir: runDir, AllowTUN: true}); err != nil {
				t.Fatalf("expected interface name %q to be accepted, got: %v", name, err)
			}
		})
	}

	invalidIfaces := []struct {
		label string
		name  string
	}{
		{"empty", ""},
		{"leading space", " Ethernet 2"},
		{"trailing space", "Ethernet 2 "},
		{"semicolon", "eth;id"},
		{"pipe", "eth|cat"},
		{"ampersand", "eth&whoami"},
		{"backtick", "eth`id`"},
		{"dollar", "eth$PATH"},
		{"angle lt", "eth<in"},
		{"angle gt", "eth>out"},
		{"tab", "eth\t0"},
		{"newline", "eth\n0"},
		{"null byte", "eth\x000"},
		{"too long ascii", strings.Repeat("a", 65)},
		{"too long unicode", strings.Repeat("网", 65)},
	}
	for _, tc := range invalidIfaces {
		t.Run("reject/"+tc.label, func(t *testing.T) {
			rawDev := fmt.Sprintf("tun:\n  enable: true\n  device: %q\n", tc.name)
			if _, _, err := SanitizeYAML([]byte(rawDev), SanitizeOptions{RunDir: runDir, AllowTUN: true}); err == nil {
				t.Fatalf("expected tun.device %q to be rejected", tc.name)
			}
			rawInc := fmt.Sprintf("tun:\n  enable: true\n  include-interface:\n    - %q\n", tc.name)
			if _, _, err := SanitizeYAML([]byte(rawInc), SanitizeOptions{RunDir: runDir, AllowTUN: true}); err == nil {
				t.Fatalf("expected tun.include-interface %q to be rejected", tc.name)
			}
		})
	}
}

func TestSanitizeYAMLExtraTransportPathsAndFileProviderEmptyURL(t *testing.T) {
	runDir := t.TempDir()
	raw := []byte(`
proxies:
  - name: httpupgrade-node
    type: vless
    server: 198.51.100.10
    port: 443
    uuid: 00000000-0000-0000-0000-000000000004
    httpupgrade-opts:
      path: "/upgrade"
  - name: splithttp-node
    type: vless
    server: 198.51.100.11
    port: 443
    uuid: 00000000-0000-0000-0000-000000000005
    splithttp-opts:
      path: "/split"
  - name: meek-node
    type: vmess
    server: 198.51.100.12
    port: 443
    uuid: 00000000-0000-0000-0000-000000000006
    meek-opts:
      path: "/meek"
rule-providers:
  local_rules:
    type: file
    behavior: classical
    url: ""
    path: ./rules/local.yaml
proxy-providers:
  local_proxies:
    type: file
    url: ""
    path: ./providers/local.yaml
`)
	if _, _, err := SanitizeYAML(raw, SanitizeOptions{RunDir: runDir}); err != nil {
		t.Fatalf("expected httpupgrade/splithttp/meek paths and file provider empty url to pass, got: %v", err)
	}

	// Control char in newly added transport path must still be rejected.
	badCtrl := []byte("proxies:\n  - name: bad\n    type: vless\n    splithttp-opts:\n      path: \"/s\\nidx\"\n")
	if _, _, err := SanitizeYAML(badCtrl, SanitizeOptions{RunDir: runDir}); err == nil {
		t.Fatal("expected control character in splithttp-opts.path to be rejected")
	}

	// type: http with empty url must still be rejected.
	badHTTP := []byte("rule-providers:\n  r:\n    type: http\n    url: \"\"\n    path: rules/r.yaml\n")
	if _, _, err := SanitizeYAML(badHTTP, SanitizeOptions{RunDir: runDir}); err == nil {
		t.Fatal("expected empty url on type: http provider to be rejected")
	}

	// type: file with disallowed file:// url must still be rejected.
	badFileScheme := []byte("rule-providers:\n  r:\n    type: file\n    url: file:///etc/passwd\n    path: rules/r.yaml\n")
	if _, _, err := SanitizeYAML(badFileScheme, SanitizeOptions{RunDir: runDir}); err == nil {
		t.Fatal("expected file:// url on type: file provider to be rejected")
	}
}

func TestSanitizeYAMLMetaTUNRoutingFields(t *testing.T) {
	runDir := t.TempDir()
	raw := []byte(`
tun:
  enable: true
  stack: mixed
  route-address:
    - 0.0.0.0/1
    - 128.0.0.0/1
  inet4-route-address:
    - 10.0.0.0/8
  inet6-route-address:
    - "::/1"
  route-address-set:
    - cn_ip
  route-exclude-address-set:
    - lan_cidr
  disable-icmp-forwarding: true
`)
	if _, _, err := SanitizeYAML(raw, SanitizeOptions{RunDir: runDir, AllowTUN: true}); err != nil {
		t.Fatalf("expected Mihomo Meta tun routing fields to pass, got: %v", err)
	}

	// Invalid CIDR in route-address must be rejected.
	badCIDR := []byte("tun:\n  enable: true\n  route-address:\n    - not-a-cidr\n")
	if _, _, err := SanitizeYAML(badCIDR, SanitizeOptions{RunDir: runDir, AllowTUN: true}); err == nil {
		t.Fatal("expected invalid CIDR in tun.route-address to be rejected")
	}

	// Non-bool disable-icmp-forwarding must be rejected.
	badICMP := []byte("tun:\n  enable: true\n  disable-icmp-forwarding: 'yes'\n")
	if _, _, err := SanitizeYAML(badICMP, SanitizeOptions{RunDir: runDir, AllowTUN: true}); err == nil {
		t.Fatal("expected non-bool tun.disable-icmp-forwarding to be rejected")
	}

	// Empty / control-char entry in route-address-set must be rejected.
	badSet := []byte("tun:\n  enable: true\n  route-address-set:\n    - ' '\n")
	if _, _, err := SanitizeYAML(badSet, SanitizeOptions{RunDir: runDir, AllowTUN: true}); err == nil {
		t.Fatal("expected empty entry in tun.route-address-set to be rejected")
	}

	// file-descriptor must remain strictly rejected.
	badFD := []byte("tun:\n  enable: true\n  file-descriptor: 42\n")
	if _, _, err := SanitizeYAML(badFD, SanitizeOptions{RunDir: runDir, AllowTUN: true}); err == nil {
		t.Fatal("expected tun.file-descriptor to remain rejected")
	}
}

func TestSanitizeYAMLReservedWinDeviceTrailingSpacesAndDots(t *testing.T) {
	runDir := t.TempDir()
	for _, p := range []string{"CON ", "NUL.", "providers/CON .yaml", "providers/COM1   .txt", "providers/NUL..yaml"} {
		t.Run(p, func(t *testing.T) {
			raw := fmt.Sprintf("rule-providers:\n  bad:\n    type: file\n    path: %q\n", p)
			if _, _, err := SanitizeYAML([]byte(raw), SanitizeOptions{RunDir: runDir}); err == nil {
				t.Fatalf("expected reserved DOS device path %q to be rejected", p)
			}
		})
	}

	// Non-reserved similar filename remains allowed.
	okRaw := []byte("rule-providers:\n  ok:\n    type: file\n    path: providers/console.yaml\n")
	if _, _, err := SanitizeYAML(okRaw, SanitizeOptions{RunDir: runDir}); err != nil {
		t.Fatalf("expected providers/console.yaml to be allowed, got: %v", err)
	}
}

func TestSanitizeYAMLWave1Hardening(t *testing.T) {
	runDir := t.TempDir()

	// geox-url is stripped, allow-lan clamped false, non-loopback bind-address clamped to 127.0.0.1.
	raw := []byte(`
allow-lan: true
bind-address: "*"
geox-url:
  geoip: "http://169.254.169.254/geoip.dat"
proxies:
  - name: wg1
    type: wireguard
    private-key: "YWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWE="
tls:
  certificate: "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----"
`)
	out, warnings, err := SanitizeYAML(raw, SanitizeOptions{RunDir: runDir})
	if err != nil {
		t.Fatalf("expected valid clamped YAML, got error: %v", err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("unmarshal sanitized output: %v", err)
	}
	if _, exists := doc["geox-url"]; exists {
		t.Fatalf("expected geox-url to be stripped, got %v", doc["geox-url"])
	}
	if doc["allow-lan"] != false {
		t.Fatalf("expected allow-lan=false, got %v", doc["allow-lan"])
	}
	if doc["bind-address"] != "127.0.0.1" {
		t.Fatalf("expected bind-address=127.0.0.1, got %v", doc["bind-address"])
	}
	if len(warnings) < 3 {
		t.Fatalf("expected warnings for stripped/clamped keys, got %v", warnings)
	}

	// TLS cert/key traversal must be rejected.
	for _, bad := range []string{
		"tls:\n  certificate: ../../etc/ssl/cert.pem\n",
		"tls:\n  private-key: /etc/shadow\n",
		"listeners:\n  - name: l1\n    type: http\n    certificate: C:\\Windows\\win.ini\n",
		"rule-providers:\n  bad:\n    type: http\n    url: http://127.0.0.1:8080/rules.yaml\n    path: rules/a.yaml\n",
		"proxy-providers:\n  bad:\n    type: http\n    url: http://169.254.169.254/latest/meta-data\n    path: proxies/a.yaml\n",
		"proxy-providers:\n  bad2:\n    type: http\n    url: https://metadata.google.internal/computeMetadata/v1/\n    path: proxies/a.yaml\n",
		"proxy-providers:\n  bad3:\n    type: http\n    url: http://[64:ff9b::127.0.0.1]/sub\n    path: proxies/a.yaml\n",
	} {
		if _, _, err := SanitizeYAML([]byte(bad), SanitizeOptions{RunDir: runDir}); err == nil {
			t.Errorf("expected YAML to be rejected:\n%s", bad)
		}
	}
}
