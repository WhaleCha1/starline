package compiler

import "strings"

const (
	// PresetBalanced enables safe concurrent dialing, unified delay, moderate TCP keep-alive,
	// and protocol sniffing that skips private/loopback address ranges.
	PresetBalanced = "balanced"

	// PresetLongConn inherits PresetBalanced, adds gRPC ping-interval keepalive for gRPC nodes,
	// and enforces lazy: false across all automatic proxy groups.
	PresetLongConn = "long_conn"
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
	doc["keep-alive-idle"] = 15
	doc["keep-alive-interval"] = 15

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
		"skip-src-address": privateCIDRList(),
		"skip-dst-address": privateCIDRList(),
	}
	if existing, ok := asStringMap(doc["sniffer"]); ok {
		doc["sniffer"] = deepMergeMaps(existing, sniffer)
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
		"172.16.0.0/12",
		"192.168.0.0/16",
		"169.254.0.0/16",
		"fc00::/7",
		"fe80::/10",
	}
}

func applyLongConnExtensions(doc map[string]any) {
	// Add gRPC ping-interval: 20 to gRPC proxy nodes when unset or non-positive.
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
				if asInt(grpcOpts["ping-interval"]) <= 0 {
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
