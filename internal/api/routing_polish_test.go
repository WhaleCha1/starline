package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"starline/internal/collector"
	"starline/internal/config"
	"starline/internal/mihomo"
	"starline/internal/probe"
	"starline/internal/store"
)

func TestExtractRuleTarget(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"DOMAIN-SUFFIX,api.example.com,AI-Primary", "AI-Primary"},
		{"IP-CIDR,203.0.113.0/24,DIRECT,no-resolve", "DIRECT"},
		{"AND,((DST-PORT,22),(IP-CIDR,203.0.113.10/32)),Relay-A,no-resolve", "Relay-A"},
		{"MATCH,Default-Route", "Default-Route"},
		{"# comment line", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := extractRuleTarget(tc.raw); got != tc.want {
			t.Errorf("extractRuleTarget(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestStructuralGroupTierAndOverrides(t *testing.T) {
	proxyMap := map[string]mihomo.ProxyInfo{
		"GLOBAL":         {Name: "GLOBAL", Type: "Selector", All: []string{"AI-Primary"}},
		"AI-Primary":     {Name: "AI-Primary", Type: "Selector", All: []string{"AI-Failover", "Exit-Primary"}},
		"AI-Failover":    {Name: "AI-Failover", Type: "Fallback", All: []string{"Exit-Primary"}},
		"Exit-Primary":   {Name: "Exit-Primary", Type: "VLESS", DialerProxy: "Relay-A"},
		"Relay-A":        {Name: "Relay-A", Type: "Selector", All: []string{"Relay-Fallback", "Pool-Shared"}},
		"Relay-Fallback": {Name: "Relay-Fallback", Type: "Fallback", All: []string{"Relay-Auto"}},
		"Relay-Auto":     {Name: "Relay-Auto", Type: "URLTest", All: []string{"Edge-HK"}},
		"Default-Route":  {Name: "Default-Route", Type: "Selector", All: []string{"Pool-Shared", "Pool-Asia"}},
		"Pool-Shared":    {Name: "Pool-Shared", Type: "URLTest", All: []string{"Edge-HK"}, ProviderName: "bulk-provider"},
		"Pool-Asia":      {Name: "Pool-Asia", Type: "URLTest", All: []string{"Edge-HK"}, ProviderName: "bulk-provider"},
		"Custom-Biz":     {Name: "Custom-Biz", Type: "Selector", All: []string{"Edge-HK"}},
		"Rule-Auto":      {Name: "Rule-Auto", Type: "URLTest", All: []string{"Edge-HK"}, ProviderName: "bulk-provider"},
		"Forced-Infra":   {Name: "Forced-Infra", Type: "Selector", All: []string{"Edge-HK"}},
		"Forced-Pool":    {Name: "Forced-Pool", Type: "Selector", All: []string{"Edge-HK"}},
		"Edge-HK":        {Name: "Edge-HK", Type: "Trojan"},
	}
	groupMeta := map[string]config.ProxyGroupMeta{
		"Pool-Shared": {Name: "Pool-Shared", Type: "URLTest", Use: []string{"bulk-provider"}},
		"Pool-Asia":   {Name: "Pool-Asia", Type: "URLTest", Use: []string{"bulk-provider"}},
		"Rule-Auto":   {Name: "Rule-Auto", Type: "URLTest", Use: []string{"bulk-provider"}},
	}
	nodeMeta := map[string]config.ProxyNodeMeta{
		"Exit-Primary": {Name: "Exit-Primary", Type: "VLESS", DialerProxy: "Relay-A"},
	}
	ruleTargets := map[string]bool{
		"AI-Primary":    true,
		"Default-Route": true,
		"Rule-Auto":     true,
	}
	classify := config.ProfileClassify{
		InfraGroups:    []string{"Forced-Infra"},
		PoolGroups:     []string{"Forced-Pool"},
		PriorityGroups: []string{"Custom-Biz", "Forced-Infra"},
	}

	g := buildGroupGraph(proxyMap, groupMeta, nodeMeta, ruleTargets, classify)

	cases := []struct {
		name           string
		groupType      string
		hasProviderUse bool
		want           string
	}{
		{"GLOBAL", "Selector", false, "infra"},
		{"AI-Primary", "Selector", false, "business"},
		{"AI-Failover", "Fallback", false, "infra"},
		{"Relay-A", "Selector", false, "infra"},
		{"Relay-Fallback", "Fallback", false, "infra"},
		{"Relay-Auto", "URLTest", true, "infra"},
		{"Pool-Shared", "URLTest", true, "pool"},
		{"Pool-Asia", "URLTest", true, "pool"},
		{"Default-Route", "Selector", false, "business"},
		{"Custom-Biz", "Selector", false, "business"},
		{"Rule-Auto", "URLTest", true, "business"},
		{"Forced-Infra", "Selector", false, "infra"},
		{"Forced-Pool", "Selector", false, "pool"},
	}
	for _, tc := range cases {
		got := g.tier(tc.name, tc.groupType, tc.hasProviderUse)
		if got != tc.want {
			t.Errorf("tier(%q, %q, %v) = %q, want %q", tc.name, tc.groupType, tc.hasProviderUse, got, tc.want)
		}
	}
}

func TestClassifyIsolationGenericAndDeclarative(t *testing.T) {
	proxyMap := map[string]mihomo.ProxyInfo{
		"Exit-Primary": {Name: "Exit-Primary", Type: "VLESS"},
		"Pool-Bulk":    {Name: "Pool-Bulk", Type: "URLTest", ProviderName: "bulk-provider"},
	}
	groupMeta := map[string]config.ProxyGroupMeta{
		"Pool-Bulk": {Name: "Pool-Bulk", Type: "URLTest", Use: []string{"bulk-provider"}},
	}
	rules := []config.IsolationRule{
		{
			ID:                 "ai_exit",
			Name:               "AI Single Exit",
			Groups:             []string{"AI-Primary", "AI-Failover"},
			AllowedProxies:     []string{"AI-Failover", "Exit-Primary"},
			ForbiddenProviders: []string{"bulk-provider"},
		},
		{
			ID:                 "no_providers",
			Name:               "Strict Static Only",
			Groups:             []string{"Static-Group"},
			ForbiddenProviders: []string{"*"},
		},
	}

	// Zero-profile mode: unknown / direct only.
	if st, name := classifyIsolation("AI-Primary", []string{"AI-Primary", "AI-Failover", "Exit-Primary"}, proxyMap, groupMeta, nil); st != "unknown" || name != "" {
		t.Fatalf("zero-profile should return unknown, got %q %q", st, name)
	}
	if st, _ := classifyIsolation("Direct-Group", []string{"Direct-Group", "DIRECT"}, proxyMap, groupMeta, nil); st != "direct" {
		t.Fatalf("DIRECT should return direct, got %q", st)
	}

	// Configured profile: isolated.
	if st, name := classifyIsolation("AI-Primary", []string{"AI-Primary", "AI-Failover", "Exit-Primary"}, proxyMap, groupMeta, rules); st != "isolated" || name != "AI Single Exit" {
		t.Fatalf("expected isolated, got %q %q", st, name)
	}
	// Configured profile: forbidden provider violated -> mixed.
	if st, name := classifyIsolation("AI-Primary", []string{"AI-Primary", "Pool-Bulk"}, proxyMap, groupMeta, rules); st != "mixed" || name != "AI Single Exit" {
		t.Fatalf("expected mixed for forbidden provider, got %q %q", st, name)
	}
	// Wildcard forbidden provider -> mixed.
	if st, name := classifyIsolation("Static-Group", []string{"Static-Group", "Pool-Bulk"}, proxyMap, groupMeta, rules); st != "mixed" || name != "Strict Static Only" {
		t.Fatalf("expected mixed for wildcard forbidden provider, got %q %q", st, name)
	}

	// Rationale must never mention personal region strings unless in rule.Name.
	r := buildRationale("AI-Primary", &RoutingGroupInfo{Name: "AI-Primary"}, []string{"AI-Primary", "Exit-Primary"}, "isolated", "AI Single Exit", "15m", 0, 0, nil)
	if !strings.Contains(r, "满足「AI Single Exit」隔离策略") {
		t.Fatalf("unexpected rationale: %q", r)
	}
}

func TestClassifyDelayHealth(t *testing.T) {
	cases := []struct {
		alive bool
		delay int
		want  string
	}{
		{false, 0, "err"},
		{false, 120, "err"},
		{true, 0, "unknown"},
		{true, -5, "unknown"},
		{true, 81, "ok"},
		{true, 274, "ok"},
		{true, 299, "ok"},
		{true, 300, "warn"},
		{true, 600, "warn"},
		{true, 601, "err"},
		{true, 5000, "err"},
	}
	for _, tc := range cases {
		got := classifyDelayHealth(tc.alive, tc.delay)
		if got != tc.want {
			t.Errorf("classifyDelayHealth(%v, %d) = %q, want %q", tc.alive, tc.delay, got, tc.want)
		}
	}
}

func TestBuildSemanticHops(t *testing.T) {
	tree := []HopNode{{
		Name: "AI-Failover", Type: "Fallback", Alive: true, DelayMS: 274,
		Children: []HopNode{{
			Name: "Exit-Primary", Type: "VLESS", Alive: true, DelayMS: 274, DialerProxy: "Relay-A",
			Children: []HopNode{{
				Name: "Relay-A", Type: "Selector", Alive: true, DelayMS: 81,
				Children: []HopNode{{
					Name: "Relay-Fallback", Type: "Fallback", Alive: true, DelayMS: 81,
					Children: []HopNode{{
						Name: "Relay-Auto", Type: "URLTest", Alive: true, DelayMS: 81,
						Children: []HopNode{{
							Name: "Edge-HK", Type: "Trojan", Alive: true, DelayMS: 81,
						}},
					}},
				}},
			}},
		}},
	}}
	hops := buildSemanticHops(tree)
	if len(hops) != 2 {
		t.Fatalf("expected 2 semantic hops, got %d: %+v", len(hops), hops)
	}
	if hops[0].Role != "egress" || hops[0].Label != "落地" || hops[0].Name != "Exit-Primary" || hops[0].DelayHealth != "ok" {
		t.Fatalf("unexpected hop[0]: %+v", hops[0])
	}
	if hops[1].Role != "relay" || hops[1].Label != "前置" || hops[1].Name != "Edge-HK" || hops[1].DelayHealth != "ok" || hops[1].DelayInherited {
		t.Fatalf("unexpected hop[1]: %+v", hops[1])
	}

	// Verify relay leaf with delay_ms=0 inherits nearest outer relay group delay.
	inheritedTree := []HopNode{{
		Name: "AI-Failover", Type: "Fallback", Alive: true, DelayMS: 274,
		Children: []HopNode{{
			Name: "Exit-Primary", Type: "VLESS", Alive: true, DelayMS: 274, DialerProxy: "Relay-A",
			Children: []HopNode{{
				Name: "Relay-A", Type: "Selector", Alive: true, DelayMS: 81,
				Children: []HopNode{{
					Name: "Relay-Auto", Type: "URLTest", Alive: true, DelayMS: 0,
					Children: []HopNode{{
						Name: "Edge-HK", Type: "Trojan", Alive: true, DelayMS: 0,
					}},
				}},
			}},
		}},
	}}
	inhHops := buildSemanticHops(inheritedTree)
	if len(inhHops) != 2 {
		t.Fatalf("expected 2 inherited hops, got %d: %+v", len(inhHops), inhHops)
	}
	if inhHops[0].DelayInherited || inhHops[0].DelayMS != 274 {
		t.Fatalf("egress hop should keep own delay: %+v", inhHops[0])
	}
	if !inhHops[1].DelayInherited || inhHops[1].DelayMS != 81 || inhHops[1].DelayHealth != "ok" {
		t.Fatalf("relay leaf should inherit 81ms from outer group: %+v", inhHops[1])
	}

	direct := buildSemanticHops([]HopNode{{Name: "DIRECT", Type: "Direct", Alive: true}})
	if len(direct) != 1 || direct[0].Role != "direct" || direct[0].Label != "直连" {
		t.Fatalf("unexpected direct hop: %+v", direct)
	}

	groupOnly := buildSemanticHops([]HopNode{{Name: "Empty-Group", Type: "Selector", Alive: false}})
	if len(groupOnly) != 1 || groupOnly[0].Role != "group" || groupOnly[0].DelayHealth != "err" {
		t.Fatalf("unexpected group-only hop: %+v", groupOnly)
	}
}

func TestRoutingPolishFieldsAndHonestSemantics(t *testing.T) {
	env := newMockAPIEnv(t)
	ctx := context.Background()
	now := time.Now().UTC()

	// Seed proxy_health for Exit-Primary with normal samples + 0ms timeout + >=3500ms timeout (excluded from median).
	if err := env.st.InsertProxyHealthBatch(ctx, []store.ProxyHealthRecord{
		{TS: now.Add(-10 * time.Minute), GroupName: "Exit-Primary", NodeName: "Exit-Primary", ProxyType: "VLESS", Alive: true, DelayMS: 0},
		{TS: now.Add(-9 * time.Minute), GroupName: "Exit-Primary", NodeName: "Exit-Primary", ProxyType: "VLESS", Alive: true, DelayMS: 4200},
		{TS: now.Add(-8 * time.Minute), GroupName: "Exit-Primary", NodeName: "Exit-Primary", ProxyType: "VLESS", Alive: true, DelayMS: 100},
		{TS: now.Add(-7 * time.Minute), GroupName: "Exit-Primary", NodeName: "Exit-Primary", ProxyType: "VLESS", Alive: true, DelayMS: 200},
		{TS: now.Add(-6 * time.Minute), GroupName: "Exit-Primary", NodeName: "Exit-Primary", ProxyType: "VLESS", Alive: true, DelayMS: 300},
	}); err != nil {
		t.Fatalf("InsertProxyHealthBatch: %v", err)
	}

	// Seed closed sessions: 2 on AI-Primary (1 cliff), 1 on Relay-A-Sub (must NOT bleed into Relay-A).
	if err := env.st.InsertConnSessions(ctx, []store.ConnSession{
		{
			ConnID: "c1", Host: "api.example.com", Rule: "DOMAIN-SUFFIX", RulePayload: "example.com",
			Chain: []string{"Exit-Primary", "AI-Failover", "AI-Primary"}, ChainHead: "Exit-Primary",
			OpenTS: now.Add(-3 * time.Minute), CloseTS: now.Add(-2 * time.Minute), LastActiveTS: now.Add(-3 * time.Minute),
			DurationMS: 59000, IdleBeforeCloseMS: 55000, CliffBucket: "59s", IsAIHost: true,
		},
		{
			ConnID: "c2", Host: "api.example.com", Rule: "DOMAIN-SUFFIX", RulePayload: "example.com",
			Chain: []string{"Exit-Primary", "AI-Failover", "AI-Primary"}, ChainHead: "Exit-Primary",
			OpenTS: now.Add(-4 * time.Minute), CloseTS: now.Add(-2*time.Minute - 10*time.Second), LastActiveTS: now.Add(-2*time.Minute - 10*time.Second),
			DurationMS: 75000, IsAIHost: true,
		},
		{
			ConnID: "c3", Host: "bleed-check.example",
			Chain: []string{"Edge-HK", "Relay-A-Sub"}, ChainHead: "Edge-HK",
			OpenTS: now.Add(-3 * time.Minute), CloseTS: now.Add(-1 * time.Minute), LastActiveTS: now.Add(-2 * time.Minute),
			DurationMS: 59000, IdleBeforeCloseMS: 55000, CliffBucket: "59s",
		},
	}); err != nil {
		t.Fatalf("InsertConnSessions: %v", err)
	}

	if _, err := env.st.InsertAgyEvents(ctx, []store.AgyEvent{{TS: now.Add(-2 * time.Minute), Host: "api.example.com"}}); err != nil {
		t.Fatal(err)
	}
	// Verify /api/proxies emits structural tier without hiding unknown custom groups.
	resp, err := env.get("/api/proxies")
	if err != nil {
		t.Fatalf("GET /api/proxies: %v", err)
	}
	defer resp.Body.Close()
	var pr ProxiesResponse
	if err := json.NewDecoder(resp.Body).Decode(&pr); err != nil {
		t.Fatalf("decode proxies: %v", err)
	}
	tierByName := map[string]string{}
	healthByName := map[string]string{}
	for _, g := range pr.Groups {
		tierByName[g.Name] = g.Tier
		healthByName[g.Name] = g.DelayHealth
	}
	if tierByName["AI-Primary"] != "business" || tierByName["AI-Failover"] != "infra" ||
		tierByName["Relay-A"] != "infra" || tierByName["Relay-Fallback"] != "infra" ||
		tierByName["Pool-Asia"] != "pool" || tierByName["Custom-Group"] != "business" {
		t.Fatalf("unexpected tiers: %+v", tierByName)
	}
	if healthByName["AI-Primary"] != "ok" || healthByName["AI-Failover"] != "ok" {
		t.Fatalf("expected unified delay_health=ok on /api/proxies groups, got %+v", healthByName)
	}

	// Verify /api/routing?group=AI-Primary
	r2, err := env.get("/api/routing?group=AI-Primary&window=1h")
	if err != nil {
		t.Fatalf("GET /api/routing: %v", err)
	}
	defer r2.Body.Close()
	var rr RoutingResponse
	if err := json.NewDecoder(r2.Body).Decode(&rr); err != nil {
		t.Fatalf("decode routing: %v", err)
	}
	if rr.Group == nil || rr.Group.Tier != "business" || rr.Group.DelayHealth != "ok" {
		t.Fatalf("unexpected group info: %+v", rr.Group)
	}
	if rr.Kpis.DelayHealth != "ok" {
		t.Fatalf("expected kpis.delay_health=ok, got %q", rr.Kpis.DelayHealth)
	}
	dbSamples, err := env.st.QueryProxyDelaySamples(ctx, "Exit-Primary", now.Add(-time.Hour), now.Add(time.Minute), delayTimeoutCutoffMS)
	if err != nil {
		t.Fatalf("QueryProxyDelaySamples: %v", err)
	}
	wantMedian := computeMedian(dbSamples)
	if rr.Kpis.DelaySampleCount != len(dbSamples) || rr.Kpis.MedianDelayMS == nil || *rr.Kpis.MedianDelayMS != wantMedian {
		t.Fatalf("unexpected median baseline: count=%d want=%d median=%v wantMedian=%v samples=%v",
			rr.Kpis.DelaySampleCount, len(dbSamples), rr.Kpis.MedianDelayMS, wantMedian, dbSamples)
	}
	for _, v := range dbSamples {
		if v <= 0 || v >= delayTimeoutCutoffMS {
			t.Fatalf("timeout sample leaked into median set: %d", v)
		}
	}
	if rr.Kpis.MedianDelayDiffMS == nil {
		t.Fatalf("expected non-nil median_delay_diff_ms when sample count=%d >= 3", rr.Kpis.DelaySampleCount)
	}
	if len(rr.TopDomains) < 1 {
		t.Fatalf("expected top_domains >= 1, got %+v", rr.TopDomains)
	}
	if rr.TopDomains[0].Host != "api.example.com" || rr.TopDomains[0].CliffDrops != 1 || rr.TopDomains[0].ClosedCount != 2 {
		t.Fatalf("expected cliff domain first: %+v", rr.TopDomains[0])
	}
	if rr.Candidates[0].SemanticHops == nil || len(rr.Candidates[0].SemanticHops) != 2 {
		t.Fatalf("expected 2 semantic_hops on active candidate, got %+v", rr.Candidates[0].SemanticHops)
	}
	if rr.Candidates[0].SurvivalSampleCount != 2 {
		t.Fatalf("expected survival_sample_count=2 via leaf fallback, got %d", rr.Candidates[0].SurvivalSampleCount)
	}
	if len(rr.Candidates[0].HopTree) == 0 {
		t.Fatalf("hop_tree must be preserved")
	}

	// Verify exact chain matching: Relay-A must NOT include Relay-A-Sub's cliff drop.
	r3, err := env.get("/api/routing?group=Relay-A&window=1h")
	if err != nil {
		t.Fatalf("GET /api/routing Relay-A: %v", err)
	}
	defer r3.Body.Close()
	var rr3 RoutingResponse
	if err := json.NewDecoder(r3.Body).Decode(&rr3); err != nil {
		t.Fatalf("decode rr3: %v", err)
	}
	if rr3.Kpis.CliffCount != 0 || rr3.Kpis.DropCount != 0 {
		t.Fatalf("prefix group Relay-A leaked child group drops: drops=%d cliffs=%d", rr3.Kpis.DropCount, rr3.Kpis.CliffCount)
	}

	// Verify Custom-Group has <3 delay samples -> median_delay_diff_ms is JSON null.
	r4, err := env.get("/api/routing?group=Custom-Group&window=1h")
	if err != nil {
		t.Fatalf("GET /api/routing Custom-Group: %v", err)
	}
	defer r4.Body.Close()
	var rawMap map[string]any
	if err := json.NewDecoder(r4.Body).Decode(&rawMap); err != nil {
		t.Fatalf("decode rawMap: %v", err)
	}
	kpis := rawMap["kpis"].(map[string]any)
	val, hasKey := kpis["median_delay_diff_ms"]
	if !hasKey || val != nil {
		t.Fatalf("expected median_delay_diff_ms=null when samples < 3, got has=%v val=%v", hasKey, val)
	}

	// Verify /api/reliability exposes survival_sample_count.
	r5, err := env.get("/api/reliability?window=1h")
	if err != nil {
		t.Fatalf("GET /api/reliability: %v", err)
	}
	defer r5.Body.Close()
	var relResp ReliabilityResponse
	if err := json.NewDecoder(r5.Body).Decode(&relResp); err != nil {
		t.Fatalf("decode reliability: %v", err)
	}
	found := false
	for _, n := range relResp.Nodes {
		if n.Name == "Exit-Primary" {
			found = true
			if n.SurvivalSampleCount != 2 {
				t.Fatalf("expected survival_sample_count=2, got %d", n.SurvivalSampleCount)
			}
		}
	}
	if !found {
		t.Fatalf("expected Exit-Primary in reliability nodes: %+v", relResp.Nodes)
	}

	_ = mihomo.DelayHistory{}
}

func TestQ2WindowAccountingScopeAndCleanup(t *testing.T) {
	env := newMockAPIEnv(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	// Seed 215 AI-Primary sessions (>200 limit): 3 true cliffs, 2 false short-idle cliffs, 210 normal.
	// Plus 4 DIRECT sessions (including 1 stale cliff_bucket='59s').
	sessions := make([]store.ConnSession, 0, 225)
	for i := 0; i < 3; i++ {
		sessions = append(sessions, store.ConnSession{
			ConnID: "true-cliff-" + string(rune('a'+i)), Host: "api.example.com",
			Rule: "RULE-SET", RulePayload: "ai-endpoints",
			Chain: []string{"Exit-Primary", "AI-Failover", "AI-Primary"}, ChainHead: "Exit-Primary",
			OpenTS: now.Add(-5 * time.Minute), CloseTS: now.Add(-4 * time.Minute), LastActiveTS: now.Add(-5 * time.Minute),
			DurationMS: 59000, IdleBeforeCloseMS: 55000, CliffBucket: "59s", IsAIHost: true,
		})
	}
	for i := 0; i < 2; i++ {
		sessions = append(sessions, store.ConnSession{
			ConnID: "fp-idle-" + string(rune('a'+i)), Host: "api.example.com",
			Chain: []string{"Exit-Primary", "AI-Failover", "AI-Primary"}, ChainHead: "Exit-Primary",
			OpenTS: now.Add(-5 * time.Minute), CloseTS: now.Add(-4 * time.Minute), LastActiveTS: now.Add(-4*time.Minute - time.Second),
			DurationMS: 59000, IdleBeforeCloseMS: 1100, CliffBucket: "59s", IsAIHost: true,
		})
	}
	for i := 0; i < 210; i++ {
		sessions = append(sessions, store.ConnSession{
			ConnID: "norm-" + time.Duration(i).String(), Host: "api.example.com",
			Chain: []string{"Exit-Primary", "AI-Failover", "AI-Primary"}, ChainHead: "Exit-Primary",
			OpenTS: now.Add(-5 * time.Minute), CloseTS: now.Add(-3 * time.Minute), LastActiveTS: now.Add(-3*time.Minute - time.Second),
			DurationMS: 18000, IdleBeforeCloseMS: 1000,
		})
	}
	for i := 0; i < 4; i++ {
		sessions = append(sessions, store.ConnSession{
			ConnID: "direct-" + string(rune('a'+i)), Host: "direct.local",
			Chain: []string{"DIRECT"}, ChainHead: "DIRECT",
			OpenTS: now.Add(-5 * time.Minute), CloseTS: now.Add(-3 * time.Minute), LastActiveTS: now.Add(-5 * time.Minute),
			DurationMS: 59000, IdleBeforeCloseMS: 58000, CliffBucket: "59s",
		})
	}
	// Seed 1 expired session (>30d old) for cleanup test.
	sessions = append(sessions, store.ConnSession{
		ConnID: "expired-old", Host: "old.example.com",
		Chain: []string{"Exit-Primary", "AI-Primary"}, ChainHead: "Exit-Primary",
		OpenTS: now.AddDate(0, 0, -45), CloseTS: now.AddDate(0, 0, -45), LastActiveTS: now.AddDate(0, 0, -45),
		DurationMS: 10000, IdleBeforeCloseMS: 1000,
	})
	if err := env.st.InsertConnSessions(ctx, sessions); err != nil {
		t.Fatalf("InsertConnSessions: %v", err)
	}

	if _, err := env.st.InsertAgyEvents(ctx, []store.AgyEvent{{TS: now.Add(-4 * time.Minute), Host: "api.example.com"}}); err != nil {
		t.Fatal(err)
	}
	// 1. Verify /api/routing window accounting (1h cold path: 215 closed, 3 true cliffs).
	resp, err := env.get("/api/routing?group=AI-Primary&window=1h")
	if err != nil {
		t.Fatalf("GET /api/routing: %v", err)
	}
	defer resp.Body.Close()
	var rr RoutingResponse
	if err := json.NewDecoder(resp.Body).Decode(&rr); err != nil {
		t.Fatalf("decode routing: %v", err)
	}
	if rr.Kpis.ClosedCount != 215 || rr.Kpis.DropCount != 215 {
		t.Fatalf("expected 215 closed/drop (no 200-cap), got %+v", rr.Kpis)
	}
	if rr.Kpis.CliffDropCount != 3 || rr.Kpis.CliffCount != 3 {
		t.Fatalf("expected 3 true cliffs, got %+v", rr.Kpis)
	}
	if rr.Activity.ActiveCount != rr.Kpis.ActiveCount || rr.Activity.DropCount != 215 || rr.Activity.CliffCount != 3 {
		t.Fatalf("activity counters misaligned: %+v vs kpis %+v", rr.Activity, rr.Kpis)
	}
	var segDrops, segCliffs int64
	for _, seg := range rr.Activity.Segments {
		segDrops += seg.DropCount
		segCliffs += seg.CliffCount
	}
	if segDrops != 215 || segCliffs != 3 {
		t.Fatalf("activity segments sum mismatch: drops=%d cliffs=%d", segDrops, segCliffs)
	}
	if rr.Candidates[0].CliffDrops != 3 || rr.Candidates[0].SurvivalSampleCount != 215 {
		t.Fatalf("active candidate stats mismatch: %+v", rr.Candidates[0])
	}
	if len(rr.TopDomains) == 0 || rr.TopDomains[0].ClosedCount != 215 || rr.TopDomains[0].CliffDrops != 3 {
		t.Fatalf("top_domains mismatch: %+v", rr.TopDomains)
	}
	if !strings.Contains(rr.Rationale, "3 次异常中断") || !strings.Contains(rr.Rationale, "215 次") {
		t.Fatalf("rationale mismatch: %q", rr.Rationale)
	}

	// 2. Verify /api/sessions total_count & scope filter + conn_id.
	sResp, err := env.get("/api/sessions?window=1h&limit=5&scope=proxy")
	if err != nil {
		t.Fatalf("GET /api/sessions proxy: %v", err)
	}
	defer sResp.Body.Close()
	var sr SessionsResponse
	if err := json.NewDecoder(sResp.Body).Decode(&sr); err != nil {
		t.Fatalf("decode sessions: %v", err)
	}
	if sr.TotalCount != 215 || len(sr.Sessions) != 5 || sr.Sessions[0].ConnID == "" {
		t.Fatalf("unexpected proxy sessions resp: total=%d len=%d first=%+v", sr.TotalCount, len(sr.Sessions), sr.Sessions)
	}

	sdResp, err := env.get("/api/sessions?window=1h&limit=10&scope=direct")
	if err != nil {
		t.Fatalf("GET /api/sessions direct: %v", err)
	}
	defer sdResp.Body.Close()
	var sdr SessionsResponse
	if err := json.NewDecoder(sdResp.Body).Decode(&sdr); err != nil {
		t.Fatalf("decode direct sessions: %v", err)
	}
	if sdr.TotalCount != 4 || len(sdr.Sessions) != 4 || sdr.Sessions[0].CliffBucket != "" {
		t.Fatalf("unexpected direct sessions resp: total=%d len=%d first=%+v", sdr.TotalCount, len(sdr.Sessions), sdr.Sessions)
	}

	// 3. Verify /api/histogram scope filter.
	hProxy, err := env.get("/api/histogram?window=1h&scope=proxy")
	if err != nil {
		t.Fatalf("GET /api/histogram proxy: %v", err)
	}
	defer hProxy.Body.Close()
	var hp HistogramResponse
	if err := json.NewDecoder(hProxy.Body).Decode(&hp); err != nil {
		t.Fatalf("decode hp: %v", err)
	}
	var hpTotal int64
	for _, b := range hp.Buckets {
		hpTotal += b.Count
	}
	if hpTotal != 215 {
		t.Fatalf("expected proxy histogram total=215, got %d", hpTotal)
	}

	// 4. Verify /api/timeline scope filter + conn_id + severity only on true cliffs.
	tResp, err := env.get("/api/timeline?window=1h&scope=proxy&limit=100")
	if err != nil {
		t.Fatalf("GET /api/timeline: %v", err)
	}
	defer tResp.Body.Close()
	var tr TimelineResponse
	if err := json.NewDecoder(tResp.Body).Decode(&tr); err != nil {
		t.Fatalf("decode timeline: %v", err)
	}
	trueErrDrops := 0
	for _, ev := range tr.Events {
		if ev.Kind == "conn_drop" {
			if ev.ConnID == "" {
				t.Fatalf("conn_drop missing conn_id: %+v", ev)
			}
			if ev.Severity == "error" {
				trueErrDrops++
			}
		}
	}
	if trueErrDrops != 3 {
		t.Fatalf("expected strictly 3 error severity conn_drops in timeline, got %d", trueErrDrops)
	}

	// 5. Verify /api/proxies cache_diverged only for Selector, plus attention_reasons.
	pResp, err := env.get("/api/proxies")
	if err != nil {
		t.Fatalf("GET /api/proxies: %v", err)
	}
	defer pResp.Body.Close()
	var pr ProxiesResponse
	if err := json.NewDecoder(pResp.Body).Decode(&pr); err != nil {
		t.Fatalf("decode proxies: %v", err)
	}
	for _, g := range pr.Groups {
		if g.Name == "AI-Failover" && len(g.AttentionReasons) == 0 {
			t.Fatalf("expected attention_reasons on fixed AI-Failover group")
		}
		if g.Type != "Selector" && g.CacheDiverged {
			t.Fatalf("non-Selector group %s must not set cache_diverged", g.Name)
		}
	}

	// 6. Verify /api/config/runtime includes db_size_bytes, profile_name, profile_loaded, retention.
	rcResp, err := env.get("/api/config/runtime")
	if err != nil {
		t.Fatalf("GET /api/config/runtime: %v", err)
	}
	defer rcResp.Body.Close()
	var rc RuntimeConfigResponse
	if err := json.NewDecoder(rcResp.Body).Decode(&rc); err != nil {
		t.Fatalf("decode runtime: %v", err)
	}
	if rc.DBSizeBytes <= 0 || rc.Retention.SessionsDays != 30 || rc.Retention.HealthDays != 14 || rc.Retention.LogsDays != 7 || rc.Retention.AuditDays != 90 {
		t.Fatalf("unexpected runtime db/retention fields: %+v", rc)
	}

	// 7. Verify POST /api/system/cleanup enforces CSRF from UI origin & cleans expired row.
	noCSRFReq, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/api/system/cleanup", strings.NewReader("{}"))
	noCSRFReq.Header.Set("Origin", "http://localhost:5173")
	noCSRFReq.Header.Set("Content-Type", "application/json")
	noCSRFReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: env.srv.csrfToken})
	noCSRFRes, err := http.DefaultClient.Do(noCSRFReq)
	if err != nil {
		t.Fatalf("cleanup no-csrf: %v", err)
	}
	noCSRFRes.Body.Close()
	if noCSRFRes.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF token, got %d", noCSRFRes.StatusCode)
	}

	okReq, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/api/system/cleanup", strings.NewReader("{}"))
	okReq.Header.Set("Origin", "http://localhost:5173")
	okReq.Header.Set("Content-Type", "application/json")
	okReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: env.srv.csrfToken})
	okReq.Header.Set("X-Starline-CSRF", env.csrfToken)
	okRes, err := http.DefaultClient.Do(okReq)
	if err != nil {
		t.Fatalf("cleanup with csrf: %v", err)
	}
	defer okRes.Body.Close()
	if okRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on cleanup, got %d", okRes.StatusCode)
	}
	var clResp SystemCleanupResponse
	if err := json.NewDecoder(okRes.Body).Decode(&clResp); err != nil {
		t.Fatalf("decode cleanup: %v", err)
	}
	if !clResp.OK || clResp.Deleted.ConnSessions != 1 || clResp.TotalDeleted != 1 || clResp.AuditID == 0 {
		t.Fatalf("unexpected cleanup response: %+v", clResp)
	}
	audits, err := env.st.QueryControlAudit(ctx, now.Add(-time.Hour), "system.cleanup", 10)
	if err != nil || len(audits) != 1 || audits[0].Result != "ok" {
		t.Fatalf("expected system.cleanup audit row, got %+v err=%v", audits, err)
	}
}

func TestRound1OverviewRuntimeAndQuickProbe(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "r1.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	// Local mock target + local HTTP forward proxy for deterministic offline quick-probe testing.
	mockTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/204":
			w.WriteHeader(http.StatusNoContent)
		case "/robots.txt":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("User-agent: *\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockTarget.Close()

	mockProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req, err := http.NewRequestWithContext(r.Context(), r.Method, r.RequestURI, nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
	}))
	defer mockProxy.Close()

	mockMihomo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/version":
			_ = json.NewEncoder(w).Encode(map[string]any{"meta": true, "version": "v1.19.35"})
		case "/connections":
			_ = json.NewEncoder(w).Encode(mihomo.ConnectionsSnapshot{
				Connections: []mihomo.Connection{{
					ID: "live-1", Start: time.Now().UTC().Add(-10 * time.Second).Format(time.RFC3339Nano),
					Upload: 300, Download: 700,
					Chains:   []string{"Exit-Fast", "Biz-Fast"},
					Metadata: mihomo.Metadata{Host: "example.com", DestinationPort: "443", Network: "tcp"},
				}},
			})
		case "/proxies":
			ts := time.Now().UTC().Format(time.RFC3339Nano)
			_ = json.NewEncoder(w).Encode(mihomo.ProxiesResponse{
				Proxies: map[string]mihomo.ProxyInfo{
					"Biz-Slow":  {Name: "Biz-Slow", Type: "Selector", Now: "Exit-Slow", All: []string{"Exit-Slow"}, Alive: true, History: []mihomo.DelayHistory{{Time: ts, Delay: 240}}},
					"Biz-Fast":  {Name: "Biz-Fast", Type: "Selector", Now: "Exit-Fast", All: []string{"Exit-Fast"}, Alive: true, History: []mihomo.DelayHistory{{Time: ts, Delay: 75}}},
					"Pool-Auto": {Name: "Pool-Auto", Type: "URLTest", Now: "Exit-Fast", All: []string{"Exit-Fast"}, Alive: true, History: []mihomo.DelayHistory{{Time: ts, Delay: 75}}},
					"Exit-Slow": {Name: "Exit-Slow", Type: "VLESS", Alive: true, History: []mihomo.DelayHistory{{Time: ts, Delay: 240}}},
					"Exit-Fast": {Name: "Exit-Fast", Type: "VLESS", Alive: true, History: []mihomo.DelayHistory{{Time: ts, Delay: 75}}},
				},
			})
		case "/configs":
			_ = json.NewEncoder(w).Encode(map[string]any{"mode": "rule", "mixed-port": 0, "log-level": "info"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockMihomo.Close()

	mc := mihomo.NewClient(mockMihomo.URL, "secret-must-not-leak")
	tr := collector.NewConnTracker(mc, st, time.Hour)
	pp := collector.NewProxyPoller(mc, st, time.Hour)
	tr.PollOnce(ctx)
	pp.PollOnce(ctx)

	pr, err := probe.NewRunner(ctx, mockProxy.URL, st, nil)
	if err != nil {
		t.Fatalf("probe.NewRunner: %v", err)
	}
	srv := NewServerWithDeps(Deps{
		Store:         st,
		Tracker:       tr,
		Proxies:       pp,
		ProbeRunner:   pr,
		Mihomo:        mc,
		MihomoURL:     mockMihomo.URL,
		ProfileLoaded: true,
		Options:       ServerOptions{AllowDevCORS: true},
	})
	srv.quickProbeOverrides = map[string]string{
		"gstatic_204":    mockTarget.URL + "/204",
		"cloudflare_204": mockTarget.URL + "/204",
		"github_204":     mockTarget.URL + "/robots.txt",
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Fresh DB overview: has_sessions=false, has_probes=false, today traffic includes live conn.
	ovResp, err := testBearerGet(t, srv.AuthToken(), ts.URL+"/api/overview?window=24h")
	if err != nil {
		t.Fatalf("GET /api/overview: %v", err)
	}
	var ov OverviewResponse
	if err := json.NewDecoder(ovResp.Body).Decode(&ov); err != nil {
		ovResp.Body.Close()
		t.Fatalf("decode overview: %v", err)
	}
	ovResp.Body.Close()
	if ov.QuickHealth != "ok" {
		t.Fatalf("expected quick_health=ok, got %q", ov.QuickHealth)
	}
	if ov.TodayUpBytes != 300 || ov.TodayDownBytes != 700 {
		t.Fatalf("expected today traffic 300/700 from live conn, got %d/%d", ov.TodayUpBytes, ov.TodayDownBytes)
	}
	if ov.TodayClosedCount != 0 || ov.TodayCliffDropCount != 0 {
		t.Fatalf("expected today closed/cliff 0/0 on fresh DB, got %d/%d", ov.TodayClosedCount, ov.TodayCliffDropCount)
	}
	if !ov.Onboarding.MihomoConnected || !ov.Onboarding.ProfileLoaded || ov.Onboarding.HasSessions || ov.Onboarding.HasProbes {
		t.Fatalf("unexpected onboarding status on fresh DB: %+v", ov.Onboarding)
	}
	if ov.Onboarding.MixedProxyURL != mockProxy.URL || ov.Onboarding.ControllerURL != mockMihomo.URL {
		t.Fatalf("unexpected onboarding URLs: %+v", ov.Onboarding)
	}
	if ov.FastestBusinessGroup == nil || ov.FastestBusinessGroup.Name != "Biz-Fast" || ov.FastestBusinessGroup.DelayMS != 75 {
		t.Fatalf("expected fastest_business_group=Biz-Fast(75ms), got %+v", ov.FastestBusinessGroup)
	}

	// One uncorroborated timeout today must not impair health. The older correlated drop only affects the 7d window.
	now := time.Now().UTC().Truncate(time.Second)
	if err := st.InsertConnSessions(ctx, []store.ConnSession{{
		ConnID: "suspect", Host: "idle.example.com", Chain: []string{"Exit-Slow", "Biz-Slow"},
		OpenTS: now.Add(-60 * time.Second), CloseTS: now, DurationMS: 60000, IdleBeforeCloseMS: 59995, CliffBucket: "59s",
	}}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		_ = st.InsertConnSessions(ctx, []store.ConnSession{{
			ConnID: "s-" + string(rune('a'+i)), Host: "short.example.com",
			Chain: []string{"Exit-Fast", "Biz-Fast"}, ChainHead: "Exit-Fast",
			OpenTS: now.Add(-4 * time.Second), CloseTS: now.Add(-2 * time.Second), LastActiveTS: now.Add(-2 * time.Second),
			DurationMS: 2000, IdleBeforeCloseMS: 100, UpBytes: 10, DownBytes: 20,
		}})
	}
	_ = st.InsertConnSessions(ctx, []store.ConnSession{{
		ConnID: "old-cliff", Host: "old.example.com",
		Chain: []string{"Exit-Fast", "Biz-Fast"}, ChainHead: "Exit-Fast",
		OpenTS: now.Add(-49 * time.Hour), CloseTS: now.Add(-48 * time.Hour), LastActiveTS: now.Add(-48*time.Hour - 55*time.Second),
		DurationMS: 59000, IdleBeforeCloseMS: 55000, CliffBucket: "59s", IsAIHost: true,
	}})
	if _, err := st.InsertAgyEvents(ctx, []store.AgyEvent{{TS: now.Add(-48 * time.Hour), Host: "old.example.com"}}); err != nil {
		t.Fatal(err)
	}
	ovResp2, _ := testBearerGet(t, srv.AuthToken(), ts.URL+"/api/overview?window=7d")
	var ov2 OverviewResponse
	_ = json.NewDecoder(ovResp2.Body).Decode(&ov2)
	ovResp2.Body.Close()
	if !ov2.Onboarding.HasSessions || ov2.TodayUpBytes != 350 || ov2.TodayDownBytes != 800 {
		t.Fatalf("expected has_sessions=true and traffic 350/800, got %+v", ov2)
	}
	if ov2.TodayClosedCount != 6 || ov2.TodayCliffDropCount != 0 || ov2.TodaySuspectedTimeoutCount != 1 || ov2.ClosedCount != 7 || ov2.CliffDropCount != 1 || ov2.SuspectedTimeoutCount != 1 {
		t.Fatalf("expected today=6/0 vs 7d=7/1, got today=%d/%d win=%d/%d", ov2.TodayClosedCount, ov2.TodayCliffDropCount, ov2.ClosedCount, ov2.CliffDropCount)
	}
	if ov2.QuickHealth != "ok" {
		t.Fatalf("expected quick_health=ok (no cliff today), got %q", ov2.QuickHealth)
	}

	// Verify GET /api/profile/discover (read-only, capped, no secrets/paths).
	discResp, err := testBearerGet(t, srv.AuthToken(), ts.URL+"/api/profile/discover")
	if err != nil {
		t.Fatalf("GET /api/profile/discover: %v", err)
	}
	var disc ProfileDiscoverResponse
	if err := json.NewDecoder(discResp.Body).Decode(&disc); err != nil {
		discResp.Body.Close()
		t.Fatalf("decode discover: %v", err)
	}
	discResp.Body.Close()
	if !disc.ProfileLoaded || disc.DetectedGroupCount != 3 || disc.DetectedBusinessGroupCount != 2 || len(disc.DetectedBusinessGroups) != 2 || disc.SuggestedDefaultGroup == "" || disc.ConfigHint == "" {
		t.Fatalf("unexpected profile discover response: %+v", disc)
	}
	if strings.Contains(disc.ConfigHint, ":") || strings.Contains(disc.ConfigHint, "\\") {
		t.Fatalf("config_hint must not leak absolute host paths: %q", disc.ConfigHint)
	}

	relResp, _ := testBearerGet(t, srv.AuthToken(), ts.URL+"/api/reliability?window=1h")
	var rel ReliabilityResponse
	_ = json.NewDecoder(relResp.Body).Decode(&rel)
	relResp.Body.Close()
	foundFast := false
	for _, n := range rel.Nodes {
		if n.Name == "Exit-Fast" {
			foundFast = true
			if n.LongConnSampleCount != 0 || n.LongConnSurvivalPct != 0 || n.ShortConnCount != 5 {
				t.Fatalf("unexpected Exit-Fast long_conn stats: %+v", n)
			}
		}
	}
	if !foundFast {
		t.Fatalf("expected Exit-Fast in reliability nodes: %+v", rel.Nodes)
	}

	// 2. Runtime config includes mixed_proxy_url and leaks no secret.
	rcResp, err := testBearerGet(t, srv.AuthToken(), ts.URL+"/api/config/runtime")
	if err != nil {
		t.Fatalf("GET /api/config/runtime: %v", err)
	}
	var rc RuntimeConfigResponse
	_ = json.NewDecoder(rcResp.Body).Decode(&rc)
	rcResp.Body.Close()
	if rc.MixedProxyURL != mockProxy.URL {
		t.Fatalf("expected mixed_proxy_url=%q, got %q", mockProxy.URL, rc.MixedProxyURL)
	}

	// 3. POST /api/probe/quick CSRF & preset whitelist enforcement.
	noCSRFReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/probe/quick", strings.NewReader("{}"))
	noCSRFReq.Header.Set("Origin", "http://localhost:5173")
	noCSRFReq.Header.Set("Content-Type", "application/json")
	noCSRFReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: srv.csrfToken})
	noCSRFRes, err := http.DefaultClient.Do(noCSRFReq)
	if err != nil {
		t.Fatalf("quick probe no-csrf: %v", err)
	}
	noCSRFRes.Body.Close()
	if noCSRFRes.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF token, got %d", noCSRFRes.StatusCode)
	}

	badPresetReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/probe/quick", strings.NewReader(`{"presets":["evil_target"]}`))
	badPresetReq.Header.Set("Origin", "http://localhost:5173")
	badPresetReq.Header.Set("Content-Type", "application/json")
	badPresetReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: srv.csrfToken})
	badPresetReq.Header.Set("X-Starline-CSRF", srv.csrfHeaderValue())
	badPresetRes, err := http.DefaultClient.Do(badPresetReq)
	if err != nil {
		t.Fatalf("quick probe bad preset: %v", err)
	}
	badPresetRes.Body.Close()
	if badPresetRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-whitelisted preset, got %d", badPresetRes.StatusCode)
	}

	ssrfReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/probe/quick", strings.NewReader(`{"url":"http://169.254.169.254/latest/meta-data/"}`))
	ssrfReq.Header.Set("Origin", "http://localhost:5173")
	ssrfReq.Header.Set("Content-Type", "application/json")
	ssrfReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: srv.csrfToken})
	ssrfReq.Header.Set("X-Starline-CSRF", srv.csrfHeaderValue())
	ssrfRes, err := http.DefaultClient.Do(ssrfReq)
	if err != nil {
		t.Fatalf("quick probe ssrf field: %v", err)
	}
	ssrfRes.Body.Close()
	if ssrfRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for custom url field, got %d", ssrfRes.StatusCode)
	}

	// 4. Valid quick probe request executes all 3 whitelisted presets concurrently via proxy.
	okReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/probe/quick", strings.NewReader("{}"))
	okReq.Header.Set("Origin", "http://localhost:5173")
	okReq.Header.Set("Content-Type", "application/json")
	okReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: srv.csrfToken})
	okReq.Header.Set("X-Starline-CSRF", srv.csrfHeaderValue())
	okRes, err := http.DefaultClient.Do(okReq)
	if err != nil {
		t.Fatalf("quick probe ok: %v", err)
	}
	defer okRes.Body.Close()
	if okRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on quick probe, got %d", okRes.StatusCode)
	}
	var qp QuickProbeResponse
	if err := json.NewDecoder(okRes.Body).Decode(&qp); err != nil {
		t.Fatalf("decode quick probe: %v", err)
	}
	if qp.ProxyURL != mockProxy.URL || qp.CheckedAt == "" || len(qp.Results) != 3 {
		t.Fatalf("unexpected quick probe response: %+v", qp)
	}
	for _, item := range qp.Results {
		if !item.OK {
			t.Fatalf("expected preset %s ok=true, got %+v", item.Preset, item)
		}
		if (item.Preset == "gstatic_204" || item.Preset == "cloudflare_204") && item.StatusCode != http.StatusNoContent {
			t.Fatalf("expected 204 for %s, got %d", item.Preset, item.StatusCode)
		}
		if item.Preset == "github_204" && item.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 for github_204, got %d", item.StatusCode)
		}
	}

	// 5. Offline / no-proxy quick probe returns HTTP 200 with friendly per-item ok=false errors.
	offlineSrv := NewServerWithDeps(Deps{
		Store:   st,
		Tracker: collector.NewConnTracker(nil, st, time.Hour),
		Proxies: collector.NewProxyPoller(nil, st, time.Hour),
		Options: ServerOptions{AllowDevCORS: true},
	})
	offlineTS := httptest.NewServer(offlineSrv.Handler())
	defer offlineTS.Close()

	offReq, _ := http.NewRequest(http.MethodPost, offlineTS.URL+"/api/probe/quick", strings.NewReader(`{"presets":["gstatic_204"]}`))
	offReq.Header.Set("Origin", "http://localhost:5173")
	offReq.Header.Set("Content-Type", "application/json")
	offReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: offlineSrv.csrfToken})
	offReq.Header.Set("X-Starline-CSRF", offlineSrv.csrfHeaderValue())
	offRes, err := http.DefaultClient.Do(offReq)
	if err != nil {
		t.Fatalf("offline quick probe: %v", err)
	}
	defer offRes.Body.Close()
	if offRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on offline quick probe, got %d", offRes.StatusCode)
	}
	var offQP QuickProbeResponse
	if err := json.NewDecoder(offRes.Body).Decode(&offQP); err != nil {
		t.Fatalf("decode offline quick probe: %v", err)
	}
	if len(offQP.Results) != 1 || offQP.Results[0].OK || offQP.Results[0].Error == "" {
		t.Fatalf("expected friendly ok=false error when offline, got %+v", offQP)
	}
}
