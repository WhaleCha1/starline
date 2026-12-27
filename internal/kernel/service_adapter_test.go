package kernel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type fakeServiceClient struct {
	mu sync.Mutex

	statusResp ServiceStatus
	statusErr  error

	startYAML      []byte
	startMixedPort int
	startTUN       *bool
	startResp      ServiceStatus
	startErr       error

	stopCalled bool
	stopErr    error

	reloadYAML []byte
	reloadResp ServiceStatus
	reloadErr  error

	setTUNCalls []bool
	setTUNResp  ServiceStatus
	setTUNErr   error

	upgradeVersion string
	upgradeResp    ServiceUpgradeResult
	upgradeErr     error

	uwpPFN    string
	uwpEnable bool
	uwpResp   ServiceUWPExemptResult
	uwpErr    error
}

func (f *fakeServiceClient) Status(ctx context.Context) (ServiceStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.statusErr != nil {
		return ServiceStatus{}, f.statusErr
	}
	return f.statusResp, nil
}

func (f *fakeServiceClient) Start(ctx context.Context, configYAML []byte, mixedPort int, enableTUN *bool) (ServiceStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.startYAML = append([]byte(nil), configYAML...)
	f.startMixedPort = mixedPort
	f.startTUN = enableTUN
	if f.startErr != nil {
		return ServiceStatus{}, f.startErr
	}
	return f.startResp, nil
}

func (f *fakeServiceClient) Stop(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopCalled = true
	return f.stopErr
}

func (f *fakeServiceClient) Reload(ctx context.Context, configYAML []byte) (ServiceStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reloadYAML = append([]byte(nil), configYAML...)
	if f.reloadErr != nil {
		return ServiceStatus{}, f.reloadErr
	}
	return f.reloadResp, nil
}

func (f *fakeServiceClient) SetTUN(ctx context.Context, enabled bool) (ServiceStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.setTUNCalls = append(f.setTUNCalls, enabled)
	if f.setTUNErr != nil {
		return ServiceStatus{}, f.setTUNErr
	}
	return f.setTUNResp, nil
}

func (f *fakeServiceClient) UpgradeKernel(ctx context.Context, version string) (ServiceUpgradeResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.upgradeVersion = version
	if f.upgradeErr != nil {
		return ServiceUpgradeResult{}, f.upgradeErr
	}
	return f.upgradeResp, nil
}

func (f *fakeServiceClient) UWPExempt(ctx context.Context, packageFamily string, enable bool) (ServiceUWPExemptResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uwpPFN = packageFamily
	f.uwpEnable = enable
	if f.uwpErr != nil {
		return ServiceUWPExemptResult{}, f.uwpErr
	}
	return f.uwpResp, nil
}

func newFakeController(t *testing.T, expectedSecret, version string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+expectedSecret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/version" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"meta":    true,
				"version": version,
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestServiceAdapterCapabilitiesAndReloadStreamsBytes(t *testing.T) {
	const sec1 = "ephemeral-secret-one-0123456789abcdef"
	const sec2 = "ephemeral-secret-two-fedcba9876543210"
	ctrl1 := newFakeController(t, sec1, "v1.19.35")
	ctrl2 := newFakeController(t, sec2, "v1.19.36")

	var logs []string
	var states []string
	fake := &fakeServiceClient{
		startResp: ServiceStatus{
			Running:       true,
			State:         StateRunning,
			PID:           4242,
			ControllerURL: ctrl1.URL,
			Secret:        sec1,
			MixedPort:     7899,
			KernelVersion: "v1.19.35",
			Meta:          true,
		},
		reloadResp: ServiceStatus{
			Running:       true,
			State:         StateRunning,
			PID:           4242,
			ControllerURL: ctrl2.URL,
			Secret:        sec2,
			MixedPort:     7899,
			KernelVersion: "v1.19.36",
			Meta:          true,
		},
	}

	dir := t.TempDir()
	cfg1Path := filepath.Join(dir, "active.yaml")
	cfg1Bytes := []byte("mixed-port: 7899\nmode: rule\n")
	if err := os.WriteFile(cfg1Path, cfg1Bytes, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg2Path := filepath.Join(dir, "next.yaml")
	cfg2Bytes := []byte("mixed-port: 7899\nmode: global\n")
	if err := os.WriteFile(cfg2Path, cfg2Bytes, 0o600); err != nil {
		t.Fatal(err)
	}

	adapter := NewServiceMihomoAdapter(fake, ServiceAdapterOptions{
		MixedPort:        7899,
		ActiveConfigPath: cfg1Path,
		Logger: func(level, msg string) {
			logs = append(logs, level+":"+msg)
		},
		OnStateChange: func(state string) {
			states = append(states, state)
		},
	})

	caps := adapter.Capabilities()
	if !caps.ManageLifecycle || !caps.ManageTUN || !caps.ReloadConfig {
		t.Fatalf("unexpected capabilities: %+v", caps)
	}
	if adapter.Mode() != "service" {
		t.Fatalf("expected mode=service, got %q", adapter.Mode())
	}

	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !bytes.Equal(fake.startYAML, cfg1Bytes) {
		t.Fatalf("expected Start to push raw YAML bytes, got %q", fake.startYAML)
	}
	if fake.startMixedPort != 7899 {
		t.Fatalf("expected mixedPort 7899, got %d", fake.startMixedPort)
	}
	c1 := adapter.Client()
	if c1 == nil {
		t.Fatal("expected non-nil mihomo client after Start")
	}
	v1, err := c1.Version(context.Background())
	if err != nil || v1.Version != "v1.19.35" {
		t.Fatalf("client1 Version failed: v=%+v err=%v", v1, err)
	}

	// Reload with file path MUST read YAML bytes locally and send bytes over IPC (never path).
	if err := adapter.Reload(context.Background(), cfg2Path); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if !bytes.Equal(fake.reloadYAML, cfg2Bytes) {
		t.Fatalf("expected Reload to push raw YAML bytes, got %q", fake.reloadYAML)
	}
	if bytes.Contains(fake.reloadYAML, []byte(cfg2Path)) {
		t.Fatal("user-space config path leaked into IPC payload")
	}

	// Dynamic client rebuild with new controller URL + ephemeral secret.
	c2 := adapter.Client()
	if c2 == nil || c2 == c1 {
		t.Fatal("expected mihomo client to be rebuilt after controller_url/secret changed")
	}
	v2, err := c2.Version(context.Background())
	if err != nil || v2.Version != "v1.19.36" {
		t.Fatalf("client2 Version failed: v=%+v err=%v", v2, err)
	}

	// Rollback pushes previous YAML snapshot back over IPC.
	if err := adapter.Rollback(context.Background()); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if !bytes.Equal(fake.reloadYAML, cfg1Bytes) {
		t.Fatalf("expected Rollback to push cfg1 bytes, got %q", fake.reloadYAML)
	}

	// Ensure ephemeral secrets NEVER appear in logs or Status JSON.
	for _, line := range logs {
		if strings.Contains(line, sec1) || strings.Contains(line, sec2) {
			t.Fatalf("ephemeral secret leaked into log: %s", line)
		}
	}
	fake.statusResp = fake.reloadResp
	st, err := adapter.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	stJSON, _ := json.Marshal(st)
	if strings.Contains(string(stJSON), sec1) || strings.Contains(string(stJSON), sec2) {
		t.Fatalf("ephemeral secret leaked into status JSON: %s", stJSON)
	}
	if len(states) == 0 || states[0] != StateRunning {
		t.Fatalf("expected state transition to running, got %v", states)
	}
}

func TestServiceAdapterSetTUNAndErrorPropagation(t *testing.T) {
	const sec = "super-secret-token-never-log-me-999999"
	ctrl := newFakeController(t, sec, "v1.19.35")

	fake := &fakeServiceClient{
		setTUNResp: ServiceStatus{
			Running:       true,
			State:         StateRunning,
			ControllerURL: ctrl.URL,
			Secret:        sec,
			TUNEnabled:    true,
		},
		upgradeResp: ServiceUpgradeResult{
			Version: "v1.20.0",
			Applied: true,
		},
		uwpResp: ServiceUWPExemptResult{
			PackageFamily: "Microsoft.Example_8wekyb3d8bbwe",
			Enabled:       true,
		},
	}

	adapter := NewServiceMihomoAdapter(fake, ServiceAdapterOptions{})
	if err := adapter.SetTUN(context.Background(), true); err != nil {
		t.Fatalf("SetTUN(true): %v", err)
	}
	if !adapter.TUNEnabled() {
		t.Fatal("expected TUNEnabled() to be true")
	}
	if len(fake.setTUNCalls) != 1 || !fake.setTUNCalls[0] {
		t.Fatalf("unexpected SetTUN calls: %v", fake.setTUNCalls)
	}

	// Secret must be scrubbed from propagated errors.
	fake.setTUNErr = errors.New("failed with secret " + sec)
	err := adapter.SetTUN(context.Background(), false)
	if err == nil {
		t.Fatal("expected error from SetTUN(false)")
	}
	if strings.Contains(err.Error(), sec) {
		t.Fatalf("ephemeral secret leaked in error: %s", err.Error())
	}

	// UpgradeKernel & UWPExempt forwarding.
	upRes, err := adapter.UpgradeKernel(context.Background(), " v1.20.0 ")
	if err != nil || !upRes.Applied || fake.upgradeVersion != "v1.20.0" {
		t.Fatalf("UpgradeKernel mismatch: res=%+v ver=%q err=%v", upRes, fake.upgradeVersion, err)
	}
	uwpRes, err := adapter.UWPExempt(context.Background(), "Microsoft.Example_8wekyb3d8bbwe", true)
	if err != nil || !uwpRes.Enabled || fake.uwpPFN != "Microsoft.Example_8wekyb3d8bbwe" || !fake.uwpEnable {
		t.Fatalf("UWPExempt mismatch: res=%+v pfn=%q enable=%v err=%v", uwpRes, fake.uwpPFN, fake.uwpEnable, err)
	}

	// Refuse non-loopback controller URLs returned by service.
	fake.statusResp = ServiceStatus{
		Running:       true,
		State:         StateRunning,
		ControllerURL: "http://198.51.100.10:9097",
		Secret:        "leak-candidate",
	}
	st, err := adapter.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if adapter.Client() != nil || st.Connected {
		t.Fatal("expected non-loopback controller URL to be rejected fail-closed")
	}

	// Stop clears client and state.
	if err := adapter.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if !fake.stopCalled || adapter.Client() != nil || adapter.TUNEnabled() {
		t.Fatal("expected Stop to call svc.Stop and clear client/TUN state")
	}
}

func TestServiceAdapterPropagatesReloadErrorAndNilClient(t *testing.T) {
	nilAdapter := NewServiceMihomoAdapter(nil, ServiceAdapterOptions{})
	if err := nilAdapter.Start(context.Background()); err == nil {
		t.Fatal("expected error on nil ServiceClient Start")
	}
	if err := nilAdapter.SetTUN(context.Background(), true); err == nil {
		t.Fatal("expected error on nil ServiceClient SetTUN")
	}
	if _, err := nilAdapter.Status(context.Background()); err == nil {
		t.Fatal("expected error on nil ServiceClient Status")
	}

	fake := &fakeServiceClient{
		reloadErr: errors.New("preflight rejected"),
	}
	adapter := NewServiceMihomoAdapter(fake, ServiceAdapterOptions{})
	if err := adapter.ReloadBytes(context.Background(), []byte("mode: rule\n")); err == nil || !strings.Contains(err.Error(), "preflight rejected") {
		t.Fatalf("expected reload error propagation, got %v", err)
	}
	if err := adapter.Rollback(context.Background()); err == nil {
		t.Fatal("expected error when rolling back without prior snapshot")
	}
}

func TestServiceTUNStartAndUncertainResult(t *testing.T) {
	path := filepath.Join(t.TempDir(), "active.yaml")
	if err := os.WriteFile(path, []byte("tun: {enable: true}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fake := &fakeServiceClient{startResp: ServiceStatus{Running: true}}
	adapter := NewServiceMihomoAdapter(fake, ServiceAdapterOptions{ActiveConfigPath: path})
	if err := adapter.Start(t.Context()); err != nil || fake.startTUN == nil || *fake.startTUN {
		t.Fatalf("subscription requested TUN on cold start: %v", err)
	}
	fake.setTUNResp = ServiceStatus{Running: true, TUNEnabled: false}
	if err := adapter.SetTUN(t.Context(), true); err == nil || adapter.TUNEnabled() {
		t.Fatal("accepted mismatched service response")
	}
	fake.setTUNErr = errors.New("connection lost")
	fake.statusResp = ServiceStatus{Running: true, TUNEnabled: true}
	if err := adapter.SetTUN(t.Context(), true); err == nil || !adapter.TUNEnabled() {
		t.Fatal("did not reconcile failed toggle from service status")
	}
	fake.startResp = fake.statusResp
	if err := adapter.Start(t.Context()); err != nil || fake.startTUN == nil || !*fake.startTUN {
		t.Fatalf("lost verified TUN state on restart: %v", err)
	}
}

func TestServiceCoreAvailabilityAcrossHelperVersions(t *testing.T) {
	svc := &fakeServiceClient{}
	mgr := NewSwitchableManager(NewServiceMihomoAdapter(svc, ServiceAdapterOptions{}))
	check := func(want, known bool) {
		t.Helper()
		if _, err := mgr.Status(t.Context()); (err == nil) != (svc.statusErr == nil) {
			t.Fatalf("status: %v", err)
		}
		if got, ok := mgr.ServiceCoreAvailable(); got != want || ok != known {
			t.Fatalf("availability = %v, %v; want %v, %v", got, ok, want, known)
		}
	}
	check(false, false)
	available := false
	svc.statusResp.CoreAvailable = &available
	check(false, true)
	available = true
	check(true, true)
	svc.statusErr = errors.New("helper unavailable")
	check(false, false)
	svc.statusErr = nil
	svc.statusResp = ServiceStatus{Running: true, ControllerURL: "http://127.0.0.1:19090"}
	check(true, true)
	svc.statusResp = ServiceStatus{}
	check(false, false)
}
