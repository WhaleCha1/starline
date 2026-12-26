package kernel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"starline/internal/mihomo"
)

func TestManagedStopPreemptsSlowPreflight(t *testing.T) {
	exe := buildSlowPreflightFakeMihomo(t)
	dataDir := t.TempDir()
	coreDir := filepath.Join(dataDir, "core")
	cfgDir := filepath.Join(dataDir, "config")
	if err := os.MkdirAll(coreDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(coreDir, "hang-preflight"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	activePath := filepath.Join(cfgDir, "active.yaml")
	writeYAML(t, activePath, "mixed-port: 0\n")

	mgr := NewManagedMihomoAdapter(ManagedOptions{
		ExePath:        exe,
		DataDir:        dataDir,
		PreferredPort:  freeTCPPort(t),
		PortStrategy:   PortStrategyStrict,
		ControllerPort: freeTCPPort(t),
	})
	mgr.preflightTimeout = 10 * time.Second

	startDone := make(chan error, 1)
	go func() {
		startDone <- mgr.Start(context.Background())
	}()

	// Wait deterministically until the fake binary enters its sleeping -t preflight.
	startedMarker := filepath.Join(coreDir, "preflight-started")
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(startedMarker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for fake preflight to start")
		}
		time.Sleep(5 * time.Millisecond)
	}

	stopStart := time.Now()
	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := mgr.Stop(stopCtx); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if elapsed := time.Since(stopStart); elapsed > 1500*time.Millisecond {
		t.Fatalf("Stop stalled behind Start preflight for %v", elapsed)
	}

	select {
	case err := <-startDone:
		if err == nil {
			t.Fatal("expected preempted Start to return error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Start did not exit promptly after Stop")
	}

	st, _ := mgr.Status(context.Background())
	if st.State != StateStopped {
		t.Fatalf("expected StateStopped after Stop, got %q", st.State)
	}
}

func TestManagedRollbackPreservesLiveCredentialsAndGuardsStarting(t *testing.T) {
	exe := buildFakeMihomo(t)
	dataDir := t.TempDir()
	cfgDir := filepath.Join(dataDir, "config")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	activePath := filepath.Join(cfgDir, "active.yaml")
	v2Path := filepath.Join(t.TempDir(), "v2.yaml")
	writeYAML(t, activePath, "fake-version: v1\n")
	writeYAML(t, v2Path, "fake-version: v2\n")

	mgr := NewManagedMihomoAdapter(ManagedOptions{
		ExePath:        exe,
		DataDir:        dataDir,
		PreferredPort:  freeTCPPort(t),
		PortStrategy:   PortStrategyStrict,
		ControllerPort: freeTCPPort(t),
	})
	ctx := context.Background()

	// Guard Rollback during StateStarting.
	mgr.setState(StateStarting)
	if err := mgr.Rollback(ctx); !errors.Is(err, ErrKernelStarting) {
		t.Fatalf("Rollback in StateStarting: got %v, want ErrKernelStarting", err)
	}
	mgr.setState(StateStopped)

	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start 1: %v", err)
	}
	if err := mgr.ReloadConfig(ctx, v2Path); err != nil {
		t.Fatalf("ReloadConfig v2: %v", err)
	}
	// Stop and Start again so controller port & CSPRNG secret rotate while last_good.yaml holds run 1 values.
	if err := mgr.Stop(ctx); err != nil {
		t.Fatalf("Stop 1: %v", err)
	}
	mgr.opts.ControllerPort = freeTCPPort(t)
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start 2: %v", err)
	}
	defer func() { _ = mgr.Stop(context.Background()) }()

	mgr.mu.RLock()
	liveSecret := mgr.secret
	liveCtrlPort := mgr.controllerPort
	mgr.mu.RUnlock()

	if err := mgr.Rollback(ctx); err != nil {
		t.Fatalf("Rollback after restart: %v", err)
	}

	st, err := mgr.Status(ctx)
	if err != nil || !st.Connected || st.Version != "v1" {
		t.Fatalf("expected connected v1 after Rollback, got st=%+v err=%v", st, err)
	}
	activeBytes, err := os.ReadFile(activePath)
	if err != nil {
		t.Fatal(err)
	}
	content := string(activeBytes)
	if !strings.Contains(content, liveSecret) {
		t.Fatal("active.yaml lost live controller secret after Rollback")
	}
	if wantCtrl := fmt.Sprintf("127.0.0.1:%d", liveCtrlPort); !strings.Contains(content, wantCtrl) {
		t.Fatalf("active.yaml lost live controller %s after Rollback", wantCtrl)
	}
}

func TestManagedWatchLoopConcurrentReloadRollbackRace(t *testing.T) {
	exe := buildFakeMihomo(t)
	dataDir := t.TempDir()
	cfgDir := filepath.Join(dataDir, "config")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	activePath := filepath.Join(cfgDir, "active.yaml")
	goodPath := filepath.Join(t.TempDir(), "good.yaml")
	crashCfg := "fake-version: crash-v1\nfake-crash-after-ms: 200\nfake-exit-code: 2\n"
	writeYAML(t, activePath, crashCfg)
	writeYAML(t, goodPath, crashCfg)

	mgr := NewManagedMihomoAdapter(ManagedOptions{
		ExePath:        exe,
		DataDir:        dataDir,
		PreferredPort:  freeTCPPort(t),
		PortStrategy:   PortStrategyAutoFallback,
		ControllerPort: freeTCPPort(t),
		MaxRestarts:    6,
		Backoff:        []time.Duration{20 * time.Millisecond},
	})
	mgr.backoffJitterFn = func(d time.Duration) time.Duration { return d }

	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
				if id == 0 {
					_ = mgr.ReloadConfig(ctx, goodPath)
				} else {
					_ = mgr.Rollback(ctx)
				}
				cancel()
				time.Sleep(10 * time.Millisecond)
			}
		}(i)
	}

	time.Sleep(250 * time.Millisecond)
	close(stop)
	wg.Wait()
	_ = mgr.Stop(context.Background())
}

type blockingStatusServiceClient struct {
	fakeServiceClient
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingStatusServiceClient) Status(ctx context.Context) (ServiceStatus, error) {
	b.once.Do(func() { close(b.entered) })
	<-b.release
	return b.fakeServiceClient.Status(ctx)
}

func TestServiceAdapterDiskFirstStaleStatusAndSwitchSync(t *testing.T) {
	const sec1 = "svc-wave1-secret-1111111111111111"
	const sec2 = "svc-wave1-secret-2222222222222222"
	ctrl1 := newFakeController(t, sec1, "v1.19.1")
	ctrl2 := newFakeController(t, sec2, "v1.19.2")

	dir := t.TempDir()
	activePath := filepath.Join(dir, "active.yaml")
	cfgV1 := []byte("mixed-port: 7899\nmode: rule\n")
	cfgV2 := []byte("mixed-port: 7899\nmode: global\n")
	if err := os.WriteFile(activePath, cfgV1, 0o600); err != nil {
		t.Fatal(err)
	}

	fake := &blockingStatusServiceClient{
		fakeServiceClient: fakeServiceClient{
			startResp: ServiceStatus{
				Running:       true,
				State:         StateRunning,
				PID:           1001,
				ControllerURL: ctrl1.URL,
				Secret:        sec1,
				MixedPort:     7899,
				KernelVersion: "v1.19.1",
			},
			statusResp: ServiceStatus{
				Running:       true,
				State:         StateRunning,
				PID:           1001,
				ControllerURL: ctrl1.URL,
				Secret:        sec1,
				MixedPort:     7899,
				KernelVersion: "v1.19.1",
			},
		},
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}

	var clientUpdates atomic.Int32
	var lastUpdatedClient atomic.Pointer[mihomo.Client]
	adapter := NewServiceMihomoAdapter(fake, ServiceAdapterOptions{
		MixedPort:        7899,
		ActiveConfigPath: activePath,
		OnClientChange: func(c *mihomo.Client) {
			clientUpdates.Add(1)
			lastUpdatedClient.Store(c)
		},
	})

	// 1. Start reads cfgV1; Stop; modify active.yaml offline to cfgV2; Start must push cfgV2 (not stale cache).
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start 1: %v", err)
	}
	if !bytes.Equal(fake.startYAML, cfgV1) {
		t.Fatalf("Start 1 YAML = %q, want %q", fake.startYAML, cfgV1)
	}
	c1 := adapter.Client()
	if c1 == nil || lastUpdatedClient.Load() != c1 {
		t.Fatal("expected OnClientChange with initial client")
	}

	// 2. Stall Status() across Stop(); stale Running:true response must NOT resurrect StateRunning or client.
	statusDone := make(chan Status, 1)
	go func() {
		st, _ := adapter.Status(context.Background())
		statusDone <- st
	}()
	<-fake.entered
	if err := adapter.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	close(fake.release)
	st := <-statusDone
	if st.State != StateStopped || adapter.Client() != nil || lastUpdatedClient.Load() != nil {
		t.Fatalf("stale Status resurrected state/client: st=%+v client=%v", st, adapter.Client())
	}

	if err := os.WriteFile(activePath, cfgV2, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start 2: %v", err)
	}
	if !bytes.Equal(fake.startYAML, cfgV2) {
		t.Fatalf("Start 2 used stale cached YAML %q, want disk %q", fake.startYAML, cfgV2)
	}

	// 3. SwitchMixedPort returning mismatched port after svc.Start must STILL sync live client & fire OnClientChange.
	newPort := freeTCPPort(t)
	wrongPort := newPort + 1
	fake.mu.Lock()
	fake.startResp = ServiceStatus{
		Running:       true,
		State:         StateRunning,
		PID:           2002,
		ControllerURL: ctrl2.URL,
		Secret:        sec2,
		MixedPort:     wrongPort,
		KernelVersion: "v1.19.2",
	}
	fake.mu.Unlock()
	prevClient := adapter.Client()
	beforeUpdates := clientUpdates.Load()

	err := adapter.SwitchMixedPort(context.Background(), newPort)
	if err == nil || !strings.Contains(err.Error(), "reported mixed-port") {
		t.Fatalf("expected mismatch error from SwitchMixedPort, got %v", err)
	}
	if adapter.Client() == nil || adapter.Client() == prevClient {
		t.Fatal("expected SwitchMixedPort to sync new client even on port mismatch error")
	}
	if clientUpdates.Load() <= beforeUpdates || lastUpdatedClient.Load() != adapter.Client() {
		t.Fatal("expected OnClientChange to fire for rotated client during SwitchMixedPort")
	}
	ver, err := adapter.Client().Version(context.Background())
	if err != nil || ver.Version != "v1.19.2" {
		t.Fatalf("rotated client failed Version check: ver=%+v err=%v", ver, err)
	}
}

func TestSwitchableManagerRetainsPortPolicyAcrossSwaps(t *testing.T) {
	managed := NewManagedMihomoAdapter(ManagedOptions{DataDir: t.TempDir(), PreferredPort: 7897})
	svc := NewServiceMihomoAdapter(&fakeServiceClient{}, ServiceAdapterOptions{MixedPort: 7897})
	sw := NewSwitchableManager(managed)

	sw.SetPortPolicy(PortStrategyStrict, 7905)
	sw.Swap(svc)
	strat, pref, shifted := svc.PortPolicy()
	if strat != PortStrategyStrict || pref != 7905 || shifted {
		t.Fatalf("service adapter did not inherit retained policy: %q %d %v", strat, pref, shifted)
	}

	sw.SetPortPolicy(PortStrategyAutoFallback, 7910)
	sw.Swap(managed)
	strat, pref, shifted = managed.PortPolicy()
	if strat != PortStrategyAutoFallback || pref != 7910 || shifted {
		t.Fatalf("managed adapter lost policy set while in service mode: %q %d %v", strat, pref, shifted)
	}
}

func TestServiceAdapterProtocolAndUpgradeKernelCapability(t *testing.T) {
	ctx := context.Background()
	fake := &fakeServiceClient{
		statusResp: ServiceStatus{
			Running:         false,
			State:           StateStopped,
			ServiceVersion:  "0.2.0",
			ProtocolVersion: 1,
			Capabilities:    []string{"status", "start", "stop"},
		},
	}
	svc := NewServiceMihomoAdapter(fake, ServiceAdapterOptions{MixedPort: 7897})
	sw := NewSwitchableManager(svc)

	// Before Status, capability fails closed.
	if sw.SupportsUpgradeKernel() || sw.ProtocolVersion() != 0 {
		t.Fatalf("expected fail-closed capability before Status, got cap=%v proto=%d", sw.SupportsUpgradeKernel(), sw.ProtocolVersion())
	}

	// Status without upgrade_kernel keeps SupportsUpgradeKernel false.
	if _, err := sw.Status(ctx); err != nil {
		t.Fatalf("Status (no upgrade_kernel): %v", err)
	}
	if sw.SupportsUpgradeKernel() || sw.ProtocolVersion() != 1 || sw.ServiceVersion() != "0.2.0" {
		t.Fatalf("unexpected metadata without upgrade_kernel: cap=%v proto=%d ver=%q", sw.SupportsUpgradeKernel(), sw.ProtocolVersion(), sw.ServiceVersion())
	}

	// Start/Reload status omitting Capabilities/ProtocolVersion must preserve previously advertised values.
	fake.mu.Lock()
	fake.startResp = ServiceStatus{Running: false, State: StateStopped}
	fake.mu.Unlock()
	if err := sw.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if sw.ProtocolVersion() != 1 || sw.SupportsUpgradeKernel() {
		t.Fatalf("expected Start without capability slice to preserve proto=1/cap=false, got proto=%d cap=%v", sw.ProtocolVersion(), sw.SupportsUpgradeKernel())
	}

	// Status advertising upgrade_kernel enables SupportsUpgradeKernel true.
	fake.mu.Lock()
	fake.statusResp.ProtocolVersion = 2
	fake.statusResp.Capabilities = []string{"status", "start", "stop", "upgrade_kernel"}
	fake.mu.Unlock()
	if _, err := sw.Status(ctx); err != nil {
		t.Fatalf("Status (with upgrade_kernel): %v", err)
	}
	if !sw.SupportsUpgradeKernel() || sw.ProtocolVersion() != 2 {
		t.Fatalf("expected SupportsUpgradeKernel=true proto=2, got cap=%v proto=%d", sw.SupportsUpgradeKernel(), sw.ProtocolVersion())
	}

	// Explicitly empty non-nil Capabilities revokes upgrade_kernel.
	fake.mu.Lock()
	fake.statusResp.Capabilities = []string{}
	fake.mu.Unlock()
	if _, err := sw.Status(ctx); err != nil {
		t.Fatalf("Status (empty caps): %v", err)
	}
	if sw.SupportsUpgradeKernel() {
		t.Fatal("expected explicit empty Capabilities slice to clear SupportsUpgradeKernel")
	}

	// Swapping back to ManagedMihomoAdapter reports false/0.
	managed := NewManagedMihomoAdapter(ManagedOptions{DataDir: t.TempDir()})
	sw.Swap(managed)
	if sw.SupportsUpgradeKernel() || sw.ProtocolVersion() != 0 || sw.ServiceVersion() != "" {
		t.Fatalf("expected managed adapter capability defaults (false/0/\"\"), got cap=%v proto=%d ver=%q", sw.SupportsUpgradeKernel(), sw.ProtocolVersion(), sw.ServiceVersion())
	}
}
