package compiler

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"starline/internal/cfgcheck"
	"starline/internal/config"
	"starline/internal/website"
	"starline/internal/yamlguard"
)

const defaultControllerAddr = "127.0.0.1:9097"

// defaultInfoExcludeTerms matches generic informational / status nodes emitted by
// subscription providers without hardcoding any personal or provider-specific names.
var defaultInfoExcludeTerms = []string{
	"expire",
	"traffic",
	"remaining",
	"剩余",
	"到期",
	"流量",
	"官网",
	"重置",
}

const (
	RuleTemplatePreserve         = "preserve"
	RuleTemplateStarlineStandard = "starline_standard"
)

// NormalizeRuleTemplate canonicalizes a rule template identifier.
// Empty or unrecognized values normalize to RuleTemplatePreserve.
func NormalizeRuleTemplate(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case RuleTemplateStarlineStandard:
		return RuleTemplateStarlineStandard
	default:
		return RuleTemplatePreserve
	}
}

// TypedPatch defines structured, declarative overrides compiled without any JS engine.
type TypedPatch struct {
	MixedPort                 int      `json:"mixed_port,omitempty"`
	AllowLAN                  *bool    `json:"allow_lan,omitempty"`
	Mode                      string   `json:"mode,omitempty"`
	LogLevel                  string   `json:"log_level,omitempty"`
	IPv6                      *bool    `json:"ipv6,omitempty"`
	UnifiedDelay              *bool    `json:"unified_delay,omitempty"`
	TCPConcurrent             *bool    `json:"tcp_concurrent,omitempty"`
	KeepAliveIdle             int      `json:"keep_alive_idle,omitempty"`
	KeepAliveInterval         int      `json:"keep_alive_interval,omitempty"`
	ExcludeHighRate           bool     `json:"exclude_high_rate,omitempty"`
	ExcludeLowRate            bool     `json:"exclude_low_rate,omitempty"`
	ExcludeRegions            []string `json:"exclude_regions,omitempty"`
	ExcludeProtocols          []string `json:"exclude_protocols,omitempty"`
	ExtraExclude              []string `json:"extra_exclude,omitempty"`
	PrependRules              []string `json:"prepend_rules,omitempty"`
	FilterTargetGroups        []string `json:"filter_target_groups,omitempty"`
	DisableDefaultInfoExclude bool     `json:"disable_default_info_exclude,omitempty"`
	RuleTemplate              string   `json:"rule_template,omitempty"`       // "" | "preserve" | "starline_standard"
	EnableAI                  *bool    `json:"enable_ai,omitempty"`           // default true in starline_standard
	EnableDev                 *bool    `json:"enable_dev,omitempty"`          // default true in starline_standard
	EnableStreaming           *bool    `json:"enable_streaming,omitempty"`    // default true in starline_standard
	EnableIM                  *bool    `json:"enable_im,omitempty"`           // default true in starline_standard
	EnableAdsBlock            *bool    `json:"enable_ads_block,omitempty"`    // default true in starline_standard
	EnableChinaDirect         *bool    `json:"enable_china_direct,omitempty"` // default true in starline_standard
	RulesetMirror             string   `json:"ruleset_mirror,omitempty"`      // "" | "jsdelivr" | "github"
}

// Options controls layered declarative config compilation.
type Options struct {
	Preset             string
	Patch              TypedPatch
	GlobalPrependRules []string
	// Websites maps exact canonical hosts to policy groups in this profile.
	Websites map[string]string
	// Processes maps Windows executable basenames to groups, after exact hosts.
	Processes      map[string]string
	CustomYAML     []byte
	ControllerAddr string
	Secret         string
	Isolation      []config.IsolationRule
	// InspectRules requests an index even when there are no prepend rules.
	InspectRules bool
	// Preview requests a selective decode from the independently checked output.
	Preview *Preview `json:"-"`
}

// Preview contains unredacted rule text for the caller to truncate and redact.
// Inspection errors do not change whether the configuration itself compiles.
type Preview struct {
	ProxyGroupCount int   `yaml:"-"`
	Rules           []any `yaml:"rules"`
	DNS             struct {
		Enable bool `yaml:"enable"`
	} `yaml:"dns"`
	Sniffer struct {
		Enable bool `yaml:"enable"`
	} `yaml:"sniffer"`
	Err error `yaml:"-"`
}

// CompileResult holds compiled YAML bytes alongside warnings, invariant checks,
// and the count of distinct proxy nodes matched by generic exclusion filters.
type CompileResult struct {
	RuleTargets   RuleTargets           `json:"-"`
	YAML          []byte                `json:"-"`
	Warnings      []string              `json:"warnings,omitempty"`
	Invariants    *cfgcheck.CheckResult `json:"invariants,omitempty"`
	FilteredCount int                   `json:"filtered_count"`
}

// BuildExcludeFilter synthesizes a Go/Mihomo RE2-compatible exclude-filter regex
// from generic filter chips.
func BuildExcludeFilter(patch TypedPatch) string {
	parts := make([]string, 0, len(defaultInfoExcludeTerms)+len(patch.ExcludeRegions)+len(patch.ExcludeProtocols)+len(patch.ExtraExclude)+2)
	seen := make(map[string]struct{})
	add := func(expr string) {
		expr = strings.TrimSpace(expr)
		if expr == "" {
			return
		}
		if _, dup := seen[expr]; dup {
			return
		}
		seen[expr] = struct{}{}
		parts = append(parts, expr)
	}

	if !patch.DisableDefaultInfoExclude {
		for _, term := range defaultInfoExcludeTerms {
			quoted := regexp.QuoteMeta(term)
			if isASCII(term) {
				add(`(?i)` + quoted)
			} else {
				add(quoted)
			}
		}
	}
	if patch.ExcludeHighRate {
		// Matches >=2x multipliers (e.g. 2x, 2.5x, 3X, 10x, 2×, 2 倍) without matching 1x or 1.5x or 0.x.
		add(`(?i)(?:^|[^\d.])(?:[2-9]|[1-9]\d+)(?:\.\d+)?\s*[x×倍](?:[^\da-z]|$)`)
	}
	if patch.ExcludeLowRate {
		// Matches 0.x multipliers (e.g. 0.1x, 0.5X, 0.2×, 0.2 倍).
		add(`(?i)(?:^|[^\d.])0\.\d+\s*[x×倍](?:[^\da-z]|$)`)
	}
	for _, region := range patch.ExcludeRegions {
		if r := strings.TrimSpace(region); r != "" {
			add(regexp.QuoteMeta(r))
		}
	}
	for _, proto := range patch.ExcludeProtocols {
		if p := strings.TrimSpace(proto); p != "" {
			add(`(?i)` + regexp.QuoteMeta(p))
		}
	}
	for _, extra := range patch.ExtraExclude {
		if e := strings.TrimSpace(extra); e != "" {
			add(regexp.QuoteMeta(e))
		}
	}
	return strings.Join(parts, "|")
}

// Compile executes the strictly declarative layered compilation pipeline:
// baseYAML -> Preset Pack -> TypedPatch -> CustomYAML (deep merge by name) ->
// Safety Guardrails -> cfgcheck.EvaluateInvariants.
// No JS engine is included or executed.
func Compile(baseYAML []byte, opts Options) (CompileResult, error) {
	if len(strings.TrimSpace(string(baseYAML))) == 0 {
		return CompileResult{}, errors.New("base YAML is empty")
	}

	var doc map[string]any
	if err := yamlguard.UnmarshalSafe(baseYAML, &doc, yamlguard.Options{}); err != nil {
		return CompileResult{}, fmt.Errorf("parse base YAML: %w", err)
	}
	if doc == nil {
		return CompileResult{}, errors.New("base YAML must be a mapping document")
	}

	var warnings []string
	// Detect and refuse to execute any script fields in baseYAML.
	warnings = append(warnings, stripUnsupportedScriptFields(doc, "base")...)

	// Layer 2: Preset Pack
	preset := normalizePreset(opts.Preset)
	if preset != PresetBalanced && preset != PresetLongConn {
		return CompileResult{}, fmt.Errorf("unsupported preset %q", opts.Preset)
	}
	applyPresetPack(doc, preset)

	// Layer 2.5: Managed rule template (replaces proxy-groups, rule-providers, rules before prepends)
	var (
		filteredCount int
		tplWarns      []string
		skipGroupFilt bool
		err           error
	)
	if NormalizeRuleTemplate(opts.Patch.RuleTemplate) == RuleTemplateStarlineStandard {
		filteredCount, tplWarns, err = applyStarlineStandardTemplate(doc, opts.Patch)
		if err != nil {
			return CompileResult{}, err
		}
		warnings = append(warnings, tplWarns...)
		skipGroupFilt = true
	}

	// Layer 3: global rules > profile prepends > websites > processes > base/template.
	patch := opts.Patch
	var hosts, processes []string
	if n := len(opts.Websites) + len(opts.Processes); n > 0 {
		hosts = slices.Sorted(maps.Keys(opts.Websites))
		processes = slices.Sorted(maps.Keys(opts.Processes))
		patch.PrependRules = slices.Grow(slices.Clip(patch.PrependRules), n)
		for _, host := range hosts {
			group := opts.Websites[host]
			if !website.ValidHost(host) || !ValidWebsiteGroup(group) {
				return CompileResult{}, errors.New("invalid website host or policy group")
			}
			patch.PrependRules = append(patch.PrependRules, "DOMAIN,"+host+","+group)
		}
		for _, process := range processes {
			group := opts.Processes[process]
			if process == "" || website.NormalizeProcess(process) != process || !ValidWebsiteGroup(group) {
				return CompileResult{}, errors.New("invalid process name or policy group")
			}
			patch.PrependRules = append(patch.PrependRules, "PROCESS-NAME,"+process+","+group)
		}
	}
	patchFiltered, patchWarns, err := applyTypedPatch(doc, patch, opts.GlobalPrependRules, skipGroupFilt)
	if err != nil {
		return CompileResult{}, err
	}
	if !skipGroupFilt {
		filteredCount = patchFiltered
	}
	warnings = append(warnings, patchWarns...)

	// Layer 4: CustomYAML (deep merge by name for proxies/proxy-groups, explicit prepend-rules/append-rules)
	if len(strings.TrimSpace(string(opts.CustomYAML))) > 0 {
		var overlay map[string]any
		if err := yamlguard.UnmarshalSafe(opts.CustomYAML, &overlay, yamlguard.Options{MaxBytes: 512 << 10}); err != nil {
			return CompileResult{}, fmt.Errorf("parse custom YAML: %w", err)
		}
		if overlay != nil {
			if _, replacesRules := overlay["rules"]; replacesRules && len(hosts)+len(processes) > 0 {
				return CompileResult{}, errors.New("custom YAML replaces website or process rules; use prepend-rules or append-rules")
			}
			warnings = append(warnings, stripUnsupportedScriptFields(overlay, "custom_yaml")...)
			var overlayWarns []string
			doc, overlayWarns = applyCustomYAMLOverlay(doc, overlay)
			warnings = append(warnings, overlayWarns...)
		}
	}

	// Layer 5: Safety Guardrails
	guardWarns := applySafetyGuardrails(doc, preset, opts)
	warnings = append(warnings, guardWarns...)
	warnings = append(warnings, warnNonIntegerGRPCPingIntervals(doc)...)

	// Audit L1 (global) and L1b (profile patch) prepend rules for dangling targets (non-fatal warnings only; never mutate user rules).
	var targets RuleTargets
	if opts.InspectRules || len(opts.GlobalPrependRules) > 0 || len(patch.PrependRules) > 0 {
		targets = indexRuleTargets(doc)
	}
	if len(hosts) > 0 {
		rules, _ := doc["rules"].([]any)
		siteWarnings, err := auditWebsites(rules, targets, hosts, opts.Websites)
		if err != nil {
			return CompileResult{}, err
		}
		warnings = append(warnings, siteWarnings...)
	}
	if len(processes) > 0 {
		processWarnings, err := auditProcesses(doc, targets, processes, opts.Processes, opts.Websites)
		if err != nil {
			return CompileResult{}, err
		}
		warnings = append(warnings, processWarnings...)
	}
	warnedRules := make(map[string]struct{})
	for _, d := range targets.Audit(opts.GlobalPrependRules) {
		key := strings.TrimSpace(d.Rule)
		if _, dup := warnedRules[key]; dup {
			continue
		}
		warnedRules[key] = struct{}{}
		warnings = append(warnings, fmt.Sprintf("global rule #%d references missing target %q (suggested: %s): %s", d.Index+1, d.MissingTarget, d.SuggestedGroup, d.Rule))
	}
	for _, d := range targets.Audit(opts.Patch.PrependRules) {
		key := strings.TrimSpace(d.Rule)
		if _, dup := warnedRules[key]; dup {
			continue
		}
		warnedRules[key] = struct{}{}
		warnings = append(warnings, fmt.Sprintf("profile prepend rule #%d references missing target %q (suggested: %s): %s", d.Index+1, d.MissingTarget, d.SuggestedGroup, d.Rule))
	}

	// Encode final YAML
	outBytes, err := yaml.Marshal(doc)
	if err != nil {
		return CompileResult{}, fmt.Errorf("marshal compiled YAML: %w", err)
	}

	// Layer 6: Universal & isolation invariant checks via cfgcheck.EvaluateInvariantsWithDNS
	meta, err := parsePolicyMetaBytes(outBytes, opts.Preview)
	if err != nil {
		return CompileResult{}, fmt.Errorf("parse compiled policy metadata: %w", err)
	}
	invs := cfgcheck.EvaluateInvariantsWithDNS(meta, extractDNSNameservers(doc), opts.Isolation)
	checkRes := &cfgcheck.CheckResult{
		CheckedAt:          time.Now().UTC().Format(time.RFC3339),
		MihomoSyntaxStatus: "skipped",
		ValidatorStatus:    "skipped",
		Invariants:         invs,
	}
	for _, inv := range invs {
		switch inv.Status {
		case "pass":
			checkRes.PassCount++
		case "warn":
			checkRes.WarnCount++
		case "fail":
			checkRes.FailCount++
			warnings = append(warnings, fmt.Sprintf("invariant %s failed: %s", inv.ID, inv.Message))
		}
	}

	return CompileResult{
		RuleTargets:   targets,
		YAML:          outBytes,
		Warnings:      warnings,
		Invariants:    checkRes,
		FilteredCount: filteredCount,
	}, nil
}

func stripUnsupportedScriptFields(doc map[string]any, source string) []string {
	var warns []string
	for k := range doc {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "script" || lk == "scripts" {
			delete(doc, k)
			warns = append(warns, fmt.Sprintf("%s contains unsupported %q field; removed without execution", source, k))
		}
	}
	return warns
}

func applyTypedPatch(doc map[string]any, patch TypedPatch, globalPrependRules []string, skipGroupFilter bool) (int, []string, error) {
	var warns []string
	if patch.MixedPort > 0 {
		if patch.MixedPort > 65535 {
			return 0, nil, fmt.Errorf("invalid mixed_port %d", patch.MixedPort)
		}
		doc["mixed-port"] = patch.MixedPort
	}
	if patch.AllowLAN != nil {
		doc["allow-lan"] = *patch.AllowLAN
	}
	if mode := strings.ToLower(strings.TrimSpace(patch.Mode)); mode != "" {
		switch mode {
		case "rule", "global", "direct":
			doc["mode"] = mode
		default:
			return 0, nil, fmt.Errorf("invalid mode %q (expected rule, global, or direct)", patch.Mode)
		}
	}
	if lvl := strings.ToLower(strings.TrimSpace(patch.LogLevel)); lvl != "" {
		doc["log-level"] = lvl
	}
	if patch.IPv6 != nil {
		doc["ipv6"] = *patch.IPv6
	}
	if patch.UnifiedDelay != nil {
		doc["unified-delay"] = *patch.UnifiedDelay
	}
	if patch.TCPConcurrent != nil {
		doc["tcp-concurrent"] = *patch.TCPConcurrent
	}
	if patch.KeepAliveIdle > 0 {
		doc["keep-alive-idle"] = patch.KeepAliveIdle
	}
	if patch.KeepAliveInterval > 0 {
		doc["keep-alive-interval"] = patch.KeepAliveInterval
	}

	if len(globalPrependRules) > 0 || len(patch.PrependRules) > 0 {
		existingRules := asStringSlice(doc["rules"])
		merged := make([]any, 0, len(globalPrependRules)+len(patch.PrependRules)+len(existingRules))
		for _, r := range globalPrependRules {
			if s := strings.TrimSpace(r); s != "" {
				merged = append(merged, s)
			}
		}
		for _, r := range patch.PrependRules {
			if s := strings.TrimSpace(r); s != "" {
				merged = append(merged, s)
			}
		}
		for _, r := range existingRules {
			merged = append(merged, r)
		}
		doc["rules"] = merged
	}

	if skipGroupFilter {
		return 0, warns, nil
	}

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

	// Build lookup of excluded top-level proxy names and count distinct matches.
	matchedNodes := make(map[string]struct{})
	if proxies, ok := doc["proxies"].([]any); ok {
		for _, item := range proxies {
			m, ok := asStringMap(item)
			if !ok {
				continue
			}
			name := asString(m["name"])
			typ := strings.ToLower(strings.TrimSpace(asString(m["type"])))
			netw := strings.ToLower(strings.TrimSpace(asString(m["network"])))
			hit := false
			if reFilter != nil && reFilter.MatchString(name) {
				hit = true
			}
			if _, ok := excludedProtoSet[typ]; ok && typ != "" {
				hit = true
			}
			if _, ok := excludedProtoSet[netw]; ok && netw != "" {
				hit = true
			}
			if hit && name != "" {
				matchedNodes[name] = struct{}{}
			}
		}
	}

	targetSet := make(map[string]struct{}, len(patch.FilterTargetGroups))
	for _, g := range patch.FilterTargetGroups {
		if v := strings.TrimSpace(g); v != "" {
			targetSet[v] = struct{}{}
		}
	}

	if groups, ok := doc["proxy-groups"].([]any); ok && (filterExpr != "" || len(matchedNodes) > 0) {
		for i, item := range groups {
			g, ok := asStringMap(item)
			if !ok {
				continue
			}
			gName := asString(g["name"])
			gType := asString(g["type"])
			if len(targetSet) > 0 {
				if _, targeted := targetSet[gName]; !targeted {
					continue
				}
			} else if !cfgcheck.IsAutoGroupType(gType) {
				continue
			}

			// Merge exclude-filter on provider-backed or any targeted auto group.
			if filterExpr != "" {
				existing := strings.TrimSpace(asString(g["exclude-filter"]))
				merged := mergeRegexTerms(existing, filterExpr)
				if existing != "" {
					if _, rerr := regexp.Compile(merged); rerr != nil {
						warns = append(warns, fmt.Sprintf("group %q has invalid exclude-filter regex %q; replaced with generated filter", gName, existing))
						merged = filterExpr
					}
				}
				g["exclude-filter"] = merged
			}

			// Filter matching inline proxies while refusing to leave a group empty.
			if len(matchedNodes) > 0 {
				if members, hasProxies := g["proxies"].([]any); hasProxies && len(members) > 0 {
					kept := make([]any, 0, len(members))
					for _, rawM := range members {
						mName := asString(rawM)
						if _, drop := matchedNodes[mName]; drop {
							continue
						}
						kept = append(kept, rawM)
					}
					if len(kept) == 0 && len(asStringSlice(g["use"])) == 0 {
						warns = append(warns, fmt.Sprintf("filter chips would empty group %q; kept original members", gName))
					} else {
						g["proxies"] = kept
					}
				}
			}
			groups[i] = g
		}
		doc["proxy-groups"] = groups
	}

	return len(matchedNodes), warns, nil
}

func findKeyCI(m map[string]any, target string) (any, bool) {
	if m == nil {
		return nil, false
	}
	if v, ok := m[target]; ok {
		return v, true
	}
	for k, v := range m {
		if strings.EqualFold(strings.TrimSpace(k), target) {
			return v, true
		}
	}
	return nil, false
}

func deleteKeyCI(m map[string]any, target string) {
	for k := range m {
		if strings.EqualFold(strings.TrimSpace(k), target) {
			delete(m, k)
		}
	}
}

func applySafetyGuardrails(doc map[string]any, preset string, opts Options) []string {
	var warns []string

	// A subscription or override may supply adapter options, but only an
	// explicit service operation may turn on system-wide traffic capture.
	if raw, ok := findKeyCI(doc, "tun"); ok {
		if tun, ok := asStringMap(raw); ok {
			deleteKeyCI(doc, "tun")
			doc["tun"] = tun
			if enabled, found := findKeyCI(tun, "enable"); found {
				deleteKeyCI(tun, "enable")
				tun["enable"] = false
				if enabled != false {
					warns = append(warns, "ignored profile tun.enable; enable TUN separately in Starline")
				}
			}
		}
	}

	// 1. Force loopback external-controller and remove mixed-case duplicates.
	requestedCtrl := strings.TrimSpace(opts.ControllerAddr)
	if requestedCtrl == "" {
		if rawCtrl, ok := findKeyCI(doc, "external-controller"); ok {
			requestedCtrl = strings.TrimSpace(asString(rawCtrl))
		}
	}
	deleteKeyCI(doc, "external-controller")
	safeCtrl, modified := ensureLoopbackController(requestedCtrl)
	doc["external-controller"] = safeCtrl
	if modified {
		if requestedCtrl == "" {
			// Defaulting empty controller is normal; no warning needed.
		} else {
			warns = append(warns, fmt.Sprintf("external-controller rewritten to loopback %s for safety", safeCtrl))
		}
	}

	// 2. Inject secret when provided, and always remove mixed-case duplicates.
	if strings.TrimSpace(opts.Secret) != "" {
		deleteKeyCI(doc, "secret")
		doc["secret"] = opts.Secret
	} else if rawSec, hasSec := findKeyCI(doc, "secret"); hasSec {
		hasMixedCase := false
		for k := range doc {
			if k != "secret" && strings.EqualFold(strings.TrimSpace(k), "secret") {
				hasMixedCase = true
				break
			}
		}
		deleteKeyCI(doc, "secret")
		doc["secret"] = rawSec
		if hasMixedCase {
			warns = append(warns, "normalized mixed-case secret key to canonical \"secret\"")
		}
	}

	// 3. Strip direct self-loops in proxy dialer-proxy and proxy-groups.
	if proxies, ok := doc["proxies"].([]any); ok {
		for i, item := range proxies {
			p, ok := asStringMap(item)
			if !ok {
				continue
			}
			name := strings.TrimSpace(asString(p["name"]))
			dp := strings.TrimSpace(asString(p["dialer-proxy"]))
			if name != "" && dp == name {
				delete(p, "dialer-proxy")
				proxies[i] = p
				warns = append(warns, fmt.Sprintf("removed self-referencing dialer-proxy on node %q", name))
			}
		}
		doc["proxies"] = proxies
	}

	groupsByName := make(map[string]map[string]any)
	if groups, ok := doc["proxy-groups"].([]any); ok {
		for i, item := range groups {
			g, ok := asStringMap(item)
			if !ok {
				continue
			}
			gName := strings.TrimSpace(asString(g["name"]))
			if members, has := g["proxies"].([]any); has {
				cleaned := make([]any, 0, len(members))
				removed := false
				for _, rawM := range members {
					if gName != "" && strings.TrimSpace(asString(rawM)) == gName {
						removed = true
						continue
					}
					cleaned = append(cleaned, rawM)
				}
				if removed {
					g["proxies"] = cleaned
					warns = append(warns, fmt.Sprintf("removed self-referencing member from proxy-group %q", gName))
				}
			}
			groups[i] = g
			if gName != "" {
				groupsByName[gName] = g
			}
		}
		doc["proxy-groups"] = groups
	}

	// 4. Force lazy: false on transitive closure of DNS #<group> and dialer-proxy targets
	//    (and all fallback groups; long_conn already forced all auto groups).
	dnsGroups := cfgcheck.ExtractDNSBoundGroups(extractDNSNameservers(doc))
	dialerTargets := make(map[string]struct{})
	if proxies, ok := doc["proxies"].([]any); ok {
		for _, item := range proxies {
			if p, ok := asStringMap(item); ok {
				if dp := strings.TrimSpace(asString(p["dialer-proxy"])); dp != "" {
					dialerTargets[dp] = struct{}{}
				}
			}
		}
	}

	markLazyFalse := func(start string) {
		queue := []string{start}
		seen := make(map[string]bool)
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			if seen[cur] {
				continue
			}
			seen[cur] = true
			g, ok := groupsByName[cur]
			if !ok {
				continue
			}
			if cfgcheck.IsAutoGroupType(asString(g["type"])) {
				g["lazy"] = false
			}
			for _, m := range asStringSlice(g["proxies"]) {
				if _, isGrp := groupsByName[m]; isGrp {
					queue = append(queue, m)
				}
			}
		}
	}
	for _, grp := range dnsGroups {
		markLazyFalse(grp)
	}
	for grp := range dialerTargets {
		markLazyFalse(grp)
	}
	if groups, ok := doc["proxy-groups"].([]any); ok {
		for _, item := range groups {
			if g, ok := asStringMap(item); ok {
				if strings.EqualFold(asString(g["type"]), "fallback") || (preset == PresetLongConn && cfgcheck.IsAutoGroupType(asString(g["type"]))) {
					g["lazy"] = false
				}
			}
		}
	}

	return warns
}

func ensureLoopbackController(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultControllerAddr, true
	}
	host, port, err := net.SplitHostPort(raw)
	if err != nil {
		return defaultControllerAddr, true
	}
	if strings.TrimSpace(port) == "" {
		port = "9097"
	}
	h := strings.TrimSpace(host)
	if h == "" {
		return net.JoinHostPort("127.0.0.1", port), true
	}
	if strings.EqualFold(h, "localhost") {
		return net.JoinHostPort("localhost", port), false
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		addr = addr.Unmap().WithZone("")
		if addr.IsLoopback() {
			return net.JoinHostPort(addr.String(), port), false
		}
	}
	return net.JoinHostPort("127.0.0.1", port), true
}

func extractCustomRuleList(overlay map[string]any, key string) ([]string, []string) {
	raw, exists := overlay[key]
	if !exists {
		return nil, nil
	}
	delete(overlay, key)
	if raw == nil {
		return nil, nil
	}
	var out []string
	var warns []string
	switch v := raw.(type) {
	case []string:
		for _, item := range v {
			if s := strings.TrimSpace(item); s != "" {
				out = append(out, s)
			}
		}
	case []any:
		for i, item := range v {
			s, ok := item.(string)
			if !ok {
				warns = append(warns, fmt.Sprintf("custom_yaml %q entry #%d is not a string; ignored", key, i+1))
				continue
			}
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				out = append(out, trimmed)
			}
		}
	default:
		warns = append(warns, fmt.Sprintf("custom_yaml %q must be a list of strings; ignored", key))
	}
	return out, warns
}

func applyCustomYAMLOverlay(base, overlay map[string]any) (map[string]any, []string) {
	var warns []string
	cleanOverlay := cloneMap(overlay)
	prepend, prependWarns := extractCustomRuleList(cleanOverlay, "prepend-rules")
	warns = append(warns, prependWarns...)
	appendRules, appendWarns := extractCustomRuleList(cleanOverlay, "append-rules")
	warns = append(warns, appendWarns...)

	if _, hasBareRules := cleanOverlay["rules"]; hasBareRules {
		prevCount := len(asStringSlice(base["rules"]))
		if prevCount > 0 {
			warns = append(warns, fmt.Sprintf("custom_yaml contains top-level \"rules:\" which replaces the entire compiled rule stack (%d existing rules overwritten); prefer \"prepend-rules\" or \"append-rules\" instead", prevCount))
		} else {
			warns = append(warns, "custom_yaml contains top-level \"rules:\" which replaces the entire compiled rule stack; prefer \"prepend-rules\" or \"append-rules\" instead")
		}
	}

	out := deepMergeTopLevel(base, cleanOverlay)
	if len(prepend) > 0 || len(appendRules) > 0 {
		existing := asStringSlice(out["rules"])
		matchIdx := -1
		if len(appendRules) > 0 {
			for i, r := range existing {
				if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(r)), "MATCH,") {
					matchIdx = i
					warns = append(warns, "custom_yaml \"append-rules\" inserted before existing MATCH rule so they remain reachable")
					break
				}
			}
		}
		merged := make([]any, 0, len(prepend)+len(existing)+len(appendRules))
		for _, r := range prepend {
			merged = append(merged, r)
		}
		if matchIdx >= 0 {
			for _, r := range existing[:matchIdx] {
				merged = append(merged, r)
			}
			for _, r := range appendRules {
				merged = append(merged, r)
			}
			for _, r := range existing[matchIdx:] {
				merged = append(merged, r)
			}
		} else {
			for _, r := range existing {
				merged = append(merged, r)
			}
			for _, r := range appendRules {
				merged = append(merged, r)
			}
		}
		out["rules"] = merged
	}
	return out, warns
}

func deepMergeTopLevel(base, overlay map[string]any) map[string]any {
	out := cloneMap(base)
	for k, v := range overlay {
		if k == "proxies" || k == "proxy-groups" {
			baseList, okB := out[k].([]any)
			overList, okO := v.([]any)
			if okB && okO {
				out[k] = mergeSliceByName(baseList, overList)
				continue
			}
		}
		if bMap, okB := asStringMap(out[k]); okB {
			if oMap, okO := asStringMap(v); okO {
				out[k] = deepMergeMaps(bMap, oMap)
				continue
			}
		}
		out[k] = deepClone(v)
	}
	return out
}

func deepMergeMaps(base, overlay map[string]any) map[string]any {
	out := cloneMap(base)
	for k, v := range overlay {
		if bMap, okB := asStringMap(out[k]); okB {
			if oMap, okO := asStringMap(v); okO {
				out[k] = deepMergeMaps(bMap, oMap)
				continue
			}
		}
		out[k] = deepClone(v)
	}
	return out
}

func mergeSliceByName(base, overlay []any) []any {
	out := make([]any, 0, len(base)+len(overlay))
	idxByName := make(map[string]int, len(base))
	for _, item := range base {
		cloned := deepClone(item)
		if m, ok := asStringMap(cloned); ok {
			if name := strings.TrimSpace(asString(m["name"])); name != "" {
				idxByName[name] = len(out)
			}
		}
		out = append(out, cloned)
	}
	for _, item := range overlay {
		m, ok := asStringMap(item)
		if !ok {
			out = append(out, deepClone(item))
			continue
		}
		name := strings.TrimSpace(asString(m["name"]))
		if name != "" {
			if idx, exists := idxByName[name]; exists {
				if baseM, okB := asStringMap(out[idx]); okB {
					out[idx] = deepMergeMaps(baseM, m)
					continue
				}
			}
			idxByName[name] = len(out)
		}
		out = append(out, deepClone(item))
	}
	return out
}

func cloneMap(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = deepClone(v)
	}
	return out
}

func deepClone(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return cloneMap(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = deepClone(item)
		}
		return out
	default:
		return v
	}
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func splitTopLevelAlt(expr string) []string {
	var parts []string
	depth := 0
	inClass := false
	escaped := false
	start := 0
	for i := 0; i < len(expr); i++ {
		c := expr[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if inClass {
			if c == ']' {
				inClass = false
			}
			continue
		}
		switch c {
		case '[':
			inClass = true
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case '|':
			if depth == 0 {
				parts = append(parts, expr[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, expr[start:])
	return parts
}

func mergeRegexTerms(existing, added string) string {
	existing = strings.TrimSpace(existing)
	added = strings.TrimSpace(added)
	if existing == "" {
		return added
	}
	if added == "" {
		return existing
	}
	seen := make(map[string]struct{})
	var out []string
	for _, part := range append(splitTopLevelAlt(existing), splitTopLevelAlt(added)...) {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return strings.Join(out, "|")
}

func parsePolicyMetaBytes(data []byte, preview *Preview) (config.PolicyMeta, error) {
	var raw struct {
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
	root, err := yamlguard.ParseNodeSafe(data, yamlguard.Options{})
	if err != nil {
		return config.PolicyMeta{}, err
	}
	if err := root.Decode(&raw); err != nil {
		return config.PolicyMeta{}, err
	}
	if preview != nil {
		*preview = Preview{ProxyGroupCount: len(raw.ProxyGroups)}
		preview.Err = root.Decode(preview)
	}
	meta := config.PolicyMeta{
		ProxyGroups:   make([]config.ProxyGroupMeta, 0, len(raw.ProxyGroups)),
		Proxies:       make([]config.ProxyNodeMeta, 0, len(raw.Proxies)),
		RuleProviders: make(map[string]config.RuleProviderMeta, len(raw.RuleProviders)),
		DNSNameserver: append([]string(nil), raw.DNS.Nameserver...),
		StoreSelected: raw.Profile.StoreSelected,
	}
	for _, g := range raw.ProxyGroups {
		first := ""
		if len(g.Proxies) > 0 {
			first = strings.TrimSpace(g.Proxies[0])
		}
		meta.ProxyGroups = append(meta.ProxyGroups, config.ProxyGroupMeta{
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
		meta.Proxies = append(meta.Proxies, config.ProxyNodeMeta{
			Name:        p.Name,
			Type:        p.Type,
			DialerProxy: p.DialerProxy,
		})
	}
	for name, rp := range raw.RuleProviders {
		meta.RuleProviders[name] = config.RuleProviderMeta{
			Name:     name,
			Behavior: rp.Behavior,
			Path:     rp.Path,
		}
	}
	return meta, nil
}

var dnsUpstreamListKeys = []string{
	"nameserver",
	"fallback",
	"proxy-server-nameserver",
	"direct-nameserver",
}

func sortedMapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func extractDNSNameservers(doc map[string]any) []string {
	dnsMap, ok := asStringMap(doc["dns"])
	if !ok {
		return nil
	}
	var out []string
	for _, key := range dnsUpstreamListKeys {
		out = append(out, asStringSlice(dnsMap[key])...)
	}
	if policyMap, ok := asStringMap(dnsMap["nameserver-policy"]); ok {
		for _, k := range sortedMapKeys(policyMap) {
			switch val := policyMap[k].(type) {
			case string:
				if s := strings.TrimSpace(val); s != "" {
					out = append(out, s)
				}
			case []any, []string:
				out = append(out, asStringSlice(val)...)
			}
		}
	}
	return out
}

func isAutoGroupType(t string) bool {
	return cfgcheck.IsAutoGroupType(t)
}

func asStringMap(v any) (map[string]any, bool) {
	if v == nil {
		return nil, false
	}
	if m, ok := v.(map[string]any); ok {
		return m, true
	}
	return nil, false
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func asStringSlice(v any) []string {
	switch x := v.(type) {
	case []string:
		return append([]string(nil), x...)
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func asInt(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	default:
		return 0
	}
}
