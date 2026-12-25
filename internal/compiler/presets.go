package compiler

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	// PresetBalanced enables safe concurrent dialing, unified delay, moderate TCP keep-alive
	// (60s idle / 30s interval when unset), and protocol sniffing that skips private/loopback ranges.
	PresetBalanced = "balanced"

	// PresetLongConn inherits PresetBalanced, defaults TCP keep-alive to 15s / 15s when unset,
	// adds gRPC ping-interval keepalive for gRPC nodes, and enforces lazy: false across all
	// automatic proxy groups.
	PresetLongConn = "long_conn"

	balancedKeepAliveIdle     = 60
	balancedKeepAliveInterval = 30
	longConnKeepAliveIdle     = 15
	longConnKeepAliveInterval = 15
)

// PresetNames returns supported declarative preset pack identifiers.
func PresetNames() []string {
	return []string{PresetBalanced, PresetLongConn}
}

func normalizePreset(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", PresetBalanced:
		return PresetBalanced
	case PresetLongConn:
		return PresetLongConn
	default:
		return strings.ToLower(strings.TrimSpace(name))
	}
}

func applyPresetPack(doc map[string]any, preset string) {
	// balanced base settings (applied to both balanced and long_conn)
	doc["tcp-concurrent"] = true
	doc["unified-delay"] = true

	idleDefault := balancedKeepAliveIdle
	intervalDefault := balancedKeepAliveInterval
	if preset == PresetLongConn {
		idleDefault = longConnKeepAliveIdle
		intervalDefault = longConnKeepAliveInterval
	}
	if asInt(doc["keep-alive-idle"]) <= 0 {
		doc["keep-alive-idle"] = idleDefault
	}
	if asInt(doc["keep-alive-interval"]) <= 0 {
		doc["keep-alive-interval"] = intervalDefault
	}

	sniffer := map[string]any{
		"enable":               true,
		"override-destination": false,
		"sniff": map[string]any{
			"HTTP": map[string]any{
				"ports":                []any{80, "8080-8880"},
				"override-destination": true,
			},
			"TLS": map[string]any{
				"ports": []any{443, 8443},
			},
			"QUIC": map[string]any{
				"ports": []any{443, 8443},
			},
		},
		"skip-domain": []any{
			"Mijia Cloud",
			"+.push.apple.com",
		},
		// Keep skip-src-address until live dual-mode (TUN + system proxy) testing confirms removal is safe.
		"skip-src-address": privateCIDRList(),
		"skip-dst-address": privateCIDRList(),
	}
	// Preserve explicit user/upstream sniffer keys over preset defaults.
	if existing, ok := asStringMap(doc["sniffer"]); ok {
		doc["sniffer"] = deepMergeMaps(sniffer, existing)
	} else {
		doc["sniffer"] = sniffer
	}

	if preset == PresetLongConn {
		applyLongConnExtensions(doc)
	}
}

func privateCIDRList() []any {
	return []any{
		"127.0.0.0/8",
		"10.0.0.0/8",
		"100.64.0.0/10",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"169.254.0.0/16",
		"198.18.0.0/15",
		"::1/128",
		"fc00::/7",
		"fe80::/10",
	}
}

func shouldInjectPingInterval(v any) bool {
	if v == nil {
		return true
	}
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x) == ""
	case int:
		return x <= 0
	case int64:
		return x <= 0
	case uint:
		return x == 0
	case uint64:
		return x == 0
	case float32:
		return x <= 0
	case float64:
		return x <= 0
	default:
		return asInt(v) <= 0
	}
}

func applyLongConnExtensions(doc map[string]any) {
	// Add gRPC ping-interval: 20 to gRPC proxy nodes when missing, empty string, or non-positive numeric.
	// Preserve valid non-empty string durations (e.g. "30s").
	if proxies, ok := doc["proxies"].([]any); ok {
		for i, item := range proxies {
			m, ok := asStringMap(item)
			if !ok {
				continue
			}
			typ := strings.ToLower(strings.TrimSpace(asString(m["type"])))
			netw := strings.ToLower(strings.TrimSpace(asString(m["network"])))
			if typ == "grpc" || netw == "grpc" {
				grpcOpts, ok := asStringMap(m["grpc-opts"])
				if !ok {
					grpcOpts = map[string]any{}
				}
				if shouldInjectPingInterval(grpcOpts["ping-interval"]) {
					grpcOpts["ping-interval"] = 20
				}
				m["grpc-opts"] = grpcOpts
				proxies[i] = m
			}
		}
		doc["proxies"] = proxies
	}

	// Enforce stricter lazy: false across all automatic proxy groups.
	if groups, ok := doc["proxy-groups"].([]any); ok {
		for i, item := range groups {
			g, ok := asStringMap(item)
			if !ok {
				continue
			}
			if isAutoGroupType(asString(g["type"])) {
				g["lazy"] = false
				groups[i] = g
			}
		}
		doc["proxy-groups"] = groups
	}
}

func warnNonIntegerGRPCPingIntervals(doc map[string]any) []string {
	proxies, ok := doc["proxies"].([]any)
	if !ok {
		return nil
	}
	var warns []string
	for i, item := range proxies {
		m, ok := asStringMap(item)
		if !ok {
			continue
		}
		grpcOpts, ok := asStringMap(m["grpc-opts"])
		if !ok {
			continue
		}
		raw, exists := grpcOpts["ping-interval"]
		if !exists || raw == nil {
			continue
		}
		s, ok := raw.(string)
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		if _, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			continue
		}
		name := strings.TrimSpace(asString(m["name"]))
		if name == "" {
			name = fmt.Sprintf("#%d", i+1)
		}
		warns = append(warns, fmt.Sprintf("proxy %q has non-integer grpc-opts.ping-interval %q; Mihomo requires integer seconds", name, s))
	}
	return warns
}
