package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"starline/internal/redact"
)

const (
	ProfileKindRemote      = "remote"
	ProfileKindLocal       = "local"
	ProfileKindClashImport = "clash_import"
)

// ProfileRecord persists subscription or imported profile metadata alongside
// DPAPI-encrypted URL and YAML payloads.
type ProfileRecord struct {
	ID                string
	Name              string
	Kind              string
	URLEnc            []byte
	UserAgent         string
	UpdateIntervalMin int
	ETag              string
	LastUpdatedAt     time.Time
	LastError         string
	UploadBytes       int64
	DownloadBytes     int64
	TotalBytes        int64
	ExpireAt          time.Time
	Active            bool
	ContentYAMLEnc    []byte
	Warnings          []string
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// SameSubscriptionSource reports whether a response belongs to the current URL
// and User-Agent. Both may affect the representation returned by a provider.
func (p ProfileRecord) SameSubscriptionSource(other ProfileRecord) bool {
	return p.Kind == other.Kind && p.UserAgent == other.UserAgent && bytes.Equal(p.URLEnc, other.URLEnc)
}

// SetRefreshedContent advances the metadata cache revision even when two writes
// fall within one millisecond (the precision used by FormatTime).
func (p *ProfileRecord) SetRefreshedContent(encrypted []byte, fetchedAt time.Time) {
	p.ContentYAMLEnc = encrypted
	p.LastUpdatedAt = fetchedAt
	now := time.Now().UTC().Truncate(time.Millisecond)
	if !now.After(p.UpdatedAt) {
		now = p.UpdatedAt.Add(time.Millisecond)
	}
	p.UpdatedAt = now
}

// ProfileSummary carries profile metadata without loading encrypted URL or YAML BLOBs.
type ProfileSummary struct {
	ProfileRecord
	HasURL     bool
	HasContent bool
	URLHost    string // optional empty, API computes if needed or caches
}

// ProfileOverrideRecord stores declarative override settings for one profile.
type ProfileOverrideRecord struct {
	ProfileID  string
	Preset     string
	PatchJSON  string
	CustomYAML string
	UpdatedAt  time.Time
}

func (s *Store) migrateV2(ctx context.Context, tx *sql.Tx) error {
	schema := `
CREATE TABLE IF NOT EXISTS profiles (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	kind TEXT NOT NULL DEFAULT 'remote',
	url_enc BLOB,
	user_agent TEXT NOT NULL DEFAULT '',
	update_interval_min INTEGER NOT NULL DEFAULT 0,
	etag TEXT NOT NULL DEFAULT '',
	last_updated_at TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	upload_bytes INTEGER NOT NULL DEFAULT 0,
	download_bytes INTEGER NOT NULL DEFAULT 0,
	total_bytes INTEGER NOT NULL DEFAULT 0,
	expire_at TEXT NOT NULL DEFAULT '',
	active INTEGER NOT NULL DEFAULT 0,
	content_yaml_enc BLOB,
	warnings_json TEXT NOT NULL DEFAULT '[]',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_profiles_active ON profiles(active);

CREATE TABLE IF NOT EXISTS profile_overrides (
	profile_id TEXT PRIMARY KEY,
	preset TEXT NOT NULL DEFAULT 'balanced',
	patch_json TEXT NOT NULL DEFAULT '{}',
	custom_yaml TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL,
	FOREIGN KEY (profile_id) REFERENCES profiles(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS app_state (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL
);
`
	if _, err := tx.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("migrate v2 tables: %w", err)
	}
	return nil
}

func validProfileKind(kind string) bool {
	switch kind {
	case ProfileKindRemote, ProfileKindLocal, ProfileKindClashImport:
		return true
	default:
		return false
	}
}

func marshalWarningsJSON(warnings []string) string {
	if len(warnings) == 0 {
		return "[]"
	}
	cleaned := make([]string, 0, len(warnings))
	for _, w := range warnings {
		cleaned = append(cleaned, redact.Text(w))
	}
	b, err := json.Marshal(cleaned)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func unmarshalWarningsJSON(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

func scanProfileRow(scan func(dest ...any) error) (ProfileRecord, error) {
	var p ProfileRecord
	var lastUpd, expireStr, warningsJSON, createdStr, updatedStr string
	var activeInt int
	if err := scan(
		&p.ID, &p.Name, &p.Kind, &p.URLEnc, &p.UserAgent, &p.UpdateIntervalMin,
		&p.ETag, &lastUpd, &p.LastError,
		&p.UploadBytes, &p.DownloadBytes, &p.TotalBytes, &expireStr,
		&activeInt, &p.ContentYAMLEnc, &warningsJSON, &createdStr, &updatedStr,
	); err != nil {
		return ProfileRecord{}, err
	}
	p.Active = activeInt != 0
	if lastUpd != "" {
		p.LastUpdatedAt, _ = ParseTime(lastUpd)
	}
	if expireStr != "" {
		p.ExpireAt, _ = ParseTime(expireStr)
	}
	if createdStr != "" {
		p.CreatedAt, _ = ParseTime(createdStr)
	}
	if updatedStr != "" {
		p.UpdatedAt, _ = ParseTime(updatedStr)
	}
	p.Warnings = unmarshalWarningsJSON(warningsJSON)
	return p, nil
}

// ListProfiles returns all stored profiles ordered with active profile first.
func (s *Store) ListProfiles(ctx context.Context) ([]ProfileRecord, error) {
	rows, err := s.reader().QueryContext(ctx, `
SELECT id, name, kind, url_enc, user_agent, update_interval_min,
       etag, last_updated_at, last_error,
       upload_bytes, download_bytes, total_bytes, expire_at,
       active, content_yaml_enc, warnings_json, created_at, updated_at
FROM profiles
ORDER BY active DESC, updated_at DESC, name ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]ProfileRecord, 0)
	for rows.Next() {
		p, err := scanProfileRow(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// VisitMigrationSources streams one encrypted field per profile. Remote YAML
// is never needed to find subscriptions or match local snapshots.
func (s *Store) VisitMigrationSources(ctx context.Context, visit func(id, kind string, encrypted []byte)) error {
	rows, err := s.reader().QueryContext(ctx, `SELECT id,kind,CASE WHEN kind='remote' THEN url_enc ELSE content_yaml_enc END FROM profiles ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, kind string
		var data []byte
		if err := rows.Scan(&id, &kind, &data); err != nil {
			return err
		}
		if len(data) > 0 {
			visit(id, kind, data)
		}
	}
	return rows.Err()
}

// ListProfileSummaries returns all stored profiles ordered identically to ListProfiles
// without fetching the url_enc or content_yaml_enc BLOB columns.
func (s *Store) ListProfileSummaries(ctx context.Context) ([]ProfileSummary, error) {
	rows, err := s.reader().QueryContext(ctx, `
SELECT id, name, kind,
       CASE WHEN url_enc IS NOT NULL AND length(url_enc) > 0 THEN 1 ELSE 0 END,
       user_agent, update_interval_min,
       etag, last_updated_at, last_error,
       upload_bytes, download_bytes, total_bytes, expire_at,
       active,
       CASE WHEN content_yaml_enc IS NOT NULL AND length(content_yaml_enc) > 0 THEN 1 ELSE 0 END,
       warnings_json, created_at, updated_at
FROM profiles
ORDER BY active DESC, updated_at DESC, name ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]ProfileSummary, 0)
	for rows.Next() {
		var ps ProfileSummary
		var lastUpd, expireStr, warningsJSON, createdStr, updatedStr string
		var activeInt, hasURLInt, hasContentInt int
		if err := rows.Scan(
			&ps.ID, &ps.Name, &ps.Kind, &hasURLInt, &ps.UserAgent, &ps.UpdateIntervalMin,
			&ps.ETag, &lastUpd, &ps.LastError,
			&ps.UploadBytes, &ps.DownloadBytes, &ps.TotalBytes, &expireStr,
			&activeInt, &hasContentInt, &warningsJSON, &createdStr, &updatedStr,
		); err != nil {
			return nil, err
		}
		ps.Active = activeInt != 0
		ps.HasURL = hasURLInt != 0
		ps.HasContent = hasContentInt != 0
		if lastUpd != "" {
			ps.LastUpdatedAt, _ = ParseTime(lastUpd)
		}
		if expireStr != "" {
			ps.ExpireAt, _ = ParseTime(expireStr)
		}
		if createdStr != "" {
			ps.CreatedAt, _ = ParseTime(createdStr)
		}
		if updatedStr != "" {
			ps.UpdatedAt, _ = ParseTime(updatedStr)
		}
		ps.Warnings = unmarshalWarningsJSON(warningsJSON)
		out = append(out, ps)
	}
	return out, rows.Err()
}

// GetActiveProfileID returns the ID of the active profile, or "", nil if none is active.
func (s *Store) GetActiveProfileID(ctx context.Context) (string, error) {
	var id string
	err := s.reader().QueryRowContext(ctx, `SELECT id FROM profiles WHERE active = 1 LIMIT 1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return id, nil
}

// GetProfile fetches a single profile by ID, returning sql.ErrNoRows if absent.
func (s *Store) GetProfile(ctx context.Context, id string) (ProfileRecord, error) {
	row := s.reader().QueryRowContext(ctx, `
SELECT id, name, kind, url_enc, user_agent, update_interval_min,
       etag, last_updated_at, last_error,
       upload_bytes, download_bytes, total_bytes, expire_at,
       active, content_yaml_enc, warnings_json, created_at, updated_at
FROM profiles
WHERE id = ?`, strings.TrimSpace(id))
	return scanProfileRow(row.Scan)
}

// UpsertProfile inserts or updates a profile record. On conflict, created_at is preserved.
func (s *Store) UpsertProfile(ctx context.Context, p ProfileRecord) error {
	return saveProfile(ctx, s.db, p, true)
}

func saveProfile(ctx context.Context, db sqlExecer, p ProfileRecord, update bool) error {
	p.ID = strings.TrimSpace(p.ID)
	p.Name = strings.TrimSpace(p.Name)
	p.Kind = strings.TrimSpace(p.Kind)
	if p.ID == "" {
		return errors.New("profile id is required")
	}
	if p.Name == "" {
		return errors.New("profile name is required")
	}
	if p.Kind == "" {
		p.Kind = ProfileKindRemote
	}
	if !validProfileKind(p.Kind) {
		return fmt.Errorf("invalid profile kind %q", p.Kind)
	}
	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = now
	}
	activeInt := 0
	if p.Active {
		activeInt = 1
	}
	query := `
INSERT INTO profiles (
	id, name, kind, url_enc, user_agent, update_interval_min,
	etag, last_updated_at, last_error,
	upload_bytes, download_bytes, total_bytes, expire_at,
	active, content_yaml_enc, warnings_json, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	if update {
		query += `
ON CONFLICT(id) DO UPDATE SET
	name = excluded.name,
	kind = excluded.kind,
	url_enc = excluded.url_enc,
	user_agent = excluded.user_agent,
	update_interval_min = excluded.update_interval_min,
	etag = excluded.etag,
	last_updated_at = excluded.last_updated_at,
	last_error = excluded.last_error,
	upload_bytes = excluded.upload_bytes,
	download_bytes = excluded.download_bytes,
	total_bytes = excluded.total_bytes,
	expire_at = excluded.expire_at,
	active = excluded.active,
	content_yaml_enc = excluded.content_yaml_enc,
	warnings_json = excluded.warnings_json,
	updated_at = excluded.updated_at`
	}
	_, err := db.ExecContext(ctx, query,
		p.ID, p.Name, p.Kind, p.URLEnc, p.UserAgent, p.UpdateIntervalMin,
		p.ETag, FormatTime(p.LastUpdatedAt), redact.Text(p.LastError),
		p.UploadBytes, p.DownloadBytes, p.TotalBytes, FormatTime(p.ExpireAt),
		activeInt, p.ContentYAMLEnc, marshalWarningsJSON(p.Warnings),
		FormatTime(p.CreatedAt), FormatTime(p.UpdatedAt),
	)
	return err
}

// DeleteProfile removes a profile and cascades removal of its overrides.
func (s *Store) DeleteProfile(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM profiles WHERE id = ?`, strings.TrimSpace(id))
	return err
}

// SetActiveProfile atomically marks id as the sole active profile.
// Returns sql.ErrNoRows if id does not exist.
func (s *Store) SetActiveProfile(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("profile id is required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM profiles WHERE id = ?`, id).Scan(&exists); err != nil {
		return err
	}
	nowStr := FormatTime(time.Now().UTC())
	if _, err := tx.ExecContext(ctx, `UPDATE profiles SET active = 0 WHERE active != 0 AND id != ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE profiles SET active = 1, updated_at = ? WHERE id = ?`, nowStr, id); err != nil {
		return err
	}
	return tx.Commit()
}

// GetProfileOverride returns the declarative override record for profileID, or sql.ErrNoRows if absent.
func (s *Store) GetProfileOverride(ctx context.Context, profileID string) (ProfileOverrideRecord, error) {
	var o ProfileOverrideRecord
	var updStr string
	err := s.reader().QueryRowContext(ctx, `
SELECT profile_id, preset, patch_json, custom_yaml, updated_at
FROM profile_overrides
WHERE profile_id = ?`, strings.TrimSpace(profileID)).Scan(
		&o.ProfileID, &o.Preset, &o.PatchJSON, &o.CustomYAML, &updStr,
	)
	if err != nil {
		return ProfileOverrideRecord{}, err
	}
	if updStr != "" {
		o.UpdatedAt, _ = ParseTime(updStr)
	}
	return o, nil
}

// UpsertProfileOverride saves declarative override settings for an existing profile.
func (s *Store) UpsertProfileOverride(ctx context.Context, o ProfileOverrideRecord) error {
	return saveProfileOverride(ctx, s.db, o)
}

func saveProfileOverride(ctx context.Context, db sqlExecer, o ProfileOverrideRecord) error {
	o.ProfileID = strings.TrimSpace(o.ProfileID)
	if o.ProfileID == "" {
		return errors.New("profile_id is required")
	}
	o.Preset = strings.TrimSpace(o.Preset)
	if o.Preset == "" {
		o.Preset = "balanced"
	}
	if strings.TrimSpace(o.PatchJSON) == "" {
		o.PatchJSON = "{}"
	}
	if o.UpdatedAt.IsZero() {
		o.UpdatedAt = time.Now().UTC()
	}
	_, err := db.ExecContext(ctx, `
INSERT INTO profile_overrides (profile_id, preset, patch_json, custom_yaml, updated_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT(profile_id) DO UPDATE SET
	preset = excluded.preset,
	patch_json = excluded.patch_json,
	custom_yaml = excluded.custom_yaml,
	updated_at = excluded.updated_at`,
		o.ProfileID, o.Preset, o.PatchJSON, o.CustomYAML, FormatTime(o.UpdatedAt),
	)
	return err
}

// GetAppState retrieves a key/value entry from app_state.
func (s *Store) GetAppState(ctx context.Context, key string) (value string, found bool, err error) {
	err = s.reader().QueryRowContext(ctx, `SELECT value FROM app_state WHERE key = ?`, strings.TrimSpace(key)).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return value, true, nil
}

// SetAppState stores a key/value entry in app_state.
func (s *Store) SetAppState(ctx context.Context, key, value string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return errors.New("app_state key is required")
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO app_state (key, value, updated_at)
VALUES (?, ?, ?)
ON CONFLICT(key) DO UPDATE SET
	value = excluded.value,
	updated_at = excluded.updated_at`,
		key, value, FormatTime(time.Now().UTC()),
	)
	return err
}
