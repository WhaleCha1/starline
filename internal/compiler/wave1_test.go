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
