package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"starline/internal/assets"
	"starline/internal/collector"
	"starline/internal/diagbundle"
	"starline/internal/kernel"
	"starline/internal/logging"
	"starline/internal/mihomo"
	"starline/internal/store"
	"starline/internal/sysproxy"
)

type fakeSysProxyBackend struct {
	settings sysproxy.ProxySettings
}

func (f *fakeSysProxyBackend) Supported() bool                       { return true }
func (f *fakeSysProxyBackend) Read() (sysproxy.ProxySettings, error) { return f.settings, nil }
func (f *fakeSysProxyBackend) Write(s sysproxy.ProxySettings) error  { f.settings = s; return nil }
func (f *fakeSysProxyBackend) Notify() error                         { return nil }

type fakeManagedKernel struct {
	state            string
	mixedPort        int
	activeConfigPath string
	lastGoodPath     string
	client           *mihomo.Client
	clientOnStart    *mihomo.Client
	startErr         error
	reloadErr        error
	rollbackErr      error
	switchPortErr    error
	lastReloadedPath string
	reloadedCount    int
}

func (f *fakeManagedKernel) Mode() string { return "managed" }
func (f *fakeManagedKernel) ProxyURL() string {
	if f.mixedPort > 0 {
		return "http://127.0.0.1:" + jsonNumber(f.mixedPort)
	}
	return ""
}
func (f *fakeManagedKernel) MixedPort() int           { return f.mixedPort }
func (f *fakeManagedKernel) ActiveConfigPath() string { return f.activeConfigPath }
func (f *fakeManagedKernel) LastGoodPath() string     { return f.lastGoodPath }
func (f *fakeManagedKernel) Capabilities() kernel.Capabilities {
	return kernel.Capabilities{ManageLifecycle: true, ManageTUN: false, ReloadConfig: true}
}
func (f *fakeManagedKernel) Status(context.Context) (kernel.Status, error) {
	return kernel.Status{
		Mode:             "managed",
		State:            f.state,
		Connected:        f.state == kernel.StateRunning,
		Version:          "v1.19.0",
		MixedPort:        f.mixedPort,
		ActiveConfigPath: f.activeConfigPath,
		LastGoodPath:     f.lastGoodPath,
	}, nil
}
func (f *fakeManagedKernel) Client() *mihomo.Client { return f.client }
func (f *fakeManagedKernel) Start(context.Context) error {
	if f.startErr != nil {
		return f.startErr
	}
	f.state = kernel.StateRunning
	if f.clientOnStart != nil {
		f.client = f.clientOnStart
	}
	return nil
}
func (f *fakeManagedKernel) Stop(context.Context) error {
	f.state = kernel.StateStopped
	f.client = nil
	return nil
}
func (f *fakeManagedKernel) Reload(ctx context.Context, path string) error {
	return f.ReloadConfig(ctx, path)
}
func (f *fakeManagedKernel) ReloadConfig(_ context.Context, path string) error {
	if f.reloadErr != nil {
		return f.reloadErr
	}
	f.lastReloadedPath = path
	f.reloadedCount++
	return nil
}
func (f *fakeManagedKernel) Rollback(context.Context) error { return f.rollbackErr }
func (f *fakeManagedKernel) SwitchMixedPort(_ context.Context, port int) error {
	if f.switchPortErr != nil {
		return f.switchPortErr
	}
	f.mixedPort = port
	return nil
}
func (f *fakeManagedKernel) SetTUN(context.Context, bool) error { return kernel.ErrUnsupported }

func jsonNumber(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func newP2ATestEnv(t *testing.T) (*Server, *httptest.Server, *fakeManagedKernel, *fakeSysProxyBackend, string) {
	t.Helper()
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "starline.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	logs, err := logging.NewManager(filepath.Join(tmp, "logs"), "info")
	if err != nil {
		t.Fatalf("logging.NewManager: %v", err)
	}
	t.Cleanup(func() { _ = logs.Close() })

	fk := &fakeManagedKernel{
		state:            kernel.StateStopped,
		mixedPort:        7897,
		activeConfigPath: filepath.Join(tmp, "config", "active.yaml"),
		lastGoodPath:     filepath.Join(tmp, "config", "last_good.yaml"),
	}
	fb := &fakeSysProxyBackend{settings: sysproxy.ProxySettings{Enabled: false, Server: "", Bypass: ""}}
	sp := sysproxy.NewManager(filepath.Join(tmp, "run"), fb)
	am := assets.NewManager(assets.Options{CoreDir: filepath.Join(tmp, "core")})

	srv := NewServerWithDeps(Deps{
		Store:     st,
		Tracker:   collector.NewConnTracker(nil, st, time.Hour),
		Proxies:   collector.NewProxyPoller(nil, st, time.Hour),
		Kernel:    fk,
		Logs:      logs,
		SysProxy:  sp,
		Assets:    am,
		DataDir:   tmp,
		ConfigDir: filepath.Join(tmp, "config"),
		Options:   ServerOptions{AuthToken: "p2a-test-token"},
	})
	// Deterministic XOR stub so tests pass cleanly on both Windows and non-Windows CI.
	srv.protectFn = func(b []byte) ([]byte, error) {
		out := make([]byte, len(b))
		for i, c := range b {
			out[i] = c ^ 0x5A
		}
		return out, nil
	}
	srv.unprotectFn = func(b []byte) ([]byte, error) {
		out := make([]byte, len(b))
		for i, c := range b {
			out[i] = c ^ 0x5A
		}
		return out, nil
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return srv, ts, fk, fb, "p2a-test-token"
}

func doAuthJSON(t *testing.T, ts *httptest.Server, token, method, path string, body any) (*http.Response, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, ts.URL+path, rdr)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if method != http.MethodGet && method != http.MethodDelete {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, raw
}

func TestP2AAuthGuardOnNewRoutes(t *testing.T) {
	_, ts, _, _, _ := newP2ATestEnv(t)
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/profiles", nil},
		{http.MethodPost, "/api/profiles", map[string]any{"name": "x", "kind": "local", "content_yaml": "proxies: []"}},
		{http.MethodPost, "/api/profiles/import-clash", map[string]any{"path": "C:/nope.yaml"}},
		{http.MethodGet, "/api/kernel/status", nil},
		{http.MethodPost, "/api/kernel/start", map[string]any{}},
		{http.MethodGet, "/api/sysproxy", nil},
		{http.MethodPost, "/api/sysproxy", map[string]any{"action": "enable"}},
		{http.MethodPost, "/api/rollback", map[string]any{}},
		{http.MethodPost, "/api/diag/export", map[string]any{}},
		{http.MethodGet, "/api/assets/status", nil},
		{http.MethodPost, "/api/assets/sync", map[string]any{}},
	} {
		resp, _ := doAuthJSON(t, ts, "", tc.method, tc.path, tc.body)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s without auth = %d, want 401", tc.method, tc.path, resp.StatusCode)
		}
	}
}

func TestP2AProfilesCRUDImportOverridesAndSanitization(t *testing.T) {
	_, ts, fk, _, tok := newP2ATestEnv(t)

	sampleYAML := `
proxies:
  - { name: "NodeA", type: ss, server: 203.0.113.10, port: 443, cipher: aes-128-gcm, password: "fake-password-secret" }
  - { name: "Expire: 2030-01-01", type: ss, server: 203.0.113.11, port: 443, cipher: aes-128-gcm, password: "fake-password-secret" }
proxy-groups:
  - { name: "Proxy", type: select, proxies: ["NodeA", "Expire: 2030-01-01"] }
rules:
  - MATCH,Proxy
`

	// Create local profile; verify raw YAML secret never echoed.
	resp, raw := doAuthJSON(t, ts, tok, http.MethodPost, "/api/profiles", map[string]any{
		"name":         "Local One",
		"kind":         "local",
		"content_yaml": sampleYAML,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create local profile = %d: %s", resp.StatusCode, raw)
	}
	if strings.Contains(string(raw), "fake-password-secret") {
		t.Fatalf("create profile response leaked YAML secret: %s", raw)
	}
	var created ProfileDTO
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}

	// Remote URL pointing to loopback literal IP is rejected immediately even with fetch_now=false.
	resp, _ = doAuthJSON(t, ts, tok, http.MethodPost, "/api/profiles", map[string]any{
		"name":      "SSRF",
		"kind":      "remote",
		"url":       "http://127.0.0.1:9999/sub",
		"fetch_now": false,
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("loopback subscription URL = %d, want 400", resp.StatusCode)
	}

	// Create remote profile (no fetch); verify URL path/token never echoed, only url_host.
	secretURL := "https://sub.example.com/private/super-secret-token-xyz?flag=1"
	resp, raw = doAuthJSON(t, ts, tok, http.MethodPost, "/api/profiles", map[string]any{
		"name":      "Remote One",
		"kind":      "remote",
		"url":       secretURL,
		"fetch_now": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create remote profile = %d: %s", resp.StatusCode, raw)
	}
	if strings.Contains(string(raw), "super-secret-token-xyz") || strings.Contains(string(raw), "/private/") {
		t.Fatalf("remote profile leaked subscription URL/token: %s", raw)
	}
	var remoteDTO ProfileDTO
	_ = json.Unmarshal(raw, &remoteDTO)
	if !remoteDTO.HasURL || remoteDTO.URLHost != "sub.example.com" {
		t.Fatalf("unexpected remoteDTO: %+v", remoteDTO)
	}

	// Malicious device path rejected on import-clash.
	for _, badPath := range []string{`\\.\pipe\evil`, `\\?\C:\Windows\System32`, `CON`, `NUL.yaml`, "a\x00b"} {
		resp, _ = doAuthJSON(t, ts, tok, http.MethodPost, "/api/profiles/import-clash", map[string]any{"path": badPath})
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("import-clash(%q) = %d, want 400", badPath, resp.StatusCode)
		}
	}

	// Valid explicit import-clash dir containing a .js script -> warning emitted, never executed.
	importDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(importDir, "imported.yaml"), []byte(sampleYAML), 0o600)
	_ = os.WriteFile(filepath.Join(importDir, "hook.js"), []byte(`throw new Error("must not run")`), 0o600)
	resp, raw = doAuthJSON(t, ts, tok, http.MethodPost, "/api/profiles/import-clash", map[string]any{"path": importDir})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("import-clash valid dir = %d: %s", resp.StatusCode, raw)
	}
	var impResp ImportClashResponse
	_ = json.Unmarshal(raw, &impResp)
	if !impResp.HasUnsupportedScripts || len(impResp.Warnings) == 0 {
		t.Fatalf("expected unsupported script warning, got %+v", impResp)
	}

	// Activate local profile -> compiles & reloads via kernel adapter.
	resp, raw = doAuthJSON(t, ts, tok, http.MethodPost, "/api/profiles/"+created.ID+"/activate", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("activate profile = %d: %s", resp.StatusCode, raw)
	}
	if fk.reloadedCount != 1 {
		t.Fatalf("expected kernel reload count=1, got %d", fk.reloadedCount)
	}

	// Update overrides with long_conn preset and apply=true -> recompiles & reloads.
	preset := "long_conn"
	resp, raw = doAuthJSON(t, ts, tok, http.MethodPut, "/api/profiles/"+created.ID+"/overrides", map[string]any{
		"preset": preset,
		"apply":  true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put overrides = %d: %s", resp.StatusCode, raw)
	}
	if fk.reloadedCount != 2 {
		t.Fatalf("expected kernel reload count=2 after override apply, got %d", fk.reloadedCount)
	}

	// Export diagnostic bundle -> strict whitelist, zero secret URL/token/YAML password.
	resp, zipBytes := doAuthJSON(t, ts, tok, http.MethodPost, "/api/diag/export", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("diag export = %d: %s", resp.StatusCode, zipBytes)
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/zip") {
		t.Fatalf("unexpected Content-Type: %q", resp.Header.Get("Content-Type"))
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("invalid zip returned: %v", err)
	}
	for _, f := range zr.File {
		if !diagbundle.IsAllowedEntry(f.Name) {
			t.Errorf("disallowed zip entry: %s", f.Name)
		}
		rc, _ := f.Open()
		content, _ := io.ReadAll(rc)
		rc.Close()
		s := string(content)
		if strings.Contains(s, "super-secret-token-xyz") || strings.Contains(s, "fake-password-secret") {
			t.Errorf("zip entry %s leaked sensitive material", f.Name)
		}
	}

	// Delete remote profile.
	resp, _ = doAuthJSON(t, ts, tok, http.MethodDelete, "/api/profiles/"+remoteDTO.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete profile = %d", resp.StatusCode)
	}
}

func TestP2AKernelPortConflictSwitchPortSysProxyRollback(t *testing.T) {
	_, ts, fk, fb, tok := newP2ATestEnv(t)

	// Start with port conflict -> 409 code=port_in_use.
	fk.startErr = kernel.ErrPortInUse{Port: 7897}
	resp, raw := doAuthJSON(t, ts, tok, http.MethodPost, "/api/kernel/start", map[string]any{})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("start on port conflict = %d, want 409: %s", resp.StatusCode, raw)
	}
	var pErr PortInUseErrorResponse
	_ = json.Unmarshal(raw, &pErr)
	if pErr.Code != "port_in_use" || pErr.Port != 7897 {
		t.Fatalf("unexpected port conflict payload: %+v", pErr)
	}

	// Clear error and start -> running.
	fk.startErr = nil
	first, addr1 := loopbackListener(t)
	second, addr2 := loopbackListener(t)
	fk.mixedPort = first
	cleanTakeoverChecks(t)
	resp, raw = doAuthJSON(t, ts, tok, http.MethodPost, "/api/kernel/start", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("kernel start = %d: %s", resp.StatusCode, raw)
	}

	// Enable sysproxy -> updates mock backend.
	resp, raw = doAuthJSON(t, ts, tok, http.MethodPost, "/api/sysproxy", map[string]any{"action": "enable"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sysproxy enable = %d: %s", resp.StatusCode, raw)
	}
	if !fb.settings.Enabled || fb.settings.Server != addr1 {
		t.Fatalf("unexpected sysproxy backend settings: %+v", fb.settings)
	}

	// switch-port without confirm=true -> 400.
	resp, _ = doAuthJSON(t, ts, tok, http.MethodPost, "/api/kernel/switch-port", map[string]any{"port": second})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("switch-port without confirm = %d, want 400", resp.StatusCode)
	}

	// switch-port with confirm=true -> switches kernel port AND updates active sysproxy server.
	resp, raw = doAuthJSON(t, ts, tok, http.MethodPost, "/api/kernel/switch-port", map[string]any{"port": second, "confirm": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("switch-port = %d: %s", resp.StatusCode, raw)
	}
	if fk.mixedPort != second || fb.settings.Server != addr2 {
		t.Fatalf("expected kernel & sysproxy updated to second, got kernel=%d sysproxy=%s", fk.mixedPort, fb.settings.Server)
	}

	// Disable sysproxy -> restores original disabled state.
	resp, _ = doAuthJSON(t, ts, tok, http.MethodPost, "/api/sysproxy", map[string]any{"action": "disable"})
	if resp.StatusCode != http.StatusOK || fb.settings.Enabled {
		t.Fatalf("sysproxy disable failed: status=%d backend=%+v", resp.StatusCode, fb.settings)
	}

	// Rollback works & propagates error cleanly.
	resp, _ = doAuthJSON(t, ts, tok, http.MethodPost, "/api/rollback", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rollback = %d, want 200", resp.StatusCode)
	}
	fk.rollbackErr = errors.New("no backup")
	resp, _ = doAuthJSON(t, ts, tok, http.MethodPost, "/api/rollback", map[string]any{})
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("rollback error = %d, want 500", resp.StatusCode)
	}

	// Assets status returns 3 default geo asset specs.
	resp, raw = doAuthJSON(t, ts, tok, http.MethodGet, "/api/assets/status", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("assets status = %d: %s", resp.StatusCode, raw)
	}
	var aResp AssetsStatusResponse
	_ = json.Unmarshal(raw, &aResp)
	if len(aResp.Assets) < 3 {
		t.Fatalf("expected at least 3 geo assets, got %d", len(aResp.Assets))
	}
}

func TestP2ADynamicKernelStartBindsCollectorsAndPopulatesGroups(t *testing.T) {
	mockMihomo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"version":"v1.19.35","meta":true}`))
		case "/connections":
			_, _ = w.Write([]byte(`{"connections":[],"downloadTotal":0,"uploadTotal":0}`))
		case "/proxies":
			_, _ = w.Write([]byte(`{
				"proxies": {
					"PROXY": {"name":"PROXY","type":"Selector","now":"NodeA","all":["NodeA"],"alive":true},
					"AI-Services": {"name":"AI-Services","type":"Selector","now":"NodeA","all":["NodeA"],"alive":true},
					"NodeA": {"name":"NodeA","type":"Shadowsocks","alive":true,"history":[{"delay":42}]}
				}
			}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer mockMihomo.Close()

	_, ts, fk, _, tok := newP2ATestEnv(t)
	fk.clientOnStart = mihomo.NewClient(mockMihomo.URL, "")

	// Initially stopped with nil client: zero panic and empty proxy groups.
	resp, raw := doAuthJSON(t, ts, tok, http.MethodGet, "/api/proxies", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("initial /api/proxies = %d: %s", resp.StatusCode, raw)
	}
	var initialProxies ProxiesResponse
	_ = json.Unmarshal(raw, &initialProxies)
	if len(initialProxies.Groups) != 0 {
		t.Fatalf("expected 0 groups before start, got %d", len(initialProxies.Groups))
	}

	// Start managed kernel dynamically: collectors must bind new client and populate immediately.
	resp, raw = doAuthJSON(t, ts, tok, http.MethodPost, "/api/kernel/start", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("kernel start = %d: %s", resp.StatusCode, raw)
	}

	resp, raw = doAuthJSON(t, ts, tok, http.MethodGet, "/api/proxies", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/proxies after start = %d: %s", resp.StatusCode, raw)
	}
	var afterProxies ProxiesResponse
	_ = json.Unmarshal(raw, &afterProxies)
	names := make(map[string]bool)
	for _, g := range afterProxies.Groups {
		names[g.Name] = true
	}
	if !names["PROXY"] || !names["AI-Services"] {
		t.Fatalf("expected PROXY and AI-Services groups after dynamic start, got %+v", afterProxies.Groups)
	}

	resp, raw = doAuthJSON(t, ts, tok, http.MethodGet, "/api/overview", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/overview after start = %d: %s", resp.StatusCode, raw)
	}
	var ov OverviewResponse
	_ = json.Unmarshal(raw, &ov)
	if !ov.Onboarding.MihomoConnected || len(ov.CurrentChains) < 2 {
		t.Fatalf("expected connected overview with >=2 chains after dynamic start, got connected=%v chains=%d", ov.Onboarding.MihomoConnected, len(ov.CurrentChains))
	}

	// Stop kernel: collectors unbind cleanly and groups clear.
	resp, _ = doAuthJSON(t, ts, tok, http.MethodPost, "/api/kernel/stop", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("kernel stop = %d", resp.StatusCode)
	}
	resp, raw = doAuthJSON(t, ts, tok, http.MethodGet, "/api/proxies", nil)
	var stoppedProxies ProxiesResponse
	_ = json.Unmarshal(raw, &stoppedProxies)
	if len(stoppedProxies.Groups) != 0 {
		t.Fatalf("expected 0 groups after stop, got %d", len(stoppedProxies.Groups))
	}
}
