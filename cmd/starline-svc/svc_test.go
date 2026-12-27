package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"starline/internal/mihomo"
	"starline/internal/svcpipc"
	"starline/internal/svcproto"
)

type fakeKernelProc struct {
	pid      int
	version  string
	meta     bool
	waitCh   chan error
	mu       sync.Mutex
	reloaded []string
	stopped  bool
}

func (p *fakeKernelProc) PID() int                { return p.pid }
func (p *fakeKernelProc) Version() (string, bool) { return p.version, p.meta }
func (p *fakeKernelProc) Wait() <-chan error      { return p.waitCh }
func (p *fakeKernelProc) Reload(_ context.Context, cfgPath string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reloaded = append(p.reloaded, cfgPath)
	return nil
}
func (p *fakeKernelProc) Stop(_ context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.stopped {
		p.stopped = true
		close(p.waitCh)
	}
	return nil
}

type fakeRunner struct {
	mu            sync.Mutex
	preflightErr  error
	preflightYAML []string
	lastSecret    string
	lastProc      *fakeKernelProc
}

func (r *fakeRunner) Preflight(_ context.Context, _, _, cfgPath, _ string) error {
	b, err := os.ReadFile(cfgPath)
	if err == nil {
		r.mu.Lock()
		r.preflightYAML = append(r.preflightYAML, string(b))
		r.mu.Unlock()
	}
	return r.preflightErr
}

func (r *fakeRunner) Start(_ context.Context, _, _, _, _, secret string) (KernelProcess, error) {
	p := &fakeKernelProc{
		pid:     12345,
		version: "v1.19.35",
		meta:    true,
		waitCh:  make(chan error),
	}
	r.mu.Lock()
	r.lastSecret = secret
	r.lastProc = p
	r.mu.Unlock()
	return p, nil
}

type fakeUpgrader struct {
	lastVersion string
}

func (u *fakeUpgrader) Upgrade(_ context.Context, version string) (svcproto.UpgradeKernelResult, error) {
	u.lastVersion = version
	return svcproto.UpgradeKernelResult{
		Version:         version,
		PreviousVersion: "v1.19.35",
		Applied:         true,
	}, nil
}

type fakeExempter struct {
	lastPFN    string
	lastEnable bool
}

func (e *fakeExempter) SetExempt(_ context.Context, pfn string, enable bool) (svcproto.UWPExemptResult, error) {
	e.lastPFN = pfn
	e.lastEnable = enable
	return svcproto.UWPExemptResult{PackageFamily: pfn, Enabled: enable, Message: "ok"}, nil
}

func TestServiceHandlerEndToEndOverInMemoryPipe(t *testing.T) {
	runDir := t.TempDir()
	runner := &fakeRunner{}
	upgrader := &fakeUpgrader{}
	exempter := &fakeExempter{}

	var logMu sync.Mutex
	var logs []string
	logger := func(level, msg string) {
		logMu.Lock()
		logs = append(logs, level+":"+msg)
		logMu.Unlock()
	}

	h := NewHandler(HandlerConfig{
		RunDir:         runDir,
		KernelExe:      filepath.Join(runDir, "mihomo.exe"),
		ControllerPort: 19097,
		AllowTUN:       true,
		Runner:         runner,
		Upgrader:       upgrader,
		Exempter:       exempter,
		RestrictDir:    func(dir string) error { return os.MkdirAll(dir, 0o700) },
		Logger:         logger,
	})

	tr := svcpipc.NewInMemoryTransport(svcpipc.PeerInfo{PID: 555, ImagePath: `C:\Starline\starline.exe`, Verified: true})
	srv, err := svcpipc.NewServer(svcpipc.ServerOptions{
		PipeName:  "svc-test",
		Transport: tr,
		Logger:    logger,
		Handler:   h.Handle,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- srv.Serve(ctx)
	}()
	time.Sleep(25 * time.Millisecond)

	cli := svcpipc.NewClient(svcpipc.ClientOptions{PipeName: "svc-test", Transport: tr})

	// 1. Initial status is stopped.
	st0, err := cli.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st0.Running || st0.State != "stopped" {
		t.Fatalf("expected stopped initially, got %+v", st0)
	}

	// 2. Reject path traversal YAML on start.
	badYAML := []byte("rule-providers:\n  x:\n    type: file\n    path: ../escape.yaml\n")
	if _, err := cli.Start(ctx, svcproto.StartParams{YAML: badYAML}); err == nil {
		t.Fatal("expected traversal YAML to be rejected")
	} else {
		var apiErr *svcpipc.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != svcproto.CodeSanitizeRejected {
			t.Fatalf("expected sanitize_rejected, got %v", err)
		}
	}

	// 3. Start with untrusted script & external-controller -> sanitized & locked down.
	rawYAML := []byte(`
mixed-port: 7897
external-controller: 0.0.0.0:8888
secret: weak-secret
script:
  code: "return config;"
proxies:
  - name: demo
    type: ss
    server: 198.51.100.2
    port: 443
    cipher: aes-256-gcm
    password: dummy
`)
	st1, err := cli.Start(ctx, svcproto.StartParams{YAML: rawYAML, MixedPort: 17897})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !st1.Running || st1.PID != 12345 || !strings.HasPrefix(st1.ControllerURL, "http://127.0.0.1:") {
		t.Fatalf("unexpected start status: %+v", st1)
	}
	if len(st1.Secret) != 64 || st1.Secret == "weak-secret" {
		t.Fatalf("expected freshly regenerated 32B secret")
	}
	if len(runner.preflightYAML) == 0 || strings.Contains(runner.preflightYAML[0], "script:") {
		t.Fatal("expected sanitized YAML without script: to reach preflight")
	}

	// 4. Enable TUN via SetTUN. The fake process accepts the full reload;
	// its in-memory controller must explicitly confirm the resulting value.
	ctrl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected %s before applying TUN defaults", r.Method)
		}
		_, _ = w.Write([]byte(`{"tun":{"enable":true}}`))
	}))
	t.Cleanup(ctrl.Close)
	h.mu.Lock()
	h.ctrlClient = mihomo.NewClient(ctrl.URL, st1.Secret)
	h.mu.Unlock()
	stTUN, err := cli.SetTUN(ctx, true)
	if err != nil {
		t.Fatalf("SetTUN(true): %v", err)
	}
	if !stTUN.TUNEnabled {
		t.Fatal("expected TUNEnabled=true")
	}
	lastPreflight := runner.preflightYAML[len(runner.preflightYAML)-1]
	if !strings.Contains(lastPreflight, "enable: true") {
		t.Fatalf("expected tun.enable: true in reloaded YAML:\n%s", lastPreflight)
	}

	// 5. Failed reload preflight preserves healthy running state.
	runner.preflightErr = errors.New("syntax error")
	if _, err := cli.Reload(ctx, rawYAML); err == nil {
		t.Fatal("expected reload failure on preflight error")
	}
	runner.preflightErr = nil
	stAfterFail, err := cli.Status(ctx)
	if err != nil || !stAfterFail.Running {
		t.Fatalf("expected kernel to remain running after failed reload, got %+v err=%v", stAfterFail, err)
	}

	// 6. Upgrade kernel accepts only semver.
	if _, err := cli.UpgradeKernel(ctx, "https://evil.invalid/mihomo.exe"); err == nil {
		t.Fatal("expected URL rejected by UpgradeKernel")
	}
	upRes, err := cli.UpgradeKernel(ctx, "v1.19.36")
	if err != nil || !upRes.Applied || upgrader.lastVersion != "v1.19.36" {
		t.Fatalf("unexpected upgrade result: %+v err=%v", upRes, err)
	}

	// 7. UWP exempt validates PFN and delegates safely.
	if _, err := cli.UWPExempt(ctx, "bad;cmd", true); err == nil {
		t.Fatal("expected invalid PFN rejected")
	}
	uwpRes, err := cli.UWPExempt(ctx, "Microsoft.WindowsStore_8wekyb3d8bbwe", true)
	if err != nil || !uwpRes.Enabled || exempter.lastPFN != "Microsoft.WindowsStore_8wekyb3d8bbwe" {
		t.Fatalf("unexpected UWP exempt result: %+v err=%v", uwpRes, err)
	}

	// 8. Stop cleanly.
	stStop, err := cli.Stop(ctx)
	if err != nil || stStop.Running {
		t.Fatalf("expected stopped state, got %+v err=%v", stStop, err)
	}

	// 9. Verify ephemeral secret was NEVER logged.
	logMu.Lock()
	for _, entry := range logs {
		if strings.Contains(entry, st1.Secret) {
			t.Fatalf("ephemeral secret leaked into log: %s", entry)
		}
	}
	logMu.Unlock()

	_ = srv.Close()
	<-done
}
