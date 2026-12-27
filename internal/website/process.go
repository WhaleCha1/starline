package website

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// NormalizeProcess accepts only a Windows executable basename. Do not strip a
// directory: converting a path to a name silently broadens the user's scope.
func NormalizeProcess(input string) string {
	if !utf8.ValidString(input) || strings.ContainsAny(input, "<>:\"/\\|?*,") {
		return ""
	}
	units := 0
	for _, r := range input {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return ""
		}
		units++
		if r > 0xffff {
			units++
		}
	}
	name := strings.ToLower(strings.TrimSpace(input))
	stem, ok := strings.CutSuffix(name, ".exe")
	if !ok || units > 255 || strings.Trim(stem, " .") == "" {
		return ""
	}
	device, _, _ := strings.Cut(stem, ".")
	device = strings.TrimRight(device, " ")
	switch device {
	case "con", "prn", "aux", "nul", "conin$", "conout$":
		return ""
	}
	if strings.HasPrefix(device, "com") || strings.HasPrefix(device, "lpt") {
		if d, n := utf8.DecodeRuneInString(device[3:]); n == len(device)-3 && strings.ContainsRune("123456789¹²³", d) {
			return ""
		}
	}
	return name
}

// SharedProcess flags common hosts for unrelated tabs, scripts and applications.
// Any executable name can be shared, so this is a warning, not an allowlist.
func SharedProcess(name string) bool {
	switch NormalizeProcess(name) {
	case "chrome.exe", "msedge.exe", "firefox.exe", "brave.exe", "opera.exe", "vivaldi.exe",
		"chromium.exe", "arc.exe", "msedgewebview2.exe", "electron.exe", "webviewhost.exe",
		"cmd.exe", "powershell.exe", "pwsh.exe", "bash.exe", "sh.exe", "wsl.exe", "windowsterminal.exe",
		"node.exe", "bun.exe", "deno.exe", "python.exe", "python3.exe", "pythonw.exe", "py.exe",
		"java.exe", "javaw.exe", "dotnet.exe", "ruby.exe", "php.exe", "perl.exe",
		"svchost.exe", "rundll32.exe", "wscript.exe", "cscript.exe", "explorer.exe":
		return true
	}
	return false
}
