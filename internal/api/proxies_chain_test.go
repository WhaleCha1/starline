package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"starline/internal/collector"
	"starline/internal/config"
	"starline/internal/mihomo"
	"starline/internal/store"
)

func TestResolveProxyChainHopsScenarios(t *testing.T) {
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	proxyMap := map[string]mihomo.ProxyInfo{
		// 1. Single-layer group
		"Single-Biz": {Name: "Single-Biz", Type: "Selector", Now: "Leaf-A", All: []string{"Leaf-A", "DIRECT"}, Alive: true},
		"Leaf-A":     {Name: "Leaf-A", Type: "Trojan", Alive: true, History: []mihomo.DelayHistory{{Time: ts, Delay: 55}}},
		"DIRECT":     {Name: "DIRECT", Type: "Direct", Alive: true},

		// 1b. Builtin direct target
		"Builtin-Biz": {Name: "Builtin-Biz", Type: "Selector", Now: "DIRECT", All: []string{"DIRECT", "REJECT"}, Alive: true},
		"REJECT":      {Name: "REJECT", Type: "Reject", Alive: true},

		// 2. Multi-layer nested groups (no dialer-proxy)
		"Nested-Top": {Name: "Nested-Top", Type: "Selector", Now: "Nested-Mid", All: []string{"Nested-Mid"}, Alive: true},
		"Nested-Mid": {Name: "Nested-Mid", Type: "Fallback", Now: "Leaf-B", All: []string{"Leaf-B"}, Alive: true, History: []mihomo.DelayHistory{{Time: ts, Delay: 0}}},
		"Leaf-B":     {Name: "Leaf-B", Type: "VLESS", Alive: true, History: []mihomo.DelayHistory{{Time: ts, Delay: 92}, {Time: ts, Delay: 0}}},

		// 3. Dialer-proxy chain: runtime dialer-proxy present
		"Chain-Top":  {Name: "Chain-Top", Type: "Selector", Now: "Chain-Auto", All: []string{"Chain-Auto", "Exit-MetaOnly"}, Alive: true},
		"Chain-Auto": {Name: "Chain-Auto", Type: "Fallback", Now: "Exit-Runtime", All: []string{"Exit-Runtime", "Exit-MetaOnly"}, Alive: true},
		"Exit-Runtime": {
			Name:        "Exit-Runtime",
			Type:        "Vmess",
			Alive:       true,
			DialerProxy: "Relay-Pre",
			History:     []mihomo.DelayHistory{{Time: ts, Delay: 180}},
		},
		"Exit-MetaOnly": {
			Name:    "Exit-MetaOnly",
			Type:    "VLESS",
			Alive:   true,
			History: []mihomo.DelayHistory{{Time: ts, Delay: 210}},
		},
		"Relay-Pre": {Name: "Relay-Pre", Type: "Selector", Now: "Pre-Leaf", All: []string{"Pre-Leaf"}, Alive: true},
		"Pre-Leaf":  {Name: "Pre-Leaf", Type: "Shadowsocks", Alive: true, History: []mihomo.DelayHistory{{Time: ts, Delay: 38}}},

		// 3b. Dialer-proxy only in YAML nodeMetaMap
		"MetaChain-Top": {Name: "MetaChain-Top", Type: "Selector", Now: "Exit-MetaOnly", All: []string{"Exit-MetaOnly"}, Alive: true},

		// 4. Cyclic groups & cyclic dialer-proxy
		"Cycle-A":          {Name: "Cycle-A", Type: "Selector", Now: "Cycle-B", All: []string{"Cycle-B"}, Alive: true},
		"Cycle-B":          {Name: "Cycle-B", Type: "Selector", Now: "Cycle-A", All: []string{"Cycle-A"}, Alive: true},
		"Dialer-Cycle-Top": {Name: "Dialer-Cycle-Top", Type: "Selector", Now: "Dialer-Cycle-Exit", All: []string{"Dialer-Cycle-Exit"}, Alive: true},
		"Dialer-Cycle-Exit": {
			Name:        "Dialer-Cycle-Exit",
			Type:        "Vmess",
			Alive:       true,
			DialerProxy: "Dialer-Cycle-Pre",
		},
		"Dialer-Cycle-Pre": {Name: "Dialer-Cycle-Pre", Type: "Selector", Now: "Dialer-Cycle-Exit", All: []string{"Dialer-Cycle-Exit"}, Alive: true},
	}
	nodeMeta := map[string]config.ProxyNodeMeta{
		"Exit-MetaOnly": {Name: "Exit-MetaOnly", Type: "VLESS", DialerProxy: "Relay-Pre"},
	}

	// Add a >16-hop chain to verify depth cap.
	const deepLen = 22
	for i := 0; i < deepLen; i++ {
		name := fmt.Sprintf("Deep-%02d", i)
		next := ""
		var all []string
		if i < deepLen-1 {
			next = fmt.Sprintf("Deep-%02d", i+1)
			all = []string{next}
		}
		proxyMap[name] = mihomo.ProxyInfo{Name: name, Type: "Selector", Now: next, All: all, Alive: true}
	}

	// ① Single-layer group
	hops, isChained, hasDialer := resolveProxyChainHops(proxyMap, nodeMeta, "Single-Biz", 55)
	if isChained || hasDialer {
		t.Fatalf("Single-Biz expected isChained=false hasDialer=false, got %v %v", isChained, hasDialer)
	}
	if len(hops) != 2 || hops[0].Kind != "group" || !hops[0].Switchable || hops[0].DelayMS != 55 ||
		hops[1].Kind != "leaf" || hops[1].Switchable || hops[1].DelayMS != 55 {
		t.Fatalf("Single-Biz unexpected hops: %+v", hops)
	}

	// ①b Builtin target
	hops, isChained, hasDialer = resolveProxyChainHops(proxyMap, nodeMeta, "Builtin-Biz", 0)
	if isChained || hasDialer || len(hops) != 2 || hops[1].Kind != "builtin" || hops[1].Name != "DIRECT" {
		t.Fatalf("Builtin-Biz unexpected result: chained=%v dialer=%v hops=%+v", isChained, hasDialer, hops)
	}

	// ② Multi-layer nested groups (backward delay fill + last positive history)
	hops, isChained, hasDialer = resolveProxyChainHops(proxyMap, nodeMeta, "Nested-Top", 0)
	if !isChained || hasDialer {
		t.Fatalf("Nested-Top expected isChained=true hasDialer=false, got %v %v", isChained, hasDialer)
	}
	if len(hops) != 3 || hops[0].DelayMS != 92 || hops[1].DelayMS != 92 || hops[2].DelayMS != 92 || hops[2].Kind != "leaf" {
		t.Fatalf("Nested-Top unexpected hops: %+v", hops)
	}

	// ③ Runtime dialer-proxy chain
	hops, isChained, hasDialer = resolveProxyChainHops(proxyMap, nodeMeta, "Chain-Top", 0)
	if !isChained || !hasDialer {
		t.Fatalf("Chain-Top expected isChained=true hasDialer=true, got %v %v", isChained, hasDialer)
	}
	if len(hops) != 5 {
		t.Fatalf("Chain-Top expected 5 hops, got %d: %+v", len(hops), hops)
	}
	if hops[0].Name != "Chain-Top" || hops[0].Kind != "group" || !hops[0].Switchable || hops[0].DelayMS != 180 ||
		hops[1].Name != "Chain-Auto" || hops[1].Kind != "group" || !hops[1].Switchable || hops[1].DelayMS != 180 ||
		hops[2].Name != "Exit-Runtime" || hops[2].Kind != "relay_exit" || hops[2].Switchable || hops[2].DialerProxy != "Relay-Pre" || hops[2].DelayMS != 180 ||
		hops[3].Name != "Relay-Pre" || hops[3].Kind != "group" || !hops[3].Switchable || hops[3].DelayMS != 38 ||
		hops[4].Name != "Pre-Leaf" || hops[4].Kind != "leaf" || hops[4].Switchable || hops[4].DelayMS != 38 {
		t.Fatalf("Chain-Top unexpected hops: %+v", hops)
	}

	// ③b Fallback to nodeMetaMap.DialerProxy
	hops, isChained, hasDialer = resolveProxyChainHops(proxyMap, nodeMeta, "MetaChain-Top", 0)
	if !isChained || !hasDialer || len(hops) != 4 || hops[1].Kind != "relay_exit" || hops[1].DialerProxy != "Relay-Pre" || hops[2].Name != "Relay-Pre" || hops[3].Name != "Pre-Leaf" {
		t.Fatalf("MetaChain-Top unexpected result: chained=%v dialer=%v hops=%+v", isChained, hasDialer, hops)
	}

	// ④ Cycle prevention (group cycle & dialer cycle)
	hops, _, _ = resolveProxyChainHops(proxyMap, nodeMeta, "Cycle-A", 0)
	if len(hops) != 2 || hops[0].Name != "Cycle-A" || hops[1].Name != "Cycle-B" {
		t.Fatalf("Cycle-A unexpected hops: %+v", hops)
	}
	hops, isChained, hasDialer = resolveProxyChainHops(proxyMap, nodeMeta, "Dialer-Cycle-Top", 0)
	if !isChained || !hasDialer || len(hops) != 3 || hops[1].Kind != "relay_exit" || hops[2].Name != "Dialer-Cycle-Pre" {
		t.Fatalf("Dialer-Cycle-Top unexpected result: chained=%v dialer=%v hops=%+v", isChained, hasDialer, hops)
	}

	// ④b Depth cap (16 hops max)
	hops, isChained, _ = resolveProxyChainHops(proxyMap, nodeMeta, "Deep-00", 0)
	if len(hops) != maxProxyChainHops || !isChained {
		t.Fatalf("Deep-00 expected capped length %d, got %d", maxProxyChainHops, len(hops))
	}
}

func TestHandleProxiesChainAndMemberMeta(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "chain.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	nowTS := time.Now().UTC().Format(time.RFC3339Nano)
	mockMihomo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/proxies" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(mihomo.ProxiesResponse{
			Proxies: map[string]mihomo.ProxyInfo{
				"Biz-Entry": {
					Name:  "Biz-Entry",
					Type:  "Selector",
					Now:   "Biz-Fallback",
					All:   []string{"Biz-Fallback", "Exit-MetaOnly", "Leaf-Direct", "DIRECT"},
					Alive: true,
				},
				"Biz-Fallback": {
					Name:  "Biz-Fallback",
					Type:  "Fallback",
					Now:   "Exit-Runtime",
					All:   []string{"Exit-Runtime", "Exit-MetaOnly"},
					Alive: true,
				},
				"Exit-Runtime": {
					Name:        "Exit-Runtime",
					Type:        "Vmess",
					Alive:       true,
					DialerProxy: "Relay-Pre",
					History:     []mihomo.DelayHistory{{Time: nowTS, Delay: 165}, {Time: nowTS, Delay: 0}},
				},
				"Exit-MetaOnly": {
					Name:    "Exit-MetaOnly",
					Type:    "VLESS",
					Alive:   false,
					History: []mihomo.DelayHistory{{Time: nowTS, Delay: 240}},
				},
				"Leaf-Direct": {
					Name:    "Leaf-Direct",
					Type:    "Trojan",
					Alive:   true,
					History: []mihomo.DelayHistory{{Time: nowTS, Delay: 62}},
				},
				"Relay-Pre": {
					Name:  "Relay-Pre",
					Type:  "Selector",
					Now:   "Pre-Edge-1",
					All:   []string{"Pre-Edge-1"},
					Alive: true,
				},
				"Pre-Edge-1": {
					Name:    "Pre-Edge-1",
					Type:    "Hysteria2",
					Alive:   true,
					History: []mihomo.DelayHistory{{Time: nowTS, Delay: 34}},
				},
				"DIRECT": {Name: "DIRECT", Type: "Direct", Alive: true},
			},
		})
	}))
	defer mockMihomo.Close()

	mc := mihomo.NewClient(mockMihomo.URL, "secret-must-not-leak")
	pp := collector.NewProxyPoller(mc, st, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	go pp.Run(ctx)
	deadline := time.Now().Add(2 * time.Second)
	for len(pp.Snapshot()) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()

	srv := NewServerWithDeps(Deps{
		Store:   st,
		Proxies: pp,
		PolicyMeta: &config.PolicyMeta{
			Proxies: []config.ProxyNodeMeta{
				{Name: "Exit-MetaOnly", Type: "VLESS", DialerProxy: "Relay-Pre"},
			},
		},
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/proxies", nil)
	req.Header.Set("Authorization", "Bearer "+srv.AuthToken())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/proxies: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/proxies status=%d", resp.StatusCode)
	}

	var body ProxiesResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}

	byName := make(map[string]ProxyGroupDTO, len(body.Groups))
	for _, g := range body.Groups {
		byName[g.Name] = g
	}

	biz, ok := byName["Biz-Entry"]
	if !ok {
		t.Fatalf("missing Biz-Entry in response: %+v", byName)
	}
	if !biz.IsChained || !biz.HasDialerChain {
		t.Fatalf("Biz-Entry expected is_chained=true has_dialer_chain=true, got %v %v", biz.IsChained, biz.HasDialerChain)
	}
	if len(biz.ResolvedChain) != 5 {
		t.Fatalf("Biz-Entry expected 5 chain hops, got %+v", biz.ResolvedChain)
	}
	if biz.ResolvedChain[2].Kind != "relay_exit" || biz.ResolvedChain[2].DialerProxy != "Relay-Pre" || biz.ResolvedChain[2].DelayMS != 165 {
		t.Fatalf("unexpected relay_exit hop: %+v", biz.ResolvedChain[2])
	}
	if biz.ResolvedChain[3].Name != "Relay-Pre" || !biz.ResolvedChain[3].Switchable || biz.ResolvedChain[3].DelayMS != 34 {
		t.Fatalf("unexpected upstream relay hop: %+v", biz.ResolvedChain[3])
	}

	// Verify member_meta strictly covers biz.All with accurate fields.
	if len(biz.MemberMeta) != len(biz.All) {
		t.Fatalf("member_meta size=%d want %d", len(biz.MemberMeta), len(biz.All))
	}
	if m := biz.MemberMeta["Biz-Fallback"]; !m.IsGroup || m.Type != "Fallback" || !m.Alive || m.DelayMS != 165 || m.DialerProxy != "" {
		t.Fatalf("unexpected Biz-Fallback meta: %+v", m)
	}
	if m := biz.MemberMeta["Exit-MetaOnly"]; m.IsGroup || m.Type != "VLESS" || m.Alive || m.DelayMS != 240 || m.DialerProxy != "Relay-Pre" {
		t.Fatalf("unexpected Exit-MetaOnly meta: %+v", m)
	}
	if m := biz.MemberMeta["Leaf-Direct"]; m.IsGroup || m.Type != "Trojan" || !m.Alive || m.DelayMS != 62 || m.DialerProxy != "" {
		t.Fatalf("unexpected Leaf-Direct meta: %+v", m)
	}
	if m := biz.MemberMeta["DIRECT"]; m.IsGroup || m.Type != "Direct" || !m.Alive || m.DelayMS != 0 || m.DialerProxy != "" {
		t.Fatalf("unexpected DIRECT meta: %+v", m)
	}

	// Confirm Relay-Pre itself is single-layer (no dialer chain from Relay-Pre downwards).
	pre, ok := byName["Relay-Pre"]
	if !ok {
		t.Fatalf("missing Relay-Pre in response")
	}
	if pre.IsChained || pre.HasDialerChain || len(pre.ResolvedChain) != 2 {
		t.Fatalf("Relay-Pre unexpected chain flags: chained=%v dialer=%v hops=%+v", pre.IsChained, pre.HasDialerChain, pre.ResolvedChain)
	}
	if m := pre.MemberMeta["Pre-Edge-1"]; m.Type != "Hysteria2" || m.DelayMS != 34 || !m.Alive || m.IsGroup {
		t.Fatalf("unexpected Pre-Edge-1 meta: %+v", m)
	}
}
