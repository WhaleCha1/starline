package redact

import (
	"net"
	"regexp"
	"sort"
	"strings"
	"sync"
)

var (
	reURLUserinfo   = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^\s/@"'<>?#]+@)`)
	reURLQuery      = regexp.MustCompile(`(https?://[^\s"'?]+)\?[^\s"'\)\]]+`)
	reProxyURIQuery = regexp.MustCompile(`(?i)((?:vless|vmess|trojan|ssr?|hysteria2?|hy2|tuic|wireguard|wg|socks5?|anytls|snell)://[^\s"'?]+)\?[^\s"'\)\]]+`)
	reSubPath       = regexp.MustCompile(`(?i)(/sub(?:scription)?/)[^/\s?#"'&)}\]]{8,}`)
	reSubNamed      = regexp.MustCompile(`(?i)(/sub(?:scription)?[-_])[^/\s?#"'&)}\].,;]{8,}`)
	reQuerySecret   = regexp.MustCompile(`(?i)([?&](?:token|auth|auth[-_]?str|key|api[-_]?key|access[-_]?token|secret|password|passwd|obfs[-_]?password|sig|signature|pbk|psk|sid|short[-_]?id|private[-_]?key)=)[^&\s"'#)\]]+`)
	reBearer        = regexp.MustCompile(`(?i)\bbearer\s+[^\s"',;}\]]+`)
	reBasicAuth     = regexp.MustCompile(`(?i)(\bauthorization["']?\s*[:=]\s*["']?basic\s+)[^\s"',;}\]]+`)
	reCookieHeader  = regexp.MustCompile(`(?i)(\b(?:set-)?cookie["']?\s*[:=]\s*)(?:"[^"]*"|'[^']*'|[^\r\n"'|}]+)`)
	reKVSecret      = regexp.MustCompile(`(?i)(["']?(?:secret|token|password|passwd|auth|auth[-_]?str|api[-_]?key|access[-_]?key|private[-_]?key|client[-_]?secret|obfs[-_]?password|short[-_]?id|pbk|psk|uuid|starline_sid|x-starline-csrf)["']?\s*[:=]\s*)(?:"[^"]*"|'[^']*'|\[REDACTED\]|[^\s"',;&}\]]+)`)
	reRawAuthHeader = regexp.MustCompile(`(?i)(\bauthorization["']?\s*[:=]\s*["']?)([^\s"',;&}\]]+)`)
	reIPv4          = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	reIPv6Cand      = regexp.MustCompile(`(?i)(?:[0-9a-f]{0,4}:){2,7}[0-9a-f]{0,4}(?:\.\d{1,3}){0,3}`)
	fakeIPv4Net     = &net.IPNet{IP: net.IPv4(198, 18, 0, 0), Mask: net.CIDRMask(16, 32)}

	relayMu       sync.RWMutex
	relayGroups   map[string]struct{}
	relayKeywords []string

	blacklistMu sync.RWMutex
	blacklistRe *regexp.Regexp
	blacklistN  int
)

// SetRelayGroups configures exact policy group names (typically derived structurally
// from dialer-proxy targets) whose connection destination IPs must be redacted.
func SetRelayGroups(groups []string) {
	set := make(map[string]struct{}, len(groups))
	for _, g := range groups {
		v := strings.ToLower(strings.TrimSpace(g))
		if v != "" {
			set[v] = struct{}{}
		}
	}
	relayMu.Lock()
	relayGroups = set
	relayMu.Unlock()
}

// SetRelayKeywords configures optional substring markers (from profile classification)
// that trigger destination IP redaction when present in a connection's proxy chain.
func SetRelayKeywords(keywords []string) {
	cleaned := make([]string, 0, len(keywords))
	for _, kw := range keywords {
		v := strings.ToLower(strings.TrimSpace(kw))
		if v != "" {
			cleaned = append(cleaned, v)
		}
	}
	relayMu.Lock()
	relayKeywords = cleaned
	relayMu.Unlock()
}

const (
	maxBlacklistEntries      = 2048
	maxBlacklistEntryBytes   = 4096
	maxBlacklistPatternBytes = 64 << 10 // 64 KiB cap on quoted alternation regex body
)

// SetBlacklist updates the in-memory secret/host redaction list.
// Entries are never persisted, logged, or returned. Entry count, per-entry size,
// and total compiled pattern size are bounded to prevent regex bloat DoS.
func SetBlacklist(entries []string) {
	seen := make(map[string]struct{})
	cleaned := make([]string, 0, min(len(entries), maxBlacklistEntries))
	for _, raw := range entries {
		v := strings.TrimSpace(raw)
		if len(v) < 4 || len(v) > maxBlacklistEntryBytes {
			continue
		}
		lower := strings.ToLower(v)
		switch lower {
		case "localhost", "127.0.0.1", "0.0.0.0", "null", "true", "false":
			continue
		}
		if _, ok := seen[lower]; ok {
			continue
		}
		seen[lower] = struct{}{}
		cleaned = append(cleaned, v)
	}
	sort.Slice(cleaned, func(i, j int) bool {
		if len(cleaned[i]) != len(cleaned[j]) {
			return len(cleaned[i]) > len(cleaned[j])
		}
		return cleaned[i] < cleaned[j]
	})

	var compiled *regexp.Regexp
	kept := 0
	if len(cleaned) > 0 {
		parts := make([]string, 0, min(len(cleaned), maxBlacklistEntries))
		totalBytes := 0
		for _, item := range cleaned {
			if kept >= maxBlacklistEntries {
				break
			}
			quoted := regexp.QuoteMeta(item)
			addBytes := len(quoted)
			if kept > 0 {
				addBytes++ // '|' separator
			}
			if totalBytes+addBytes > maxBlacklistPatternBytes {
				continue
			}
			parts = append(parts, quoted)
			totalBytes += addBytes
			kept++
		}
		if len(parts) > 0 {
			compiled = regexp.MustCompile("(?i)" + strings.Join(parts, "|"))
		}
	}

	blacklistMu.Lock()
	blacklistRe = compiled
	blacklistN = kept
	blacklistMu.Unlock()
}

// BlacklistCount returns the number of active in-memory blacklist entries without exposing them.
func BlacklistCount() int {
	blacklistMu.RLock()
	defer blacklistMu.RUnlock()
	return blacklistN
}

// ShouldRedactDstIP reports whether a destination IP must be stripped to avoid
// ever persisting or returning relay endpoints or unattributed bare IPs.
func ShouldRedactDstIP(host string, chain []string) bool {
	if strings.TrimSpace(host) == "" {
		return true
	}
	relayMu.RLock()
	groups := relayGroups
	keywords := relayKeywords
	relayMu.RUnlock()
	if len(groups) == 0 && len(keywords) == 0 {
		return false
	}
	for _, entry := range chain {
		lower := strings.ToLower(strings.TrimSpace(entry))
		if _, ok := groups[lower]; ok {
			return true
		}
		for _, marker := range keywords {
			if strings.Contains(lower, marker) {
				return true
			}
		}
	}
	return false
}

// Text applies the full redaction pipeline (in-memory blacklist, URL userinfo,
// URL queries, subscription paths, auth/cookie headers, query/KV secrets/UUIDs,
// and IPv4/IPv6 literals) without truncating.
func Text(s string) string {
	if s == "" {
		return ""
	}
	blacklistMu.RLock()
	reBL := blacklistRe
	blacklistMu.RUnlock()
	if reBL != nil {
		s = reBL.ReplaceAllString(s, "[REDACTED]")
	}
	s = reURLUserinfo.ReplaceAllString(s, `${1}[REDACTED]@`)
	s = reURLQuery.ReplaceAllString(s, `${1}?[REDACTED]`)
	s = reProxyURIQuery.ReplaceAllString(s, `${1}?[REDACTED]`)
	s = reSubPath.ReplaceAllString(s, `${1}[REDACTED]`)
	s = reSubNamed.ReplaceAllString(s, `${1}[REDACTED]`)
	s = reQuerySecret.ReplaceAllString(s, `${1}[REDACTED]`)
	s = reBearer.ReplaceAllString(s, "Bearer [REDACTED]")
	s = reBasicAuth.ReplaceAllString(s, `${1}[REDACTED]`)
	s = reCookieHeader.ReplaceAllString(s, `${1}[REDACTED]`)
	s = reKVSecret.ReplaceAllString(s, `${1}[REDACTED]`)
	s = reRawAuthHeader.ReplaceAllStringFunc(s, func(match string) string {
		parts := reRawAuthHeader.FindStringSubmatch(match)
		if len(parts) != 3 {
			return match
		}
		valLower := strings.ToLower(parts[2])
		if valLower == "bearer" || valLower == "basic" || valLower == "[redacted]" {
			return match
		}
		return parts[1] + "[REDACTED]"
	})
	s = MaskIPv6(s)
	s = MaskBareIPv4(s)
	return s
}

// SanitizeLogLine removes secrets, tokens, URL userinfo/query strings, subscription paths,
// auth/cookie headers, IP literals, and blacklisted values from log lines, capping length at 400 bytes.
func SanitizeLogLine(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = Text(s)
	if len(s) > 400 {
		s = s[:400] + "..."
	}
	return s
}

// MaskBareIPv4 replaces valid standalone non-loopback, non-fake-ip IPv4 literals with [IP].
// Only loopback (127.0.0.0/8) and Mihomo fake-ip (198.18.0.0/16) are preserved.
func MaskBareIPv4(s string) string {
	if s == "" {
		return ""
	}
	return reIPv4.ReplaceAllStringFunc(s, func(match string) string {
		if ip := net.ParseIP(match); ip != nil && ip.To4() != nil {
			if ip.IsLoopback() || fakeIPv4Net.Contains(ip) {
				return match
			}
			return "[IP]"
		}
		return match
	})
}

// MaskIPv6 replaces valid non-loopback IPv6 literals with [IP] while leaving timestamps untouched.
func MaskIPv6(s string) string {
	if !strings.Contains(s, ":") {
		return s
	}
	return reIPv6Cand.ReplaceAllStringFunc(s, func(match string) string {
		candidate := strings.Trim(match, ":")
		// Keep leading/trailing "::" intact for valid compressed IPv6 like "::1" or "fe80::".
		if strings.HasPrefix(match, "::") {
			candidate = "::" + candidate
		}
		if strings.HasSuffix(match, "::") && !strings.HasSuffix(candidate, "::") {
			candidate += "::"
		}
		if ip := net.ParseIP(candidate); ip != nil && ip.To4() == nil {
			if ip.IsLoopback() {
				return match
			}
			// Preserve a single trailing colon if the match accidentally swallowed a port separator
			// (not possible for valid IPv6 unless it ends in "::").
			if strings.HasSuffix(match, ":") && !strings.HasSuffix(match, "::") {
				return "[IP]:"
			}
			if strings.HasPrefix(match, ":") && !strings.HasPrefix(match, "::") {
				return ":[IP]"
			}
			return "[IP]"
		}
		// Fallback: try exact match (covers "::1", "2001:db8::", "::").
		if ip := net.ParseIP(match); ip != nil && ip.To4() == nil {
			if ip.IsLoopback() {
				return match
			}
			return "[IP]"
		}
		return match
	})
}
