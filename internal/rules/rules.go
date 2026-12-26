package rules

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"starline/internal/config"
	"starline/internal/mihomo"
	"starline/internal/redact"
	"starline/internal/yamlguard"
)

// ErrPathTraversal is returned when a rule-provider path attempts to escape baseDir.
var ErrPathTraversal = errors.New("rule-provider path traversal rejected")

// SkippedRule records a prior rule that could not be evaluated offline without DNS or runtime context.
type SkippedRule struct {
	Index             int    `json:"index"`
	Type              string `json:"type"`
	Payload           string `json:"payload"`
	Proxy             string `json:"proxy"`
	Reason            string `json:"reason"`
	Format            string `json:"format,omitempty"`
	UnsupportedBinary bool   `json:"unsupported_binary,omitempty"`
}

// RuleDiff summarizes structural drift between live Mihomo /rules and local YAML rules.
type RuleDiff struct {
	LiveCount  int      `json:"live_count"`
	RepoCount  int      `json:"repo_count"`
	InSync     bool     `json:"in_sync"`
	OnlyInLive []string `json:"only_in_live,omitempty"`
	OnlyInRepo []string `json:"only_in_repo,omitempty"`
}

// MatchResult describes the outcome of sequential offline rule evaluation.
type MatchResult struct {
	Target              string        `json:"target"`
	Port                int           `json:"port,omitempty"`
	Network             string        `json:"network,omitempty"`
	Source              string        `json:"source"` // "live" | "repo"
	Matched             bool          `json:"matched"`
	RuleIndex           int           `json:"rule_index"`
	RuleType            string        `json:"rule_type,omitempty"`
	RulePayload         string        `json:"rule_payload,omitempty"`
	Proxy               string        `json:"proxy,omitempty"`
	MatchedDetail       string        `json:"matched_detail,omitempty"`
	Exact               bool          `json:"exact"`
	Confidence          string        `json:"confidence"` // "exact" | "ambiguous" | "none"
	PriorSkippedRules   []SkippedRule `json:"prior_skipped_rules"`
	LiveVsRepoRuleDiff  RuleDiff      `json:"live_vs_repo_rule_diff"`
}

type ruleSetData struct {
	behavior          string
	format            string
	exactDomains      map[string]struct{}
	suffixDomains     []string
	subDomains        []string // leading-dot ".example.com" (subdomains only)
	keywords          []string
	hasUnEvaluable    bool
	unsupportedBinary bool
	missing           bool
}

func (rs *ruleSetData) matchDomain(host string) (string, bool) {
	if rs == nil || rs.missing || rs.unsupportedBinary {
		return "", false
	}
	if _, ok := rs.exactDomains[host]; ok {
		return "DOMAIN:" + host, true
	}
	for _, suf := range rs.suffixDomains {
		if host == suf || strings.HasSuffix(host, "."+suf) {
			return "DOMAIN-SUFFIX:" + suf, true
		}
	}
	for _, sub := range rs.subDomains {
		if strings.HasSuffix(host, "."+sub) && len(host) > len(sub)+1 {
			return "DOMAIN-SUB:" + sub, true
		}
	}
	for _, kw := range rs.keywords {
		if strings.Contains(host, kw) {
			return "DOMAIN-KEYWORD:" + kw, true
		}
	}
	return "", false
}

// Matcher evaluates Clash rules sequentially using only exact rule-providers.*.path files.
// It performs zero DNS lookups and zero directory globbing.
type Matcher struct {
	mu        sync.RWMutex
	baseDir   string
	providers map[string]*ruleSetData
}

func NewMatcher(baseDir string) *Matcher {
	return &Matcher{
		baseDir:   baseDir,
		providers: make(map[string]*ruleSetData),
	}
}

func hasWindowsDrivePrefix(p string) bool {
	if len(p) < 2 || p[1] != ':' {
		return false
	}
	c := p[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isPathWithin(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

// ResolveSafeProviderPath resolves an exact relative rule-provider path under baseDir.
// It strictly forbids absolute paths, Windows drive-letter/UNC paths, `..` traversal
// segments, and symlink escapes (including escaping symlinked ancestor directories).
func ResolveSafeProviderPath(baseDir, rawPath string) (string, error) {
	baseDir = strings.TrimSpace(baseDir)
	rawPath = strings.TrimSpace(rawPath)
	if baseDir == "" || rawPath == "" {
		return "", ErrPathTraversal
	}
	if strings.ContainsRune(rawPath, 0) {
		return "", ErrPathTraversal
	}
	// Reject explicit absolute paths, UNC paths, and Windows drive-letter paths on every OS.
	if filepath.IsAbs(rawPath) || strings.HasPrefix(rawPath, "/") || strings.HasPrefix(rawPath, "\\") || filepath.VolumeName(rawPath) != "" || hasWindowsDrivePrefix(rawPath) {
		return "", fmt.Errorf("%w: absolute path not allowed", ErrPathTraversal)
	}
	// Reject any `..` segment before normalization (handles both slash styles).
	normalizedSlashes := strings.ReplaceAll(rawPath, "\\", "/")
	for _, seg := range strings.Split(normalizedSlashes, "/") {
		if seg == ".." {
			return "", fmt.Errorf("%w: parent traversal segment not allowed", ErrPathTraversal)
		}
	}

	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return "", err
	}
	joined := filepath.Join(absBase, filepath.FromSlash(normalizedSlashes))
	absTarget, err := filepath.Abs(joined)
	if err != nil {
		return "", err
	}
	if !isPathWithin(absBase, absTarget) {
		return "", fmt.Errorf("%w: resolved path escapes base directory", ErrPathTraversal)
	}

	// Verify symlink destination does not escape baseDir (walking ancestors when leaf does not exist yet).
	if evalBase, errB := filepath.EvalSymlinks(absBase); errB == nil {
		if evalTarget, errT := filepath.EvalSymlinks(absTarget); errT == nil {
			if !isPathWithin(evalBase, evalTarget) {
				return "", fmt.Errorf("%w: symlink escapes base directory", ErrPathTraversal)
			}
			return evalTarget, nil
		}
		// Walk up until reaching an existing ancestor directory (or absBase).
		cur := absTarget
		for cur != absBase {
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
			if evalAnc, errA := filepath.EvalSymlinks(cur); errA == nil {
				if !isPathWithin(evalBase, evalAnc) {
					return "", fmt.Errorf("%w: symlink ancestor escapes base directory", ErrPathTraversal)
				}
				break
			}
		}
	}
	return absTarget, nil
}

// LoadProviders loads ONLY the exact files declared in rule-providers.*.path.
// Missing files are recorded as missing (causing sequential downgrade to ambiguous)
// while path traversal attempts return ErrPathTraversal.
func (m *Matcher) LoadProviders(meta map[string]config.RuleProviderMeta) error {
	loaded := make(map[string]*ruleSetData, len(meta))
	var firstErr error
	for name, rp := range meta {
		if strings.TrimSpace(rp.Path) == "" {
			loaded[name] = &ruleSetData{behavior: rp.Behavior, missing: true}
			continue
		}
		fullPath, err := ResolveSafeProviderPath(m.baseDir, rp.Path)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("provider %q: %w", name, err)
			}
			loaded[name] = &ruleSetData{behavior: rp.Behavior, missing: true}
			continue
		}
		rs, err := loadRuleSetFile(fullPath, rp.Behavior)
		if err != nil {
			loaded[name] = &ruleSetData{behavior: rp.Behavior, missing: true}
			continue
		}
		loaded[name] = rs
	}
	m.mu.Lock()
	m.providers = loaded
	m.mu.Unlock()
	return firstErr
}

// SetProviderPayload allows unit tests to register an in-memory rule-set payload.
func (m *Matcher) SetProviderPayload(name, behavior string, payload []string) {
	rs := parseRuleSetPayload(behavior, payload)
	m.mu.Lock()
	m.providers[name] = rs
	m.mu.Unlock()
}

func isMRSData(fullPath string, data []byte) bool {
	if strings.EqualFold(filepath.Ext(fullPath), ".mrs") {
		return true
	}
	if len(data) >= 4 && (bytes.HasPrefix(data, []byte{0x28, 0xB5, 0x2F, 0xFD}) || bytes.HasPrefix(data, []byte("MRS\x01"))) {
		return true
	}
	return false
}

func loadRuleSetFile(fullPath, behavior string) (*ruleSetData, error) {
	data, err := yamlguard.ReadFileLimited(fullPath, yamlguard.DefaultMaxBytes)
	if err != nil {
		return nil, err
	}
	beh := strings.ToLower(strings.TrimSpace(behavior))
	if isMRSData(fullPath, data) {
		return &ruleSetData{
			behavior:          beh,
			format:            "mrs",
			hasUnEvaluable:    true,
			unsupportedBinary: true,
		}, nil
	}
	var doc struct {
		Payload []string `yaml:"payload"`
	}
	if err := yamlguard.UnmarshalSafe(data, &doc, yamlguard.Options{}); err != nil {
		if !errors.Is(err, yamlguard.ErrRejected) && (bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data)) {
			return &ruleSetData{
				behavior:          beh,
				format:            "binary",
				hasUnEvaluable:    true,
				unsupportedBinary: true,
			}, nil
		}
		return nil, err
	}
	rs := parseRuleSetPayload(behavior, doc.Payload)
	rs.format = "yaml"
	return rs, nil
}

func parseRuleSetPayload(behavior string, payload []string) *ruleSetData {
	beh := strings.ToLower(strings.TrimSpace(behavior))
	rs := &ruleSetData{
		behavior:     beh,
		exactDomains: make(map[string]struct{}),
	}
	switch beh {
	case "ipcidr":
		rs.hasUnEvaluable = true
		return rs
	case "domain":
		for _, raw := range payload {
			item := strings.ToLower(strings.TrimSpace(raw))
			if item == "" {
				continue
			}
			switch {
			case strings.HasPrefix(item, "+."):
				rs.suffixDomains = append(rs.suffixDomains, strings.TrimPrefix(item, "+."))
			case strings.HasPrefix(item, "."):
				rs.subDomains = append(rs.subDomains, strings.TrimPrefix(item, "."))
			case strings.HasPrefix(item, "*."):
				rs.subDomains = append(rs.subDomains, strings.TrimPrefix(item, "*."))
			default:
				rs.exactDomains[item] = struct{}{}
			}
		}
	case "classical":
		for _, raw := range payload {
			line := strings.TrimSpace(raw)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			parts := strings.Split(line, ",")
			if len(parts) < 2 {
				continue
			}
			rtype := strings.ToUpper(strings.TrimSpace(parts[0]))
			val := strings.ToLower(strings.TrimSpace(parts[1]))
			switch rtype {
			case "DOMAIN":
				rs.exactDomains[val] = struct{}{}
			case "DOMAIN-SUFFIX":
				rs.suffixDomains = append(rs.suffixDomains, val)
			case "DOMAIN-KEYWORD":
				rs.keywords = append(rs.keywords, val)
			default:
				rs.hasUnEvaluable = true
			}
		}
	default:
		rs.hasUnEvaluable = true
	}
	return rs
}

// RulesFromMihomo converts live GET /rules entries into canonical Clash rule strings.
func RulesFromMihomo(rs []mihomo.Rule) []string {
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		rt := strings.TrimSpace(r.Type)
		payload := strings.TrimSpace(r.Payload)
		proxy := strings.TrimSpace(r.Proxy)
		if strings.EqualFold(rt, "Match") || strings.EqualFold(rt, "MATCH") {
			out = append(out, "MATCH,"+proxy)
			continue
		}
		if payload != "" {
			out = append(out, rt+","+payload+","+proxy)
		} else {
			out = append(out, rt+","+proxy)
		}
	}
	return out
}

// DiffRules computes structural drift between live rules and repository rules with IP literals redacted.
func DiffRules(liveRules, repoRules []string) RuleDiff {
	liveSet := make(map[string]int, len(liveRules))
	for _, r := range liveRules {
		if k := canonicalizeRule(r); k != "" {
			liveSet[k]++
		}
	}
	repoSet := make(map[string]int, len(repoRules))
	for _, r := range repoRules {
		if k := canonicalizeRule(r); k != "" {
			repoSet[k]++
		}
	}

	diff := RuleDiff{
		LiveCount: len(liveRules),
		RepoCount: len(repoRules),
	}
	for _, r := range liveRules {
		k := canonicalizeRule(r)
		if k == "" {
			continue
		}
		if repoSet[k] > 0 {
			repoSet[k]--
			continue
		}
		if len(diff.OnlyInLive) < 20 {
			diff.OnlyInLive = append(diff.OnlyInLive, redact.Text(k))
		}
	}
	// Recompute repo excess cleanly.
	liveRem := make(map[string]int, len(liveRules))
	for _, r := range liveRules {
		if k := canonicalizeRule(r); k != "" {
			liveRem[k]++
		}
	}
	for _, r := range repoRules {
		k := canonicalizeRule(r)
		if k == "" {
			continue
		}
		if liveRem[k] > 0 {
			liveRem[k]--
			continue
		}
		if len(diff.OnlyInRepo) < 20 {
			diff.OnlyInRepo = append(diff.OnlyInRepo, redact.Text(k))
		}
	}
	diff.InSync = len(diff.OnlyInLive) == 0 && len(diff.OnlyInRepo) == 0 && diff.LiveCount == diff.RepoCount
	return diff
}

func canonicalizeRuleType(raw string) string {
	rt := normalizeRuleType(raw)
	if rt == "IP-CIDR6" {
		return "IP-CIDR"
	}
	return rt
}

func canonicalizePayload(ruleType, payload string) string {
	p := strings.TrimSpace(payload)
	switch ruleType {
	case "GEOIP", "RULE-SET", "DOMAIN", "DOMAIN-SUFFIX", "DOMAIN-KEYWORD", "NETWORK", "IP-CIDR":
		return strings.ToLower(p)
	default:
		return p
	}
}

func canonicalizeRule(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	upperPrefix := strings.ToUpper(s)
	for _, op := range []string{"AND,", "OR,", "NOT,"} {
		if strings.HasPrefix(upperPrefix, op) {
			expr, rest, ok := splitCompoundRule(s[len(op):])
			if !ok {
				break
			}
			normOp := strings.TrimSuffix(op, ",")
			normExpr := canonicalizeLogicalExpr(expr)
			restParts := splitTrimClean(rest)
			if len(restParts) > 1 && strings.EqualFold(restParts[len(restParts)-1], "no-resolve") {
				restParts = restParts[:len(restParts)-1]
			}
			if len(restParts) > 0 {
				return normOp + "," + normExpr + "," + strings.Join(restParts, ",")
			}
			return normOp + "," + normExpr
		}
	}

	parts := splitTrimClean(s)
	if len(parts) == 0 || parts[0] == "" {
		return ""
	}
	rt := canonicalizeRuleType(parts[0])
	if rt == "MATCH" {
		if len(parts) >= 2 {
			return "MATCH," + parts[1]
		}
		return "MATCH"
	}
	if len(parts) > 1 && strings.EqualFold(parts[len(parts)-1], "no-resolve") {
		parts = parts[:len(parts)-1]
	}
	parts[0] = rt
	if len(parts) >= 2 {
		parts[1] = canonicalizePayload(rt, parts[1])
	}
	return strings.Join(parts, ",")
}

func splitTrimClean(s string) []string {
	raw := strings.Split(s, ",")
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		out = append(out, strings.TrimSpace(p))
	}
	return out
}

// splitCompoundRule splits "<expr>,<proxy>[,no-resolve]" by balanced parentheses.
func splitCompoundRule(s string) (expr string, rest string, ok bool) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "(") {
		return "", "", false
	}
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				expr = s[:i+1]
				tail := strings.TrimSpace(s[i+1:])
				if strings.HasPrefix(tail, ",") {
					tail = strings.TrimSpace(tail[1:])
				}
				return expr, tail, true
			}
		}
	}
	return "", "", false
}

// canonicalizeLogicalExpr normalizes Mihomo's rendered AND/OR/NOT expressions:
//   - strips outer whitespace
//   - turns `&&` and `||` separators between parenthesized sub-clauses into `,`
//   - recursively canonicalizes sub-clauses and strips `no-resolve` from leaf atoms
//   - normalizes rule types (DstPort -> DST-PORT, IPCIDR -> IP-CIDR, IP-CIDR6 -> IP-CIDR)
func canonicalizeLogicalExpr(expr string) string {
	s := strings.TrimSpace(expr)
	if !strings.HasPrefix(s, "(") || !strings.HasSuffix(s, ")") {
		return canonicalizeLeafAtom(s)
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" {
		return "()"
	}
	// If inner has no nested parentheses, it's a leaf atom like (IP-CIDR,203.0.113.10/32,no-resolve).
	if !strings.Contains(inner, "(") {
		return "(" + canonicalizeLeafAtom(inner) + ")"
	}
	// Split top-level parenthesized sub-expressions, ignoring `,`, `&&`, `||`, and whitespace between them.
	clauses := make([]string, 0, 2)
	i := 0
	for i < len(inner) {
		for i < len(inner) && (inner[i] == ' ' || inner[i] == '\t' || inner[i] == '\n' || inner[i] == '\r' || inner[i] == ',' || inner[i] == '&' || inner[i] == '|') {
			i++
		}
		if i >= len(inner) {
			break
		}
		if inner[i] == '(' {
			depth := 0
			start := i
			for i < len(inner) {
				if inner[i] == '(' {
					depth++
				} else if inner[i] == ')' {
					depth--
					if depth == 0 {
						i++
						clauses = append(clauses, canonicalizeLogicalExpr(inner[start:i]))
						break
					}
				}
				i++
			}
			continue
		}
		// Fallback for non-parenthesized token inside compound expression.
		start := i
		for i < len(inner) && inner[i] != ',' && inner[i] != '&' && inner[i] != '|' {
			i++
		}
		if tok := strings.TrimSpace(inner[start:i]); tok != "" {
			clauses = append(clauses, canonicalizeLeafAtom(tok))
		}
	}
	return "(" + strings.Join(clauses, ",") + ")"
}

func canonicalizeLeafAtom(atom string) string {
	parts := splitTrimClean(atom)
	if len(parts) == 0 || parts[0] == "" {
		return ""
	}
	if len(parts) > 1 && strings.EqualFold(parts[len(parts)-1], "no-resolve") {
		parts = parts[:len(parts)-1]
	}
	rt := canonicalizeRuleType(parts[0])
	parts[0] = rt
	if len(parts) >= 2 {
		parts[1] = canonicalizePayload(rt, parts[1])
	}
	return strings.Join(parts, ",")
}

func normalizeRuleType(raw string) string {
	switch strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(raw), "-", "")) {
	case "DOMAIN":
		return "DOMAIN"
	case "DOMAINSUFFIX":
		return "DOMAIN-SUFFIX"
	case "DOMAINKEYWORD":
		return "DOMAIN-KEYWORD"
	case "DOMAINREGEX":
		return "DOMAIN-REGEX"
	case "RULESET":
		return "RULE-SET"
	case "IPCIDR":
		return "IP-CIDR"
	case "IPCIDR6":
		return "IP-CIDR6"
	case "GEOIP":
		return "GEOIP"
	case "DSTPORT":
		return "DST-PORT"
	case "SRCPORT":
		return "SRC-PORT"
	case "PROCESSNAME":
		return "PROCESS-NAME"
	case "AND":
		return "AND"
	case "OR":
		return "OR"
	case "NOT":
		return "NOT"
	case "MATCH":
		return "MATCH"
	default:
		return strings.ToUpper(strings.TrimSpace(raw))
	}
}

type parsedRule struct {
	ruleType string
	payload  string
	proxy    string
}

func parseRuleLine(raw string) parsedRule {
	s := strings.TrimSpace(raw)
	if s == "" {
		return parsedRule{}
	}
	upperPrefix := strings.ToUpper(s)
	// Handle compound logical rules like AND,((NETWORK,UDP),(DST-PORT,443)),REJECT[,no-resolve]
	for _, op := range []string{"AND,", "OR,", "NOT,"} {
		if strings.HasPrefix(upperPrefix, op) {
			expr, rest, ok := splitCompoundRule(s[len(op):])
			if !ok {
				return parsedRule{ruleType: strings.TrimSuffix(op, ","), payload: strings.TrimSpace(s[len(op):])}
			}
			restParts := splitTrimClean(rest)
			for len(restParts) > 0 {
				last := strings.ToLower(restParts[len(restParts)-1])
				if restParts[len(restParts)-1] == "" || last == "no-resolve" || last == "src" {
					restParts = restParts[:len(restParts)-1]
					continue
				}
				break
			}
			proxy := ""
			if len(restParts) > 0 {
				proxy = restParts[len(restParts)-1]
			}
			return parsedRule{
				ruleType: strings.TrimSuffix(op, ","),
				payload:  expr,
				proxy:    proxy,
			}
		}
	}

	parts := strings.Split(s, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	rt := normalizeRuleType(parts[0])
	if rt == "MATCH" {
		proxy := ""
		if len(parts) >= 2 {
			proxy = parts[1]
		}
		return parsedRule{ruleType: "MATCH", proxy: proxy}
	}
	if len(parts) >= 2 && strings.EqualFold(parts[len(parts)-1], "no-resolve") {
		parts = parts[:len(parts)-1]
	}
	payload := ""
	proxy := ""
	if len(parts) >= 3 {
		payload = parts[1]
		proxy = parts[2]
	} else if len(parts) == 2 {
		proxy = parts[1]
	}
	return parsedRule{
		ruleType: rt,
		payload:  payload,
		proxy:    proxy,
	}
}

// Match sequentially evaluates target against liveRules (default source of truth) or repoRules
// if liveRules is empty. If ANY un-evaluable rule (IP-CIDR, IP-CIDR6, GEOIP, AND, missing/ipcidr RULE-SET, etc.)
// appears BEFORE the matching rule, Exact is forced to false and Confidence to "ambiguous",
// with all prior un-evaluable rules populated in PriorSkippedRules.
func (m *Matcher) Match(target string, port int, network string, liveRules, repoRules []string) MatchResult {
	host, parsedPort := normalizeTarget(target, port)
	netStr := strings.ToLower(strings.TrimSpace(network))

	source := "live"
	activeRules := liveRules
	if len(activeRules) == 0 && len(repoRules) > 0 {
		source = "repo"
		activeRules = repoRules
	}

	res := MatchResult{
		Target:             host,
		Port:               parsedPort,
		Network:            netStr,
		Source:             source,
		RuleIndex:          -1,
		Confidence:         "none",
		PriorSkippedRules:  []SkippedRule{},
		LiveVsRepoRuleDiff: DiffRules(liveRules, repoRules),
	}

	isIP := net.ParseIP(host) != nil

	m.mu.RLock()
	providers := m.providers
	m.mu.RUnlock()

	for i, raw := range activeRules {
		pr := parseRuleLine(raw)
		if pr.ruleType == "" {
			continue
		}

		switch pr.ruleType {
		case "DOMAIN":
			if !isIP && host == strings.ToLower(pr.payload) {
				return finishMatch(res, i, pr, "DOMAIN exact")
			}
		case "DOMAIN-SUFFIX":
			suf := strings.ToLower(strings.TrimPrefix(pr.payload, "."))
			if !isIP && suf != "" && (host == suf || strings.HasSuffix(host, "."+suf)) {
				return finishMatch(res, i, pr, "DOMAIN-SUFFIX "+suf)
			}
		case "DOMAIN-KEYWORD":
			kw := strings.ToLower(pr.payload)
			if !isIP && kw != "" && strings.Contains(host, kw) {
				return finishMatch(res, i, pr, "DOMAIN-KEYWORD "+kw)
			}
		case "DST-PORT":
			if parsedPort <= 0 {
				res.PriorSkippedRules = append(res.PriorSkippedRules, SkippedRule{
					Index: i, Type: pr.ruleType, Payload: redact.Text(pr.payload), Proxy: pr.proxy, Reason: "port not provided",
				})
				continue
			}
			if matchPortSpec(pr.payload, parsedPort) {
				return finishMatch(res, i, pr, fmt.Sprintf("DST-PORT %d", parsedPort))
			}
		case "RULE-SET":
			rs, ok := providers[pr.payload]
			if !ok || rs == nil || rs.missing {
				res.PriorSkippedRules = append(res.PriorSkippedRules, SkippedRule{
					Index: i, Type: pr.ruleType, Payload: redact.Text(pr.payload), Proxy: pr.proxy, Reason: "missing rule-set file",
				})
				continue
			}
			if rs.unsupportedBinary {
				format := rs.format
				if format == "" {
					format = "mrs"
				}
				reason := "binary .mrs ruleset requires live kernel inspection"
				if format != "mrs" {
					reason = fmt.Sprintf("binary %s ruleset requires live kernel inspection", format)
				}
				res.PriorSkippedRules = append(res.PriorSkippedRules, SkippedRule{
					Index:             i,
					Type:              pr.ruleType,
					Payload:           redact.Text(pr.payload),
					Proxy:             pr.proxy,
					Reason:            reason,
					Format:            format,
					UnsupportedBinary: true,
				})
				continue
			}
			if !isIP {
				if detail, matched := rs.matchDomain(host); matched {
					return finishMatch(res, i, pr, detail)
				}
			}
			if rs.hasUnEvaluable {
				res.PriorSkippedRules = append(res.PriorSkippedRules, SkippedRule{
					Index: i, Type: pr.ruleType, Payload: redact.Text(pr.payload), Proxy: pr.proxy, Reason: "rule-set contains non-domain entries (requires DNS/IP)",
				})
			}
		case "MATCH":
			return finishMatch(res, i, pr, "MATCH fallback")
		case "IP-CIDR", "IP-CIDR6", "GEOIP", "AND", "OR", "NOT", "PROCESS-NAME", "DOMAIN-REGEX", "SRC-PORT":
			res.PriorSkippedRules = append(res.PriorSkippedRules, SkippedRule{
				Index: i, Type: pr.ruleType, Payload: redact.Text(pr.payload), Proxy: pr.proxy, Reason: "requires DNS/runtime context",
			})
		default:
			res.PriorSkippedRules = append(res.PriorSkippedRules, SkippedRule{
				Index: i, Type: pr.ruleType, Payload: redact.Text(pr.payload), Proxy: pr.proxy, Reason: "unsupported rule type",
			})
		}
	}

	return res
}

func finishMatch(res MatchResult, idx int, pr parsedRule, detail string) MatchResult {
	res.Matched = true
	res.RuleIndex = idx
	res.RuleType = pr.ruleType
	res.RulePayload = redact.Text(pr.payload)
	res.Proxy = pr.proxy
	res.MatchedDetail = detail
	if len(res.PriorSkippedRules) > 0 {
		res.Exact = false
		res.Confidence = "ambiguous"
	} else {
		res.Exact = true
		res.Confidence = "exact"
	}
	return res
}

func normalizeTarget(target string, port int) (string, int) {
	t := strings.TrimSpace(target)
	if h, pStr, err := net.SplitHostPort(t); err == nil {
		t = h
		if port <= 0 {
			if p, perr := strconv.Atoi(pStr); perr == nil && p > 0 && p <= 65535 {
				port = p
			}
		}
	}
	t = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(t)), ".")
	return t, port
}

func matchPortSpec(spec string, port int) bool {
	for _, part := range strings.Split(spec, "/") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if strings.Contains(part, "-") {
			bounds := strings.SplitN(part, "-", 2)
			lo, err1 := strconv.Atoi(strings.TrimSpace(bounds[0]))
			hi, err2 := strconv.Atoi(strings.TrimSpace(bounds[1]))
			if err1 == nil && err2 == nil && port >= lo && port <= hi {
				return true
			}
			continue
		}
		if v, err := strconv.Atoi(part); err == nil && v == port {
			return true
		}
	}
	return false
}
