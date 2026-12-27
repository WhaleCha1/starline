package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"starline/internal/secret"
	"starline/internal/store"
)

func TestPortableDatabaseRejectsRedirectedData(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "starline.db"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "data")); err != nil {
		t.Skip("directory links unavailable")
	}
	if _, ok := portableDatabase(root); ok {
		t.Fatal("followed redirected data directory")
	}
}

func TestPortableMigration(t *testing.T) {
	s, ts, k, _, token := newP2ATestEnv(t)
	if secret.Available() {
		s.protectFn, s.unprotectFn = secret.Protect, secret.Unprotect
	}
	ctx := t.Context()
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	root := filepath.Join(home, "Desktop", "Starline 便携版")
	path := filepath.Join(root, "data", "starline.db")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Dir(path), 0700))
	must(os.WriteFile(filepath.Join(root, "portable.flag"), nil, 0600))
	src, err := store.Open(path)
	must(err)
	defer src.Close()
	url, err := s.encryptBytes([]byte("https://example.org/private-token"))
	must(err)
	body, err := s.encryptBytes([]byte("proxies: []\nrules: [\"MATCH,DIRECT\"] # private-body\n"))
	must(err)
	must(src.UpsertProfile(ctx, store.ProfileRecord{ID: "old", Active: true, Name: "Travel", Kind: "remote", URLEnc: url, ContentYAMLEnc: body, UpdateIntervalMin: 360}))
	must(src.UpsertProfileOverride(ctx, store.ProfileOverrideRecord{ProfileID: "old", Preset: "balanced", PatchJSON: "{}"}))
	resp, raw := doAuthJSON(t, ts, token, http.MethodGet, migrationRoot+"sources", nil)
	if resp.StatusCode != 200 || !bytes.Contains(raw, []byte("Starline Portable")) {
		t.Fatal("source was not discovered")
	}
	req := map[string]any{"path": root}
	post := func(action string, status int) []byte {
		t.Helper()
		resp, raw := doAuthJSON(t, ts, token, http.MethodPost, migrationRoot+action, req)
		if resp.StatusCode != status || bytes.Contains(raw, []byte("private-")) || bytes.Contains(raw, []byte("starline.db")) {
			t.Fatalf("%s: %d", action, resp.StatusCode)
		}
		return raw
	}
	post("preview", 423)
	must(src.Close())
	preview := func() migrationCandidate {
		t.Helper()
		var result migrationPreview
		must(json.Unmarshal(post("preview", 200), &result))
		if !result.Portable || len(result.Profiles) != 1 || !result.Profiles[0].Subscription || !result.Profiles[0].HasOverride {
			t.Fatal("missing portable metadata")
		}
		return result.Profiles[0]
	}
	req["selection"] = preview().Selection
	src, err = store.Open(path)
	must(err)
	must(src.SaveWebsiteRule(ctx, "old", store.WebsiteRule{Host: "example.org", Group: "DIRECT"}))
	must(src.Close())
	post("import", 409)
	delete(req, "selection")
	candidate := preview()
	if candidate.RouteCount != 1 {
		t.Fatal("missing route")
	}
	req["selection"] = candidate.Selection
	req["name"] = "New"
	decrypt := s.unprotectFn
	s.unprotectFn = func([]byte) ([]byte, error) { return nil, os.ErrPermission }
	post("import", 422)
	s.unprotectFn = decrypt
	var result ImportClashResponse
	must(json.Unmarshal(post("import", 201), &result))
	rows, err := s.store.ListProfiles(ctx)
	must(err)
	if !result.Portable || len(rows) != 1 || rows[0].Name != "New" || rows[0].Active || rows[0].ID == "old" || rows[0].ID != result.Profile.ID || k.reloadedCount != 0 || !bytes.Equal(rows[0].URLEnc, url) || rows[0].UpdateIntervalMin != 360 {
		t.Fatal("import must preserve the subscription without activation")
	}
	rules, err := s.store.WebsiteRules(ctx, rows[0].ID)
	must(err)
	if len(rules) != 1 {
		t.Fatal("website missing")
	}
}
