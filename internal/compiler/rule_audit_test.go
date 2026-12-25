package compiler

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"starline/internal/rulesets"
)

func TestAuditDanglingRulesAndSuggestions(t *testing.T) {
	doc := map[string]any{
		"proxies": []any{
			map[string]any{"name": "Leaf-HK"},
		},
		"proxy-groups": []any{
			map[string]any{"name": "First-Group"},
			map[string]any{"name": rulesets.GroupProxy},
			map[string]any{"name": rulesets.GroupFallback},
		},
		"rules": []any{
			"MATCH,First-Group",
		},
	}

	rules := []string{
		"",
		"# comment line",
		"DOMAIN-SUFFIX,ok.example,DIRECT",
		"DOMAIN-SUFFIX,compat.example,COMPATIBLE",
		"DOMAIN-SUFFIX,global.example,GLOBAL",
		"DOMAIN-SUFFIX,drop.example,REJECT-DROP",
		"DOMAIN-SUFFIX,pass.example,PASS",
		"DOMAIN-SUFFIX,leaf.example,Leaf-HK",
		"DOMAIN-SUFFIX,grp.example," + rulesets.GroupProxy,
		"DOMAIN-SUFFIX,gone.example,Missing-A",
		"IP-CIDR,203.0.113.0/24,Missing-B,no-resolve",
		"AND,((DST-PORT,443),(DOMAIN-SUFFIX,x.example)),Missing-C,no-resolve",
		"AND,((DST-PORT,443),Missing-Malformed",
		"SUB-RULE,(DOMAIN-SUFFIX,sub.example),MySubRuleTable",
		"MATCH,Missing-Match",
		"DOMAIN-SUFFIX,lower.example,direct",
		"DOMAIN-SUFFIX,case-miss.example,leaf-hk",
	}

	got := AuditDanglingRules(doc, rules)
	want := []struct {
		index   int
		missing string
		suggest string
	}{
		{9, "Missing-A", rulesets.GroupFallback},
		{10, "Missing-B", rulesets.GroupFallback},
		{11, "Missing-C", rulesets.GroupFallback},
		{14, "Missing-Match", rulesets.GroupFallback},
		{16, "leaf-hk", rulesets.GroupFallback},
	}
	if len(got) != len(want) {
		t.Fatalf("expected %d dangling rules, got %d: %+v", len(want), len(got), got)
	}
	for i, w := range want {
		if got[i].Index != w.index || got[i].MissingTarget != w.missing || got[i].SuggestedGroup != w.suggest {
			t.Errorf("dangling[%d] = %+v, want index=%d missing=%q suggest=%q", i, got[i], w.index, w.missing, w.suggest)
		}
		if got[i].Rule != rules[w.index] {
			t.Errorf("dangling[%d].Rule = %q, want %q", i, got[i].Rule, rules[w.index])
		}
	}

	// Verify fallback precedence when GroupFallback absent:
	// 1. GroupProxy
	docProxy := map[string]any{
		"proxy-groups": []any{
			map[string]any{"name": "Other"},
			map[string]any{"name": rulesets.GroupProxy},
		},
	}
	if d := AuditDanglingRules(docProxy, []string{"MATCH,Nope"}); len(d) != 1 || d[0].SuggestedGroup != rulesets.GroupProxy {
		t.Fatalf("expected GroupProxy suggestion, got %+v", d)
	}

	// 2. Last valid MATCH target
	docMatch := map[string]any{
		"proxy-groups": []any{
			map[string]any{"name": "First"},
			map[string]any{"name": "MatchTarget"},
		},
		"rules": []any{
			"MATCH,First",
			"MATCH,MatchTarget",
			"MATCH,InvalidMatch",
		},
	}
	if d := AuditDanglingRules(docMatch, []string{"MATCH,Nope"}); len(d) != 1 || d[0].SuggestedGroup != "MatchTarget" {
		t.Fatalf("expected last valid MATCH target suggestion, got %+v", d)
	}

	// 3. First proxy-groups[*].name
	docFirst := map[string]any{
		"proxy-groups": []any{
			map[string]any{"name": "First"},
			map[string]any{"name": "Second"},
		},
	}
	if d := AuditDanglingRules(docFirst, []string{"MATCH,Nope"}); len(d) != 1 || d[0].SuggestedGroup != "First" {
		t.Fatalf("expected First group suggestion, got %+v", d)
	}

	// 4. DIRECT when no groups exist
	docEmpty := map[string]any{}
	if d := AuditDanglingRules(docEmpty, []string{"MATCH,Nope"}); len(d) != 1 || d[0].SuggestedGroup != "DIRECT" {
		t.Fatalf("expected DIRECT suggestion, got %+v", d)
	}
}

func TestRepairDanglingRulesPreservesFlagsAndOriginalSlice(t *testing.T) {
	rules := []string{
		"DOMAIN-SUFFIX,ok.example,DIRECT",
		"IP-CIDR,203.0.113.0/24,OldGroup,no-resolve",
		"AND,((DST-PORT,22),(IP-CIDR,10.0.0.0/8)),OldRelay,src",
		"MATCH,OldMatch",
		"DOMAIN-SUFFIX,emoji.example,🚀 旧分组",
	}
	orig := append([]string(nil), rules...)
	dangling := []DanglingRule{
		{Index: 1, Rule: rules[1], MissingTarget: "OldGroup", SuggestedGroup: "Suggested"},
		{Index: 2, Rule: rules[2], MissingTarget: "OldRelay", SuggestedGroup: "Suggested"},
		{Index: 3, Rule: rules[3], MissingTarget: "OldMatch", SuggestedGroup: "Suggested"},
		{Index: 4, Rule: rules[4], MissingTarget: "🚀 旧分组", SuggestedGroup: "Suggested"},
	}

	repaired, count := RepairDanglingRules(rules, dangling, "")
	if count != 4 {
		t.Fatalf("expected repaired count 4, got %d", count)
	}
	wantDefault := []string{
		"DOMAIN-SUFFIX,ok.example,DIRECT",
		"IP-CIDR,203.0.113.0/24,Suggested,no-resolve",
		"AND,((DST-PORT,22),(IP-CIDR,10.0.0.0/8)),Suggested,src",
		"MATCH,Suggested",
		"DOMAIN-SUFFIX,emoji.example,Suggested",
	}
	for i := range wantDefault {
		if repaired[i] != wantDefault[i] {
			t.Errorf("repaired[%d] = %q, want %q", i, repaired[i], wantDefault[i])
		}
		if rules[i] != orig[i] {
			t.Errorf("original rules[%d] was mutated: %q", i, rules[i])
		}
	}

	// Override target replaces with specified target instead of SuggestedGroup.
	overridden, count := RepairDanglingRules(rules, dangling, rulesets.GroupProxy)
	if count != 4 {
		t.Fatalf("expected overridden count 4, got %d", count)
	}
	if overridden[1] != "IP-CIDR,203.0.113.0/24,"+rulesets.GroupProxy+",no-resolve" {
		t.Errorf("unexpected overridden rule[1]: %q", overridden[1])
	}
	if overridden[4] != "DOMAIN-SUFFIX,emoji.example,"+rulesets.GroupProxy {
		t.Errorf("unexpected overridden rule[4]: %q", overridden[4])
	}
}

func TestCompileWarnsOnDanglingGlobalRulesWithoutMutating(t *testing.T) {
	rawYAML := `proxies:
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
  - MATCH,Proxy
`
	danglingRule := "DOMAIN-SUFFIX,keep-me.example,GoneGroup"
	res, err := Compile([]byte(rawYAML), Options{
		GlobalPrependRules: []string{danglingRule},
	})
	if err != nil {
		t.Fatalf("Compile failed unexpectedly: %v", err)
	}
	foundWarn := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "GoneGroup") && strings.Contains(w, "Proxy") {
			foundWarn = true
			break
		}
	}
	if !foundWarn {
		t.Fatalf("expected warning mentioning GoneGroup and suggested Proxy, got %v", res.Warnings)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(res.YAML, &doc); err != nil {
		t.Fatalf("unmarshal YAML: %v", err)
	}
	rules := asStringSlice(doc["rules"])
	if len(rules) == 0 || rules[0] != danglingRule {
		t.Fatalf("Compile must preserve dangling global rule verbatim, got rules=%v", rules)
	}
}

func TestCompileWarnsOnDanglingL1bPrependRulesAndDedupes(t *testing.T) {
	rawYAML := `proxies:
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
  - MATCH,Proxy
`
	sharedRule := "DOMAIN-SUFFIX,shared.example,GoneShared"
	profileOnlyRule := "DOMAIN-SUFFIX,profile-only.example,GoneProfile"
	res, err := Compile([]byte(rawYAML), Options{
		GlobalPrependRules: []string{sharedRule},
		Patch: TypedPatch{
			PrependRules: []string{sharedRule, profileOnlyRule},
		},
	})
	if err != nil {
		t.Fatalf("Compile failed unexpectedly: %v", err)
	}

	sharedCount := 0
	profileOnlyWarn := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "GoneShared") {
			sharedCount++
		}
		if strings.Contains(w, "profile prepend rule #2") && strings.Contains(w, "GoneProfile") && strings.Contains(w, "Proxy") {
			profileOnlyWarn = true
		}
	}
	if sharedCount != 1 {
		t.Fatalf("expected deduplicated warning count=1 for shared dangling rule, got %d in %v", sharedCount, res.Warnings)
	}
	if !profileOnlyWarn {
		t.Fatalf("expected L1b warning for GoneProfile (#2, suggested Proxy), got %v", res.Warnings)
	}

	var doc map[string]any
	if err := yaml.Unmarshal(res.YAML, &doc); err != nil {
		t.Fatalf("unmarshal YAML: %v", err)
	}
	rules := asStringSlice(doc["rules"])
	if len(rules) < 3 || rules[0] != sharedRule || rules[1] != sharedRule || rules[2] != profileOnlyRule {
		t.Fatalf("Compile must preserve L1 and L1b rules verbatim, got %v", rules)
	}
}
