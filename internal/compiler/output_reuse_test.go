package compiler

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"starline/internal/yamlguard"
)

func TestCompileInspectionMatchesValidatedOutput(t *testing.T) {
	base := []byte(`proxies:
  - {name: direct-node, type: ss, server: server.example, port: 443}
proxy-groups:
  - {name: first, type: select, proxies: [direct-node]}
rules: ["MATCH,first"]
dns: {enable: true}
sniffer: {enable: true}
`)
	for _, template := range []string{RuleTemplatePreserve, RuleTemplateStarlineStandard} {
		t.Run(template, func(t *testing.T) {
			var preview Preview
			result, err := Compile(base, Options{
				Preview: &preview, InspectRules: true,
				Patch:      TypedPatch{RuleTemplate: template},
				CustomYAML: []byte("proxy-groups: [{name: extra, type: select, proxies: [DIRECT]}]\n"),
			})
			if err != nil || preview.Err != nil {
				t.Fatalf("compile=%v preview=%v", err, preview.Err)
			}
			var doc map[string]any
			if err := yamlguard.UnmarshalSafe(result.YAML, &doc, yamlguard.Options{}); err != nil {
				t.Fatal(err)
			}
			if preview.ProxyGroupCount != len(doc["proxy-groups"].([]any)) || !reflect.DeepEqual(preview.Rules, doc["rules"]) ||
				preview.DNS.Enable != doc["dns"].(map[string]any)["enable"] || preview.Sniffer.Enable != doc["sniffer"].(map[string]any)["enable"] {
				t.Fatal("preview differs from serialized output")
			}
			// Rule saving can remove duplicates, so audit the saved order rather
			// than returning indexes from an earlier draft.
			rules := []string{"DOMAIN,a.example,extra", "DOMAIN,b.example,missing", "MATCH,first"}
			if got, want := result.RuleTargets.Audit(rules), AuditDanglingRules(doc, rules); !reflect.DeepEqual(got, want) {
				t.Fatalf("indexed audit=%+v, serialized audit=%+v", got, want)
			}
			for _, target := range []string{"extra", "direct-node", "first", "missing", "direct"} {
				if result.RuleTargets.IsValid(target) != IsValidRuleTarget(doc, target) {
					t.Fatalf("target validation mismatch for %q", target)
				}
			}
		})
	}
}

func TestPreviewStillChecksFinalOutput(t *testing.T) {
	data := []byte("ignored: " + strings.Repeat("[", 65) + "x" + strings.Repeat("]", 65))
	if _, err := parsePolicyMetaBytes(data, &Preview{}); !errors.Is(err, yamlguard.ErrRejected) {
		t.Fatalf("unbounded final document accepted: %v", err)
	}
	var preview Preview
	if _, err := parsePolicyMetaBytes([]byte("sniffer: {enable: [invalid]}"), &preview); err != nil || preview.Err == nil {
		t.Fatalf("preview-only decode error must remain separate: meta=%v preview=%v", err, preview.Err)
	}
}
