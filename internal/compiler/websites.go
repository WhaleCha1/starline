package compiler

import (
	"errors"
	"fmt"
	"maps"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ValidWebsiteGroup checks syntax only. Compilation checks the final policy
// group set after template generation, custom overlays and subscription refresh.
func ValidWebsiteGroup(group string) bool {
	return group != "" && group == strings.TrimSpace(group) && !isBuiltinRuleTarget(group) &&
		utf8.ValidString(group) && utf8.RuneCountInString(group) <= 128 &&
		!strings.ContainsRune(group, ',') && strings.IndexFunc(group, unicode.IsControl) == -1
}

// Audit the final rule order, including custom prepend-rules. Only the first
// definite match matters for each site. Stop before scanning the subscription's
// (possibly very large) rule list. Do not echo arbitrary rule text in errors.
func auditWebsites(rules []any, targets RuleTargets, hosts []string, sites map[string]string) ([]string, error) {
	for _, host := range hosts {
		if _, ok := targets.groups[sites[host]]; !ok {
			return nil, fmt.Errorf("website policy group missing for %s; choose another group", host)
		}
	}
	pending := maps.Clone(sites)
	var warnings []string
	for i, raw := range rules {
		if len(pending) == 0 {
			break
		}
		line := strings.TrimSpace(asString(raw))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.SplitN(line, ",", 4)
		kind := strings.ToUpper(strings.TrimSpace(fields[0]))
		var pattern string
		switch {
		case kind == "MATCH" && len(fields) >= 2:
			return nil, fmt.Errorf("earlier MATCH rule #%d conflicts with exact website routing", i+1)
		case len(fields) >= 3 && (kind == "DOMAIN" || kind == "DOMAIN-SUFFIX" || kind == "DOMAIN-KEYWORD"):
			pattern = strings.ToLower(strings.TrimSpace(fields[1]))
		default:
			if len(warnings) == 0 {
				warnings = append(warnings, fmt.Sprintf("earlier rule #%d may take precedence over website routing; verify new connections", i+1))
			}
			continue
		}
		if kind == "DOMAIN" {
			host := strings.TrimSuffix(pattern, ".")
			if want, ok := pending[host]; ok && want != strings.TrimSpace(fields[2]) {
				return nil, fmt.Errorf("earlier DOMAIN rule #%d conflicts with website routing", i+1)
			}
			delete(pending, host)
			continue
		}
		// Even if a broader rule uses the same group, it prevents the
		// exact DOMAIN match required to verify this website's policy.
		for host := range pending {
			switch kind {
			case "DOMAIN-SUFFIX":
				suffix := strings.Trim(pattern, ".")
				if host != suffix && !strings.HasSuffix(host, "."+suffix) {
					continue
				}
			case "DOMAIN-KEYWORD":
				if !strings.Contains(host, pattern) {
					continue
				}
			}
			return nil, fmt.Errorf("earlier %s rule #%d conflicts with exact website routing", kind, i+1)
		}
	}
	if len(pending) > 0 {
		return nil, errors.New("compiled configuration lost website rules")
	}
	return warnings, nil
}
