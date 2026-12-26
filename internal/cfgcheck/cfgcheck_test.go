package cfgcheck

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"starline/internal/config"
)

func boolPtr(b bool) *bool { return &b }

func validPolicyMeta() config.PolicyMeta {
	return config.PolicyMeta{
		DNSNameserver: []string{"https://1.1.1.1/dns-query#Edge-Pool"},
		Proxies: []config.ProxyNodeMeta{
			{Name: "Exit-Chain", Type: "vmess", DialerProxy: "Relay-Chain"},
			{Name: "Exit-Relay", Type: "vmess", DialerProxy: "Relay-Domestic"},
		},
		ProxyGroups: []config.ProxyGroupMeta{
			{Name: "AI-Primary", Type: "select", Proxies: []string{"AI-Auto", "Exit-Chain", "Exit-Relay"}},
			{Name: "AI-Auto", Type: "fallback", Lazy: boolPtr(false), Proxies: []string{"Exit-Chain", "Exit-Relay"}},
			{Name: "Relay-Domestic", Type: "select", Proxies: []string{"Relay-Dom-Auto"}},
			{Name: "Relay-Dom-Auto", Type: "fallback", Lazy: boolPtr(false), Proxies: []string{"Relay-Node-1"}},
			{Name: "Relay-Chain", Type: "select", Proxies: []string{"Relay-Chain-Auto"}},
			{Name: "Relay-Chain-Auto", Type: "fallback", Lazy: boolPtr(false), Proxies: []string{"Relay-Front-Pool"}},
			{Name: "Relay-Front-Pool", Type: "url-test", Lazy: boolPtr(false), Use: []string{"provider-a"}, ExcludeFilter: `info|4x|0\.1x`},
			{Name: "Edge-Pool", Type: "url-test", Lazy: boolPtr(false), Use: []string{"provider-a"}, ExcludeFilter: `info|4x|0\.1x`},
			{Name: "Media-Pool", Type: "url-test", Lazy: boolPtr(true), Use: []string{"provider-a"}, ExcludeFilter: `info|4x|0\.1x`},
		},
	}
}

func sampleIsolationRules() []config.IsolationRule {
	return []config.IsolationRule{
		{
			ID:                 "ai_single_exit",
			Name:               "AI Single Exit",
			Groups:             []string{"AI-Primary", "AI-Auto"},
			AllowedProxies:     []string{"AI-Auto", "Exit-Chain", "Exit-Relay"},
			ForbiddenProviders: []string{"provider-a"},
		},
	}
}

func TestEvaluateInvariants(t *testing.T) {
	okInvs := EvaluateInvariants(validPolicyMeta(), sampleIsolationRules())
	for _, inv := range okInvs {
		if inv.Status != "pass" {
			t.Fatalf("expected %s to pass, got %s: %s", inv.ID, inv.Status, inv.Message)
		}
	}

	// Break all universal + isolation invariants and assert failure.
	bad := validPolicyMeta()
	bad.DNSNameserver = []string{"https://1.1.1.1/dns-query#AI-Primary"} // depends on dialer-proxy!
	bad.ProxyGroups[1].Lazy = boolPtr(true)                              // fallback missing lazy: false
	bad.ProxyGroups[6].ExcludeFilter = ""                                // provider url-test missing exclude-filter
	bad.ProxyGroups[0].Proxies = append(bad.ProxyGroups[0].Proxies, "Edge-Pool")

	badInvs := EvaluateInvariants(bad, sampleIsolationRules())
	for _, inv := range badInvs {
		if inv.Status != "fail" {
			t.Fatalf("expected %s to fail, got %s (%s)", inv.ID, inv.Status, inv.Message)
		}
	}

	// Cycle detection in DNS graph.
	cyc := config.PolicyMeta{
		DNSNameserver: []string{"https://1.1.1.1/dns-query#LoopA"},
		ProxyGroups: []config.ProxyGroupMeta{
			{Name: "LoopA", Type: "select", Proxies: []string{"LoopB"}},
			{Name: "LoopB", Type: "select", Proxies: []string{"LoopA"}},
		},
	}
	cycInvs := EvaluateInvariants(cyc, nil)
	if cycInvs[0].ID != "dns_no_loop" || cycInvs[0].Status != "fail" || !strings.Contains(cycInvs[0].Message, "环路") {
		t.Fatalf("expected cycle failure on dns_no_loop, got %+v", cycInvs[0])
	}
}

func writeValidConfigFile(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "sample-config.yaml")
	content := `
dns:
  nameserver:
    - https://1.1.1.1/dns-query#Edge-Pool
proxies:
  - { name: Exit-Chain, type: vmess, dialer-proxy: Relay-Chain }
proxy-groups:
  - { name: AI-Primary, type: select, proxies: [AI-Auto, Exit-Chain] }
  - { name: AI-Auto, type: fallback, lazy: false, proxies: [Exit-Chain] }
  - { name: Relay-Chain, type: select, proxies: [Relay-Front-Pool] }
  - { name: Relay-Front-Pool, type: url-test, lazy: false, use: [provider-a], exclude-filter: "info|4x" }
  - { name: Edge-Pool, type: url-test, lazy: false, use: [provider-a], exclude-filter: "info|4x" }
rules:
  - MATCH,Default-Route
`
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCheckRedactionSingleflightAndCooldown(t *testing.T) {
	cfgPath := writeValidConfigFile(t)
	cfg := config.Config{
		RepoConfigPath:     cfgPath,
		MihomoExePath:      "mock-mihomo.exe",
		ValidateScriptPath: "mock-validate.py",
	}
	chk := NewChecker(cfg, nil)
	chk.SetCooldown(5 * time.Second)

	var calls atomic.Int32
	secret := "https://secret.example/sub-deadbeef0123.yaml?token=supersecret 203.0.113.55"
	chk.SetRunner(func(ctx context.Context, name string, args ...string) (string, string, error) {
		calls.Add(1)
		time.Sleep(30 * time.Millisecond)
		if name == "mock-mihomo.exe" {
			return secret, secret, errors.New(secret)
		}
		return secret + "\nPASS: 10 | WARN: 0 | FAIL: 1\n", secret, errors.New(secret)
	})

	// Fire 3 concurrent checks -> singleflight deduplicates subprocess execution.
	var wg sync.WaitGroup
	results := make([]CheckResult, 3)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], _ = chk.Check(context.Background())
		}(i)
	}
	wg.Wait()

	if calls.Load() != 2 {
		t.Fatalf("expected exactly 2 subprocess calls (mihomo + validator) under singleflight, got %d", calls.Load())
	}
	res := results[0]
	if res.MihomoSyntaxOK || res.ValidatorOK {
		t.Fatalf("expected failed checks, got %+v", res)
	}
	// Verify raw secrets never leaked into ErrorSummary.
	for _, needle := range []string{"sub-deadbeef", "supersecret", "203.0.113.55"} {
		if strings.Contains(res.ErrorSummary, needle) {
			t.Fatalf("secret leaked in CheckResult.ErrorSummary: %q", res.ErrorSummary)
		}
	}
	// Immediate second call hits cooldown.
	_, err := chk.Check(context.Background())
	var coolErr *CooldownError
	if !errors.As(err, &coolErr) {
		t.Fatalf("expected CooldownError, got %v", err)
	}
}

func TestCheckAndPublishGracefulSkipWhenUnconfigured(t *testing.T) {
	chk := NewChecker(config.Config{}, nil)
	res, err := chk.Check(context.Background())
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if res.FailCount != 0 || res.ValidatorStatus != "skipped" || res.MihomoSyntaxStatus != "skipped" {
		t.Fatalf("expected graceful skip with 0 fails, got %+v", res)
	}

	pr, pubErr := chk.Publish(context.Background(), true)
	if !errors.Is(pubErr, ErrUnsupported) || pr.OK || pr.Status != "unsupported" {
		t.Fatalf("expected graceful unsupported publish, got pr=%+v err=%v", pr, pubErr)
	}
}

func TestPublishConflictAndRedaction(t *testing.T) {
	cfgPath := writeValidConfigFile(t)
	deployScript := filepath.Join(t.TempDir(), "deploy.ps1")
	if err := os.WriteFile(deployScript, []byte("# mock"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		RepoConfigPath:     cfgPath,
		MihomoExePath:      "mock-mihomo.exe",
		ValidateScriptPath: "mock-validate.py",
		DeployScriptPath:   deployScript,
	}
	chk := NewChecker(cfg, nil)

	// Case 1: Check fails -> Publish aborts with ErrCheckFailed and never invokes pwsh.
	var pwshCalled atomic.Bool
	chk.SetRunner(func(ctx context.Context, name string, args ...string) (string, string, error) {
		if name == "pwsh" {
			pwshCalled.Store(true)
		}
		if name == "mock-mihomo.exe" {
			return "", "", errors.New("syntax err")
		}
		return "PASS: 5 | WARN: 0 | FAIL: 0\n", "", nil
	})
	if _, err := chk.Publish(context.Background(), true); !errors.Is(err, ErrCheckFailed) {
		t.Fatalf("expected ErrCheckFailed, got %v", err)
	}
	if pwshCalled.Load() {
		t.Fatalf("pwsh must NOT run when check fails")
	}

	// Case 2: Check passes, deploy fails with sensitive stderr -> zero leak.
	chk.SetRunner(func(ctx context.Context, name string, args ...string) (string, string, error) {
		switch name {
		case "mock-mihomo.exe":
			return "ok", "", nil
		case "python":
			return "PASS: 37 | WARN: 0 | FAIL: 0\n", "", nil
		case "pwsh":
			return "http://198.51.100.42:443/sub-abcdef123456.yaml", "password=hunter2 198.51.100.42", errors.New("ssh failed")
		}
		return "", "", nil
	})
	pr, err := chk.Publish(context.Background(), true)
	if err == nil || pr.OK {
		t.Fatalf("expected publish failure, got pr=%+v err=%v", pr, err)
	}
	for _, needle := range []string{"198.51.100.42", "sub-abcdef123456", "hunter2"} {
		if strings.Contains(pr.ErrorSummary, needle) || strings.Contains(err.Error(), needle) {
			t.Fatalf("secret leaked in publish failure: pr=%+v err=%v", pr, err)
		}
	}

	// Case 3: Check passes, deploy succeeds -> returns ONLY parsed HTTP/bytes/rules.
	chk.SetRunner(func(ctx context.Context, name string, args ...string) (string, string, error) {
		switch name {
		case "mock-mihomo.exe":
			return "ok", "", nil
		case "python":
			return "PASS: 37 | WARN: 0 | FAIL: 0\n", "", nil
		case "pwsh":
			return "Verified remote sub -> HTTP 200, 18432 bytes, 106 rules.\n", "", nil
		}
		return "", "", nil
	})
	pr, err = chk.Publish(context.Background(), true)
	if err != nil || !pr.OK || pr.HTTPStatus != 200 || pr.Bytes != 18432 || pr.RuleCount != 106 {
		t.Fatalf("unexpected publish success result: pr=%+v err=%v", pr, err)
	}
}

func TestEvaluateInvariantsAllDNSFieldsAndLoadBalance(t *testing.T) {
	// extraDNSUpstreams binds a load-balance group missing lazy: false and lacking exclude-filter.
	meta := config.PolicyMeta{
		DNSNameserver: []string{"https://223.5.5.5/dns-query"},
		Proxies: []config.ProxyNodeMeta{
			{Name: "Exit-Chain", Type: "vmess", DialerProxy: "Front-LB"},
		},
		ProxyGroups: []config.ProxyGroupMeta{
			{Name: "Front-LB", Type: "load-balance", Use: []string{"prov-a"}},
			{Name: "Exit-Group", Type: "select", Proxies: []string{"Exit-Chain"}},
		},
	}
	invs := EvaluateInvariantsWithDNS(meta, []string{"https://1.1.1.1/dns-query#Exit-Group"}, nil)
	byID := make(map[string]InvariantResult, len(invs))
	for _, inv := range invs {
		byID[inv.ID] = inv
	}
	if byID["dns_no_loop"].Status != "fail" {
		t.Errorf("expected dns_no_loop fail for extraDNSUpstreams -> dialer-proxy, got %+v", byID["dns_no_loop"])
	}
	if byID["cold_start_lazy"].Status != "fail" || !strings.Contains(byID["cold_start_lazy"].Message, "Front-LB") {
		t.Errorf("expected cold_start_lazy fail for load-balance Front-LB, got %+v", byID["cold_start_lazy"])
	}
	if byID["bad_node_exclusion"].Status != "fail" || !strings.Contains(byID["bad_node_exclusion"].Message, "Front-LB") {
		t.Errorf("expected bad_node_exclusion fail for load-balance Front-LB, got %+v", byID["bad_node_exclusion"])
	}

	// Empty DNSNameserver with no issues in extraDNSUpstreams stays warn.
	warnMeta := config.PolicyMeta{}
	warnInvs := EvaluateInvariantsWithDNS(warnMeta, []string{"https://223.5.5.5/dns-query"}, nil)
	if warnInvs[0].ID != "dns_no_loop" || warnInvs[0].Status != "warn" {
		t.Errorf("expected dns_no_loop warn when nameserver empty, got %+v", warnInvs[0])
	}

	// Checker.Check loads fallback, proxy-server-nameserver, direct-nameserver, and nameserver-policy from YAML.
	cfgPath := filepath.Join(t.TempDir(), "dns-extra.yaml")
	content := `
dns:
  nameserver:
    - https://223.5.5.5/dns-query
  fallback:
    - https://1.1.1.1/dns-query#FallbackLB
  direct-nameserver:
    - https://223.5.5.5/dns-query#MissingDirect
  nameserver-policy:
    "+.a.example": https://223.5.5.5/dns-query#MissingScalar
    "+.b.example":
      - https://223.5.5.5/dns-query#MissingList
proxy-groups:
  - { name: FallbackLB, type: load-balance, proxies: [NodeA] }
proxies:
  - { name: NodeA, type: ss }
rules:
  - MATCH,DIRECT
`
	if err := os.WriteFile(cfgPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	chk := NewChecker(config.Config{RepoConfigPath: cfgPath}, nil)
	res, err := chk.Check(context.Background())
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	chkByID := make(map[string]InvariantResult, len(res.Invariants))
	for _, inv := range res.Invariants {
		chkByID[inv.ID] = inv
	}
	dnsRes := chkByID["dns_no_loop"]
	if dnsRes.Status != "fail" {
		t.Fatalf("expected dns_no_loop fail, got %+v", dnsRes)
	}
	for _, needle := range []string{"MissingDirect", "MissingScalar", "MissingList"} {
		if !strings.Contains(dnsRes.Message, needle) {
			t.Errorf("dns_no_loop message missing %q: %s", needle, dnsRes.Message)
		}
	}
	lazyRes := chkByID["cold_start_lazy"]
	if lazyRes.Status != "fail" || !strings.Contains(lazyRes.Message, "FallbackLB") {
		t.Errorf("expected cold_start_lazy fail for FallbackLB, got %+v", lazyRes)
	}
}

func TestCheckMihomoDiagnosticSnippetBoundedAndRedacted(t *testing.T) {
	cfgPath := writeValidConfigFile(t)
	chk := NewChecker(config.Config{
		RepoConfigPath: cfgPath,
		MihomoExePath:  "mock-mihomo.exe",
	}, nil)
	chk.SetCooldown(0)

	longDetail := "time=\"2026-12-25\" level=error msg=\"proxy-groups[2].proxies[0] unknown node\" token=supersecret123 " + strings.Repeat("x", 600)
	chk.SetRunner(func(ctx context.Context, name string, args ...string) (string, string, error) {
		return "", longDetail, errors.New("exit status 1")
	})

	res, err := chk.Check(context.Background())
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if res.MihomoSyntaxOK || res.MihomoSyntaxStatus != "fail" {
		t.Fatalf("expected mihomo syntax fail, got %+v", res)
	}
	if !strings.Contains(res.ErrorSummary, "proxy-groups[2].proxies[0] unknown node") {
		t.Fatalf("expected diagnostic line/field preserved, got %q", res.ErrorSummary)
	}
	if strings.Contains(res.ErrorSummary, "supersecret123") {
		t.Fatalf("expected secret redacted in diagnostic snippet, got %q", res.ErrorSummary)
	}
	prefix := "mihomo syntax test failed: "
	idx := strings.Index(res.ErrorSummary, prefix)
	if idx < 0 {
		t.Fatalf("missing mihomo syntax prefix in %q", res.ErrorSummary)
	}
	snippet := res.ErrorSummary[idx+len(prefix):]
	if len(snippet) > maxMihomoSyntaxSnippet {
		t.Fatalf("snippet exceeds %d bytes: len=%d", maxMihomoSyntaxSnippet, len(snippet))
	}
}

func TestExtractDNSBoundGroupsIgnoresParamsAndAllowsBuiltins(t *testing.T) {
	got := ExtractDNSBoundGroups([]string{
		"https://1.1.1.1/dns-query#h3=true",
		"https://1.1.1.1/dns-query#ecs=1.2.3.0/24&ecs-override=true",
		"https://1.1.1.1/dns-query#ProxyGroup&h3=true",
		"https://1.1.1.1/dns-query#RULES",
		"https://1.1.1.1/dns-query#GLOBAL",
	})
	want := []string{"GLOBAL", "ProxyGroup", "RULES"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("ExtractDNSBoundGroups = %v, want %v", got, want)
	}

	meta := config.PolicyMeta{
		DNSNameserver: []string{
			"https://1.1.1.1/dns-query#h3=true",
			"https://1.1.1.1/dns-query#RULES",
			"https://1.1.1.1/dns-query#GLOBAL",
		},
	}
	invs := EvaluateInvariantsWithDNS(meta, nil, nil)
	if invs[0].ID != "dns_no_loop" || invs[0].Status != "pass" {
		t.Fatalf("expected dns_no_loop pass for DoH params and RULES/GLOBAL builtins, got %+v", invs[0])
	}
}

func TestGroupCycleAndInvalidExcludeFilter(t *testing.T) {
	meta := config.PolicyMeta{
		DNSNameserver: []string{"https://223.5.5.5/dns-query"},
		ProxyGroups: []config.ProxyGroupMeta{
			{Name: "A", Type: "select", Proxies: []string{"B"}, ExcludeFilter: "[bad"},
			{Name: "B", Type: "select", Proxies: []string{"A"}},
		},
	}
	invs := EvaluateInvariantsWithDNS(meta, nil, nil)
	byID := make(map[string]InvariantResult, len(invs))
	for _, iv := range invs {
		byID[iv.ID] = iv
	}
	if byID["group_no_loop"].Status != "fail" {
		t.Fatalf("expected group_no_loop fail for non-DNS cycle A->B->A, got %+v", byID["group_no_loop"])
	}
	if byID["bad_node_exclusion"].Status != "fail" || !strings.Contains(byID["bad_node_exclusion"].Message, "正则无效") {
		t.Fatalf("expected bad_node_exclusion fail for invalid RE2, got %+v", byID["bad_node_exclusion"])
	}
}

func TestCheckSingleflightDetach(t *testing.T) {
	synctest.Test(t, checkSingleflightDetach)
}

func checkSingleflightDetach(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "ok.yaml")
	if err := os.WriteFile(cfgPath, []byte("dns:\n  nameserver: [https://223.5.5.5/dns-query]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	chk := NewChecker(config.Config{
		MihomoExePath:  "mihomo",
		RepoConfigPath: cfgPath,
	}, nil)
	chk.SetCooldown(5 * time.Second)
	started := make(chan struct{})
	release := make(chan struct{})
	chk.SetRunner(func(ctx context.Context, name string, args ...string) (string, string, error) {
		select {
		case <-started:
		default:
			close(started)
		}
		select {
		case <-release:
			return "ok", "", nil
		case <-ctx.Done():
			return "", "", ctx.Err()
		}
	})

	ctx1, cancel1 := context.WithCancel(context.Background())
	err1Ch := make(chan error, 1)
	go func() {
		_, err := chk.Check(ctx1)
		err1Ch <- err
	}()
	<-started

	res2Ch := make(chan CheckResult, 1)
	err2Ch := make(chan error, 1)
	go func() {
		res, err := chk.Check(context.Background())
		res2Ch <- res
		err2Ch <- err
	}()

	// The runner is blocked on release. Let caller 2 join the same flight
	// before canceling caller 1, even on a single logical processor.
	synctest.Wait()
	cancel1()
	if err := <-err1Ch; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected caller 1 context.Canceled, got %v", err)
	}
	close(release)
	if err := <-err2Ch; err != nil {
		t.Fatalf("expected caller 2 to succeed despite caller 1 cancel, got %v", err)
	}
	if res := <-res2Ch; !res.MihomoSyntaxOK {
		t.Fatalf("expected caller 2 MihomoSyntaxOK=true, got %+v", res)
	}
}
