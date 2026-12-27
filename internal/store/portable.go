package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"starline/internal/website"
)

// PortableProfile contains only settings scoped to a single profile. Credentials
// stay encrypted. Machine state and global settings never enter the transfer.
type PortableProfile struct {
	Profile     ProfileRecord
	Override    *ProfileOverrideRecord
	Assignments []Assignment
	Websites    map[string]WebsiteRule
}

var ErrPortableBusy = errors.New("close portable Starline before importing profiles")

func portableFile(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, errors.New("invalid portable database")
	}
	// immutable=1 deliberately ignores recovery files. Never import a snapshot
	// that might be missing committed WAL changes or need journal recovery.
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			return nil, ErrPortableBusy
		}
	}
	return info, nil
}

// Check the profile tables only. Traffic history can be large and is never read.
// octet_length counts bytes without materializing large blobs in Go.
func checkPortableBudget(ctx context.Context, db *sql.DB) error {
	remaining := int64(64 << 20)
	for _, table := range []struct {
		name, fields string
		limit        int
	}{
		{"profiles", "id name kind url_enc user_agent update_interval_min etag last_updated_at last_error upload_bytes download_bytes total_bytes expire_at active content_yaml_enc warnings_json created_at updated_at", 128},
		{"profile_overrides", "profile_id preset patch_json custom_yaml updated_at", 128},
		{"website_rules", "profile_id host group_name change_id previous_group changed_at", 4096},
		{"route_assignments", "profile_id kind target group_name change_id previous_group hosts_json previous_hosts_json changed_at", 4096},
	} {
		var physical int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_list WHERE schema='main' AND type='table' AND name=?", table.name).Scan(&physical); err != nil {
			return err
		}
		if physical != 1 {
			return errors.New("missing portable table")
		}
		fields := strings.Fields(table.fields)
		for i, f := range fields {
			fields[i] = "ifnull(octet_length(" + f + "),0)"
		}
		query := fmt.Sprintf("SELECT count(*), ifnull(sum(n),0) FROM (SELECT %s AS n FROM %s LIMIT ?)", strings.Join(fields, "+"), table.name)
		var rows int
		var size int64
		if err := db.QueryRowContext(ctx, query, table.limit+1).Scan(&rows, &size); err != nil {
			return err
		}
		if rows > table.limit || size > remaining {
			return errors.New("portable profiles exceed migration limits")
		}
		remaining -= size
	}
	return nil
}

// ReadPortableProfiles opens a closed source without running migrations,
// creating SQLite sidecars, or writing planner statistics on close.
func ReadPortableProfiles(ctx context.Context, dbPath string) ([]PortableProfile, error) {
	before, err := portableFile(dbPath)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", buildReadOnlyDSN(dbPath)+"&immutable=1&_pragma=trusted_schema(0)")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	src := &Store{db: db}
	version, err := src.schemaVersion(ctx)
	if err != nil {
		return nil, err
	}
	// Version 6 introduced route_assignments, the last table required here.
	if version < 6 || version > CurrentSchemaVersion {
		return nil, errors.New("unsupported portable schema")
	}
	if err := checkPortableBudget(ctx, db); err != nil {
		return nil, err
	}
	profiles, err := src.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]PortableProfile, 0, len(profiles))
	for _, rec := range profiles {
		if rec.ID == "" || strings.TrimSpace(rec.ID) != rec.ID || !validProfileKind(rec.Kind) {
			return nil, errors.New("invalid portable profile")
		}
		p := PortableProfile{Profile: rec}
		override, err := src.GetProfileOverride(ctx, rec.ID)
		if err == nil {
			p.Override = &override
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if p.Assignments, err = src.Assignments(ctx, rec.ID); err != nil {
			return nil, err
		}
		if p.Websites, err = src.WebsiteRules(ctx, rec.ID); err != nil {
			return nil, err
		}
		result = append(result, p)
	}
	after, err := portableFile(dbPath)
	if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return nil, ErrPortableBusy
	}
	return result, nil
}

type sqlExecer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// ImportPortableProfile inserts a fresh inactive copy. The caller provides a
// new ID. A collision or any failed child write rolls back the entire copy.
func (s *Store) ImportPortableProfile(ctx context.Context, p PortableProfile) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p.Profile.Active = false
	p.Profile.CreatedAt = time.Now().UTC()
	p.Profile.UpdatedAt = p.Profile.CreatedAt
	if err := saveProfile(ctx, tx, p.Profile, false); err != nil {
		return err
	}
	id := p.Profile.ID
	if p.Override != nil {
		ov := *p.Override
		ov.ProfileID = id
		if err := saveProfileOverride(ctx, tx, ov); err != nil {
			return err
		}
	}
	for _, a := range p.Assignments {
		if a.Group == "" {
			return errors.New("empty portable assignment")
		}
		if err := saveAssignment(ctx, tx, id, a); err != nil {
			return err
		}
	}
	for host, rule := range p.Websites {
		if host != rule.Host || !website.ValidHost(host) || rule.Group == "" {
			return errors.New("invalid portable website rule")
		}
		if err := saveWebsiteRule(ctx, tx, id, rule); err != nil {
			return err
		}
	}
	return tx.Commit()
}
