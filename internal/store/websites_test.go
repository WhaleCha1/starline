package store

import (
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWebsiteRulesMigrationAndPersistence(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "profiles.db")
	open := func() *Store {
		t.Helper()
		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	st := open()
	defer func() { st.Close() }()
	for _, id := range []string{"home", "work"} {
		if err := st.UpsertProfile(ctx, ProfileRecord{ID: id, Name: id}); err != nil {
			t.Fatal(err)
		}
	}
	// Reconstruct the v4 profile schema to exercise upgrade of an existing file.
	if _, err := st.db.ExecContext(ctx, "DROP TABLE website_rules; PRAGMA user_version = 4"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = open()
	if _, err := os.Stat(path + ".pre-v4.bak"); err != nil {
		t.Fatal(err)
	}
	save := func(id string, rule WebsiteRule) {
		t.Helper()
		if err := st.SaveWebsiteRule(ctx, id, rule); err != nil {
			t.Fatal(err)
		}
	}
	check := func(id string, want map[string]string) map[string]WebsiteRule {
		t.Helper()
		got, err := st.WebsiteRules(ctx, id)
		if err != nil || !maps.Equal(WebsiteTargets(got), want) {
			t.Fatalf("profile %s: got %v, want %v, err=%v", id, got, want, err)
		}
		return got
	}
	const host = "lab.example.org"
	save("home", WebsiteRule{Host: "LAB.Example.Org.", Group: "Old"})
	save("work", WebsiteRule{Host: host, Group: "Work"})
	save("home", WebsiteRule{Host: "other.example.org", Group: "Other"})
	change := WebsiteRule{Host: host, Group: "New", PreviousGroup: "Old", ChangeID: "change-1",
		ChangedAt: time.Now().UTC().Truncate(time.Millisecond)}
	save("home", change)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = open()
	got := check("home", map[string]string{host: "New", "other.example.org": "Other"})
	if got[host] != change || got["other.example.org"].ChangedAt.IsZero() {
		t.Fatalf("change metadata lost: %+v", got)
	}
	save("home", WebsiteRule{Host: host})
	check("home", map[string]string{"other.example.org": "Other"})
	if err := st.DeleteProfile(ctx, "home"); err != nil {
		t.Fatal(err)
	}
	check("home", nil)
	check("work", map[string]string{host: "Work"})
	if err := st.SaveWebsiteRule(ctx, "home", change); err == nil {
		t.Fatal("orphaned website rule accepted")
	}
	if err := st.SaveWebsiteRule(ctx, "work", WebsiteRule{Host: "https://lab.example.org/?token=test", Group: "New"}); err == nil {
		t.Fatal("website rule persisted a full URL")
	}
}
