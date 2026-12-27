package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"starline/internal/autostart"
	"starline/internal/coexist"
	"starline/internal/collector"
	"starline/internal/kernel"
	"starline/internal/logging"
	"starline/internal/mihomo"
	"starline/internal/store"
	"starline/internal/svcmgr"
	"starline/internal/sysproxy"
)

type autoFakeAutostartBackend struct {
	mu        sync.Mutex
	supported bool
	enabled   bool
	cmd       string
}

func (b *autoFakeAutostartBackend) Supported() bool { return b.supported }
func (b *autoFakeAutostartBackend) Read() (string, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.enabled {
		return "", false, nil
	}
	return b.cmd, true, nil
}
func (b *autoFakeAutostartBackend) Write(cmd string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.enabled = true
	b.cmd = cmd
	return nil
}
func (b *autoFakeAutostartBackend) Delete() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.enabled = false
	b.cmd = ""
	return nil
}

type autoFakeScheduler struct {
	mu      sync.Mutex
	enabled bool
	calls   int
}

func (s *autoFakeScheduler) Enabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enabled
}

func (s *autoFakeScheduler) SetEnabled(enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.enabled = enabled
	s.calls++
}

type autoFakeServiceInstaller struct {
	mu             sync.Mutex
	binaryInfo     svcmgr.BinaryInfo
	installErr     error
	uninstallErr   error
	installCalls   int
	uninstallCalls int
}

func (f *autoFakeServiceInstaller) BinaryStatus(string) svcmgr.BinaryInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.binaryInfo
}

func (f *autoFakeServiceInstaller) Install(context.Context, svcmgr.InstallOptions) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.installCalls++
	return f.installErr
}

func (f *autoFakeServiceInstaller) Uninstall(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uninstallCalls++
	return f.uninstallErr
}

type autoFakeKernel struct {
	mu               sync.Mutex
	mode             string
	state            string
	mixedPort        int
	preferredPort    int
	portStrategy     string
	portAutoShifted  bool
	tunEnabled       bool
	switchErr        error
	activeConfigPath string
	startCalls       int
	stopCalls        int
	reloadCalls      int
	setTUNCalls      int
	shiftOnStart     int
}

func (k *autoFakeKernel) Mode() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.mode
}
func (k *autoFakeKernel) ProxyURL() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return fmt.Sprintf("http://127.0.0.1:%d", k.mixedPort)
}
func (k *autoFakeKernel) MixedPort() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.mixedPort
}
func (k *autoFakeKernel) ActiveConfigPath() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.activeConfigPath
}
func (k *autoFakeKernel) LastGoodPath() string { return "" }
func (k *autoFakeKernel) Client() *mihomo.Client {
	return nil
}
func (k *autoFakeKernel) Capabilities() kernel.Capabilities {
	k.mu.Lock()
	defer k.mu.Unlock()
	return kernel.Capabilities{
		ManageLifecycle: true,
		ManageTUN:       k.mode == "service",
		ReloadConfig:    true,
	}
}
func (k *autoFakeKernel) Status(context.Context) (kernel.Status, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return kernel.Status{
		Mode:             k.mode,
		State:            k.state,
		Connected:        k.state == kernel.StateRunning,
		MixedPort:        k.mixedPort,
		PreferredPort:    k.preferredPort,
		PortStrategy:     k.portStrategy,
		PortAutoShifted:  k.portAutoShifted,
		ActiveConfigPath: k.activeConfigPath,
	}, nil
}
func (k *autoFakeKernel) Start(context.Context) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.startCalls++
	if k.shiftOnStart > 0 && k.portStrategy == kernel.PortStrategyAutoFallback {
		k.mixedPort = k.shiftOnStart
		k.portAutoShifted = k.mixedPort != k.preferredPort
	}
	k.state = kernel.StateRunning
	return nil
}
func (k *autoFakeKernel) Stop(context.Context) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.stopCalls++
	k.state = kernel.StateStopped
	return nil
}
func (k *autoFakeKernel) Reload(context.Context, string) error { return nil }
func (k *autoFakeKernel) ReloadConfig(_ context.Context, path string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.reloadCalls++
	if k.activeConfigPath == "" {
		k.activeConfigPath = path
	}
	return nil
}
func (k *autoFakeKernel) Rollback(context.Context) error { return nil }
func (k *autoFakeKernel) SwitchMixedPort(_ context.Context, port int) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.switchErr != nil {
		return k.switchErr
	}
	k.mixedPort = port
	k.portAutoShifted = port != k.preferredPort
	return nil
}
func (k *autoFakeKernel) SetPortPolicy(strategy string, preferredPort int) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.portStrategy = kernel.NormalizePortStrategy(strategy)
	if preferredPort > 0 {
		k.preferredPort = preferredPort
		if k.state != kernel.StateRunning {
			k.mixedPort = preferredPort
			k.portAutoShifted = false
		} else {
			k.portAutoShifted = k.mixedPort != preferredPort
		}
	}
}
func (k *autoFakeKernel) PortPolicy() (string, int, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.portStrategy, k.preferredPort, k.portAutoShifted
}
func (k *autoFakeKernel) TUNEnabled() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.tunEnabled
}
func (k *autoFakeKernel) SetTUN(_ context.Context, enabled bool) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.setTUNCalls++
	k.tunEnabled = enabled
	return nil
}

type autoFakeSysProxyBackend struct {
	mu     sync.Mutex
	cur    sysproxy.ProxySettings
	writes int
}

func (b *autoFakeSysProxyBackend) Supported() bool { return true }
func (b *autoFakeSysProxyBackend) Read() (sysproxy.ProxySettings, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cur, nil
}
func (b *autoFakeSysProxyBackend) Write(s sysproxy.ProxySettings) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.writes++
	b.cur = s
	return nil
}
func (b *autoFakeSysProxyBackend) Notify() error { return nil }

func doAutoReq(t *testing.T, srv *Server, method, path, tok string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, "http://127.0.0.1:9099"+path, &buf)
	req.Host = "127.0.0.1:9099"
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	if method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	return w
}

const sampleValidProfileYAML = `
mixed-port: 7897
mode: rule
proxies:
  - name: demo-node
    type: ss
    server: 203.0.113.10
    port: 443
    cipher: aes-128-gcm
    password: secret
proxy-groups:
  - name: PROXY
    type: select
    proxies:
      - demo-node
rules:
  - MATCH,PROXY
`

func TestAutomationSettingsGetPutAndSideEffects(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "auto.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	fk := &autoFakeKernel{
		mode:          "managed",
		state:         kernel.StateStopped,
		mixedPort:     7897,
		preferredPort: 7897,
		portStrategy:  kernel.PortStrategyAutoFallback,
	}
	sw := kernel.NewSwitchableManager(fk)
	ab := &autoFakeAutostartBackend{supported: true}
	sched := &autoFakeScheduler{enabled: true}

	const tok = "auto-settings-tok"
	srv := NewServerWithDeps(Deps{
		Store:            st,
		Tracker:          collector.NewConnTracker(nil, st, 0),
		Proxies:          collector.NewProxyPoller(nil, st, 0),
		Kernel:           sw,
		Autostart:        autostart.New(ab),
		ProfileScheduler: sched,
		ExePath:          `C:\Starline\starline.exe`,
		Options:          ServerOptions{AuthToken: tok},
	})

	// Auth required.
	if w := doAutoReq(t, srv, http.MethodGet, "/api/settings/automation", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("GET without auth = %d, want 401", w.Code)
	}
	if w := doAutoReq(t, srv, http.MethodPut, "/api/settings/automation", "", map[string]any{}); w.Code != http.StatusUnauthorized {
		t.Fatalf("PUT without auth = %d, want 401", w.Code)
	}

	// Defaults.
	w := doAutoReq(t, srv, http.MethodGet, "/api/settings/automation", tok, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET defaults = %d: %s", w.Code, w.Body.String())
	}
	var got AutomationSettingsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.PortStrategy != "auto_fallback" || got.PreferredPort != 7897 || !got.AutoStartKernel || !got.AutoUpdateProfiles || got.DefaultUpdateIntervalMin != 720 || got.LaunchAtLogin || !got.LaunchAtLoginSupported || got.AutoEnableSysProxy || got.AutoEnableTUN {
		t.Fatalf("unexpected defaults: %+v", got)
	}

	// Validation errors.
	for _, bad := range []map[string]any{
		{"port_strategy": "random"},
		{"preferred_port": 70000},
		{"default_update_interval_min": -5},
		{"unknown_field": true},
	} {
		if w := doAutoReq(t, srv, http.MethodPut, "/api/settings/automation", tok, bad); w.Code != http.StatusBadRequest {
			t.Fatalf("PUT bad body %v = %d, want 400: %s", bad, w.Code, w.Body.String())
		}
	}

	// Valid PUT updates SQLite and applies live side effects.
	w = doAutoReq(t, srv, http.MethodPut, "/api/settings/automation", tok, map[string]any{
		"port_strategy":               "strict",
		"preferred_port":              7901,
		"auto_start_kernel":           false,
		"auto_update_profiles":        false,
		"default_update_interval_min": 360,
		"launch_at_login":             true,
		"auto_enable_sysproxy":        true,
		"auto_enable_tun":             true,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("PUT valid = %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.PortStrategy != "strict" || got.PreferredPort != 7901 || got.AutoStartKernel || got.AutoUpdateProfiles || got.DefaultUpdateIntervalMin != 360 || !got.LaunchAtLogin || !got.AutoEnableSysProxy || !got.AutoEnableTUN {
		t.Fatalf("unexpected updated settings: %+v", got)
	}

	strat, pref, _ := sw.PortPolicy()
	if strat != "strict" || pref != 7901 {
		t.Fatalf("kernel PortPolicy not updated: strat=%q pref=%d", strat, pref)
	}
	if sched.Enabled() {
		t.Fatalf("expected scheduler disabled after PUT")
	}
	if !ab.enabled || ab.cmd != `"C:\Starline\starline.exe" --silent` {
		t.Fatalf("unexpected autostart backend state: enabled=%v cmd=%q", ab.enabled, ab.cmd)
	}

	// Verify persistence across LoadAutomationConfig.
	persisted, err := LoadAutomationConfig(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.PortStrategy != "strict" || persisted.PreferredPort != 7901 || persisted.DefaultUpdateIntervalMin != 360 || persisted.AutoStartKernel || persisted.AutoUpdateProfiles || !persisted.LaunchAtLogin || !persisted.AutoEnableSysProxy || !persisted.AutoEnableTUN {
		t.Fatalf("persisted mismatch: %+v", persisted)
	}
}

func TestPortableServiceBoundary(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "portable.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const tok = "portable-test"
	srv := NewServerWithDeps(Deps{
		Store: st, Portable: true, Options: ServerOptions{AuthToken: tok},
		ServiceAvailableFn: func() bool { t.Fatal("portable instance probed service"); return true },
		ServiceInstaller:   &autoFakeServiceInstaller{binaryInfo: svcmgr.BinaryInfo{CanOneClickInstall: true}},
	})
	w := doAutoReq(t, srv, http.MethodGet, "/api/service/status", tok, nil)
	var status ServiceStatusResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &status) != nil || status.State != "portable" || status.Available || status.CanOneClickInstall || status.InstallHint == "" {
		t.Fatalf("portable status: %d %s", w.Code, w.Body.String())
	}
	for _, path := range []string{"/api/service/install", "/api/service/uninstall", "/api/service/reconnect", "/api/tun", "/api/kernel/upgrade", "/api/uwp/exempt", "/api/settings/automation"} {
		method, body := http.MethodPost, map[string]any{"confirm": true}
		if path == "/api/tun" {
			body = map[string]any{"enabled": true, "force": true}
		}
		if path == "/api/settings/automation" {
			method, body = http.MethodPut, map[string]any{"auto_enable_tun": true}
		}
		w := doAutoReq(t, srv, method, path, tok, body)
		if w.Code != http.StatusConflict || !bytes.Contains(w.Body.Bytes(), []byte("portable_mode")) {
			t.Errorf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
}

func TestServiceInstallReconnectUninstallHotSwap(t *testing.T) {
	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, "config")
	st, err := store.Open(filepath.Join(tmp, "svc.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	logs, err := logging.NewManager("", "info")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logs.Close() })

	// Seed an active profile so install pushes config into the newly connected service.
	if err := st.UpsertProfile(context.Background(), store.ProfileRecord{
		ID:             "prof-active",
		Name:           "Demo",
		Kind:           store.ProfileKindLocal,
		ContentYAMLEnc: []byte(sampleValidProfileYAML),
		Active:         true,
	}); err != nil {
		t.Fatal(err)
	}

	managed := &autoFakeKernel{
		mode:             "managed",
		state:            kernel.StateStopped,
		mixedPort:        7897,
		preferredPort:    7897,
		portStrategy:     kernel.PortStrategyAutoFallback,
		activeConfigPath: filepath.Join(cfgDir, "active.yaml"),
	}
	service := &autoFakeKernel{
		mode:             "service",
		state:            kernel.StateStopped,
		mixedPort:        7897,
		preferredPort:    7897,
		portStrategy:     kernel.PortStrategyAutoFallback,
		tunEnabled:       true,
		activeConfigPath: filepath.Join(cfgDir, "active.yaml"),
	}
	sw := kernel.NewSwitchableManager(managed)

	installer := &autoFakeServiceInstaller{
		binaryInfo: svcmgr.BinaryInfo{
			SvcExeFound:        true,
			KernelExeFound:     true,
			CanOneClickInstall: true,
		},
	}

	connectAttempts := 0
	const tok = "svc-hotswap-tok"
	srv := NewServerWithDeps(Deps{
		Store:               st,
		Tracker:             collector.NewConnTracker(nil, st, 0),
		Proxies:             collector.NewProxyPoller(nil, st, 0),
		Kernel:              sw,
		Logs:                logs,
		DataDir:             tmp,
		ConfigDir:           cfgDir,
		ServiceInstaller:    installer,
		ServicePollTimeout:  300 * time.Millisecond,
		ServicePollInterval: 10 * time.Millisecond,
		ServiceConnectFn: func(context.Context) (bool, error) {
			connectAttempts++
			if connectAttempts < 2 {
				return false, errors.New("pipe starting")
			}
			sw.Swap(service)
			return true, nil
		},
		ServiceDisconnectFn: func(context.Context) {
			sw.Swap(managed)
		},
		Options: ServerOptions{AuthToken: tok},
	})
	srv.protectFn = func(b []byte) ([]byte, error) { return b, nil }
	srv.unprotectFn = func(b []byte) ([]byte, error) { return b, nil }

	// GET /api/service/status exposes binary flags.
	w := doAutoReq(t, srv, http.MethodGet, "/api/service/status", tok, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/service/status = %d: %s", w.Code, w.Body.String())
	}
	var stResp ServiceStatusResponse
	_ = json.Unmarshal(w.Body.Bytes(), &stResp)
	if !stResp.SvcExeFound || !stResp.KernelExeFound || !stResp.CanOneClickInstall || stResp.Available {
		t.Fatalf("unexpected initial service status: %+v", stResp)
	}

	// confirm=true required.
	if w = doAutoReq(t, srv, http.MethodPost, "/api/service/install", tok, map[string]any{"confirm": false}); w.Code != http.StatusBadRequest {
		t.Fatalf("install without confirm = %d, want 400", w.Code)
	}

	// UAC cancel maps to 409 uac_cancelled.
	installer.installErr = svcmgr.ErrCancelled
	w = doAutoReq(t, srv, http.MethodPost, "/api/service/install", tok, map[string]any{"confirm": true})
	if w.Code != http.StatusConflict {
		t.Fatalf("install cancel = %d, want 409: %s", w.Code, w.Body.String())
	}
	var instResp ServiceInstallResponse
	_ = json.Unmarshal(w.Body.Bytes(), &instResp)
	if instResp.Code != "uac_cancelled" || instResp.OK {
		t.Fatalf("unexpected cancel body: %+v", instResp)
	}
	installer.installErr = nil

	// Install succeeds, polls pipe, hot-swaps to service, and pushes active config into service!
	w = doAutoReq(t, srv, http.MethodPost, "/api/service/install", tok, map[string]any{"confirm": true})
	if w.Code != http.StatusOK {
		t.Fatalf("install ok = %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &instResp); err != nil {
		t.Fatal(err)
	}
	if !instResp.OK || !instResp.Installed || !instResp.Connected || instResp.ServiceStatus == nil || !instResp.ServiceStatus.Available {
		t.Fatalf("unexpected install response: %+v", instResp)
	}
	if sw.Mode() != "service" {
		t.Fatalf("expected SwitchableManager swapped to service, got %q", sw.Mode())
	}
	if service.startCalls != 1 {
		t.Fatalf("expected active config pushed & service kernel started once, got %d", service.startCalls)
	}
	if _, err := os.Stat(filepath.Join(cfgDir, "active.yaml")); err != nil {
		t.Fatalf("expected active.yaml written for service start: %v", err)
	}

	// Uninstall disables TUN, stops service kernel, uninstalls, and swaps back to managed.
	w = doAutoReq(t, srv, http.MethodPost, "/api/service/uninstall", tok, map[string]any{"confirm": true})
	if w.Code != http.StatusOK {
		t.Fatalf("uninstall = %d: %s", w.Code, w.Body.String())
	}
	var uninstResp ServiceUninstallResponse
	_ = json.Unmarshal(w.Body.Bytes(), &uninstResp)
	if !uninstResp.OK || !uninstResp.Uninstalled || uninstResp.ServiceStatus == nil || uninstResp.ServiceStatus.Available {
		t.Fatalf("unexpected uninstall response: %+v", uninstResp)
	}
	if service.setTUNCalls != 1 || service.tunEnabled || service.stopCalls != 1 {
		t.Fatalf("expected TUN disabled & service stopped before uninstall, tunCalls=%d tun=%v stopCalls=%d", service.setTUNCalls, service.tunEnabled, service.stopCalls)
	}
	if sw.Mode() != "managed" {
		t.Fatalf("expected SwitchableManager swapped back to managed, got %q", sw.Mode())
	}

	// Reconnect hot-swaps back to service without restarting.
	w = doAutoReq(t, srv, http.MethodPost, "/api/service/reconnect", tok, map[string]any{})
	if w.Code != http.StatusOK {
		t.Fatalf("reconnect = %d: %s", w.Code, w.Body.String())
	}
	var recResp ServiceReconnectResponse
	_ = json.Unmarshal(w.Body.Bytes(), &recResp)
	if !recResp.OK || !recResp.Connected || sw.Mode() != "service" {
		t.Fatalf("unexpected reconnect response: %+v mode=%s", recResp, sw.Mode())
	}
}

func TestRestorePreferredPortAndAutoStartForeignSysProxySafe(t *testing.T) {
	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, "config")
	st, err := store.Open(filepath.Join(tmp, "port.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	if err := st.UpsertProfile(context.Background(), store.ProfileRecord{
		ID:             "prof-auto",
		Name:           "Auto",
		Kind:           store.ProfileKindLocal,
		ContentYAMLEnc: []byte(sampleValidProfileYAML),
		Active:         true,
	}); err != nil {
		t.Fatal(err)
	}

	spBackend := &autoFakeSysProxyBackend{
		cur: sysproxy.ProxySettings{Enabled: true, Server: "127.0.0.1:7897"},
	}
	sp := sysproxy.NewManager(tmp, spBackend)

	fk := &autoFakeKernel{
		mode:             "managed",
		state:            kernel.StateStopped,
		mixedPort:        7897,
		preferredPort:    7897,
		portStrategy:     kernel.PortStrategyAutoFallback,
		shiftOnStart:     7898,
		activeConfigPath: filepath.Join(cfgDir, "active.yaml"),
	}
	const tok = "restore-port-tok"
	srv := NewServerWithDeps(Deps{
		Store:     st,
		Tracker:   collector.NewConnTracker(nil, st, 0),
		Proxies:   collector.NewProxyPoller(nil, st, 0),
		Kernel:    fk,
		SysProxy:  sp,
		DataDir:   tmp,
		ConfigDir: cfgDir,
		Options:   ServerOptions{AuthToken: tok},
	})
	srv.protectFn = func(b []byte) ([]byte, error) { return b, nil }
	srv.unprotectFn = func(b []byte) ([]byte, error) { return b, nil }

	// AutoStart shifts to 7898 and MUST NOT touch foreign 127.0.0.1:7897 sysproxy.
	if err := srv.AutoStartActiveProfile(context.Background()); err != nil {
		t.Fatalf("AutoStartActiveProfile failed: %v", err)
	}
	if srv.currentProxyURL() != "http://127.0.0.1:7898" {
		t.Fatalf("expected proxyURL updated to 7898, got %q", srv.currentProxyURL())
	}
	if spBackend.writes != 0 || spBackend.cur.Server != "127.0.0.1:7897" {
		t.Fatalf("foreign sysproxy was modified! writes=%d cur=%+v", spBackend.writes, spBackend.cur)
	}

	// GET /api/kernel/status exposes preferred_port, port_strategy, port_auto_shifted.
	w := doAutoReq(t, srv, http.MethodGet, "/api/kernel/status", tok, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/kernel/status = %d: %s", w.Code, w.Body.String())
	}
	var ks KernelStatusResponse
	_ = json.Unmarshal(w.Body.Bytes(), &ks)
	if ks.MixedPort != 7898 || ks.PreferredPort != 7897 || ks.PortStrategy != "auto_fallback" || !ks.PortAutoShifted {
		t.Fatalf("unexpected kernel status fields: %+v", ks)
	}

	// Restore fails with 409 port_in_use when preferred port is still occupied.
	fk.switchErr = kernel.ErrPortInUse{Port: 7897}
	w = doAutoReq(t, srv, http.MethodPost, "/api/kernel/restore-preferred-port", tok, map[string]any{})
	if w.Code != http.StatusConflict {
		t.Fatalf("restore busy = %d, want 409: %s", w.Code, w.Body.String())
	}
	var rp RestorePreferredPortResponse
	_ = json.Unmarshal(w.Body.Bytes(), &rp)
	if rp.Code != "port_in_use" || rp.Port != 7897 {
		t.Fatalf("unexpected busy restore body: %+v", rp)
	}
	fk.switchErr = nil

	// Restore succeeds without touching foreign sysproxy when Dirty==false.
	w = doAutoReq(t, srv, http.MethodPost, "/api/kernel/restore-preferred-port", tok, map[string]any{})
	if w.Code != http.StatusOK {
		t.Fatalf("restore free = %d: %s", w.Code, w.Body.String())
	}
	_ = json.Unmarshal(w.Body.Bytes(), &rp)
	if !rp.OK || rp.Port != 7897 || rp.MixedProxyURL != "http://127.0.0.1:7897" || rp.SysProxyUpdated {
		t.Fatalf("unexpected restore response (foreign sysproxy): %+v", rp)
	}
	if spBackend.writes != 0 {
		t.Fatalf("expected 0 writes to foreign sysproxy, got %d", spBackend.writes)
	}

	// When Starline owns sysproxy (Dirty==true), restore updates WinINET too.
	if err := sp.Enable("127.0.0.1:7898", sysproxy.DefaultBypass); err != nil {
		t.Fatal(err)
	}
	fk.mixedPort = 7898
	preferred, addr := loopbackListener(t)
	fk.preferredPort = preferred
	fk.portAutoShifted = true
	w = doAutoReq(t, srv, http.MethodPost, "/api/kernel/restore-preferred-port", tok, map[string]any{})
	if w.Code != http.StatusOK {
		t.Fatalf("restore owned = %d: %s", w.Code, w.Body.String())
	}
	_ = json.Unmarshal(w.Body.Bytes(), &rp)
	if !rp.OK || rp.Port != preferred || !rp.SysProxyUpdated || spBackend.cur.Server != addr {
		t.Fatalf("expected owned sysproxy updated: resp=%+v cur=%+v", rp, spBackend.cur)
	}
}

func TestApplyStartupTakeoverConflictImmunityAndRates(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "takeover.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	logs, err := logging.NewManager("", "info")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logs.Close() })

	tracker := collector.NewConnTracker(nil, st, 0)
	now := time.Now().UTC()
	tracker.IngestSnapshotWithTotals(nil, 1000, 2000, now.Add(-time.Second))
	tracker.IngestSnapshotWithTotals(nil, 2500, 6000, now)

	fk := &autoFakeKernel{
		mode:          "service",
		state:         kernel.StateRunning,
		mixedPort:     7897,
		preferredPort: 7897,
		portStrategy:  kernel.PortStrategyAutoFallback,
	}
	spBackend := &autoFakeSysProxyBackend{
		cur: sysproxy.ProxySettings{Enabled: true, Server: "127.0.0.1:7890"},
	}
	sp := sysproxy.NewManager(tmp, spBackend)

	const tok = "takeover-tok"
	srv := NewServerWithDeps(Deps{
		Store:    st,
		Tracker:  tracker,
		Proxies:  collector.NewProxyPoller(nil, st, 0),
		Kernel:   fk,
		SysProxy: sp,
		Logs:     logs,
		Options:  ServerOptions{AuthToken: tok},
	})

	// Health & overview expose current_up_bps / current_down_bps.
	w := doAutoReq(t, srv, http.MethodGet, "/api/health", tok, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/health = %d: %s", w.Code, w.Body.String())
	}
	var hr HealthResponse
	if err := json.Unmarshal(w.Body.Bytes(), &hr); err != nil {
		t.Fatal(err)
	}
	if hr.CurrentUpBps != 1500 || hr.CurrentDownBps != 4000 {
		t.Fatalf("health rate = (%d, %d), want (1500, 4000)", hr.CurrentUpBps, hr.CurrentDownBps)
	}

	w = doAutoReq(t, srv, http.MethodGet, "/api/overview", tok, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/overview = %d: %s", w.Code, w.Body.String())
	}
	var ov OverviewResponse
	if err := json.Unmarshal(w.Body.Bytes(), &ov); err != nil {
		t.Fatal(err)
	}
	if ov.CurrentUpBps != 1500 || ov.CurrentDownBps != 4000 {
		t.Fatalf("overview rate = (%d, %d), want (1500, 4000)", ov.CurrentUpBps, ov.CurrentDownBps)
	}

	// Default flags (both false) do nothing.
	srv.ApplyStartupTakeover(context.Background(), DefaultAutomationConfig())
	if fk.setTUNCalls != 0 || spBackend.writes != 0 {
		t.Fatalf("default takeover must be no-op: tunCalls=%d proxyWrites=%d", fk.setTUNCalls, spBackend.writes)
	}

	// Both flags true, but BOTH TUN conflict (external kernel) and foreign sysproxy active -> safely skipped.
	coSt := coexist.Status{ExternalKernels: []string{"verge-mihomo.exe"}}
	restore := setCoexistDetectorForTest(func(coexist.DetectOptions) coexist.Status { return coSt })
	defer restore()

	cfgBoth := AutomationConfig{AutoEnableTUN: true, AutoEnableSysProxy: true}
	srv.ApplyStartupTakeover(context.Background(), cfgBoth)
	if fk.setTUNCalls != 0 {
		t.Fatalf("expected TUN skipped on external kernel conflict, got %d calls", fk.setTUNCalls)
	}
	if spBackend.writes != 0 || spBackend.cur.Server != "127.0.0.1:7890" {
		t.Fatalf("expected foreign sysproxy untouched, writes=%d cur=%+v", spBackend.writes, spBackend.cur)
	}

	// Wintun adapter conflict also blocks auto TUN.
	coSt = coexist.Status{HasWintunAdapter: true}
	srv.ApplyStartupTakeover(context.Background(), AutomationConfig{AutoEnableTUN: true})
	if fk.setTUNCalls != 0 {
		t.Fatalf("expected TUN skipped on wintun conflict, got %d calls", fk.setTUNCalls)
	}

	// Service unavailable blocks auto TUN even without conflict.
	coSt = coexist.Status{}
	srv.setServiceAvailable(false)
	srv.ApplyStartupTakeover(context.Background(), AutomationConfig{AutoEnableTUN: true})
	if fk.setTUNCalls != 0 {
		t.Fatalf("expected TUN skipped when service unavailable, got %d calls", fk.setTUNCalls)
	}

	// No conflict + service available + disabled sysproxy -> enables both safely.
	srv.setServiceAvailable(true)
	first, addr1 := loopbackListener(t)
	fk.mixedPort = first
	spBackend.cur = sysproxy.ProxySettings{Enabled: false}
	srv.ApplyStartupTakeover(context.Background(), cfgBoth)
	if fk.setTUNCalls != 1 || !fk.tunEnabled {
		t.Fatalf("expected TUN enabled once, calls=%d enabled=%v", fk.setTUNCalls, fk.tunEnabled)
	}
	if spBackend.writes != 1 || !spBackend.cur.Enabled || spBackend.cur.Server != addr1 {
		t.Fatalf("expected sysproxy enabled on the first listener, writes=%d cur=%+v", spBackend.writes, spBackend.cur)
	}

	// Re-running when TUN is already enabled does not invoke SetTUN again;
	// owned (Dirty=true) sysproxy stays safe to sync.
	second, addr2 := loopbackListener(t)
	fk.mixedPort = second
	srv.ApplyStartupTakeover(context.Background(), cfgBoth)
	if fk.setTUNCalls != 1 {
		t.Fatalf("expected no duplicate SetTUN when already enabled, got %d", fk.setTUNCalls)
	}
	if spBackend.writes != 2 || spBackend.cur.Server != addr2 {
		t.Fatalf("expected owned dirty sysproxy updated to the second listener, writes=%d cur=%+v", spBackend.writes, spBackend.cur)
	}
}
