// Package website defines the host format shared by website routing clients and the compiler.
package website

import "strings"

// ValidHost accepts canonical, lowercase ASCII DNS names with at least two
// labels. Callers may normalize a terminal dot and case before validation.
func ValidHost(host string) bool {
	if len(host) > 253 || !strings.Contains(host, ".") {
		return false
	}
	for {
		label, rest, more := strings.Cut(host, ".")
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		hasLetter := false
		for i := 0; i < len(label); i++ {
			c := label[i]
			switch {
			case c >= 'a' && c <= 'z':
				hasLetter = true
			case c >= '0' && c <= '9', c == '-':
			default:
				return false
			}
		}
		if !more {
			// Browsers treat a decimal or hexadecimal last label as an
			// IPv4 candidate, including abbreviated forms.
			return hasLetter && !(strings.HasPrefix(label, "0x") && strings.Trim(label[2:], "0123456789abcdef") == "")
		}
		host = rest
	}
}
