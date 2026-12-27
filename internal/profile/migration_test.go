package profile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestInspectMigrationSourceGenericDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "profiles"), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		"config.yaml":         "proxies: []\n",
		"profiles/second.yml": "proxy-groups: []\n",
		"unrelated.yml":       "preferences: true\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bundle, err := InspectMigrationSource(dir)
	if err != nil || len(bundle.Profiles) != 2 || bundle.Profiles[0].Name != "config" || bundle.Profiles[1].Name != "second" {
		t.Fatalf("generic directory: %v %+v", err, bundle.Profiles)
	}
	for _, scan := range []*sourceScan{{migration: true, bytesRead: maxSourceBytes - 1}, {migration: true, reads: maxSourceEntries}} {
		if _, err := scan.readFile(filepath.Join(dir, "config.yaml"), 1024); !errors.Is(err, errSourceLimit) {
			t.Fatalf("source limit: %v", err)
		}
	}
}
