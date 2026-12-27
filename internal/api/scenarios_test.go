package api

import (
	"starline/internal/mihomo"
	"starline/internal/rulesets"
	"testing"
)

func TestScenarioGroups(t *testing.T) {
	for _, tt := range []struct{ name, kind, want string }{
		{rulesets.GroupAI, "Selector", "ai"}, {rulesets.GroupStreaming, "Selector", "video"}, {rulesets.GroupAuto, "URLTest", "daily"},
		{"🤖 OpenAI", "Selector", "ai"}, {"🎦 Netflix", "Selector", "video"}, {"Fallback", "Fallback", "daily"},
		{"Auto", "Selector", ""}, {"US", "URLTest", ""}, {"Main", "Selector", ""}, {"AI", "Trojan", ""}, {"Not AI", "Selector", ""}, {"Taiwan", "Selector", ""}, {"GLOBAL", "Selector", ""},
	} {
		info := mihomo.ProxyInfo{Type: tt.kind}
		if got := routeScenario(tt.name, info); got != tt.want {
			t.Errorf("%q: %q", tt.name, got)
		}
		info.Hidden = true
		if routeScenario(tt.name, info) != "" {
			t.Fatal("hidden group")
		}
	}
	if routeScenario("Auto", mihomo.ProxyInfo{Type: "URLTest", Fixed: "Pinned"}) != "" {
		t.Fatal("pinned group is not automatic")
	}
}

func TestScenarioReadiness(t *testing.T) {
	for _, tt := range []struct {
		name  string
		info  mihomo.ProxyInfo
		ready bool
	}{
		{"Node", mihomo.ProxyInfo{Type: "Trojan", Alive: true}, true},
		{"Dead", mihomo.ProxyInfo{Type: "Trojan"}, false},
		{"DIRECT", mihomo.ProxyInfo{Type: "Direct", Alive: true}, false},
		{"Missing", mihomo.ProxyInfo{}, false},
		{"Loop", mihomo.ProxyInfo{Type: "Selector", Now: "AI", Alive: true}, false},
		{"BrokenRelay", mihomo.ProxyInfo{Type: "Trojan", DialerProxy: "Down", Alive: true}, false},
	} {
		groups := map[string]mihomo.ProxyInfo{"AI": {Type: "Selector", Now: tt.name, Alive: true}, tt.name: tt.info}
		hops, _, _ := resolveProxyChainHops(groups, nil, "AI", 0)
		if usableScenarioChain(hops) != tt.ready {
			t.Errorf("%s: %+v", tt.name, hops)
		}
	}
}
