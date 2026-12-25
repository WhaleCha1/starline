package coexist

import (
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestDetectCacheTTLKeyAndCloneSafety(t *testing.T) {
	var cache detectCache
	now := time.Unix(1_700_000_000, 0)
	nowFn := func() time.Time { return now }

	var listCalls atomic.Int32
	opts := DetectOptions{
		DefaultPort:         7897,
		OwnPID:              100,
		ManagedPID:          200,
		ExpectedProxyServer: "127.0.0.1:7890",
		PortChecker:         func(int) bool { return false },
		ProcessLister: func() ([]ProcessInfo, error) {
			listCalls.Add(1)
			return []ProcessInfo{{PID: 500, Name: "verge-mihomo.exe"}}, nil
		},
		AdapterLister:  func() ([]string, error) { return nil, nil },
		SysProxyReader: func() (bool, string, error) { return false, "", nil },
	}

	// First call populates cache.
	st1 := detectWithCache(opts, &cache, defaultDetectCacheTTL, nowFn)
	if listCalls.Load() != 1 {
		t.Fatalf("expected 1 probe call, got %d", listCalls.Load())
	}
	if len(st1.ExternalKernels) != 1 || st1.ExternalKernels[0] != "verge-mihomo.exe" {
		t.Fatalf("unexpected ExternalKernels: %v", st1.ExternalKernels)
	}

	// Mutating returned slice must not corrupt cached entry.
	st1.ExternalKernels[0] = "MUTATED"

	// Within 2.5s TTL -> cache hit, original value preserved.
	now = now.Add(2 * time.Second)
	st2 := detectWithCache(opts, &cache, defaultDetectCacheTTL, nowFn)
	if listCalls.Load() != 1 {
		t.Fatalf("expected cache hit within TTL, got %d probe calls", listCalls.Load())
	}
	if len(st2.ExternalKernels) != 1 || st2.ExternalKernels[0] != "verge-mihomo.exe" {
		t.Fatalf("cache slice was mutated: %v", st2.ExternalKernels)
	}

	// After TTL expires -> re-probe.
	now = now.Add(600 * time.Millisecond)
	_ = detectWithCache(opts, &cache, defaultDetectCacheTTL, nowFn)
	if listCalls.Load() != 2 {
		t.Fatalf("expected re-probe after TTL expiry, got %d calls", listCalls.Load())
	}

	// Key change (ManagedPID) -> cache miss immediately.
	opts.ManagedPID = 201
	_ = detectWithCache(opts, &cache, defaultDetectCacheTTL, nowFn)
	if listCalls.Load() != 3 {
		t.Fatalf("expected cache miss on ManagedPID change, got %d calls", listCalls.Load())
	}

	// Concurrent access safety (verified with -race).
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = detectWithCache(opts, &cache, defaultDetectCacheTTL, func() time.Time { return time.Unix(1_700_000_003, 0) })
		}()
	}
	wg.Wait()
}

func TestCheckDualStackPortInUse(t *testing.T) {
	// 1. Both tcp4 and tcp6 free -> false.
	if busy := checkDualStackPortInUse(17897, func(network, addr string) (net.Listener, error) {
		return stubListener{}, nil
	}); busy {
		t.Fatal("expected free when both tcp4 and tcp6 succeed")
	}

	// 2. tcp4 busy -> true without needing tcp6.
	var calledTCP6 bool
	if busy := checkDualStackPortInUse(17897, func(network, addr string) (net.Listener, error) {
		if network == "tcp4" {
			return nil, syscall.EADDRINUSE
		}
		calledTCP6 = true
		return stubListener{}, nil
	}); !busy || calledTCP6 {
		t.Fatalf("expected busy=true and skip tcp6, got busy=%v calledTCP6=%v", busy, calledTCP6)
	}

	// 3. tcp4 free, tcp6 returns EADDRINUSE -> true.
	if busy := checkDualStackPortInUse(17897, func(network, addr string) (net.Listener, error) {
		if network == "tcp6" {
			return nil, syscall.EADDRINUSE
		}
		return stubListener{}, nil
	}); !busy {
		t.Fatal("expected busy=true when tcp6 returns EADDRINUSE")
	}

	// 4. tcp4 free, tcp6 returns non-in-use error (e.g., IPv6 disabled) -> false.
	if busy := checkDualStackPortInUse(17897, func(network, addr string) (net.Listener, error) {
		if network == "tcp6" {
			return nil, errors.New("address family not supported by protocol")
		}
		return stubListener{}, nil
	}); busy {
		t.Fatal("expected busy=false when tcp6 is unsupported")
	}

	// 5. Real IPv6 loopback listener check when host supports [::1].
	ln6, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "not supported") {
			t.Skip("IPv6 loopback not available on host")
		}
		t.Skipf("cannot bind [::1]:0 on host: %v", err)
	}
	defer ln6.Close()
	port6 := ln6.Addr().(*net.TCPAddr).Port
	if !defaultPortInUse(port6) {
		t.Fatalf("expected defaultPortInUse(%d)=true when [::1]:%d is listening", port6, port6)
	}
}

type stubListener struct{}

func (stubListener) Accept() (net.Conn, error) { return nil, errors.New("not implemented") }
func (stubListener) Close() error              { return nil }
func (stubListener) Addr() net.Addr            { return nil }

func TestDetectMetaKeywordTightenedAndOwnAdapters(t *testing.T) {
	positives := []string{
		"Meta",
		"Meta Tunnel",
		"meta0",
		"meta-tun",
		"meta_0",
		"Starline Meta",
		"Wintun Userspace Tunnel",
		"clash-tun",
		"mihomo0",
	}
	for _, name := range positives {
		if !isTUNAdapterName(name) {
			t.Errorf("expected isTUNAdapterName(%q) = true", name)
		}
	}

	negatives := []string{
		"Ethernet",
		"Metal Ethernet",
		"MetaLink VPN",
		"Metadata Adapter",
		"Hyper-V Metadata",
		"Symmetric NIC",
		"vmnetmeta0",
		"Parameter Adapter",
	}
	for _, name := range negatives {
		if isTUNAdapterName(name) {
			t.Errorf("expected isTUNAdapterName(%q) = false", name)
		}
	}

	// Starline's own managed TUN adapter must not trigger conflict, while another external one still does.
	stOwn := Detect(DetectOptions{
		OwnAdapterNames: []string{"Starline TUN Meta"},
		PortChecker:     func(int) bool { return false },
		ProcessLister:   func() ([]ProcessInfo, error) { return nil, nil },
		AdapterLister:   func() ([]string, error) { return []string{"starline tun meta", "Ethernet"}, nil },
		SysProxyReader:  func() (bool, string, error) { return false, "", nil },
	})
	if stOwn.HasWintunAdapter || stOwn.ConflictDetected {
		t.Fatalf("expected own adapter ignored, got %+v", stOwn)
	}

	stOther := Detect(DetectOptions{
		OwnAdapterNames: []string{"Starline TUN Meta"},
		PortChecker:     func(int) bool { return false },
		ProcessLister:   func() ([]ProcessInfo, error) { return nil, nil },
		AdapterLister:   func() ([]string, error) { return []string{"Starline TUN Meta", "Meta Tunnel"}, nil },
		SysProxyReader:  func() (bool, string, error) { return false, "", nil },
	})
	if !stOther.HasWintunAdapter || !stOther.ConflictDetected {
		t.Fatalf("expected external Meta Tunnel still detected, got %+v", stOther)
	}
}

func TestDetectCacheSingleflightDedup(t *testing.T) {
	var cache detectCache
	now := time.Unix(1_700_000_100, 0)
	var nowMu sync.Mutex
	nowFn := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}

	var listCalls atomic.Int32
	started := make(chan struct{})
	var startOnce sync.Once
	release := make(chan struct{})

	opts := DetectOptions{
		DefaultPort:         7897,
		OwnPID:              100,
		ManagedPID:          200,
		ExpectedProxyServer: "127.0.0.1:7890",
		PortChecker:         func(int) bool { return false },
		ProcessLister: func() ([]ProcessInfo, error) {
			listCalls.Add(1)
			startOnce.Do(func() { close(started) })
			<-release
			return []ProcessInfo{{PID: 500, Name: "verge-mihomo.exe"}}, nil
		},
		AdapterLister:  func() ([]string, error) { return nil, nil },
		SysProxyReader: func() (bool, string, error) { return false, "", nil },
	}

	const callers = 12
	results := make([]Status, callers)
	var readyWG sync.WaitGroup
	var doneWG sync.WaitGroup
	readyWG.Add(callers)
	doneWG.Add(callers)

	for i := 0; i < callers; i++ {
		i := i
		go func() {
			defer doneWG.Done()
			readyWG.Done()
			st := detectWithCache(opts, &cache, defaultDetectCacheTTL, nowFn)
			results[i] = st
			// Mutating caller-owned slice must not affect other callers or cache.
			if len(st.ExternalKernels) > 0 {
				cp := append([]string(nil), st.ExternalKernels...)
				results[i].ExternalKernels = cp
				st.ExternalKernels[0] = "CALLER-MUTATED"
			}
		}()
	}

	readyWG.Wait()
	<-started
	time.Sleep(40 * time.Millisecond)
	close(release)
	doneWG.Wait()

	if got := listCalls.Load(); got != 1 {
		t.Fatalf("expected singleflight to deduplicate %d concurrent callers into 1 probe, got %d", callers, got)
	}
	for i, st := range results {
		if len(st.ExternalKernels) != 1 || st.ExternalKernels[0] != "verge-mihomo.exe" {
			t.Fatalf("caller %d got unexpected ExternalKernels: %v", i, st.ExternalKernels)
		}
	}

	// Expire cache and verify a subsequent call probes again.
	nowMu.Lock()
	now = now.Add(defaultDetectCacheTTL + time.Millisecond)
	nowMu.Unlock()
	_ = detectWithCache(opts, &cache, defaultDetectCacheTTL, nowFn)
	if got := listCalls.Load(); got != 2 {
		t.Fatalf("expected re-probe after TTL expiry, got %d calls", got)
	}
}
