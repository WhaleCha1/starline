package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"starline/internal/api"
	"starline/internal/apply"
	"starline/internal/collector"
	"starline/internal/events"
	"starline/internal/kernel"
	"starline/internal/logging"
	"starline/internal/mihomo"
	"starline/internal/store"
	"starline/internal/sysproxy"
)

func TestSyncKernelClientSurvivesCallerCancel(t *testing.T) {
	logConnected := make(chan struct{}, 1)
	logCanceled := make(chan struct{}, 1)
	connsHit := make(chan struct{}, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/logs"):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			fl, _ := w.(http.Flusher)
			fmt.Fprintln(w, `{"type":"info","payload":"stream-alive"}`)
			if fl != nil {
				fl.Flush()
			}
			select {
			case logConnected <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			select {
			case logCanceled <- struct{}{}:
			default:
			}
		case r.URL.Path == "/connections":
			select {
			case connsHit <- struct{}{}:
			default:
			}
			_, _ = w.Write([]byte(`{"connections":[],"downloadTotal":0,"uploadTotal":0}`))
		case r.URL.Path == "/proxies":
			_, _ = w.Write([]byte(`{"proxies":{}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	daemonCtx, daemonCancel := context.WithCancel(context.Background())
	defer daemonCancel()

	logMgr, err := logging.NewManager("", "info")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = logMgr.Close() }()

	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	var wg sync.WaitGroup
	coord := NewRuntimeCoordinator(RuntimeCoordinatorOptions{
		Ctx:     daemonCtx,
		LogMgr:  logMgr,
		Tracker: collector.NewConnTracker(nil, st, time.Hour),
		ProxyPoller: collector.NewProxyPoller(
			nil, st, time.Hour,
		),
		SpawnBG: func(fn func()) bool {
			wg.Add(1)
			go func() {
				defer wg.Done()
				fn()
			}()
			return true
		},
	})
	defer coord.EventBus().Close()

	reqCtx, reqCancel := context.WithCancel(context.Background())
	coord.SyncKernelClient(reqCtx, mihomo.NewClient(srv.URL, ""))
	reqCancel()

	select {
	case <-logConnected:
	case <-time.After(2 * time.Second):
		t.Fatal("expected /logs stream to connect")
	}
	select {
	case <-connsHit:
	case <-time.After(2 * time.Second):
		t.Fatal("expected detached PollOnce to run even after request ctx cancelled")
	}
	select {
	case <-logCanceled:
		t.Fatal("log stream was cancelled when HTTP request context ended")
	case <-time.After(150 * time.Millisecond):
	}

	daemonCancel()
	coord.StopLogStream()
	wg.Wait()
}

func TestDashboardURLFromAddr(t *testing.T) {
	cases := []struct {
		addr string
		want string
	}{
		{"127.0.0.1:9099", "http://127.0.0.1:9099"},
		{"localhost:8080", "http://localhost:8080"},
		{"[::1]:9099", "http://[::1]:9099"},
		{"invalid", "http://127.0.0.1:9099"},
	}
	for _, tc := range cases {
		if got := dashboardURLFromAddr(tc.addr, 9099); got != tc.want {
			t.Errorf("dashboardURLFromAddr(%q) = %q, want %q", tc.addr, got, tc.want)
		}
	}
}

func TestApplyYAMLLockedRollbackLiveCtxAndError(t *testing.T) {
	bus := events.NewBus(16)
	defer bus.Close()
	sub, unsub := bus.Subscribe(events.TypeConfigReloaded)
	defer unsub()

	coord := apply.NewCoordinator(bus)
	commitErr := errors.New("db commit boom")
	rbErr := errors.New("rollback boom")
	var rbCtxAlive atomic.Bool

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Simulate request context already cancelled when Commit fails.

	_, err := coord.ApplyYAML(ctx, apply.StagedRequest{
		ProfileID: "p1",
		YAML:      []byte("port: 7897\n"),
		ConfigDir: t.TempDir(),
		Commit: func(context.Context) error {
			return commitErr
		},
		Rollback: func(rctx context.Context) error {
			rbCtxAlive.Store(rctx.Err() == nil)
			return rbErr
		},
	})
	if !rbCtxAlive.Load() {
		t.Fatal("expected rollback to receive a live non-cancelled context")
	}
	if !errors.Is(err, commitErr) || !errors.Is(err, rbErr) {
		t.Fatalf("expected joined commit+rollback error, got %v", err)
	}

	select {
	case ev := <-sub.C():
		m, ok := ev.Data.(map[string]any)
		if !ok || m["rollback_failed"] != true || m["rollback_error"] == "" {
			t.Fatalf("expected rollback_failed event metadata, got %#v", ev.Data)
		}
	case <-time.After(time.Second):
		t.Fatal("expected config_reloaded event")
	}
}

func TestServiceAvailableSingleSourceAndSysProxyCallback(t *testing.T) {
	coord := NewRuntimeCoordinator(RuntimeCoordinatorOptions{
		Ctx: context.Background(),
	})
	defer coord.EventBus().Close()

	var pubCalled atomic.Int32
	spMgr := sysproxy.NewManager(t.TempDir(), &fakeSysProxyBackend{})
	srv := api.NewServerWithDeps(api.Deps{
		Kernel:               &recoveryStubKernel{status: kernel.Status{Mode: "service", State: kernel.StateStopped}},
		SysProxy:             spMgr,
		EventBus:             coord.EventBus(),
		Apply:                coord.ApplyCoordinator(),
		ServiceAvailableFn:   coord.ServiceAvailable,
		SetServiceAvailable:  coord.SetServiceAvailable,
		PublishSysProxyState: func(st sysproxy.Status) { pubCalled.Add(1); coord.PublishSysProxyState(st) },
		Options:              api.ServerOptions{AuthToken: "tok123"},
	})

	coord.SetServiceAvailable(true)
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9099/api/service/status", nil)
	req.Header.Set("Authorization", "Bearer tok123")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var stResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &stResp); err != nil {
		t.Fatal(err)
	}
	if stResp["available"] != true {
		t.Fatalf("expected available=true from coordinator even when mc==nil, got %v", stResp)
	}

	postReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9099/api/sysproxy", bytes.NewBufferString(`{"action":"disable"}`))
	postReq.Header.Set("Authorization", "Bearer tok123")
	postReq.Header.Set("Content-Type", "application/json")
	postRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusOK {
		t.Fatalf("sysproxy status=%d body=%s", postRec.Code, postRec.Body.String())
	}
	if pubCalled.Load() != 1 {
		t.Fatalf("expected PublishSysProxyState callback once, got %d", pubCalled.Load())
	}
}

type switchPortStubKernel struct {
	recoveryStubKernel
	mu       sync.Mutex
	port     int
	strategy string
}

func (s *switchPortStubKernel) MixedPort() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.port
}
func (s *switchPortStubKernel) SwitchMixedPort(_ context.Context, p int) error {
	s.mu.Lock()
	s.port = p
	s.mu.Unlock()
	return nil
}
func (s *switchPortStubKernel) SetPortPolicy(strat string, p int) {
	s.mu.Lock()
	s.strategy = strat
	s.port = p
	s.mu.Unlock()
}
func (s *switchPortStubKernel) PortPolicy() (string, int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.strategy, s.port, false
}

func TestHandleKernelSwitchPortPersistsAndRebinds(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "switch.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	km := &switchPortStubKernel{
		recoveryStubKernel: recoveryStubKernel{status: kernel.Status{Mode: "service", State: kernel.StateRunning, Connected: true}},
		port:               7897,
		strategy:           kernel.PortStrategyStrict,
	}
	var refreshed atomic.Int32
	srv := api.NewServerWithDeps(api.Deps{
		Store:             st,
		Kernel:            km,
		RefreshCollectors: func(context.Context) { refreshed.Add(1) },
		Options:           api.ServerOptions{AuthToken: "tok123"},
	})

	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9099/api/kernel/switch-port", bytes.NewBufferString(`{"port":17897,"confirm":true}`))
	req.Header.Set("Authorization", "Bearer tok123")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("switch-port status=%d body=%s", rec.Code, rec.Body.String())
	}
	if refreshed.Load() != 1 {
		t.Fatalf("expected RefreshCollectors to run on switch-port, got %d", refreshed.Load())
	}
	autoCfg, err := api.LoadAutomationConfig(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	if autoCfg.PreferredPort != 17897 {
		t.Fatalf("expected persisted preferred_port=17897, got %d", autoCfg.PreferredPort)
	}
	_, pref, _ := km.PortPolicy()
	if pref != 17897 {
		t.Fatalf("expected kernel SetPortPolicy(17897), got %d", pref)
	}
}

func TestCloseSubscribersUnblocksHTTPShutdown(t *testing.T) {
	bus := events.NewBus(16)
	logMgr, err := logging.NewManager("", "info")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = logMgr.Close() }()

	srv := api.NewServerWithDeps(api.Deps{
		EventBus: bus,
		Logs:     logMgr,
		Options:  api.ServerOptions{AuthToken: "tok123"},
	})
	httpSrv := api.NewHTTPServer("127.0.0.1:0", srv.Handler())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = httpSrv.Serve(ln)
	}()

	reqCtx, reqCancel := context.WithCancel(context.Background())
	defer reqCancel()

	var sseWG sync.WaitGroup
	for _, path := range []string{"/api/events", "/api/logs/stream"} {
		sseWG.Add(1)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://"+ln.Addr().String()+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer tok123")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		go func() {
			defer sseWG.Done()
			defer resp.Body.Close()
			buf := make([]byte, 256)
			for {
				if _, rerr := resp.Body.Read(buf); rerr != nil {
					return
				}
			}
		}()
	}

	bus.Close()
	logMgr.CloseSubscribers()

	start := time.Now()
	sctx, scancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer scancel()
	if err := httpSrv.Shutdown(sctx); err != nil {
		t.Fatalf("Shutdown timed out or failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("expected immediate SSE shutdown, took %v", elapsed)
	}
	<-serveDone
	sseWG.Wait()
}

func TestHandleCheckOutputSkippedValidatorPasses(t *testing.T) {
	var out, errBuf bytes.Buffer
	opts := &cliOptions{out: &out, err: &errBuf}
	res := map[string]any{
		"mihomo_syntax_ok": true,
		"validator_ok":     false,
		"validator_status": "skipped",
		"fail_count":       0,
	}
	if err := handleCheckOutput(opts, res, nil, false); err != nil {
		t.Fatalf("expected skipped validator with syntax ok to pass, got %v", err)
	}
	res["mihomo_syntax_ok"] = false
	if err := handleCheckOutput(opts, res, nil, false); err == nil {
		t.Fatal("expected syntax failure to return error even when validator is skipped")
	}
}

func TestRunServeListenFailureNoRace(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var out, errBuf bytes.Buffer
	tmp := t.TempDir()
	opts := &cliOptions{out: &out, err: &errBuf}
	cmd := newRootCmd(opts, runServe)
	cmd.SetContext(context.Background())
	opts.serveCfg.noTray = true
	opts.serveCfg.cfg.ListenAddr = ln.Addr().String()
	opts.serveCfg.cfg.DataDir = tmp
	opts.serveCfg.cfg.RunDir = filepath.Join(tmp, "run")
	opts.serveCfg.cfg.TokenFile = filepath.Join(tmp, "run", "token")
	opts.serveCfg.cfg.DBPath = filepath.Join(tmp, "starline.db")
	opts.serveCfg.cfg.LogDir = filepath.Join(tmp, "logs")
	opts.serveCfg.cfg.MihomoURL = "http://127.0.0.1:1"
	opts.serveCfg.cfg.ProxyURL = "http://127.0.0.1:2"

	if err := runServe(cmd, opts); err == nil {
		t.Fatal("expected listen error on occupied port")
	}
}
