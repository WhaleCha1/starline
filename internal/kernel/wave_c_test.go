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
)

func TestAtomicWriteFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "sub", "active.yaml")
	want := []byte("mixed-port: 7897\nmode: rule\n")
	if err := atomicWriteFile(dst, want, 0o600); err != nil {
		t.Fatalf("atomicWriteFile: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("content mismatch: got %q want %q", got, want)
	}
	entries, err := os.ReadDir(filepath.Dir(dst))
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "active.yaml" {
		t.Fatalf("expected no leftover temp files, got %v", entries)
	}
}

func TestBuildChildEnvOptionalGOMEMLIMITAndGOGC(t *testing.T) {
	base := []string{"PATH=/usr/bin", "HOME=/home/user"}

	// Empty defaults leave cmd.Env nil (never inject a hardcoded default).
	if env := buildChildEnv(base, "", ""); env != nil {
		t.Fatalf("expected nil env when GOMEMLIMIT/GOGC unset, got %v", env)
	}

	// Non-empty explicit values are appended when missing from base env.
	env := buildChildEnv(base, "512MiB", "100")
	if env == nil {
		t.Fatal("expected non-nil env when GOMEMLIMIT/GOGC set")
	}
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "GOMEMLIMIT=512MiB") || !strings.Contains(joined, "GOGC=100") {
		t.Fatalf("expected GOMEMLIMIT and GOGC appended, got:\n%s", joined)
	}

	// Existing environment variables must NOT be overridden.
	preset := []string{"PATH=/usr/bin", "GOMEMLIMIT=1GiB", "GOGC=200"}
	if env := buildChildEnv(preset, "256MiB", "50"); env != nil {
		t.Fatalf("expected nil env when both keys already set, got %v", env)
	}
	if hasEnvKey([]string{"gomemlimit=1GiB"}, "GOMEMLIMIT", true) != true {
		t.Fatal("expected case-insensitive env match on Windows")
	}
	if hasEnvKey([]string{"gomemlimit=1GiB"}, "GOMEMLIMIT", false) != false {
		t.Fatal("expected case-sensitive env mismatch on non-Windows")
	}
}

func buildSlowPreflightFakeMihomo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	code := `package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"
)

type cfgDoc struct {
	ExternalController string ` + "`yaml:\"external-controller\"`" + `
	Secret             string ` + "`yaml:\"secret\"`" + `
}

func main() {
	testOnly := flag.Bool("t", false, "test config")
	workDir := flag.String("d", "", "work dir")
	cfgPath := flag.String("f", "", "config file")
	flag.Parse()

	marker := filepath.Join(*workDir, "hang-preflight")
	if *testOnly {
		if _, err := os.Stat(marker); err == nil {
			_ = os.WriteFile(filepath.Join(*workDir, "preflight-started"), []byte("1"), 0o600)
			time.Sleep(15 * time.Second)
		}
		fmt.Fprintln(os.Stdout, "configuration file test is successful")
		os.Exit(0)
	}

	b, err := os.ReadFile(*cfgPath)
	if err != nil {
		os.Exit(1)
	}
	var cfg cfgDoc
	if err := yaml.Unmarshal(b, &cfg); err != nil {
		os.Exit(1)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/version", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"meta": true, "version": "slow-preflight-test"})
	})
	ln, err := net.Listen("tcp", cfg.ExternalController)
	if err != nil {
		os.Exit(1)
	}
	go func() {
		// Crash once quickly after marker exists so watchLoop triggers relaunch preflight.
		time.Sleep(120 * time.Millisecond)
		_ = os.WriteFile(marker, []byte("1"), 0o600)
		os.Exit(2)
	}()
	_ = (&http.Server{Handler: mux}).Serve(ln)
}
`
	if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
		t.Fatalf("write slow fake source: %v", err)
	}
	bin := filepath.Join(dir, "slow-mihomo")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build slow fake mihomo: %v: %s", err, string(out))
	}
	return bin
}

func TestManagedWatchLoopFastCancelOnStop(t *testing.T) {
	exe := buildSlowPreflightFakeMihomo(t)
	dataDir := t.TempDir()
	mixedPort := freeTCPPort(t)
	ctrlPort := freeTCPPort(t)

	var mu sync.Mutex
	var statesAfterStop []string
	stopped := false

	mgr := NewManagedMihomoAdapter(ManagedOptions{
		ExePath:        exe,
		DataDir:        dataDir,
		MixedPort:      mixedPort,
		ControllerPort: ctrlPort,
		Backoff:        []time.Duration{20 * time.Millisecond},
		ReadyTimeout:   3 * time.Second,
		OnStateChange: func(state string) {
			mu.Lock()
			if stopped && state == StateRunning {
				statesAfterStop = append(statesAfterStop, state)
			}
			mu.Unlock()
		},
	})
	writeYAML(t, mgr.ActiveConfigPath(), "mode: rule\n")

	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Wait until watchLoop enters the hanging preflight (-t).
	startedMarker := filepath.Join(mgr.opts.WorkDir, "preflight-started")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(startedMarker); err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if _, err := os.Stat(startedMarker); err != nil {
		_ = mgr.Stop(context.Background())
		t.Fatalf("watchLoop did not reach hanging preflight within timeout")
	}

	stopBegin := time.Now()
	mu.Lock()
	stopped = true
	mu.Unlock()
	stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := mgr.Stop(stopCtx); err != nil {
		t.Fatalf("Stop failed or blocked on hanging preflight: %v", err)
	}
	elapsed := time.Since(stopBegin)
	if elapsed > 2*time.Second {
		t.Fatalf("expected Stop() to cancel in-flight preflight quickly, took %v", elapsed)
	}
	mu.Lock()
	badStates := append([]string(nil), statesAfterStop...)
	mu.Unlock()
	if len(badStates) > 0 {
		t.Fatalf("unexpected stale StateRunning transitions after Stop: %v", badStates)
	}
}

func TestServiceAdapterStatusHonestFailureState(t *testing.T) {
	const sec = "svc-status-secret-123456"
	ctrl := newFakeController(t, sec, "v1.19.35")

	var mu sync.Mutex
	var transitions []string
	fake := &fakeServiceClient{
		startResp: ServiceStatus{
			Running:       true,
			State:         StateRunning,
			PID:           1111,
			ControllerURL: ctrl.URL,
			Secret:        sec,
			MixedPort:     7897,
		},
	}

	adapter := NewServiceMihomoAdapter(fake, ServiceAdapterOptions{
		MixedPort: 7897,
		OnStateChange: func(state string) {
			mu.Lock()
			transitions = append(transitions, state)
			mu.Unlock()
		},
	})

	// Stopped + IPC error stays stopped and reports Connected=false.
	fake.statusErr = errors.New("pipe unavailable")
	st, err := adapter.Status(context.Background())
	if err == nil {
		t.Fatal("expected error from Status when IPC fails")
	}
	if st.Connected || st.State != StateStopped || st.Error == "" {
		t.Fatalf("expected honest stopped disconnected status, got %+v", st)
	}

	// Start into running, then fail IPC Status -> must transition to StateDegraded & Connected=false.
	fake.statusErr = nil
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	fake.statusErr = errors.New("broken pipe secret=" + sec)
	st, err = adapter.Status(context.Background())
	if err == nil {
		t.Fatal("expected error on broken pipe")
	}
	if st.Connected {
		t.Fatal("expected Connected=false on IPC error")
	}
	if st.State != StateDegraded {
		t.Fatalf("expected State=%q on IPC error while previously running, got %q", StateDegraded, st.State)
	}
	if strings.Contains(st.LastError+st.Error+err.Error(), sec) {
		t.Fatalf("ephemeral secret leaked on status error: %q / %v", st.Error, err)
	}
	mu.Lock()
	gotTransitions := append([]string(nil), transitions...)
	mu.Unlock()
	if len(gotTransitions) < 2 || gotTransitions[len(gotTransitions)-1] != StateDegraded {
		t.Fatalf("expected transition to degraded, got %v", gotTransitions)
	}
}

func TestServiceAdapterSwitchMixedPortPersistsViaStart(t *testing.T) {
	const sec1 = "svc-port-secret-1"
	const sec2 = "svc-port-secret-2"
	ctrl1 := newFakeController(t, sec1, "v1.19.35")
	ctrl2 := newFakeController(t, sec2, "v1.19.35")

	portA := freeTCPPort(t)
	portB := freeTCPPort(t)
	portBusy := freeTCPPort(t)
	busyLn, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", portBusy))
	if err != nil {
		t.Fatalf("listen busy port: %v", err)
	}
	defer busyLn.Close()

	dir := t.TempDir()
	activePath := filepath.Join(dir, "active.yaml")
	initialYAML := fmt.Sprintf("mixed-port: %d\nmode: rule\ntun:\n  enable: true\n", portA)
	writeYAML(t, activePath, initialYAML)

	fake := &fakeServiceClient{
		startResp: ServiceStatus{
			Running:       true,
			State:         StateRunning,
			PID:           2000,
			ControllerURL: ctrl1.URL,
			Secret:        sec1,
			MixedPort:     portA,
			TUNEnabled:    true,
		},
	}

	adapter := NewServiceMihomoAdapter(fake, ServiceAdapterOptions{
		MixedPort:        portA,
		ActiveConfigPath: activePath,
	})
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Busy port must return ErrPortInUse without touching service or YAML.
	err = adapter.SwitchMixedPort(context.Background(), portBusy)
	var portErr ErrPortInUse
	if !errors.As(err, &portErr) || portErr.Port != portBusy {
		t.Fatalf("expected ErrPortInUse{%d}, got %v", portBusy, err)
	}
	if adapter.MixedPort() != portA {
		t.Fatalf("mixedPort mutated on ErrPortInUse: %d", adapter.MixedPort())
	}

	// Service error must return error without mutating mixedPort or active.yaml.
	fake.startErr = errors.New("service rejected port switch")
	if err := adapter.SwitchMixedPort(context.Background(), portB); err == nil || !strings.Contains(err.Error(), "service rejected") {
		t.Fatalf("expected service error, got %v", err)
	}
	if adapter.MixedPort() != portA {
		t.Fatalf("mixedPort mutated on service error: %d", adapter.MixedPort())
	}
	diskAfterErr, _ := os.ReadFile(activePath)
	if !strings.Contains(string(diskAfterErr), fmt.Sprintf("mixed-port: %d", portA)) {
		t.Fatalf("active.yaml mutated on service error:\n%s", string(diskAfterErr))
	}

	// Mismatched port returned by service must return explicit error (never silently diverge).
	fake.startErr = nil
	fake.startResp = ServiceStatus{
		Running:       true,
		State:         StateRunning,
		PID:           2001,
		ControllerURL: ctrl2.URL,
		Secret:        sec2,
		MixedPort:     portA, // mismatch!
		TUNEnabled:    true,
	}
	if err := adapter.SwitchMixedPort(context.Background(), portB); err == nil || !strings.Contains(err.Error(), "reported mixed-port") {
		t.Fatalf("expected mismatch error, got %v", err)
	}

	// Successful switch updates service via Start, preserves tun.enable: true, and persists active.yaml.
	fake.startResp.MixedPort = portB
	if err := adapter.SwitchMixedPort(context.Background(), portB); err != nil {
		t.Fatalf("SwitchMixedPort: %v", err)
	}
	if adapter.MixedPort() != portB || fake.startMixedPort != portB {
		t.Fatalf("port mismatch: adapter=%d svcStart=%d want=%d", adapter.MixedPort(), fake.startMixedPort, portB)
	}
	if !strings.Contains(string(fake.startYAML), fmt.Sprintf("mixed-port: %d", portB)) {
		t.Fatalf("service Start YAML missing updated mixed-port %d:\n%s", portB, string(fake.startYAML))
	}
	if !strings.Contains(string(fake.startYAML), "enable: true") {
		t.Fatalf("expected tun.enable: true preserved for service adapter:\n%s", string(fake.startYAML))
	}
	diskAfterOK, _ := os.ReadFile(activePath)
	if !strings.Contains(string(diskAfterOK), fmt.Sprintf("mixed-port: %d", portB)) {
		t.Fatalf("active.yaml missing persisted mixed-port %d:\n%s", portB, string(diskAfterOK))
	}

	// Offline switch updates active.yaml and mixedPort without invoking svc.Start.
	if err := adapter.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	fake.startMixedPort = 0
	if err := adapter.SwitchMixedPort(context.Background(), portA); err != nil {
		t.Fatalf("offline SwitchMixedPort: %v", err)
	}
	if fake.startMixedPort != 0 || adapter.MixedPort() != portA {
		t.Fatalf("expected offline update without Start, got startMixedPort=%d mixedPort=%d", fake.startMixedPort, adapter.MixedPort())
	}
	diskOffline, _ := os.ReadFile(activePath)
	if !strings.Contains(string(diskOffline), fmt.Sprintf("mixed-port: %d", portA)) {
		t.Fatalf("active.yaml missing offline mixed-port %d:\n%s", portA, string(diskOffline))
	}
}

func TestPrepareActiveConfigYAMLInjectsStoreSelected(t *testing.T) {
	// 1. Missing profile block -> injects profile.store-selected: true.
	out, err := prepareActiveConfigYAML([]byte("mode: rule\n"), 9097, 7897, "sec")
	if err != nil {
		t.Fatalf("prepareActiveConfigYAML missing: %v", err)
	}
	if !strings.Contains(string(out), "profile:") || !strings.Contains(string(out), "store-selected: true") {
		t.Fatalf("expected profile.store-selected: true injected, got:\n%s", string(out))
	}

	// 2. Explicit profile.store-selected: false -> preserved.
	outFalse, err := prepareActiveConfigYAML([]byte("mode: rule\nprofile:\n  store-selected: false\n  store-fake-ip: true\n"), 9097, 7897, "sec")
	if err != nil {
		t.Fatalf("prepareActiveConfigYAML explicit false: %v", err)
	}
	if !strings.Contains(string(outFalse), "store-selected: false") || !strings.Contains(string(outFalse), "store-fake-ip: true") {
		t.Fatalf("expected explicit false and sibling field preserved, got:\n%s", string(outFalse))
	}

	// 3. profile mapping missing store-selected -> injects true without clobbering siblings.
	outSibling, err := prepareActiveConfigYAML([]byte("mode: rule\nprofile:\n  store-fake-ip: true\n"), 9097, 7897, "sec")
	if err != nil {
		t.Fatalf("prepareActiveConfigYAML sibling: %v", err)
	}
	if !strings.Contains(string(outSibling), "store-selected: true") || !strings.Contains(string(outSibling), "store-fake-ip: true") {
		t.Fatalf("expected store-selected: true alongside sibling, got:\n%s", string(outSibling))
	}

	// 4. Null profile -> replaced with mapping containing store-selected: true.
	outNull, err := prepareActiveConfigYAML([]byte("mode: rule\nprofile: null\n"), 9097, 7897, "sec")
	if err != nil {
		t.Fatalf("prepareActiveConfigYAML null: %v", err)
	}
	if !strings.Contains(string(outNull), "store-selected: true") {
		t.Fatalf("expected store-selected: true for null profile, got:\n%s", string(outNull))
	}
}

type noopListener struct{}

func (noopListener) Accept() (net.Conn, error) { return nil, errors.New("not implemented") }
func (noopListener) Close() error              { return nil }
func (noopListener) Addr() net.Addr            { return nil }

func TestCheckDualStackTCPPortAvailable(t *testing.T) {
	// Free on both IPv4 and IPv6.
	if err := checkDualStackTCPPortAvailable(7897, func(network, addr string) (net.Listener, error) {
		return noopListener{}, nil
	}); err != nil {
		t.Fatalf("expected free port, got %v", err)
	}

	// Busy on IPv4.
	if err := checkDualStackTCPPortAvailable(7897, func(network, addr string) (net.Listener, error) {
		if network == "tcp4" {
			return nil, errors.New("address already in use")
		}
		return noopListener{}, nil
	}); err == nil {
		t.Fatal("expected error when IPv4 is busy")
	}

	// Busy on IPv6 (Windows message).
	if err := checkDualStackTCPPortAvailable(7897, func(network, addr string) (net.Listener, error) {
		if network == "tcp6" {
			return nil, errors.New("Only one usage of each socket address is normally permitted")
		}
		return noopListener{}, nil
	}); err == nil {
		t.Fatal("expected error when IPv6 is busy")
	}

	// IPv6 disabled on host -> tolerated when IPv4 is free.
	if err := checkDualStackTCPPortAvailable(7897, func(network, addr string) (net.Listener, error) {
		if network == "tcp6" {
			return nil, errors.New("address family not supported by protocol")
		}
		return noopListener{}, nil
	}); err != nil {
		t.Fatalf("expected disabled IPv6 to be tolerated, got %v", err)
	}
}

func TestManagedBackoffJitterAndStartingStateGuards(t *testing.T) {
	for i := 0; i < 100; i++ {
		d := jitterBackoffTwentyPercent(1000 * time.Millisecond)
		if d < 800*time.Millisecond || d > 1200*time.Millisecond {
			t.Fatalf("jitter out of ±20%% bounds: %v", d)
		}
	}

	cfgPath := filepath.Join(t.TempDir(), "cand.yaml")
	writeYAML(t, cfgPath, "mode: rule\n")
	mgr := NewManagedMihomoAdapter(ManagedOptions{
		DataDir:   t.TempDir(),
		MixedPort: 7897,
	})
	mgr.mu.Lock()
	mgr.state = StateStarting
	mgr.mu.Unlock()

	if err := mgr.ReloadConfig(context.Background(), cfgPath); !errors.Is(err, ErrKernelStarting) {
		t.Fatalf("ReloadConfig in StateStarting: got %v, want ErrKernelStarting", err)
	}
	if err := mgr.SwitchMixedPort(context.Background(), 7898); !errors.Is(err, ErrKernelStarting) {
		t.Fatalf("SwitchMixedPort in StateStarting: got %v, want ErrKernelStarting", err)
	}
}

func TestManagedPreflightTimeoutAndPermanentWatchLoopDegrade(t *testing.T) {
	// 1. Preflight timeout fires independently and wraps *preflightError.
	hangExe := buildSlowPreflightFakeMihomo(t)
	hangDir := t.TempDir()
	mgr := NewManagedMihomoAdapter(ManagedOptions{
		ExePath:        hangExe,
		DataDir:        hangDir,
		MixedPort:      freeTCPPort(t),
		ControllerPort: freeTCPPort(t),
	})
	mgr.preflightTimeout = 200 * time.Millisecond
	if err := os.MkdirAll(mgr.opts.WorkDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeYAML(t, filepath.Join(mgr.opts.WorkDir, "hang-preflight"), "1")
	writeYAML(t, mgr.ActiveConfigPath(), "mode: rule\n")

	start := time.Now()
	err := mgr.preflight(context.Background(), hangExe, mgr.ActiveConfigPath(), "")
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("preflight did not respect timeout: took %v", elapsed)
	}
	if !isPermanentLaunchError(err) || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected permanent preflight timeout error, got %v", err)
	}

	// 2. Syntax/preflight failure during watchLoop relaunch goes straight to StateDegraded
	// without spinning all MaxRestarts=5 attempts.
	exe := buildFakeMihomo(t)
	dataDir := t.TempDir()
	mgr2 := NewManagedMihomoAdapter(ManagedOptions{
		ExePath:        exe,
		DataDir:        dataDir,
		MixedPort:      freeTCPPort(t),
		ControllerPort: freeTCPPort(t),
		MaxRestarts:    5,
		Backoff:        []time.Duration{20 * time.Millisecond, 20 * time.Millisecond},
		ReadyTimeout:   3 * time.Second,
		StableDuration: 10 * time.Second,
	})
	writeYAML(t, mgr2.ActiveConfigPath(), "mode: rule\nfake-version: v1\nfake-crash-after-ms: 150\n")
	if err := mgr2.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = mgr2.Stop(context.Background()) }()

	// Corrupt active.yaml while the child is running so the relaunch preflight fails.
	writeYAML(t, mgr2.ActiveConfigPath(), "mode: rule\nfake-invalid: true\n")

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, _ := mgr2.Status(context.Background())
		if st.State == StateDegraded {
			if st.RestartCount >= 5 {
				t.Fatalf("expected permanent preflight error to stop early (RestartCount < 5), got %d", st.RestartCount)
			}
			if !strings.Contains(st.LastError, "preflight") {
				t.Fatalf("expected preflight error in LastError, got %q", st.LastError)
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	st, _ := mgr2.Status(context.Background())
	t.Fatalf("timed out waiting for immediate degraded state; final=%+v", st)
}
