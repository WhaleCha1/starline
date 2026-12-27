package compiler

import (
	"errors"
	"fmt"
	"maps"
	"strings"
)

// Check the final overlay rather than the original subscription. A process
// rule can only be guaranteed to win against other exact process-name rules;
// higher-priority host rules may deliberately route a subset of its traffic.
func auditProcesses(doc map[string]any, targets RuleTargets, names []string, processes, websites map[string]string) ([]string, error) {
	if mode, ok := findKeyCI(doc, "find-process-mode"); ok {
		switch strings.ToLower(strings.TrimSpace(fmt.Sprint(mode))) {
		case "off", "never", "false":
			return nil, errors.New("process routing unavailable: find-process-mode disables process lookup")
		}
	}
	for _, name := range names {
		if _, ok := targets.groups[processes[name]]; !ok {
			return nil, errors.New("process policy group missing; choose another group")
		}
	}
	rules, _ := doc["rules"].([]any)
	pending := maps.Clone(processes)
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
		kind := strings.TrimSpace(fields[0])
		// Exact assignments are deliberate exceptions already shown in the
		// preview. Still warn for user-supplied rules outside that scope.
		if len(fields) == 3 && kind == "DOMAIN" {
			if group, ok := websites[fields[1]]; ok && group == fields[2] {
				continue
			}
		}
		switch {
		case strings.EqualFold(kind, "MATCH") && len(fields) >= 2:
			return nil, fmt.Errorf("earlier MATCH rule #%d conflicts with process routing", i+1)
		case strings.EqualFold(kind, "PROCESS-NAME") && len(fields) >= 3:
			name := strings.ToLower(strings.TrimSpace(fields[1]))
			if want, ok := pending[name]; ok && want != strings.TrimSpace(fields[2]) {
				return nil, fmt.Errorf("earlier PROCESS-NAME rule #%d conflicts with process routing", i+1)
			}
			delete(pending, name)
		default:
			if len(warnings) == 0 {
				warnings = append(warnings, fmt.Sprintf("earlier rule #%d may take precedence over process routing; verify new connections", i+1))
			}
		}
	}
	if len(pending) > 0 {
		return nil, errors.New("compiled configuration lost process rules")
	}
	return warnings, nil
}
