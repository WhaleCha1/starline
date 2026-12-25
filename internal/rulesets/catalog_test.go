package rulesets

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeMirrorAndMetaRulesURL(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"", MirrorJSDelivr},
		{"jsdelivr", MirrorJSDelivr},
		{" JSDelivr ", MirrorJSDelivr},
		{"github", MirrorGitHub},
		{" GitHub ", MirrorGitHub},
		{"unknown", MirrorJSDelivr},
	}
	for _, tc := range cases {
		if got := NormalizeMirror(tc.raw); got != tc.want {
			t.Errorf("NormalizeMirror(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	rel := "geosite/category-ai-!cn.mrs"
	if got, want := MetaRulesURL(MirrorJSDelivr, rel), "https://cdn.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@meta/geo/"+rel; got != want {
		t.Errorf("MetaRulesURL(jsdelivr) = %q, want %q", got, want)
	}
	if got, want := MetaRulesURL(MirrorGitHub, rel), "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/meta/geo/"+rel; got != want {
		t.Errorf("MetaRulesURL(github) = %q, want %q", got, want)
	}
	if got, want := MetaRulesURL("invalid", "/"+rel), "https://cdn.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@meta/geo/"+rel; got != want {
		t.Errorf("MetaRulesURL(invalid leading slash) = %q, want %q", got, want)
	}
}

func TestProvidersIntegrityAndSafePaths(t *testing.T) {
	providers := Providers()
	if len(providers) != 15 {
		t.Fatalf("expected 15 providers, got %d", len(providers))
	}

	seen := make(map[string]struct{}, len(providers))
	for _, p := range providers {
		if p.ID == "" || !strings.HasPrefix(p.ID, "sl-") {
			t.Errorf("invalid provider ID %q", p.ID)
		}
		if _, dup := seen[p.ID]; dup {
			t.Errorf("duplicate provider ID %q", p.ID)
		}
		seen[p.ID] = struct{}{}

		if p.Behavior != "domain" && p.Behavior != "ipcidr" {
			t.Errorf("provider %q has unexpected behavior %q", p.ID, p.Behavior)
		}
		if p.Format != "mrs" {
			t.Errorf("provider %q has unexpected format %q", p.ID, p.Format)
		}
		if p.Interval != 86400 {
			t.Errorf("provider %q has unexpected interval %d", p.ID, p.Interval)
		}
		if p.GeoPath == "" || strings.HasPrefix(p.GeoPath, "/") || strings.Contains(p.GeoPath, "..") {
			t.Errorf("provider %q has unsafe geo_path %q", p.ID, p.GeoPath)
		}
		if !strings.HasPrefix(p.Path, "./ruleset/") || !strings.HasSuffix(p.Path, ".mrs") {
			t.Errorf("provider %q path %q must be under ./ruleset/*.mrs", p.ID, p.Path)
		}
		if strings.Contains(p.Path, "..") || filepath.IsAbs(p.Path) {
			t.Errorf("provider %q has unsafe path %q", p.ID, p.Path)
		}
		if !IsManagedProviderID(p.ID) {
			t.Errorf("IsManagedProviderID(%q) returned false", p.ID)
		}
	}

	if IsManagedProviderID("custom-ai") || IsManagedProviderID("sl-nonexistent") || IsManagedProviderID("") {
		t.Errorf("IsManagedProviderID matched unmanaged ID")
	}

	// Ensure returned slice is defensive copy.
	providers[0].ID = "mutated"
	if Providers()[0].ID == "mutated" {
		t.Errorf("Providers() did not return a defensive copy")
	}
}

func TestModulesIntegrity(t *testing.T) {
	modules := Modules()
	if len(modules) != 6 {
		t.Fatalf("expected 6 modules, got %d", len(modules))
	}

	byProvider := make(map[string]ProviderSpec)
	for _, p := range Providers() {
		byProvider[p.ID] = p
	}

	wantPatchCount := map[string]int{
		"ai":  len(AIPatchDomains()),
		"dev": len(DevPatchDomains()),
	}

	seen := make(map[string]struct{}, len(modules))
	for _, m := range modules {
		if m.ID == "" {
			t.Errorf("module has empty ID")
		}
		if _, dup := seen[m.ID]; dup {
			t.Errorf("duplicate module ID %q", m.ID)
		}
		seen[m.ID] = struct{}{}

		if m.TargetGroup == "" {
			t.Errorf("module %q has empty TargetGroup", m.ID)
		}
		if len(m.Providers) == 0 {
			t.Errorf("module %q has no providers", m.ID)
		}
		for _, pid := range m.Providers {
			spec, ok := byProvider[pid]
			if !ok {
				t.Errorf("module %q references unknown provider %q", m.ID, pid)
				continue
			}
			if spec.Module != m.ID {
				t.Errorf("provider %q module %q != enclosing module %q", pid, spec.Module, m.ID)
			}
		}
		if m.BuiltinPatchCount != wantPatchCount[m.ID] {
			t.Errorf("module %q BuiltinPatchCount = %d, want %d", m.ID, m.BuiltinPatchCount, wantPatchCount[m.ID])
		}
		if !m.DefaultEnabled {
			t.Errorf("module %q expected DefaultEnabled = true", m.ID)
		}
	}

	// Ensure returned slice and nested Providers are defensive copies.
	modules[0].Providers[0] = "mutated"
	if Modules()[0].Providers[0] == "mutated" {
		t.Errorf("Modules() did not copy nested Providers slice")
	}
}

func TestPatchDomainsAndLookups(t *testing.T) {
	ai := AIPatchDomains()
	dev := DevPatchDomains()
	if len(ai) != 27 {
		t.Errorf("expected 27 AI patch domains, got %d", len(ai))
	}
	wantAI := map[string]bool{
		"ab.chatgpt.com":      false,
		"ios.chat.openai.com": false,
		"api.openai.com":      false,
	}
	for _, d := range ai {
		if _, ok := wantAI[d]; ok {
			wantAI[d] = true
		}
	}
	for d, found := range wantAI {
		if !found {
			t.Errorf("missing expected AI patch domain %q", d)
		}
	}
	if len(dev) != 7 {
		t.Errorf("expected 7 Dev patch domains, got %d", len(dev))
	}

	seen := make(map[string]struct{}, len(ai)+len(dev))
	for _, d := range append(append([]string{}, ai...), dev...) {
		if d == "" || strings.ContainsAny(d, " \t\r\n/") || strings.HasPrefix(d, ".") {
			t.Errorf("invalid patch domain %q", d)
		}
		if _, dup := seen[d]; dup {
			t.Errorf("duplicate patch domain %q", d)
		}
		seen[d] = struct{}{}
		if !IsManagedPatchDomain(d) {
			t.Errorf("IsManagedPatchDomain(%q) returned false", d)
		}
		if !IsManagedPatchDomain(" " + strings.ToUpper(d) + ". ") {
			t.Errorf("IsManagedPatchDomain normalized lookup failed for %q", d)
		}
	}

	for _, unmanaged := range []string{"", "example.com", "sub.openai.com", "google.com"} {
		if IsManagedPatchDomain(unmanaged) {
			t.Errorf("IsManagedPatchDomain(%q) returned true, want false", unmanaged)
		}
	}

	// Defensive copy checks.
	ai[0] = "mutated.example"
	if AIPatchDomains()[0] == "mutated.example" {
		t.Errorf("AIPatchDomains() did not return a defensive copy")
	}
	dev[0] = "mutated.example"
	if DevPatchDomains()[0] == "mutated.example" {
		t.Errorf("DevPatchDomains() did not return a defensive copy")
	}
}
