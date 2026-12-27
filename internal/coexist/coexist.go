package coexist

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sync/singleflight"

	"starline/internal/sysproxy"
)

const (
	// DefaultMixedPort is the fallback when no mixed port is configured.
	DefaultMixedPort = 7897

	ModeExclusive     = "exclusive"
	ModeParallelTrial = "parallel_trial"

	defaultMaxPortProbe   = 64
	defaultDetectCacheTTL = 2500 * time.Millisecond
)

// ProcessInfo represents a read-only OS process snapshot entry.
type ProcessInfo struct {
	PID  int
	Name string
}

// Status summarizes read-only coexistence checks against other proxy clients on the host.
type Status struct {
	DefaultPort            int      `json:"default_port"`
	PortInUse              bool     `json:"port_in_use"`
	SuggestedParallelPort  int      `json:"suggested_parallel_port"`
	ExternalSysProxy       bool     `json:"external_sysproxy"`
	ExternalSysProxyServer string   `json:"external_sysproxy_server,omitempty"`
	ExternalAutoConfigURL  string   `json:"external_auto_config_url,omitempty"`
	ExternalKernels        []string `json:"external_kernels,omitempty"`
	HasWintunAdapter       bool     `json:"has_wintun_adapter"`
	ChecksIncomplete       bool     `json:"checks_incomplete,omitempty"`
	ConflictDetected       bool     `json:"conflict_detected"`
	RecommendedMode        string   `json:"recommended_mode"`
	Summary                string   `json:"summary"`
}

// DetectOptions configures Detect and supports dependency injection for unit tests.
type DetectOptions struct {
	// TUNPreflight requires fresh OS state and does not probe unrelated TCP ports.
	TUNPreflight        bool
	DefaultPort         int
	OwnPID              int
	ManagedPID          int
	ExpectedProxyServer string
	OwnAdapterNames     []string
	MaxPortProbe        int

	PortChecker         func(port int) bool
	ProcessLister       func() ([]ProcessInfo, error)
	AdapterLister       func() ([]string, error)
	SysProxyReader      func() (enabled bool, server string, err error)
	AutoConfigURLReader func() (string, error)
}

type detectCacheKey struct {
	defaultPort         int
	ownPID              int
	managedPID          int
	expectedProxyServer string
	ownAdapters         string
	maxPortProbe        int
}

type detectCache struct {
	mu        sync.Mutex
	key       detectCacheKey
	status    Status
	expiresAt time.Time
	valid     bool
	sf        singleflight.Group
}

func (k detectCacheKey) flightKey() string {
	return fmt.Sprintf("%d|%d|%d|%d|%d:%s|%d:%s",
		k.defaultPort,
		k.ownPID,
		k.managedPID,
		k.maxPortProbe,
		len(k.expectedProxyServer), k.expectedProxyServer,
		len(k.ownAdapters), k.ownAdapters,
	)
}

var defaultDetectCache detectCache

func (c *detectCache) get(key detectCacheKey, now time.Time) (Status, bool) {
	if c == nil {
		return Status{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.valid || c.key != key || now.After(c.expiresAt) {
		return Status{}, false
	}
	return cloneStatus(c.status), true
}

func (c *detectCache) set(key detectCacheKey, st Status, ttl time.Duration, now time.Time) {
	if c == nil || ttl <= 0 {
		return
	}
	c.mu.Lock()
	c.key = key
	c.status = cloneStatus(st)
	c.expiresAt = now.Add(ttl)
	c.valid = true
	c.mu.Unlock()
}

func cloneStatus(st Status) Status {
	if len(st.ExternalKernels) > 0 {
		copied := make([]string, len(st.ExternalKernels))
		copy(copied, st.ExternalKernels)
		st.ExternalKernels = copied
	}
	return st
}

func makeDetectCacheKey(opts DetectOptions, defaultPort, ownPID, maxProbe int) detectCacheKey {
	var adaptersKey string
	if len(opts.OwnAdapterNames) > 0 {
		norm := make([]string, 0, len(opts.OwnAdapterNames))
		for _, a := range opts.OwnAdapterNames {
			if t := strings.ToLower(strings.TrimSpace(a)); t != "" {
				norm = append(norm, t)
			}
		}
		sort.Strings(norm)
		adaptersKey = strings.Join(norm, "\x00")
	}
	return detectCacheKey{
		defaultPort:         defaultPort,
		ownPID:              ownPID,
		managedPID:          opts.ManagedPID,
		expectedProxyServer: normalizeServer(opts.ExpectedProxyServer),
		ownAdapters:         adaptersKey,
		maxPortProbe:        maxProbe,
	}
}

var knownExternalKernels = map[string]struct{}{
	"verge-mihomo.exe":       {},
	"verge-mihomo-alpha.exe": {},
	"clash-verge.exe":        {},
	"clash-meta.exe":         {},
	"mihomo.exe":             {},
	"clash.exe":              {},
	"flclash.exe":            {},
	"flclashcore.exe":        {},
	"verge-mihomo":           {},
	"clash-verge":            {},
	"clash-meta":             {},
	"mihomo":                 {},
}

var tunAdapterKeywords = []string{"wintun", "clash", "mihomo"}

// Detect performs pure read-only, unprivileged coexistence checks.
// It never writes registry keys, binds ports persistently, starts TUN, or signals processes.
// Default OS-backed calls are cached for 2.5s to avoid repeated process/interface/registry polling.
func Detect(opts DetectOptions) Status {
	useCache := !opts.TUNPreflight && opts.PortChecker == nil && opts.ProcessLister == nil && opts.AdapterLister == nil && opts.SysProxyReader == nil && opts.AutoConfigURLReader == nil
	if useCache {
		return detectWithCache(opts, &defaultDetectCache, defaultDetectCacheTTL, time.Now)
	}
	return detectUncached(opts)
}

func detectWithCache(opts DetectOptions, cache *detectCache, ttl time.Duration, now func() time.Time) Status {
	defaultPort := opts.DefaultPort
	if defaultPort <= 0 || defaultPort > 65535 {
		defaultPort = DefaultMixedPort
	}
	ownPID := opts.OwnPID
	if ownPID <= 0 {
		ownPID = os.Getpid()
	}
	maxProbe := opts.MaxPortProbe
	if maxProbe <= 0 {
		maxProbe = defaultMaxPortProbe
	}

	if cache == nil {
		return detectUncached(opts)
	}
	ts := now()
	key := makeDetectCacheKey(opts, defaultPort, ownPID, maxProbe)
	if cached, ok := cache.get(key, ts); ok {
		return cached
	}
	v, _, _ := cache.sf.Do(key.flightKey(), func() (any, error) {
		if cached, ok := cache.get(key, now()); ok {
			return cached, nil
		}
		st := detectUncached(opts)
		cache.set(key, st, ttl, now())
		return st, nil
	})
	return cloneStatus(v.(Status))
}

func detectUncached(opts DetectOptions) Status {
	defaultPort := opts.DefaultPort
	if defaultPort <= 0 || defaultPort > 65535 {
		defaultPort = DefaultMixedPort
	}
	ownPID := opts.OwnPID
	if ownPID <= 0 {
		ownPID = os.Getpid()
	}
	maxProbe := opts.MaxPortProbe
	if maxProbe <= 0 {
		maxProbe = defaultMaxPortProbe
	}

	portChecker := opts.PortChecker
	if portChecker == nil {
		portChecker = defaultPortInUse
	}
	procLister := opts.ProcessLister
	if procLister == nil {
		procLister = defaultListProcesses
	}
	adapterLister := opts.AdapterLister
	if adapterLister == nil {
		adapterLister = defaultListAdapters
	}

	st := Status{DefaultPort: defaultPort}
	if !opts.TUNPreflight {
		st.PortInUse = portChecker(defaultPort)
		if st.PortInUse && opts.PortChecker == nil && opts.ManagedPID > 0 && managedListener(defaultPort, opts.ManagedPID) {
			st.PortInUse = false
		}

		// Always pick the first free loopback TCP port above defaultPort.
		for i := 1; i <= maxProbe; i++ {
			cand := defaultPort + i
			if cand > 65535 {
				break
			}
			if !portChecker(cand) {
				st.SuggestedParallelPort = cand
				break
			}
		}
	}

	// Read-only system proxy inspection (explicit server and PAC AutoConfigURL).
	var (
		proxyEnabled bool
		proxyServer  string
		proxyPAC     string
		proxyErr     error
	)
	if opts.SysProxyReader == nil && opts.AutoConfigURLReader == nil {
		proxyEnabled, proxyServer, proxyPAC, proxyErr = defaultReadSysProxyFull()
	} else {
		if opts.SysProxyReader != nil {
			proxyEnabled, proxyServer, proxyErr = opts.SysProxyReader()
		} else {
			proxyEnabled, proxyServer, proxyErr = defaultReadSysProxy()
		}
		if opts.AutoConfigURLReader != nil {
			if pac, pacErr := opts.AutoConfigURLReader(); pacErr == nil {
				proxyPAC = pac
			} else {
				st.ChecksIncomplete = true
			}
		}
	}
	if proxyErr != nil {
		st.ChecksIncomplete = true
	} else if proxyEnabled {
		trimmed := strings.TrimSpace(proxyServer)
		if trimmed != "" && !sameLoopbackServer(trimmed, opts.ExpectedProxyServer) {
			st.ExternalSysProxy = true
			st.ExternalSysProxyServer = trimmed
		}
	}
	if trimmedPAC := strings.TrimSpace(proxyPAC); trimmedPAC != "" {
		st.ExternalSysProxy = true
		st.ExternalAutoConfigURL = trimmedPAC
	}

	// Read-only process inspection excluding own and managed child PIDs.
	if procs, err := procLister(); err == nil {
		seen := make(map[string]struct{})
		for _, p := range procs {
			if p.PID > 0 && (p.PID == ownPID || (opts.ManagedPID > 0 && p.PID == opts.ManagedPID)) {
				continue
			}
			base := strings.TrimSpace(filepath.Base(strings.ReplaceAll(p.Name, "\\", "/")))
			key := strings.ToLower(base)
			if _, ok := knownExternalKernels[key]; !ok {
				continue
			}
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			st.ExternalKernels = append(st.ExternalKernels, base)
		}
		sort.Strings(st.ExternalKernels)
	} else {
		st.ChecksIncomplete = true
	}

	// Read-only network adapter inspection.
	if adapters, err := adapterLister(); err == nil {
		var ownSet map[string]struct{}
		if len(opts.OwnAdapterNames) > 0 {
			ownSet = make(map[string]struct{}, len(opts.OwnAdapterNames))
			for _, own := range opts.OwnAdapterNames {
				if norm := strings.ToLower(strings.TrimSpace(own)); norm != "" {
					ownSet[norm] = struct{}{}
				}
			}
		}
		for _, name := range adapters {
			if _, isOwn := ownSet[strings.ToLower(strings.TrimSpace(name))]; isOwn {
				continue
			}
			if isTUNAdapterName(name) {
				st.HasWintunAdapter = true
				break
			}
		}
	} else {
		st.ChecksIncomplete = true
	}

	st.ConflictDetected = st.PortInUse || st.ExternalSysProxy || len(st.ExternalKernels) > 0 || st.HasWintunAdapter
	if st.ConflictDetected {
		st.RecommendedMode = ModeParallelTrial
		st.Summary = buildConflictSummary(st)
	} else if st.ChecksIncomplete {
		st.RecommendedMode = ModeParallelTrial
		st.Summary = "部分本机代理或网卡状态无法读取，请稍后重试。"
	} else {
		st.RecommendedMode = ModeExclusive
		st.Summary = fmt.Sprintf("未检测到其他代理客户端冲突，端口 %d 可用于独占模式。", st.DefaultPort)
	}
	return st
}

func buildConflictSummary(st Status) string {
	var reasons []string
	if len(st.ExternalKernels) > 0 {
		reasons = append(reasons, fmt.Sprintf("检测到外部代理内核进程（%s）", strings.Join(st.ExternalKernels, "、")))
	}
	if st.HasWintunAdapter {
		reasons = append(reasons, "检测到虚拟 TUN 网卡（Meta/Wintun/Clash/Mihomo）")
	}
	if st.PortInUse {
		reasons = append(reasons, fmt.Sprintf("端口 %d 已被占用", st.DefaultPort))
	}
	if st.ExternalSysProxyServer != "" {
		reasons = append(reasons, fmt.Sprintf("系统代理指向外部地址 %s", st.ExternalSysProxyServer))
	}
	if st.ExternalAutoConfigURL != "" {
		reasons = append(reasons, fmt.Sprintf("系统代理使用外部 PAC 脚本 %s", st.ExternalAutoConfigURL))
	}
	if st.SuggestedParallelPort > 0 {
		return fmt.Sprintf("%s。建议以并行试用端口 %d 启动且暂不开启 TUN。", strings.Join(reasons, "；"), st.SuggestedParallelPort)
	}
	return fmt.Sprintf("%s。建议先退出旧客户端或改用空闲端口并行试用。", strings.Join(reasons, "；"))
}

func isTUNAdapterName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	for _, kw := range tunAdapterKeywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return containsMetaToken(lower)
}

// containsMetaToken matches "meta" only as a standalone token (optionally suffixed
// with digits, e.g. "Meta", "Meta Tunnel", "meta0", "meta-tun") so unrelated adapter
// names like "Metal Ethernet", "MetaLink VPN", or "Metadata" do not false-positive.
func containsMetaToken(s string) bool {
	const token = "meta"
	offset := 0
	for {
		idx := strings.Index(s[offset:], token)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(token)
		leftOK := start == 0 || !isASCIILetterOrDigit(s[start-1])
		// Allow trailing digits (e.g. "meta0") before a token boundary.
		tail := end
		for tail < len(s) && s[tail] >= '0' && s[tail] <= '9' {
			tail++
		}
		rightOK := tail == len(s) || !isASCIILetterOrDigit(s[tail])
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
}

func isASCIILetterOrDigit(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

func defaultPortInUse(port int) bool {
	return checkDualStackPortInUse(port, net.Listen)
}

func checkDualStackPortInUse(port int, listen func(network, addr string) (net.Listener, error)) bool {
	if port < 1 || port > 65535 {
		return false
	}
	if ln4, err := listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port)); err != nil {
		return true
	} else {
		_ = ln4.Close()
	}
	if ln6, err := listen("tcp6", fmt.Sprintf("[::1]:%d", port)); err != nil {
		return isAddrInUseErr(err)
	} else {
		_ = ln6.Close()
	}
	return false
}

func isAddrInUseErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.EADDRINUSE) {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "address already in use") ||
		strings.Contains(lower, "only one usage of each socket address")
}

func defaultListAdapters() ([]string, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	return activeAdapterNames(ifaces), nil
}

func activeAdapterNames(ifaces []net.Interface) []string {
	out := make([]string, 0, len(ifaces))
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		if name := strings.TrimSpace(iface.Name); name != "" {
			out = append(out, name)
		}
	}
	return out
}

func defaultReadSysProxy() (bool, string, error) {
	enabled, server, _, err := defaultReadSysProxyFull()
	return enabled, server, err
}

func defaultReadSysProxyFull() (bool, string, string, error) {
	b := sysproxy.DefaultBackend()
	if b == nil || !b.Supported() {
		return false, "", "", nil
	}
	cur, err := b.Read()
	if err != nil {
		return false, "", "", err
	}
	return cur.Enabled, cur.Server, cur.AutoConfigURL, nil
}

func sameLoopbackServer(a, b string) bool {
	na := normalizeServer(a)
	nb := normalizeServer(b)
	if na == "" || nb == "" {
		return false
	}
	return na == nb
}

func normalizeServer(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimPrefix(s, "https://")
	if idx := strings.IndexByte(s, '/'); idx >= 0 {
		s = s[:idx]
	}
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		return s
	}
	if host == "localhost" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// ManagedListener checks whether a supervised kernel owns the loopback listener.
func ManagedListener(port, pid int) bool { return managedListener(port, pid) }
