package nodes

import (
	"reflect"
	"testing"
)

func TestParseNodeLabel_Builtins(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"DIRECT", "DIRECT"},
		{"direct", "DIRECT"},
		{" Reject ", "REJECT"},
		{"reject-drop", "REJECT-DROP"},
		{"PASS", "PASS"},
		{"compatible", "COMPATIBLE"},
	} {
		got := ParseNodeLabel(tc.raw, "")
		if !got.IsBuiltin || got.CleanName != tc.want || got.RawName != tc.raw || got.IsInfoNode {
			t.Errorf("ParseNodeLabel(%q) = %+v, want builtin %q", tc.raw, got, tc.want)
		}
	}
}

func TestParseNodeLabel_Empty(t *testing.T) {
	got := ParseNodeLabel("   ", "")
	if got.CleanName != "" || got.RawName != "   " || got.IsBuiltin || got.IsInfoNode {
		t.Fatalf("unexpected result for blank input: %+v", got)
	}
}

func TestParseNodeLabel_FlagsBracketsAndCleanup(t *testing.T) {
	tests := []struct {
		name    string
		rawName string
		rawType string
		want    ParsedNode
	}{
		{
			name:    "flag emoji + duplicate region code + multiplier + protocol suffix",
			rawName: "🇭🇰 [Alpha] 香港 HK-01 2X - HY2",
			rawType: "",
			want: ParsedNode{
				RawName:     "🇭🇰 [Alpha] 香港 HK-01 2X - HY2",
				CleanName:   "香港-01",
				ProviderTag: "Alpha",
				RegionCode:  "HK",
				Protocol:    "HY2",
				Multiplier:  "2x",
			},
		},
		{
			name:    "GB flag converts to UK and rawType overrides name",
			rawName: "🇬🇧 London-01",
			rawType: "vless",
			want: ParsedNode{
				RawName:    "🇬🇧 London-01",
				CleanName:  "London-01",
				RegionCode: "UK",
				Protocol:   "VLESS",
			},
		},
		{
			name:    "leading rate and provider brackets with Chinese multiplier",
			rawName: "[0.5倍][Beta] 日本JP-02",
			rawType: "anytls",
			want: ParsedNode{
				RawName:     "[0.5倍][Beta] 日本JP-02",
				CleanName:   "日本-02",
				ProviderTag: "Beta",
				RegionCode:  "JP",
				Protocol:    "AnyTLS",
				Multiplier:  "0.5x",
			},
		},
		{
			name:    "trailing bracket multiplier",
			rawName: "狮城-SG-02 [0.1x]",
			rawType: "vmess",
			want: ParsedNode{
				RawName:    "狮城-SG-02 [0.1x]",
				CleanName:  "狮城-02",
				RegionCode: "SG",
				Protocol:   "VMess",
				Multiplier: "0.1x",
			},
		},
		{
			name:    "fullwidth bracket provider tag trailing",
			rawName: "美国 USA-01 【Gamma】",
			rawType: "trojan",
			want: ParsedNode{
				RawName:     "美国 USA-01 【Gamma】",
				CleanName:   "美国-01",
				ProviderTag: "Gamma",
				RegionCode:  "US",
				Protocol:    "Trojan",
			},
		},
		{
			name:    "group rawType is ignored and falls back to name token",
			rawName: "TW-Taipei-03-SS",
			rawType: "Selector",
			want: ParsedNode{
				RawName:    "TW-Taipei-03-SS",
				CleanName:  "Taipei-03",
				RegionCode: "TW",
				Protocol:   "SS",
			},
		},
		{
			name:    "word boundaries prevent false US match inside custom/trust",
			rawName: "Custom Trust Node",
			rawType: "socks5",
			want: ParsedNode{
				RawName:   "Custom Trust Node",
				CleanName: "Custom Trust Node",
				Protocol:  "SOCKS",
			},
		},
		{
			name:    "indonesia matches ID rather than IN",
			rawName: "印度尼西亚-01",
			rawType: "ss",
			want: ParsedNode{
				RawName:    "印度尼西亚-01",
				CleanName:  "印度尼西亚-01",
				RegionCode: "ID",
				Protocol:   "SS",
			},
		},
		{
			name:    "china keyword maps to CN",
			rawName: "上海中转-01",
			rawType: "trojan",
			want: ParsedNode{
				RawName:    "上海中转-01",
				CleanName:  "上海中转-01",
				RegionCode: "CN",
				Protocol:   "Trojan",
			},
		},
		{
			name:    "bracket tag over 20 runes is not treated as ProviderTag",
			rawName: "[ThisProviderTagIsWayTooLongToExtract] SG-01",
			rawType: "vless",
			want: ParsedNode{
				RawName:    "[ThisProviderTagIsWayTooLongToExtract] SG-01",
				CleanName:  "[ThisProviderTagIsWayTooLongToExtract] SG-01",
				RegionCode: "SG",
				Protocol:   "VLESS",
			},
		},
		{
			name:    "leading region bracket is stripped into RegionCode, not ProviderTag",
			rawName: "[USA] LA-Edge-01",
			rawType: "tuic",
			want: ParsedNode{
				RawName:    "[USA] LA-Edge-01",
				CleanName:  "LA-Edge-01",
				RegionCode: "US",
				Protocol:   "TUIC",
			},
		},
		{
			name:    "inline protocol token detected without stripping mid-name",
			rawName: "KR-Seoul-WireGuard-VIP",
			rawType: "",
			want: ParsedNode{
				RawName:    "KR-Seoul-WireGuard-VIP",
				CleanName:  "Seoul-WireGuard-VIP",
				RegionCode: "KR",
				Protocol:   "WG",
			},
		},
		{
			name:    "Chinese inline multiplier with suffix text",
			rawName: "德国DE 4倍专线",
			rawType: "hysteria2",
			want: ParsedNode{
				RawName:    "德国DE 4倍专线",
				CleanName:  "德国 专线",
				RegionCode: "DE",
				Protocol:   "HY2",
				Multiplier: "4x",
			},
		},
		{
			name:    "all supported fallback protocol tokens",
			rawName: "FR-01-Reality",
			rawType: "",
			want: ParsedNode{
				RawName:    "FR-01-Reality",
				CleanName:  "FR-01",
				RegionCode: "FR",
				Protocol:   "Reality",
			},
		},
		{
			name:    "fallback cleanName preserves trimmed raw when stripping empties it",
			rawName: "🇺🇸 [US]",
			rawType: "vmess",
			want: ParsedNode{
				RawName:    "🇺🇸 [US]",
				CleanName:  "🇺🇸 [US]",
				RegionCode: "US",
				Protocol:   "VMess",
			},
		},
		{
			name:    "ambiguous lowercase code in normal phrase does not trigger region",
			rawName: "Access in no time",
			rawType: "http",
			want: ParsedNode{
				RawName:   "Access in no time",
				CleanName: "Access in no time",
				Protocol:  "HTTP",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseNodeLabel(tc.rawName, tc.rawType)
			if got != tc.want {
				t.Errorf("ParseNodeLabel(%q, %q)\n got: %+v\nwant: %+v", tc.rawName, tc.rawType, got, tc.want)
			}
		})
	}
}

func TestParseNodeLabel_InfoNodes(t *testing.T) {
	infoCases := []string{
		"剩余流量：120.5 GB",
		"套餐到期：2026-12-31",
		"官网: https://example.com",
		"距离下次重置剩余：15 天",
		"Expire: 2027-01-15",
		"Traffic Remaining 88GB",
		"Traffic: 125 GiB",
		"流量：50%",
		"Please renew subscription",
		"Valid until 2027-03-01",
		"截止 2026-11-30",
		"防失联网址发布页",
		"客服群组通知公告",
		"订阅已过期请续费",
	}
	for _, raw := range infoCases {
		got := ParseNodeLabel(raw, "ss")
		if !got.IsInfoNode {
			t.Errorf("expected IsInfoNode=true for %q, got %+v", raw, got)
		}
	}

	// Ensure info URL does not falsely detect HTTP protocol from https://
	gotURL := ParseNodeLabel("官网: https://example.com", "")
	if gotURL.Protocol != "" {
		t.Errorf("expected empty Protocol for URL info node, got %q", gotURL.Protocol)
	}

	normalCases := []string{
		"🇭🇰 香港-01 | 2x",
		"US-LosAngeles-VLESS",
		"JP-Tokyo-01",
		"SG-01 [0.5x]",
		"UK-London-HY2",
		"US-Preset-01",
		"US Traffic Optimized",
		"HK低流量专线",
		"DE-Frankfurt-Express-2026",
		"CA-Toronto-01",
	}
	for _, raw := range normalCases {
		got := ParseNodeLabel(raw, "")
		if got.IsInfoNode {
			t.Errorf("expected IsInfoNode=false for normal geo node %q, got %+v", raw, got)
		}
	}
}

func TestRegionBucket(t *testing.T) {
	cases := map[string]string{
		"HK": "HK",
		"hk": "HK",
		"TW": "TW",
		"SG": "SG",
		"JP": "JP",
		"US": "US",
		"KR": "KR",
		"UK": "EU",
		"DE": "EU",
		"NL": "EU",
		"FR": "EU",
		"IT": "EU",
		"ES": "EU",
		"CH": "EU",
		"SE": "EU",
		"NO": "EU",
		"FI": "EU",
		"PL": "EU",
		"IE": "EU",
		"EU": "EU",
		"AU": "OTHER",
		"CA": "OTHER",
		"CN": "OTHER",
		"":   "OTHER",
	}
	for code, want := range cases {
		if got := RegionBucket(code); got != want {
			t.Errorf("RegionBucket(%q) = %q, want %q", code, got, want)
		}
	}
}

func TestInspectProfileYAML(t *testing.T) {
	t.Run("empty and invalid YAML return minimal without panic", func(t *testing.T) {
		for _, input := range [][]byte{nil, []byte(""), []byte("   "), []byte(":::bad: [yaml"), []byte("just a scalar")} {
			got := InspectProfileYAML(input)
			if got.Kind != "minimal" || got.SuggestManagedRules || got.ProxyCount != 0 {
				t.Errorf("unexpected shape for %q: %+v", string(input), got)
			}
		}
	})

	t.Run("raw_nodes profile suggests managed rules", func(t *testing.T) {
		raw := []byte(`
proxies:
  - name: "剩余流量：100GB"
    type: ss
  - name: "套餐到期：2027-01-01"
    type: ss
  - name: "🇺🇸 US-01"
    type: vless
  - name: "🇭🇰 HK-01"
    type: vmess
  - name: "🇯🇵 JP-01"
    type: hysteria2
proxy-groups:
  - name: Proxy
    type: select
    proxies: ["🇺🇸 US-01"]
rules:
  - MATCH,Proxy
`)
		got := InspectProfileYAML(raw)
		want := ProfileShape{
			Kind:                "raw_nodes",
			ProxyCount:          5,
			UsableProxyCount:    3,
			InfoNodeCount:       2,
			GroupCount:          1,
			RuleCount:           1,
			RuleProviderCount:   0,
			HasDialerChain:      false,
			HasProxyProviders:   false,
			Regions:             []string{"HK", "JP", "US"},
			SuggestManagedRules: true,
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("InspectProfileYAML(raw_nodes)\n got: %+v\nwant: %+v", got, want)
		}
	})

	t.Run("curated via dialer-proxy on proxy", func(t *testing.T) {
		raw := []byte(`
proxies:
  - name: "🇹🇼 TW-Exit"
    type: vless
    dialer-proxy: "Relay"
  - name: "🇭🇰 HK-Relay"
    type: ss
proxy-groups:
  - name: Relay
    type: select
    proxies: ["🇭🇰 HK-Relay"]
rules:
  - MATCH,Relay
`)
		got := InspectProfileYAML(raw)
		if got.Kind != "curated" || !got.HasDialerChain || got.SuggestManagedRules {
			t.Errorf("expected curated with dialer chain, got %+v", got)
		}
		if !reflect.DeepEqual(got.Regions, []string{"HK", "TW"}) {
			t.Errorf("unexpected regions: %v", got.Regions)
		}
	})

	t.Run("curated via proxy-providers", func(t *testing.T) {
		raw := []byte(`
proxy-providers:
  upstream:
    type: http
proxies: []
`)
		got := InspectProfileYAML(raw)
		if got.Kind != "curated" || !got.HasProxyProviders || got.SuggestManagedRules {
			t.Errorf("expected curated with proxy-providers, got %+v", got)
		}
	})

	t.Run("curated via >=4 groups", func(t *testing.T) {
		raw := []byte(`
proxies:
  - name: "SG-01"
    type: trojan
proxy-groups:
  - { name: G1, type: select }
  - { name: G2, type: select }
  - { name: G3, type: select }
  - { name: G4, type: select }
`)
		got := InspectProfileYAML(raw)
		if got.Kind != "curated" || got.GroupCount != 4 || got.SuggestManagedRules {
			t.Errorf("expected curated via groups, got %+v", got)
		}
	})

	t.Run("curated via >=2 rule-providers", func(t *testing.T) {
		raw := []byte(`
rule-providers:
  ads: { type: http }
  direct: { type: http }
`)
		got := InspectProfileYAML(raw)
		if got.Kind != "curated" || got.RuleProviderCount != 2 || got.SuggestManagedRules {
			t.Errorf("expected curated via rule-providers, got %+v", got)
		}
	})

	t.Run("minimal with 1 usable node and few rules suggests managed rules", func(t *testing.T) {
		raw := []byte(`
proxies:
  - name: "🇩🇪 DE-01"
    type: vless
rules:
  - MATCH,DIRECT
`)
		got := InspectProfileYAML(raw)
		if got.Kind != "minimal" || !got.SuggestManagedRules || got.UsableProxyCount != 1 {
			t.Errorf("expected minimal suggesting managed rules, got %+v", got)
		}
	})

	t.Run("minimal with 20 rules does not suggest managed rules", func(t *testing.T) {
		raw := []byte(`
proxies:
  - name: "DE-01"
    type: vless
rules:
  - DOMAIN,a1.example,DIRECT
  - DOMAIN,a2.example,DIRECT
  - DOMAIN,a3.example,DIRECT
  - DOMAIN,a4.example,DIRECT
  - DOMAIN,a5.example,DIRECT
  - DOMAIN,a6.example,DIRECT
  - DOMAIN,a7.example,DIRECT
  - DOMAIN,a8.example,DIRECT
  - DOMAIN,a9.example,DIRECT
  - DOMAIN,a10.example,DIRECT
  - DOMAIN,a11.example,DIRECT
  - DOMAIN,a12.example,DIRECT
  - DOMAIN,a13.example,DIRECT
  - DOMAIN,a14.example,DIRECT
  - DOMAIN,a15.example,DIRECT
  - DOMAIN,a16.example,DIRECT
  - DOMAIN,a17.example,DIRECT
  - DOMAIN,a18.example,DIRECT
  - DOMAIN,a19.example,DIRECT
  - MATCH,DIRECT
`)
		got := InspectProfileYAML(raw)
		if got.Kind != "minimal" || got.RuleCount != 20 || got.SuggestManagedRules {
			t.Errorf("expected minimal NOT suggesting managed rules when RuleCount==20, got %+v", got)
		}
	})
}

func TestParseNodeLabel_UnicodeExpansionNoPanic(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"ŉŉŉŉ-HK", "HK"},
		{"ǰǰ-US", "US"},
		{"ﬁﬁ-JP", "JP"},
		{"ﬀ-SG-01", "SG"},
		{"ŉŉŉŉ-IN-01", "IN"},
		{"Custom ŉ Node", ""},
	}
	for _, tc := range cases {
		got := ParseNodeLabel(tc.raw, "ss")
		if got.RegionCode != tc.want {
			t.Errorf("ParseNodeLabel(%q).RegionCode = %q, want %q", tc.raw, got.RegionCode, tc.want)
		}
	}
}

func TestInspectProfileYAMLRejectsAliasBomb(t *testing.T) {
	bomb := []byte(`
a: &a ["x", "x", "x", "x", "x", "x", "x", "x", "x", "x"]
b: &b [*a, *a, *a, *a, *a, *a, *a, *a, *a, *a]
c: &c [*b, *b, *b, *b, *b, *b, *b, *b, *b, *b]
d: &d [*c, *c, *c, *c, *c, *c, *c, *c, *c, *c]
e: &e [*d, *d, *d, *d, *d, *d, *d, *d, *d, *d]
f: &f [*e, *e, *e, *e, *e, *e, *e, *e, *e, *e]
proxies:
  - name: "HK-01"
    type: ss
`)
	got := InspectProfileYAML(bomb)
	if got.Kind != "minimal" || got.ProxyCount != 0 {
		t.Fatalf("expected alias bomb to be rejected safely as minimal/0 proxies, got %+v", got)
	}
}
