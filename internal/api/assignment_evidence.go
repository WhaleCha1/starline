package api

import (
	"slices"
	"time"

	"starline/internal/mihomo"
	"starline/internal/store"
	"starline/internal/website"
)

type assignmentView struct {
	store.Assignment
	Host         string   `json:"host,omitempty"` // legacy website clients
	Status       string   `json:"status"`
	MatchedHosts []string `json:"matched_hosts"`
}

// Match only live connections started after the change. The outermost group
// must agree with the winning rule, not merely occur somewhere in the chain.
func assignmentEvidence(rules []store.Assignment, conns []mihomo.Connection, activated time.Time) ([]assignmentView, []string) {
	views := make([]assignmentView, len(rules))
	hosts, apps := map[string]*assignmentView{}, map[string]*assignmentView{}
	for i, a := range rules {
		v := &views[i]
		v.Assignment = a
		v.Status = "pending"
		v.MatchedHosts = []string{}
		if a.Kind == "website" {
			v.Host = a.Target
		}
		if a.Kind == "process" {
			apps[a.Target] = v
		}
		for _, h := range a.Hosts {
			hosts[h] = v
		}
	}
	seen := map[string]bool{}
	processes := []string{}
	for _, c := range conns {
		proc := website.NormalizeProcess(c.Metadata.Process)
		if proc != "" && !seen[proc] {
			processes = append(processes, proc)
			seen[proc] = true
		}
		if len(c.Chains) == 0 || c.Rule == "" {
			continue
		}
		host := normalizeRulePayloadKey(c.Metadata.Host)
		v := hosts[host]
		expected, payload := "DOMAIN", host
		// An explicit host always takes precedence over an executable assignment.
		if v == nil {
			v = apps[proc]
			expected, payload = "PROCESSNAME", proc
		}
		if v == nil {
			continue
		}
		started, err := time.Parse(time.RFC3339Nano, c.Start)
		if err != nil || !started.After(v.ChangedAt) || !started.After(activated) {
			continue
		}
		kind := normalizeRuleTypeKey(c.Rule)
		if kind == expected && c.Payload == "" {
			continue
		}
		if kind != expected || normalizeRulePayloadKey(c.Payload) != payload || c.Chains[len(c.Chains)-1] != v.Group {
			v.Status = "mismatch"
			continue
		}
		if expected == "DOMAIN" && !slices.Contains(v.MatchedHosts, host) {
			v.MatchedHosts = append(v.MatchedHosts, host)
		}
		if v.Status != "mismatch" {
			v.Status = "verified"
			if len(v.MatchedHosts) < len(v.Hosts) {
				v.Status = "partial"
			}
		}
	}
	for i := range views {
		slices.Sort(views[i].MatchedHosts)
	}
	slices.Sort(processes)
	return views, processes
}
