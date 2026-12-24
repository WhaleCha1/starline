package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadPolicyMetaAndExtractBlacklist(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	clashPath := filepath.Join(dir, "clash.yaml")

	cfgYAML := `
profile:
  store-selected: true
dns:
  nameserver:
    - "https://dns.example/dns-query#Edge-HK"
proxies:
  - name: "exit-node-1"
    type: vless
    server: "relay-host.secret.example"
    port: 443
    uuid: "11111111-2222-3333-4444-555555555555"
    password: "node-password-xyz"
    dialer-proxy: "Relay-Chain"
proxy-providers:
  provider-a:
    type: http
    url: "https://provider.secret.example/sub?token=provider-tok-999"
proxy-groups:
  - name: "AI-Auto"
    type: fallback
    lazy: false
    exclude-filter: "4x|0.1x"
    proxies:
      - "exit-node-1"
      - "DIRECT"
rule-providers:
  ai:
    behavior: domain
    path: "./ruleset/ai.yaml"
    url: "https://rules.secret.example/ai.yaml?k=1"
rules:
  - "DOMAIN-SUFFIX,api.example.com,AI-Primary"
  - "MATCH,DIRECT"
`
	clashYAML := `
secret: "super-controller-secret-abc"
mixed-port: 7897
`
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(clashPath, []byte(clashYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	meta, err := LoadPolicyMeta(cfgPath)
	if err != nil {
		t.Fatalf("LoadPolicyMeta: %v", err)
	}
	if !meta.StoreSelected {
		t.Fatalf("expected store_selected=true")
	}
	if len(meta.ProxyGroups) != 1 || meta.ProxyGroups[0].ConfiguredFirst != "exit-node-1" {
		t.Fatalf("unexpected proxy groups: %+v", meta.ProxyGroups)
	}
	if meta.ProxyGroups[0].Lazy == nil || *meta.ProxyGroups[0].Lazy != false {
		t.Fatalf("expected explicit lazy=false, got %v", meta.ProxyGroups[0].Lazy)
	}
	if len(meta.Proxies) != 1 || meta.Proxies[0].DialerProxy != "Relay-Chain" {
		t.Fatalf("unexpected proxies: %+v", meta.Proxies)
	}
	if rp, ok := meta.RuleProviders["ai"]; !ok || rp.Behavior != "domain" || rp.Path != "./ruleset/ai.yaml" {
		t.Fatalf("unexpected rule_providers: %+v", meta.RuleProviders)
	}

	// Ensure serialized PolicyMeta never leaks secrets, passwords, UUIDs, server hosts, or URLs.
	b, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	raw := string(b)
	for _, forb := range []string{
		"11111111-2222-3333-4444-555555555555",
		"node-password-xyz",
		"relay-host.secret.example",
		"provider-tok-999",
		"rules.secret.example",
	} {
		if strings.Contains(raw, forb) {
			t.Fatalf("PolicyMeta JSON leaked %q: %s", forb, raw)
		}
	}

	rules, err := LoadRepoRules(cfgPath)
	if err != nil || len(rules) != 2 {
		t.Fatalf("LoadRepoRules: len=%d err=%v", len(rules), err)
	}

	bl := ExtractBlacklist(cfgPath, clashPath)
	joined := strings.Join(bl, "\n")
	for _, want := range []string{"super-controller-secret-abc", "relay-host.secret.example", "https://provider.secret.example/sub?token=provider-tok-999"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("ExtractBlacklist missing expected secret category %q", want)
		}
	}
}

func TestLoadProfileAndApply(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("STARLINE_TEST_ROOT", dir)

	profilePath := filepath.Join(dir, "starline.profile.yaml")
	content := `
name: sample-profile
mihomo:
  controller_url: "http://127.0.0.1:9197/"
  proxy_url: "http://127.0.0.1:7997/"
  secret_file: "%STARLINE_TEST_ROOT%/clash.yaml"
  profiles_dir: "${STARLINE_TEST_ROOT}/profiles"
config:
  repo_config_path: "./my-config.yaml"
classification:
  priority_groups: ["AI-Primary"]
  infra_groups: ["Relay-A"]
  pool_groups: ["Pool-HK"]
  relay_keywords: ["relay"]
  noise_groups: ["AdBlock"]
  noise_hosts: ["telemetry.example.com"]
long_conn_watch:
  hosts: ["api.example.com"]
  host_keywords: ["stream.example"]
  group_keywords: ["AI-"]
isolation:
  - id: ai_single_exit
    name: AI Single Exit
    groups: ["AI-Primary"]
    allowed_proxies: ["AI-Auto", "Exit-A"]
    forbidden_providers: ["provider-a"]
log_tailers:
  - name: cli
    kind: agy_cli
    dir: "./logs"
    glob: "cli-*.log"
    skip_hosts: ["telemetry.example.com"]
    default_host: "api.example.com"
ui:
  default_group: "AI-Primary"
  probe_targets: ["www.gstatic.com"]
  host_filter_chips: ["api.example.com"]
  zashboard_url: "http://127.0.0.1:9097/ui/"
`
	if err := os.WriteFile(profilePath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	p, err := LoadProfile(profilePath)
	if err != nil {
		t.Fatalf("LoadProfile: %v", err)
	}
	if p.Name != "sample-profile" {
		t.Fatalf("name=%q", p.Name)
	}
	if p.Mihomo.ControllerURL != "http://127.0.0.1:9197" {
		t.Fatalf("expected trimmed controller URL, got %q", p.Mihomo.ControllerURL)
	}
	if p.Mihomo.SecretFile != filepath.Join(dir, "clash.yaml") {
		t.Fatalf("expected expanded %%VAR%% path, got %q", p.Mihomo.SecretFile)
	}
	if p.Mihomo.ProfilesDir != filepath.Join(dir, "profiles") {
		t.Fatalf("expected expanded ${VAR} path, got %q", p.Mihomo.ProfilesDir)
	}
	if p.Config.RepoConfigPath != filepath.Join(dir, "my-config.yaml") {
		t.Fatalf("expected relative path resolved against profile dir, got %q", p.Config.RepoConfigPath)
	}
	if len(p.Isolation) != 1 || p.Isolation[0].ID != "ai_single_exit" {
		t.Fatalf("unexpected isolation: %+v", p.Isolation)
	}
	if len(p.LogTailers) != 1 || p.LogTailers[0].Dir != filepath.Join(dir, "logs") {
		t.Fatalf("unexpected log_tailers: %+v", p.LogTailers)
	}

	// Ensure ApplyProfile applies defaults without clobbering explicit overrides.
	cfg := DefaultConfig()
	cfg.MihomoURL = "http://127.0.0.1:9999"
	ApplyProfile(&cfg, p)
	if !cfg.ProfileLoaded {
		t.Fatalf("expected ProfileLoaded=true")
	}
	if cfg.MihomoURL != "http://127.0.0.1:9999" {
		t.Fatalf("explicit MihomoURL should not be overwritten, got %q", cfg.MihomoURL)
	}
	if cfg.RepoConfigPath != filepath.Join(dir, "my-config.yaml") {
		t.Fatalf("expected RepoConfigPath from profile, got %q", cfg.RepoConfigPath)
	}
	if cfg.AgyLogDir != filepath.Join(dir, "logs") {
		t.Fatalf("expected AgyLogDir from first agy_cli tailer, got %q", cfg.AgyLogDir)
	}
}
