package api

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"starline/internal/assignment"
	"starline/internal/mihomo"
	"starline/internal/store"
)

func TestAssignmentScopeRevisionAndUndo(t *testing.T) {
	s, ts, k, _, token := newP2ATestEnv(t)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	rec := seedLocalProfile(t, s, s.store, "p", "Test", websiteFixture)
	must(s.store.SetActiveProfile(ctx, rec.ID))
	call := func(path string, req assignmentChange, status int) map[string]any {
		t.Helper()
		res, raw := doAuthJSON(t, ts, token, "POST", "/api/assignments/"+path, req)
		var result map[string]any
		if res.StatusCode != status || json.Unmarshal(raw, &result) != nil || strings.Contains(string(raw), "private-value") {
			t.Fatalf("%d %s", res.StatusCode, raw)
		}
		return result
	}
	preview := func(req assignmentChange) assignmentChange {
		t.Helper()
		req.Revision = call("preview", req, 200)["revision"].(string)
		return req
	}
	apply := func(req assignmentChange) string {
		t.Helper()
		return call("apply", preview(req), 200)["change_id"].(string)
	}
	for _, bad := range []assignmentChange{
		{Kind: "service", Target: "unknown", Group: "Work"},
		{Kind: "process", Target: "C:/private-value/app.exe", Group: "Work"},
		{Kind: "process", Target: "foo.exe,Other", Group: "Work"},
		{Kind: "website", Target: "https://example.org/?key=private-value", Group: "Work"},
	} {
		call("preview", bad, 400)
	}
	app := assignmentChange{Kind: "process", Target: "Chrome.EXE", Group: "Other"}
	shared := call("preview", app, 200)
	if shared["shared_process"] != true || shared["target"] != "chrome.exe" {
		t.Fatal(shared)
	}
	service := assignmentChange{Kind: "service", Target: "claude", Group: "Work"}
	stale := preview(service)
	appID := apply(app)
	call("apply", stale, 409)
	k.reloadErr = errors.New("cannot reload")
	call("apply", preview(service), 422)
	k.reloadErr = nil
	routes, err := s.store.Assignments(ctx, rec.ID)
	must(err)
	if len(routes) != 1 || routes[0].ChangeID != appID {
		t.Fatal("failed reload changed assignments")
	}
	id := apply(service)
	if id == "" {
		t.Fatal("no change ID")
	}
	call("preview", assignmentChange{Kind: "website", Target: "claude.ai", Group: "Work"}, 422)
	_, raw := doAuthJSON(t, ts, token, "POST", "/api/websites/preview", assignmentChange{Host: "claude.ai", Group: "Other"})
	if !strings.Contains(string(raw), "overlap") {
		t.Fatal(string(raw))
	}
	compiled, err := s.compileProfile(ctx, rec, store.ProfileOverrideRecord{})
	must(err)
	doc := string(compiled.YAML)
	for _, h := range []string{"claude.ai", "api.anthropic.com"} {
		if !strings.Contains(doc, "DOMAIN,"+h+",Work") {
			t.Fatal("missing service host", h)
		}
	}
	if !strings.Contains(doc, "PROCESS-NAME,chrome.exe,Other") || strings.Contains(doc, "DOMAIN-SUFFIX") {
		t.Fatal(doc)
	}
	// A previously reviewed service may have fewer hosts than today's catalog.
	must(s.store.SaveAssignment(ctx, rec.ID, store.Assignment{Kind: "service", Target: "claude", Group: "Work", Hosts: []string{"claude.ai"}, ChangeID: id}))
	pinned, err := s.compileProfile(ctx, rec, store.ProfileOverrideRecord{})
	must(err)
	if strings.Contains(string(pinned.YAML), "api.anthropic.com") {
		t.Fatal("silent expansion")
	}
	widened := apply(service)
	undo := assignmentChange{Kind: "service", Target: "claude", UndoChangeID: widened}
	apply(undo)
	routes, err = s.store.Assignments(ctx, rec.ID)
	must(err)
	if len(routes) != 2 || routes[0].ChangeID != appID || !slices.Equal(routes[1].Hosts, []string{"claude.ai"}) {
		t.Fatalf("wrong scope after undo: %+v", routes)
	}
	call("preview", undo, 409)
	apply(assignmentChange{Kind: "process", Target: "chrome.exe", UndoChangeID: appID})
	routes, err = s.store.Assignments(ctx, rec.ID)
	must(err)
	if len(routes) != 1 || routes[0].Kind != "service" {
		t.Fatal("wrong undo target")
	}
	r, body := doAuthJSON(t, ts, token, "GET", "/api/assignments", nil)
	var list struct {
		Rules    []assignmentView
		Services []assignment.Service
	}
	must(json.Unmarshal(body, &list))
	if r.StatusCode != 200 || len(list.Services) != 3 || len(list.Rules) != 1 || list.Rules[0].Status != "pending" {
		t.Fatal(string(body))
	}
}

func TestAssignmentEvidenceScope(t *testing.T) {
	now := time.Now().UTC()
	routes := []store.Assignment{
		{Kind: "service", Target: "claude", Group: "Work", Hosts: []string{"claude.ai", "api.anthropic.com"}, ChangedAt: now},
		{Kind: "process", Target: "chrome.exe", Group: "Other", ChangedAt: now},
	}
	c := mihomo.Connection{Metadata: mihomo.Metadata{Host: "claude.ai", Process: "Chrome.EXE"}, Rule: "Domain", Payload: "claude.ai", Start: now.Add(time.Second).Format(time.RFC3339Nano), Chains: []string{"Other", "Work"}}
	views, apps := assignmentEvidence(routes, []mihomo.Connection{c, c}, now)
	if !slices.Equal(apps, []string{"chrome.exe"}) || views[0].Status != "partial" || len(views[0].MatchedHosts) != 1 || views[1].Status != "pending" {
		t.Fatalf("partial: %+v", views)
	}
	api := c
	api.Metadata.Host = "api.anthropic.com"
	api.Payload = api.Metadata.Host
	app := c
	app.Metadata.Host = "other.example"
	app.Rule = "ProcessName"
	app.Payload = "CHROME.exe"
	app.Chains = []string{"Other"}
	views, _ = assignmentEvidence(routes, []mihomo.Connection{c, app, api}, now)
	if views[0].Status != "verified" || views[1].Status != "verified" {
		t.Fatalf("verified: %+v", views)
	}
	bad := app
	bad.Chains = []string{"Work"}
	views, _ = assignmentEvidence(routes, []mihomo.Connection{bad, app}, now)
	if views[1].Status != "mismatch" {
		t.Fatal("mixed evidence hidden")
	}
	app.Metadata.Process = ""
	bad.Metadata.Process = "C:/private-value/chrome.exe"
	views, apps = assignmentEvidence(routes, []mihomo.Connection{bad, app}, now)
	if views[1].Status != "pending" || len(apps) > 0 {
		t.Fatal("missing or path metadata treated as process")
	}
}
