package compiler

import (
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"starline/internal/config"
)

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
