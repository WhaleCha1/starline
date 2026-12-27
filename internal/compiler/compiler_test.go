package compiler

import (
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"starline/internal/config"
)

func TestCompileTUNRequiresExplicitServiceAction(t *testing.T) {
	for _, tc := range []struct {
		name, base, overlay string
		warn                bool
	}{
		{"subscription", "tun: {enable: true, stack: mixed}", "", true},
		{"override", "tun: {stack: mixed}", "tun: {enable: true}", true},
		{"case variants", "TUN: {Enable: true, stack: mixed}", "", true},
		{"explicit off", "tun: {enable: false, stack: mixed}", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := Compile([]byte(tc.base), Options{CustomYAML: []byte(tc.overlay)})
			if err != nil {
				t.Fatal(err)
			}
			var doc map[string]any
			if err := yaml.Unmarshal(res.YAML, &doc); err != nil {
				t.Fatal(err)
			}
			tun, ok := doc["tun"].(map[string]any)
			if !ok || tun["enable"] != false || tun["stack"] != "mixed" || tun["Enable"] != nil || doc["TUN"] != nil {
				t.Fatalf("unexpected TUN settings: %+v", tun)
			}
			if strings.Contains(strings.Join(res.Warnings, "\n"), "tun.enable") != tc.warn {
				t.Fatalf("unexpected warnings: %v", res.Warnings)
			}
		})
	}
}

func TestBuildExcludeFilter(t *testing.T) {
	def := BuildExcludeFilter(TypedPatch{})
	reDef := regexp.MustCompile(def)
	for _, match := range []string{"Expire: 2027-01-01", "Remaining Traffic 10GB", "剩余流量 20G", "官网地址", "到期提醒", "重置周期"} {
		if !reDef.MatchString(match) {
			t.Errorf("default filter should match %q (regex=%s)", match, def)
		}
	}
	for _, keep := range []string{"US-Node-01", "JP-Standard-1x", "SG-Fast-1.5x"} {
		if reDef.MatchString(keep) {
			t.Errorf("default filter must not match %q", keep)
		}
	}

	chipFilter := BuildExcludeFilter(TypedPatch{
		ExcludeHighRate:  true,
		ExcludeLowRate:   true,
		ExcludeRegions:   []string{"XX"},
		ExcludeProtocols: []string{"ssr"},
	})
	reChip := regexp.MustCompile(chipFilter)
	for _, match := range []string{"US 2x", "JP 3.5X", "HK 10x", "SG 2倍", "Node 0.1x", "Node 0.5X", "XX-01", "SSR-Node"} {
		if !reChip.MatchString(match) {
			t.Errorf("chip filter should match %q (regex=%s)", match, chipFilter)
		}
	}
	for _, keep := range []string{"US 1x", "US 1.5x", "JP-01", "v2ray-node", "HTTP2-Relay"} {
		if reChip.MatchString(keep) {
			t.Errorf("chip filter must not match %q (regex=%s)", keep, chipFilter)
		}
	}
}

func TestCompileBalancedAndLongConnAndGuardrails(t *testing.T) {
	baseYAML := `external-controller: 0.0.0.0:9090
dns:
  nameserver:
    - https://dns.example.invalid/dns-query#AutoPool
proxies:
  - name: "US-GRPC"
    type: vless
    network: grpc
    server: 198.51.100.1
    port: 443
    uuid: test-uuid-1
  - name: "JP-High-3x"
    type: trojan
    server: 198.51.100.2
    port: 443
    password: pw
  - name: "SG-Low-0.2x"
    type: ss
    server: 198.51.100.3
    port: 443
    password: pw
  - name: "Info 剩余流量 10GB"
    type: ss
    server: 198.51.100.4
    port: 443
    password: pw
  - name: "SelfLoopNode"
    type: vmess
    dialer-proxy: "SelfLoopNode"
    server: 198.51.100.5
    port: 443
  - name: "RelayExit"
    type: ss
    dialer-proxy: "RelayFront"
    server: 198.51.100.6
    port: 443
proxy-groups:
  - name: "AutoPool"
    type: url-test
    proxies:
      - "US-GRPC"
      - "JP-High-3x"
      - "SG-Low-0.2x"
      - "Info 剩余流量 10GB"
      - "AutoPool"
  - name: "RelayFront"
    type: url-test
    use:
      - provider_a
  - name: "UnusedAuto"
    type: url-test
    proxies:
      - "US-GRPC"
rules:
  - MATCH,AutoPool
`
	customYAML := `proxies:
  - name: "US-GRPC"
    udp: true
proxy-groups:
  - name: "AutoPool"
    interval: 120
log-level: warning
`
	res, err := Compile([]byte(baseYAML), Options{
		Preset: PresetLongConn,
		Patch: TypedPatch{
			MixedPort:       17890,
			ExcludeHighRate: true,
			ExcludeLowRate:  true,
			PrependRules:    []string{"DOMAIN,example.invalid,DIRECT"},
		},
		CustomYAML: []byte(customYAML),
		Secret:     "compiled-secret-xyz",
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if res.FilteredCount != 3 {
		t.Fatalf("expected FilteredCount=3 (3x, 0.2x, info), got %d", res.FilteredCount)
	}

	var doc map[string]any
	if err := yaml.Unmarshal(res.YAML, &doc); err != nil {
		t.Fatalf("unmarshal compiled YAML: %v", err)
	}

	// Safety guardrails: loopback controller + injected secret.
	if ctrl := asString(doc["external-controller"]); ctrl != "127.0.0.1:9090" {
		t.Fatalf("expected external-controller rewritten to 127.0.0.1:9090, got %q", ctrl)
	}
	if sec := asString(doc["secret"]); sec != "compiled-secret-xyz" {
		t.Fatalf("secret not injected: %q", sec)
	}

	// Preset balanced + long_conn fields.
	if doc["tcp-concurrent"] != true || doc["unified-delay"] != true {
		t.Fatalf("missing tcp-concurrent/unified-delay: %+v", doc)
	}
	if asInt(doc["keep-alive-idle"]) != 15 || asInt(doc["keep-alive-interval"]) != 15 {
		t.Fatalf("unexpected keep-alive values")
	}
	if sniffer, ok := asStringMap(doc["sniffer"]); !ok || sniffer["enable"] != true {
		t.Fatalf("missing sniffer configuration")
	}
	if asInt(doc["mixed-port"]) != 17890 || asString(doc["log-level"]) != "warning" {
		t.Fatalf("patch/custom YAML merge failed: mixed-port=%v log-level=%v", doc["mixed-port"], doc["log-level"])
	}

	// CustomYAML deep merge by name + gRPC ping-interval: 20 + self-loop removed.
	proxies := doc["proxies"].([]any)
	foundGRPC := false
	foundSelfFixed := false
	for _, raw := range proxies {
		p := raw.(map[string]any)
		if p["name"] == "US-GRPC" {
			foundGRPC = true
			if p["udp"] != true {
				t.Fatalf("custom YAML merge by name missed udp=true on US-GRPC")
			}
			goOpts, ok := asStringMap(p["grpc-opts"])
			if !ok || asInt(goOpts["ping-interval"]) != 20 {
				t.Fatalf("expected grpc-opts.ping-interval=20 on US-GRPC, got %+v", p["grpc-opts"])
			}
		}
		if p["name"] == "SelfLoopNode" {
			foundSelfFixed = true
			if _, stillHas := p["dialer-proxy"]; stillHas {
				t.Fatalf("self-referencing dialer-proxy was not stripped")
			}
		}
	}
	if !foundGRPC || !foundSelfFixed {
		t.Fatalf("missing expected proxies: grpc=%v self=%v", foundGRPC, foundSelfFixed)
	}

	// Proxy-group assertions: lazy=false, self-loop removed, exclude-filter applied, custom interval merged.
	groups := doc["proxy-groups"].([]any)
	for _, raw := range groups {
		g := raw.(map[string]any)
		if g["lazy"] != false {
			t.Fatalf("expected lazy=false on group %v under long_conn", g["name"])
		}
		if strings.TrimSpace(asString(g["exclude-filter"])) == "" {
			t.Fatalf("expected exclude-filter on group %v", g["name"])
		}
		if g["name"] == "AutoPool" {
			if asInt(g["interval"]) != 120 {
				t.Fatalf("expected custom interval=120 on AutoPool, got %v", g["interval"])
			}
			for _, m := range asStringSlice(g["proxies"]) {
				if m == "AutoPool" || m == "JP-High-3x" || m == "SG-Low-0.2x" || strings.Contains(m, "剩余") {
					t.Fatalf("AutoPool retained unexpected member %q", m)
				}
			}
		}
	}

	// PrependRules check.
	rules := asStringSlice(doc["rules"])
	if len(rules) < 2 || rules[0] != "DOMAIN,example.invalid,DIRECT" {
		t.Fatalf("unexpected rules: %+v", rules)
	}

	// Invariants pass cleanly.
	if res.Invariants == nil || res.Invariants.FailCount != 0 {
		t.Fatalf("expected zero invariant failures, got %+v", res.Invariants)
	}
	if len(res.Warnings) == 0 {
		t.Fatalf("expected warnings for rewritten controller and stripped self-loops")
	}
}

func TestCompileIsolationFailureAndScriptStripped(t *testing.T) {
	baseYAML := `script:
  code: "nope"
dns:
  nameserver:
    - https://dns.example.invalid/dns-query#Main
proxy-groups:
  - name: "Main"
    type: url-test
    use:
      - forbidden_prov
`
	res, err := Compile([]byte(baseYAML), Options{
		Preset: PresetBalanced,
		Isolation: []config.IsolationRule{
			{
				ID:                 "no_forbidden",
				Name:               "No Forbidden Provider",
				Groups:             []string{"Main"},
				ForbiddenProviders: []string{"forbidden_prov"},
			},
		},
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if res.Invariants == nil || res.Invariants.FailCount != 1 {
		t.Fatalf("expected 1 isolation failure, got %+v", res.Invariants)
	}
	if strings.Contains(string(res.YAML), "script:") {
		t.Fatalf("script field should be stripped from compiled YAML")
	}
	foundScriptWarn := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "script") {
			foundScriptWarn = true
		}
	}
	if !foundScriptWarn {
		t.Fatalf("expected warning about stripped script field, got %+v", res.Warnings)
	}
}

func TestPresetBalancedAndLongConnDefaultsAndOverrides(t *testing.T) {
	baseBalancedUnset := `proxies:
  - name: "US-01"
    type: ss
    server: 198.51.100.1
    port: 443
sniffer:
  enable: false
  sniff:
    HTTP:
      override-destination: false
`
	resBal, err := Compile([]byte(baseBalancedUnset), Options{Preset: PresetBalanced})
	if err != nil {
		t.Fatalf("Compile balanced unset: %v", err)
	}
	var docBal map[string]any
	if err := yaml.Unmarshal(resBal.YAML, &docBal); err != nil {
		t.Fatalf("unmarshal balanced: %v", err)
	}
	if asInt(docBal["keep-alive-idle"]) != 60 || asInt(docBal["keep-alive-interval"]) != 30 {
		t.Fatalf("balanced defaults want 60/30, got %v/%v", docBal["keep-alive-idle"], docBal["keep-alive-interval"])
	}
	// Explicit sniffer keys win over preset defaults; unset preset keys remain populated.
	sniffer := docBal["sniffer"].(map[string]any)
	if sniffer["enable"] != false {
		t.Fatalf("expected explicit sniffer.enable=false to win, got %v", sniffer["enable"])
	}
	sniffMap := sniffer["sniff"].(map[string]any)
	httpMap := sniffMap["HTTP"].(map[string]any)
	if httpMap["override-destination"] != false {
		t.Fatalf("expected explicit sniffer.sniff.HTTP.override-destination=false to win, got %v", httpMap["override-destination"])
	}
	if _, hasTLS := sniffMap["TLS"]; !hasTLS {
		t.Fatalf("expected default sniffer.sniff.TLS preserved")
	}
	dstCIDRs := asStringSlice(sniffer["skip-dst-address"])
	for _, want := range []string{"100.64.0.0/10", "198.18.0.0/15", "::1/128"} {
		found := false
		for _, c := range dstCIDRs {
			if c == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("skip-dst-address missing %q (got %v)", want, dstCIDRs)
		}
	}
	if len(asStringSlice(sniffer["skip-src-address"])) == 0 {
		t.Errorf("skip-src-address should remain populated pending live dual-mode testing")
	}

	// Explicit positive keep-alive values preserved in both balanced and long_conn.
	baseExplicitKA := `keep-alive-idle: 90
keep-alive-interval: 45
proxies:
  - name: "GRPC-Str"
    type: vless
    network: grpc
    server: 198.51.100.1
    port: 443
    grpc-opts:
      ping-interval: "30s"
  - name: "GRPC-Num"
    type: vless
    network: grpc
    server: 198.51.100.2
    port: 443
    grpc-opts:
      ping-interval: 15
  - name: "GRPC-Zero"
    type: vless
    network: grpc
    server: 198.51.100.3
    port: 443
    grpc-opts:
      ping-interval: 0
  - name: "GRPC-Empty"
    type: vless
    network: grpc
    server: 198.51.100.4
    port: 443
    grpc-opts:
      ping-interval: "   "
  - name: "GRPC-Neg"
    type: vless
    network: grpc
    server: 198.51.100.5
    port: 443
    grpc-opts:
      ping-interval: -5
  - name: "GRPC-Missing"
    type: vless
    network: grpc
    server: 198.51.100.6
    port: 443
`
	for _, preset := range []string{PresetBalanced, PresetLongConn} {
		resKA, err := Compile([]byte(baseExplicitKA), Options{Preset: preset})
		if err != nil {
			t.Fatalf("Compile %s explicit KA: %v", preset, err)
		}
		var doc map[string]any
		_ = yaml.Unmarshal(resKA.YAML, &doc)
		if asInt(doc["keep-alive-idle"]) != 90 || asInt(doc["keep-alive-interval"]) != 45 {
			t.Fatalf("%s should preserve positive keep-alive 90/45, got %v/%v", preset, doc["keep-alive-idle"], doc["keep-alive-interval"])
		}
		if preset == PresetLongConn {
			for _, raw := range doc["proxies"].([]any) {
				p := raw.(map[string]any)
				opts := p["grpc-opts"].(map[string]any)
				switch p["name"] {
				case "GRPC-Str":
					if got, ok := opts["ping-interval"].(string); !ok || got != "30s" {
						t.Errorf("GRPC-Str ping-interval want \"30s\", got %#v", opts["ping-interval"])
					}
				case "GRPC-Num":
					if asInt(opts["ping-interval"]) != 15 {
						t.Errorf("GRPC-Num ping-interval want 15, got %#v", opts["ping-interval"])
					}
				default:
					if asInt(opts["ping-interval"]) != 20 {
						t.Errorf("%v ping-interval want 20, got %#v", p["name"], opts["ping-interval"])
					}
				}
			}
		}
	}
}

func TestDNSLazyClosureAcrossAllUpstreamFieldsAndLoadBalance(t *testing.T) {
	baseYAML := `dns:
  nameserver:
    - https://223.5.5.5/dns-query
  fallback:
    - https://1.1.1.1/dns-query#LBFallback
  proxy-server-nameserver:
    - https://1.12.12.12/dns-query#LBProxyNS
  direct-nameserver:
    - https://223.5.5.5/dns-query#LBDirect
  nameserver-policy:
    "+.a.example": https://223.5.5.5/dns-query#LBPolicyStr
    "+.b.example":
      - https://223.5.5.5/dns-query#LBPolicyList
proxies:
  - name: "US-01"
    type: ss
    server: 198.51.100.1
    port: 443
proxy-groups:
  - { name: LBFallback, type: load-balance, proxies: [US-01] }
  - { name: LBProxyNS, type: load-balance, proxies: [US-01] }
  - { name: LBDirect, type: load-balance, proxies: [US-01] }
  - { name: LBPolicyStr, type: load-balance, proxies: [US-01] }
  - { name: LBPolicyList, type: load-balance, proxies: [US-01] }
  - { name: UnboundLB, type: load-balance, proxies: [US-01] }
rules:
  - MATCH,LBFallback
`
	res, err := Compile([]byte(baseYAML), Options{Preset: PresetBalanced})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if res.Invariants == nil || res.Invariants.FailCount != 0 {
		t.Fatalf("expected 0 invariant failures, got %+v", res.Invariants)
	}
	var doc map[string]any
	_ = yaml.Unmarshal(res.YAML, &doc)
	for _, raw := range doc["proxy-groups"].([]any) {
		g := raw.(map[string]any)
		name := asString(g["name"])
		if name == "UnboundLB" {
			if _, hasLazy := g["lazy"]; hasLazy {
				t.Errorf("UnboundLB should not be forced lazy: false under balanced preset")
			}
			continue
		}
		if g["lazy"] != false {
			t.Errorf("DNS-bound load-balance group %q must have lazy: false, got %v", name, g["lazy"])
		}
	}

	// Verify Compile reports dns_no_loop failure when fallback binds to a dialer-proxy group.
	badYAML := `dns:
  nameserver:
    - https://223.5.5.5/dns-query
  fallback:
    - https://1.1.1.1/dns-query#ExitGroup
proxies:
  - { name: ExitNode, type: vmess, dialer-proxy: FrontGroup, server: 198.51.100.1, port: 443 }
  - { name: FrontNode, type: ss, server: 198.51.100.2, port: 443 }
proxy-groups:
  - { name: ExitGroup, type: select, proxies: [ExitNode] }
  - { name: FrontGroup, type: url-test, proxies: [FrontNode] }
rules:
  - MATCH,ExitGroup
`
	badRes, err := Compile([]byte(badYAML), Options{Preset: PresetBalanced})
	if err != nil {
		t.Fatalf("Compile badYAML: %v", err)
	}
	if badRes.Invariants == nil || badRes.Invariants.FailCount == 0 {
		t.Fatalf("expected dns_no_loop failure for fallback -> dialer-proxy, got %+v", badRes.Invariants)
	}
}

func TestNonIntegerGRPCPingIntervalWarningPreservesValue(t *testing.T) {
	baseYAML := `proxies:
  - name: "GRPC-BadStr"
    type: vless
    network: grpc
    server: 198.51.100.1
    port: 443
    grpc-opts:
      ping-interval: "30s"
  - name: "GRPC-IntStr"
    type: vless
    network: grpc
    server: 198.51.100.2
    port: 443
    grpc-opts:
      ping-interval: "30"
  - name: "GRPC-Int"
    type: vless
    network: grpc
    server: 198.51.100.3
    port: 443
    grpc-opts:
      ping-interval: 20
`
	customYAML := `proxies:
  - name: "GRPC-CustomBad"
    type: vless
    network: grpc
    server: 198.51.100.4
    port: 443
    grpc-opts:
      ping-interval: "1m"
`
	for _, preset := range []string{PresetBalanced, PresetLongConn} {
		res, err := Compile([]byte(baseYAML), Options{
			Preset:     preset,
			CustomYAML: []byte(customYAML),
		})
		if err != nil {
			t.Fatalf("Compile(%s): %v", preset, err)
		}

		var doc map[string]any
		if err := yaml.Unmarshal(res.YAML, &doc); err != nil {
			t.Fatalf("unmarshal(%s): %v", preset, err)
		}
		gotVals := make(map[string]any)
		for _, raw := range doc["proxies"].([]any) {
			p := raw.(map[string]any)
			opts := p["grpc-opts"].(map[string]any)
			gotVals[asString(p["name"])] = opts["ping-interval"]
		}
		if got, ok := gotVals["GRPC-BadStr"].(string); !ok || got != "30s" {
			t.Errorf("%s: GRPC-BadStr ping-interval want untouched \"30s\", got %#v", preset, gotVals["GRPC-BadStr"])
		}
		if got, ok := gotVals["GRPC-CustomBad"].(string); !ok || got != "1m" {
			t.Errorf("%s: GRPC-CustomBad ping-interval want untouched \"1m\", got %#v", preset, gotVals["GRPC-CustomBad"])
		}

		wantBad := `proxy "GRPC-BadStr" has non-integer grpc-opts.ping-interval "30s"; Mihomo requires integer seconds`
		wantCustom := `proxy "GRPC-CustomBad" has non-integer grpc-opts.ping-interval "1m"; Mihomo requires integer seconds`
		foundBad, foundCustom := false, false
		for _, w := range res.Warnings {
			if w == wantBad {
				foundBad = true
			}
			if w == wantCustom {
				foundCustom = true
			}
			if strings.Contains(w, "GRPC-IntStr") || strings.Contains(w, "GRPC-Int") {
				t.Errorf("%s: unexpected ping-interval warning for valid value: %q", preset, w)
			}
		}
		if !foundBad || !foundCustom {
			t.Errorf("%s: missing expected warnings (bad=%v custom=%v), got %+v", preset, foundBad, foundCustom, res.Warnings)
		}
	}
}

func TestCustomYAMLPrependAppendRulesAndBareRulesWarning(t *testing.T) {
	baseYAML := `proxies:
  - name: "US-01"
    type: ss
    server: 198.51.100.1
    port: 443
proxy-groups:
  - name: "Proxy"
    type: select
    proxies:
      - "US-01"
rules:
  - DOMAIN-SUFFIX,base.example,Proxy
  - MATCH,Proxy
`

	// 1. prepend-rules / append-rules preserve L1/L1b/base rules and strip synthetic keys.
	res, err := Compile([]byte(baseYAML), Options{
		GlobalPrependRules: []string{"DOMAIN,global.example,DIRECT"},
		Patch: TypedPatch{
			PrependRules: []string{"DOMAIN,profile.example,DIRECT"},
		},
		CustomYAML: []byte(`prepend-rules:
  - DOMAIN,custom-pre.example,DIRECT
  - "  "
append-rules:
  - DOMAIN,custom-post.example,REJECT
`),
	})
	if err != nil {
		t.Fatalf("Compile prepend/append: %v", err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(res.YAML, &doc); err != nil {
		t.Fatalf("unmarshal YAML: %v", err)
	}
	if _, leaked := doc["prepend-rules"]; leaked {
		t.Fatalf("synthetic key prepend-rules leaked into compiled YAML")
	}
	if _, leaked := doc["append-rules"]; leaked {
		t.Fatalf("synthetic key append-rules leaked into compiled YAML")
	}
	wantRules := []string{
		"DOMAIN,custom-pre.example,DIRECT",
		"DOMAIN,global.example,DIRECT",
		"DOMAIN,profile.example,DIRECT",
		"DOMAIN-SUFFIX,base.example,Proxy",
		"DOMAIN,custom-post.example,REJECT",
		"MATCH,Proxy",
	}
	gotRules := asStringSlice(doc["rules"])
	if len(gotRules) != len(wantRules) {
		t.Fatalf("rules len=%d (%v), want %d (%v)", len(gotRules), gotRules, len(wantRules), wantRules)
	}
	for i := range wantRules {
		if gotRules[i] != wantRules[i] {
			t.Errorf("rules[%d]=%q, want %q", i, gotRules[i], wantRules[i])
		}
	}
	foundAfterMatchWarn := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "append-rules") && strings.Contains(w, "MATCH") {
			foundAfterMatchWarn = true
			break
		}
	}
	if !foundAfterMatchWarn {
		t.Errorf("expected warning for append-rules after MATCH, got %v", res.Warnings)
	}

	// 2. Bare rules: preserves replacement AND emits unmistakable warning.
	resBare, err := Compile([]byte(baseYAML), Options{
		GlobalPrependRules: []string{"DOMAIN,global.example,DIRECT"},
		Patch: TypedPatch{
			PrependRules: []string{"DOMAIN,profile.example,DIRECT"},
		},
		CustomYAML: []byte(`rules:
  - MATCH,DIRECT
`),
	})
	if err != nil {
		t.Fatalf("Compile bare rules: %v", err)
	}
	var docBare map[string]any
	if err := yaml.Unmarshal(resBare.YAML, &docBare); err != nil {
		t.Fatalf("unmarshal bare YAML: %v", err)
	}
	bareRules := asStringSlice(docBare["rules"])
	if len(bareRules) != 1 || bareRules[0] != "MATCH,DIRECT" {
		t.Fatalf("expected bare rules replacement [MATCH,DIRECT], got %v", bareRules)
	}
	foundBareWarn := false
	for _, w := range resBare.Warnings {
		if strings.Contains(w, `rules:`) && strings.Contains(w, "4 existing rules") && strings.Contains(w, "prepend-rules") && strings.Contains(w, "append-rules") {
			foundBareWarn = true
			break
		}
	}
	if !foundBareWarn {
		t.Fatalf("expected warning explaining bare rules: replaced 4 existing rules, got %v", resBare.Warnings)
	}

	// 3. Bare empty rules: [] still warns and non-list prepend-rules is stripped with warning.
	resEmpty, err := Compile([]byte(baseYAML), Options{
		CustomYAML: []byte("prepend-rules: oops\nrules: []\n"),
	})
	if err != nil {
		t.Fatalf("Compile empty rules: %v", err)
	}
	var docEmpty map[string]any
	if err := yaml.Unmarshal(resEmpty.YAML, &docEmpty); err != nil {
		t.Fatalf("unmarshal empty YAML: %v", err)
	}
	if _, leaked := docEmpty["prepend-rules"]; leaked {
		t.Fatalf("bad-typed prepend-rules leaked into compiled YAML")
	}
	foundBadTypeWarn, foundEmptyWarn := false, false
	for _, w := range resEmpty.Warnings {
		if strings.Contains(w, "prepend-rules") && strings.Contains(w, "list of strings") {
			foundBadTypeWarn = true
		}
		if strings.Contains(w, `rules:`) && strings.Contains(w, "2 existing rules") {
			foundEmptyWarn = true
		}
	}
	if !foundBadTypeWarn || !foundEmptyWarn {
		t.Fatalf("missing warnings (badType=%v empty=%v): %v", foundBadTypeWarn, foundEmptyWarn, resEmpty.Warnings)
	}
}
