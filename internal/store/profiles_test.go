package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMigrationV1ToV2CreatesPreV1Backup(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "v1.db")

	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	seedSQL := `
CREATE TABLE app_settings (
	key TEXT PRIMARY KEY,
	value_json TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
INSERT INTO app_settings (key, value_json, updated_at)
VALUES ('detection', '{"window_tolerance_s":5}', '2026-01-01T00:00:00.000Z');
PRAGMA user_version = 1;
`
	if _, err := rawDB.Exec(seedSQL); err != nil {
		_ = rawDB.Close()
		t.Fatal(err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open v1 db: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	ver, err := st.schemaVersion(ctx)
	if err != nil {
		t.Fatalf("schemaVersion: %v", err)
	}
	if ver != CurrentSchemaVersion {
		t.Fatalf("got user_version=%d, want %d", ver, CurrentSchemaVersion)
	}

	bakPath := dbPath + ".pre-v1.bak"
	if _, err := os.Stat(bakPath); err != nil {
		t.Fatalf("expected backup snapshot at %s: %v", bakPath, err)
	}
	bakDB, err := sql.Open("sqlite", bakPath)
	if err != nil {
		t.Fatal(err)
	}
	var bakVer int
	if err := bakDB.QueryRow("PRAGMA user_version").Scan(&bakVer); err != nil {
		_ = bakDB.Close()
		t.Fatal(err)
	}
	_ = bakDB.Close()
	if bakVer != 1 {
		t.Fatalf("expected backup user_version=1, got %d", bakVer)
	}

	// Verify existing row preserved and v2 tables usable.
	val, _, found, err := st.GetAppSetting(ctx, "detection")
	if err != nil || !found || val != `{"window_tolerance_s":5}` {
		t.Fatalf("existing app_settings lost: val=%q found=%v err=%v", val, found, err)
	}
	if err := st.SetAppState(ctx, "onboarding_done", "true"); err != nil {
		t.Fatalf("SetAppState after migration: %v", err)
	}
}

func TestProfilesCRUDAndOverridesAndAppState(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	expire := time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC)
	upd := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	p1 := ProfileRecord{
		ID:                "prof-1",
		Name:              "Primary",
		Kind:              ProfileKindRemote,
		URLEnc:            []byte{1, 2, 3, 4},
		UserAgent:         "clash.meta",
		UpdateIntervalMin: 60,
		ETag:              `"abc123"`,
		LastUpdatedAt:     upd,
		LastError:         "fetch https://example.invalid/sub?token=supersecret failed",
		UploadBytes:       100,
		DownloadBytes:     200,
		TotalBytes:        1024,
		ExpireAt:          expire,
		Active:            true,
		ContentYAMLEnc:    []byte{9, 8, 7},
		Warnings:          []string{"contains script https://example.invalid/a?token=xyz"},
	}
	if err := st.UpsertProfile(ctx, p1); err != nil {
		t.Fatalf("UpsertProfile p1: %v", err)
	}

	got, err := st.GetProfile(ctx, "prof-1")
	if err != nil {
		t.Fatalf("GetProfile: %v", err)
	}
	if got.Name != "Primary" || got.Kind != ProfileKindRemote || !got.Active {
		t.Fatalf("unexpected profile: %+v", got)
	}
	if !bytes.Equal(got.URLEnc, p1.URLEnc) || !bytes.Equal(got.ContentYAMLEnc, p1.ContentYAMLEnc) {
		t.Fatalf("encrypted blobs mismatch")
	}
	if got.UploadBytes != 100 || got.DownloadBytes != 200 || got.TotalBytes != 1024 {
		t.Fatalf("userinfo bytes mismatch: %+v", got)
	}
	if !got.ExpireAt.Equal(expire) || !got.LastUpdatedAt.Equal(upd) {
		t.Fatalf("timestamps mismatch: expire=%v upd=%v", got.ExpireAt, got.LastUpdatedAt)
	}
	if bytes.Contains([]byte(got.LastError), []byte("supersecret")) {
		t.Fatalf("LastError was not redacted: %s", got.LastError)
	}
	if len(got.Warnings) != 1 || bytes.Contains([]byte(got.Warnings[0]), []byte("xyz")) {
		t.Fatalf("Warnings not redacted properly: %+v", got.Warnings)
	}
	origCreated := got.CreatedAt

	// Upsert update preserves created_at.
	p1.Name = "Primary Updated"
	p1.CreatedAt = time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := st.UpsertProfile(ctx, p1); err != nil {
		t.Fatalf("UpsertProfile update: %v", err)
	}
	got2, err := st.GetProfile(ctx, "prof-1")
	if err != nil {
		t.Fatal(err)
	}
	if got2.Name != "Primary Updated" || !got2.CreatedAt.Equal(origCreated) {
		t.Fatalf("created_at not preserved or name not updated: %+v vs %v", got2, origCreated)
	}

	// Add second profile and switch active atomically.
	p2 := ProfileRecord{
		ID:   "prof-2",
		Name: "Imported",
		Kind: ProfileKindClashImport,
	}
	if err := st.UpsertProfile(ctx, p2); err != nil {
		t.Fatal(err)
	}
	if err := st.SetActiveProfile(ctx, "missing-id"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected ErrNoRows for missing profile, got %v", err)
	}
	if err := st.SetActiveProfile(ctx, "prof-2"); err != nil {
		t.Fatalf("SetActiveProfile: %v", err)
	}

	list, err := st.ListProfiles(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("ListProfiles: len=%d err=%v", len(list), err)
	}
	if list[0].ID != "prof-2" || !list[0].Active || list[1].Active {
		t.Fatalf("active ordering mismatch: %+v", list)
	}

	// Invalid kind rejected.
	if err := st.UpsertProfile(ctx, ProfileRecord{ID: "bad", Name: "Bad", Kind: "ftp"}); err == nil {
		t.Fatal("expected error for invalid profile kind")
	}

	// Override CRUD + cascade delete.
	ov := ProfileOverrideRecord{
		ProfileID:  "prof-1",
		Preset:     "long_conn",
		PatchJSON:  `{"exclude_high_rate":true}`,
		CustomYAML: "log-level: info\n",
	}
	if err := st.UpsertProfileOverride(ctx, ov); err != nil {
		t.Fatalf("UpsertProfileOverride: %v", err)
	}
	gotOv, err := st.GetProfileOverride(ctx, "prof-1")
	if err != nil {
		t.Fatalf("GetProfileOverride: %v", err)
	}
	if gotOv.Preset != "long_conn" || gotOv.PatchJSON != ov.PatchJSON || gotOv.CustomYAML != ov.CustomYAML {
		t.Fatalf("override mismatch: %+v", gotOv)
	}

	if err := st.DeleteProfile(ctx, "prof-1"); err != nil {
		t.Fatalf("DeleteProfile: %v", err)
	}
	if _, err := st.GetProfileOverride(ctx, "prof-1"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected override cascade delete, got err=%v", err)
	}

	// App state CRUD.
	if _, found, err := st.GetAppState(ctx, "nope"); err != nil || found {
		t.Fatalf("expected missing key found=false err=nil, got found=%v err=%v", found, err)
	}
	if err := st.SetAppState(ctx, "last_preset", "long_conn"); err != nil {
		t.Fatal(err)
	}
	val, found, err := st.GetAppState(ctx, "last_preset")
	if err != nil || !found || val != "long_conn" {
		t.Fatalf("GetAppState mismatch: val=%q found=%v err=%v", val, found, err)
	}
	if err := st.SetAppState(ctx, "last_preset", "balanced"); err != nil {
		t.Fatal(err)
	}
	val, found, err = st.GetAppState(ctx, "last_preset")
	if err != nil || !found || val != "balanced" {
		t.Fatalf("GetAppState update mismatch: val=%q found=%v err=%v", val, found, err)
	}
}
