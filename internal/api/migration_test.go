package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const migrationRoot = "/api/profiles/migration/"

func TestMigrationPreviewAndSelection(t *testing.T) {
	s, ts, kernel, _, token := newP2ATestEnv(t)
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "profiles"), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("profiles.yml", "current: main\nitems:\n - {uid: main, name: Primary, file: a.yaml, type: remote, url: 'https://example.com/private'}\n - {uid: other, name: 'https://example.com/private', file: b.yaml, type: local}\n")
	write("profiles/a.yaml", "proxies: []\nscript: private.js\n")
	const selected = "proxies: []\nrules:\n  - MATCH,DIRECT\n# private-content\n"
	write("profiles/b.yaml", selected)
	write("private.js", "throw new Error('must not execute')")
	post := func(endpoint string, body map[string]any, want int) []byte {
		t.Helper()
		resp, raw := doAuthJSON(t, ts, token, http.MethodPost, migrationRoot+endpoint, body)
		if resp.StatusCode != want || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "example.com") || strings.Contains(string(raw), filepath.Base(filepath.Dir(dir))) || strings.Contains(string(raw), "b.yaml") {
			t.Fatalf("%s: %d %s", endpoint, resp.StatusCode, raw)
		}
		return raw
	}
	raw := post("preview", map[string]any{"path": dir}, 200)
	var preview migrationPreview
	if err := json.Unmarshal(raw, &preview); err != nil || len(preview.Profiles) != 2 || !preview.HasUnsupportedScripts {
		t.Fatalf("preview: %v %s", err, raw)
	}
	a, b := preview.Profiles[0], preview.Profiles[1]
	if !a.Current || a.Name != "Primary" || !a.HasScripts || b.Current || b.HasScripts || b.Name != "Profile 2" || b.Selection == "" || a.Selection == b.Selection {
		t.Fatalf("unexpected candidates: %s", raw)
	}
	post("import", map[string]any{"path": dir}, 400)
	post("import", map[string]any{"path": filepath.Join(dir, "profiles", "b.yaml"), "selection": b.Selection}, 409)
	req := map[string]any{"path": dir, "selection": b.Selection, "name": "Chosen", "activate": true}
	write("profiles/b.yaml", selected+"# changed\n")
	post("import", req, 409)
	if rows, err := s.store.ListProfiles(t.Context()); err != nil || len(rows) != 0 || kernel.reloadedCount != 0 {
		t.Fatalf("unexpected write before valid selection: %v %d", err, len(rows))
	}
	write("profiles/b.yaml", selected)
	raw = post("import", req, 201)
	var result ImportClashResponse
	if err := json.Unmarshal(raw, &result); err != nil || !result.Activated || !result.HasUnsupportedScripts || result.ImportedCount != 1 || kernel.reloadedCount != 1 {
		t.Fatalf("import: %v %s", err, raw)
	}
	rows, err := s.store.ListProfiles(t.Context())
	if err != nil || len(rows) != 1 || rows[0].ID != result.Profile.ID || rows[0].Name != "Chosen" || rows[0].Kind != "local" || len(rows[0].URLEnc) > 0 {
		t.Fatalf("snapshot: %v %s", err, raw)
	}
	data, err := s.decryptBytes(rows[0].ContentYAMLEnc)
	if err != nil || string(data) != selected {
		t.Fatalf("wrong snapshot: %v", err)
	}
}

func TestMigrationSourcesAndInvalidPaths(t *testing.T) {
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "APPDATA"} {
		t.Setenv(key, home)
	}
	dir := filepath.Join(home, "clash-verge")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"profiles.yml", "unrelated.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("unrelated: true\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, ts, _, _, token := newP2ATestEnv(t)
	resp, raw := doAuthJSON(t, ts, token, http.MethodGet, migrationRoot+"sources", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(raw), "\"has_profiles_yaml\":true") {
		t.Fatalf("sources: %d %s", resp.StatusCode, raw)
	}
	for _, path := range []string{dir, filepath.Join(dir, "unrelated.yaml")} {
		resp, raw = doAuthJSON(t, ts, token, http.MethodPost, migrationRoot+"preview", map[string]string{"path": path})
		if resp.StatusCode != 200 || !strings.Contains(string(raw), "\"profiles\":[]") {
			t.Fatalf("empty preview: %d %s", resp.StatusCode, raw)
		}
	}
	for _, path := range []string{"private.yaml", "\\\\private\\share", filepath.Join(home, "private.yaml")} {
		resp, raw = doAuthJSON(t, ts, token, http.MethodPost, migrationRoot+"preview", map[string]string{"path": path})
		if resp.StatusCode != 400 || strings.Contains(string(raw), "private") {
			t.Fatalf("invalid path: %d %s", resp.StatusCode, raw)
		}
	}
}
