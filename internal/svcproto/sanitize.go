package svcproto

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"starline/internal/netguard"
)

const (
	maxYAMLDepth   = 32
	maxYAMLNodes   = 50000
	maxYAMLAliases = 100
)

// randRead is replaceable in unit tests to verify fail-closed CSPRNG secret generation.
var randRead = rand.Read

// SanitizeOptions controls privileged-service YAML sanitization.
type SanitizeOptions struct {
	RunDir         string // Exclusive directory (e.g. %ProgramData%\starline\run) for relative paths
	ControllerPort int    // Loopback controller port; defaults to 9097
	MixedPort      int    // Optional mixed-port override (1..65535)
	Secret         string // Optional pre-generated secret; if empty a fresh 32B CSPRNG secret is generated
	AllowTUN       bool   // When false, tun.enable is clamped to false
	ForceTUN       *bool  // Optional explicit override for tun.enable (still gated by AllowTUN)
}

var strippedTopLevelKeys = map[string]struct{}{
	"script":                   {},
	"scripts":                  {},
	"geox-url":                 {},
	"external-ui":              {},
	"external-ui-url":          {},
	"external-ui-name":         {},
	"external-ui-cors":         {},
	"external-controller-unix": {},
	"external-controller-pipe": {},
	"external-controller-tls":  {},
	"secret":                   {},
}

var pathFieldKeys = map[string]struct{}{
	"path":             {},
	"file":             {},
	"geoip-path":       {},
	"geosite-path":     {},
	"mmdb-path":        {},
	"asn-path":         {},
	"database-path":    {},
	"cache-path":       {},
	"ca-path":          {},
	"client-auth-cert": {},
	"client-auth-key":  {},
}

var reservedWinDeviceNames = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {},
	"COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {},
	"LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

var allowedTUNStacks = map[string]struct{}{
	"system": {},
	"gvisor": {},
	"mixed":  {},
	"lwip":   {},
}

var allowedGeodataLoaders = map[string]struct{}{
	"standard":        {},
	"memconservative": {},
}

var (
	drivePrefixPattern = regexp.MustCompile(`^[A-Za-z]:`)
	safeIfacePattern   = regexp.MustCompile(`^[\p{L}\p{N}._-](?:[\p{L}\p{N}._ -]{0,62}[\p{L}\p{N}._-])?$`)
	safeHijackPattern  = regexp.MustCompile(`^(?:[a-zA-Z0-9]+://)?[A-Za-z0-9._:\[\]-]+:[0-9]{1,5}$`)
)

// GenerateSecret generates a cryptographically random 32-byte hex secret (fail-closed).
func GenerateSecret() (string, error) {
	var buf [32]byte
	n, err := randRead(buf[:])
	if err != nil || n != len(buf) {
		if err == nil {
			err = errors.New("short CSPRNG read")
		}
		return "", fmt.Errorf("CSPRNG failure: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}

// SanitizeYAML validates and locks down untrusted Mihomo YAML pushed over the IPC pipe.
// It strips dangerous control/script fields, forces a loopback external-controller with
// a freshly generated 32-byte secret, blocks path traversal / UNC / drive / device /
// symlink escapes, and validates the tun block strictly against an allowlist.
func SanitizeYAML(raw []byte, opts SanitizeOptions) ([]byte, []string, error) {
	out, _, warnings, err := SanitizeYAMLWithSecret(raw, opts)
	return out, warnings, err
}

// SanitizeYAMLWithSecret behaves identically to SanitizeYAML and also returns the
// freshly injected controller secret so the service never needs to re-parse YAML.
// Callers MUST NOT log the returned secret.
func SanitizeYAMLWithSecret(raw []byte, opts SanitizeOptions) ([]byte, string, []string, error) {
	if len(raw) > MaxFrameBytes {
		return nil, "", nil, fmt.Errorf("%w: YAML payload exceeds %d bytes", ErrFrameTooLarge, MaxFrameBytes)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, "", nil, errors.New("YAML configuration is empty")
	}

	var root yaml.Node
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return nil, "", nil, fmt.Errorf("parse YAML: %w", err)
	}
	if root.Kind == 0 || len(root.Content) == 0 {
		return nil, "", nil, errors.New("YAML configuration is empty")
	}
	if err := validateYAMLNodeTree(&root); err != nil {
		return nil, "", nil, err
	}

	var doc map[string]any
	if err := root.Decode(&doc); err != nil {
		return nil, "", nil, fmt.Errorf("parse YAML: %w", err)
	}
	if doc == nil {
		return nil, "", nil, errors.New("YAML root must be a mapping")
	}

	var warnings []string

	// 1. Strip dangerous top-level keys (case-insensitive) and any nested script keys.
	for k := range doc {
		kl := strings.ToLower(strings.TrimSpace(k))
		if _, banned := strippedTopLevelKeys[kl]; banned {
			delete(doc, k)
			if kl == "secret" {
				warnings = append(warnings, "stripped caller-supplied secret; regenerated ephemeral service secret")
			} else {
				warnings = append(warnings, fmt.Sprintf("stripped disallowed top-level key %q", k))
			}
			continue
		}
		if strings.HasPrefix(kl, "external-controller-") {
			delete(doc, k)
			warnings = append(warnings, fmt.Sprintf("stripped disallowed controller key %q", k))
		}
	}
	stripNestedScriptKeys(doc, "", &warnings)

	// 2. Validate geodata-loader if specified.
	if rawLoader, ok := findKeyCI(doc, "geodata-loader"); ok {
		loaderStr, isStr := rawLoader.(string)
		if !isStr {
			return nil, "", nil, errors.New("geodata-loader must be a string")
		}
		loaderNorm := strings.ToLower(strings.TrimSpace(loaderStr))
		if _, ok := allowedGeodataLoaders[loaderNorm]; !ok {
			return nil, "", nil, fmt.Errorf("unsupported geodata-loader %q", loaderStr)
		}
	}

	// 3. Validate all path-like fields recursively (rule-providers, proxy-providers, etc.)
	//    and reject file:// or non-http(s) URLs in provider definitions.
	if err := sanitizePathsAndProviders(doc, opts.RunDir, ""); err != nil {
		return nil, "", nil, err
	}

	// 4. Validate and normalize TUN configuration.
	if err := sanitizeTUNBlock(doc, opts, &warnings); err != nil {
		return nil, "", nil, err
	}

	// 5. Force loopback external-controller.
	ctrlPort := opts.ControllerPort
	if ctrlPort <= 0 {
		ctrlPort = DefaultControllerPort
	}
	if ctrlPort > 65535 {
		return nil, "", nil, fmt.Errorf("invalid controller port %d", ctrlPort)
	}
	lockedCtrl := fmt.Sprintf("127.0.0.1:%d", ctrlPort)
	if oldCtrl, exists := findKeyCI(doc, "external-controller"); exists {
		deleteKeyCI(doc, "external-controller")
		if oldStr, ok := oldCtrl.(string); !ok || strings.TrimSpace(oldStr) != lockedCtrl {
			warnings = append(warnings, fmt.Sprintf("external-controller locked to loopback %s", lockedCtrl))
		}
	}
	doc["external-controller"] = lockedCtrl

	// 6. Regenerate (or apply caller-supplied service) 32B secret.
	secret := opts.Secret
	if secret == "" {
		var err error
		secret, err = GenerateSecret()
		if err != nil {
			return nil, "", nil, err
		}
	}
	doc["secret"] = secret

	// 7. Apply optional mixed-port override.
	if opts.MixedPort > 0 {
		if opts.MixedPort > 65535 {
			return nil, "", nil, fmt.Errorf("invalid mixed-port %d", opts.MixedPort)
		}
		deleteKeyCI(doc, "mixed-port")
		doc["mixed-port"] = opts.MixedPort
	}

	// 8. Clamp LAN exposure in service mode: disallow allow-lan and force loopback bind-address.
	if oldLAN, exists := findKeyCI(doc, "allow-lan"); exists {
		deleteKeyCI(doc, "allow-lan")
		if b, ok := oldLAN.(bool); !ok || b {
			warnings = append(warnings, "allow-lan clamped to false by service policy")
		}
		doc["allow-lan"] = false
	}
	if oldBind, exists := findKeyCI(doc, "bind-address"); exists {
		deleteKeyCI(doc, "bind-address")
		keep := false
		if s, ok := oldBind.(string); ok {
			bs := strings.Trim(strings.TrimSpace(s), "[]")
			if strings.EqualFold(bs, "localhost") {
				keep = true
				doc["bind-address"] = bs
			} else if addr, err := netip.ParseAddr(bs); err == nil && addr.Zone() == "" && addr.Unmap().IsLoopback() {
				keep = true
				doc["bind-address"] = addr.Unmap().String()
			}
		}
		if !keep {
			warnings = append(warnings, "bind-address clamped to loopback 127.0.0.1 by service policy")
			doc["bind-address"] = "127.0.0.1"
		}
	}

	out, err := yaml.Marshal(doc)
	if err != nil {
		return nil, "", nil, fmt.Errorf("marshal sanitized YAML: %w", err)
	}
	return out, secret, warnings, nil
}

// ValidateRelativeSafePath verifies that rawPath is a safe relative path without
// drive letters, UNC prefixes, Windows device prefixes, root slashes, '..' escapes,
// reserved Windows device names, or symlink escapes outside runDir.
func ValidateRelativeSafePath(rawPath, runDir string) (string, error) {
	if strings.ContainsRune(rawPath, '\x00') {
		return "", errors.New("path contains null byte")
	}
	for _, r := range rawPath {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("path %q contains control characters", rawPath)
		}
	}
	p := strings.TrimSpace(rawPath)
	if p == "" {
		return "", errors.New("path must not be empty")
	}

	// Block device prefixes, UNC paths, and root-relative paths before normalization.
	if strings.HasPrefix(p, `\\.\`) || strings.HasPrefix(p, `\\?\`) ||
		strings.HasPrefix(p, `//./`) || strings.HasPrefix(p, `//?/`) {
		return "", fmt.Errorf("disallowed device path %q", rawPath)
	}
	if strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, `//`) {
		return "", fmt.Errorf("disallowed UNC path %q", rawPath)
	}
	if drivePrefixPattern.MatchString(p) {
		return "", fmt.Errorf("disallowed drive-prefixed path %q", rawPath)
	}
	if strings.HasPrefix(p, `/`) || strings.HasPrefix(p, `\`) {
		return "", fmt.Errorf("disallowed absolute path %q", rawPath)
	}

	// Check every raw segment separated by '/' or '\'.
	norm := strings.ReplaceAll(p, `\`, `/`)
	rawParts := strings.Split(norm, "/")
	cleanParts := make([]string, 0, len(rawParts))
	for _, part := range rawParts {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			return "", fmt.Errorf("path traversal '..' forbidden in %q", rawPath)
		}
		// Reject alternate data streams (e.g. file.yaml:stream).
		if strings.Contains(part, ":") {
			return "", fmt.Errorf("disallowed colon in path segment %q", rawPath)
		}
		// Reject reserved Windows device names (e.g. NUL, CON.yaml, "CON ", "NUL.").
		base := strings.ToUpper(strings.TrimRight(part, " ."))
		if dot := strings.IndexByte(base, '.'); dot >= 0 {
			base = strings.TrimRight(base[:dot], " ")
		}
		if _, reserved := reservedWinDeviceNames[base]; reserved {
			return "", fmt.Errorf("disallowed reserved device name in path %q", rawPath)
		}
		cleanParts = append(cleanParts, part)
	}
	if len(cleanParts) == 0 {
		return "", fmt.Errorf("path %q resolves to empty relative path", rawPath)
	}
	relClean := path.Join(cleanParts...)
	if relClean == "." || relClean == ".." || strings.HasPrefix(relClean, "../") || strings.HasPrefix(relClean, "/") {
		return "", fmt.Errorf("unsafe normalized path %q", rawPath)
	}

	// If a runDir is provided, verify containment and reject symlink escapes.
	if strings.TrimSpace(runDir) != "" {
		absRunDir, err := filepath.Abs(runDir)
		if err != nil {
			return "", fmt.Errorf("resolve runDir: %w", err)
		}
		evalRun, err := filepath.EvalSymlinks(absRunDir)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return "", fmt.Errorf("resolve runDir symlinks: %w", err)
			}
		} else {
			absRunDir = evalRun
		}
		target := filepath.Join(absRunDir, filepath.FromSlash(relClean))
		absTarget, err := filepath.Abs(target)
		if err != nil {
			return "", fmt.Errorf("resolve target path: %w", err)
		}
		relCheck, err := filepath.Rel(absRunDir, absTarget)
		if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(os.PathSeparator)) || filepath.IsAbs(relCheck) {
			return "", fmt.Errorf("path %q escapes run directory", rawPath)
		}

		// Walk each prefix component on disk to reject symlinks/reparse points anywhere inside runDir.
		cur := absRunDir
		for _, seg := range cleanParts {
			cur = filepath.Join(cur, seg)
			reparse, rerr := isReparsePoint(cur)
			if rerr != nil {
				return "", fmt.Errorf("inspect reparse point %q: %w", seg, rerr)
			}
			if reparse {
				return "", fmt.Errorf("reparse point component forbidden in path %q", rawPath)
			}
			info, statErr := os.Lstat(cur)
			if statErr != nil {
				if errors.Is(statErr, os.ErrNotExist) {
					break
				}
				return "", fmt.Errorf("inspect path component %q: %w", seg, statErr)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return "", fmt.Errorf("symlink component forbidden in path %q", rawPath)
			}
		}
	}

	return relClean, nil
}

func stripNestedScriptKeys(node any, loc string, warnings *[]string) {
	switch v := node.(type) {
	case map[string]any:
		for k, child := range v {
			kl := strings.ToLower(strings.TrimSpace(k))
			childLoc := k
			if loc != "" {
				childLoc = loc + "." + k
			}
			if kl == "script" || kl == "scripts" {
				delete(v, k)
				*warnings = append(*warnings, fmt.Sprintf("stripped disallowed key %q", childLoc))
				continue
			}
			stripNestedScriptKeys(child, childLoc, warnings)
		}
	case []any:
		for i, item := range v {
			stripNestedScriptKeys(item, fmt.Sprintf("%s[%d]", loc, i), warnings)
		}
	}
}

func isNetworkTransportPath(childLoc string) bool {
	l := strings.ToLower(strings.TrimSpace(childLoc))
	for _, suffix := range []string{
		".ws-opts.path",
		".h2-opts.path",
		".http-opts.path",
		".xhttp-opts.path",
		".httpupgrade-opts.path",
		".splithttp-opts.path",
		".meek-opts.path",
		".plugin-opts.path",
		".grpc-opts.path",
		".ws-path",
	} {
		if strings.HasSuffix(l, suffix) {
			return true
		}
	}
	return false
}

func validateControlFreeStringOrList(val any, field string) error {
	checkStr := func(s string) error {
		if strings.ContainsRune(s, '\x00') {
			return fmt.Errorf("field %q contains null byte", field)
		}
		for _, r := range s {
			if r < 0x20 || r == 0x7f {
				return fmt.Errorf("field %q contains control characters", field)
			}
		}
		return nil
	}
	switch v := val.(type) {
	case string:
		return checkStr(v)
	case []any:
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return fmt.Errorf("field %q entries must be strings", field)
			}
			if err := checkStr(s); err != nil {
				return err
			}
		}
		return nil
	case []string:
		for _, s := range v {
			if err := checkStr(s); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("field %q must be a string or list of strings", field)
	}
}

func isTLSFilePathLocation(loc, keyLower string) bool {
	if keyLower != "certificate" && keyLower != "private-key" && keyLower != "ca" {
		return false
	}
	l := strings.ToLower(strings.TrimSpace(loc))
	return l == "" || l == "tls" || strings.HasPrefix(l, "tls.") ||
		strings.HasPrefix(l, "listeners[") || strings.HasPrefix(l, "listeners.")
}

func isInlinePEM(s string) bool {
	return strings.HasPrefix(strings.TrimSpace(s), "-----BEGIN ")
}

func sanitizePathsAndProviders(node any, runDir, loc string) error {
	switch v := node.(type) {
	case map[string]any:
		inProvider := isProviderLocation(loc)
		for k, child := range v {
			kl := strings.ToLower(strings.TrimSpace(k))
			childLoc := k
			if loc != "" {
				childLoc = loc + "." + k
			}
			_, isPathKey := pathFieldKeys[kl]
			isTLSPath := isTLSFilePathLocation(loc, kl)
			if isPathKey || isTLSPath {
				// HTTP/WebSocket/H2/XHTTP proxy transport paths (e.g. proxies[0].ws-opts.path: "/")
				// are remote URL paths, never local OS filesystem paths.
				if isPathKey && isNetworkTransportPath(childLoc) {
					if err := validateControlFreeStringOrList(child, childLoc); err != nil {
						return err
					}
					continue
				}
				rawStr, ok := child.(string)
				if !ok {
					return fmt.Errorf("field %q must be a string path", childLoc)
				}
				if isTLSPath && isInlinePEM(rawStr) {
					continue
				}
				safePath, err := ValidateRelativeSafePath(rawStr, runDir)
				if err != nil {
					return fmt.Errorf("unsafe path in %q: %w", childLoc, err)
				}
				v[k] = safePath
				continue
			}
			if inProvider && kl == "url" {
				if rawURL, ok := child.(string); ok {
					trimmedURL := strings.TrimSpace(rawURL)
					if trimmedURL == "" {
						if pType, hasType := findKeyCI(v, "type"); hasType {
							if typeStr, isStr := pType.(string); isStr && strings.EqualFold(strings.TrimSpace(typeStr), "file") {
								continue
							}
						}
					}
					u, err := url.Parse(trimmedURL)
					if err != nil {
						return fmt.Errorf("invalid URL in %q: %w", childLoc, err)
					}
					scheme := strings.ToLower(u.Scheme)
					if scheme != "http" && scheme != "https" {
						return fmt.Errorf("disallowed provider URL scheme %q in %q", u.Scheme, childLoc)
					}
					host := strings.TrimSpace(u.Hostname())
					if host == "" {
						return fmt.Errorf("missing host in provider URL %q", childLoc)
					}
					hostLower := strings.ToLower(strings.TrimSuffix(host, "."))
					if hostLower == "localhost" || strings.HasSuffix(hostLower, ".localhost") ||
						hostLower == "metadata.google.internal" || hostLower == "metadata.goog" {
						return fmt.Errorf("disallowed local/metadata provider URL host %q in %q", host, childLoc)
					}
					if addr, perr := netip.ParseAddr(host); perr == nil {
						unmapped := addr.Unmap().WithZone("")
						if netguard.IsBlockedIP(net.IP(unmapped.AsSlice()), false) {
							return fmt.Errorf("disallowed non-public provider URL IP %s in %q", unmapped.String(), childLoc)
						}
					}
				}
			}
			if err := sanitizePathsAndProviders(child, runDir, childLoc); err != nil {
				return err
			}
		}
	case []any:
		for i, item := range v {
			if err := sanitizePathsAndProviders(item, runDir, fmt.Sprintf("%s[%d]", loc, i)); err != nil {
				return err
			}
		}
	}
	return nil
}

func isProviderLocation(loc string) bool {
	l := strings.ToLower(loc)
	return strings.HasPrefix(l, "rule-providers.") || strings.HasPrefix(l, "proxy-providers.")
}

func sanitizeTUNBlock(doc map[string]any, opts SanitizeOptions, warnings *[]string) error {
	rawTUN, hasTUN := findKeyCI(doc, "tun")
	var tunMap map[string]any

	if hasTUN && rawTUN != nil {
		m, ok := rawTUN.(map[string]any)
		if !ok {
			return errors.New("tun configuration must be a mapping")
		}
		tunMap = m
		// Canonicalize key name to lowercase "tun".
		deleteKeyCI(doc, "tun")
		doc["tun"] = tunMap

		for k, val := range tunMap {
			kl := strings.ToLower(strings.TrimSpace(k))
			switch kl {
			case "enable", "auto-route", "auto-redirect", "auto-detect-interface",
				"strict-route", "endpoint-independent-nat", "gso",
				"disable-icmp-forwarding":
				if _, ok := val.(bool); !ok {
					return fmt.Errorf("tun.%s must be a boolean", k)
				}
			case "stack":
				s, ok := val.(string)
				if !ok {
					return errors.New("tun.stack must be a string")
				}
				if _, allowed := allowedTUNStacks[strings.ToLower(strings.TrimSpace(s))]; !allowed {
					return fmt.Errorf("unsupported tun.stack %q", s)
				}
			case "dns-hijack":
				list, err := asStringList(val, "tun.dns-hijack")
				if err != nil {
					return err
				}
				for _, entry := range list {
					if !safeHijackPattern.MatchString(strings.TrimSpace(entry)) {
						return fmt.Errorf("invalid tun.dns-hijack entry %q", entry)
					}
				}
			case "device":
				s, ok := val.(string)
				if !ok || !isSafeIfaceName(s) {
					return fmt.Errorf("invalid tun.device %v", val)
				}
			case "mtu", "gso-max-size", "udp-timeout":
				n, ok := asInt(val)
				if !ok || n < 0 {
					return fmt.Errorf("tun.%s must be a non-negative integer", k)
				}
				if kl == "mtu" && (n < 576 || n > 65535) {
					return fmt.Errorf("tun.mtu %d out of valid range [576, 65535]", n)
				}
			case "inet4-address", "inet6-address", "route-address",
				"inet4-route-address", "inet6-route-address",
				"route-exclude-address", "inet4-route-exclude-address", "inet6-route-exclude-address":
				list, err := asStringList(val, "tun."+k)
				if err != nil {
					return err
				}
				for _, entry := range list {
					if _, err := netip.ParsePrefix(strings.TrimSpace(entry)); err != nil {
						return fmt.Errorf("invalid CIDR prefix %q in tun.%s", entry, k)
					}
				}
			case "route-address-set", "route-exclude-address-set":
				list, err := asStringList(val, "tun."+k)
				if err != nil {
					return err
				}
				for _, entry := range list {
					if strings.TrimSpace(entry) == "" {
						return fmt.Errorf("empty entry in tun.%s", k)
					}
					if err := validateControlFreeStringOrList(entry, "tun."+k); err != nil {
						return err
					}
				}
			case "include-interface", "exclude-interface":
				list, err := asStringList(val, "tun."+k)
				if err != nil {
					return err
				}
				for _, entry := range list {
					if !isSafeIfaceName(entry) {
						return fmt.Errorf("invalid interface name %q in tun.%s", entry, k)
					}
				}
			default:
				return fmt.Errorf("disallowed tun parameter %q", k)
			}
		}
	}

	if opts.ForceTUN != nil {
		if tunMap == nil {
			tunMap = map[string]any{}
			doc["tun"] = tunMap
		}
		deleteKeyCI(tunMap, "enable")
		tunMap["enable"] = *opts.ForceTUN
	}

	if opts.AllowTUN && opts.ForceTUN != nil && *opts.ForceTUN {
		applyWindowsTUNDefaults(tunMap)
		if err := ensureDefaultTUNDNS(doc, warnings); err != nil {
			return err
		}
	}

	if tunMap != nil {
		if en, ok := findKeyCI(tunMap, "enable"); ok {
			if enabled, isBool := en.(bool); isBool && enabled && !opts.AllowTUN {
				deleteKeyCI(tunMap, "enable")
				tunMap["enable"] = false
				*warnings = append(*warnings, "tun.enable clamped to false (TUN disabled by service policy)")
			}
		}
	}

	return nil
}

func applyWindowsTUNDefaults(tunMap map[string]any) {
	if val, ok := findKeyCI(tunMap, "stack"); !ok || val == nil {
		deleteKeyCI(tunMap, "stack")
		tunMap["stack"] = "mixed"
	}
	if val, ok := findKeyCI(tunMap, "auto-route"); !ok || val == nil {
		deleteKeyCI(tunMap, "auto-route")
		tunMap["auto-route"] = true
	}
	if val, ok := findKeyCI(tunMap, "auto-detect-interface"); !ok || val == nil {
		deleteKeyCI(tunMap, "auto-detect-interface")
		tunMap["auto-detect-interface"] = true
	}
	if val, ok := findKeyCI(tunMap, "dns-hijack"); !ok || val == nil {
		deleteKeyCI(tunMap, "dns-hijack")
		tunMap["dns-hijack"] = []string{"any:53", "tcp://any:53"}
	}
}

func ensureDefaultTUNDNS(doc map[string]any, warnings *[]string) error {
	rawDNS, hasDNS := findKeyCI(doc, "dns")
	if !hasDNS || rawDNS == nil {
		deleteKeyCI(doc, "dns")
		doc["dns"] = map[string]any{
			"enable":        true,
			"enhanced-mode": "fake-ip",
			"fake-ip-range": "198.18.0.1/16",
			"nameserver":    []string{"223.5.5.5", "119.29.29.29"},
		}
		*warnings = append(*warnings, "injected minimal default dns config for TUN mode")
		return nil
	}

	dnsMap, ok := rawDNS.(map[string]any)
	if !ok {
		return errors.New("dns configuration must be a mapping")
	}

	if rawEn, hasEn := findKeyCI(dnsMap, "enable"); hasEn {
		en, isBool := rawEn.(bool)
		if !isBool {
			return errors.New("dns.enable must be a boolean")
		}
		if en {
			// Preserve caller's enabled DNS configuration verbatim.
			return nil
		}
	}

	deleteKeyCI(dnsMap, "enable")
	dnsMap["enable"] = true

	emVal, hasEM := findKeyCI(dnsMap, "enhanced-mode")
	emStr, emIsStr := emVal.(string)
	if !hasEM || emVal == nil || (emIsStr && strings.TrimSpace(emStr) == "") {
		deleteKeyCI(dnsMap, "enhanced-mode")
		dnsMap["enhanced-mode"] = "fake-ip"
		emStr = "fake-ip"
	}
	if strings.EqualFold(strings.TrimSpace(emStr), "fake-ip") {
		rangeVal, hasRange := findKeyCI(dnsMap, "fake-ip-range")
		rangeStr, rangeIsStr := rangeVal.(string)
		if !hasRange || rangeVal == nil || (rangeIsStr && strings.TrimSpace(rangeStr) == "") {
			deleteKeyCI(dnsMap, "fake-ip-range")
			dnsMap["fake-ip-range"] = "198.18.0.1/16"
		}
	}

	nsVal, hasNS := findKeyCI(dnsMap, "nameserver")
	if !hasNS || nsVal == nil || isEmptyList(nsVal) {
		deleteKeyCI(dnsMap, "nameserver")
		dnsMap["nameserver"] = []string{"223.5.5.5", "119.29.29.29"}
	}

	deleteKeyCI(doc, "dns")
	doc["dns"] = dnsMap
	*warnings = append(*warnings, "enabled minimal default dns config for TUN mode")
	return nil
}

func isEmptyList(v any) bool {
	switch list := v.(type) {
	case []any:
		return len(list) == 0
	case []string:
		return len(list) == 0
	default:
		return false
	}
}

func findKeyCI(m map[string]any, key string) (any, bool) {
	for k, v := range m {
		if strings.EqualFold(strings.TrimSpace(k), key) {
			return v, true
		}
	}
	return nil, false
}

func deleteKeyCI(m map[string]any, key string) {
	for k := range m {
		if strings.EqualFold(strings.TrimSpace(k), key) {
			delete(m, k)
		}
	}
}

func asStringList(val any, field string) ([]string, error) {
	switch v := val.(type) {
	case string:
		return []string{v}, nil
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("%s entries must be strings", field)
			}
			out = append(out, s)
		}
		return out, nil
	case []string:
		return v, nil
	default:
		return nil, fmt.Errorf("%s must be a list of strings", field)
	}
}

func isSafeIfaceName(s string) bool {
	if s == "" || utf8.RuneCountInString(s) > 64 {
		return false
	}
	return safeIfacePattern.MatchString(s)
}

type yamlExpandStats struct {
	nodes  int
	height int
}

// validateYAMLNodeTree bounds raw AST node count, nesting depth, total alias count,
// cyclic aliases, and memoized expanded node count/depth before decoding into Go maps/slices.
func validateYAMLNodeTree(root *yaml.Node) error {
	var rawNodes int
	var aliasCount int

	var walkRaw func(n *yaml.Node, depth int) error
	walkRaw = func(n *yaml.Node, depth int) error {
		if n == nil {
			return nil
		}
		rawNodes++
		if rawNodes > maxYAMLNodes {
			return fmt.Errorf("%s: YAML AST node count exceeds %d", CodeSanitizeRejected, maxYAMLNodes)
		}
		nextDepth := depth
		if n.Kind == yaml.MappingNode || n.Kind == yaml.SequenceNode {
			nextDepth++
			if nextDepth > maxYAMLDepth {
				return fmt.Errorf("%s: YAML nesting depth exceeds %d", CodeSanitizeRejected, maxYAMLDepth)
			}
		}
		if n.Kind == yaml.AliasNode {
			aliasCount++
			if aliasCount > maxYAMLAliases {
				return fmt.Errorf("%s: YAML alias count exceeds %d", CodeSanitizeRejected, maxYAMLAliases)
			}
			if n.Alias == nil {
				return fmt.Errorf("%s: unresolved YAML alias", CodeSanitizeRejected)
			}
			return nil
		}
		for _, child := range n.Content {
			if err := walkRaw(child, nextDepth); err != nil {
				return err
			}
		}
		return nil
	}

	if err := walkRaw(root, 0); err != nil {
		return err
	}

	inStack := make(map[*yaml.Node]bool)
	memo := make(map[*yaml.Node]yamlExpandStats)

	var expand func(n *yaml.Node) (yamlExpandStats, error)
	expand = func(n *yaml.Node) (yamlExpandStats, error) {
		if n == nil {
			return yamlExpandStats{}, nil
		}
		if inStack[n] {
			return yamlExpandStats{}, fmt.Errorf("%s: recursive YAML alias detected", CodeSanitizeRejected)
		}
		if cached, ok := memo[n]; ok {
			return cached, nil
		}

		inStack[n] = true
		defer delete(inStack, n)

		var stats yamlExpandStats
		switch n.Kind {
		case yaml.AliasNode:
			if n.Alias == nil {
				return yamlExpandStats{}, fmt.Errorf("%s: unresolved YAML alias", CodeSanitizeRejected)
			}
			var err error
			stats, err = expand(n.Alias)
			if err != nil {
				return yamlExpandStats{}, err
			}
		case yaml.ScalarNode:
			stats = yamlExpandStats{nodes: 1, height: 0}
		case yaml.DocumentNode:
			for _, child := range n.Content {
				cs, err := expand(child)
				if err != nil {
					return yamlExpandStats{}, err
				}
				stats.nodes += cs.nodes
				if stats.nodes > maxYAMLNodes {
					return yamlExpandStats{}, fmt.Errorf("%s: expanded YAML node count exceeds %d", CodeSanitizeRejected, maxYAMLNodes)
				}
				if cs.height > stats.height {
					stats.height = cs.height
				}
			}
		case yaml.MappingNode, yaml.SequenceNode:
			stats.nodes = 1
			maxChildHeight := 0
			for _, child := range n.Content {
				cs, err := expand(child)
				if err != nil {
					return yamlExpandStats{}, err
				}
				stats.nodes += cs.nodes
				if stats.nodes > maxYAMLNodes {
					return yamlExpandStats{}, fmt.Errorf("%s: expanded YAML node count exceeds %d", CodeSanitizeRejected, maxYAMLNodes)
				}
				if cs.height > maxChildHeight {
					maxChildHeight = cs.height
				}
			}
			stats.height = maxChildHeight + 1
			if stats.height > maxYAMLDepth {
				return yamlExpandStats{}, fmt.Errorf("%s: YAML nesting depth exceeds %d", CodeSanitizeRejected, maxYAMLDepth)
			}
		default:
			stats = yamlExpandStats{nodes: 1, height: 0}
		}

		memo[n] = stats
		return stats, nil
	}

	_, err := expand(root)
	return err
}

func asInt(val any) (int, bool) {
	switch v := val.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case uint64:
		return int(v), true
	default:
		return 0, false
	}
}
