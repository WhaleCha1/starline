package compiler

import (
	"slices"
	"strings"
	"testing"

	"starline/internal/rulesets"
)

const websiteBase = `proxies:
  - {name: SameName, type: ss, server: 198.51.100.1, port: 443}
proxy-groups:
  - {name: Work, type: select, proxies: [SameName]}
  - {name: Other, type: select, proxies: [DIRECT]}
rules:
  - DOMAIN-SUFFIX,example.org,DIRECT
  - MATCH,DIRECT
`

func TestWebsiteRuleOrderAndTargets(t *testing.T) {
	caller := []string{"DOMAIN,profile.example.net,DIRECT", "untouched", "untouched"}
	var preview Preview
	opts := Options{
		GlobalPrependRules: []string{"DOMAIN-SUFFIX,notexample.org,DIRECT"},
		Patch:              TypedPatch{PrependRules: caller[:1]},
		Websites:           map[string]string{"z.example.org": "Other", "a.example.org": "Work"},
		CustomYAML:         []byte("prepend-rules: ['DOMAIN,custom.example.net,DIRECT']"),
		Preview:            &preview,
	}
	got, err := Compile([]byte(websiteBase), opts)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"DOMAIN,custom.example.net,DIRECT", "DOMAIN-SUFFIX,notexample.org,DIRECT",
		caller[0], "DOMAIN,a.example.org,Work", "DOMAIN,z.example.org,Other",
		"DOMAIN-SUFFIX,example.org,DIRECT", "MATCH,DIRECT",
	}
	if !slices.Equal(asStringSlice(preview.Rules), want) || !slices.Equal(got.RuleTargets.GroupNames, []string{"Work", "Other"}) {
		t.Fatalf("rules=%v, groups=%v", preview.Rules, got.RuleTargets.GroupNames)
	}
	if caller[1] != "untouched" || caller[2] != "untouched" {
		t.Fatal("changed the caller's prepend rules")
	}
}

func TestWebsiteConflictsAndInputSafety(t *testing.T) {
	const host = "api.example.org"
	for _, tc := range []struct{ name, site, group, global, prepend, custom, message string }{
		{"sibling group lost on refresh", host, "Removed", "", "", "", "missing"},
		{"leaf is not a group", host, "SameName", "", "", "", "missing"},
		{"builtin", host, "DIRECT", "", "", "", "invalid"},
		{"rule injection", host, "Work,private", "", "", "", "invalid"},
		{"url", "https://api.example.org?key=private", "Work", "", "", "", "invalid"},
		{"address", "127.0.0.1", "Work", "", "", "", "invalid"},
		{"domain", host, "Work", "DOMAIN,API.EXAMPLE.ORG,Other", "", "", "conflicts"},
		{"suffix", host, "Work", "", "DOMAIN-SUFFIX,EXAMPLE.org,DIRECT", "", "conflicts"},
		{"same target suffix", host, "Work", "DOMAIN-SUFFIX,example.org,Work", "", "", "conflicts"},
		{"same target keyword", host, "Work", "", "DOMAIN-KEYWORD,api,Work", "", "conflicts"},
		{"same target match", host, "Work", "MATCH,Work", "", "", "conflicts"},
		{"keyword", host, "Work", "", "", "prepend-rules: ['DOMAIN-KEYWORD,Api.,Other']", "conflicts"},
		{"catchall", host, "Work", "", "MATCH,private", "", "conflicts"},
		{"replace stack", host, "Work", "", "", "rules: ['MATCH,DIRECT']", "replaces"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Compile([]byte(websiteBase), Options{
				Websites:           map[string]string{tc.site: tc.group},
				GlobalPrependRules: []string{tc.global},
				Patch:              TypedPatch{PrependRules: []string{tc.prepend}},
				CustomYAML:         []byte(tc.custom),
			})
			if err == nil || !strings.Contains(err.Error(), tc.message) || strings.Contains(err.Error(), "private") {
				t.Fatalf("error = %v, want sanitized %q", err, tc.message)
			}
		})
	}
}

func TestWebsiteUncertainPrecedenceAndFirstMatch(t *testing.T) {
	res, err := Compile([]byte(websiteBase), Options{
		GlobalPrependRules: []string{"PROCESS-NAME,private.exe,DIRECT", "DOMAIN,api.example.org,Work", "MATCH,Other"},
		Websites:           map[string]string{"api.example.org": "Work"},
	})
	if err != nil {
		t.Fatal(err)
	}
	warnings := strings.Join(res.Warnings, " ")
	if !strings.Contains(warnings, "may take precedence") || strings.Contains(warnings, "private.exe") {
		t.Fatalf("warnings = %v", warnings)
	}
}

func TestWebsiteUsesFinalTemplateGroups(t *testing.T) {
	var preview Preview
	opts := Options{
		Patch:    TypedPatch{RuleTemplate: RuleTemplateStarlineStandard},
		Websites: map[string]string{"api.example.org": rulesets.GroupAI},
		Preview:  &preview,
	}
	res, err := Compile([]byte(websiteBase), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Rules) == 0 || preview.Rules[0] != "DOMAIN,api.example.org,"+rulesets.GroupAI || !slices.Contains(res.RuleTargets.GroupNames, rulesets.GroupAI) {
		t.Fatal("expected the website before all template rules and the generated group in final targets")
	}
	opts.Websites["api.example.org"] = "Work"
	if _, err := Compile([]byte(websiteBase), opts); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("expected old group to be rejected after template switch, got %v", err)
	}
}
