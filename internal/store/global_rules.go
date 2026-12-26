package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// ErrInvalidGlobalRule marks validation failures returned by SetGlobalRules.
var ErrInvalidGlobalRule = errors.New("invalid global rule")

const (
	// AppSettingGlobalRulesKey stores user-defined global prepend rule lines in app_settings.
	AppSettingGlobalRulesKey = "global_rules"

	maxGlobalRuleLen    = 512
	maxGlobalRulesCount = 1000
)

func containsControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// GetGlobalRules reads the persisted global rule lines from app_settings.
// Missing or empty settings return an empty non-nil slice.
func (s *Store) GetGlobalRules(ctx context.Context) ([]string, error) {
	raw, _, found, err := s.GetAppSetting(ctx, AppSettingGlobalRulesKey)
	if err != nil {
		return nil, fmt.Errorf("get global rules: %w", err)
	}
	if !found || strings.TrimSpace(raw) == "" {
		return []string{}, nil
	}

	var parsed []string
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil, fmt.Errorf("decode global rules: %w", err)
	}

	out := make([]string, 0, len(parsed))
	for _, line := range parsed {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		out = append(out, trimmed)
	}
	return out, nil
}

// SetGlobalRules cleans, validates, deduplicates, and persists global rule lines
// as a JSON string array in app_settings, returning the cleaned slice.
func (s *Store) SetGlobalRules(ctx context.Context, rules []string) ([]string, error) {
	cleaned := make([]string, 0, len(rules))
	seen := make(map[string]struct{}, len(rules))

	for i, raw := range rules {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if containsControlChar(line) {
			return nil, fmt.Errorf("%w: global rule at index %d contains control characters", ErrInvalidGlobalRule, i)
		}
		if utf8.RuneCountInString(line) > maxGlobalRuleLen {
			return nil, fmt.Errorf("%w: global rule at index %d exceeds %d characters", ErrInvalidGlobalRule, i, maxGlobalRuleLen)
		}
		key := strings.ToLower(line)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		cleaned = append(cleaned, line)
	}

	if len(cleaned) > maxGlobalRulesCount {
		return nil, fmt.Errorf("%w: global rule count %d exceeds maximum %d", ErrInvalidGlobalRule, len(cleaned), maxGlobalRulesCount)
	}

	payload, err := json.Marshal(cleaned)
	if err != nil {
		return nil, fmt.Errorf("encode global rules: %w", err)
	}
	if err := s.SetAppSetting(ctx, AppSettingGlobalRulesKey, string(payload)); err != nil {
		return nil, fmt.Errorf("save global rules: %w", err)
	}
	return cleaned, nil
}
