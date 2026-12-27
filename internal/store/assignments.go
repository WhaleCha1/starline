package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"starline/internal/website"
)

// Assignment pins the reviewed domain set so catalog updates do not silently
// change a service's scope. Undo restores both the prior group and its hosts.
type Assignment struct {
	Kind          string    `json:"kind"`
	Target        string    `json:"target"`
	Group         string    `json:"group"`
	ChangeID      string    `json:"change_id"`
	PreviousGroup string    `json:"previous_group"`
	Hosts         []string  `json:"hosts"`
	PreviousHosts []string  `json:"previous_hosts"`
	ChangedAt     time.Time `json:"changed_at"`
}

func (s *Store) migrateV6(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS route_assignments (
	profile_id TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
	kind TEXT NOT NULL CHECK (kind IN ('service', 'process')),
	target TEXT NOT NULL,
	group_name TEXT NOT NULL,
	change_id TEXT NOT NULL,
	previous_group TEXT NOT NULL,
	hosts_json TEXT NOT NULL,
	previous_hosts_json TEXT NOT NULL,
	changed_at TEXT NOT NULL,
	PRIMARY KEY (profile_id, kind, target)
) WITHOUT ROWID;`)
	if err != nil {
		return fmt.Errorf("migrate v6 route assignments: %w", err)
	}
	return nil
}

// Assignments returns a stable order for previews, revision checks and lists.
func (s *Store) Assignments(ctx context.Context, profileID string) ([]Assignment, error) {
	rows, err := s.reader().QueryContext(ctx, `
SELECT kind, target, group_name, change_id, previous_group, hosts_json, previous_hosts_json, changed_at
FROM route_assignments WHERE profile_id = ? ORDER BY kind, target`, strings.TrimSpace(profileID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Assignment{}
	for rows.Next() {
		var a Assignment
		var hosts, previous []byte
		var changed string
		if err := rows.Scan(&a.Kind, &a.Target, &a.Group, &a.ChangeID, &a.PreviousGroup, &hosts, &previous, &changed); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(hosts, &a.Hosts); err != nil {
			return nil, fmt.Errorf("decode assignment hosts: %w", err)
		}
		if err := json.Unmarshal(previous, &a.PreviousHosts); err != nil {
			return nil, fmt.Errorf("decode previous assignment hosts: %w", err)
		}
		a.ChangedAt, err = ParseTime(changed)
		if err != nil {
			return nil, fmt.Errorf("invalid assignment timestamp: %w", err)
		}
		result = append(result, a)
	}
	return result, rows.Err()
}

func assignmentHosts(kind, group string, hosts []string) (string, error) {
	if (kind == "service" && group != "") != (len(hosts) > 0) {
		return "", errors.New("only service groups require a host snapshot")
	}
	if len(hosts) == 0 {
		return "[]", nil
	}
	for _, host := range hosts {
		if !website.ValidHost(host) {
			return "", errors.New("service assignment requires canonical hostnames")
		}
	}
	encoded, err := json.Marshal(hosts)
	return string(encoded), err
}

// SaveAssignment changes one target atomically. An empty group removes it.
func (s *Store) SaveAssignment(ctx context.Context, profileID string, a Assignment) error {
	return saveAssignment(ctx, s.db, profileID, a)
}

func saveAssignment(ctx context.Context, db sqlExecer, profileID string, a Assignment) error {
	profileID = strings.TrimSpace(profileID)
	switch a.Kind {
	case "process":
		a.Target = website.NormalizeProcess(a.Target)
	case "service":
		a.Target = strings.ToLower(strings.TrimSpace(a.Target))
		if strings.ContainsAny(a.Target, "/\\:?#,\r\n\t\x00") {
			return errors.New("invalid service identifier")
		}
	default:
		return errors.New("unknown assignment kind")
	}
	if profileID == "" || a.Target == "" {
		return errors.New("assignment requires a profile, kind and target name")
	}
	if a.Group == "" {
		_, err := db.ExecContext(ctx, "DELETE FROM route_assignments WHERE profile_id = ? AND kind = ? AND target = ?", profileID, a.Kind, a.Target)
		return err
	}
	hosts, err := assignmentHosts(a.Kind, a.Group, a.Hosts)
	if err != nil {
		return err
	}
	previous, err := assignmentHosts(a.Kind, a.PreviousGroup, a.PreviousHosts)
	if err != nil {
		return err
	}
	if a.ChangedAt.IsZero() {
		a.ChangedAt = time.Now().UTC()
	}
	_, err = db.ExecContext(ctx, `
INSERT INTO route_assignments (profile_id, kind, target, group_name, change_id, previous_group, hosts_json, previous_hosts_json, changed_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(profile_id, kind, target) DO UPDATE SET
	group_name = excluded.group_name,
	change_id = excluded.change_id,
	previous_group = excluded.previous_group,
	hosts_json = excluded.hosts_json,
	previous_hosts_json = excluded.previous_hosts_json,
	changed_at = excluded.changed_at`,
		profileID, a.Kind, a.Target, a.Group, a.ChangeID, a.PreviousGroup, hosts, previous, FormatTime(a.ChangedAt))
	return err
}
