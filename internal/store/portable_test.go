package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPortableProfileTransfer(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "portable #100% & profile.db")
	src, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	original := ProfileRecord{ID: "source", Name: "Travel", Kind: ProfileKindRemote, Active: true, URLEnc: []byte("encrypted-url"), ContentYAMLEnc: []byte("encrypted-content"), UpdateIntervalMin: 360}
	if err := src.UpsertProfile(ctx, original); err != nil {
		t.Fatal(err)
	}
	if err := src.UpsertProfileOverride(ctx, ProfileOverrideRecord{ProfileID: "source", CustomYAML: "mode: rule"}); err != nil {
		t.Fatal(err)
	}
	if err := src.SaveAssignment(ctx, "source", Assignment{Kind: "service", Target: "example", Group: "A", Hosts: []string{"example.com"}}); err != nil {
		t.Fatal(err)
	}
	if err := src.SaveWebsiteRule(ctx, "source", WebsiteRule{Host: "example.org", Group: "B"}); err != nil {
		t.Fatal(err)
	}
	if err := src.SetAppState(ctx, "machine-local", "private"); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPortableProfiles(ctx, path); !errors.Is(err, ErrPortableBusy) {
		t.Fatalf("live source yielded %v", err)
	}
	if err := src.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ReadPortableProfiles(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].Profile.Active || got[0].Override == nil || len(got[0].Assignments) != 1 || len(got[0].Websites) != 1 {
		t.Fatal("missing source data")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("source was changed")
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		t.Fatalf("unexpected sidecars: %v", entries)
	}
	dest, err := Open(filepath.Join(t.TempDir(), "dest.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer dest.Close()
	if err := dest.UpsertProfile(ctx, ProfileRecord{ID: "source", Name: "Existing", Active: true}); err != nil {
		t.Fatal(err)
	}
	copy := got[0]
	if err := dest.ImportPortableProfile(ctx, copy); err == nil {
		t.Fatal("overwrote existing profile")
	}
	copy.Profile.ID = "new"
	if err := dest.ImportPortableProfile(ctx, copy); err != nil {
		t.Fatal(err)
	}
	if original, err := dest.GetProfile(ctx, "source"); err != nil || !original.Active || original.Name != "Existing" {
		t.Fatal("existing profile changed")
	}
	if p, err := dest.GetProfile(ctx, "new"); err != nil || p.Active || !bytes.Equal(p.URLEnc, original.URLEnc) || !bytes.Equal(p.ContentYAMLEnc, original.ContentYAMLEnc) || p.UpdateIntervalMin != 360 {
		t.Fatal("incorrect imported copy")
	}
	if ov, err := dest.GetProfileOverride(ctx, "new"); err != nil || ov.CustomYAML != "mode: rule" || copy.Override.ProfileID != "source" {
		t.Fatal("override not copied independently")
	}
	if a, err := dest.Assignments(ctx, "new"); err != nil || len(a) != 1 || a[0].Group != "A" || len(a[0].Hosts) != 1 || a[0].Hosts[0] != "example.com" {
		t.Fatal("missing assignment")
	}
	if w, err := dest.WebsiteRules(ctx, "new"); err != nil || w["example.org"].Group != "B" {
		t.Fatal("missing website rule")
	}
	if _, found, err := dest.GetAppState(ctx, "machine-local"); err != nil || found {
		t.Fatal("machine-local setting copied")
	}
	copy.Profile.ID = "rollback"
	copy.Websites["invalid/host"] = WebsiteRule{Host: "invalid/host", Group: "B"}
	if err := dest.ImportPortableProfile(ctx, copy); err == nil {
		t.Fatal("invalid rule accepted")
	}
	if _, err := dest.GetProfile(ctx, "rollback"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("partial import persisted")
	}
}

func TestPortableRejectsOversizedSourceAndUnsupportedSchema(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "source.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.db.Exec(`WITH RECURSIVE seq(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM seq WHERE x<129)
 INSERT INTO profiles (id,name,created_at,updated_at) SELECT x, 'Profile', '', '' FROM seq`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPortableProfiles(ctx, path); err == nil || errors.Is(err, ErrPortableBusy) {
		t.Fatalf("expected oversize rejection, got %v", err)
	}
	raw, err := sql.Open("sqlite", buildFileURI(path))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("DELETE FROM profiles; PRAGMA user_version=1"); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPortableProfiles(ctx, path); err == nil || errors.Is(err, ErrPortableBusy) {
		t.Fatalf("expected version rejection, got %v", err)
	}
}
