package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"starline/internal/events"
	"starline/internal/kernel"
	"starline/internal/logging"
	"starline/internal/mihomo"
	"starline/internal/sysproxy"
)

type fakeSysProxyBackend struct {
	settings sysproxy.ProxySettings
}

func (f *fakeSysProxyBackend) Supported() bool                       { return true }
func (f *fakeSysProxyBackend) Read() (sysproxy.ProxySettings, error) { return f.settings, nil }
func (f *fakeSysProxyBackend) Write(s sysproxy.ProxySettings) error  { f.settings = s; return nil }
func (f *fakeSysProxyBackend) Notify() error                         { return nil }

type recoveryStubKernel struct {
	status      kernel.Status
	caps        kernel.Capabilities
	client      *mihomo.Client
	startCalls  atomic.Int32
	startErr    error
	statusCalls atomic.Int32
	onStatus    func(context.Context, int32) (kernel.Status, error)
	onStart     func()
}

func (s *recoveryStubKernel) Mode() string                      { return s.status.Mode }
func (s *recoveryStubKernel) ProxyURL() string                  { return "" }
func (s *recoveryStubKernel) Capabilities() kernel.Capabilities { return s.caps }
func (s *recoveryStubKernel) Status(ctx context.Context) (kernel.Status, error) {
	n := s.statusCalls.Add(1)
	if s.onStatus != nil {
		return s.onStatus(ctx, n)
	}
	return s.status, nil
}
func (s *recoveryStubKernel) Client() *mihomo.Client { return s.client }
func (s *recoveryStubKernel) Start(context.Context) error {
	s.startCalls.Add(1)
	if s.onStart != nil {
		s.onStart()
	}
	return s.startErr
}
func (s *recoveryStubKernel) Stop(context.Context) error                 { return nil }
func (s *recoveryStubKernel) Reload(context.Context, string) error       { return nil }
func (s *recoveryStubKernel) ReloadConfig(context.Context, string) error { return nil }
func (s *recoveryStubKernel) SetTUN(context.Context, bool) error         { return nil }
func (s *recoveryStubKernel) MixedPort() int                             { return s.status.MixedPort }
func (s *recoveryStubKernel) ActiveConfigPath() string                   { return "" }
func (s *recoveryStubKernel) LastGoodPath() string                       { return "" }
func (s *recoveryStubKernel) Rollback(context.Context) error             { return nil }
func (s *recoveryStubKernel) SwitchMixedPort(context.Context, int) error { return nil }

func TestRuntimeCoordinatorStateAndEvents(t *testing.T) {
	bus := events.NewBus(32)
	defer bus.Close()

	var refreshCount atomic.Int32
	coord := NewRuntimeCoordinator(RuntimeCoordinatorOptions{
		EventBus: bus,
		RefreshTray: func() {
			refreshCount.Add(1)
		},
	})

	sub, cancel := bus.Subscribe()
	defer cancel()

	// Routing mode canonicalization & invalid mode ignored.
	coord.SetRoutingMode("GLOBAL")
	if got := coord.RoutingMode(); got != "global" {
		t.Fatalf("RoutingMode() = %q, want global", got)
	}
	coord.SetRoutingMode("invalid-mode")
	if got := coord.RoutingMode(); got != "global" {
		t.Fatalf("RoutingMode() after invalid = %q, want global", got)
	}

	// Service availability emits only on state change.
	coord.SetServiceAvailable(true)
	coord.SetServiceAvailable(true)
	if !coord.ServiceAvailable() {
		t.Fatal("ServiceAvailable() = false, want true")
	}

	// Snapshot reflects updated state without blocking.
	_, rawSnap := bus.Snapshot()
	snap, ok := rawSnap.(map[string]any)
	if !ok {
		t.Fatalf("Snapshot type = %T, want map[string]any", rawSnap)
	}
	if snap["routing_mode"] != "global" || snap["service_available"] != true {
		t.Fatalf("unexpected snapshot: %#v", snap)
	}

	// Drain expected events.
	var types []string
	for len(types) < 2 {
		select {
		case ev := <-sub.C():
			types = append(types, ev.Type)
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for events, got %v", types)
		}
	}
	if types[0] != events.TypeRoutingMode || types[1] != events.TypeServiceState {
		t.Fatalf("event types = %v, want [%s %s]", types, events.TypeRoutingMode, events.TypeServiceState)
	}
	if refreshCount.Load() == 0 {
		t.Fatal("expected tray refresh callback on routing mode change")
	}
}

func TestRuntimeCoordinatorRecoverDebounceFlushAndDegradedStart(t *testing.T) {
	var dnsFlushes, fakeIPFlushes atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cache/dns/flush":
			dnsFlushes.Add(1)
			w.WriteHeader(http.StatusNoContent)
		case "/cache/fakeip/flush":
			fakeIPFlushes.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer ts.Close()

	mc := mihomo.NewClient(ts.URL, "")
	km := &recoveryStubKernel{
		caps: kernel.Capabilities{ManageLifecycle: true},
		status: kernel.Status{
			Mode:      "managed",
			State:     kernel.StateDegraded,
			Connected: false,
			MixedPort: 7890,
		},
	}
	km.onStart = func() {
		km.status.State = kernel.StateRunning
		km.status.Connected = true
		km.client = mc
	}

	logMgr, err := logging.NewManager(t.TempDir(), "info")
	if err != nil {
		t.Fatalf("logging.NewManager: %v", err)
	}
	defer func() { _ = logMgr.Close() }()

	bus := events.NewBus(32)
	defer bus.Close()
	sub, cancel := bus.Subscribe(events.TypeRecovery, events.TypeKernelState)
	defer cancel()

	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	var refreshCount atomic.Int32
	coord := NewRuntimeCoordinator(RuntimeCoordinatorOptions{
		EventBus:  bus,
		KernelMgr: km,
		LogMgr:    logMgr,
		SpawnBG: func(fn func()) bool {
			// Run synchronously in test? No, avoid blocking on log stream; skip StreamLogs loop.
			return false
		},
		RefreshTray: func() {
			refreshCount.Add(1)
		},
		RecoverMinInterval: 2 * time.Second,
		RecoverNowFn:       func() time.Time { return now },
	})

	ok, detail := coord.Recover(context.Background(), "resume")
	if !ok {
		t.Fatalf("Recover() ok = false, detail = %q", detail)
	}
	if km.startCalls.Load() != 1 {
		t.Fatalf("Start calls = %d, want 1", km.startCalls.Load())
	}
	if dnsFlushes.Load() != 1 || fakeIPFlushes.Load() != 1 {
		t.Fatalf("flushes dns=%d fakeip=%d, want 1/1", dnsFlushes.Load(), fakeIPFlushes.Load())
	}
	if !strings.Contains(detail, "started_from_degraded") || !strings.Contains(detail, "client_resynced") {
		t.Fatalf("unexpected recovery detail: %q", detail)
	}
	if refreshCount.Load() < 1 {
		t.Fatal("expected tray refresh on Recover")
	}

	// Second call inside 2s window is debounced.
	now = now.Add(500 * time.Millisecond)
	ok2, detail2 := coord.Recover(context.Background(), "netchange")
	if ok2 || detail2 != "debounced" {
		t.Fatalf("second Recover = (%v, %q), want (false, debounced)", ok2, detail2)
	}

	// After 2s window, runs again.
	now = now.Add(2 * time.Second)
	ok3, _ := coord.Recover(context.Background(), "netchange")
	if !ok3 {
		t.Fatal("third Recover after debounce window failed")
	}
	if dnsFlushes.Load() != 2 || fakeIPFlushes.Load() != 2 {
		t.Fatalf("flushes after 3rd recover dns=%d fakeip=%d, want 2/2", dnsFlushes.Load(), fakeIPFlushes.Load())
	}

	// Verify recovery and kernel_state events arrived.
	var sawKernel, sawRecovery bool
	timeout := time.After(time.Second)
	for !(sawKernel && sawRecovery) {
		select {
		case ev := <-sub.C():
			if ev.Type == events.TypeKernelState {
				sawKernel = true
			}
			if ev.Type == events.TypeRecovery {
				sawRecovery = true
			}
		case <-timeout:
			t.Fatalf("missing events: sawKernel=%v sawRecovery=%v", sawKernel, sawRecovery)
		}
	}
}

func TestRecoveryConfirmsServiceStateBeforeRestart(t *testing.T) {
	degraded := kernel.Status{Mode: "service", State: kernel.StateDegraded}
	running := kernel.Status{Mode: "service", State: kernel.StateRunning, Connected: true}
	stopped := kernel.Status{Mode: "service", State: kernel.StateStopped}
	type reply struct {
		status kernel.Status
		err    error
	}
	timeout := reply{degraded, context.DeadlineExceeded}
	for _, tc := range []struct {
		name    string
		replies []reply
		starts  int32
		ok      bool
	}{
		{"transient pipe failure", []reply{timeout, {status: running}}, 0, true},
		{"pipe unavailable", []reply{timeout, timeout}, 0, false},
		{"intentionally stopped", []reply{{status: stopped}}, 0, true},
		{"confirmed degraded", []reply{timeout, {status: degraded}, {status: running}}, 1, true},
		{"failed verification", []reply{{status: degraded}, {running, context.DeadlineExceeded}}, 1, false},
		{"stopped after start", []reply{{status: degraded}, {status: stopped}}, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			km := &recoveryStubKernel{caps: kernel.Capabilities{ManageLifecycle: true}}
			km.onStatus = func(_ context.Context, n int32) (kernel.Status, error) {
				r := tc.replies[n-1]
				return r.status, r.err
			}
			coord := NewRuntimeCoordinator(RuntimeCoordinatorOptions{KernelMgr: km})
			sub, cancel := coord.EventBus().Subscribe(events.TypeRecovery)
			defer cancel()
			ok, detail := coord.Recover(t.Context(), "resume")
			if ok != tc.ok || km.startCalls.Load() != tc.starts || int(km.statusCalls.Load()) != len(tc.replies) {
				t.Fatalf("ok=%v detail=%q starts=%d status=%d", ok, detail, km.startCalls.Load(), km.statusCalls.Load())
			}
			ev := (<-sub.C()).Data.(map[string]any)
			if ev["ok"] != ok || (!ok && (ev["connected"] == true || strings.Contains(detail, "started_from_degraded"))) {
				t.Fatalf("misleading recovery event: %+v", ev)
			}
		})
	}
}

func TestRecoveryVerifiesSlowStartWithFreshDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		km := &recoveryStubKernel{caps: kernel.Capabilities{ManageLifecycle: true}}
		km.onStatus = func(ctx context.Context, n int32) (kernel.Status, error) {
			if n == 1 {
				return kernel.Status{State: kernel.StateDegraded}, nil
			}
			return kernel.Status{State: kernel.StateRunning, Connected: true}, ctx.Err()
		}
		km.onStart = func() { time.Sleep(6 * time.Second) }
		coord := NewRuntimeCoordinator(RuntimeCoordinatorOptions{KernelMgr: km})
		if ok, detail := coord.Recover(t.Context(), "netchange"); !ok || !strings.Contains(detail, "started_from_degraded") {
			t.Fatalf("slow start not verified: ok=%v detail=%q", ok, detail)
		}
	})
}

func TestNetworkChangeDuringFailedResumeRetriesOnlyOnce(t *testing.T) {
	km := &recoveryStubKernel{caps: kernel.Capabilities{ManageLifecycle: true}}
	checking := make(chan struct{})
	release := make(chan struct{})
	km.onStatus = func(_ context.Context, n int32) (kernel.Status, error) {
		if n == 2 {
			close(checking)
			<-release
		}
		if n <= 2 {
			return kernel.Status{State: kernel.StateDegraded}, context.DeadlineExceeded
		}
		return kernel.Status{State: kernel.StateRunning, Connected: true}, nil
	}
	now := time.Now()
	coord := NewRuntimeCoordinator(RuntimeCoordinatorOptions{
		KernelMgr: km, RecoverNowFn: func() time.Time { return now },
	})
	done := make(chan bool, 1)
	go func() {
		ok, _ := coord.Recover(t.Context(), "resume")
		done <- ok
	}()
	<-checking
	// The interface settles during wake, before the 2s cooldown expires.
	change := make(chan bool, 1)
	go func() {
		ok, _ := coord.Recover(t.Context(), "netchange")
		change <- ok
	}()
	close(release)
	if <-done || !<-change || km.startCalls.Load() != 0 || km.statusCalls.Load() != 3 {
		t.Fatalf("unexpected recovery sequence: starts=%d status=%d", km.startCalls.Load(), km.statusCalls.Load())
	}
	if ok, detail := coord.Recover(t.Context(), "netchange"); ok || detail != "debounced" {
		t.Fatalf("duplicate recovery not suppressed: %v %s", ok, detail)
	}
}

func TestTraySysProxyOwnedOnlyAndResumeTriggersRecovery(t *testing.T) {
	logMgr, err := logging.NewManager(t.TempDir(), "info")
	if err != nil {
		t.Fatalf("logging.NewManager: %v", err)
	}
	defer func() { _ = logMgr.Close() }()

	// External proxy enabled (not owned / not dirty) -> SysProxyEnabled MUST be false.
	backend := &fakeSysProxyBackend{
		settings: sysproxy.ProxySettings{Enabled: true, Server: "127.0.0.1:7897"},
	}
	spMgr := sysproxy.NewManager(t.TempDir(), backend)

	bus := events.NewBus(16)
	defer bus.Close()
	sub, cancel := bus.Subscribe(events.TypeSysProxyState, events.TypeRecovery)
	defer cancel()

	km := &recoveryStubKernel{
		status: kernel.Status{
			Mode:      "managed",
			State:     kernel.StateRunning,
			Connected: true,
			MixedPort: 7890,
		},
	}
	coord := NewRuntimeCoordinator(RuntimeCoordinatorOptions{
		EventBus:    bus,
		KernelMgr:   km,
		SysProxyMgr: spMgr,
		LogMgr:      logMgr,
	})
	coord.SetRoutingMode("direct")

	var tooltip string
	cfg := buildTrayConfig(context.Background(), trayWiring{
		kernelMgr:   km,
		sysProxyMgr: spMgr,
		enableSysProxy: func(context.Context) error {
			return spMgr.EnableIfAvailable("127.0.0.1:7890", "", false)
		},
		logMgr: logMgr,
		coord:  coord,
	}, func(tip string) { tooltip = tip })

	if cfg.SysProxyEnabled() {
		t.Fatal("SysProxyEnabled() = true for external unowned proxy, want false")
	}

	cfg.OnToggleSysProxy()
	if cfg.SysProxyEnabled() || backend.settings.Server != "127.0.0.1:7897" {
		t.Fatal("tray overwrote a foreign system proxy")
	}
	backend.settings = sysproxy.ProxySettings{}
	// Enabling through tray sets dirty=true -> SysProxyEnabled becomes true and emits event.
	cfg.OnToggleSysProxy()
	if !cfg.SysProxyEnabled() {
		t.Fatal("SysProxyEnabled() = false after tray enable, want true")
	}

	// Health check tooltip includes real routing mode ("direct").
	cfg.OnHealthCheck()
	if !strings.Contains(tooltip, "direct") {
		t.Fatalf("tooltip %q missing routing mode 'direct'", tooltip)
	}

	// OnResume delegates to coord.Recover("resume").
	cfg.OnResume()

	var sawSysProxy, sawRecovery bool
	timeout := time.After(time.Second)
	for !(sawSysProxy && sawRecovery) {
		select {
		case ev := <-sub.C():
			if ev.Type == events.TypeSysProxyState {
				sawSysProxy = true
			}
			if ev.Type == events.TypeRecovery {
				if m, ok := ev.Data.(map[string]any); ok && m["trigger"] == "resume" {
					sawRecovery = true
				}
			}
		case <-timeout:
			t.Fatalf("missing events: sawSysProxy=%v sawRecovery=%v", sawSysProxy, sawRecovery)
		}
	}
}
