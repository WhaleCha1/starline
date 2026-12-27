package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"starline/internal/assignment"
	"starline/internal/mihomo"
	"starline/internal/store"
)

const websiteFixture = `proxy-groups:
  - {name: Work, type: select, proxies: [DIRECT]}
  - {name: Other, type: select, proxies: [DIRECT]}
rules: ["MATCH,DIRECT"]
`

func TestWebsiteLifecycle(t *testing.T) {
	s, ts, k, _, token := newP2ATestEnv(t)
	ctx := t.Context()
	call := func(action string, req any, want int) map[string]any {
		t.Helper()
		method := "POST"
		if action == "" {
			method = "GET"
		}
		resp, raw := doAuthJSON(t, ts, token, method, "/api/websites"+action, req)
		var result map[string]any
		if resp.StatusCode != want || json.Unmarshal(raw, &result) != nil || strings.Contains(string(raw), "private-value") {
			t.Fatalf("%s: %d %s", action, resp.StatusCode, raw)
		}
		return result
	}
	if call("", nil, 200)["profile_id"] != "" {
		t.Fatal("expected no active profile")
	}
	rec := seedLocalProfile(t, s, s.store, "site-a", "One", websiteFixture)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.store.SetActiveProfile(ctx, rec.ID))
	const patch = `{"prepend_rules":["DOMAIN,other.example,DIRECT"]}`
	must(s.store.UpsertProfileOverride(ctx, store.ProfileOverrideRecord{ProfileID: rec.ID, PatchJSON: patch}))
	if len(call("", nil, 200)["groups"].([]any)) != 2 {
		t.Fatal("missing groups")
	}
	req := assignmentChange{Host: "lab.example", Group: "Work"}
	call("/preview", assignmentChange{Host: "https://lab.example/?p=private-value", Group: "Work"}, 400)
	call("/apply", req, 400)
	preview := func(r assignmentChange) assignmentChange {
		t.Helper()
		r.Revision = call("/preview", r, 200)["revision"].(string)
		return r
	}
	stale := preview(req)
	if k.reloadedCount != 0 {
		t.Fatal("preview changed kernel")
	}
	if rows, err := s.store.WebsiteRules(ctx, rec.ID); err != nil || len(rows) != 0 {
		t.Fatal("preview wrote rules")
	}
	changed := stale
	changed.Group = "Other"
	call("/apply", changed, 409)
	_, err := s.store.SetGlobalRules(ctx, []string{"DOMAIN-SUFFIX,example,DIRECT"})
	must(err)
	call("/apply", stale, 409)
	call("/preview", req, 422)
	_, err = s.store.SetGlobalRules(ctx, nil)
	must(err)
	stale = preview(req)
	must(s.store.UpsertProfileOverride(ctx, store.ProfileOverrideRecord{ProfileID: rec.ID, PatchJSON: patch, Preset: "long_conn"}))
	call("/apply", stale, 409)
	stale = preview(req)
	k.reloadErr = errors.New("fixture reload failed")
	call("/apply", stale, 422)
	if rows, err := s.store.WebsiteRules(ctx, rec.ID); err != nil || len(rows) != 0 {
		t.Fatal("failed reload committed")
	}
	k.reloadErr = nil
	first := call("/apply", stale, 200)
	if first["reloaded"] != false {
		t.Fatal("stopped kernel must not report live reload")
	}
	call("/apply", stale, 409)
	_, layers, _ := s.loadRuleLayerSets(ctx)
	if classifyRuleSourceLayer("Domain", req.Host, "Work", nil, layers, "") != "profile_override" {
		t.Fatal("wrong rule origin")
	}
	req.Group = "Other"
	second := call("/apply", preview(req), 200)
	call("/preview", assignmentChange{Host: req.Host, UndoChangeID: first["change_id"].(string)}, 409)
	call("/apply", preview(assignmentChange{Host: "sibling.example", Group: "Other"}), 200)
	undo := assignmentChange{Host: req.Host, UndoChangeID: second["change_id"].(string)}
	call("/apply", preview(undo), 200)
	rows, err := s.store.WebsiteRules(ctx, rec.ID)
	must(err)
	if rows[req.Host].Group != "Work" || rows[req.Host].ChangeID != "" || rows["sibling.example"].Group != "Other" {
		t.Fatalf("bad undo: %+v", rows)
	}
	ov, err := s.store.GetProfileOverride(ctx, rec.ID)
	must(err)
	if ov.PatchJSON != patch || ov.Preset != "long_conn" {
		t.Fatal("overwrote other overrides")
	}
	compiled, err := s.compileProfile(ctx, rec, ov)
	must(err)
	if !strings.Contains(string(compiled.YAML), "DOMAIN,lab.example,Work") {
		t.Fatal("lost website rule on recompile")
	}
	check := preview(assignmentChange{Host: req.Host, Remove: true})
	b := seedLocalProfile(t, s, s.store, "site-b", "Two", websiteFixture)
	must(s.store.SetActiveProfile(ctx, b.ID))
	call("/apply", check, 409)
	if len(call("", nil, 200)["rules"].([]any)) != 0 {
		t.Fatal("profile leakage")
	}
	must(s.store.SetActiveProfile(ctx, rec.ID))
	call("/apply", preview(assignmentChange{Host: req.Host, Remove: true}), 200)
	if len(call("", nil, 200)["rules"].([]any)) != 1 {
		t.Fatal("removal affected sibling")
	}
}

func TestWebsiteLiveEvidence(t *testing.T) {
	s, ts, k, _, token := newP2ATestEnv(t)
	rec := seedLocalProfile(t, s, s.store, "a", "One", websiteFixture)
	if err := s.store.SetActiveProfile(t.Context(), rec.ID); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	rule := store.WebsiteRule{Host: "lab.example", Group: "Work", ChangedAt: now}
	if err := s.store.SaveWebsiteRule(t.Context(), rec.ID, rule); err != nil {
		t.Fatal(err)
	}
	c := mihomo.Connection{Metadata: mihomo.Metadata{Host: "LAB.EXAMPLE."}, Rule: "Domain", Payload: rule.Host, Chains: []string{"DIRECT", "Work"}, Start: now.Add(time.Second).Format(time.RFC3339Nano)}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(mihomo.ConnectionsSnapshot{Connections: []mihomo.Connection{c}})
	}))
	defer mock.Close()
	k.client = mihomo.NewClient(mock.URL, "")
	_, raw := doAuthJSON(t, ts, token, "GET", "/api/websites", nil)
	if !strings.Contains(string(raw), `"status":"verified"`) {
		t.Fatal(string(raw))
	}
	for _, test := range []struct {
		alter func(*mihomo.Connection)
		want  string
	}{
		{func(x *mihomo.Connection) { x.Metadata.Host = "sub.lab.example" }, "pending"},
		{func(x *mihomo.Connection) { x.Start = now.Format(time.RFC3339Nano) }, "pending"},
		{func(x *mihomo.Connection) { x.Payload = "" }, "pending"},
		{func(x *mihomo.Connection) { x.Rule = "DomainSuffix" }, "mismatch"},
		{func(x *mihomo.Connection) { x.Chains = []string{"Work", "Other"} }, "mismatch"},
	} {
		x := c
		test.alter(&x)
		views, _ := assignmentEvidence([]store.Assignment{assignment.Website(rule)}, []mihomo.Connection{x}, time.Time{})
		if got := views[0].Status; got != test.want {
			t.Fatalf("got %q want %q", got, test.want)
		}
	}
}

func TestWebsiteRejectRawURLInGlobalDomainRule(t *testing.T) {
	if _, err := validateUserRuleLines([]string{"DOMAIN-SUFFIX,https://lab.example/chat?key=private-value,DIRECT"}); err == nil || strings.Contains(err.Error(), "private-value") {
		t.Fatal("unsafe URL handling")
	}
}
