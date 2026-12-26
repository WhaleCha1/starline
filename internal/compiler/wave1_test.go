package compiler

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"starline/internal/yamlguard"
)

func TestCompileRejectsYAMLBombs(t *testing.T) {
	var bomb strings.Builder
	bomb.WriteString("a0: &a0 [x, x]\n")
	for i := 1; i <= 25; i++ {
		fmt.Fprintf(&bomb, "a%d: &a%d [*a%d, *a%d]\n", i, i, i-1, i-1)
	}
	if _, err := Compile([]byte(bomb.String()), Options{}); !errors.Is(err, yamlguard.ErrRejected) {
		t.Fatalf("expected yamlguard.ErrRejected for base YAML bomb, got %v", err)
	}

	validBase := []byte("mixed-port: 7890\nproxies:\n  - {name: N1, type: ss, server: 1.2.3.4, port: 443}\n")
	if _, err := Compile(validBase, Options{CustomYAML: []byte(bomb.String())}); !errors.Is(err, yamlguard.ErrRejected) {
		t.Fatalf("expected yamlguard.ErrRejected for custom YAML bomb, got %v", err)
	}
}

func TestStripDanglingDNSBindingFragmentsAndBuiltins(t *testing.T) {
	groups := map[string]struct{}{"ProxyGroup": {}}
	proxies := map[string]struct{}{}

	cases := []struct {
		in      string
		wantOut string
		wantGrp string
		wantChg bool
	}{
		{"https://1.1.1.1/dns-query#h3=true", "https://1.1.1.1/dns-query#h3=true", "", false},
		{"https://1.1.1.1/dns-query#ecs=1.2.3.0/24&ecs-override=true", "https://1.1.1.1/dns-query#ecs=1.2.3.0/24&ecs-override=true", "", false},
		{"https://1.1.1.1/dns-query#RULES", "https://1.1.1.1/dns-query#RULES", "", false},
		{"https://1.1.1.1/dns-query#GLOBAL", "https://1.1.1.1/dns-query#GLOBAL", "", false},
		{"https://1.1.1.1/dns-query#ProxyGroup&h3=true", "https://1.1.1.1/dns-query#ProxyGroup&h3=true", "", false},
		{"https://1.1.1.1/dns-query#MissingGroup&h3=true", "https://1.1.1.1/dns-query#h3=true", "MissingGroup", true},
		{"https://1.1.1.1/dns-query#MissingGroup", "https://1.1.1.1/dns-query", "MissingGroup", true},
	}
	for _, tc := range cases {
		gotOut, gotGrp, gotChg := stripDanglingDNSBinding(tc.in, groups, proxies)
		if gotOut != tc.wantOut || gotGrp != tc.wantGrp || gotChg != tc.wantChg {
			t.Errorf("stripDanglingDNSBinding(%q) = (%q,%q,%v), want (%q,%q,%v)",
				tc.in, gotOut, gotGrp, gotChg, tc.wantOut, tc.wantGrp, tc.wantChg)
		}
	}
}

func TestCompileWave2GuardrailsAndTemplateSafety(t *testing.T) {
	// 1. Provider-only profile rejected under starline_standard.
	provOnly := []byte(`
proxy-providers:
  sub:
    type: http
    url: https://example.com/sub
proxy-groups:
  - { name: Proxy, type: select, use: [sub] }
`)
	if _, err := Compile(provOnly, Options{Patch: TypedPatch{RuleTemplate: RuleTemplateStarlineStandard}}); err == nil {
		t.Fatal("expected error when applying starline_standard to proxy-providers-only profile")
	}

	// 2. dns.enable: false is enabled with warning under starline_standard.
	dnsOff := []byte(`
dns:
  enable: false
  nameserver:
    - https://223.5.5.5/dns-query
proxies:
  - { name: "HK 01", type: ss, server: 1.2.3.4, port: 443 }
`)
	resDNS, err := Compile(dnsOff, Options{Patch: TypedPatch{RuleTemplate: RuleTemplateStarlineStandard}})
	if err != nil {
		t.Fatalf("compile dnsOff failed: %v", err)
	}
	if !strings.Contains(string(resDNS.YAML), "enable: true") {
		t.Fatalf("expected dns.enable forced true, got:\n%s", string(resDNS.YAML))
	}

	// 3. Mixed-case External-Controller / SECRET stripped when enforcing loopback & secret.
	mixedCase := []byte(`
External-Controller: 0.0.0.0:9090
SECRET: old-secret
proxies:
  - { name: "HK 2×", type: ss, server: 1.2.3.4, port: 443 }
  - { name: "HK 2 x", type: ss, server: 1.2.3.4, port: 443 }
  - { name: "HK 1x", type: ss, server: 1.2.3.4, port: 443 }
proxy-groups:
  - { name: Auto, type: url-test, proxies: ["HK 2×", "HK 2 x", "HK 1x"], exclude-filter: "[unclosed" }
`)
	res, err := Compile(mixedCase, Options{
		Secret: "new-secret",
		Patch:  TypedPatch{ExcludeHighRate: true},
	})
	if err != nil {
		t.Fatalf("compile mixedCase failed: %v", err)
	}
	out := string(res.YAML)
	if strings.Contains(out, "External-Controller:") || strings.Contains(out, "SECRET:") || strings.Contains(out, "0.0.0.0:9090") {
		t.Fatalf("mixed-case sensitive keys leaked:\n%s", out)
	}
	if res.FilteredCount != 2 {
		t.Fatalf("expected HK 2× and HK 2 x filtered (count=2), got %d", res.FilteredCount)
	}
	foundBadEFWarn := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "invalid exclude-filter") {
			foundBadEFWarn = true
			break
		}
	}
	if !foundBadEFWarn {
		t.Fatalf("expected warning for invalid upstream exclude-filter, got %v", res.Warnings)
	}
}

func TestCompileNormalizesMixedCaseSecretWithoutOverride(t *testing.T) {
	// Case 1: Only mixed-case SECRET present with empty opts.Secret -> canonicalized to lowercase secret.
	res1, err := Compile([]byte("SECRET: upper-secret\n"), Options{})
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	out1 := string(res1.YAML)
	if strings.Contains(out1, "SECRET:") || !strings.Contains(out1, "secret: upper-secret") {
		t.Fatalf("expected SECRET normalized to lowercase secret, got:\n%s", out1)
	}

	// Case 2: Both lowercase secret and mixed-case SECRET present -> lowercase wins, duplicate dropped.
	res2, err := Compile([]byte("secret: canon\nSECRET: shadow\n"), Options{})
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	out2 := string(res2.YAML)
	if strings.Contains(out2, "SECRET:") || strings.Contains(out2, "shadow") || !strings.Contains(out2, "secret: canon") {
		t.Fatalf("expected lowercase secret preserved and SECRET dropped, got:\n%s", out2)
	}
}
