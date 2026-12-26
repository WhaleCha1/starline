package kernel

import (
	"context"
	"errors"
	"sync"
	"testing"
)

type gatedPolicyManager struct {
	Manager
	entered chan struct{}
	resume  chan struct{}
	port    int
}

func (m *gatedPolicyManager) SetPortPolicy(_ string, port int) {
	if port == 7901 {
		close(m.entered)
		<-m.resume
	}
	m.port = port
}

func (m *gatedPolicyManager) PortPolicy() (string, int, bool) {
	return PortStrategyStrict, m.port, false
}

func TestSwapPublishesConfiguredManager(t *testing.T) {
	sw := NewSwitchableManager(nil)
	sw.SetPortPolicy(PortStrategyStrict, 7901)
	next := &gatedPolicyManager{entered: make(chan struct{}), resume: make(chan struct{})}
	swapped := make(chan struct{})
	go func() {
		sw.Swap(next)
		close(swapped)
	}()
	<-next.entered
	if sw.Current() != nil {
		t.Error("manager visible before its retained policy was applied")
	}
	updated := make(chan struct{})
	go func() {
		sw.SetPortPolicy(PortStrategyStrict, 7902)
		close(updated)
	}()
	close(next.resume)
	<-swapped
	<-updated
	if _, port, _ := sw.PortPolicy(); sw.Current() != next || port != 7902 {
		t.Fatalf("expected swapped manager with latest policy, got port %d", port)
	}
}

func TestSwitchableManagerHotSwapAndPassthrough(t *testing.T) {
	ctx := context.Background()

	// Nil initial manager returns safe defaults/errors without panicking.
	sw := NewSwitchableManager(nil)
	if sw.Current() != nil || sw.Mode() != "" || sw.PID() != 0 || sw.TUNEnabled() || sw.MixedPort() != 0 {
		t.Fatalf("unexpected nil SwitchableManager state")
	}
	if _, err := sw.Status(ctx); !errors.Is(err, ErrNoKernelManager) {
		t.Fatalf("expected ErrNoKernelManager, got %v", err)
	}
	if _, err := sw.UpgradeKernel(ctx, "v1.2.3"); !errors.Is(err, ErrNoKernelManager) {
		t.Fatalf("expected ErrNoKernelManager for UpgradeKernel, got %v", err)
	}
	if _, err := sw.UWPExempt(ctx, "pkg", true); !errors.Is(err, ErrNoKernelManager) {
		t.Fatalf("expected ErrNoKernelManager for UWPExempt, got %v", err)
	}

	// Start with ManagedMihomoAdapter.
	managed := NewManagedMihomoAdapter(ManagedOptions{
		DataDir:       t.TempDir(),
		PreferredPort: 7897,
		PortStrategy:  PortStrategyAutoFallback,
	})
	if prev := sw.Swap(managed); prev != nil {
		t.Fatalf("expected nil prev on first Swap")
	}
	if sw.Mode() != "managed" || sw.MixedPort() != 7897 {
		t.Fatalf("expected managed/7897, got %q/%d", sw.Mode(), sw.MixedPort())
	}
	sw.SetPortPolicy(PortStrategyStrict, 7901)
	strategy, pref, shifted := sw.PortPolicy()
	if strategy != PortStrategyStrict || pref != 7901 || shifted {
		t.Fatalf("unexpected forwarded policy: %q %d %v", strategy, pref, shifted)
	}
	if _, err := sw.UpgradeKernel(ctx, "v1.2.3"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported from managed UpgradeKernel, got %v", err)
	}
	if _, err := sw.UWPExempt(ctx, "pkg", true); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported from managed UWPExempt, got %v", err)
	}

	// Hot-swap to ServiceMihomoAdapter.
	const sec = "svc-swap-secret-0123456789abcdef"
	ctrl := newFakeController(t, sec, "v1.19.99")
	fakeSvc := &fakeServiceClient{
		statusResp: ServiceStatus{
			Running:        true,
			State:          StateRunning,
			PID:            8888,
			ControllerURL:  ctrl.URL,
			Secret:         sec,
			MixedPort:      7899,
			TUNEnabled:     true,
			KernelVersion:  "v1.19.99",
			ServiceVersion: "0.9.0",
			Meta:           true,
		},
		upgradeResp: ServiceUpgradeResult{Version: "v1.20.0", Applied: true},
		uwpResp:     ServiceUWPExemptResult{PackageFamily: "Microsoft.Test_8wekyb3d8bbwe", Enabled: true},
	}
	svc := NewServiceMihomoAdapter(fakeSvc, ServiceAdapterOptions{MixedPort: 7899})
	prev := sw.Swap(svc)
	if prev != managed {
		t.Fatalf("expected Swap to return previous managed adapter")
	}
	if sw.Current() != svc || sw.Mode() != "service" {
		t.Fatalf("expected current service adapter, got %q", sw.Mode())
	}

	st, err := sw.Status(ctx)
	if err != nil || !st.Connected || st.MixedPort != 7899 {
		t.Fatalf("unexpected service status via SwitchableManager: st=%+v err=%v", st, err)
	}
	if sw.PID() != 8888 || !sw.TUNEnabled() || sw.ServiceVersion() != "0.9.0" {
		t.Fatalf("unexpected passthroughs: pid=%d tun=%v svcVer=%q", sw.PID(), sw.TUNEnabled(), sw.ServiceVersion())
	}
	upRes, err := sw.UpgradeKernel(ctx, "v1.20.0")
	if err != nil || !upRes.Applied {
		t.Fatalf("UpgradeKernel via SwitchableManager failed: res=%+v err=%v", upRes, err)
	}
	uwpRes, err := sw.UWPExempt(ctx, "Microsoft.Test_8wekyb3d8bbwe", true)
	if err != nil || !uwpRes.Enabled {
		t.Fatalf("UWPExempt via SwitchableManager failed: res=%+v err=%v", uwpRes, err)
	}

	// Concurrent Swap + reads must be race-free.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				if (id+j)%2 == 0 {
					sw.Swap(managed)
				} else {
					sw.Swap(svc)
				}
				_ = sw.Mode()
				_ = sw.PID()
				_ = sw.TUNEnabled()
				_ = sw.MixedPort()
				_, _, _ = sw.PortPolicy()
				_ = sw.Capabilities()
			}
		}(i)
	}
	wg.Wait()
}
