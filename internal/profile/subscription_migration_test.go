package profile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func migrationFixture(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, data := range files {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestIndexedSubscriptionMigration(t *testing.T) {
	const rawURL = "https://example.com/sub?token=private-test-value"
	root := migrationFixture(t, map[string]string{
		"profiles.yaml": `current: current
items:
  - type: remote
    uid: current
    file: primary.yaml
    url: 'https://example.com/sub?token=private-test-value'
    name: Main
    option: {allow_auto_update: true, update_interval: 123}
  - {type: local, uid: other, file: 'profiles\second.yml', url: 'https://example.com/ignore'}
  - {type: merge, file: custom.yaml}
  - {type: script, file: script.js}
`,
		"profiles/primary.yaml":    "proxies: []\n",
		"profiles/second.yml":      "proxy-providers: {external: {url: 'https://example.com/provider'}}\n",
		"profiles/custom.yaml":     "rules: [MATCH,DIRECT]\n",
		"profiles/standalone.yaml": "proxies: []\n",
		"clash-verge.yaml":         "proxies: []\n",
	})
	b, err := InspectMigrationSource(root)
	if err != nil || len(b.Profiles) != 2 || !b.HasUnsupportedScripts {
		t.Fatalf("expected just the indexed profiles and a script warning (%d): %v", len(b.Profiles), err)
	}
	a, other := b.Profiles[0], b.Profiles[1]
	if a.SubscriptionURL != rawURL || a.UpdateIntervalMin == nil || *a.UpdateIntervalMin != 123 || !a.Current || a.Name != "Main" {
		t.Fatal("missing remote metadata")
	}
	if other.SubscriptionURL != "" || other.UpdateIntervalMin != nil || other.Current || other.SourceFile != "profiles/second.yml" {
		t.Fatal("local profile must not inherit subscriptions")
	}
	encoded, err := json.Marshal(b)
	if err != nil || strings.Contains(string(encoded), "private-test-value") || strings.Contains(string(encoded), "example.com") {
		t.Fatal("private metadata leaked")
	}
	single, err := InspectMigrationSource(filepath.Join(root, "profiles", "primary.yaml"))
	if err != nil || len(single.Profiles) != 1 || single.Profiles[0].SubscriptionURL != "" {
		t.Fatal("single-file scan must never infer a subscription")
	}
	legacy, err := ImportClashDir(root)
	if err != nil || len(legacy.Profiles) != 4 || legacy.Profiles[0].Name != "Main" || legacy.Profiles[0].SubscriptionURL != "" {
		t.Fatalf("legacy import changed: count=%d, err=%v", len(legacy.Profiles), err)
	}
}

func TestMigrationUpdateInterval(t *testing.T) {
	for _, tc := range []struct {
		option string
		want   int
	}{
		{"{}", -1},
		{"{allow_auto_update: true}", -1},
		{"{allow_auto_update: false}", 0},
		{"{update_enabled: false, update_interval: 15}", 0},
		{"{update_enabled: true, allow_auto_update: false, update_interval: 90}", 0},
		{"{update_enabled: false, allow_auto_update: true, update_interval: 90}", 0},
		{"{update_interval: 0}", 0},
		{"{update_interval: 10080}", 10080},
		{"{update_interval: 10081}", -1},
		{"{update_interval: -5}", -1},
		{"{update_interval: wrong}", -1},
		{"{update_interval: wrong, allow_auto_update: false}", 0},
	} {
		t.Run(tc.option, func(t *testing.T) {
			root := migrationFixture(t, map[string]string{"profiles.yml": "items:\n  - type: remote\n    file: a.yaml\n    url: https://example.com/sub\n    option: " + tc.option + "\n", "a.yaml": "proxies: []\n"})
			b, err := InspectMigrationSource(root)
			if err != nil || len(b.Profiles) != 1 || b.Profiles[0].SubscriptionURL == "" {
				t.Fatal("expected subscription")
			}
			got := -1
			if n := b.Profiles[0].UpdateIntervalMin; n != nil {
				got = *n
			}
			if got != tc.want {
				t.Fatalf("got %d, want %d", got, tc.want)
			}
		})
	}
}

func TestMigrationRejectsUnsafeSubscriptionAssociations(t *testing.T) {
	const valid = "  - {type: remote, uid: ok, file: a.yaml, url: 'https://example.com/hidden'}\n"
	for name, idx := range map[string]string{
		"different directory":      strings.Replace(valid, "a.yaml", "elsewhere/a.yaml", 1),
		"traversal":                strings.Replace(valid, "a.yaml", "../a.yaml", 1),
		"absolute path":            strings.Replace(valid, "a.yaml", "C:/app/a.yaml", 1),
		"unc path":                 strings.Replace(valid, "a.yaml", "//server/profiles/a.yaml", 1),
		"file url":                 strings.Replace(valid, "https://example.com/hidden", "file:///private", 1),
		"duplicate file":           valid + "  - {type: local, uid: b, file: profiles/a.yaml}\n",
		"duplicate uid":            valid + "  - {type: local, uid: ok, file: b.yaml}\n",
		"duplicate URL field":      strings.Replace(valid, "url:", "url: 'https://example.com/second', url:", 1),
		"multiple indexes":         valid,
		"ambiguous files":          valid,
		"embedded credentials":     strings.Replace(valid, "example.com", "username:password@example.com", 1),
		"unrelated generated file": strings.Replace(valid, "a.yaml", "missing.yaml", 1),
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"profiles.yaml": "current: ok\nitems:\n" + idx, "profiles/a.yaml": "proxy-providers: {external: {url: 'https://example.com/provider'}}\n"}
			if name == "multiple indexes" {
				files["profiles.yml"] = files["profiles.yaml"]
			}
			if name == "ambiguous files" {
				files["a.yaml"] = "proxies: []\n"
			}
			b, err := InspectMigrationSource(migrationFixture(t, files))
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range b.Profiles {
				if p.SubscriptionURL != "" || p.UpdateIntervalMin != nil {
					t.Fatal("unexpected remote association")
				}
			}
			if name == "unrelated generated file" && len(b.Profiles) != 0 {
				t.Fatal("generated YAML surfaced despite indexed source")
			}
		})
	}
}

func TestMigrationRejectsRedirectedIndexedProfile(t *testing.T) {
	root := migrationFixture(t, map[string]string{
		"profiles.yaml":   "items:\n  - {type: remote, file: a.yaml, url: 'https://example.com/sub'}\n",
		"profiles/b.yaml": "proxies: []\n",
	})
	if err := os.Symlink(filepath.Join(root, "profiles", "b.yaml"), filepath.Join(root, "profiles", "a.yaml")); err != nil {
		t.Skip("file links unavailable")
	}
	b, err := InspectMigrationSource(root)
	if err != nil || len(b.Profiles) != 0 {
		t.Fatalf("redirected source accepted: count=%d err=%v", len(b.Profiles), err)
	}
}
