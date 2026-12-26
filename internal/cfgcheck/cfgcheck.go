package cfgcheck

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"starline/internal/config"
	"starline/internal/mihomo"
	"starline/internal/redact"
	"starline/internal/rules"
	"starline/internal/yamlguard"
)

const (
	DefaultCooldown          = 5 * time.Second
	maxMihomoSyntaxSnippet   = 400
)

var (
	// ErrCheckFailed indicates publish was rejected because configuration checks did not pass.
	ErrCheckFailed = errors.New("configuration check failed; publish aborted")

	// ErrUnsupported indicates an optional script (e.g. deploy script) is not configured.
	ErrUnsupported = errors.New("operation not configured in profile")

	reValidatorSummary = regexp.MustCompile(`PASS:\s*(\d+)\s*\|\s*WARN:\s*(\d+)\s*\|\s*FAIL:\s*(\d+)`)
	reDeployVerified   = regexp.MustCompile(`HTTP\s+(\d{3}),\s*(\d+)\s*bytes,\s*(\d+)\s*rules`)
)

// CooldownError is returned when Check is invoked within the cooldown window.
type CooldownError struct {
	RetryAfter time.Duration
	Cached     CheckResult
}

func (e *CooldownError) Error() string {
	return fmt.Sprintf("config check cooling down; retry after %s", e.RetryAfter.Round(100*time.Millisecond))
}

// InvariantResult reports one policy safety check without exposing sensitive values.
type InvariantResult struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Status  string `json:"status"` // "pass" | "warn" | "fail" | "skip"
	Message string `json:"message"`
}

// DiffSummary provides a redacted structural comparison between repo config and live Mihomo.
type DiffSummary struct {
	LiveAvailable    bool           `json:"live_available"`
	LiveGroupCount   int            `json:"live_group_count"`
	RepoGroupCount   int            `json:"repo_group_count"`
	MissingInLive    []string       `json:"missing_in_live,omitempty"`
	ExtraInLive      []string       `json:"extra_in_live,omitempty"`
	CacheDivergences []string       `json:"cache_divergences,omitempty"`
	RuleDiff         rules.RuleDiff `json:"rule_diff"`
}

// CheckResult is returned by POST /api/config/check. Raw subprocess stdout/stderr is NEVER included.
type CheckResult struct {
	CheckedAt          string            `json:"checked_at"`
	MihomoSyntaxOK     bool              `json:"mihomo_syntax_ok"`
	MihomoSyntaxStatus string            `json:"mihomo_syntax_status,omitempty"` // "pass" | "fail" | "skipped"
	ValidatorOK        bool              `json:"validator_ok"`
	ValidatorStatus    string            `json:"validator_status,omitempty"` // "pass" | "fail" | "skipped"
	PassCount          int               `json:"pass_count"`
	WarnCount          int               `json:"warn_count"`
	FailCount          int               `json:"fail_count"`
	Invariants         []InvariantResult `json:"invariants"`
	LiveVsRepoRuleDiff rules.RuleDiff    `json:"live_vs_repo_rule_diff"`
	DiffSummary        *DiffSummary      `json:"diff_summary,omitempty"`
	ErrorSummary       string            `json:"error_summary,omitempty"`
}

// PublishResult is returned by POST /api/config/publish. Raw subprocess stdout/stderr is NEVER included.
type PublishResult struct {
	OK           bool   `json:"ok"`
	Status       string `json:"status,omitempty"` // "ok" | "skipped" | "unsupported" | "failed"
	HTTPStatus   int    `json:"http_status"`
	Bytes        int    `json:"bytes"`
	RuleCount    int    `json:"rule_count"`
	ErrorSummary string `json:"error_summary,omitempty"`
}

// RunnerFunc allows unit tests to inject mock subprocess execution without spawning binaries.
type RunnerFunc func(ctx context.Context, name string, args ...string) (stdout string, stderr string, err error)

// Checker coordinates singleflight config validation and mutex-serialized publishing.
type Checker struct {
	cfg          config.Config
	clientMu     sync.RWMutex
	client       *mihomo.Client
	cooldown     time.Duration
	runCmd       RunnerFunc
	customRunner bool
	nowFunc      func() time.Time

	sf         singleflight.Group
	cacheMu    sync.RWMutex
	lastCheck  time.Time
	lastResult CheckResult
	hasLast    bool

	publishMu sync.Mutex
}

func NewChecker(cfg config.Config, client *mihomo.Client) *Checker {
	return &Checker{
		cfg:      cfg,
		client:   client,
		cooldown: DefaultCooldown,
		runCmd:   defaultExecRunner,
		nowFunc:  time.Now,
	}
}

// SetClient updates the live Mihomo client used for diff summaries.
func (c *Checker) SetClient(mc *mihomo.Client) {
	c.clientMu.Lock()
	c.client = mc
	c.clientMu.Unlock()
}

func (c *Checker) getClient() *mihomo.Client {
	c.clientMu.RLock()
	mc := c.client
	c.clientMu.RUnlock()
	return mc
}

// HasValidateScript reports whether an optional validation script is configured.
func (c *Checker) HasValidateScript() bool {
	return strings.TrimSpace(c.cfg.ValidateScriptPath) != ""
}

// HasDeployScript reports whether an optional deploy script is configured.
func (c *Checker) HasDeployScript() bool {
	return strings.TrimSpace(c.cfg.DeployScriptPath) != ""
}

// SetRunner overrides command execution (for deterministic unit tests).
func (c *Checker) SetRunner(fn RunnerFunc) {
	if fn != nil {
		c.runCmd = fn
		c.customRunner = true
	}
}

func (c *Checker) resolveTool(primary, fallback string) string {
	// Keep literal tool names when tests inject a mock runner.
	if c.customRunner {
		return primary
	}
	if _, err := exec.LookPath(primary); err == nil {
		return primary
	}
	if _, err := exec.LookPath(fallback); err == nil {
		return fallback
	}
	return primary
}

// SetCooldown overrides the check cooldown (for deterministic unit tests).
func (c *Checker) SetCooldown(d time.Duration) {
	c.cooldown = d
}

func defaultExecRunner(ctx context.Context, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	return outBuf.String(), errBuf.String(), err
}

// Check executes optional syntax testing (`mihomo -t`), optional custom validator script,
// and universal + declarative profile YAML invariants under singleflight deduplication and cooldown.
// Raw subprocess stdout/stderr is NEVER returned.
func (c *Checker) Check(ctx context.Context) (CheckResult, error) {
	now := c.nowFunc().UTC()
	c.cacheMu.RLock()
	if c.hasLast && c.cooldown > 0 && now.Sub(c.lastCheck) < c.cooldown {
		rem := c.cooldown - now.Sub(c.lastCheck)
		cached := c.lastResult
		c.cacheMu.RUnlock()
		return cached, &CooldownError{RetryAfter: rem, Cached: cached}
	}
	c.cacheMu.RUnlock()

	ch := c.sf.DoChan("check", func() (any, error) {
		// Detach from the first caller's cancellation so one aborted HTTP request
		// cannot fail coalesced callers or poison the cooldown cache.
		checkCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		res := c.runCheck(checkCtx)
		if checkCtx.Err() != nil {
			return CheckResult{}, checkCtx.Err()
		}
		c.cacheMu.Lock()
		c.lastCheck = c.nowFunc().UTC()
		c.lastResult = res
		c.hasLast = true
		c.cacheMu.Unlock()
		return res, nil
	})
	select {
	case <-ctx.Done():
		return CheckResult{}, ctx.Err()
	case r := <-ch:
		if r.Err != nil {
			return CheckResult{}, r.Err
		}
		return r.Val.(CheckResult), nil
	}
}

func (c *Checker) runCheck(ctx context.Context) CheckResult {
	res := CheckResult{
		CheckedAt:  c.nowFunc().UTC().Format(time.RFC3339),
		Invariants: []InvariantResult{},
	}
	var errParts []string

	// 1. Optional Mihomo syntax check (-t only: NO TUN, NO ports).
	if strings.TrimSpace(c.cfg.MihomoExePath) != "" && strings.TrimSpace(c.cfg.RepoConfigPath) != "" {
		dataDir := strings.TrimSpace(c.cfg.ClashProfilesDir)
		mihomoCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		args := []string{"-t"}
		if dataDir != "" {
			args = append(args, "-d", dataDir)
		}
		args = append(args, "-f", c.cfg.RepoConfigPath)
		stdout, stderr, err := c.runCmd(mihomoCtx, c.cfg.MihomoExePath, args...)
		cancel()
		if err == nil {
			res.MihomoSyntaxOK = true
			res.MihomoSyntaxStatus = "pass"
			res.PassCount++
		} else {
			res.MihomoSyntaxOK = false
			res.MihomoSyntaxStatus = "fail"
			res.FailCount++
			if snippet := extractMihomoDiagnostic(stderr, stdout, err); snippet != "" {
				errParts = append(errParts, "mihomo syntax test failed: "+snippet)
			} else {
				errParts = append(errParts, "mihomo syntax test failed")
			}
		}
	} else {
		res.MihomoSyntaxStatus = "skipped"
		res.Invariants = append(res.Invariants, InvariantResult{
			ID:      "mihomo_syntax",
			Title:   "内核语法校验 (-t)",
			Status:  "skip",
			Message: "未配置 mihomo_exe_path 或 repo_config_path，已跳过",
		})
	}

	// 2. Optional custom validator script (--skip-fetch): parse counts ONLY; discard raw stdout/stderr.
	if strings.TrimSpace(c.cfg.ValidateScriptPath) != "" && strings.TrimSpace(c.cfg.RepoConfigPath) != "" {
		scriptName := filepath.Base(c.cfg.ValidateScriptPath)
		pyCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		stdout, _, err := c.runCmd(pyCtx, c.resolveTool("python", "python3"), c.cfg.ValidateScriptPath, "--config", c.cfg.RepoConfigPath, "--skip-fetch")
		cancel()
		if m := reValidatorSummary.FindStringSubmatch(stdout); m != nil {
			var vp, vw, vf int
			fmt.Sscanf(m[1], "%d", &vp)
			fmt.Sscanf(m[2], "%d", &vw)
			fmt.Sscanf(m[3], "%d", &vf)
			res.PassCount += vp
			res.WarnCount += vw
			res.FailCount += vf
			res.ValidatorOK = err == nil && vf == 0
			if res.ValidatorOK {
				res.ValidatorStatus = "pass"
			} else {
				res.ValidatorStatus = "fail"
				errParts = append(errParts, fmt.Sprintf("%s reported %d fail(s)", scriptName, vf))
			}
		} else {
			res.ValidatorOK = false
			res.ValidatorStatus = "fail"
			res.FailCount++
			errParts = append(errParts, scriptName+" failed or returned unparseable output")
		}
	} else {
		res.ValidatorStatus = "skipped"
		res.Invariants = append(res.Invariants, InvariantResult{
			ID:      "validate_script",
			Title:   "自定义校验脚本",
			Status:  "skip",
			Message: "未配置 validate_script，已跳过",
		})
	}

	// 3. Universal graph invariants + declarative profile isolation checks (zero credentials parsed).
	if strings.TrimSpace(c.cfg.RepoConfigPath) != "" {
		meta, err := config.LoadPolicyMeta(c.cfg.RepoConfigPath)
		if err != nil {
			res.FailCount++
			res.Invariants = append(res.Invariants, InvariantResult{
				ID:      "yaml_meta",
				Title:   "YAML 白名单解析",
				Status:  "fail",
				Message: "failed to parse policy metadata",
			})
			errParts = append(errParts, "failed to load policy metadata")
		} else {
			extraDNS, _ := loadExtraDNSUpstreams(c.cfg.RepoConfigPath)
			invs := EvaluateInvariantsWithDNS(meta, extraDNS, c.cfg.Profile.Isolation)
			res.Invariants = append(res.Invariants, invs...)
			for _, inv := range invs {
				switch inv.Status {
				case "pass":
					res.PassCount++
				case "warn":
					res.WarnCount++
				case "fail":
					res.FailCount++
					errParts = append(errParts, "invariant failed: "+inv.ID)
				}
			}
			// 4. Structured diff against live Mihomo (best-effort, read-only).
			repoRules, _ := config.LoadRepoRules(c.cfg.RepoConfigPath)
			diff := c.buildDiffSummary(ctx, meta, repoRules)
			res.DiffSummary = &diff
			res.LiveVsRepoRuleDiff = diff.RuleDiff
		}
	} else {
		// Still report live rules/group count gracefully when no repo YAML is configured.
		res.Invariants = append(res.Invariants, InvariantResult{
			ID:      "repo_config",
			Title:   "本地配置检查",
			Status:  "skip",
			Message: "未配置 repo_config_path，跳过静态图不变量检查",
		})
	}

	if len(errParts) > 0 {
		res.ErrorSummary = redact.Text(strings.Join(errParts, "; "))
	}
	return res
}

// EvaluateInvariants evaluates universal Clash/Mihomo graph invariants and any
// declarative profile.Isolation rules on whitelist PolicyMeta.
func EvaluateInvariants(meta config.PolicyMeta, isoRules []config.IsolationRule) []InvariantResult {
	return EvaluateInvariantsWithDNS(meta, nil, isoRules)
}

// EvaluateInvariantsWithDNS evaluates universal Clash/Mihomo graph invariants
// across PolicyMeta.DNSNameserver and any additional DNS upstream entries
// (fallback, proxy-server-nameserver, direct-nameserver, nameserver-policy).
func EvaluateInvariantsWithDNS(meta config.PolicyMeta, extraDNSUpstreams []string, isoRules []config.IsolationRule) []InvariantResult {
	groups := make(map[string]config.ProxyGroupMeta, len(meta.ProxyGroups))
	for _, g := range meta.ProxyGroups {
		groups[g.Name] = g
	}
	nodes := make(map[string]config.ProxyNodeMeta, len(meta.Proxies))
	for _, n := range meta.Proxies {
		nodes[n.Name] = n
	}

	out := make([]InvariantResult, 0, 3+len(isoRules))

	// Collect DNS-bound group names from all DNS upstream `#<group>` suffixes.
	allDNS := make([]string, 0, len(meta.DNSNameserver)+len(extraDNSUpstreams))
	allDNS = append(allDNS, meta.DNSNameserver...)
	allDNS = append(allDNS, extraDNSUpstreams...)
	dnsBound := ExtractDNSBoundGroups(allDNS)

	// Collect dialer-proxy target group names structurally.
	dialerTargets := make(map[string]struct{})
	for _, p := range meta.Proxies {
		dp := strings.TrimSpace(p.DialerProxy)
		if dp != "" {
			dialerTargets[dp] = struct{}{}
		}
	}

	// 1. Universal DNS anti-loop check: detect cycles and dialer-proxy dependencies from DNS-bound groups.
	dnsStatus := "pass"
	dnsMsg := "所有 DNS 绑定策略组均无环路且不依赖 dialer-proxy 代理"
	var issues []string
	for _, grp := range dnsBound {
		if isBuiltinTarget(grp) {
			continue
		}
		if _, ok := groups[grp]; !ok {
			if n, isNode := nodes[grp]; isNode {
				if strings.TrimSpace(n.DialerProxy) != "" {
					issues = append(issues, fmt.Sprintf("%s 依赖 dialer-proxy %s", grp, n.DialerProxy))
				}
				continue
			}
			issues = append(issues, fmt.Sprintf("DNS 绑定组不存在: %s", grp))
			continue
		}
		if cycle := detectCycleFrom(grp, groups, nodes); cycle != "" {
			issues = append(issues, "存在环路: "+cycle)
			continue
		}
		if dep := findDialerProxyDep(grp, groups, nodes); dep != "" {
			issues = append(issues, fmt.Sprintf("%s 依赖 dialer-proxy 代理 (%s)", grp, dep))
		}
	}
	if len(issues) > 0 {
		dnsStatus = "fail"
		dnsMsg = strings.Join(issues, "; ")
	} else if len(meta.DNSNameserver) == 0 {
		dnsStatus = "warn"
		dnsMsg = "未配置 dns.nameserver"
	}
	out = append(out, InvariantResult{
		ID:      "dns_no_loop",
		Title:   "DNS 防环路",
		Status:  dnsStatus,
		Message: dnsMsg,
	})

	// 2. Universal cold-start lazy: false check on critical groups:
	//    - DNS-bound groups (and transitive url-test/fallback children)
	//    - dialer-proxy target groups (and transitive url-test/fallback children)
	//    - top-level fallback groups
	critical := make(map[string]struct{})
	markCritical := func(start string) {
		queue := []string{start}
		seen := make(map[string]bool)
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			if seen[cur] {
				continue
			}
			seen[cur] = true
			g, ok := groups[cur]
			if !ok {
				continue
			}
			if IsAutoGroupType(g.Type) {
				critical[g.Name] = struct{}{}
			}
			for _, m := range g.Proxies {
				if _, isGrp := groups[m]; isGrp {
					queue = append(queue, m)
				}
			}
		}
	}
	for _, grp := range dnsBound {
		markCritical(grp)
	}
	for grp := range dialerTargets {
		markCritical(grp)
	}
	for _, g := range meta.ProxyGroups {
		if strings.EqualFold(g.Type, "fallback") {
			critical[g.Name] = struct{}{}
		}
	}

	var missingLazy []string
	for name := range critical {
		g := groups[name]
		if !IsAutoGroupType(g.Type) {
			continue
		}
		if g.Lazy == nil || *g.Lazy {
			missingLazy = append(missingLazy, name)
		}
	}
	sort.Strings(missingLazy)

	lazyMsg := fmt.Sprintf("全部 %d 个关键自动组均已配置 lazy: false", len(critical))
	if len(critical) == 0 {
		lazyMsg = "无关键 DNS/dialer-proxy/fallback 自动组需检查"
	} else if len(missingLazy) > 0 {
		lazyMsg = "未显式设置 lazy: false: " + strings.Join(missingLazy, ", ")
	}
	out = append(out, InvariantResult{
		ID:      "cold_start_lazy",
		Title:   "冷启动探活 lazy: false",
		Status:  passFail(len(missingLazy) == 0),
		Message: lazyMsg,
	})

	// 3. Universal exclude-filter check on provider-backed url-test / fallback / load-balance groups,
	//    plus RE2 validity check across all groups defining exclude-filter.
	var badExclude []string
	var invalidExclude []string
	providerGroupCount := 0
	for _, g := range meta.ProxyGroups {
		ef := strings.TrimSpace(g.ExcludeFilter)
		if ef != "" {
			if _, rerr := regexp.Compile(ef); rerr != nil {
				invalidExclude = append(invalidExclude, g.Name)
			}
		}
		if !IsAutoGroupType(g.Type) || len(g.Use) == 0 {
			continue
		}
		providerGroupCount++
		if ef == "" {
			badExclude = append(badExclude, g.Name)
		}
	}
	exStatus := "pass"
	exMsg := fmt.Sprintf("全部 %d 个订阅自动组均已配置 exclude-filter", providerGroupCount)
	if providerGroupCount == 0 && len(invalidExclude) == 0 {
		exMsg = "未检测到使用 proxy-providers 的自动测速组"
	}
	if len(badExclude) > 0 || len(invalidExclude) > 0 {
		exStatus = "fail"
		var parts []string
		if len(badExclude) > 0 {
			parts = append(parts, "缺少 exclude-filter: "+strings.Join(badExclude, ", "))
		}
		if len(invalidExclude) > 0 {
			sort.Strings(invalidExclude)
			parts = append(parts, "exclude-filter 正则无效: "+strings.Join(invalidExclude, ", "))
		}
		exMsg = strings.Join(parts, "; ")
	}
	out = append(out, InvariantResult{
		ID:      "bad_node_exclusion",
		Title:   "坏节点屏蔽 exclude-filter",
		Status:  exStatus,
		Message: exMsg,
	})

	// 3b. Detect cycles across all non-DNS proxy-groups and dialer-proxy chains.
	var groupCycles []string
	seenCycles := make(map[string]struct{})
	for _, g := range meta.ProxyGroups {
		if cyc := detectCycleFrom(g.Name, groups, nodes); cyc != "" {
			if _, dup := seenCycles[cyc]; !dup {
				seenCycles[cyc] = struct{}{}
				groupCycles = append(groupCycles, cyc)
			}
		}
	}
	for _, n := range meta.Proxies {
		if strings.TrimSpace(n.DialerProxy) == "" {
			continue
		}
		if cyc := detectCycleFrom(n.Name, groups, nodes); cyc != "" {
			if _, dup := seenCycles[cyc]; !dup {
				seenCycles[cyc] = struct{}{}
				groupCycles = append(groupCycles, cyc)
			}
		}
	}
	if len(groupCycles) > 0 {
		sort.Strings(groupCycles)
		out = append(out, InvariantResult{
			ID:      "group_no_loop",
			Title:   "策略组/链式代理防环路",
			Status:  "fail",
			Message: "存在环路: " + strings.Join(groupCycles, "; "),
		})
	}

	// 4. Declarative profile isolation rules.
	for i, rule := range isoRules {
		out = append(out, evaluateIsolationRule(i, rule, groups))
	}

	return out
}

func evaluateIsolationRule(idx int, rule config.IsolationRule, groups map[string]config.ProxyGroupMeta) InvariantResult {
	id := strings.TrimSpace(rule.ID)
	if id == "" {
		id = fmt.Sprintf("rule_%d", idx+1)
	}
	if !strings.HasPrefix(id, "isolation_") {
		id = "isolation_" + id
	}
	title := strings.TrimSpace(rule.Name)
	if title == "" {
		title = "隔离策略 " + id
	}

	allowed := make(map[string]struct{}, len(rule.AllowedProxies))
	for _, p := range rule.AllowedProxies {
		if v := strings.TrimSpace(p); v != "" {
			allowed[v] = struct{}{}
		}
	}
	forbiddenAll := false
	forbidden := make(map[string]struct{}, len(rule.ForbiddenProviders))
	for _, fp := range rule.ForbiddenProviders {
		v := strings.TrimSpace(fp)
		if v == "*" {
			forbiddenAll = true
		} else if v != "" {
			forbidden[strings.ToLower(v)] = struct{}{}
		}
	}

	var violations []string
	for _, gName := range rule.Groups {
		g, ok := groups[gName]
		if !ok {
			violations = append(violations, gName+" (missing)")
			continue
		}
		if len(forbidden) > 0 || forbiddenAll {
			for _, prov := range checkForbiddenProviders(gName, groups, forbidden, forbiddenAll) {
				violations = append(violations, fmt.Sprintf("%s -> provider:%s", gName, prov))
			}
		}
		if len(allowed) > 0 {
			for _, member := range g.Proxies {
				if _, ok := allowed[member]; !ok {
					violations = append(violations, fmt.Sprintf("%s -> %s", gName, member))
				}
			}
		}
	}

	msg := fmt.Sprintf("全部 %d 个受保护组均满足「%s」隔离策略", len(rule.Groups), title)
	if len(violations) > 0 {
		msg = "隔离违反项: " + strings.Join(violations, ", ")
	}
	return InvariantResult{
		ID:      id,
		Title:   title,
		Status:  passFail(len(violations) == 0),
		Message: msg,
	}
}

func checkForbiddenProviders(root string, groups map[string]config.ProxyGroupMeta, forbidden map[string]struct{}, forbiddenAll bool) []string {
	var hits []string
	seen := make(map[string]bool)
	queue := []string{root}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if seen[cur] {
			continue
		}
		seen[cur] = true
		g, ok := groups[cur]
		if !ok {
			continue
		}
		for _, prov := range g.Use {
			if forbiddenAll {
				hits = append(hits, prov)
				continue
			}
			if _, bad := forbidden[strings.ToLower(prov)]; bad {
				hits = append(hits, prov)
			}
		}
		for _, m := range g.Proxies {
			if _, isGrp := groups[m]; isGrp {
				queue = append(queue, m)
			}
		}
	}
	return hits
}

func loadExtraDNSUpstreams(path string) ([]string, error) {
	data, err := yamlguard.ReadFileLimited(path, yamlguard.DefaultMaxBytes)
	if err != nil {
		return nil, err
	}
	var raw struct {
		DNS struct {
			Nameserver            []string       `yaml:"nameserver"`
			Fallback              []string       `yaml:"fallback"`
			ProxyServerNameserver []string       `yaml:"proxy-server-nameserver"`
			DirectNameserver      []string       `yaml:"direct-nameserver"`
			NameserverPolicy      map[string]any `yaml:"nameserver-policy"`
		} `yaml:"dns"`
	}
	if err := yamlguard.UnmarshalSafe(data, &raw, yamlguard.Options{}); err != nil {
		return nil, err
	}
	var out []string
	out = append(out, raw.DNS.Nameserver...)
	out = append(out, raw.DNS.Fallback...)
	out = append(out, raw.DNS.ProxyServerNameserver...)
	out = append(out, raw.DNS.DirectNameserver...)
	if len(raw.DNS.NameserverPolicy) > 0 {
		keys := make([]string, 0, len(raw.DNS.NameserverPolicy))
		for k := range raw.DNS.NameserverPolicy {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			switch val := raw.DNS.NameserverPolicy[k].(type) {
			case string:
				if s := strings.TrimSpace(val); s != "" {
					out = append(out, s)
				}
			case []any:
				for _, elem := range val {
					if s, ok := elem.(string); ok {
						if trimmed := strings.TrimSpace(s); trimmed != "" {
							out = append(out, trimmed)
						}
					}
				}
			case []string:
				for _, s := range val {
					if trimmed := strings.TrimSpace(s); trimmed != "" {
						out = append(out, trimmed)
					}
				}
			}
		}
	}
	return out, nil
}

// ExtractDNSBoundGroups extracts unique, sorted policy/group names bound via
// `#<group>` suffixes in DNS upstream entries.
func ExtractDNSBoundGroups(nameservers []string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, ns := range nameservers {
		idx := strings.LastIndex(ns, "#")
		if idx < 0 || idx+1 >= len(ns) {
			continue
		}
		grp := strings.TrimSpace(ns[idx+1:])
		// Strip trailing query/option suffixes if any (e.g. `#group&h3=true`).
		if amp := strings.Index(grp, "&"); amp >= 0 {
			grp = strings.TrimSpace(grp[:amp])
		}
		// Ignore Mihomo URL fragment parameters such as `#h3=true` or `#ecs=...`.
		if grp == "" || strings.Contains(grp, "=") {
			continue
		}
		if _, dup := seen[grp]; dup {
			continue
		}
		seen[grp] = struct{}{}
		out = append(out, grp)
	}
	sort.Strings(out)
	return out
}

func detectCycleFrom(start string, groups map[string]config.ProxyGroupMeta, nodes map[string]config.ProxyNodeMeta) string {
	state := make(map[string]uint8) // 0=unvisited, 1=visiting, 2=done
	var path []string

	var dfs func(cur string) string
	dfs = func(cur string) string {
		state[cur] = 1
		path = append(path, cur)
		var nexts []string
		if g, ok := groups[cur]; ok {
			nexts = g.Proxies
		} else if n, ok := nodes[cur]; ok && strings.TrimSpace(n.DialerProxy) != "" {
			nexts = []string{strings.TrimSpace(n.DialerProxy)}
		}
		for _, nxt := range nexts {
			if isBuiltinTarget(nxt) {
				continue
			}
			if state[nxt] == 1 {
				return strings.Join(append(append([]string(nil), path...), nxt), " -> ")
			}
			if state[nxt] == 0 {
				if cyc := dfs(nxt); cyc != "" {
					return cyc
				}
			}
		}
		path = path[:len(path)-1]
		state[cur] = 2
		return ""
	}
	return dfs(start)
}

func findDialerProxyDep(start string, groups map[string]config.ProxyGroupMeta, nodes map[string]config.ProxyNodeMeta) string {
	seen := make(map[string]bool)
	queue := []string{start}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if seen[cur] || isBuiltinTarget(cur) {
			continue
		}
		seen[cur] = true
		if n, ok := nodes[cur]; ok {
			if dp := strings.TrimSpace(n.DialerProxy); dp != "" {
				return cur + "->" + dp
			}
			continue
		}
		if g, ok := groups[cur]; ok {
			for _, m := range g.Proxies {
				queue = append(queue, m)
			}
		}
	}
	return ""
}

// IsAutoGroupType reports whether a Clash/Mihomo proxy-group type selects nodes automatically.
func IsAutoGroupType(t string) bool {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "url-test", "fallback", "load-balance":
		return true
	default:
		return false
	}
}

func isBuiltinTarget(name string) bool {
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE", "GLOBAL", "RULES":
		return true
	default:
		return false
	}
}

func extractMihomoDiagnostic(stderr, stdout string, err error) string {
	raw := strings.TrimSpace(stderr)
	if raw == "" {
		raw = strings.TrimSpace(stdout)
	}
	if raw == "" && err != nil {
		raw = strings.TrimSpace(err.Error())
	}
	if raw == "" {
		return ""
	}
	lines := strings.Split(raw, "\n")
	parts := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	sanitized := redact.Text(strings.Join(parts, " | "))
	if len(sanitized) <= maxMihomoSyntaxSnippet {
		return sanitized
	}
	return truncateUTF8(sanitized, maxMihomoSyntaxSnippet-3) + "..."
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut]
}

func passFail(ok bool) string {
	if ok {
		return "pass"
	}
	return "fail"
}

func (c *Checker) buildDiffSummary(ctx context.Context, meta config.PolicyMeta, repoRules []string) DiffSummary {
	ds := DiffSummary{
		RepoGroupCount: len(meta.ProxyGroups),
		RuleDiff:       rules.DiffRules(nil, repoRules),
	}
	client := c.getClient()
	if client == nil {
		return ds
	}
	liveCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	liveRules, rErr := client.GetRules(liveCtx)
	liveProxies, pErr := client.Proxies(liveCtx)
	if rErr != nil || pErr != nil {
		return ds
	}
	ds.LiveAvailable = true
	ds.RuleDiff = rules.DiffRules(rules.RulesFromMihomo(liveRules), repoRules)

	repoMap := make(map[string]config.ProxyGroupMeta, len(meta.ProxyGroups))
	for _, g := range meta.ProxyGroups {
		repoMap[g.Name] = g
	}
	liveGroups := make(map[string]mihomo.ProxyInfo)
	for name, info := range liveProxies {
		if mihomo.IsGroupType(info.Type) && !info.Hidden && name != "GLOBAL" {
			liveGroups[name] = info
		}
	}
	ds.LiveGroupCount = len(liveGroups)

	for _, g := range meta.ProxyGroups {
		li, ok := liveGroups[g.Name]
		if !ok {
			ds.MissingInLive = append(ds.MissingInLive, g.Name)
			continue
		}
		if g.Type == "select" && g.ConfiguredFirst != "" && li.Now != "" && li.Now != g.ConfiguredFirst {
			ds.CacheDivergences = append(ds.CacheDivergences, fmt.Sprintf("%s: live=%s configured=%s", g.Name, li.Now, g.ConfiguredFirst))
		}
	}
	for name := range liveGroups {
		if _, ok := repoMap[name]; !ok {
			ds.ExtraInLive = append(ds.ExtraInLive, name)
		}
	}
	return ds
}

// Publish validates first and aborts with ErrCheckFailed if checks are not green.
// If deploy_script is not configured, it returns PublishResult{Status:"unsupported"} and ErrUnsupported.
// Raw stdout/stderr is NEVER exposed.
func (c *Checker) Publish(ctx context.Context, skipFetch bool) (PublishResult, error) {
	c.publishMu.Lock()
	defer c.publishMu.Unlock()

	if strings.TrimSpace(c.cfg.DeployScriptPath) == "" {
		return PublishResult{
			OK:           false,
			Status:       "unsupported",
			ErrorSummary: "deploy script not configured in profile",
		}, ErrUnsupported
	}
	if _, err := os.Stat(c.cfg.DeployScriptPath); err != nil {
		return PublishResult{
			OK:           false,
			Status:       "unsupported",
			ErrorSummary: "deploy script not found",
		}, ErrUnsupported
	}

	checkRes := c.runCheck(ctx)
	c.cacheMu.Lock()
	c.lastCheck = c.nowFunc().UTC()
	c.lastResult = checkRes
	c.hasLast = true
	c.cacheMu.Unlock()

	syntaxFailed := checkRes.MihomoSyntaxStatus == "fail"
	validatorFailed := checkRes.ValidatorStatus == "fail"
	if syntaxFailed || validatorFailed || checkRes.FailCount > 0 {
		msg := "config check failed; publish rejected"
		if checkRes.ErrorSummary != "" {
			msg = checkRes.ErrorSummary
		}
		return PublishResult{
			OK:           false,
			Status:       "failed",
			ErrorSummary: redact.Text(msg),
		}, ErrCheckFailed
	}

	args := []string{"-NoProfile", "-NonInteractive", "-File", c.cfg.DeployScriptPath}
	if skipFetch {
		args = append(args, "-SkipFetch")
	}

	pubCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	stdout, _, err := c.runCmd(pubCtx, c.resolveTool("pwsh", "powershell"), args...)
	if err != nil {
		return PublishResult{
			OK:           false,
			Status:       "failed",
			ErrorSummary: "publish command failed (raw output suppressed for safety)",
		}, errors.New("publish failed")
	}

	m := reDeployVerified.FindStringSubmatch(stdout)
	if m == nil {
		return PublishResult{
			OK:           false,
			Status:       "failed",
			ErrorSummary: "publish completed without verifiable HTTP summary",
		}, errors.New("publish verification summary missing")
	}

	var pr PublishResult
	pr.OK = true
	pr.Status = "ok"
	fmt.Sscanf(m[1], "%d", &pr.HTTPStatus)
	fmt.Sscanf(m[2], "%d", &pr.Bytes)
	fmt.Sscanf(m[3], "%d", &pr.RuleCount)
	if pr.HTTPStatus != 200 || pr.Bytes <= 0 || pr.RuleCount <= 0 {
		pr.OK = false
		pr.Status = "failed"
		pr.ErrorSummary = fmt.Sprintf("remote verification returned unexpected HTTP %d", pr.HTTPStatus)
		return pr, errors.New(pr.ErrorSummary)
	}
	return pr, nil
}
