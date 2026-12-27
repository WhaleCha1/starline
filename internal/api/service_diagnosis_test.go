package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"starline/internal/mihomo"
	"starline/internal/store"
)

func TestServiceDiagnosis(t *testing.T) {
	s, ts, k, _, token := newP2ATestEnv(t)
	call := func(query string, want int) serviceDiagnosis {
		t.Helper()
		res, raw := doAuthJSON(t, ts, token, "GET", "/api/diagnostics/service"+query, nil)
		var d serviceDiagnosis
		if res.StatusCode != want || json.Unmarshal(raw, &d) != nil || strings.Contains(string(raw), "private-value") {
			t.Fatalf("%d %s", res.StatusCode, raw)
		}
		return d
	}
	call("?service=private-value", 400)
	k.client = nil
	if d := call("", 200); d.Service != "chatgpt" || d.LiveAvailable || d.History == nil || d.NextStep != "start_core" {
		t.Fatal(d)
	}
	c := mihomo.Connection{ID: "private-value", Start: time.Now().Add(time.Minute).Format(time.RFC3339Nano), Rule: "Domain", Payload: "claude.ai", Metadata: mihomo.Metadata{Host: "CLAUDE.AI.", Process: "private-value.exe"}, Chains: []string{"Exit", "Relay", "Work"}}
	old := c
	old.Start = time.Now().Add(-time.Hour).Format(time.RFC3339Nano)
	old.Chains = []string{"Other"}
	unrelated := c
	unrelated.Metadata.Host = "notclaude.ai"
	unrelated.Chains = []string{"private-value"}
	api := c
	api.Metadata.Host = "api.anthropic.com"
	api.Payload = "api.anthropic.com"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/connections" || r.Method != "GET" {
			t.Errorf("unexpected kernel request %s", r.URL.Path)
		}
		json.NewEncoder(w).Encode(mihomo.ConnectionsSnapshot{Connections: []mihomo.Connection{c, old, unrelated, api, c}})
	}))
	defer srv.Close()
	k.client = mihomo.NewClient(srv.URL, "")
	const query = "?service=claude"
	if d := call(query, 200); d.Status != "unassigned" || len(d.Routes) != 3 || d.NextStep != "observe" {
		t.Fatal(d)
	}
	rec := seedLocalProfile(t, s, s.store, "p", "Test", websiteFixture)
	if err := s.store.SetActiveProfile(t.Context(), rec.ID); err != nil {
		t.Fatal(err)
	}
	a := store.Assignment{Kind: "service", Target: "claude", Group: "Work", Hosts: []string{"claude.ai"}, ChangeID: "fixture"}
	if err := s.store.SaveAssignment(t.Context(), rec.ID, a); err != nil {
		t.Fatal(err)
	}
	d := call(query, 200)
	if d.Status != "verified" || !slices.Equal(d.MatchedHosts, a.Hosts) || len(d.Routes) != 2 || d.Routes[0].Count != 2 || !slices.Equal(d.Routes[0].Chain, []string{"Work", "Relay", "Exit"}) || k.reloadedCount != 0 {
		t.Fatal(d)
	}
	a.Group = "Other"
	if err := s.store.SaveAssignment(t.Context(), rec.ID, a); err != nil {
		t.Fatal(err)
	}
	if d := call(query, 200); d.Status != "mismatch" || d.NextStep != "review_rules" {
		t.Fatal(d)
	}
}

func TestServiceNextStep(t *testing.T) {
	d := serviceDiagnosis{LiveAvailable: true, Status: "partial", Routes: []serviceRoute{{Count: 1}}}
	if d.recommend() != "reconnect" {
		t.Fatal(d)
	}
	d.History = &store.ServiceHistory{Anomaly: 1}
	if d.recommend() != "inspect_drops" {
		t.Fatal(d)
	}
}
