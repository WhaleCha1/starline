package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// WebsiteRule records the current exact-host target and the previous target
// for a single change. Other hosts and raw profile overrides are independent.
type WebsiteRule struct {
	Host          string    `json:"host"`
	Group         string    `json:"group"`
	ChangeID      string    `json:"change_id"`
	PreviousGroup string    `json:"previous_group"`
	ChangedAt     time.Time `json:"changed_at"`
}

func (s *Store) migrateV5(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS website_rules (
	profile_id TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
	host TEXT NOT NULL,
	group_name TEXT NOT NULL,
	change_id TEXT NOT NULL,
	previous_group TEXT NOT NULL,
	changed_at TEXT NOT NULL,
	PRIMARY KEY (profile_id, host)
) WITHOUT ROWID;`)
	if err != nil {
		return fmt.Errorf("migrate v5 website rules: %w", err)
	}
	return nil
}

// WebsiteRules returns an editable snapshot keyed by canonical hostname.
func (s *Store) WebsiteRules(ctx context.Context, profileID string) (map[string]WebsiteRule, error) {
	rows, err := s.reader().QueryContext(ctx, `
SELECT host, group_name, change_id, previous_group, changed_at
FROM website_rules WHERE profile_id = ?`, strings.TrimSpace(profileID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	rules := make(map[string]WebsiteRule)
	for rows.Next() {
		var rule WebsiteRule
		var changedAt string
		if err := rows.Scan(&rule.Host, &rule.Group, &rule.ChangeID, &rule.PreviousGroup, &changedAt); err != nil {
			return nil, err
		}
		rule.ChangedAt, err = ParseTime(changedAt)
		if err != nil {
			return nil, fmt.Errorf("invalid website rule timestamp: %w", err)
		}
		rules[rule.Host] = rule
	}
	return rules, rows.Err()
}

// SaveWebsiteRule changes just one host. An empty group removes the rule.
func (s *Store) SaveWebsiteRule(ctx context.Context, profileID string, rule WebsiteRule) error {
	return saveWebsiteRule(ctx, s.db, profileID, rule)
}

func saveWebsiteRule(ctx context.Context, db sqlExecer, profileID string, rule WebsiteRule) error {
	profileID = strings.TrimSpace(profileID)
	rule.Host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rule.Host)), ".")
	if profileID == "" || rule.Host == "" || strings.ContainsAny(rule.Host, "/\\:@?#, \r\n\t\x00") {
		return errors.New("website rule requires a profile ID and a bare hostname")
	}
	if rule.Group == "" {
		_, err := db.ExecContext(ctx, "DELETE FROM website_rules WHERE profile_id = ? AND host = ?", profileID, rule.Host)
		return err
	}
	if rule.ChangedAt.IsZero() {
		rule.ChangedAt = time.Now().UTC()
	}
	_, err := db.ExecContext(ctx, `
INSERT INTO website_rules (profile_id, host, group_name, change_id, previous_group, changed_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(profile_id, host) DO UPDATE SET
	group_name = excluded.group_name,
	change_id = excluded.change_id,
	previous_group = excluded.previous_group,
	changed_at = excluded.changed_at`,
		profileID, rule.Host, rule.Group, rule.ChangeID, rule.PreviousGroup, FormatTime(rule.ChangedAt))
	return err
}

// WebsiteTargets extracts only the exact-host routing inputs for compilation.
func WebsiteTargets(rules map[string]WebsiteRule) map[string]string {
	targets := make(map[string]string, len(rules))
	for host, rule := range rules {
		targets[host] = rule.Group
	}
	return targets
}
