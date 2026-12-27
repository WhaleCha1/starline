package compiler

import (
	"strings"

	"starline/internal/rulesets"
)

// DanglingRule describes a rule whose target proxy or proxy-group does not exist
// in the compiled configuration.
type DanglingRule struct {
	Index          int    `json:"index"`
	Rule           string `json:"rule"`
	MissingTarget  string `json:"missing_target"`
	SuggestedGroup string `json:"suggested_group"`
}

var builtinRuleTargets = []string{
	"DIRECT",
	"REJECT",
	"REJECT-DROP",
	"PASS",
	"COMPATIBLE",
	"GLOBAL",
}

func isBuiltinRuleTarget(target string) bool {
	switch strings.ToUpper(strings.TrimSpace(target)) {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE", "GLOBAL":
		return true
	default:
		return false
	}
}

func collectValidRuleTargets(doc map[string]any) (valid map[string]struct{}, groupSet map[string]struct{}, groupNames []string) {
	valid = make(map[string]struct{}, len(builtinRuleTargets)+16)
	groupSet = make(map[string]struct{}, 16)
	for _, b := range builtinRuleTargets {
		valid[b] = struct{}{}
	}
	if doc == nil {
		return valid, groupSet, groupNames
	}
	if proxies, ok := doc["proxies"].([]any); ok {
		for _, item := range proxies {
			if m, ok := asStringMap(item); ok {
				if name := strings.TrimSpace(asString(m["name"])); name != "" {
					valid[name] = struct{}{}
				}
			}
		}
	}
	if groups, ok := doc["proxy-groups"].([]any); ok {
		for _, item := range groups {
			if m, ok := asStringMap(item); ok {
				if name := strings.TrimSpace(asString(m["name"])); name != "" {
					valid[name] = struct{}{}
					groupSet[name] = struct{}{}
					groupNames = append(groupNames, name)
				}
			}
		}
	}
	return valid, groupSet, groupNames
}

func isValidTargetInSet(valid map[string]struct{}, target string) bool {
	t := strings.TrimSpace(target)
	if t == "" {
		return false
	}
	if _, ok := valid[t]; ok {
		return true
	}
	return isBuiltinRuleTarget(t)
}

// IsValidRuleTarget reports whether target is a valid builtin, proxy, or
// proxy-group name in doc.
func IsValidRuleTarget(doc map[string]any, target string) bool {
	valid, _, _ := collectValidRuleTargets(doc)
	return isValidTargetInSet(valid, target)
}

func pickSuggestedGroup(doc map[string]any, valid map[string]struct{}, groupSet map[string]struct{}, groupNames []string) string {
	if _, ok := groupSet[rulesets.GroupFallback]; ok {
		return rulesets.GroupFallback
	}
	if _, ok := groupSet[rulesets.GroupProxy]; ok {
		return rulesets.GroupProxy
	}
	if doc != nil {
		docRules := asStringSlice(doc["rules"])
		for i := len(docRules) - 1; i >= 0; i-- {
			line := strings.TrimSpace(docRules[i])
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			spans := splitRuleTokenSpans(line)
			if len(spans) >= 2 && strings.ToUpper(spans[0].trimmed) == "MATCH" {
				t := spans[1].trimmed
				if isValidTargetInSet(valid, t) {
					return t
				}
			}
		}
	}
	if len(groupNames) > 0 {
		return groupNames[0]
	}
	return "DIRECT"
}

type ruleTokenSpan struct {
	trimmed string
	start   int // byte offset of trimmed start in line
	end     int // byte offset of trimmed end in line
}

func splitRuleTokenSpans(line string) []ruleTokenSpan {
	spans := make([]ruleTokenSpan, 0, 4)
	start := 0
	for i := 0; i <= len(line); i++ {
		if i == len(line) || line[i] == ',' {
			raw := line[start:i]
			lTrim := len(raw) - len(strings.TrimLeft(raw, " \t"))
			rTrim := len(strings.TrimRight(raw, " \t"))
			if rTrim < lTrim {
				rTrim = lTrim
			}
			spans = append(spans, ruleTokenSpan{
				trimmed: raw[lTrim:rTrim],
				start:   start + lTrim,
				end:     start + rTrim,
			})
			start = i + 1
		}
	}
	return spans
}

func findRuleTargetSpan(line string) (target string, start int, end int, ok bool) {
	trimmedLine := strings.TrimSpace(line)
	if trimmedLine == "" || strings.HasPrefix(trimmedLine, "#") {
		return "", 0, 0, false
	}
	spans := splitRuleTokenSpans(line)
	if len(spans) < 2 {
		return "", 0, 0, false
	}
	ruleType := strings.ToUpper(spans[0].trimmed)
	if ruleType == "" || ruleType == "SUB-RULE" {
		// SUB-RULE targets a sub-rule table rather than a proxy/group.
		return "", 0, 0, false
	}
	if ruleType == "MATCH" {
		if spans[1].trimmed == "" {
			return "", 0, 0, false
		}
		return spans[1].trimmed, spans[1].start, spans[1].end, true
	}
	if ruleType == "AND" || ruleType == "OR" || ruleType == "NOT" {
		idx := len(spans) - 1
		for idx >= 2 {
			t := spans[idx].trimmed
			tl := strings.ToLower(t)
			if t == "" || tl == "no-resolve" || tl == "src" {
				idx--
				continue
			}
			break
		}
		if idx < 2 || spans[idx].trimmed == "" {
			return "", 0, 0, false
		}
		condStart := spans[1].start
		condEnd := spans[idx-1].end
		if condEnd < condStart {
			return "", 0, 0, false
		}
		depth := 0
		for _, ch := range line[condStart:condEnd] {
			switch ch {
			case '(':
				depth++
			case ')':
				depth--
				if depth < 0 {
					return "", 0, 0, false
				}
			}
		}
		if depth != 0 || strings.ContainsAny(spans[idx].trimmed, "()") {
			return "", 0, 0, false
		}
		return spans[idx].trimmed, spans[idx].start, spans[idx].end, true
	}
	// Standard rule: TYPE,PAYLOAD,TARGET[,flags]
	if len(spans) < 3 || spans[1].trimmed == "" || spans[2].trimmed == "" {
		return "", 0, 0, false
	}
	return spans[2].trimmed, spans[2].start, spans[2].end, true
}

// RuleTargets is a request-local index of names, not the full subscription.
type RuleTargets struct {
	GroupNames []string
	groups     map[string]struct{}
	valid      map[string]struct{}
	suggested  string
}

func indexRuleTargets(doc map[string]any) RuleTargets {
	valid, groups, names := collectValidRuleTargets(doc)
	return RuleTargets{GroupNames: names, groups: groups, valid: valid, suggested: pickSuggestedGroup(doc, valid, groups, names)}
}

func (t RuleTargets) IsValid(target string) bool {
	return isValidTargetInSet(t.valid, target)
}

// AuditDanglingRules checks rules without modifying the compiled document.
func AuditDanglingRules(doc map[string]any, rules []string) []DanglingRule {
	if len(rules) == 0 {
		return nil
	}
	return indexRuleTargets(doc).Audit(rules)
}

// Audit uses the supplied rule order, including any deduplication during save.
func (t RuleTargets) Audit(rules []string) []DanglingRule {
	var out []DanglingRule
	for i, raw := range rules {
		target, _, _, ok := findRuleTargetSpan(raw)
		if !ok {
			continue
		}
		if t.IsValid(target) {
			continue
		}
		out = append(out, DanglingRule{
			Index:          i,
			Rule:           raw,
			MissingTarget:  target,
			SuggestedGroup: t.suggested,
		})
	}
	return out
}

// RepairDanglingRules returns a copy of rules with only the target tokens of
// dangling rules rewritten to overrideTarget (or each item's SuggestedGroup
// when overrideTarget is empty), preserving rule type, payload, and trailing flags.
func RepairDanglingRules(rules []string, dangling []DanglingRule, overrideTarget string) ([]string, int) {
	out := make([]string, len(rules))
	copy(out, rules)
	if len(out) == 0 || len(dangling) == 0 {
		return out, 0
	}

	override := strings.TrimSpace(overrideTarget)
	seen := make(map[int]struct{}, len(dangling))
	repaired := 0
	for _, d := range dangling {
		if d.Index < 0 || d.Index >= len(out) {
			continue
		}
		if _, dup := seen[d.Index]; dup {
			continue
		}
		replacement := override
		if replacement == "" {
			replacement = strings.TrimSpace(d.SuggestedGroup)
		}
		if replacement == "" {
			continue
		}
		line := out[d.Index]
		curTarget, start, end, ok := findRuleTargetSpan(line)
		if !ok {
			continue
		}
		if d.MissingTarget != "" && curTarget != d.MissingTarget {
			continue
		}
		if curTarget == replacement {
			continue
		}
		out[d.Index] = line[:start] + replacement + line[end:]
		seen[d.Index] = struct{}{}
		repaired++
	}
	return out, repaired
}
