package api

import (
	"context"
	"net/http"
	"slices"
	"time"

	"starline/internal/assignment"
	"starline/internal/mihomo"
	"starline/internal/store"
)

type serviceRoute struct {
	Host  string   `json:"host"`
	Chain []string `json:"chain"`
	Count int      `json:"count"`
}

type serviceDiagnosis struct {
	Services      []assignment.Service  `json:"services"`
	Service       string                `json:"service"`
	Hosts         []string              `json:"hosts"`
	Group         string                `json:"group"`
	LiveAvailable bool                  `json:"live_available"`
	Status        string                `json:"status"`
	MatchedHosts  []string              `json:"matched_hosts"`
	Routes        []serviceRoute        `json:"routes"`
	History       *store.ServiceHistory `json:"history"`
	Comparison    *serviceComparison    `json:"comparison,omitempty"`
	NextStep      string                `json:"next_step"`
}

// Read the reviewed scope without compiling or decrypting subscription content.
// Release the apply lock before waiting for the kernel or scanning history.
func (s *Server) serviceScope(ctx context.Context, id string) (store.Assignment, time.Time, error) {
	s.apply.Lock()
	defer s.apply.Unlock()
	var empty store.Assignment
	profiles, err := s.store.ListProfileSummaries(ctx)
	if err != nil || len(profiles) == 0 || !profiles[0].Active {
		return empty, time.Time{}, err
	}
	p := profiles[0]
	rules, err := s.store.Assignments(ctx, p.ID)
	for _, a := range rules {
		if a.Kind == "service" && a.Target == id {
			return a, p.UpdatedAt, nil
		}
	}
	return empty, p.UpdatedAt, err
}

func (s *Server) handleServiceDiagnosis(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("service")
	if id == "" {
		id = assignment.Catalog[0].ID
	}
	hosts := assignment.ServiceHosts(id)
	if len(hosts) == 0 {
		writeError(w, 400, "unknown service")
		return
	}
	if s.store == nil {
		writeError(w, 503, "store not configured")
		return
	}
	ctx := r.Context()
	rule, activated, err := s.serviceScope(ctx, id)
	if err != nil {
		writeError(w, 500, "cannot load service scope")
		return
	}
	if rule.Group != "" {
		hosts = rule.Hosts
	}
	d := serviceDiagnosis{Services: assignment.Catalog, Service: id, Hosts: hosts, Group: rule.Group, Status: "unassigned", MatchedHosts: []string{}, Routes: []serviceRoute{}}
	var connections []mihomo.Connection
	if client := s.mihomoClient(); client != nil {
		probe, cancel := context.WithTimeout(ctx, 2*time.Second)
		snap, err := client.Connections(probe)
		cancel()
		if err == nil {
			d.LiveAvailable = true
			connections = snap.Connections
		}
	}
	d.observe(connections, rule, activated)
	now, cfg := time.Now(), s.effectiveDetection(ctx).Effective
	history, err := s.store.ServiceHistory(ctx, hosts, now.Add(-24*time.Hour), cfg)
	if err == nil {
		d.History = &history
	}
	d.Comparison = s.compareService(ctx, rule, now, cfg)
	d.NextStep = d.recommend()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, d)
}

// Show existing routes even when the connection predates the current rule.
// Only assignmentEvidence may promote a route to a verified match.
func (d *serviceDiagnosis) observe(conns []mihomo.Connection, rule store.Assignment, activated time.Time) {
	var relevant []mihomo.Connection
	for _, c := range conns {
		host := normalizeRulePayloadKey(c.Metadata.Host)
		if len(c.Chains) == 0 || !slices.Contains(d.Hosts, host) {
			continue
		}
		c.Metadata.Host = host
		relevant = append(relevant, c)
	}
	slices.SortFunc(relevant, func(a, b mihomo.Connection) int {
		if a.Metadata.Host != b.Metadata.Host {
			return slices.Index(d.Hosts, a.Metadata.Host) - slices.Index(d.Hosts, b.Metadata.Host)
		}
		return slices.Compare(a.Chains, b.Chains)
	})
	for i, c := range relevant {
		if i > 0 && relevant[i-1].Metadata.Host == c.Metadata.Host && slices.Equal(relevant[i-1].Chains, c.Chains) {
			d.Routes[len(d.Routes)-1].Count++
			continue
		}
		chain := slices.Clone(c.Chains)
		slices.Reverse(chain)
		d.Routes = append(d.Routes, serviceRoute{c.Metadata.Host, chain, 1})
	}
	if rule.Group != "" {
		views, _ := assignmentEvidence([]store.Assignment{rule}, relevant, activated)
		d.Status, d.MatchedHosts = views[0].Status, views[0].MatchedHosts
	}
}

func (d serviceDiagnosis) recommend() string {
	switch {
	case !d.LiveAvailable:
		return "start_core"
	case d.Status == "mismatch":
		return "review_rules"
	case d.History != nil && d.History.Anomaly > 0:
		return "inspect_drops"
	case d.Status == "pending" || d.Status == "partial" || len(d.Routes) == 0:
		return "reconnect"
	default:
		return "observe"
	}
}
