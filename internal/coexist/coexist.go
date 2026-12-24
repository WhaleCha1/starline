package coexist

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"starline/internal/sysproxy"
)

const (
	// DefaultMixedPort is the default Clash Verge Rev mixed proxy port.
	DefaultMixedPort = 7897

	ModeExclusive     = "exclusive"
	ModeParallelTrial = "parallel_trial"

	defaultMaxPortProbe = 64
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
	ExternalKernels        []string `json:"external_kernels,omitempty"`
	HasWintunAdapter       bool     `json:"has_wintun_adapter"`
	ConflictDetected       bool     `json:"conflict_detected"`
	RecommendedMode        string   `json:"recommended_mode"`
	Summary                string   `json:"summary"`
}

// DetectOptions configures Detect and supports dependency injection for unit tests.
type DetectOptions struct {
	DefaultPort         int
	OwnPID              int
	ManagedPID          int
	ExpectedProxyServer string
	MaxPortProbe        int

	PortChecker    func(port int) bool
	ProcessLister  func() ([]ProcessInfo, error)
	AdapterLister  func() ([]string, error)
	SysProxyReader func() (enabled bool, server string, err error)
}

var knownExternalKernels = map[string]struct{}{
	"verge-mihomo.exe":        {},
	"verge-mihomo-alpha.exe":  {},
	"clash-verge.exe":         {},
	"clash-verge-service.exe": {},
	"clash-meta.exe":          {},
	"mihomo.exe":              {},
	"clash.exe":               {},
	"flclash.exe":             {},
	"flclashcore.exe":         {},
	"verge-mihomo":            {},
	"clash-verge":             {},
	"clash-meta":              {},
	"mihomo":                  {},
}

var tunAdapterKeywords = []string{"meta", "wintun", "clash", "mihomo"}

// Detect performs pure read-only, unprivileged coexistence checks.
// It never writes registry keys, binds ports persistently, starts TUN, or signals processes.
func Detect(opts DetectOptions) Status {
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
	sysProxyReader := opts.SysProxyReader
	if sysProxyReader == nil {
		sysProxyReader = defaultReadSysProxy
	}

	st := Status{
		DefaultPort: defaultPort,
		PortInUse:   portChecker(defaultPort),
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

	// Read-only system proxy inspection.
	if enabled, server, err := sysProxyReader(); err == nil && enabled {
		trimmed := strings.TrimSpace(server)
		if trimmed != "" && !sameLoopbackServer(trimmed, opts.ExpectedProxyServer) {
			st.ExternalSysProxy = true
			st.ExternalSysProxyServer = trimmed
		}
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
	}

	// Read-only network adapter inspection.
	if adapters, err := adapterLister(); err == nil {
		for _, name := range adapters {
			lower := strings.ToLower(name)
			for _, kw := range tunAdapterKeywords {
				if strings.Contains(lower, kw) {
					st.HasWintunAdapter = true
					break
				}
			}
			if st.HasWintunAdapter {
				break
			}
		}
	}

	st.ConflictDetected = st.PortInUse || st.ExternalSysProxy || len(st.ExternalKernels) > 0 || st.HasWintunAdapter
	if st.ConflictDetected {
		st.RecommendedMode = ModeParallelTrial
		st.Summary = buildConflictSummary(st)
	} else {
		st.RecommendedMode = ModeExclusive
		st.Summary = fmt.Sprintf("未检测到其他代理客户端冲突，默认端口 %d 空闲，可直接使用独占模式。", st.DefaultPort)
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
		reasons = append(reasons, fmt.Sprintf("默认端口 %d 已被占用", st.DefaultPort))
	}
	if st.ExternalSysProxy {
		reasons = append(reasons, fmt.Sprintf("系统代理指向外部地址 %s", st.ExternalSysProxyServer))
	}
	if st.SuggestedParallelPort > 0 {
		return fmt.Sprintf("%s。建议以并行试用端口 %d 启动且暂不开启 TUN。", strings.Join(reasons, "；"), st.SuggestedParallelPort)
	}
	return fmt.Sprintf("%s。建议先退出旧客户端或改用空闲端口并行试用。", strings.Join(reasons, "；"))
}

func defaultPortInUse(port int) bool {
	if port < 1 || port > 65535 {
		return false
	}
	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return true
	}
	_ = ln.Close()
	return false
}

func defaultListAdapters() ([]string, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(ifaces))
	for _, iface := range ifaces {
		if name := strings.TrimSpace(iface.Name); name != "" {
			out = append(out, name)
		}
	}
	return out, nil
}

func defaultReadSysProxy() (bool, string, error) {
	b := sysproxy.DefaultBackend()
	if b == nil || !b.Supported() {
		return false, "", nil
	}
	cur, err := b.Read()
	if err != nil {
		return false, "", err
	}
	return cur.Enabled, cur.Server, nil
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
