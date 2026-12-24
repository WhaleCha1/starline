package store

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func openTestGlobalRulesStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "global-rules.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestGetGlobalRulesDefaultEmptyNonNil(t *testing.T) {
	st := openTestGlobalRulesStore(t)
	ctx := context.Background()

	got, err := st.GetGlobalRules(ctx)
	if err != nil {
		t.Fatalf("GetGlobalRules: %v", err)
	}
	if got == nil {
		t.Fatalf("expected non-nil empty slice, got nil")
	}
	if len(got) != 0 {
		t.Fatalf("expected empty slice, got %v", got)
	}
}

func TestSetAndGetGlobalRulesCleanAndDedup(t *testing.T) {
	st := openTestGlobalRulesStore(t)
	ctx := context.Background()

	in := []string{
		"   ",
		"  DOMAIN-SUFFIX,Example.com,DIRECT  ",
		"",
		"domain-suffix,example.com,direct",
		"IP-CIDR,10.0.0.0/8,DIRECT,no-resolve",
		"  DOMAIN-KEYWORD,internal,DIRECT ",
		"IP-CIDR,10.0.0.0/8,DIRECT,no-resolve",
	}
	want := []string{
		"DOMAIN-SUFFIX,Example.com,DIRECT",
		"IP-CIDR,10.0.0.0/8,DIRECT,no-resolve",
		"DOMAIN-KEYWORD,internal,DIRECT",
	}

	cleaned, err := st.SetGlobalRules(ctx, in)
	if err != nil {
		t.Fatalf("SetGlobalRules: %v", err)
	}
	if !reflect.DeepEqual(cleaned, want) {
		t.Fatalf("cleaned mismatch:\n got: %v\nwant: %v", cleaned, want)
	}

	got, err := st.GetGlobalRules(ctx)
	if err != nil {
		t.Fatalf("GetGlobalRules: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("persisted mismatch:\n got: %v\nwant: %v", got, want)
	}

	// Clearing saves [] and reads back non-nil empty slice.
	empty, err := st.SetGlobalRules(ctx, []string{"", "  "})
	if err != nil {
		t.Fatalf("SetGlobalRules empty: %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty slice, got %#v", empty)
	}
	got, err = st.GetGlobalRules(ctx)
	if err != nil {
		t.Fatalf("GetGlobalRules after clear: %v", err)
	}
	if got == nil || len(got) != 0 {
		t.Fatalf("expected non-nil empty slice after clear, got %#v", got)
	}
}

func TestGetGlobalRulesTrimsAndSkipsBlankRawSetting(t *testing.T) {
	st := openTestGlobalRulesStore(t)
	ctx := context.Background()

	if err := st.SetAppSetting(ctx, AppSettingGlobalRulesKey, "   "); err != nil {
		t.Fatalf("SetAppSetting blank: %v", err)
	}
	got, err := st.GetGlobalRules(ctx)
	if err != nil {
		t.Fatalf("GetGlobalRules blank: %v", err)
	}
	if got == nil || len(got) != 0 {
		t.Fatalf("expected non-nil empty slice for blank raw setting, got %#v", got)
	}

	if err := st.SetAppSetting(ctx, AppSettingGlobalRulesKey, `["  MATCH,DIRECT  ", "", "   ", "DOMAIN,a.com,DIRECT"]`); err != nil {
		t.Fatalf("SetAppSetting JSON: %v", err)
	}
	got, err = st.GetGlobalRules(ctx)
	if err != nil {
		t.Fatalf("GetGlobalRules JSON: %v", err)
	}
	want := []string{"MATCH,DIRECT", "DOMAIN,a.com,DIRECT"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	if err := st.SetAppSetting(ctx, AppSettingGlobalRulesKey, `{invalid`); err != nil {
		t.Fatalf("SetAppSetting invalid: %v", err)
	}
	if _, err := st.GetGlobalRules(ctx); err == nil {
		t.Fatalf("expected decode error for invalid JSON")
	}
}

func TestSetGlobalRulesValidation(t *testing.T) {
	st := openTestGlobalRulesStore(t)
	ctx := context.Background()

	ctrlCases := []struct {
		name string
		line string
	}{
		{"nul", "DOMAIN,a.com\x00,DIRECT"},
		{"newline", "DOMAIN,a.com,DIRECT\nDOMAIN,b.com,DIRECT"},
		{"cr", "DOMAIN,a.com,DIRECT\rMATCH,PROXY"},
		{"tab", "DOMAIN,a.com\t,DIRECT"},
		{"unit_sep", "DOMAIN,\x1fa.com,DIRECT"},
		{"del", "DOMAIN,a.com\x7f,DIRECT"},
	}
	for _, tc := range ctrlCases {
		t.Run("ctrl_"+tc.name, func(t *testing.T) {
			if _, err := st.SetGlobalRules(ctx, []string{tc.line}); err == nil {
				t.Fatalf("expected error for control char case %q", tc.name)
			}
		})
	}

	// Exact 512 chars allowed, 513 rejected.
	ok512 := strings.Repeat("a", maxGlobalRuleLen)
	if got, err := st.SetGlobalRules(ctx, []string{ok512}); err != nil || len(got) != 1 {
		t.Fatalf("expected 512-char rule to succeed, got len=%d err=%v", len(got), err)
	}
	bad513 := strings.Repeat("a", maxGlobalRuleLen+1)
	if _, err := st.SetGlobalRules(ctx, []string{bad513}); err == nil {
		t.Fatalf("expected 513-char rule to fail")
	}

	// Exact 1000 allowed, 1001 rejected.
	rules1000 := make([]string, maxGlobalRulesCount)
	for i := range rules1000 {
		rules1000[i] = "DOMAIN,h" + strings.Repeat("0", 4) + string(rune('a'+(i%26))) + "-" + itoa(i) + ".example,DIRECT"
	}
	if got, err := st.SetGlobalRules(ctx, rules1000); err != nil || len(got) != maxGlobalRulesCount {
		t.Fatalf("expected %d rules to succeed, got len=%d err=%v", maxGlobalRulesCount, len(got), err)
	}
	rules1001 := append(append([]string{}, rules1000...), "DOMAIN,overflow.example,DIRECT")
	if _, err := st.SetGlobalRules(ctx, rules1001); err == nil {
		t.Fatalf("expected %d rules to fail", maxGlobalRulesCount+1)
	}

	// Duplicate entries that collapse within limit succeed.
	rulesDedupOK := append(append([]string{}, rules1000...), strings.ToUpper(rules1000[0]))
	if got, err := st.SetGlobalRules(ctx, rulesDedupOK); err != nil || len(got) != maxGlobalRulesCount {
		t.Fatalf("expected deduplicated %d rules to succeed, got len=%d err=%v", maxGlobalRulesCount, len(got), err)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
