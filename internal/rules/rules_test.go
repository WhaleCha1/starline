package rules

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"starline/internal/config"
)

func TestResolveSafeProviderPathRejectsTraversal(t *testing.T) {
	base := t.TempDir()
	cases := []string{
		"../secret.yaml",
		"ruleset/../../secret.yaml",
		`ruleset\..\..\secret.yaml`,
		`/etc/passwd`,
		`C:\Windows\System32\drivers\etc\hosts`,
		"",
		"..\x00.yaml",
	}
	for _, raw := range cases {
		if _, err := ResolveSafeProviderPath(base, raw); !errors.Is(err, ErrPathTraversal) {
			t.Fatalf("ResolveSafeProviderPath(%q) err=%v, want ErrPathTraversal", raw, err)
		}
	}

	okPath := filepath.Join(base, "ruleset", "ai.yaml")
	if err := os.MkdirAll(filepath.Dir(okPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(okPath, []byte("payload:\n  - api.example.com\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveSafeProviderPath(base, "./ruleset/ai.yaml")
	if err != nil {
		t.Fatalf("expected valid path, got err=%v", err)
	}
	if got == "" {
		t.Fatalf("expected non-empty resolved path")
	}

	// Ensure LoadProviders returns ErrPathTraversal without globbing unrelated files.
	m := NewMatcher(base)
	err = m.LoadProviders(map[string]config.RuleProviderMeta{
		"evil": {Name: "evil", Behavior: "domain", Path: "../evil.yaml"},
	})
	if !errors.Is(err, ErrPathTraversal) {
		t.Fatalf("LoadProviders traversal err=%v, want ErrPathTraversal", err)
	}
}

func TestSequentialMatchDowngradeToAmbiguous(t *testing.T) {
	m := NewMatcher(t.TempDir())
	m.SetProviderPayload("ai_set", "domain", []string{"+.api.example.com", "ml.example.dev"})

	liveRules := []string{
		"IP-CIDR,203.0.113.1/32,DIRECT,no-resolve",
		"AND,((NETWORK,UDP),(DST-PORT,443)),REJECT",
		"RULE-SET,missing_set,DIRECT",
		"RULE-SET,ai_set,AI-Primary",
		"MATCH,Default-Route",
	}
	res := m.Match("api.example.com", 443, "tcp", liveRules, liveRules)
	if !res.Matched || res.Proxy != "AI-Primary" || res.RuleIndex != 3 {
		t.Fatalf("unexpected match: %+v", res)
	}
	if res.Exact || res.Confidence != "ambiguous" {
		t.Fatalf("expected ambiguous downgrade due to prior un-evaluable rules, got exact=%v confidence=%q", res.Exact, res.Confidence)
	}
	if len(res.PriorSkippedRules) != 3 {
		t.Fatalf("expected 3 prior_skipped_rules, got %d (%+v)", len(res.PriorSkippedRules), res.PriorSkippedRules)
	}
	// Verify IP literal in skipped rule payload was redacted.
	if res.PriorSkippedRules[0].Payload == "203.0.113.1/32" {
		t.Fatalf("expected IP-CIDR payload to be redacted, got %q", res.PriorSkippedRules[0].Payload)
	}

	// Exact match when only evaluable rules precede the hit.
	cleanRules := []string{
		"DOMAIN,other.example.com,DIRECT",
		"DOMAIN-SUFFIX,stream.example.com,AI-Secondary",
		"IP-CIDR,203.0.113.1/32,DIRECT,no-resolve",
		"MATCH,Default-Route",
	}
	exactRes := m.Match("v1.stream.example.com", 443, "tcp", cleanRules, cleanRules)
	if !exactRes.Matched || !exactRes.Exact || exactRes.Confidence != "exact" || len(exactRes.PriorSkippedRules) != 0 {
		t.Fatalf("expected exact match before IP-CIDR, got %+v", exactRes)
	}
}

func TestLiveVsRepoRuleDiff(t *testing.T) {
	live := []string{"DOMAIN,a.com,DIRECT", "IP-CIDR,203.0.113.10/32,DIRECT,no-resolve", "MATCH,Default-Route"}
	repo := []string{"DOMAIN,a.com,DIRECT", "DOMAIN,b.com,REJECT", "MATCH,Default-Route"}
	m := NewMatcher(t.TempDir())
	res := m.Match("a.com", 443, "tcp", live, repo)
	if res.Source != "live" {
		t.Fatalf("expected default source=live, got %q", res.Source)
	}
	diff := res.LiveVsRepoRuleDiff
	if diff.InSync || diff.LiveCount != 3 || diff.RepoCount != 3 {
		t.Fatalf("unexpected diff: %+v", diff)
	}
	if len(diff.OnlyInLive) != 1 || len(diff.OnlyInRepo) != 1 {
		t.Fatalf("expected 1 only-in-live and 1 only-in-repo, got %+v", diff)
	}
	if diff.OnlyInLive[0] == "IP-CIDR,203.0.113.10/32,DIRECT" {
		t.Fatalf("expected IP redacted in diff, got %q", diff.OnlyInLive[0])
	}
}

func TestDiffRulesNormalizedLivePairsInSync(t *testing.T) {
	// Covers all 5 real Mihomo live-rendering vs YAML-config rule normalization pairs (synthetic IPs).
	live := []string{
		"AND,((DstPort,22) && (IPCIDR,203.0.113.10/32)),DIRECT",
		"IPCIDR,2001:db8::1/128,DIRECT",
		"GeoIP,lan,DIRECT",
		"AND,((Network,udp) && (DstPort,443)),REJECT",
		"GeoIP,cn,DIRECT",
		"RuleSet,private,DIRECT",
		"DomainSuffix,Example.COM,AI-Primary",
		"DstPort,445,REJECT",
		"MATCH,Default-Route",
	}
	repo := []string{
		"AND,((DST-PORT,22),(IP-CIDR,203.0.113.10/32,no-resolve)),DIRECT",
		"IP-CIDR6,2001:DB8::1/128,DIRECT,no-resolve",
		"GEOIP,LAN,DIRECT,no-resolve",
		"AND,((NETWORK,UDP),(DST-PORT,443)),REJECT",
		"GEOIP,CN,DIRECT,no-resolve",
		"RULE-SET,Private,DIRECT",
		"DOMAIN-SUFFIX,example.com,AI-Primary",
		"DST-PORT,445,REJECT",
		"MATCH,Default-Route",
	}

	diff := DiffRules(live, repo)
	if !diff.InSync {
		t.Fatalf("expected normalized live/repo rules to be in sync, got %+v", diff)
	}
	if diff.LiveCount != len(live) || diff.RepoCount != len(repo) {
		t.Fatalf("unexpected counts: %+v", diff)
	}
	if len(diff.OnlyInLive) != 0 || len(diff.OnlyInRepo) != 0 {
		t.Fatalf("expected zero diffs, got live=%v repo=%v", diff.OnlyInLive, diff.OnlyInRepo)
	}
}

func TestDiffRulesCompoundORAndNOT(t *testing.T) {
	live := []string{
		"OR,((DstPort,80) || (DstPort,443)),DIRECT",
		"NOT,((IPCIDR,203.0.113.0/24)),REJECT",
	}
	repo := []string{
		"OR,( (DST-PORT, 80) , (DST-PORT, 443) ),DIRECT",
		"NOT,((IP-CIDR,203.0.113.0/24,no-resolve)),REJECT",
	}
	diff := DiffRules(live, repo)
	if !diff.InSync {
		t.Fatalf("expected OR/NOT compound rules in sync, got %+v", diff)
	}
}

func TestLoadProvidersBinaryMRSAndMissingDistinction(t *testing.T) {
	base := t.TempDir()
	rulesetDir := filepath.Join(base, "ruleset")
	if err := os.MkdirAll(rulesetDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Existing .mrs file (zstd magic header)
	mrsPath := filepath.Join(rulesetDir, "ai.mrs")
	if err := os.WriteFile(mrsPath, []byte{0x28, 0xB5, 0x2F, 0xFD, 0x00, 0x01, 0x02}, 0o644); err != nil {
		t.Fatal(err)
	}
	// Existing binary file without .mrs extension (MRS\x01 magic)
	magicPath := filepath.Join(rulesetDir, "dev.bin")
	if err := os.WriteFile(magicPath, []byte("MRS\x01binary-payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Existing non-YAML arbitrary binary file (contains NUL byte)
	rawBinPath := filepath.Join(rulesetDir, "blob.dat")
	if err := os.WriteFile(rawBinPath, []byte{0xff, 0xfe, 0x00, 0x01, 0x02}, 0o644); err != nil {
		t.Fatal(err)
	}

	m := NewMatcher(base)
	err := m.LoadProviders(map[string]config.RuleProviderMeta{
		"sl-ai":      {Name: "sl-ai", Behavior: "domain", Path: "ruleset/ai.mrs"},
		"sl-dev":     {Name: "sl-dev", Behavior: "domain", Path: "ruleset/dev.bin"},
		"sl-blob":    {Name: "sl-blob", Behavior: "domain", Path: "ruleset/blob.dat"},
		"sl-missing": {Name: "sl-missing", Behavior: "domain", Path: "ruleset/absent.mrs"},
	})
	if err != nil {
		t.Fatalf("LoadProviders unexpected err: %v", err)
	}

	liveRules := []string{
		"RULE-SET,sl-ai,AI-Group",
		"RULE-SET,sl-dev,Dev-Group",
		"RULE-SET,sl-blob,Other-Group",
		"RULE-SET,sl-missing,Missing-Group",
		"MATCH,Fallback",
	}
	res := m.Match("example.com", 443, "tcp", liveRules, liveRules)
	if !res.Matched || res.Proxy != "Fallback" {
		t.Fatalf("expected MATCH fallback, got %+v", res)
	}
	if res.Exact || res.Confidence != "ambiguous" {
		t.Fatalf("expected ambiguous downgrade, got exact=%v confidence=%q", res.Exact, res.Confidence)
	}
	if len(res.PriorSkippedRules) != 4 {
		t.Fatalf("expected 4 prior skipped rules, got %d: %+v", len(res.PriorSkippedRules), res.PriorSkippedRules)
	}

	s0 := res.PriorSkippedRules[0]
	if !s0.UnsupportedBinary || s0.Format != "mrs" || s0.Reason != "binary .mrs ruleset requires live kernel inspection" {
		t.Errorf("sl-ai skipped rule = %+v, want unsupported_binary=true format=mrs live kernel reason", s0)
	}
	s1 := res.PriorSkippedRules[1]
	if !s1.UnsupportedBinary || s1.Format != "mrs" || s1.Reason != "binary .mrs ruleset requires live kernel inspection" {
		t.Errorf("sl-dev skipped rule = %+v, want unsupported_binary=true format=mrs live kernel reason", s1)
	}
	s2 := res.PriorSkippedRules[2]
	if !s2.UnsupportedBinary || s2.Format != "binary" {
		t.Errorf("sl-blob skipped rule = %+v, want unsupported_binary=true format=binary", s2)
	}
	s3 := res.PriorSkippedRules[3]
	if s3.UnsupportedBinary || s3.Reason != "missing rule-set file" {
		t.Errorf("sl-missing skipped rule = %+v, want unsupported_binary=false missing reason", s3)
	}
}

func TestResolveSafeProviderPathRejectsSymlinkAncestorForMissingLeaf(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	linkDir := filepath.Join(base, "ruleset")
	if err := os.Symlink(outside, linkDir); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := ResolveSafeProviderPath(base, "ruleset/does-not-exist.yaml"); !errors.Is(err, ErrPathTraversal) {
		t.Fatalf("expected ErrPathTraversal for missing leaf under escaping symlink dir, got %v", err)
	}
}

func TestParseRuleLineCompoundWithFlags(t *testing.T) {
	pr := parseRuleLine("AND,((NETWORK,UDP),(DST-PORT,443)),REJECT,no-resolve")
	if pr.ruleType != "AND" || pr.payload != "((NETWORK,UDP),(DST-PORT,443))" || pr.proxy != "REJECT" {
		t.Fatalf("unexpected parsed compound rule: %+v", pr)
	}
	pr2 := parseRuleLine("OR,((IP-CIDR,1.2.3.0/24,no-resolve),(DOMAIN,a.example)),DIRECT,src")
	if pr2.ruleType != "OR" || pr2.proxy != "DIRECT" {
		t.Fatalf("unexpected parsed OR rule: %+v", pr2)
	}
}

func TestLoadRuleSetFileRejectsYAMLBomb(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bomb.yaml")
	data := "a0: &a0 [x, x]\na1: &a1 [*a0, *a0]\na2: &a2 [*a1, *a1]\na3: &a3 [*a2, *a2]\na4: &a4 [*a3, *a3]\na5: &a5 [*a4, *a4]\na6: &a6 [*a5, *a5]\na7: &a7 [*a6, *a6]\na8: &a8 [*a7, *a7]\na9: &a9 [*a8, *a8]\na10: &a10 [*a9, *a9]\na11: &a11 [*a10, *a10]\na12: &a12 [*a11, *a11]\na13: &a13 [*a12, *a12]\na14: &a14 [*a13, *a13]\na15: &a15 [*a14, *a14]\na16: &a16 [*a15, *a15]\na17: &a17 [*a16, *a16]\na18: &a18 [*a17, *a17]\na19: &a19 [*a18, *a18]\n"
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadRuleSetFile(p, "domain"); err == nil {
		t.Fatal("expected error for YAML alias bomb in rule-set file")
	}
}
