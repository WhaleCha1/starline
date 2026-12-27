// Package assignment resolves profile-local routing targets for both interactive
// changes and background refreshes. Only a new preview may expand a service.
package assignment

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"starline/internal/store"
)

type Service struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Hosts []string `json:"hosts"`
}

// These are narrow web and API entry points, not provider-wide suffix lists.
// Exclude shared login, CDN, analytics and third-party hosts.
var Catalog = []Service{
	{"chatgpt", "ChatGPT", []string{"chatgpt.com", "api.openai.com"}},
	{"claude", "Claude", []string{"claude.ai", "api.anthropic.com"}},
	{"gemini", "Gemini", []string{"gemini.google.com", "aistudio.google.com", "generativelanguage.googleapis.com"}},
}

func ServiceHosts(id string) []string {
	for _, svc := range Catalog {
		if svc.ID == id {
			return slices.Clone(svc.Hosts)
		}
	}
	return nil
}

func Website(r store.WebsiteRule) store.Assignment {
	a := store.Assignment{Kind: "website", Target: r.Host, Hosts: []string{r.Host}, Group: r.Group, PreviousGroup: r.PreviousGroup, PreviousHosts: []string{}, ChangedAt: r.ChangedAt, ChangeID: r.ChangeID}
	if r.PreviousGroup != "" {
		a.PreviousHosts = []string{r.Host}
	}
	return a
}

// Load normalizes the two durable representations into one stable revision order.
func Load(ctx context.Context, st *store.Store, id string) ([]store.Assignment, error) {
	sites, err := st.WebsiteRules(ctx, id)
	if err != nil {
		return nil, err
	}
	routes, err := st.Assignments(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, site := range sites {
		routes = append(routes, Website(site))
	}
	slices.SortFunc(routes, func(a, b store.Assignment) int {
		if a.Kind != b.Kind {
			return strings.Compare(a.Kind, b.Kind)
		}
		return strings.Compare(a.Target, b.Target)
	})
	return routes, nil
}

func Save(ctx context.Context, st *store.Store, id string, a store.Assignment) error {
	if a.Kind != "website" {
		return st.SaveAssignment(ctx, id, a)
	}
	return st.SaveWebsiteRule(ctx, id, store.WebsiteRule{Host: a.Target, Group: a.Group, ChangeID: a.ChangeID, PreviousGroup: a.PreviousGroup, ChangedAt: a.ChangedAt})
}

// An exact hostname has a single owner even when groups happen to agree.
// Otherwise undoing or editing one owner would silently affect another.
func Targets(routes []store.Assignment) (hosts, processes map[string]string, err error) {
	hosts = make(map[string]string)
	processes = make(map[string]string)
	for _, a := range routes {
		if a.Kind == "process" {
			processes[a.Target] = a.Group
			continue
		}
		if len(a.Hosts) == 0 {
			return nil, nil, errors.New("empty service or website scope")
		}
		for _, h := range a.Hosts {
			if _, ok := hosts[h]; ok {
				return nil, nil, fmt.Errorf("overlapping website and service rules for %s; remove the existing assignment first", h)
			}
			hosts[h] = a.Group
		}
	}
	return hosts, processes, nil
}

func LoadTargets(ctx context.Context, st *store.Store, id string) (map[string]string, map[string]string, error) {
	rules, err := Load(ctx, st, id)
	if err != nil {
		return nil, nil, err
	}
	return Targets(rules)
}
