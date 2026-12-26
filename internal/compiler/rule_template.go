package compiler

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"starline/internal/nodes"
	"starline/internal/rulesets"
)

const (
	defaultURLTestURL       = "https://www.gstatic.com/generate_204"
	defaultURLTestInterval  = 300
	regionURLTestInterval   = 600
	defaultURLTestTolerance = 50
	nonHKURLTestTolerance   = 120
)

type regionPoolDef struct {
	bucket string
	name   string
}

var canonicalRegionPools = []regionPoolDef{
	{bucket: "HK", name: "🇭🇰 香港自动"},
	{bucket: "TW", name: "🇹🇼 台湾自动"},
	{bucket: "SG", name: "🇸🇬 新加坡自动"},
	{bucket: "JP", name: "🇯🇵 日本自动"},
	{bucket: "US", name: "🇺🇸 美国自动"},
	{bucket: "KR", name: "🇰🇷 韩国自动"},
	{bucket: "EU", name: "🇪🇺 欧洲自动"},
	{bucket: "OTHER", name: "🌐 其他地区"},
}

func templateModuleEnabled(p *bool) bool {
	if p == nil {
		return true
	}
	return *p
}

func isBuiltinProxyName(name string) bool {
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE", "GLOBAL", "RULES":
		return true
	default:
		return false
	}
}

func makeURLTestGroup(name string, members []string, interval int, tolerance int) map[string]any {
	list := make([]any, len(members))
	for i, m := range members {
		list[i] = m
	}
	return map[string]any{
		"name":      name,
		"type":      "url-test",
		"url":       defaultURLTestURL,
		"interval":  interval,
		"tolerance": tolerance,
		"lazy":      false,
		"proxies":   list,
	}
}

func makeSelectGroup(name string, members []string) map[string]any {
	dedup := dedupStrings(members)
	list := make([]any, len(dedup))
	for i, m := range dedup {
		list[i] = m
	}
	return map[string]any{
		"name":    name,
		"type":    "select",
		"proxies": list,
	}
}

func dedupStrings(items []string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, raw := range items {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func defaultSafeDNS() map[string]any {
	return map[string]any{
		"enable":        true,
		"enhanced-mode": "fake-ip",
		"fake-ip-range": "198.18.0.1/16",
		"fake-ip-filter": []any{
			"+.lan",
			"+.local",
			"localhost.ptlogin2.qq.com",
			"+.msftconnecttest.com",
			"+.msftncsi.com",
			"time.*.com",
			"ntp.*.com",
			"+.pool.ntp.org",
			"stun.*.*",
			"stun.*.*.*",
		},
		"default-nameserver": []any{"223.5.5.5", "119.29.29.29"},
		"nameserver":         []any{"https://223.5.5.5/dns-query", "https://1.12.12.12/dns-query"},
		"proxy-server-nameserver": []any{
			"https://223.5.5.5/dns-query",
			"https://1.12.12.12/dns-query",
		},
		"direct-nameserver": []any{
			"https://223.5.5.5/dns-query",
			"https://1.12.12.12/dns-query",
		},
		"nameserver-policy": map[string]any{
			"+.lan":   "system",
			"+.local": "system",
		},
	}
}

func stripDanglingDNSBinding(ns string, validGroups map[string]struct{}, validProxies map[string]struct{}) (cleaned string, danglingGrp string, changed bool) {
	idx := strings.LastIndex(ns, "#")
	if idx < 0 || idx+1 >= len(ns) {
		return ns, "", false
	}
	frag := strings.TrimSpace(ns[idx+1:])
	if frag == "" {
		return ns, "", false
	}
	grp := frag
	restParams := ""
	if amp := strings.Index(frag, "&"); amp >= 0 {
		grp = strings.TrimSpace(frag[:amp])
		restParams = strings.TrimSpace(frag[amp+1:])
	}
	// Mihomo DNS URL fragments also carry key=value options (e.g. #h3=true, #ecs=...).
	if grp == "" || strings.Contains(grp, "=") || isBuiltinProxyName(grp) {
		return ns, "", false
	}
	if _, okG := validGroups[grp]; okG {
		return ns, "", false
	}
	if _, okP := validProxies[grp]; okP {
		return ns, "", false
	}
	base := strings.TrimSpace(ns[:idx])
	if base != "" && restParams != "" {
		return base + "#" + restParams, grp, true
	}
	return base, grp, true
}

func ensureSafeDNS(doc map[string]any, validGroups map[string]struct{}, validProxies map[string]struct{}) []string {
	dnsMap, ok := asStringMap(doc["dns"])
	if !ok {
		doc["dns"] = defaultSafeDNS()
		return nil
	}
	nameservers := asStringSlice(dnsMap["nameserver"])
	if len(nameservers) == 0 {
		doc["dns"] = defaultSafeDNS()
		return nil
	}

	var warns []string
	anyChanged := false

	if en, hasEn := dnsMap["enable"].(bool); hasEn && !en {
		dnsMap["enable"] = true
		anyChanged = true
		warns = append(warns, "enabled dns.enable under starline_standard template")
	}

	for _, key := range dnsUpstreamListKeys {
		items := asStringSlice(dnsMap[key])
		if len(items) == 0 {
			continue
		}
		cleaned := make([]any, 0, len(items))
		keyChanged := false
		for _, ns := range items {
			stripped, grp, changed := stripDanglingDNSBinding(ns, validGroups, validProxies)
			if !changed {
				cleaned = append(cleaned, ns)
				continue
			}
			if stripped != "" {
				cleaned = append(cleaned, stripped)
			}
			keyChanged = true
			warns = append(warns, fmt.Sprintf("removed dangling DNS group binding #%s in dns.%s under starline_standard template", grp, key))
		}
		if keyChanged {
			anyChanged = true
			if key == "nameserver" && len(cleaned) == 0 {
				doc["dns"] = defaultSafeDNS()
				return warns
			}
			if len(cleaned) == 0 {
				delete(dnsMap, key)
			} else {
				dnsMap[key] = cleaned
			}
		}
	}

	if policyMap, ok := asStringMap(dnsMap["nameserver-policy"]); ok {
		keys := sortedMapKeys(policyMap)
		policyChanged := false
		for _, k := range keys {
			rawVal := policyMap[k]
			switch val := rawVal.(type) {
			case string:
				stripped, grp, changed := stripDanglingDNSBinding(val, validGroups, validProxies)
				if !changed {
					continue
				}
				policyChanged = true
				warns = append(warns, fmt.Sprintf("removed dangling DNS group binding #%s in dns.nameserver-policy[%s] under starline_standard template", grp, k))
				if stripped == "" {
					delete(policyMap, k)
				} else {
					policyMap[k] = stripped
				}
			case []any:
				cleaned := make([]any, 0, len(val))
				valChanged := false
				for _, elem := range val {
					s, isStr := elem.(string)
					if !isStr {
						cleaned = append(cleaned, elem)
						continue
					}
					stripped, grp, changed := stripDanglingDNSBinding(s, validGroups, validProxies)
					if !changed {
						cleaned = append(cleaned, s)
						continue
					}
					valChanged = true
					warns = append(warns, fmt.Sprintf("removed dangling DNS group binding #%s in dns.nameserver-policy[%s] under starline_standard template", grp, k))
					if stripped != "" {
						cleaned = append(cleaned, stripped)
					}
				}
				if valChanged {
					policyChanged = true
					if len(cleaned) == 0 {
						delete(policyMap, k)
					} else {
						policyMap[k] = cleaned
					}
				}
			case []string:
				cleaned := make([]any, 0, len(val))
				valChanged := false
				for _, s := range val {
					stripped, grp, changed := stripDanglingDNSBinding(s, validGroups, validProxies)
					if !changed {
						cleaned = append(cleaned, s)
						continue
					}
					valChanged = true
					warns = append(warns, fmt.Sprintf("removed dangling DNS group binding #%s in dns.nameserver-policy[%s] under starline_standard template", grp, k))
					if stripped != "" {
						cleaned = append(cleaned, stripped)
					}
				}
				if valChanged {
					policyChanged = true
					if len(cleaned) == 0 {
						delete(policyMap, k)
					} else {
						policyMap[k] = cleaned
					}
				}
			}
		}
		if policyChanged {
			anyChanged = true
			if len(policyMap) == 0 {
				delete(dnsMap, "nameserver-policy")
			} else {
				dnsMap["nameserver-policy"] = policyMap
			}
		}
	}

	if anyChanged {
		doc["dns"] = dnsMap
	}
	return warns
}

func applyStarlineStandardTemplate(doc map[string]any, patch TypedPatch) (int, []string, error) {
	var warns []string

	filterExpr := BuildExcludeFilter(patch)
	var reFilter *regexp.Regexp
	if filterExpr != "" {
		var err error
		reFilter, err = regexp.Compile(filterExpr)
		if err != nil {
			return 0, nil, fmt.Errorf("compile exclude-filter regex: %w", err)
		}
	}
	excludedProtoSet := make(map[string]struct{}, len(patch.ExcludeProtocols))
	for _, p := range patch.ExcludeProtocols {
		if v := strings.ToLower(strings.TrimSpace(p)); v != "" {
			excludedProtoSet[v] = struct{}{}
		}
	}

	type parsedProxy struct {
		name   string
		parsed nodes.ParsedNode
	}

	allProxies := make([]parsedProxy, 0)
	usableProxies := make([]parsedProxy, 0)
	excludedNames := make(map[string]struct{})
	validProxySet := make(map[string]struct{})

	if rawProxies, ok := doc["proxies"].([]any); ok {
		for _, item := range rawProxies {
			m, ok := asStringMap(item)
			if !ok {
				continue
			}
			name := strings.TrimSpace(asString(m["name"]))
			if name == "" {
				continue
			}
			validProxySet[name] = struct{}{}

			typ := strings.ToLower(strings.TrimSpace(asString(m["type"])))
			netw := strings.ToLower(strings.TrimSpace(asString(m["network"])))
			parsed := nodes.ParseNodeLabel(name, asString(m["type"]))
			if parsed.IsBuiltin || isBuiltinProxyName(name) {
				continue
			}

			pp := parsedProxy{name: name, parsed: parsed}
			allProxies = append(allProxies, pp)

			drop := false
			if parsed.IsInfoNode && !patch.DisableDefaultInfoExclude {
				drop = true
			}
			if reFilter != nil && reFilter.MatchString(name) {
				drop = true
			}
			if _, ok := excludedProtoSet[typ]; ok && typ != "" {
				drop = true
			}
			if _, ok := excludedProtoSet[netw]; ok && netw != "" {
				drop = true
			}
			if protoLow := strings.ToLower(strings.TrimSpace(parsed.Protocol)); protoLow != "" {
				if _, ok := excludedProtoSet[protoLow]; ok {
					drop = true
				}
			}

			if drop {
				excludedNames[name] = struct{}{}
				continue
			}
			usableProxies = append(usableProxies, pp)
		}
	}

	filteredCount := len(excludedNames)
	if len(allProxies) == 0 {
		if pp, ok := asStringMap(doc["proxy-providers"]); ok && len(pp) > 0 {
			return 0, nil, errors.New("starline_standard template does not support proxy-providers-only profiles; keep preserve template or add inline proxies")
		}
	}
	if len(usableProxies) == 0 && len(allProxies) > 0 {
		usableProxies = allProxies
		warns = append(warns, "filter chips excluded every proxy node; kept all original proxies to prevent empty groups")
	}

	usableNames := make([]string, 0, len(usableProxies))
	nonHKNames := make([]string, 0, len(usableProxies))
	byBucket := make(map[string][]string, len(canonicalRegionPools))
	for _, pp := range usableProxies {
		usableNames = append(usableNames, pp.name)
		bucket := nodes.RegionBucket(pp.parsed.RegionCode)
		byBucket[bucket] = append(byBucket[bucket], pp.name)
		if pp.parsed.RegionCode != "HK" && pp.parsed.RegionCode != "CN" {
			nonHKNames = append(nonHKNames, pp.name)
		}
	}

	enableAI := templateModuleEnabled(patch.EnableAI)
	enableDev := templateModuleEnabled(patch.EnableDev)
	enableStreaming := templateModuleEnabled(patch.EnableStreaming)
	enableIM := templateModuleEnabled(patch.EnableIM)
	enableAds := templateModuleEnabled(patch.EnableAdsBlock)
	enableChinaDirect := templateModuleEnabled(patch.EnableChinaDirect)

	groups := make([]any, 0, 16)
	validGroupSet := make(map[string]struct{}, 16)
	addGroup := func(g map[string]any) {
		name := asString(g["name"])
		if name != "" {
			validGroupSet[name] = struct{}{}
		}
		groups = append(groups, g)
	}

	regionPoolNames := make([]string, 0, len(canonicalRegionPools))
	nonHKRegionPoolNames := make([]string, 0, len(canonicalRegionPools))

	// Primary business select groups first (clean UI ordering).
	proxyMembers := make([]string, 0, len(usableNames)+len(canonicalRegionPools)+2)
	if len(usableNames) > 0 {
		proxyMembers = append(proxyMembers, rulesets.GroupAuto)
	}
	for _, def := range canonicalRegionPools {
		if len(byBucket[def.bucket]) == 0 {
			continue
		}
		regionPoolNames = append(regionPoolNames, def.name)
		if def.bucket != "HK" {
			nonHKRegionPoolNames = append(nonHKRegionPoolNames, def.name)
		}
	}
	proxyMembers = append(proxyMembers, regionPoolNames...)
	proxyMembers = append(proxyMembers, usableNames...)
	proxyMembers = append(proxyMembers, "DIRECT")
	addGroup(makeSelectGroup(rulesets.GroupProxy, proxyMembers))

	hasNonHKAuto := len(nonHKNames) > 0
	if enableAI {
		var aiMembers []string
		if hasNonHKAuto {
			aiMembers = append(aiMembers, rulesets.GroupNonHKAuto)
			aiMembers = append(aiMembers, nonHKRegionPoolNames...)
			aiMembers = append(aiMembers, rulesets.GroupProxy)
			aiMembers = append(aiMembers, nonHKNames...)
		} else {
			if len(usableNames) > 0 {
				aiMembers = append(aiMembers, rulesets.GroupAuto)
			}
			aiMembers = append(aiMembers, rulesets.GroupProxy)
			aiMembers = append(aiMembers, usableNames...)
		}
		addGroup(makeSelectGroup(rulesets.GroupAI, aiMembers))
	}

	if enableDev {
		devMembers := make([]string, 0, len(regionPoolNames)+4)
		if len(usableNames) > 0 {
			devMembers = append(devMembers, rulesets.GroupAuto)
		}
		if hasNonHKAuto {
			devMembers = append(devMembers, rulesets.GroupNonHKAuto)
		}
		devMembers = append(devMembers, regionPoolNames...)
		devMembers = append(devMembers, rulesets.GroupProxy, "DIRECT")
		addGroup(makeSelectGroup(rulesets.GroupDev, devMembers))
	}

	if enableStreaming {
		streamMembers := make([]string, 0, len(regionPoolNames)+2)
		streamMembers = append(streamMembers, rulesets.GroupProxy)
		streamMembers = append(streamMembers, regionPoolNames...)
		if len(usableNames) > 0 {
			streamMembers = append(streamMembers, rulesets.GroupAuto)
		}
		addGroup(makeSelectGroup(rulesets.GroupStreaming, streamMembers))
	}

	if enableIM {
		imMembers := make([]string, 0, len(regionPoolNames)+2)
		imMembers = append(imMembers, rulesets.GroupProxy)
		if len(usableNames) > 0 {
			imMembers = append(imMembers, rulesets.GroupAuto)
		}
		imMembers = append(imMembers, regionPoolNames...)
		addGroup(makeSelectGroup(rulesets.GroupIM, imMembers))
	}

	if enableAds {
		addGroup(makeSelectGroup(rulesets.GroupAds, []string{"REJECT", "DIRECT"}))
	}

	addGroup(makeSelectGroup(rulesets.GroupDirect, []string{"DIRECT", rulesets.GroupProxy}))

	fallbackMembers := []string{rulesets.GroupProxy}
	if len(usableNames) > 0 {
		fallbackMembers = append(fallbackMembers, rulesets.GroupAuto)
	}
	fallbackMembers = append(fallbackMembers, "DIRECT")
	addGroup(makeSelectGroup(rulesets.GroupFallback, fallbackMembers))

	// Auto selection groups (only created when non-empty).
	// Keep lazy: false on all url-test groups; use a longer interval on secondary
	// region pools to curb probe amplification and a higher tolerance on GroupNonHKAuto
	// to reduce cross-region IP flapping on long-lived AI streams.
	if len(usableNames) > 0 {
		addGroup(makeURLTestGroup(rulesets.GroupAuto, usableNames, defaultURLTestInterval, defaultURLTestTolerance))
	}
	if hasNonHKAuto {
		addGroup(makeURLTestGroup(rulesets.GroupNonHKAuto, nonHKNames, defaultURLTestInterval, nonHKURLTestTolerance))
	}
	for _, def := range canonicalRegionPools {
		members := byBucket[def.bucket]
		if len(members) == 0 {
			continue
		}
		addGroup(makeURLTestGroup(def.name, members, regionURLTestInterval, defaultURLTestTolerance))
	}

	doc["proxy-groups"] = groups

	// Attach active managed rule-providers filtered by enabled modules.
	activeModules := map[string]bool{
		"core":         true,
		"ai":           enableAI,
		"dev":          enableDev,
		"streaming":    enableStreaming,
		"im":           enableIM,
		"ads_block":    enableAds,
		"china_direct": enableChinaDirect,
	}
	providers := make(map[string]any)
	for _, p := range rulesets.Providers() {
		if !activeModules[p.Module] {
			continue
		}
		providers[p.ID] = map[string]any{
			"type":     "http",
			"behavior": p.Behavior,
			"format":   p.Format,
			"url":      rulesets.MetaRulesURL(patch.RulesetMirror, p.GeoPath),
			"path":     p.Path,
			"interval": p.Interval,
		}
	}
	doc["rule-providers"] = providers

	// Build clean, deduplicated rules list in strict priority order.
	rules := make([]any, 0, 64)
	seenRules := make(map[string]struct{}, 64)
	addRule := func(line string) {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			return
		}
		key := strings.ToLower(trimmed)
		if _, dup := seenRules[key]; dup {
			return
		}
		seenRules[key] = struct{}{}
		rules = append(rules, trimmed)
	}

	// 1. Private LAN direct
	addRule("RULE-SET,sl-private-domain,DIRECT")
	addRule("RULE-SET,sl-private-ip,DIRECT,no-resolve")

	// 2. Ads block
	if enableAds {
		addRule("RULE-SET,sl-ads," + rulesets.GroupAds)
	}

	// 3. AI services
	if enableAI {
		for _, d := range rulesets.AIPatchDomains() {
			addRule("DOMAIN-SUFFIX," + d + "," + rulesets.GroupAI)
		}
		addRule("RULE-SET,sl-ai," + rulesets.GroupAI)
	}

	// 4. Dev & code (if Dev disabled while AI enabled, route DevPatchDomains to GroupAI)
	if enableDev {
		for _, d := range rulesets.DevPatchDomains() {
			addRule("DOMAIN-SUFFIX," + d + "," + rulesets.GroupDev)
		}
		addRule("RULE-SET,sl-github," + rulesets.GroupDev)
		addRule("RULE-SET,sl-dev," + rulesets.GroupDev)
	} else if enableAI {
		for _, d := range rulesets.DevPatchDomains() {
			addRule("DOMAIN-SUFFIX," + d + "," + rulesets.GroupAI)
		}
	}

	// 5. Instant messaging
	if enableIM {
		addRule("RULE-SET,sl-telegram-domain," + rulesets.GroupIM)
		addRule("RULE-SET,sl-telegram-ip," + rulesets.GroupIM + ",no-resolve")
	}

	// 6. Streaming media
	if enableStreaming {
		addRule("RULE-SET,sl-youtube," + rulesets.GroupStreaming)
		addRule("RULE-SET,sl-netflix," + rulesets.GroupStreaming)
		addRule("RULE-SET,sl-disney," + rulesets.GroupStreaming)
		addRule("RULE-SET,sl-spotify," + rulesets.GroupStreaming)
	}

	// 7. China direct
	if enableChinaDirect {
		addRule("RULE-SET,sl-cn-domain," + rulesets.GroupDirect)
		addRule("RULE-SET,sl-cn-ip," + rulesets.GroupDirect + ",no-resolve")
	}

	// 8. Overseas general
	addRule("RULE-SET,sl-gfw," + rulesets.GroupProxy)

	// 9. Fallback
	addRule("MATCH," + rulesets.GroupFallback)

	doc["rules"] = rules

	// Ensure safe loop-free DNS without dangling bindings to old removed groups.
	warns = append(warns, ensureSafeDNS(doc, validGroupSet, validProxySet)...)

	return filteredCount, warns, nil
}
