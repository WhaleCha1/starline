package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"starline/internal/compiler"
	"starline/internal/kernel"
	"starline/internal/mihomo"
	"starline/internal/rulesets"
	"starline/internal/store"
)

const rawNodesYAML = `proxies:
  - name: "剩余流量 50GB"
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
  - name: "🇯🇵 日本 01"
    type: hysteria2
    server: 198.51.100.5
    port: 443
`

func TestRuleStackEndpointsTemplateGlobalAndRollback(t *testing.T) {
	srv, ts, fk, _, token := newP2ATestEnv(t)

	// Create two local raw-node profiles; activate first.
	resp, raw := doAuthJSON(t, ts, token, http.MethodPost, "/api/profiles", map[string]any{
		"name":         "Raw Nodes A",
		"kind":         "local",
		"content_yaml": rawNodesYAML,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create profile A: %d %s", resp.StatusCode, raw)
	}
	var profA ProfileDTO
	_ = json.Unmarshal(raw, &profA)
	if profA.Shape == nil || profA.Shape.Kind != "raw_nodes" || !profA.Shape.SuggestManagedRules {
		t.Fatalf("expected raw_nodes shape with suggest_managed_rules=true, got %+v", profA.Shape)
	}
	if profA.RuleTemplate != compiler.RuleTemplatePreserve {
		t.Fatalf("expected default rule_template=preserve, got %q", profA.RuleTemplate)
	}

	resp, raw = doAuthJSON(t, ts, token, http.MethodPost, "/api/profiles", map[string]any{
		"name":         "Raw Nodes B",
		"kind":         "local",
		"content_yaml": rawNodesYAML,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create profile B: %d %s", resp.StatusCode, raw)
	}
	var profB ProfileDTO
	_ = json.Unmarshal(raw, &profB)

	resp, raw = doAuthJSON(t, ts, token, http.MethodPost, "/api/profiles/"+profA.ID+"/activate", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("activate profile A: %d %s", resp.StatusCode, raw)
	}

	// GET /api/rules/stack initial state.
	resp, raw = doAuthJSON(t, ts, token, http.MethodGet, "/api/rules/stack", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/rules/stack: %d %s", resp.StatusCode, raw)
	}
	var stack RuleStackResponse
	if err := json.Unmarshal(raw, &stack); err != nil {
		t.Fatalf("decode stack: %v", err)
	}
	if stack.ActiveProfileID != profA.ID || stack.RuleTemplate != compiler.RuleTemplatePreserve {
		t.Fatalf("unexpected initial stack: %+v", stack)
	}
	if len(stack.ManagedModules) != 6 {
		t.Fatalf("expected 6 managed modules, got %d", len(stack.ManagedModules))
	}

	// PUT /api/rules/global validation rejects bad lines.
	badGlobal := []struct {
		name  string
		rules []string
	}{
		{"empty line", []string{""}},
		{"control char", []string{"DOMAIN,a.com,DIRECT\nMATCH,DIRECT"}},
		{"single token", []string{"INVALID"}},
		{"missing target", []string{"DOMAIN,a.com"}},
		{"empty MATCH target", []string{"MATCH,"}},
	}
	for _, tc := range badGlobal {
		resp, raw = doAuthJSON(t, ts, token, http.MethodPut, "/api/rules/global", map[string]any{"rules": tc.rules})
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("bad global (%s): want 400, got %d (%s)", tc.name, resp.StatusCode, raw)
		}
	}

	// Start kernel and test PUT /api/rules/global.
	fk.state = kernel.StateRunning
	resp, raw = doAuthJSON(t, ts, token, http.MethodPut, "/api/rules/global", map[string]any{
		"rules": []string{"DOMAIN-SUFFIX,global.example,DIRECT", "MATCH,DIRECT"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/rules/global: %d %s", resp.StatusCode, raw)
	}
	var gResp UpdateGlobalRulesResponse
	_ = json.Unmarshal(raw, &gResp)
	if !gResp.OK || !gResp.Reloaded || len(gResp.Rules) != 2 {
		t.Fatalf("unexpected PUT global response: %+v", gResp)
	}

	// PUT /api/rules/global rollback on reload failure.
	fk.reloadErr = errors.New("boom reload")
	resp, raw = doAuthJSON(t, ts, token, http.MethodPut, "/api/rules/global", map[string]any{
		"rules": []string{"DOMAIN-SUFFIX,rollback.example,REJECT"},
	})
	fk.reloadErr = nil
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("PUT global reload fail: want 422, got %d (%s)", resp.StatusCode, raw)
	}
	resp, raw = doAuthJSON(t, ts, token, http.MethodGet, "/api/rules/stack", nil)
	_ = json.Unmarshal(raw, &stack)
	if len(stack.GlobalRules) != 2 || stack.GlobalRules[0] != "DOMAIN-SUFFIX,global.example,DIRECT" {
		t.Fatalf("global rules were not rolled back: %+v", stack.GlobalRules)
	}

	// Default quick-rule scope (omitted) writes to global rules and keeps profile prepend_rules separate.
	resp, raw = doAuthJSON(t, ts, token, http.MethodPost, "/api/profiles/active/quick-rule", map[string]string{
		"domain":     "quick-global.example",
		"match_type": "domain_suffix",
		"action":     "REJECT",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("default quick-rule (global): %d %s", resp.StatusCode, raw)
	}
	var qr QuickRuleResponse
	_ = json.Unmarshal(raw, &qr)
	if !qr.OK || qr.Scope != "global" || !qr.Reloaded || len(qr.GlobalRules) != 3 || qr.GlobalRules[0] != "DOMAIN-SUFFIX,quick-global.example,REJECT" {
		t.Fatalf("unexpected default global quick-rule response: %+v", qr)
	}

	// PUT /api/rules/template validation rejects bad template/mirror.
	resp, raw = doAuthJSON(t, ts, token, http.MethodPut, "/api/rules/template", map[string]any{"rule_template": "invalid"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid template: want 400, got %d (%s)", resp.StatusCode, raw)
	}
	badMirror := "ftp"
	resp, raw = doAuthJSON(t, ts, token, http.MethodPut, "/api/rules/template", map[string]any{
		"rule_template":  compiler.RuleTemplateStarlineStandard,
		"ruleset_mirror": badMirror,
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid mirror: want 400, got %d (%s)", resp.StatusCode, raw)
	}

	// PUT /api/rules/template on active profile A -> reloads kernel and updates rule_template.
	disableAds := false
	resp, raw = doAuthJSON(t, ts, token, http.MethodPut, "/api/rules/template", map[string]any{
		"rule_template":  compiler.RuleTemplateStarlineStandard,
		"enable_ads_block": disableAds,
		"ruleset_mirror": rulesets.MirrorGitHub,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT template active: %d %s", resp.StatusCode, raw)
	}
	var tResp UpdateRuleTemplateResponse
	_ = json.Unmarshal(raw, &tResp)
	if !tResp.OK || !tResp.Reloaded || tResp.RuleTemplate != compiler.RuleTemplateStarlineStandard || tResp.TemplateConfig.EnableAdsBlock || tResp.TemplateConfig.RulesetMirror != rulesets.MirrorGitHub {
		t.Fatalf("unexpected template response: %+v", tResp)
	}

	// PUT /api/rules/template targeting inactive profile B must NOT reload active kernel.
	reloadsBefore := fk.reloadedCount
	resp, raw = doAuthJSON(t, ts, token, http.MethodPut, "/api/rules/template", map[string]any{
		"profile_id":    profB.ID,
		"rule_template": compiler.RuleTemplateStarlineStandard,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT template inactive: %d %s", resp.StatusCode, raw)
	}
	_ = json.Unmarshal(raw, &tResp)
	if tResp.Reloaded || fk.reloadedCount != reloadsBefore {
		t.Fatalf("inactive profile template update must not reload kernel (reloaded=%v count=%d->%d)", tResp.Reloaded, reloadsBefore, fk.reloadedCount)
	}

	// Verify GET /api/profiles/{id} returns updated rule_template.
	resp, raw = doAuthJSON(t, ts, token, http.MethodGet, "/api/profiles/"+profB.ID, nil)
	var gotB ProfileDTO
	_ = json.Unmarshal(raw, &gotB)
	if gotB.RuleTemplate != compiler.RuleTemplateStarlineStandard {
		t.Fatalf("profile B rule_template=%q, want starline_standard", gotB.RuleTemplate)
	}

	// Verify PUT /api/rules/template reload failure rolls back DB override.
	fk.reloadErr = errors.New("template reload fail")
	resp, raw = doAuthJSON(t, ts, token, http.MethodPut, "/api/rules/template", map[string]any{
		"rule_template": compiler.RuleTemplatePreserve,
	})
	fk.reloadErr = nil
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("template reload fail: want 422, got %d (%s)", resp.StatusCode, raw)
	}
	resp, raw = doAuthJSON(t, ts, token, http.MethodGet, "/api/rules/stack", nil)
	_ = json.Unmarshal(raw, &stack)
	if stack.RuleTemplate != compiler.RuleTemplateStarlineStandard {
		t.Fatalf("template was not rolled back after reload failure: %q", stack.RuleTemplate)
	}

	// Kernel stopped + apply=true writes active.yaml with global rules at top.
	fk.state = kernel.StateStopped
	resp, raw = doAuthJSON(t, ts, token, http.MethodPut, "/api/rules/global", map[string]any{
		"rules": []string{"DOMAIN-SUFFIX,top-priority.example,DIRECT"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT global stopped: %d %s", resp.StatusCode, raw)
	}
	activeBytes, err := os.ReadFile(filepath.Join(srv.configDir, "active.yaml"))
	if err != nil {
		t.Fatalf("read active.yaml: %v", err)
	}
	if !strings.Contains(string(activeBytes), "DOMAIN-SUFFIX,top-priority.example,DIRECT") {
		t.Fatalf("active.yaml missing top-priority global rule")
	}
}

func TestDanglingGlobalRulesAuditAndRepairEndpoint(t *testing.T) {
	_, ts, fk, _, token := newP2ATestEnv(t)

	resp, raw := doAuthJSON(t, ts, token, http.MethodPost, "/api/profiles", map[string]any{
		"name":         "Repair Test",
		"kind":         "local",
		"content_yaml": rawNodesYAML,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create profile: %d %s", resp.StatusCode, raw)
	}
	var prof ProfileDTO
	_ = json.Unmarshal(raw, &prof)

	resp, raw = doAuthJSON(t, ts, token, http.MethodPost, "/api/profiles/"+prof.ID+"/activate", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("activate profile: %d %s", resp.StatusCode, raw)
	}

	// Enable starline_standard so managed group rulesets.GroupAI exists and is NOT flagged as dangling.
	resp, raw = doAuthJSON(t, ts, token, http.MethodPut, "/api/rules/template", map[string]any{
		"rule_template": compiler.RuleTemplateStarlineStandard,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT template: %d %s", resp.StatusCode, raw)
	}

	initialRules := []string{
		"DOMAIN-SUFFIX,ai.example," + rulesets.GroupAI,
		"DOMAIN-SUFFIX,old-a.example,OldRemovedGroup",
		"IP-CIDR,203.0.113.0/24,OldRemovedGroup,no-resolve",
		"DOMAIN-SUFFIX,ok.example,DIRECT",
	}
	fk.state = kernel.StateRunning
	resp, raw = doAuthJSON(t, ts, token, http.MethodPut, "/api/rules/global", map[string]any{
		"rules": initialRules,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT global: %d %s", resp.StatusCode, raw)
	}

	// GET /api/rules/stack reports the 2 dangling rules, NOT the managed GroupAI rule.
	resp, raw = doAuthJSON(t, ts, token, http.MethodGet, "/api/rules/stack", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/rules/stack: %d %s", resp.StatusCode, raw)
	}
	var stack RuleStackResponse
	if err := json.Unmarshal(raw, &stack); err != nil {
		t.Fatalf("decode stack: %v", err)
	}
	if len(stack.DanglingGlobalRules) != 2 {
		t.Fatalf("expected 2 dangling global rules, got %+v", stack.DanglingGlobalRules)
	}
	if stack.DanglingGlobalRules[0].SuggestedGroup != rulesets.GroupFallback {
		t.Fatalf("expected suggested group %q, got %q", rulesets.GroupFallback, stack.DanglingGlobalRules[0].SuggestedGroup)
	}

	// Invalid target_group rejected with 400.
	resp, raw = doAuthJSON(t, ts, token, http.MethodPost, "/api/rules/global/repair", map[string]any{
		"target_group": "DoesNotExistGroup",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid target_group: want 400, got %d (%s)", resp.StatusCode, raw)
	}

	// Dry run previews repair without persisting or reloading.
	reloadsBefore := fk.reloadedCount
	resp, raw = doAuthJSON(t, ts, token, http.MethodPost, "/api/rules/global/repair", map[string]any{
		"dry_run": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dry run repair: %d %s", resp.StatusCode, raw)
	}
	var dryResp RepairGlobalRulesResponse
	if err := json.Unmarshal(raw, &dryResp); err != nil {
		t.Fatalf("decode dryResp: %v", err)
	}
	if !dryResp.OK || dryResp.RepairedCount != 2 || dryResp.Reloaded || len(dryResp.DanglingBefore) != 2 || dryResp.TargetGroup != rulesets.GroupFallback {
		t.Fatalf("unexpected dry run response: %+v", dryResp)
	}
	if fk.reloadedCount != reloadsBefore {
		t.Fatalf("dry run must not reload kernel")
	}
	if dryResp.GlobalRules[2] != "IP-CIDR,203.0.113.0/24,"+rulesets.GroupFallback+",no-resolve" {
		t.Fatalf("dry run did not preserve no-resolve flag: %q", dryResp.GlobalRules[2])
	}

	// Verify DB still has dangling rules after dry_run.
	resp, raw = doAuthJSON(t, ts, token, http.MethodGet, "/api/rules/stack", nil)
	_ = json.Unmarshal(raw, &stack)
	if len(stack.DanglingGlobalRules) != 2 {
		t.Fatalf("dry run mutated stored global rules: %+v", stack.DanglingGlobalRules)
	}

	// Reload failure rolls back DB.
	fk.reloadErr = errors.New("repair reload boom")
	resp, raw = doAuthJSON(t, ts, token, http.MethodPost, "/api/rules/global/repair", map[string]any{
		"target_group": rulesets.GroupProxy,
	})
	fk.reloadErr = nil
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("repair reload fail: want 422, got %d (%s)", resp.StatusCode, raw)
	}
	resp, raw = doAuthJSON(t, ts, token, http.MethodGet, "/api/rules/stack", nil)
	_ = json.Unmarshal(raw, &stack)
	if len(stack.DanglingGlobalRules) != 2 {
		t.Fatalf("reload failure did not roll back global rules: %+v", stack.DanglingGlobalRules)
	}

	// Successful repair with explicit target_group persists, reloads, and clears dangling list.
	resp, raw = doAuthJSON(t, ts, token, http.MethodPost, "/api/rules/global/repair", map[string]any{
		"target_group": rulesets.GroupProxy,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("repair: %d %s", resp.StatusCode, raw)
	}
	var repResp RepairGlobalRulesResponse
	if err := json.Unmarshal(raw, &repResp); err != nil {
		t.Fatalf("decode repResp: %v", err)
	}
	if !repResp.OK || repResp.RepairedCount != 2 || !repResp.Reloaded || repResp.TargetGroup != rulesets.GroupProxy {
		t.Fatalf("unexpected repair response: %+v", repResp)
	}
	if repResp.Stack == nil || len(repResp.Stack.DanglingGlobalRules) != 0 {
		t.Fatalf("expected 0 dangling rules after repair, got %+v", repResp.Stack)
	}
	wantRepaired := []string{
		"DOMAIN-SUFFIX,ai.example," + rulesets.GroupAI,
		"DOMAIN-SUFFIX,old-a.example," + rulesets.GroupProxy,
		"IP-CIDR,203.0.113.0/24," + rulesets.GroupProxy + ",no-resolve",
		"DOMAIN-SUFFIX,ok.example,DIRECT",
	}
	for i, w := range wantRepaired {
		if repResp.GlobalRules[i] != w {
			t.Errorf("repaired global rule[%d] = %q, want %q", i, repResp.GlobalRules[i], w)
		}
	}
}

func TestHandleRulesSourceLayerClassification(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "layers.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	mockMihomo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/rules" {
			_ = json.NewEncoder(w).Encode(mihomo.RulesResponse{
				Rules: []mihomo.Rule{
					{Type: "DomainSuffix", Payload: "global.example", Proxy: "DIRECT"},
					{Type: "DomainSuffix", Payload: "prof.example", Proxy: "REJECT"},
					{Type: "RuleSet", Payload: "sl-ai", Proxy: rulesets.GroupAI},
					{Type: "DomainSuffix", Payload: "openai.com", Proxy: rulesets.GroupAI},
					{Type: "DomainSuffix", Payload: "legacy.example", Proxy: "PROXY"},
				},
			})
			return
		}
		if r.URL.Path == "/providers/rules" {
			_ = json.NewEncoder(w).Encode(mihomo.RuleProvidersResponse{Providers: map[string]mihomo.RuleProvider{}})
			return
		}
		http.NotFound(w, r)
	}))
	defer mockMihomo.Close()

	mc := mihomo.NewClient(mockMihomo.URL, "")
	srv := NewServerWithDeps(Deps{
		Store:  st,
		Mihomo: mc,
	})
	srv.protectFn = func(b []byte) ([]byte, error) { return append([]byte(nil), b...), nil }
	srv.unprotectFn = func(b []byte) ([]byte, error) { return append([]byte(nil), b...), nil }
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	token := srv.AuthToken()

	// Create and activate a profile with starline_standard + profile_override rule + global rule.
	resp, raw := doAuthJSON(t, ts, token, http.MethodPost, "/api/profiles", map[string]any{
		"name":         "Layers",
		"kind":         "local",
		"content_yaml": rawNodesYAML,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create profile: %d %s", resp.StatusCode, raw)
	}
	var prof ProfileDTO
	_ = json.Unmarshal(raw, &prof)

	resp, _ = doAuthJSON(t, ts, token, http.MethodPost, "/api/profiles/"+prof.ID+"/activate", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("activate profile: %d", resp.StatusCode)
	}
	resp, _ = doAuthJSON(t, ts, token, http.MethodPut, "/api/profiles/"+prof.ID+"/overrides", map[string]any{
		"patch": map[string]any{
			"rule_template": compiler.RuleTemplateStarlineStandard,
			"prepend_rules": []string{"DOMAIN-SUFFIX,prof.example,REJECT"},
		},
		"apply": false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put overrides: %d", resp.StatusCode)
	}
	resp, _ = doAuthJSON(t, ts, token, http.MethodPut, "/api/rules/global", map[string]any{
		"rules": []string{"DOMAIN-SUFFIX,global.example,DIRECT"},
		"apply": false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put global: %d", resp.StatusCode)
	}

	resp, raw = doAuthJSON(t, ts, token, http.MethodGet, "/api/rules", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/rules: %d %s", resp.StatusCode, raw)
	}
	var rr RulesResponse
	if err := json.Unmarshal(raw, &rr); err != nil {
		t.Fatalf("decode rules: %v", err)
	}
	want := []string{"global", "profile_override", "managed_ruleset", "managed_patch", "profile_base"}
	if len(rr.Rules) != len(want) {
		t.Fatalf("expected %d rules, got %d", len(want), len(rr.Rules))
	}
	for i, w := range want {
		if rr.Rules[i].SourceLayer != w {
			t.Errorf("rule[%d] (%s %s) source_layer=%q, want %q", i, rr.Rules[i].Type, rr.Rules[i].Payload, rr.Rules[i].SourceLayer, w)
		}
	}
}
