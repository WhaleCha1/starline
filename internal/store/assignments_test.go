package store

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestAssignmentMigrationAndPersistence(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "assignments.db")
	open := func() *Store {
		t.Helper()
		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	st := open()
	defer func() { st.Close() }()
	for _, id := range []string{"one", "two"} {
		must(st.UpsertProfile(ctx, ProfileRecord{ID: id, Name: id}))
	}
	must(st.SaveWebsiteRule(ctx, "one", WebsiteRule{Host: "example.org", Group: "Existing"}))
	_, err := st.db.ExecContext(ctx, "DROP TABLE route_assignments; PRAGMA user_version = 5")
	must(err)
	must(st.Close())
	st = open()
	_, err = os.Stat(path + ".pre-v5.bak")
	must(err)
	sites, err := st.WebsiteRules(ctx, "one")
	must(err)
	if sites["example.org"].Group != "Existing" {
		t.Fatal("migration lost website rules")
	}

	ts := time.Now().UTC().Truncate(time.Millisecond)
	service := Assignment{Kind: "service", Target: "assistant", Group: "Work", ChangeID: "v1",
		Hosts: []string{"app.example.org"}, PreviousHosts: []string{}, ChangedAt: ts}
	next := Assignment{Kind: "service", Target: service.Target, Group: "Other", ChangeID: "v2",
		Hosts: []string{"api.example.org", "app.example.org"}, PreviousGroup: service.Group, PreviousHosts: service.Hosts, ChangedAt: ts}
	app := Assignment{Kind: "process", Target: "my client.exe", Group: "Work", ChangeID: "app",
		Hosts: []string{}, PreviousHosts: []string{}, ChangedAt: ts}
	otherApp := app
	otherApp.Target = "agent.exe"
	must(st.SaveAssignment(ctx, "one", service))
	must(st.SaveAssignment(ctx, "two", service))
	must(st.SaveAssignment(ctx, "one", app))
	must(st.SaveAssignment(ctx, "one", otherApp))
	must(st.SaveAssignment(ctx, "one", next))
	must(st.Close())
	st = open()
	check := func(id string, want ...Assignment) {
		t.Helper()
		got, err := st.Assignments(ctx, id)
		must(err)
		if got == nil || len(got) != len(want) || len(want) > 0 && !reflect.DeepEqual(got, want) {
			t.Fatalf("profile %s: got %+v, want %+v", id, got, want)
		}
	}
	check("one", otherApp, app, next)
	must(st.SaveAssignment(ctx, "one", Assignment{Kind: "process", Target: "MY CLIENT.EXE"}))
	check("one", otherApp, next)
	must(st.DeleteProfile(ctx, "one"))
	check("one")
	check("two", service)
	if err := st.SaveAssignment(ctx, "one", service); err == nil {
		t.Fatal("accepted orphaned assignment")
	}
	for _, bad := range []Assignment{
		{Kind: "service", Target: "bad", Group: "Work"},
		{Kind: "service", Target: "bad", Group: "Work", Hosts: []string{"https://example.org/?key=secret"}},
		{Kind: "process", Target: "bad.exe", Group: "Work", Hosts: service.Hosts},
		{Kind: "process", Target: "C:\\bad.exe", Group: "Work"},
		{Kind: "any", Target: "unknown", Group: "Work"},
	} {
		if err := st.SaveAssignment(ctx, "two", bad); err == nil {
			t.Fatalf("accepted invalid %s assignment", bad.Kind)
		}
	}
	check("two", service)
}
