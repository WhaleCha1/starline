package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"starline/internal/store"
)

func TestSubscriptionMigrationAndLink(t *testing.T) {
	s, ts, k, _, token := newP2ATestEnv(t)
	root := t.TempDir()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(filepath.Join(root, "profiles"), 0700))
	body := []byte("proxies: [{name: Node, type: ss}]\nrules: ['MATCH,DIRECT']\n")
	must(os.WriteFile(filepath.Join(root, "profiles", "one.yaml"), body, 0600))
	writeIndex := func(endpoint string, interval int) {
		option := ""
		if interval >= 0 {
			option = fmt.Sprintf("    option: {update_interval: %d}\n", interval)
		}
		must(os.WriteFile(filepath.Join(root, "profiles.yaml"), []byte("current: one\nitems:\n  - uid: one\n    name: Travel\n    file: one.yaml\n    type: remote\n    url: "+endpoint+"\n"+option), 0600))
	}
	const url = "https://sub.example.org/private-token"
	writeIndex(url, -1)
	post := func(action string, b map[string]any, want int) []byte {
		t.Helper()
		b["path"] = root
		res, raw := doAuthJSON(t, ts, token, http.MethodPost, migrationRoot+action, b)
		if res.StatusCode != want || bytes.Contains(raw, []byte("private-token")) {
			t.Fatalf("%s: HTTP %d, want %d or leaked secrets", action, res.StatusCode, want)
		}
		return raw
	}
	preview := func() migrationCandidate {
		t.Helper()
		var p migrationPreview
		b := post("preview", map[string]any{}, 200)
		if bytes.Contains(b, []byte("sub.example.org")) {
			t.Fatal("preview disclosed host")
		}
		must(json.Unmarshal(b, &p))
		if len(p.Profiles) != 1 {
			t.Fatalf("preview candidates: %d", len(p.Profiles))
		}
		return p.Profiles[0]
	}
	enc, err := s.encryptBytes(body)
	must(err)
	rec := store.ProfileRecord{ID: "old", Kind: store.ProfileKindClashImport, Name: "Custom", Active: true, ContentYAMLEnc: enc}
	must(s.store.UpsertProfile(ctx, rec))
	must(s.store.UpsertProfileOverride(ctx, store.ProfileOverrideRecord{ProfileID: rec.ID, Preset: "long_conn"}))
	must(s.store.SaveWebsiteRule(ctx, rec.ID, store.WebsiteRule{Host: "example.org", Group: "DIRECT"}))
	c := preview()
	if !c.Subscription || c.MatchingProfileID != "old" || c.UpdateIntervalMin == nil || *c.UpdateIntervalMin != DefaultAutomationUpdateIntervalMin {
		t.Fatalf("missing link: %+v", c)
	}
	req := map[string]any{"selection": c.Selection, "link_profile_id": "old", "subscription": true}
	writeIndex(url+"2", -1)
	post("import", req, 409)
	writeIndex(url, 360)
	post("import", req, 409)
	writeIndex(url, -1)
	req["activate"] = true
	post("import", req, 400)
	delete(req, "activate")
	req["link_profile_id"] = "wrong"
	post("import", req, 409)
	req["link_profile_id"] = "old"
	var result ImportClashResponse
	must(json.Unmarshal(post("import", req, 201), &result))
	if result.Activated || !result.Profile.Active || result.Profile.ID != "old" || result.Profile.Name != "Custom" || k.reloadedCount != 0 {
		t.Fatal("link changed existing profile or kernel")
	}
	rows, err := s.store.ListProfiles(ctx)
	must(err)
	if len(rows) != 1 || rows[0].Kind != "remote" || !bytes.Equal(rows[0].ContentYAMLEnc, enc) || bytes.Equal(rows[0].URLEnc, []byte(url)) {
		t.Fatal("link failed to retain content or encrypt URL")
	}
	plain, err := s.decryptBytes(rows[0].URLEnc)
	must(err)
	if string(plain) != url {
		t.Fatal("wrong subscription")
	}
	ov, err := s.store.GetProfileOverride(ctx, "old")
	must(err)
	sites, err := s.store.WebsiteRules(ctx, "old")
	must(err)
	if ov.Preset != "long_conn" || len(sites) != 1 {
		t.Fatal("lost local settings")
	}
	if preview().ExistingSubscriptionID != "old" {
		t.Fatal("duplicate not flagged")
	}
	if !bytes.Contains(post("import", req, 409), []byte("duplicate_subscription")) {
		t.Fatal("duplicate not blocked")
	}
	writeIndex("https://new.example.org/private-token", 0)
	next := preview()
	if next.UpdateIntervalMin == nil || *next.UpdateIntervalMin != 0 {
		t.Fatal("manual updates lost")
	}
	must(json.Unmarshal(post("import", map[string]any{"selection": next.Selection, "subscription": true}, 201), &result))
	if result.Profile.Kind != "remote" || result.Profile.Active || !result.Profile.HasURL || result.Profile.UpdateIntervalMin != 0 {
		t.Fatal("expected inactive manual subscription")
	}
	writeIndex("http://127.0.0.1/private-token", 360)
	invalid := preview()
	if invalid.Subscription {
		t.Fatal("private address offered")
	}
	post("import", map[string]any{"selection": invalid.Selection, "subscription": true}, 400)
}

func TestIdenticalManualRefreshSkipsReload(t *testing.T) {
	s := newRefreshTestServer(t)
	body := "proxies: [{name: A, type: ss}]\n"
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Subscription-Userinfo", "total=900")
		fmt.Fprint(w, body)
	}))
	defer provider.Close()
	p := store.ProfileRecord{ID: "p", Name: "Test", Kind: "remote", Active: true, URLEnc: []byte(provider.URL), ETag: "previous", ContentYAMLEnc: []byte(body)}
	if err := s.store.UpsertProfile(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/profiles/p/refresh", nil)
	req.SetPathValue("id", "p")
	out := httptest.NewRecorder()
	s.handleRefreshProfile(out, req)
	if out.Code != 200 || !strings.Contains(out.Body.String(), `"not_modified":true`) {
		t.Fatal("failed to skip unchanged response", out.Code)
	}
	saved, err := s.store.GetProfile(t.Context(), "p")
	if err != nil || saved.ETag != "" || saved.TotalBytes != 900 || !saved.Active || saved.LastUpdatedAt.IsZero() {
		t.Fatal("metadata not updated")
	}
}
