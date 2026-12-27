package website

import (
	"strings"
	"testing"
)

func TestNormalizeProcess(t *testing.T) {
	for raw, want := range map[string]string{
		" Code.EXE ": "code.exe", "Test.Client 2.exe": "test.client 2.exe",
		"助手.exe": "助手.exe", "COM10.exe": "com10.exe",
		strings.Repeat("a", 251) + ".exe": strings.Repeat("a", 251) + ".exe",
	} {
		if got := NormalizeProcess(raw); got != want {
			t.Errorf("%q normalized to %q, want %q", raw, got, want)
		}
	}
	for _, invalid := range []string{
		"", ".exe", "...exe", "name", "a.bat", "a.exe.bak", "name*.exe", "?.exe",
		"C:\\Tools\\Demo.exe", "../other.exe", "C:demo.exe", "https://private/a.exe",
		"con.exe", "LPT1.ext.exe", "COM².exe", "NUL .exe", "conout$.exe",
		"browser.exe,DIRECT,other.exe", "foo\n.exe", "\tfoo.exe", "a\u202eb.exe", "a\x00.exe", "\xff.exe",
		strings.Repeat("a", 252) + ".exe", strings.Repeat("🟠", 126) + ".exe",
	} {
		if got := NormalizeProcess(invalid); got != "" {
			t.Errorf("accepted %q as %q", invalid, got)
		}
	}
}

func TestSharedProcess(t *testing.T) {
	for _, raw := range []string{"Chrome.exe", "msedgewebview2.exe", "pwsh.exe", "node.exe", "python.exe", "svchost.exe"} {
		if !SharedProcess(raw) {
			t.Errorf("missing host warning for %q", raw)
		}
	}
	if SharedProcess("mychrome.exe") || SharedProcess("editor.exe") {
		t.Fatal("unexpected warning for unrelated process")
	}
}
