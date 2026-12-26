package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"starline/internal/api"
	"starline/internal/apply"
	"starline/internal/config"
	"starline/internal/kernel"
	"starline/internal/logging"
	"starline/internal/mihomo"
	"starline/internal/secret"
	"starline/internal/store"
	"starline/internal/svcmgr"
	"starline/internal/svcproto"
	"starline/internal/sysproxy"
)

type rotatingSvcClient struct {
	mu      sync.Mutex
	url     string
	secret  string
	running bool
}

func (c *rotatingSvcClient) Status(context.Context) (kernel.ServiceStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := kernel.StateStopped
	if c.running {
		st = kernel.StateRunning
	}
	return kernel.ServiceStatus{
		Running:        c.running,
		State:          st,
		PID:            4242,
		ControllerURL:  c.url,
		Secret:         c.secret,
		MixedPort:      7897,
		KernelVersion:  "v1.19.0",
		ServiceVersion: "0.2.0",
	}, nil
}
func (c *rotatingSvcClient) Start(context.Context, []byte, int, *bool) (kernel.ServiceStatus, error) {
	return c.Status(context.Background())
}
func (c *rotatingSvcClient) Stop(context.Context) error { return nil }
func (c *rotatingSvcClient) Reload(context.Context, []byte) (kernel.ServiceStatus, error) {
	return c.Status(context.Background())
}
func (c *rotatingSvcClient) SetTUN(context.Context, bool) (kernel.ServiceStatus, error) {
	return c.Status(context.Background())
}
func (c *rotatingSvcClient) UpgradeKernel(context.Context, string) (kernel.ServiceUpgradeResult, error) {
	return kernel.ServiceUpgradeResult{}, nil
}
func (c *rotatingSvcClient) UWPExempt(context.Context, string, bool) (kernel.ServiceUWPExemptResult, error) {
	return kernel.ServiceUWPExemptResult{}, nil
}

func TestServiceBridgeOnClientChangeRotatesClient(t *testing.T) {
	logMgr, err := logging.NewManager("", "info")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = logMgr.Close() }()

	var seen []*mihomo.Client
	var mu sync.Mutex
	rt := &kernelRuntime{
		manager:   kernel.NewSwitchableManager(nil),
		configDir: t.TempDir(),
		logMgr:    logMgr,
		onClientFn: func(mc *mihomo.Client) {
			mu.Lock()
			seen = append(seen, mc)
			mu.Unlock()
		},
	}

	fakeSvc := &rotatingSvcClient{running: true, url: "http://127.0.0.1:19091", secret: "sec-one"}
	var adapter *kernel.ServiceMihomoAdapter
	adapter = kernel.NewServiceMihomoAdapter(fakeSvc, kernel.ServiceAdapterOptions{
		MixedPort:        7897,
		ActiveConfigPath: filepath.Join(rt.configDir, "active.yaml"),
		OnStateChange:    rt.makeStateHandler(func() kernel.Manager { return adapter }),
		OnClientChange: func(mc *mihomo.Client) {
			cur := rt.manager.Current()
			if cur == nil || cur != adapter {
				return
			}
			rt.onClientFn(mc)
		},
	})
	rt.manager.Swap(adapter)

	if _, err := adapter.Status(context.Background()); err != nil {
		t.Fatalf("Status 1: %v", err)
	}
	fakeSvc.mu.Lock()
	fakeSvc.url = "http://127.0.0.1:19092"
	fakeSvc.secret = "sec-two"
	fakeSvc.mu.Unlock()
	if _, err := adapter.Status(context.Background()); err != nil {
		t.Fatalf("Status 2: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seen) < 2 || seen[len(seen)-1] == nil || seen[len(seen)-1] == seen[0] {
		t.Fatalf("expected rotated client notification, got %v", seen)
	}
}

func TestHandleStaticRejectsEscapingSymlink(t *testing.T) {
	webDir := t.TempDir()
	outsideDir := t.TempDir()
	secretFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("TOP_SECRET_LEAK"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<html>ok</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretFile, filepath.Join(webDir, "leak.txt")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	srv := api.NewServerWithDeps(api.Deps{
		WebDistDir: webDir,
		Options:    api.ServerOptions{AuthToken: "tok123"},
	})
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9099/leak.txt", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if bytes.Contains(rec.Body.Bytes(), []byte("TOP_SECRET_LEAK")) {
		t.Fatalf("handleStatic leaked escaping symlink content: %s", rec.Body.String())
	}
}

func TestStrictWindowAndLimitRejectMalformed(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "q.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	srv := api.NewServerWithDeps(api.Deps{
		Store:   st,
		Options: api.ServerOptions{AuthToken: "tok123"},
	})
	for _, path := range []string{
		"/api/overview?window=bogus",
		"/api/overview?window=99999h",
		"/api/sessions?window=500d",
		"/api/sessions?limit=abc",
		"/api/sessions?limit=0",
		"/api/histogram?window=-1h",
		"/api/timeline?limit=-5",
		"/api/reliability?window=xyz",
	} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9099"+path, nil)
		req.Header.Set("Authorization", "Bearer tok123")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("GET %s = %d, want 400 (body=%s)", path, rec.Code, rec.Body.String())
		}
	}
}

type uninstallStubInstaller struct {
	err error
}

func (u *uninstallStubInstaller) BinaryStatus(string) svcmgr.BinaryInfo {
	return svcmgr.BinaryInfo{SvcExeFound: true}
}
func (u *uninstallStubInstaller) Install(context.Context, svcmgr.InstallOptions) error { return nil }
func (u *uninstallStubInstaller) Uninstall(context.Context) error                      { return u.err }

type restoreTUNStubKernel struct {
	recoveryStubKernel
	mu         sync.Mutex
	stopCalls  int
	startCalls int
	tunCalls   []bool
	tunEnabled bool
}

func (k *restoreTUNStubKernel) Stop(context.Context) error {
	k.mu.Lock()
	k.stopCalls++
	k.status.State = kernel.StateStopped
	k.status.Connected = false
	k.mu.Unlock()
	return nil
}
func (k *restoreTUNStubKernel) Start(context.Context) error {
	k.mu.Lock()
	k.startCalls++
	k.status.State = kernel.StateRunning
	k.status.Connected = true
	k.mu.Unlock()
	return nil
}
func (k *restoreTUNStubKernel) SetTUN(_ context.Context, en bool) error {
	k.mu.Lock()
	k.tunCalls = append(k.tunCalls, en)
	k.tunEnabled = en
	k.mu.Unlock()
	return nil
}
func (k *restoreTUNStubKernel) TUNEnabled() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.tunEnabled
}
func (k *restoreTUNStubKernel) ServiceVersion() string { return "0.2.0" }

func TestServiceUninstallCancelledRestoresKernelAndReconnectError(t *testing.T) {
	km := &restoreTUNStubKernel{
		recoveryStubKernel: recoveryStubKernel{status: kernel.Status{Mode: "service", State: kernel.StateRunning, Connected: true}},
		tunEnabled:         true,
	}
	srv := api.NewServerWithDeps(api.Deps{
		Kernel:           km,
		ServiceInstaller: &uninstallStubInstaller{err: svcmgr.ErrCancelled},
		ServiceConnectFn: func(context.Context) (bool, error) {
			return false, errors.New("pipe refused")
		},
		Options: api.ServerOptions{AuthToken: "tok123"},
	})

	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9099/api/service/uninstall", bytes.NewBufferString(`{"confirm":true}`))
	req.Header.Set("Authorization", "Bearer tok123")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("uninstall status=%d body=%s", rec.Code, rec.Body.String())
	}
	km.mu.Lock()
	startCalls, stopCalls := km.startCalls, km.stopCalls
	tunCalls := append([]bool(nil), km.tunCalls...)
	km.mu.Unlock()
	if stopCalls != 1 || startCalls != 1 || len(tunCalls) != 2 || tunCalls[0] != false || tunCalls[1] != true {
		t.Fatalf("expected stop+start and tun false->true restore, got stop=%d start=%d tun=%v", stopCalls, startCalls, tunCalls)
	}

	rreq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9099/api/service/reconnect", bytes.NewBufferString(`{}`))
	rreq.Header.Set("Authorization", "Bearer tok123")
	rreq.Header.Set("Content-Type", "application/json")
	rrec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rrec, rreq)
	var rr api.ServiceReconnectResponse
	if err := json.Unmarshal(rrec.Body.Bytes(), &rr); err != nil {
		t.Fatal(err)
	}
	if rr.OK || rr.Connected {
		t.Fatalf("expected ok=false connected=false on reconnect error, got %+v", rr)
	}
	if rr.ServiceStatus == nil || rr.ServiceStatus.ServiceVersion != "0.2.0" || rr.ServiceStatus.ProtocolVersion != svcproto.ProtocolVersion {
		t.Fatalf("expected enriched service status metadata, got %+v", rr.ServiceStatus)
	}
}

func TestSyncOwnedSysProxyIgnoresForeignPACAndExternalHijack(t *testing.T) {
	backend := &fakeSysProxyBackend{
		settings: sysproxy.ProxySettings{Enabled: true, Server: "127.0.0.1:7897", Bypass: sysproxy.DefaultBypass},
	}
	spMgr := sysproxy.NewManager(t.TempDir(), backend)
	if err := spMgr.Enable("127.0.0.1:7897", sysproxy.DefaultBypass); err != nil {
		t.Fatal(err)
	}
	// Simulate external client hijacking proxy server while snapshot remains dirty.
	backend.settings.Server = "10.0.0.5:8080"

	srv := api.NewServerWithDeps(api.Deps{
		Kernel:   &switchPortStubKernel{port: 7897, strategy: kernel.PortStrategyAutoFallback},
		SysProxy: spMgr,
		Options:  api.ServerOptions{AuthToken: "tok123"},
	})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9099/api/kernel/switch-port", bytes.NewBufferString(`{"port":17898,"confirm":true}`))
	req.Header.Set("Authorization", "Bearer tok123")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("switch-port status=%d body=%s", rec.Code, rec.Body.String())
	}
	if backend.settings.Server != "10.0.0.5:8080" {
		t.Fatalf("syncOwnedSysProxy overwrote externally modified proxy: %s", backend.settings.Server)
	}
}

type failingReloadCommitKernel struct {
	recoveryStubKernel
	rbCalled atomic.Int32
}

func (k *failingReloadCommitKernel) Capabilities() kernel.Capabilities {
	return kernel.Capabilities{ReloadConfig: true}
}
func (k *failingReloadCommitKernel) ReloadConfig(context.Context, string) error { return nil }
func (k *failingReloadCommitKernel) LastGoodPath() string                       { return "/tmp/last_good.yaml" }
func (k *failingReloadCommitKernel) Rollback(context.Context) error {
	k.rbCalled.Add(1)
	return nil
}

func TestValidateAndApplyActiveWithCommitRollsBackOnDBFailure(t *testing.T) {
	enc, err := secret.Protect([]byte("proxies:\n  - name: p1\n    type: ss\n    server: 1.1.1.1\n    port: 443\n    cipher: aes-128-gcm\n    password: test\nproxy-groups:\n  - name: PROXY\n    type: select\n    proxies: [p1]\nrules:\n  - MATCH,PROXY\n"))
	if err != nil {
		t.Skipf("secret.Protect unavailable on this platform: %v", err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "val.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rec := store.ProfileRecord{
		ID:             "p-active",
		Name:           "Active",
		Kind:           store.ProfileKindRemote,
		Active:         true,
		ContentYAMLEnc: enc,
	}
	if err := st.UpsertProfile(context.Background(), rec); err != nil {
		t.Fatal(err)
	}

	km := &failingReloadCommitKernel{}
	coord := NewRuntimeCoordinator(RuntimeCoordinatorOptions{
		Ctx:        context.Background(),
		KernelMgr:  km,
		ApplyCoord: apply.NewCoordinator(nil),
	})
	coord.SetProfileApplyDeps(st, config.Config{MihomoURL: "http://127.0.0.1:9097"}, t.TempDir())
	commitErr := errors.New("db write fail")
	err = coord.ValidateAndApplyActiveWithCommit(context.Background(), rec, func(context.Context) error {
		return commitErr
	})
	if !errors.Is(err, commitErr) {
		t.Fatalf("expected commitErr, got %v", err)
	}
	if km.rbCalled.Load() != 1 {
		t.Fatalf("expected kernel rollback on commit failure, got %d", km.rbCalled.Load())
	}
}
