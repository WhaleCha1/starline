package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"starline/internal/coexist"
	"starline/internal/collector"
	"starline/internal/kernel"
	"starline/internal/logging"
	"starline/internal/mihomo"
	"starline/internal/store"
	"starline/internal/sysproxy"
	"starline/internal/updater"
)

type fakeServiceKernel struct {
	state            string
	tunEnabled       bool
	version          string
	setTUNErr        error
	upgradeErr       error
	upgradeResult    kernel.ServiceUpgradeResult
	lastUpgradeVer   string
	uwpErr           error
	uwpResult        kernel.ServiceUWPExemptResult
	lastUWPPkg       string
	lastUWPEnable    bool
	setTUNCalls      int
	client           *mihomo.Client
}

func (f *fakeServiceKernel) Mode() string                      { return "service" }
func (f *fakeServiceKernel) ProxyURL() string                  { return "http://127.0.0.1:7890" }
func (f *fakeServiceKernel) MixedPort() int                    { return 7890 }
func (f *fakeServiceKernel) ActiveConfigPath() string          { return "" }
func (f *fakeServiceKernel) LastGoodPath() string              { return "" }
func (f *fakeServiceKernel) Client() *mihomo.Client            { return f.client }
func (f *fakeServiceKernel) Start(context.Context) error       { f.state = kernel.StateRunning; return nil }
func (f *fakeServiceKernel) Stop(context.Context) error        { f.state = kernel.StateStopped; return nil }
func (f *fakeServiceKernel) Reload(context.Context, string) error { return nil }
func (f *fakeServiceKernel) ReloadConfig(context.Context, string) error { return nil }
func (f *fakeServiceKernel) Rollback(context.Context) error    { return nil }
func (f *fakeServiceKernel) SwitchMixedPort(context.Context, int) error { return nil }
func (f *fakeServiceKernel) Capabilities() kernel.Capabilities {
	return kernel.Capabilities{ManageLifecycle: true, ManageTUN: true, ReloadConfig: true}
}
func (f *fakeServiceKernel) Status(context.Context) (kernel.Status, error) {
	return kernel.Status{
		Mode:      "service",
		State:     f.state,
		Connected: f.state == kernel.StateRunning,
		Version:   f.version,
		MixedPort: 7890,
	}, nil
}
func (f *fakeServiceKernel) TUNEnabled() bool { return f.tunEnabled }
func (f *fakeServiceKernel) SetTUN(_ context.Context, enabled bool) error {
	f.setTUNCalls++
	if f.setTUNErr != nil {
		return f.setTUNErr
	}
	f.tunEnabled = enabled
	return nil
}
func (f *fakeServiceKernel) UpgradeKernel(_ context.Context, version string) (kernel.ServiceUpgradeResult, error) {
	f.lastUpgradeVer = version
	if f.upgradeErr != nil {
		return kernel.ServiceUpgradeResult{}, f.upgradeErr
	}
	if f.upgradeResult.Version == "" {
		return kernel.ServiceUpgradeResult{Version: version, PreviousVersion: f.version, Applied: true}, nil
	}
	return f.upgradeResult, nil
}
func (f *fakeServiceKernel) UWPExempt(_ context.Context, packageFamily string, enable bool) (kernel.ServiceUWPExemptResult, error) {
	f.lastUWPPkg = packageFamily
	f.lastUWPEnable = enable
	if f.uwpErr != nil {
		return kernel.ServiceUWPExemptResult{}, f.uwpErr
	}
	return f.uwpResult, nil
}

func newP2BTestServer(t *testing.T, k kernel.Manager, svcAvail *bool) (*Server, *store.Store, string) {
	t.Helper()
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "p2b.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	logs, err := logging.NewManager("", "info")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logs.Close() })
	const tok = "p2b-test-bearer-token"
	srv := NewServerWithDeps(Deps{
		Store:            st,
		Tracker:          collector.NewConnTracker(nil, st, 0),
		Proxies:          collector.NewProxyPoller(nil, st, 0),
		Kernel:           k,
		Logs:             logs,
		ServiceAvailable: svcAvail,
		Options:          ServerOptions{AuthToken: tok},
	})
	return srv, st, tok
}

func doP2BReq(t *testing.T, srv *Server, method, path, tok string, body any) *httptest.ResponseRecorder {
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

func TestP2BServiceUnavailableGraceful(t *testing.T) {
	fk := &fakeManagedKernel{state: kernel.StateStopped, mixedPort: 7890}
	avail := false
	srv, _, tok := newP2BTestServer(t, fk, &avail)

	// Auth required on all new P2-B endpoints.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/service/status"},
		{http.MethodPost, "/api/tun"},
		{http.MethodPost, "/api/kernel/upgrade"},
		{http.MethodPost, "/api/uwp/exempt"},
	} {
		w := doP2BReq(t, srv, tc.method, tc.path, "", map[string]any{})
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without auth = %d, want 401", tc.method, tc.path, w.Code)
		}
	}

	// GET /api/service/status must return 200 with available=false (never 500).
	w := doP2BReq(t, srv, http.MethodGet, "/api/service/status", tok, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/service/status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var stResp ServiceStatusResponse
	if err := json.Unmarshal(w.Body.Bytes(), &stResp); err != nil {
		t.Fatal(err)
	}
	if stResp.Available || stResp.InstallHint == "" || stResp.Mode != "managed" {
		t.Fatalf("unexpected service status: %+v", stResp)
	}

	// POST /api/tun -> 409 service_unavailable.
	w = doP2BReq(t, srv, http.MethodPost, "/api/tun", tok, map[string]any{"enabled": true})
	if w.Code != http.StatusConflict {
		t.Fatalf("POST /api/tun without service = %d, want 409: %s", w.Code, w.Body.String())
	}
	var tunResp TUNResponse
	_ = json.Unmarshal(w.Body.Bytes(), &tunResp)
	if tunResp.Code != "service_unavailable" || tunResp.OK {
		t.Fatalf("unexpected tun conflict body: %+v", tunResp)
	}

	// POST /api/kernel/upgrade -> 409 service_unavailable.
	w = doP2BReq(t, srv, http.MethodPost, "/api/kernel/upgrade", tok, map[string]any{"version": "v1.19.5", "confirm": true})
	if w.Code != http.StatusConflict {
		t.Fatalf("POST /api/kernel/upgrade without service = %d, want 409: %s", w.Code, w.Body.String())
	}
	var upResp KernelUpgradeResponse
	_ = json.Unmarshal(w.Body.Bytes(), &upResp)
	if upResp.Code != "service_unavailable" {
		t.Fatalf("unexpected upgrade conflict body: %+v", upResp)
	}

	// POST /api/uwp/exempt -> 409 service_unavailable.
	w = doP2BReq(t, srv, http.MethodPost, "/api/uwp/exempt", tok, map[string]any{"package_family": "Microsoft.WindowsStore_8wekyb3d8bbwe", "enable": true})
	if w.Code != http.StatusConflict {
		t.Fatalf("POST /api/uwp/exempt without service = %d, want 409: %s", w.Code, w.Body.String())
	}
	var uwpResp UWPExemptResponse
	_ = json.Unmarshal(w.Body.Bytes(), &uwpResp)
	if uwpResp.Code != "service_unavailable" {
		t.Fatalf("unexpected uwp conflict body: %+v", uwpResp)
	}
}

func TestP2BServiceAvailableFlowsAndValidation(t *testing.T) {
	t.Cleanup(setCoexistDetectorForTest(func(coexist.DetectOptions) coexist.Status {
		return coexist.Status{
			DefaultPort:           7897,
			SuggestedParallelPort: 7898,
			RecommendedMode:       coexist.ModeExclusive,
			Summary:               "clean",
		}
	}))
	sk := &fakeServiceKernel{
		state:   kernel.StateRunning,
		version: "v1.19.0",
		uwpResult: kernel.ServiceUWPExemptResult{
			PackageFamily: "Microsoft.WindowsStore_8wekyb3d8bbwe",
			Enabled:       true,
			Message:       "ok",
		},
	}
	srv, st, tok := newP2BTestServer(t, sk, nil)

	// Service status reports available=true & connected=true.
	w := doP2BReq(t, srv, http.MethodGet, "/api/service/status", tok, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	var stResp ServiceStatusResponse
	_ = json.Unmarshal(w.Body.Bytes(), &stResp)
	if !stResp.Available || !stResp.Connected || stResp.Mode != "service" || stResp.KernelVersion != "v1.19.0" {
		t.Fatalf("unexpected service status: %+v", stResp)
	}

	// TUN toggle ON writes audit record "tun_toggle".
	w = doP2BReq(t, srv, http.MethodPost, "/api/tun", tok, map[string]any{"enabled": true})
	if w.Code != http.StatusOK {
		t.Fatalf("POST /api/tun enable = %d: %s", w.Code, w.Body.String())
	}
	var tunResp TUNResponse
	_ = json.Unmarshal(w.Body.Bytes(), &tunResp)
	if !tunResp.OK || !tunResp.TUNEnabled || sk.setTUNCalls != 1 {
		t.Fatalf("unexpected tun enable response: %+v calls=%d", tunResp, sk.setTUNCalls)
	}

	audits, err := st.QueryControlAudit(context.Background(), time.Time{}, "tun_toggle", 10)
	if err != nil {
		t.Fatal(err)
	}
	foundTunAudit := false
	for _, a := range audits {
		if a.Action == "tun_toggle" && a.Result == "ok" {
			foundTunAudit = true
			break
		}
	}
	if !foundTunAudit {
		t.Fatalf("expected tun_toggle audit record, got %+v", audits)
	}

	// TUN rejects missing enabled field & unknown fields.
	if w = doP2BReq(t, srv, http.MethodPost, "/api/tun", tok, map[string]any{}); w.Code != http.StatusBadRequest {
		t.Fatalf("empty tun body = %d, want 400", w.Code)
	}

	// Kernel upgrade rejects missing confirm, URLs, paths, and traversal strings.
	for _, bad := range []map[string]any{
		{"version": "v1.19.5", "confirm": false},
		{"version": "https://evil.example/mihomo.exe", "confirm": true},
		{"version": `C:\temp\mihomo.exe`, "confirm": true},
		{"version": "../1.19.5", "confirm": true},
		{"version": "1.19.5", "confirm": true, "url": "https://evil.example/a"},
	} {
		w = doP2BReq(t, srv, http.MethodPost, "/api/kernel/upgrade", tok, bad)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("bad upgrade body %v = %d, want 400: %s", bad, w.Code, w.Body.String())
		}
	}

	// Kernel upgrade succeeds with safe semver + confirm=true.
	w = doP2BReq(t, srv, http.MethodPost, "/api/kernel/upgrade", tok, map[string]any{"version": "v1.19.5", "confirm": true})
	if w.Code != http.StatusOK {
		t.Fatalf("valid upgrade = %d: %s", w.Code, w.Body.String())
	}
	var upResp KernelUpgradeResponse
	_ = json.Unmarshal(w.Body.Bytes(), &upResp)
	if !upResp.OK || upResp.Version != "v1.19.5" || sk.lastUpgradeVer != "v1.19.5" {
		t.Fatalf("unexpected upgrade response: %+v lastVer=%q", upResp, sk.lastUpgradeVer)
	}

	// Kernel upgrade maps signature error to 422 verification_failed.
	sk.upgradeErr = updater.ErrInvalidSignature
	w = doP2BReq(t, srv, http.MethodPost, "/api/kernel/upgrade", tok, map[string]any{"version": "v1.19.6", "confirm": true})
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid signature upgrade = %d, want 422", w.Code)
	}
	sk.upgradeErr = nil

	// UWP exempt rejects shell injection / invalid package family name.
	w = doP2BReq(t, srv, http.MethodPost, "/api/uwp/exempt", tok, map[string]any{"package_family": "foo & calc.exe", "enable": true})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("malicious uwp package_family = %d, want 400", w.Code)
	}

	// UWP exempt succeeds with valid package family.
	w = doP2BReq(t, srv, http.MethodPost, "/api/uwp/exempt", tok, map[string]any{"package_family": "Microsoft.WindowsStore_8wekyb3d8bbwe", "enable": true})
	if w.Code != http.StatusOK {
		t.Fatalf("valid uwp exempt = %d: %s", w.Code, w.Body.String())
	}
	if !sk.lastUWPEnable || sk.lastUWPPkg != "Microsoft.WindowsStore_8wekyb3d8bbwe" {
		t.Fatalf("uwp call mismatch: pkg=%q enable=%v", sk.lastUWPPkg, sk.lastUWPEnable)
	}

	// Nil kernel still never 500s on GET /api/service/status.
	nilSrv, _, nilTok := newP2BTestServer(t, nil, nil)
	w = doP2BReq(t, nilSrv, http.MethodGet, "/api/service/status", nilTok, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("nil kernel service status = %d, want 200", w.Code)
	}
}

func TestCoexistenceStatusAndTUNConflictGuard(t *testing.T) {
	t.Cleanup(setCoexistDetectorForTest(func(coexist.DetectOptions) coexist.Status {
		return coexist.Status{
			DefaultPort:            7897,
			PortInUse:              true,
			SuggestedParallelPort:  7898,
			ExternalSysProxy:       true,
			ExternalSysProxyServer: "127.0.0.1:7897",
			ExternalKernels:        []string{"verge-mihomo.exe"},
			HasWintunAdapter:       true,
			ConflictDetected:       true,
			RecommendedMode:        coexist.ModeParallelTrial,
			Summary:                "检测到外部代理内核进程（verge-mihomo.exe）",
		}
	}))

	sk := &fakeServiceKernel{state: kernel.StateRunning, version: "v1.19.0"}
	srv, _, tok := newP2BTestServer(t, sk, nil)

	// GET /api/coexistence/status requires auth.
	w := doP2BReq(t, srv, http.MethodGet, "/api/coexistence/status", "", nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/coexistence/status without auth = %d, want 401", w.Code)
	}

	// GET /api/coexistence/status returns exact JSON payload.
	w = doP2BReq(t, srv, http.MethodGet, "/api/coexistence/status", tok, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/coexistence/status = %d: %s", w.Code, w.Body.String())
	}
	var st coexist.Status
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.ConflictDetected || st.RecommendedMode != coexist.ModeParallelTrial || st.SuggestedParallelPort != 7898 {
		t.Fatalf("unexpected coexistence status: %+v", st)
	}
	if len(st.ExternalKernels) != 1 || st.ExternalKernels[0] != "verge-mihomo.exe" {
		t.Fatalf("unexpected external kernels: %+v", st.ExternalKernels)
	}

	// POST /api/tun enabled=true without force returns 409 tun_conflict.
	w = doP2BReq(t, srv, http.MethodPost, "/api/tun", tok, map[string]any{"enabled": true})
	if w.Code != http.StatusConflict {
		t.Fatalf("POST /api/tun with conflict = %d, want 409: %s", w.Code, w.Body.String())
	}
	var conflict tunConflictResponse
	if err := json.Unmarshal(w.Body.Bytes(), &conflict); err != nil {
		t.Fatal(err)
	}
	if conflict.Code != "tun_conflict" || conflict.Error != tunConflictMessage || len(conflict.ExternalKernels) != 1 {
		t.Fatalf("unexpected conflict response: %+v", conflict)
	}
	if sk.setTUNCalls != 0 {
		t.Fatalf("expected SetTUN not to be called on conflict, got %d", sk.setTUNCalls)
	}

	// Adapter-only conflict also triggers 409 tun_conflict.
	t.Cleanup(setCoexistDetectorForTest(func(coexist.DetectOptions) coexist.Status {
		return coexist.Status{
			DefaultPort:      7897,
			HasWintunAdapter: true,
			ConflictDetected: true,
			RecommendedMode:  coexist.ModeParallelTrial,
		}
	}))
	w = doP2BReq(t, srv, http.MethodPost, "/api/tun", tok, map[string]any{"enabled": true})
	if w.Code != http.StatusConflict {
		t.Fatalf("POST /api/tun with adapter conflict = %d, want 409: %s", w.Code, w.Body.String())
	}

	// force=true bypasses conflict guard.
	w = doP2BReq(t, srv, http.MethodPost, "/api/tun", tok, map[string]any{"enabled": true, "force": true})
	if w.Code != http.StatusOK {
		t.Fatalf("POST /api/tun with force=true = %d: %s", w.Code, w.Body.String())
	}
	if sk.setTUNCalls != 1 || !sk.tunEnabled {
		t.Fatalf("expected SetTUN called once with force=true, calls=%d enabled=%v", sk.setTUNCalls, sk.tunEnabled)
	}

	// enabled=false never blocked by conflict guard.
	w = doP2BReq(t, srv, http.MethodPost, "/api/tun", tok, map[string]any{"enabled": false})
	if w.Code != http.StatusOK {
		t.Fatalf("POST /api/tun enabled=false = %d: %s", w.Code, w.Body.String())
	}
	if sk.setTUNCalls != 2 || sk.tunEnabled {
		t.Fatalf("expected SetTUN called twice for disable, calls=%d enabled=%v", sk.setTUNCalls, sk.tunEnabled)
	}
}

type fakePIDPrimingKernel struct {
	fakeServiceKernel
	pid         int
	pidOnStatus int
	statusCalls int
}

func (f *fakePIDPrimingKernel) PID() int { return f.pid }

func (f *fakePIDPrimingKernel) Status(ctx context.Context) (kernel.Status, error) {
	f.statusCalls++
	if f.pid == 0 && f.pidOnStatus > 0 {
		f.pid = f.pidOnStatus
	}
	return f.fakeServiceKernel.Status(ctx)
}

func TestTUNConflictPrimesServicePIDBeforeDetect(t *testing.T) {
	var sawManagedPID int
	t.Cleanup(setCoexistDetectorForTest(func(opts coexist.DetectOptions) coexist.Status {
		sawManagedPID = opts.ManagedPID
		if opts.ManagedPID != 4242 {
			return coexist.Status{
				DefaultPort:      7897,
				ExternalKernels:  []string{"mihomo.exe"},
				ConflictDetected: true,
				RecommendedMode:  coexist.ModeParallelTrial,
			}
		}
		return coexist.Status{
			DefaultPort:     7897,
			RecommendedMode: coexist.ModeExclusive,
		}
	}))

	sk := &fakePIDPrimingKernel{
		fakeServiceKernel: fakeServiceKernel{state: kernel.StateRunning, version: "v1.19.0"},
		pid:               0,
		pidOnStatus:       4242,
	}
	srv, _, tok := newP2BTestServer(t, sk, nil)

	w := doP2BReq(t, srv, http.MethodPost, "/api/tun", tok, map[string]any{"enabled": true})
	if w.Code != http.StatusOK {
		t.Fatalf("POST /api/tun after PID priming = %d, want 200: %s", w.Code, w.Body.String())
	}
	if sk.statusCalls != 1 {
		t.Fatalf("expected 1 Status() call to prime PID, got %d", sk.statusCalls)
	}
	if sawManagedPID != 4242 {
		t.Fatalf("expected coexist detector to receive ManagedPID=4242, got %d", sawManagedPID)
	}
	if sk.setTUNCalls != 1 || !sk.tunEnabled {
		t.Fatalf("expected SetTUN called once, calls=%d enabled=%v", sk.setTUNCalls, sk.tunEnabled)
	}
}

type coexistFakeSysProxyBackend struct {
	cur sysproxy.ProxySettings
}

func (b *coexistFakeSysProxyBackend) Supported() bool                     { return true }
func (b *coexistFakeSysProxyBackend) Read() (sysproxy.ProxySettings, error) { return b.cur, nil }
func (b *coexistFakeSysProxyBackend) Write(s sysproxy.ProxySettings) error  { b.cur = s; return nil }
func (b *coexistFakeSysProxyBackend) Notify() error                       { return nil }

func TestDetectCoexistenceExternalSysProxyWhenIdle(t *testing.T) {
	t.Cleanup(setCoexistDetectorForTest(func(opts coexist.DetectOptions) coexist.Status {
		opts.PortChecker = func(int) bool { return false }
		opts.ProcessLister = func() ([]coexist.ProcessInfo, error) { return nil, nil }
		opts.AdapterLister = func() ([]string, error) { return nil, nil }
		return coexist.Detect(opts)
	}))

	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "coexist.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	sp := sysproxy.NewManager(tmp, &coexistFakeSysProxyBackend{
		cur: sysproxy.ProxySettings{Enabled: true, Server: "127.0.0.1:7897"},
	})
	fk := &fakeManagedKernel{state: kernel.StateStopped, mixedPort: 7897}
	const tok = "coexist-idle-token"
	srv := NewServerWithDeps(Deps{
		Store:    st,
		Tracker:  collector.NewConnTracker(nil, st, 0),
		Proxies:  collector.NewProxyPoller(nil, st, 0),
		Kernel:   fk,
		SysProxy: sp,
		Options:  ServerOptions{AuthToken: tok},
	})

	// Idle Starline (managedPID==0, sysProxy.Dirty==false) must treat 127.0.0.1:7897 as external.
	w := doP2BReq(t, srv, http.MethodGet, "/api/coexistence/status", tok, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/coexistence/status = %d: %s", w.Code, w.Body.String())
	}
	var got coexist.Status
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.ExternalSysProxy || got.ExternalSysProxyServer != "127.0.0.1:7897" {
		t.Fatalf("expected ExternalSysProxy=true for 127.0.0.1:7897 when idle, got %+v", got)
	}
	if !got.ConflictDetected || got.RecommendedMode != coexist.ModeParallelTrial {
		t.Fatalf("expected parallel_trial conflict when external sysproxy active, got %+v", got)
	}

	// Once Starline owns the sysproxy snapshot (Dirty==true), 127.0.0.1:7897 is no longer external.
	if err := sp.Enable("127.0.0.1:7897", sysproxy.DefaultBypass); err != nil {
		t.Fatal(err)
	}
	w = doP2BReq(t, srv, http.MethodGet, "/api/coexistence/status", tok, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/coexistence/status after Enable = %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ExternalSysProxy {
		t.Fatalf("expected ExternalSysProxy=false when Starline owns sysproxy snapshot, got %+v", got)
	}
}
