package compiler

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"starline/internal/rulesets"
)

func boolPtr(b bool) *bool { return &b }

func TestCompileStarlineStandardTemplateFull(t *testing.T) {
	rawYAML := `proxies:
  - name: "剩余流量：120 GB"
    type: ss
    server: 198.51.100.1
    port: 443
  - name: "🇭🇰 香港 01"
    type: trojan
    server: 198.51.100.2
    port: 443
  - name: "🇹🇼 台湾 01"
    type: vless
    server: 198.51.100.3
    port: 443
  - name: "🇸🇬 新加坡 01"
    type: vless
    server: 198.51.100.4
    port: 443
  - name: "🇯🇵 日本 01 3x"
    type: ss
    server: 198.51.100.5
    port: 443
  - name: "🇺🇸 美国 01"
    type: hysteria2
    server: 198.51.100.6
    port: 443
  - name: "🇬🇧 伦敦 01"
    type: vmess
    server: 198.51.100.7
    port: 443
  - name: "Mystery Edge"
    type: trojan
    server: 198.51.100.8
    port: 443
dns:
  nameserver:
    - https://dns.example.invalid/dns-query#OldRemovedGroup
`
	res, err := Compile([]byte(rawYAML), Options{
		Preset:             PresetLongConn,
		GlobalPrependRules: []string{"DOMAIN-SUFFIX,global.example,DIRECT"},
		Patch: TypedPatch{
			RuleTemplate:    RuleTemplateStarlineStandard,
			ExcludeHighRate: true,
			RulesetMirror:   rulesets.MirrorGitHub,
			PrependRules:    []string{"DOMAIN-SUFFIX,profile.example,REJECT"},
		},
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if res.FilteredCount != 2 {
		t.Fatalf("expected FilteredCount=2 (info + 3x), got %d", res.FilteredCount)
	}
	if res.Invariants == nil || res.Invariants.FailCount != 0 {
		t.Fatalf("expected 0 invariant failures, got %+v", res.Invariants)
	}

	var doc map[string]any
	if err := yaml.Unmarshal(res.YAML, &doc); err != nil {
		t.Fatalf("unmarshal YAML: %v", err)
	}

	// Proxies preserved.
	proxies := doc["proxies"].([]any)
	if len(proxies) != 8 {
		t.Fatalf("expected all 8 raw proxies preserved, got %d", len(proxies))
	}

	// Group verification.
	groupsByName := make(map[string]map[string]any)
	for _, raw := range doc["proxy-groups"].([]any) {
		g := raw.(map[string]any)
		name := asString(g["name"])
		members := asStringSlice(g["proxies"])
		if len(members) == 0 {
			t.Fatalf("group %q must not be empty", name)
		}
		groupsByName[name] = g
	}

	// Only non-empty region pools should exist (KR and JP were empty / filtered).
	for _, want := range []string{
		rulesets.GroupProxy,
		rulesets.GroupAI,
		rulesets.GroupDev,
		rulesets.GroupStreaming,
		rulesets.GroupIM,
		rulesets.GroupAds,
		rulesets.GroupDirect,
		rulesets.GroupFallback,
		rulesets.GroupAuto,
		rulesets.GroupNonHKAuto,
		"🇭🇰 香港自动",
		"🇹🇼 台湾自动",
		"🇸🇬 新加坡自动",
		"🇺🇸 美国自动",
		"🇪🇺 欧洲自动",
		"🌐 其他地区",
	} {
		if _, ok := groupsByName[want]; !ok {
			t.Errorf("missing expected group %q", want)
		}
	}
	for _, forbid := range []string{"🇯🇵 日本自动", "🇰🇷 韩国自动"} {
		if _, ok := groupsByName[forbid]; ok {
			t.Errorf("unexpected empty/filtered region pool %q", forbid)
		}
	}

	// GroupAI prioritizes NonHKAuto and excludes HK nodes from NonHKAuto.
	aiMembers := asStringSlice(groupsByName[rulesets.GroupAI]["proxies"])
	if aiMembers[0] != rulesets.GroupNonHKAuto {
		t.Fatalf("GroupAI should lead with GroupNonHKAuto, got %v", aiMembers)
	}
	for _, m := range asStringSlice(groupsByName[rulesets.GroupNonHKAuto]["proxies"]) {
		if strings.Contains(m, "香港") {
			t.Fatalf("GroupNonHKAuto must exclude HK node %q", m)
		}
	}

	// Verify all url-test groups have lazy: false, and check interval/tolerance tuning.
	for name, g := range groupsByName {
		if asString(g["type"]) != "url-test" {
			continue
		}
		if g["lazy"] != false {
			t.Errorf("url-test group %q must have lazy: false", name)
		}
		switch name {
		case rulesets.GroupAuto:
			if asInt(g["interval"]) != 300 || asInt(g["tolerance"]) != 50 {
				t.Errorf("GroupAuto want interval=300 tolerance=50, got interval=%v tolerance=%v", g["interval"], g["tolerance"])
			}
		case rulesets.GroupNonHKAuto:
			if asInt(g["interval"]) != 300 || asInt(g["tolerance"]) != 120 {
				t.Errorf("GroupNonHKAuto want interval=300 tolerance=120, got interval=%v tolerance=%v", g["interval"], g["tolerance"])
			}
		default:
			if asInt(g["interval"]) != 600 || asInt(g["tolerance"]) != 50 {
				t.Errorf("region pool %q want interval=600 tolerance=50, got interval=%v tolerance=%v", name, g["interval"], g["tolerance"])
			}
		}
	}

	// Verify no dangling group refs.
	validRef := make(map[string]bool)
	for _, raw := range proxies {
		validRef[asString(raw.(map[string]any)["name"])] = true
	}
	for name := range groupsByName {
		validRef[name] = true
	}
	for _, b := range []string{"DIRECT", "REJECT", "REJECT-DROP", "PASS"} {
		validRef[b] = true
	}
	for name, g := range groupsByName {
		for _, m := range asStringSlice(g["proxies"]) {
			if !validRef[m] {
				t.Errorf("group %q has dangling member reference %q", name, m)
			}
		}
	}

	// Rule providers use github mirror URL.
	rp, ok := asStringMap(doc["rule-providers"])
	if !ok || len(rp) != len(rulesets.Providers()) {
		t.Fatalf("expected %d rule-providers, got %d", len(rulesets.Providers()), len(rp))
	}
	aiProv := rp["sl-ai"].(map[string]any)
	if !strings.HasPrefix(asString(aiProv["url"]), "https://raw.githubusercontent.com/") {
		t.Fatalf("expected GitHub mirror URL, got %q", aiProv["url"])
	}

	// Rules priority: GlobalPrependRules (Layer 1a) -> PrependRules (Layer 1b) -> template rules.
	rules := asStringSlice(doc["rules"])
	if rules[0] != "DOMAIN-SUFFIX,global.example,DIRECT" {
		t.Fatalf("rules[0] want global rule, got %q", rules[0])
	}
	if rules[1] != "DOMAIN-SUFFIX,profile.example,REJECT" {
		t.Fatalf("rules[1] want profile prepend rule, got %q", rules[1])
	}
	if rules[2] != "RULE-SET,sl-private-domain,DIRECT" {
		t.Fatalf("rules[2] want sl-private-domain, got %q", rules[2])
	}
	if rules[len(rules)-1] != "MATCH,"+rulesets.GroupFallback {
		t.Fatalf("last rule want MATCH,%s, got %q", rulesets.GroupFallback, rules[len(rules)-1])
	}
	// New OpenAI/ChatGPT patch domains must be emitted under starline_standard (ai module).
	for _, d := range []string{"ab.chatgpt.com", "ios.chat.openai.com", "api.openai.com"} {
		want := "DOMAIN-SUFFIX," + d + "," + rulesets.GroupAI
		found := false
		for _, r := range rules {
			if r == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("starline_standard missing AI patch rule %q", want)
		}
	}
}

func TestCompileStarlineStandardAllHKAndDisabledModules(t *testing.T) {
	rawYAML := `proxies:
  - name: "HK-01"
    type: ss
    server: 198.51.100.1
    port: 443
`
	res, err := Compile([]byte(rawYAML), Options{
		Patch: TypedPatch{
			RuleTemplate:      RuleTemplateStarlineStandard,
			EnableAI:          boolPtr(true),
			EnableDev:         boolPtr(false),
			EnableStreaming:   boolPtr(false),
			EnableIM:          boolPtr(false),
			EnableAdsBlock:    boolPtr(false),
			EnableChinaDirect: boolPtr(false),
		},
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if res.Invariants == nil || res.Invariants.FailCount != 0 {
		t.Fatalf("expected 0 invariant failures, got %+v", res.Invariants)
	}

	var doc map[string]any
	if err := yaml.Unmarshal(res.YAML, &doc); err != nil {
		t.Fatalf("unmarshal YAML: %v", err)
	}

	groupsByName := make(map[string]map[string]any)
	for _, raw := range doc["proxy-groups"].([]any) {
		g := raw.(map[string]any)
		groupsByName[asString(g["name"])] = g
	}
	if _, ok := groupsByName[rulesets.GroupNonHKAuto]; ok {
		t.Fatalf("GroupNonHKAuto must not be created when all proxies are HK")
	}
	for _, absent := range []string{rulesets.GroupDev, rulesets.GroupStreaming, rulesets.GroupIM, rulesets.GroupAds} {
		if _, ok := groupsByName[absent]; ok {
			t.Fatalf("disabled group %q should not be emitted", absent)
		}
	}
	aiMembers := asStringSlice(groupsByName[rulesets.GroupAI]["proxies"])
	if aiMembers[0] != rulesets.GroupAuto {
		t.Fatalf("when all proxies are HK, GroupAI should fall back to GroupAuto, got %v", aiMembers)
	}

	// Dev patch domains should route to GroupAI when Dev is disabled & AI is enabled.
	rules := asStringSlice(doc["rules"])
	foundDevRoutedToAI := false
	for _, r := range rules {
		if r == "DOMAIN-SUFFIX,huggingface.co,"+rulesets.GroupAI {
			foundDevRoutedToAI = true
		}
		if strings.Contains(r, "sl-youtube") || strings.Contains(r, "sl-ads") || strings.Contains(r, "sl-cn-domain") {
			t.Fatalf("disabled module rule emitted: %q", r)
		}
	}
	if !foundDevRoutedToAI {
		t.Fatalf("expected DevPatchDomains routed to GroupAI when dev disabled")
	}

	// Default safe DNS was injected with fake-ip-filter, nameserver-policy, domestic direct-nameserver, and no unproxied overseas fallback.
	dnsMap, ok := asStringMap(doc["dns"])
	if !ok || dnsMap["enable"] != true || len(asStringSlice(dnsMap["nameserver"])) == 0 {
		t.Fatalf("expected safe default DNS injected, got %+v", doc["dns"])
	}
	if _, hasFallback := dnsMap["fallback"]; hasFallback {
		t.Fatalf("defaultSafeDNS should not inject unproxied overseas fallback, got %+v", dnsMap["fallback"])
	}
	directNS := asStringSlice(dnsMap["direct-nameserver"])
	if len(directNS) != 2 || !strings.Contains(directNS[0], "223.5.5.5") {
		t.Fatalf("expected domestic direct-nameserver, got %+v", directNS)
	}
	fakeIPFilter := asStringSlice(dnsMap["fake-ip-filter"])
	for _, want := range []string{"+.lan", "+.local", "localhost.ptlogin2.qq.com", "+.msftconnecttest.com", "+.msftncsi.com", "time.*.com", "ntp.*.com", "+.pool.ntp.org", "stun.*.*", "stun.*.*.*"} {
		found := false
		for _, item := range fakeIPFilter {
			if item == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("defaultSafeDNS missing fake-ip-filter entry %q (got %v)", want, fakeIPFilter)
		}
	}
	nsPolicy, ok := asStringMap(dnsMap["nameserver-policy"])
	if !ok || asString(nsPolicy["+.lan"]) != "system" || asString(nsPolicy["+.local"]) != "system" {
		t.Fatalf("defaultSafeDNS missing +.lan/+.local -> system policy, got %+v", dnsMap["nameserver-policy"])
	}
}

func TestEnsureSafeDNSDanglingRefsAllUpstreamFields(t *testing.T) {
	rawYAML := `proxies:
  - name: "🇺🇸 美国 01"
    type: vless
    server: 198.51.100.1
    port: 443
dns:
  enable: true
  nameserver:
    - https://223.5.5.5/dns-query#OldMainGroup
  fallback:
    - https://1.1.1.1/dns-query#OldFallbackGroup
    - "#OnlyDanglingGroup"
  proxy-server-nameserver:
    - https://1.12.12.12/dns-query#OldProxyNSGroup
  direct-nameserver:
    - https://223.5.5.5/dns-query#OldDirectGroup
  nameserver-policy:
    "+.scalar.example": https://223.5.5.5/dns-query#OldPolicyScalarGroup
    "+.list.example":
      - https://223.5.5.5/dns-query#OldPolicyListGroup
      - https://1.12.12.12/dns-query#DIRECT
    "+.onlydangling.example": "#GoneOnly"
    "+.lan": system
`
	res, err := Compile([]byte(rawYAML), Options{
		Patch: TypedPatch{RuleTemplate: RuleTemplateStarlineStandard},
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if res.Invariants == nil || res.Invariants.FailCount != 0 {
		t.Fatalf("expected 0 invariant failures, got %+v", res.Invariants)
	}
	for _, grp := range []string{"OldMainGroup", "OldFallbackGroup", "OnlyDanglingGroup", "OldProxyNSGroup", "OldDirectGroup", "OldPolicyScalarGroup", "OldPolicyListGroup", "GoneOnly"} {
		found := false
		for _, w := range res.Warnings {
			if strings.Contains(w, grp) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected warning for dangling group %q, got warnings=%v", grp, res.Warnings)
		}
	}

	var doc map[string]any
	if err := yaml.Unmarshal(res.YAML, &doc); err != nil {
		t.Fatalf("unmarshal YAML: %v", err)
	}
	dnsMap := doc["dns"].(map[string]any)
	if got := asStringSlice(dnsMap["nameserver"]); len(got) != 1 || got[0] != "https://223.5.5.5/dns-query" {
		t.Errorf("unexpected nameserver: %v", got)
	}
	if got := asStringSlice(dnsMap["fallback"]); len(got) != 1 || got[0] != "https://1.1.1.1/dns-query" {
		t.Errorf("unexpected fallback: %v", got)
	}
	if got := asStringSlice(dnsMap["proxy-server-nameserver"]); len(got) != 1 || got[0] != "https://1.12.12.12/dns-query" {
		t.Errorf("unexpected proxy-server-nameserver: %v", got)
	}
	if got := asStringSlice(dnsMap["direct-nameserver"]); len(got) != 1 || got[0] != "https://223.5.5.5/dns-query" {
		t.Errorf("unexpected direct-nameserver: %v", got)
	}
	pol := dnsMap["nameserver-policy"].(map[string]any)
	if asString(pol["+.scalar.example"]) != "https://223.5.5.5/dns-query" {
		t.Errorf("unexpected scalar policy: %v", pol["+.scalar.example"])
	}
	if got := asStringSlice(pol["+.list.example"]); len(got) != 2 || got[0] != "https://223.5.5.5/dns-query" || got[1] != "https://1.12.12.12/dns-query#DIRECT" {
		t.Errorf("unexpected list policy: %v", got)
	}
	if _, stillHas := pol["+.onlydangling.example"]; stillHas {
		t.Errorf("expected +.onlydangling.example deleted when stripped empty")
	}
	if asString(pol["+.lan"]) != "system" {
		t.Errorf("expected +.lan=system preserved, got %v", pol["+.lan"])
	}
}

func TestCompileStarlineStandardFilterAllFallbackAndPreserveModeGlobalPrepend(t *testing.T) {
	rawYAML := `proxies:
  - name: "Only-High-5x"
    type: ss
    server: 198.51.100.1
    port: 443
proxy-groups:
  - name: "Existing"
    type: select
    proxies:
      - "Only-High-5x"
rules:
  - MATCH,Existing
`
	// starline_standard fallback when filter removes all proxies.
	res, err := Compile([]byte(rawYAML), Options{
		Patch: TypedPatch{
			RuleTemplate:    RuleTemplateStarlineStandard,
			ExcludeHighRate: true,
		},
	})
	if err != nil {
		t.Fatalf("Compile starline_standard: %v", err)
	}
	if res.FilteredCount != 1 {
		t.Fatalf("expected FilteredCount=1, got %d", res.FilteredCount)
	}
	foundWarn := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "excluded every proxy") {
			foundWarn = true
		}
	}
	if !foundWarn {
		t.Fatalf("expected fallback warning, got %v", res.Warnings)
	}

	// preserve mode: GlobalPrependRules above PrependRules above base rules.
	resPreserve, err := Compile([]byte(rawYAML), Options{
		GlobalPrependRules: []string{"DOMAIN-SUFFIX,global.test,DIRECT"},
		Patch: TypedPatch{
			PrependRules: []string{"DOMAIN-SUFFIX,local.test,REJECT"},
		},
	})
	if err != nil {
		t.Fatalf("Compile preserve: %v", err)
	}
	var doc map[string]any
	_ = yaml.Unmarshal(resPreserve.YAML, &doc)
	rules := asStringSlice(doc["rules"])
	if len(rules) != 3 || rules[0] != "DOMAIN-SUFFIX,global.test,DIRECT" || rules[1] != "DOMAIN-SUFFIX,local.test,REJECT" || rules[2] != "MATCH,Existing" {
		t.Fatalf("unexpected preserve rules order: %v", rules)
	}
}
