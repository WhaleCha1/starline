package kernel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"starline/internal/mihomo"
)

func TestMain(m *testing.M) {
	code := m.Run()
	if fakeBinPath != "" {
		_ = os.RemoveAll(filepath.Dir(fakeBinPath))
	}
	os.Exit(code)
}

var (
	fakeBinOnce sync.Once
	fakeBinPath string
	fakeBinErr  error
)

// fakeMihomoSource compiles a tiny mock Mihomo binary supporting:
// - -t -d <dir> -f <cfg>: validates YAML marker "INVALID_SYNTAX"
// - -d <dir> -f <cfg>: binds external-controller with Bearer secret auth,
//   serves /version, PUT /configs?force=true, PATCH /configs.
// Special markers in YAML drive deterministic test behaviors without touching TUN or real networks.
const fakeMihomoSource = `package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

type cfgDoc struct {
	ExternalController string ` + "`yaml:\"external-controller\"`" + `
	Secret             string ` + "`yaml:\"secret\"`" + `
	MixedPort          int    ` + "`yaml:\"mixed-port\"`" + `
	Version            string ` + "`yaml:\"fake-version\"`" + `
	Invalid            bool   ` + "`yaml:\"fake-invalid\"`" + `
	FailReload         bool   ` + "`yaml:\"fake-fail-reload\"`" + `
	HangVersionReload  bool   ` + "`yaml:\"fake-hang-version-on-reload\"`" + `
	CrashAfterMs       int    ` + "`yaml:\"fake-crash-after-ms\"`" + `
	CrashLog           string ` + "`yaml:\"fake-crash-log\"`" + `
	ExitCode           int    ` + "`yaml:\"fake-exit-code\"`" + `
}

func loadCfg(path string) (cfgDoc, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return cfgDoc{}, err
	}
	var c cfgDoc
	if err := yaml.Unmarshal(b, &c); err != nil {
		return cfgDoc{}, err
	}
	if c.Invalid {
		return c, fmt.Errorf("invalid config marker present")
	}
	return c, nil
}

func main() {
	testOnly := flag.Bool("t", false, "test config")
	_ = flag.String("d", "", "work dir")
	cfgPath := flag.String("f", "", "config file")
	flag.Parse()

	cfg, err := loadCfg(*cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
	if *testOnly {
		fmt.Fprintln(os.Stdout, "configuration file test is successful")
		os.Exit(0)
	}
	if cfg.ExternalController == "" {
		fmt.Fprintln(os.Stderr, "missing external-controller")
		os.Exit(1)
	}

	var mu sync.RWMutex
	cur := cfg
	if cur.Version == "" {
		cur.Version = "fake-v1.0.0"
	}

	mux := http.NewServeMux()
	authOK := func(r *http.Request) bool {
		mu.RLock()
		sec := cur.Secret
		mu.RUnlock()
		if sec == "" {
			return true
		}
		return r.Header.Get("Authorization") == "Bearer "+sec
	}

	mux.HandleFunc("/version", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mu.RLock()
		hang := cur.HangVersionReload
		ver := cur.Version
		mu.RUnlock()
		if hang {
			time.Sleep(3 * time.Second)
			http.Error(w, "unhealthy", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"meta": true, "version": ver})
	})

	mux.HandleFunc("/configs", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.Method {
		case http.MethodPut:
			var body struct {
				Path string ` + "`json:\"path\"`" + `
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			next, err := loadCfg(body.Path)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if next.FailReload {
				http.Error(w, "simulated reload failure", http.StatusInternalServerError)
				return
			}
			mu.Lock()
			if next.Version == "" {
				next.Version = "fake-v1.0.0"
			}
			if next.Secret == "" {
				next.Secret = cur.Secret
			}
			cur = next
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case http.MethodPatch:
			var patch map[string]any
			if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if mp, ok := patch["mixed-port"].(float64); ok {
				mu.Lock()
				cur.MixedPort = int(mp)
				mu.Unlock()
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	ln, err := net.Listen("tcp", cfg.ExternalController)
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
	go func() {
		if cfg.CrashAfterMs > 0 {
			time.Sleep(time.Duration(cfg.CrashAfterMs) * time.Millisecond)
			if cfg.CrashLog != "" {
				fmt.Fprintln(os.Stderr, strings.ReplaceAll(cfg.CrashLog, "$SECRET", cfg.Secret))
			}
			code := cfg.ExitCode
			if code == 0 {
				code = 2
			}
			os.Exit(code)
		}
	}()
	srv := &http.Server{Handler: mux}
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
}
`

func buildFakeMihomo(t *testing.T) string {
	t.Helper()
	fakeBinOnce.Do(func() {
		dir, err := os.MkdirTemp("", "starline-fake-mihomo-*")
		if err != nil {
			fakeBinErr = err
			return
		}
		src := filepath.Join(dir, "main.go")
		if err := os.WriteFile(src, []byte(fakeMihomoSource), 0o600); err != nil {
			fakeBinErr = err
			return
		}
		binName := "fake-mihomo"
		if runtime.GOOS == "windows" {
			binName += ".exe"
		}
		out := filepath.Join(dir, binName)
		cmd := exec.Command("go", "build", "-o", out, src)
		cmd.Dir = "."
		if b, err := cmd.CombinedOutput(); err != nil {
			fakeBinErr = fmt.Errorf("build fake mihomo: %v: %s", err, string(b))
			return
		}
		fakeBinPath = out
	})
	if fakeBinErr != nil {
		t.Fatalf("fake mihomo build failed: %v", fakeBinErr)
	}
	return fakeBinPath
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("freeTCPPort: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func writeYAML(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestManagedResolveExePath(t *testing.T) {
	dataDir := t.TempDir()
	if got := ResolveExePath("", dataDir); got != "" {
		t.Fatalf("expected empty when missing, got %q", got)
	}
	if got := ResolveExePath(filepath.Join(dataDir, "missing.exe"), dataDir); got != "" {
		t.Fatalf("expected empty when explicit path missing, got %q", got)
	}

	coreName := "mihomo"
	if runtime.GOOS == "windows" {
		coreName = "mihomo.exe"
	}
	coreExe := filepath.Join(dataDir, "core", coreName)
	writeYAML(t, coreExe, "stub")
	if got := ResolveExePath("", dataDir); got != coreExe {
		t.Fatalf("ResolveExePath dataDir = %q, want %q", got, coreExe)
	}

	explicit := filepath.Join(dataDir, "custom-mihomo.exe")
	writeYAML(t, explicit, "stub")
	if got := ResolveExePath(explicit, dataDir); got != explicit {
		t.Fatalf("ResolveExePath explicit = %q, want %q", got, explicit)
	}
}

func TestManagedSecretFailClosed(t *testing.T) {
	orig := randRead
	randRead = func([]byte) (int, error) {
		return 0, errors.New("entropy exhausted")
	}
	defer func() { randRead = orig }()

	if _, err := generateControllerSecret(); err == nil {
		t.Fatalf("expected fail-closed error on CSPRNG failure")
	}
}

func TestManagedLifecycleDynamicPortAndMixedPortConflict(t *testing.T) {
	exe := buildFakeMihomo(t)
	dataDir := t.TempDir()
	mixedPort := freeTCPPort(t)
	preferredCtrl := freeTCPPort(t)

	// Occupy preferred controller port to force dynamic allocation.
	ctrlBlocker, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", preferredCtrl))
	if err != nil {
		t.Fatalf("occupy ctrl port: %v", err)
	}
	defer ctrlBlocker.Close()

	var logs []string
	var logMu sync.Mutex
	mgr := NewManagedMihomoAdapter(ManagedOptions{
		ExePath:        exe,
		DataDir:        dataDir,
		MixedPort:      mixedPort,
		PortStrategy:   PortStrategyStrict,
		ControllerPort: preferredCtrl,
		ReadyTimeout:   5 * time.Second,
		Logger: func(level, msg string) {
			logMu.Lock()
			logs = append(logs, level+":"+msg)
			logMu.Unlock()
		},
	})
	var _ Manager = mgr

	if caps := mgr.Capabilities(); !caps.ManageLifecycle || caps.ManageTUN || !caps.ReloadConfig {
		t.Fatalf("unexpected caps: %+v", caps)
	}

	activeCfg := mgr.ActiveConfigPath()
	writeYAML(t, activeCfg, "mode: rule\nfake-version: v1.0.0\ntun:\n  enable: true\n")

	ctx := context.Background()
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = mgr.Stop(context.Background()) }()

	st, err := mgr.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !st.Connected || st.State != StateRunning || st.MixedPort != mixedPort || st.Version != "v1.0.0" {
		t.Fatalf("unexpected status: %+v", st)
	}
	if strings.Contains(st.URL, fmt.Sprintf(":%d", preferredCtrl)) {
		t.Fatalf("expected dynamic controller port different from occupied %d, got %s", preferredCtrl, st.URL)
	}

	// Ensure tun.enable was clamped to false in active.yaml and secret is not exposed in logs/status.
	activeBytes, _ := os.ReadFile(activeCfg)
	if strings.Contains(string(activeBytes), "enable: true") {
		t.Fatalf("expected tun.enable clamped to false, got:\n%s", string(activeBytes))
	}
	mgr.mu.RLock()
	firstSecret := mgr.secret
	mgr.mu.RUnlock()
	if len(firstSecret) != 64 {
		t.Fatalf("expected 64-char hex secret, got len=%d", len(firstSecret))
	}
	if strings.Contains(st.LastError+st.Error+st.URL, firstSecret) {
		t.Fatalf("secret leaked in status")
	}
	logMu.Lock()
	joinedLogs := strings.Join(logs, "\n")
	logMu.Unlock()
	if strings.Contains(joinedLogs, firstSecret) {
		t.Fatalf("secret leaked in logs")
	}

	if !errors.Is(mgr.SetTUN(ctx, true), ErrUnsupported) {
		t.Fatalf("expected SetTUN ErrUnsupported in P2-A")
	}

	// Stop and verify a new secret is generated on next start.
	if err := mgr.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	st, _ = mgr.Status(ctx)
	if st.State != StateStopped || st.Connected {
		t.Fatalf("expected stopped status, got %+v", st)
	}

	// Occupy mixed-port and verify ErrPortInUse (never silently drifts).
	mpBlocker, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", mixedPort))
	if err != nil {
		t.Fatalf("occupy mixed-port: %v", err)
	}
	defer mpBlocker.Close()

	err = mgr.Start(ctx)
	var portErr ErrPortInUse
	if !errors.As(err, &portErr) || portErr.Port != mixedPort {
		t.Fatalf("expected ErrPortInUse{Port:%d}, got %v", mixedPort, err)
	}
	if mgr.MixedPort() != mixedPort {
		t.Fatalf("mixed-port drifted from %d to %d", mixedPort, mgr.MixedPort())
	}
	_ = mpBlocker.Close()

	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("second Start: %v", err)
	}
	mgr.mu.RLock()
	secondSecret := mgr.secret
	mgr.mu.RUnlock()
	if secondSecret == firstSecret {
		t.Fatalf("expected rotated CSPRNG secret on restart")
	}
}

func TestManagedBackoffAndDegradedCircuitBreaker(t *testing.T) {
	exe := buildFakeMihomo(t)
	dataDir := t.TempDir()
	mixedPort := freeTCPPort(t)
	ctrlPort := freeTCPPort(t)

	mgr := NewManagedMihomoAdapter(ManagedOptions{
		ExePath:        exe,
		DataDir:        dataDir,
		MixedPort:      mixedPort,
		ControllerPort: ctrlPort,
		MaxRestarts:    5,
		Backoff:        []time.Duration{20 * time.Millisecond, 30 * time.Millisecond, 40 * time.Millisecond, 50 * time.Millisecond},
		ReadyTimeout:   3 * time.Second,
		StableDuration: 10 * time.Second,
	})

	writeYAML(t, mgr.ActiveConfigPath(), "mode: rule\nfake-version: crasher\nfake-crash-after-ms: 150\nfake-crash-log: \"fatal secret=$SECRET\"\nfake-exit-code: 2\n")

	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = mgr.Stop(context.Background()) }()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		st, _ := mgr.Status(context.Background())
		if st.State == StateDegraded {
			if st.RestartCount != 5 {
				t.Fatalf("expected RestartCount=5, got %d", st.RestartCount)
			}
			if st.LastError == "" {
				t.Fatalf("expected non-empty LastError in degraded state")
			}
			if !strings.Contains(st.LastError, "[REDACTED]") {
				t.Fatalf("expected secret redacted in LastError, got %q", st.LastError)
			}
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	st, _ := mgr.Status(context.Background())
	t.Fatalf("timed out waiting for degraded state; final=%+v", st)
}

func TestManagedAtomicReloadAndAutoRollback(t *testing.T) {
	exe := buildFakeMihomo(t)
	dataDir := t.TempDir()
	mixedPort := freeTCPPort(t)
	ctrlPort := freeTCPPort(t)

	mgr := NewManagedMihomoAdapter(ManagedOptions{
		ExePath:        exe,
		DataDir:        dataDir,
		MixedPort:      mixedPort,
		ControllerPort: ctrlPort,
		ReadyTimeout:   2 * time.Second,
	})
	writeYAML(t, mgr.ActiveConfigPath(), "mode: rule\nfake-version: v1\n")

	ctx := context.Background()
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = mgr.Stop(context.Background()) }()

	// 1. Valid reload v2 -> active.yaml updated, last_good.yaml holds v1.
	v2Path := filepath.Join(dataDir, "v2.yaml")
	writeYAML(t, v2Path, "mode: rule\nfake-version: v2\n")
	if err := mgr.ReloadConfig(ctx, v2Path); err != nil {
		t.Fatalf("ReloadConfig v2: %v", err)
	}
	st, err := mgr.Status(ctx)
	if err != nil || st.Version != "v2" {
		t.Fatalf("expected version v2 after reload, st=%+v err=%v", st, err)
	}
	lgBytes, _ := os.ReadFile(mgr.LastGoodPath())
	if !strings.Contains(string(lgBytes), "v1") {
		t.Fatalf("expected last_good.yaml to contain v1, got:\n%s", string(lgBytes))
	}

	// 2. Invalid syntax fails preflight (-t) and leaves active.yaml untouched at v2.
	badSyntax := filepath.Join(dataDir, "bad-syntax.yaml")
	writeYAML(t, badSyntax, "mode: rule\nfake-invalid: true\nfake-version: broken\n")
	if err := mgr.ReloadConfig(ctx, badSyntax); err == nil {
		t.Fatalf("expected preflight failure for invalid config")
	}
	st, _ = mgr.Status(ctx)
	if st.Version != "v2" {
		t.Fatalf("expected version to stay v2 after failed preflight, got %q", st.Version)
	}

	// 3. Reload passes -t but PUT /configs?force=true fails -> auto rollback to last_good.yaml (v2).
	failReload := filepath.Join(dataDir, "fail-reload.yaml")
	writeYAML(t, failReload, "mode: rule\nfake-fail-reload: true\nfake-version: v3-bad\n")
	if err := mgr.ReloadConfig(ctx, failReload); err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("expected rollback error on reload failure, got %v", err)
	}
	st, err = mgr.Status(ctx)
	if err != nil || st.Version != "v2" {
		t.Fatalf("expected version v2 after auto-rollback, st=%+v err=%v", st, err)
	}

	// 4. Reload succeeds at PUT but /version hangs beyond ReadyTimeout -> auto rollback to v2.
	hangReload := filepath.Join(dataDir, "hang-reload.yaml")
	writeYAML(t, hangReload, "mode: rule\nfake-hang-version-on-reload: true\nfake-version: v4-hang\n")
	if err := mgr.ReloadConfig(ctx, hangReload); err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("expected rollback error on hung /version probe, got %v", err)
	}
	st, err = mgr.Status(ctx)
	if err != nil || st.Version != "v2" {
		t.Fatalf("expected version v2 after hang rollback, st=%+v err=%v", st, err)
	}

	// 5. Explicit Rollback restores last_good.yaml cleanly.
	if err := mgr.Rollback(ctx); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
}

func TestManagedSwitchMixedPort(t *testing.T) {
	exe := buildFakeMihomo(t)
	dataDir := t.TempDir()
	portA := freeTCPPort(t)
	portB := freeTCPPort(t)
	portBusy := freeTCPPort(t)
	ctrlPort := freeTCPPort(t)

	busyLn, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", portBusy))
	if err != nil {
		t.Fatalf("listen busy port: %v", err)
	}
	defer busyLn.Close()

	mgr := NewManagedMihomoAdapter(ManagedOptions{
		ExePath:        exe,
		DataDir:        dataDir,
		MixedPort:      portA,
		ControllerPort: ctrlPort,
		ReadyTimeout:   3 * time.Second,
	})
	writeYAML(t, mgr.ActiveConfigPath(), "mode: rule\nfake-version: v1\n")

	ctx := context.Background()
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = mgr.Stop(context.Background()) }()

	err = mgr.SwitchMixedPort(ctx, portBusy)
	var portErr ErrPortInUse
	if !errors.As(err, &portErr) || portErr.Port != portBusy {
		t.Fatalf("expected ErrPortInUse{Port:%d}, got %v", portBusy, err)
	}
	if mgr.MixedPort() != portA {
		t.Fatalf("port changed despite conflict: %d", mgr.MixedPort())
	}

	if err := mgr.SwitchMixedPort(ctx, portB); err != nil {
		t.Fatalf("SwitchMixedPort: %v", err)
	}
	if mgr.MixedPort() != portB || mgr.ProxyURL() != fmt.Sprintf("http://127.0.0.1:%d", portB) {
		t.Fatalf("unexpected port/proxyURL: %d %s", mgr.MixedPort(), mgr.ProxyURL())
	}
	activeBytes, _ := os.ReadFile(mgr.ActiveConfigPath())
	if !strings.Contains(string(activeBytes), fmt.Sprintf("mixed-port: %d", portB)) {
		t.Fatalf("active.yaml missing updated mixed-port %d:\n%s", portB, string(activeBytes))
	}
}

func TestJobObjectClosesChildOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows Job Object test only runs on Windows")
	}
	exe := buildFakeMihomo(t)
	dir := t.TempDir()
	ctrlPort := freeTCPPort(t)
	cfg := filepath.Join(dir, "cfg.yaml")
	writeYAML(t, cfg, fmt.Sprintf("external-controller: 127.0.0.1:%d\nsecret: job-test-secret\n", ctrlPort))

	job, err := newJobObject()
	if err != nil {
		t.Fatalf("newJobObject: %v", err)
	}
	cmd := exec.Command(exe, "-d", dir, "-f", cfg)
	configureHiddenProc(cmd)
	if err := cmd.Start(); err != nil {
		_ = job.close()
		t.Fatalf("start child: %v", err)
	}
	if err := job.attach(cmd.Process.Pid); err != nil {
		_ = cmd.Process.Kill()
		_ = job.close()
		t.Fatalf("attach job: %v", err)
	}

	// Wait until child controller is serving.
	client := mihomo.NewClient(fmt.Sprintf("http://127.0.0.1:%d", ctrlPort), "job-test-secret")
	if _, err := waitReadyWithExit(context.Background(), client, nil, "job-test-secret"); err != nil {
		_ = job.close()
		t.Fatalf("child not ready: %v", err)
	}

	// Closing the job handle must kill the attached child process immediately.
	if err := job.close(); err != nil {
		t.Fatalf("job.close: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("child process was not terminated when Job Object closed")
	}
}

func TestManagedAutoFallbackPortPolicy(t *testing.T) {
	exe := buildFakeMihomo(t)
	dataDir := t.TempDir()
	// Pick two adjacent free ports so preferred+1 is guaranteed free when preferred is occupied.
	var preferred int
	var nextPort int
	for attempt := 0; attempt < 20; attempt++ {
		p := freeTCPPort(t)
		if p < 65530 && checkTCPPortAvailable(p+1) == nil {
			preferred = p
			nextPort = p + 1
			break
		}
	}
	if preferred == 0 {
		t.Fatal("failed to find two adjacent free loopback ports")
	}
	ctrlPort := freeTCPPort(t)

	mgr := NewManagedMihomoAdapter(ManagedOptions{
		ExePath:        exe,
		DataDir:        dataDir,
		PreferredPort:  preferred,
		ControllerPort: ctrlPort,
		ReadyTimeout:   5 * time.Second,
	})
	strategy, pref, shifted := mgr.PortPolicy()
	if strategy != PortStrategyAutoFallback || pref != preferred || shifted {
		t.Fatalf("unexpected default policy: strategy=%q pref=%d shifted=%v", strategy, pref, shifted)
	}
	writeYAML(t, mgr.ActiveConfigPath(), fmt.Sprintf("mode: rule\nmixed-port: %d\nfake-version: v-fb\n", preferred))

	// Occupy preferred port -> auto_fallback must shift to preferred+1 without failing.
	blocker, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", preferred))
	if err != nil {
		t.Fatalf("occupy preferred port %d: %v", preferred, err)
	}
	defer blocker.Close()

	ctx := context.Background()
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start with auto_fallback failed: %v", err)
	}
	defer func() { _ = mgr.Stop(context.Background()) }()

	if got := mgr.MixedPort(); got < nextPort || got > preferred+MaxPortFallbackAttempts {
		t.Fatalf("expected shifted port in [%d, %d], got %d", nextPort, preferred+MaxPortFallbackAttempts, got)
	}
	shiftedPort := mgr.MixedPort()
	st, err := mgr.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !st.Connected || st.PreferredPort != preferred || st.PortStrategy != PortStrategyAutoFallback || !st.PortAutoShifted || st.MixedPort != shiftedPort {
		t.Fatalf("unexpected shifted status: %+v", st)
	}
	activeBytes, _ := os.ReadFile(mgr.ActiveConfigPath())
	if !strings.Contains(string(activeBytes), fmt.Sprintf("mixed-port: %d", shiftedPort)) {
		t.Fatalf("expected active.yaml rewritten with mixed-port %d, got:\n%s", shiftedPort, string(activeBytes))
	}

	// Stop, release preferred port, and restart -> should reclaim preferred port and clear autoShifted.
	if err := mgr.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	_ = blocker.Close()

	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("second Start failed: %v", err)
	}
	st, err = mgr.Status(ctx)
	if err != nil {
		t.Fatalf("second Status: %v", err)
	}
	if st.MixedPort != preferred || st.PortAutoShifted {
		t.Fatalf("expected preferred port reclaimed without shift, got %+v", st)
	}

	// Dynamic SetPortPolicy while running changes strategy & updates autoShifted accurately.
	newPref := freeTCPPort(t)
	mgr.SetPortPolicy(PortStrategyStrict, newPref)
	strategy, pref, shifted = mgr.PortPolicy()
	if strategy != PortStrategyStrict || pref != newPref || shifted != (preferred != newPref) {
		t.Fatalf("unexpected policy after running SetPortPolicy: strategy=%q pref=%d shifted=%v", strategy, pref, shifted)
	}

	// Stopping and applying SetPortPolicy updates mixedPort immediately.
	if err := mgr.Stop(ctx); err != nil {
		t.Fatalf("Stop 2: %v", err)
	}
	mgr.SetPortPolicy(PortStrategyStrict, newPref)
	if mgr.MixedPort() != newPref {
		t.Fatalf("expected stopped SetPortPolicy to sync mixedPort to %d, got %d", newPref, mgr.MixedPort())
	}
}

func TestSelectMixedPortBounds(t *testing.T) {
	busyErr := errors.New("in use")

	// Fallback stops after MaxPortFallbackAttempts.
	probed := 0
	_, _, err := selectMixedPort(7897, 7897, PortStrategyAutoFallback, func(int) error {
		probed++
		return busyErr
	})
	var portErr ErrPortInUse
	if !errors.As(err, &portErr) || portErr.Port != 7897 {
		t.Fatalf("expected ErrPortInUse{7897}, got %v", err)
	}
	if probed != MaxPortFallbackAttempts+1 {
		t.Fatalf("expected %d probes (base + %d fallback), got %d", MaxPortFallbackAttempts+1, MaxPortFallbackAttempts, probed)
	}

	// Succeeds at the 32nd fallback offset.
	port, shifted, err := selectMixedPort(7897, 7897, PortStrategyAutoFallback, func(p int) error {
		if p == 7897+MaxPortFallbackAttempts {
			return nil
		}
		return busyErr
	})
	if err != nil || !shifted || port != 7897+MaxPortFallbackAttempts {
		t.Fatalf("got port=%d shifted=%v err=%v", port, shifted, err)
	}

	// Strict fails immediately without probing fallback ports.
	probed = 0
	_, _, err = selectMixedPort(7897, 7897, PortStrategyStrict, func(int) error {
		probed++
		return busyErr
	})
	if !errors.As(err, &portErr) || probed != 1 {
		t.Fatalf("strict expected 1 probe + ErrPortInUse, got probed=%d err=%v", probed, err)
	}
}
