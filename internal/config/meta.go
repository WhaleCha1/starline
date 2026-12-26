package config

import (
	"fmt"
	"net/url"
	"strings"

	"starline/internal/yamlguard"
)

// ProxyGroupMeta holds strictly non-sensitive policy group metadata loaded from YAML.
type ProxyGroupMeta struct {
	Name            string   `json:"name"`
	Type            string   `json:"type"`
	Proxies         []string `json:"proxies,omitempty"`
	Use             []string `json:"use,omitempty"`
	Lazy            *bool    `json:"lazy,omitempty"`
	Filter          string   `json:"filter,omitempty"`
	ExcludeFilter   string   `json:"exclude_filter,omitempty"`
	ConfiguredFirst string   `json:"configured_first,omitempty"`
}

// ProxyNodeMeta holds strictly non-sensitive proxy node metadata loaded from YAML.
// It never contains server addresses, ports, UUIDs, or passwords.
type ProxyNodeMeta struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	DialerProxy string `json:"dialer_proxy,omitempty"`
}

// RuleProviderMeta holds strictly non-sensitive rule-provider metadata loaded from YAML.
// It never contains remote subscription URLs or auth headers.
type RuleProviderMeta struct {
	Name     string `json:"name"`
	Behavior string `json:"behavior"`
	Path     string `json:"path"`
}

// PolicyMeta is the read-only whitelist metadata extracted from a Mihomo YAML config.
type PolicyMeta struct {
	ProxyGroups   []ProxyGroupMeta            `json:"proxy_groups"`
	Proxies       []ProxyNodeMeta             `json:"proxies"`
	RuleProviders map[string]RuleProviderMeta `json:"rule_providers"`
	DNSNameserver []string                    `json:"dns_nameserver"`
	StoreSelected bool                        `json:"store_selected"`
}

type rawPolicyMeta struct {
	ProxyGroups []struct {
		Name          string   `yaml:"name"`
		Type          string   `yaml:"type"`
		Proxies       []string `yaml:"proxies"`
		Use           []string `yaml:"use"`
		Lazy          *bool    `yaml:"lazy"`
		Filter        string   `yaml:"filter"`
		ExcludeFilter string   `yaml:"exclude-filter"`
	} `yaml:"proxy-groups"`
	Proxies []struct {
		Name        string `yaml:"name"`
		Type        string `yaml:"type"`
		DialerProxy string `yaml:"dialer-proxy"`
	} `yaml:"proxies"`
	RuleProviders map[string]struct {
		Behavior string `yaml:"behavior"`
		Path     string `yaml:"path"`
	} `yaml:"rule-providers"`
	DNS struct {
		Nameserver []string `yaml:"nameserver"`
	} `yaml:"dns"`
	Profile struct {
		StoreSelected bool `yaml:"store-selected"`
	} `yaml:"profile"`
}

// LoadPolicyMeta parses only non-sensitive whitelist metadata from a Mihomo YAML config.
// UUIDs, passwords, server addresses, and subscription URLs are never decoded or retained.
func LoadPolicyMeta(path string) (PolicyMeta, error) {
	data, err := yamlguard.ReadFileLimited(path, yamlguard.DefaultMaxBytes)
	if err != nil {
		return PolicyMeta{}, fmt.Errorf("read policy meta %s: %w", path, err)
	}
	var raw rawPolicyMeta
	if err := yamlguard.UnmarshalSafe(data, &raw, yamlguard.Options{}); err != nil {
		return PolicyMeta{}, fmt.Errorf("parse policy meta %s: %w", path, err)
	}

	meta := PolicyMeta{
		ProxyGroups:   make([]ProxyGroupMeta, 0, len(raw.ProxyGroups)),
		Proxies:       make([]ProxyNodeMeta, 0, len(raw.Proxies)),
		RuleProviders: make(map[string]RuleProviderMeta, len(raw.RuleProviders)),
		DNSNameserver: append([]string(nil), raw.DNS.Nameserver...),
		StoreSelected: raw.Profile.StoreSelected,
	}
	if meta.DNSNameserver == nil {
		meta.DNSNameserver = []string{}
	}

	for _, g := range raw.ProxyGroups {
		first := ""
		if len(g.Proxies) > 0 {
			first = strings.TrimSpace(g.Proxies[0])
		}
		meta.ProxyGroups = append(meta.ProxyGroups, ProxyGroupMeta{
			Name:            g.Name,
			Type:            g.Type,
			Proxies:         append([]string(nil), g.Proxies...),
			Use:             append([]string(nil), g.Use...),
			Lazy:            g.Lazy,
			Filter:          g.Filter,
			ExcludeFilter:   g.ExcludeFilter,
			ConfiguredFirst: first,
		})
	}

	for _, p := range raw.Proxies {
		meta.Proxies = append(meta.Proxies, ProxyNodeMeta{
			Name:        p.Name,
			Type:        p.Type,
			DialerProxy: p.DialerProxy,
		})
	}

	for name, rp := range raw.RuleProviders {
		meta.RuleProviders[name] = RuleProviderMeta{
			Name:     name,
			Behavior: rp.Behavior,
			Path:     rp.Path,
		}
	}

	return meta, nil
}

// LoadRepoRules reads only the `rules:` string list from a Mihomo YAML config.
func LoadRepoRules(path string) ([]string, error) {
	data, err := yamlguard.ReadFileLimited(path, yamlguard.DefaultMaxBytes)
	if err != nil {
		return nil, fmt.Errorf("read repo rules %s: %w", path, err)
	}
	var doc struct {
		Rules []string `yaml:"rules"`
	}
	if err := yamlguard.UnmarshalSafe(data, &doc, yamlguard.Options{}); err != nil {
		return nil, fmt.Errorf("parse repo rules %s: %w", path, err)
	}
	if doc.Rules == nil {
		return []string{}, nil
	}
	return doc.Rules, nil
}

// ExtractBlacklist returns sensitive strings strictly for in-memory redaction via redact.SetBlacklist:
// clash-verge.yaml `secret`, `proxy-providers.*.url`, and `proxies.*.server`.
// Errors reading optional files are silently ignored; values must never be logged or persisted.
func ExtractBlacklist(configPath, clashVergePath string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0, 32)
	add := func(raw string) {
		v := strings.TrimSpace(raw)
		if len(v) < 4 {
			return
		}
		lower := strings.ToLower(v)
		switch lower {
		case "localhost", "127.0.0.1", "0.0.0.0", "null", "true", "false":
			return
		}
		if _, ok := seen[lower]; ok {
			return
		}
		seen[lower] = struct{}{}
		out = append(out, v)
	}

	if clashVergePath != "" {
		if secret, err := ReadClashSecret(clashVergePath); err == nil && secret != "" {
			add(secret)
		}
	}

	if configPath != "" {
		if data, err := yamlguard.ReadFileLimited(configPath, yamlguard.DefaultMaxBytes); err == nil {
			var doc struct {
				Proxies []struct {
					Server string `yaml:"server"`
				} `yaml:"proxies"`
				ProxyProviders map[string]struct {
					URL string `yaml:"url"`
				} `yaml:"proxy-providers"`
			}
			if yamlguard.UnmarshalSafe(data, &doc, yamlguard.Options{}) == nil {
				for _, p := range doc.Proxies {
					add(p.Server)
				}
				for _, pp := range doc.ProxyProviders {
					if pp.URL == "" {
						continue
					}
					add(pp.URL)
					if u, err := url.Parse(pp.URL); err == nil {
						uNoQ := *u
						uNoQ.RawQuery = ""
						uNoQ.Fragment = ""
						add(uNoQ.String())
					}
				}
			}
		}
	}

	return out
}
