package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"starline/internal/mihomo"
	"starline/internal/svcpipc"
	"starline/internal/svcproto"
)

func mustNewStartReq(t *testing.T, id string, p svcproto.StartParams) svcproto.Request {
	t.Helper()
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("marshal start params: %v", err)
	}
	return svcproto.Request{ID: id, Method: svcproto.MethodStart, Params: raw}
}

func mustNewReloadReq(t *testing.T, id string, p svcproto.ReloadParams) svcproto.Request {
	t.Helper()
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("marshal reload params: %v", err)
	}
	return svcproto.Request{ID: id, Method: svcproto.MethodReload, Params: raw}
}

func mustNewSetTUNReq(t *testing.T, id string, enabled bool) svcproto.Request {
	t.Helper()
	raw, err := json.Marshal(svcproto.SetTUNParams{Enabled: enabled})
	if err != nil {
		t.Fatalf("marshal set_tun params: %v", err)
	}
	return svcproto.Request{ID: id, Method: svcproto.MethodSetTUN, Params: raw}
}

func mustDecodeStatus(t *testing.T, resp svcproto.Response) svcproto.StatusResult {
	t.Helper()
	if !resp.OK {
		t.Fatalf("expected OK response, got err=%+v", resp.Error)
	}
	var st svcproto.StatusResult
	if err := json.Unmarshal(resp.Result, &st); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	return st
}

func TestStartRequiresExplicitTUNAndPreservesOnReload(t *testing.T) {
	runDir := t.TempDir()
	runner := &fakeRunner{}
	h := NewHandler(HandlerConfig{
		RunDir:         runDir,
		KernelExe:      filepath.Join(runDir, "mihomo.exe"),
		ControllerPort: 19197,
		AllowTUN:       true,
		Runner:         runner,
		RestrictDir:    func(dir string) error { return os.MkdirAll(dir, 0o700) },
	})

	startYAML := []byte(`
mixed-port: 7897
tun:
  enable: true
  stack: mixed
proxies: []
`)
	cold := mustDecodeStatus(t, h.Handle(t.Context(), mustNewStartReq(t, "cold", svcproto.StartParams{YAML: startYAML}), svcpipc.PeerInfo{}))
	if cold.TUNEnabled {
		t.Fatal("profile enabled TUN without explicit intent")
	}
	on := true
	st1 := mustDecodeStatus(t, h.Handle(context.Background(), mustNewStartReq(t, "s1", svcproto.StartParams{
		YAML:      startYAML,
		MixedPort: 17897,
		EnableTUN: &on,
	}), svcpipc.PeerInfo{}))
	if !st1.TUNEnabled {
		t.Fatalf("expected explicitly requested TUN, got %+v", st1)
	}

	// Subsequent reload without tun block must preserve h.tunEnabled (true).
	reloadYAML := []byte("mixed-port: 7897\nmode: rule\nproxies: []\n")
	st2 := mustDecodeStatus(t, h.Handle(context.Background(), mustNewReloadReq(t, "r1", svcproto.ReloadParams{
		YAML: reloadYAML,
	}), svcpipc.PeerInfo{}))
	if !st2.TUNEnabled {
		t.Fatalf("expected TUNEnabled=true preserved across reload, got %+v", st2)
	}
	lastPreflight := runner.preflightYAML[len(runner.preflightYAML)-1]
	if !extractYAMLTunEnabled([]byte(lastPreflight)) {
		t.Fatalf("expected tun.enable: true in reloaded preflight YAML:\n%s", lastPreflight)
	}

	// When AllowTUN is false, tun.enable is clamped to false and h.tunEnabled must be false.
	runnerNoTUN := &fakeRunner{}
	hNoTUN := NewHandler(HandlerConfig{
		RunDir:         t.TempDir(),
		KernelExe:      filepath.Join(runDir, "mihomo.exe"),
		ControllerPort: 19198,
		AllowTUN:       false,
		Runner:         runnerNoTUN,
		RestrictDir:    func(dir string) error { return os.MkdirAll(dir, 0o700) },
	})
	stClamped := mustDecodeStatus(t, hNoTUN.Handle(context.Background(), mustNewStartReq(t, "s2", svcproto.StartParams{
		YAML: startYAML,
	}), svcpipc.PeerInfo{}))
	if stClamped.TUNEnabled {
		t.Fatalf("expected TUNEnabled=false when AllowTUN=false, got %+v", stClamped)
	}
}

// This profile needs no DNS or route changes at enable time. Other profiles
// require a sanitized reload before we can claim TUN is active.
const readyTUNProfile = `mixed-port: 7897
tun:
  enable: false
  stack: mixed
  auto-route: true
  auto-detect-interface: true
  dns-hijack: ["any:53", "tcp://any:53"]
dns:
  enable: true
  nameserver: [223.5.5.5]
proxies: []
`

func TestSetTUNFastPathHotPatchesAndPersistsActiveYAML(t *testing.T) {
	runDir := t.TempDir()
	runner := &fakeRunner{}
	h := NewHandler(HandlerConfig{
		RunDir:         runDir,
		KernelExe:      filepath.Join(runDir, "mihomo.exe"),
		ControllerPort: 19297,
		AllowTUN:       true,
		Runner:         runner,
		RestrictDir:    func(dir string) error { return os.MkdirAll(dir, 0o700) },
	})

	startYAML := []byte(readyTUNProfile)
	stStart := mustDecodeStatus(t, h.Handle(context.Background(), mustNewStartReq(t, "s1", svcproto.StartParams{
		YAML:      startYAML,
		MixedPort: 17897,
	}), svcpipc.PeerInfo{}))
	if stStart.TUNEnabled {
		t.Fatal("expected initial TUNEnabled=false")
	}

	var mu sync.Mutex
	tunState := false
	patchCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+stStart.Secret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPatch && r.URL.Path == "/configs" {
			var body struct {
				TUN struct {
					Enable bool `json:"enable"`
				} `json:"tun"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			patchCalls++
			tunState = body.TUN.Enable
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/configs" {
			mu.Lock()
			cur := tunState
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tun": map[string]bool{"enable": cur},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)

	h.mu.Lock()
	h.ctrlClient = mihomo.NewClient(srv.URL, stStart.Secret)
	h.mu.Unlock()

	preflightsBefore := len(runner.preflightYAML)

	stTUN := mustDecodeStatus(t, h.Handle(context.Background(), mustNewSetTUNReq(t, "t1", true), svcpipc.PeerInfo{}))
	if !stTUN.TUNEnabled {
		t.Fatalf("expected TUNEnabled=true after hot-patch, got %+v", stTUN)
	}
	mu.Lock()
	gotPatches := patchCalls
	mu.Unlock()
	if gotPatches != 1 {
		t.Fatalf("expected 1 PatchTUN call, got %d", gotPatches)
	}
	if len(runner.preflightYAML) != preflightsBefore {
		t.Fatalf("expected zero preflight (-t) spawns on hot-patch fast path, got %d extra", len(runner.preflightYAML)-preflightsBefore)
	}
	if len(runner.lastProc.reloaded) != 0 {
		t.Fatalf("expected zero Reload calls on hot-patch fast path, got %v", runner.lastProc.reloaded)
	}

	// Verify active.yaml and last_good.yaml persisted tun.enable: true.
	for _, p := range []string{h.activeCfgPath, h.lastGoodPath} {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		if !extractYAMLTunEnabled(data) {
			t.Fatalf("expected %s to persist tun.enable: true:\n%s", p, string(data))
		}
	}
}

func TestSetTUNFastPathFallsBackWhenPatchFailsOrMismatches(t *testing.T) {
	cases := []struct {
		name    string
		handler func(w http.ResponseWriter, r *http.Request)
	}{
		{
			name: "patch_error",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			},
		},
		{
			name: "readback_mismatch",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPatch {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"tun": map[string]bool{"enable": false},
				})
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runDir := t.TempDir()
			runner := &fakeRunner{}
			h := NewHandler(HandlerConfig{
				RunDir:         runDir,
				KernelExe:      filepath.Join(runDir, "mihomo.exe"),
				ControllerPort: 19397,
				AllowTUN:       true,
				Runner:         runner,
				RestrictDir:    func(dir string) error { return os.MkdirAll(dir, 0o700) },
			})

			startYAML := []byte(readyTUNProfile)
			stStart := mustDecodeStatus(t, h.Handle(context.Background(), mustNewStartReq(t, "s1", svcproto.StartParams{
				YAML: startYAML,
			}), svcpipc.PeerInfo{}))

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				runner.lastProc.mu.Lock()
				reloaded := len(runner.lastProc.reloaded) > 0
				runner.lastProc.mu.Unlock()
				if reloaded && r.Method == http.MethodGet {
					_, _ = w.Write([]byte(`{"tun":{"enable":true}}`))
					return
				}
				tc.handler(w, r)
			}))
			t.Cleanup(srv.Close)

			h.mu.Lock()
			h.ctrlClient = mihomo.NewClient(srv.URL, stStart.Secret)
			h.mu.Unlock()

			preflightsBefore := len(runner.preflightYAML)
			stTUN := mustDecodeStatus(t, h.Handle(context.Background(), mustNewSetTUNReq(t, "t1", true), svcpipc.PeerInfo{}))
			if !stTUN.TUNEnabled {
				t.Fatalf("expected TUNEnabled=true after fallback reload, got %+v", stTUN)
			}
			if len(runner.preflightYAML) != preflightsBefore+1 {
				t.Fatalf("expected fallback preflight spawn, before=%d after=%d", preflightsBefore, len(runner.preflightYAML))
			}
			if len(runner.lastProc.reloaded) != 1 {
				t.Fatalf("expected 1 fallback Reload call, got %v", runner.lastProc.reloaded)
			}
			if !extractYAMLTunEnabled([]byte(runner.preflightYAML[len(runner.preflightYAML)-1])) {
				t.Fatal("expected tun.enable: true in fallback preflight YAML")
			}
		})
	}
}

func TestExtractAndPatchYAMLTunEnabled(t *testing.T) {
	if extractYAMLTunEnabled([]byte("dns:\n  enable: true\n")) {
		t.Fatal("dns.enable must not be treated as tun.enable")
	}
	if !extractYAMLTunEnabled([]byte("TUN:\n  Enable: true\n")) {
		t.Fatal("expected case-insensitive tun.enable detection")
	}
	if extractYAMLTunEnabled([]byte("tun:\n  enable: false\n")) {
		t.Fatal("expected false for tun.enable: false")
	}

	patched, err := patchYAMLTunEnabled([]byte("mixed-port: 7897\n"), true)
	if err != nil {
		t.Fatalf("patch insert: %v", err)
	}
	if !extractYAMLTunEnabled(patched) {
		t.Fatalf("expected tun.enable: true after insert:\n%s", string(patched))
	}
	patched2, err := patchYAMLTunEnabled(patched, false)
	if err != nil {
		t.Fatalf("patch update: %v", err)
	}
	if extractYAMLTunEnabled(patched2) {
		t.Fatalf("expected tun.enable: false after update:\n%s", string(patched2))
	}
	if !strings.Contains(string(patched2), "mixed-port: 7897") {
		t.Fatalf("expected unrelated fields preserved:\n%s", string(patched2))
	}
}

func TestServiceVersionVariable(t *testing.T) {
	if ServiceVersion != "0.2.2" {
		t.Fatalf("expected default ServiceVersion 0.2.2, got %q", ServiceVersion)
	}
	// Confirm ServiceVersion is an injectable var, not a const.
	orig := ServiceVersion
	ServiceVersion = "9.9.9-test"
	defer func() { ServiceVersion = orig }()
	if ServiceVersion != "9.9.9-test" {
		t.Fatal("ServiceVersion must be assignable")
	}
}

type blockingUpgrader struct {
	entered chan struct{}
	release chan struct{}
}

func (u *blockingUpgrader) Upgrade(_ context.Context, version string) (svcproto.UpgradeKernelResult, error) {
	close(u.entered)
	<-u.release
	return svcproto.UpgradeKernelResult{Version: version, Applied: true}, nil
}

func TestHandleUpgradeKernelHoldsOpMu(t *testing.T) {
	up := &blockingUpgrader{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	h := NewHandler(HandlerConfig{
		RunDir:      t.TempDir(),
		Upgrader:    up,
		RestrictDir: func(dir string) error { return os.MkdirAll(dir, 0o700) },
	})

	params, err := json.Marshal(svcproto.UpgradeKernelParams{Version: "v1.19.40"})
	if err != nil {
		t.Fatalf("marshal upgrade params: %v", err)
	}
	upgradeDone := make(chan svcproto.Response, 1)
	go func() {
		upgradeDone <- h.Handle(context.Background(), svcproto.Request{
			ID:     "up-1",
			Method: svcproto.MethodUpgradeKernel,
			Params: params,
		}, svcpipc.PeerInfo{})
	}()

	select {
	case <-up.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("upgrade did not start")
	}

	stopDone := make(chan svcproto.Response, 1)
	go func() {
		stopDone <- h.Handle(context.Background(), svcproto.Request{
			ID:     "stop-1",
			Method: svcproto.MethodStop,
		}, svcpipc.PeerInfo{})
	}()

	// Stop must stay blocked on opMu while Upgrade is executing.
	select {
	case resp := <-stopDone:
		t.Fatalf("handleStop bypassed opMu while upgrade was active: %+v", resp)
	case <-time.After(120 * time.Millisecond):
	}

	close(up.release)
	if resp := <-upgradeDone; !resp.OK {
		t.Fatalf("expected upgrade OK, got %+v", resp)
	}
	if resp := <-stopDone; !resp.OK {
		t.Fatalf("expected stop OK after upgrade released opMu, got %+v", resp)
	}
}

func TestBuildKernelEnvOnlyPassesThroughWhenSet(t *testing.T) {
	base := []string{"PATH=C:\\Windows", "TEMP=C:\\Temp"}
	if got := buildKernelEnv(base, func(string) (string, bool) { return "", false }); got != nil {
		t.Fatalf("expected nil env when unset, got %v", got)
	}
	if got := buildKernelEnv(base, func(string) (string, bool) { return "   ", true }); got != nil {
		t.Fatalf("expected nil env when whitespace-only, got %v", got)
	}

	got := buildKernelEnv(append([]string{"GOMEMLIMIT=old"}, base...), func(k string) (string, bool) {
		if k == "GOMEMLIMIT" {
			return " 512MiB ", true
		}
		if k == "GOGC" {
			return "80", true
		}
		return "", false
	})
	joined := strings.Join(got, "\n")
	if !strings.Contains(joined, "GOMEMLIMIT=512MiB") || !strings.Contains(joined, "GOGC=80") {
		t.Fatalf("expected explicit GOMEMLIMIT and GOGC forwarded, got:\n%s", joined)
	}
	if strings.Contains(joined, "GOMEMLIMIT=old") {
		t.Fatalf("expected old GOMEMLIMIT replaced, got:\n%s", joined)
	}
	if strings.Contains(joined, "256MiB") {
		t.Fatalf("must never hardcode 256MiB, got:\n%s", joined)
	}
}

func TestHandleStatusReportsProtocolVersionAndCapabilities(t *testing.T) {
	runDir := t.TempDir()
	h := NewHandler(HandlerConfig{
		RunDir:         runDir,
		KernelExe:      filepath.Join(runDir, "mihomo.exe"),
		ControllerPort: 0, // confirm default fallback resolves cleanly
		AllowTUN:       true,
		Runner:         &fakeRunner{},
		RestrictDir:    func(dir string) error { return os.MkdirAll(dir, 0o700) },
	})
	if h.cfg.ControllerPort != svcproto.DefaultControllerPort {
		t.Fatalf("expected default ControllerPort=%d, got %d", svcproto.DefaultControllerPort, h.cfg.ControllerPort)
	}

	st := mustDecodeStatus(t, h.Handle(context.Background(), svcproto.Request{
		ID:     "st-1",
		Method: svcproto.MethodStatus,
	}, svcpipc.PeerInfo{}))
	if st.ProtocolVersion != svcproto.ProtocolVersion {
		t.Fatalf("expected ProtocolVersion=%d, got %d", svcproto.ProtocolVersion, st.ProtocolVersion)
	}
	var wantWithoutUpgrade []string
	for _, m := range svcproto.AllowedMethods() {
		if m != svcproto.MethodUpgradeKernel {
			wantWithoutUpgrade = append(wantWithoutUpgrade, m)
		}
	}
	if !reflect.DeepEqual(st.Capabilities, wantWithoutUpgrade) {
		t.Fatalf("expected Capabilities=%v without upgrader, got %v", wantWithoutUpgrade, st.Capabilities)
	}

	hWithUpgrader := NewHandler(HandlerConfig{
		RunDir:      t.TempDir(),
		KernelExe:   "/bin/true",
		Upgrader:    &blockingUpgrader{},
		RestrictDir: func(string) error { return nil },
	})
	respUp := hWithUpgrader.Handle(context.Background(), svcproto.Request{
		ID:     "status-2",
		Method: svcproto.MethodStatus,
	}, svcpipc.PeerInfo{})
	if !respUp.OK {
		t.Fatalf("status with upgrader failed: %+v", respUp.Error)
	}
	var stUp svcproto.StatusResult
	if err := json.Unmarshal(respUp.Result, &stUp); err != nil {
		t.Fatalf("unmarshal status with upgrader: %v", err)
	}
	if want := svcproto.AllowedMethods(); !reflect.DeepEqual(stUp.Capabilities, want) {
		t.Fatalf("expected Capabilities=%v with upgrader, got %v", want, stUp.Capabilities)
	}
}

func TestSetTUNRestoresPreviousStateWhenFallbackReloadFails(t *testing.T) {
	runDir := t.TempDir()
	runner := &fakeRunner{}
	h := NewHandler(HandlerConfig{
		RunDir:         runDir,
		KernelExe:      filepath.Join(runDir, "mihomo.exe"),
		ControllerPort: 19597,
		AllowTUN:       true,
		Runner:         runner,
		RestrictDir:    func(dir string) error { return os.MkdirAll(dir, 0o700) },
	})

	startYAML := []byte(readyTUNProfile)
	stStart := mustDecodeStatus(t, h.Handle(context.Background(), mustNewStartReq(t, "s1", svcproto.StartParams{
		YAML:      startYAML,
		MixedPort: 17897,
	}), svcpipc.PeerInfo{}))

	var mu sync.Mutex
	tunState := false
	failFirstGet := true
	var patchHistory []bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+stStart.Secret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPatch && r.URL.Path == "/configs" {
			var body struct {
				TUN struct {
					Enable bool `json:"enable"`
				} `json:"tun"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			tunState = body.TUN.Enable
			patchHistory = append(patchHistory, body.TUN.Enable)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/configs" {
			mu.Lock()
			if failFirstGet {
				failFirstGet = false
				mu.Unlock()
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			cur := tunState
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tun": map[string]bool{"enable": cur},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)

	h.mu.Lock()
	h.ctrlClient = mihomo.NewClient(srv.URL, stStart.Secret)
	h.mu.Unlock()

	runner.mu.Lock()
	runner.preflightErr = errors.New("preflight failure")
	runner.mu.Unlock()

	resp := h.Handle(context.Background(), mustNewSetTUNReq(t, "t-fail", true), svcpipc.PeerInfo{})
	if resp.OK {
		t.Fatalf("expected SetTUN to fail when readback fails and fallback preflight fails, got %+v", resp)
	}

	mu.Lock()
	gotHistory := append([]bool(nil), patchHistory...)
	gotKernelTUN := tunState
	mu.Unlock()
	if !reflect.DeepEqual(gotHistory, []bool{true, false}) {
		t.Fatalf("expected PatchTUN sequence [true false] (apply then rollback), got %v", gotHistory)
	}
	if gotKernelTUN {
		t.Fatal("expected kernel TUN state rolled back to false")
	}

	stAfter := mustDecodeStatus(t, h.Handle(context.Background(), svcproto.Request{
		ID:     "st-after",
		Method: svcproto.MethodStatus,
	}, svcpipc.PeerInfo{}))
	if stAfter.TUNEnabled {
		t.Fatalf("expected handler TUNEnabled=false after rollback, got %+v", stAfter)
	}
	if !strings.Contains(stAfter.LastError, "preflight failure") {
		t.Fatalf("expected LastError preserved from failed fallback, got %q", stAfter.LastError)
	}
}

func TestCrashLoopGuardHelpersAndExplicitStop(t *testing.T) {
	now := time.Now()
	times := []time.Time{
		now.Add(-90 * time.Second),
		now.Add(-30 * time.Second),
		now.Add(-5 * time.Second),
	}
	pruned := pruneCrashTimes(times, now, restartWindow)
	if len(pruned) != 2 {
		t.Fatalf("expected 2 recent crashes within window, got %d", len(pruned))
	}
	if restartBackoff(1) != time.Second || restartBackoff(2) != 2*time.Second || restartBackoff(3) != 4*time.Second {
		t.Fatal("unexpected restart backoff sequence")
	}

	// Verify explicit Stop cancels pending crash backoff restart cleanly.
	runDir := t.TempDir()
	runner := &fakeRunner{}
	h := NewHandler(HandlerConfig{
		RunDir:         runDir,
		KernelExe:      filepath.Join(runDir, "mihomo.exe"),
		ControllerPort: 19497,
		Runner:         runner,
		RestrictDir:    func(dir string) error { return os.MkdirAll(dir, 0o700) },
	})
	_ = mustDecodeStatus(t, h.Handle(context.Background(), mustNewStartReq(t, "s1", svcproto.StartParams{
		YAML: []byte("mixed-port: 7897\nproxies: []\n"),
	}), svcpipc.PeerInfo{}))
	firstProc := runner.lastProc

	// Simulate unexpected crash (enters 1s backoff).
	firstProc.waitCh <- context.DeadlineExceeded
	time.Sleep(80 * time.Millisecond)

	// Explicit Stop must cancel backoff timer before a restart occurs.
	st := mustDecodeStatus(t, h.Handle(context.Background(), svcproto.Request{ID: "stop-1", Method: svcproto.MethodStop}, svcpipc.PeerInfo{}))
	if st.Running {
		t.Fatal("expected stopped after explicit Stop")
	}
	time.Sleep(1150 * time.Millisecond)
	runner.mu.Lock()
	afterProc := runner.lastProc
	runner.mu.Unlock()
	if afterProc != firstProc {
		t.Fatal("explicit Stop must prevent pending auto-restart from spawning a new process")
	}
}

func TestReleaseDuringCrashBackoff(t *testing.T) {
	dir := t.TempDir()
	runner := &fakeRunner{}
	h := NewHandler(HandlerConfig{RunDir: dir, KernelExe: filepath.Join(dir, "mihomo.exe"), AllowTUN: true, Runner: runner, RestrictDir: func(string) error { return nil }})
	h.restartTUN = true
	if !h.statusSnapshot().TUNEnabled {
		t.Fatal("pending takeover hidden from recovery")
	}
	st := mustDecodeStatus(t, h.Handle(t.Context(), mustNewSetTUNReq(t, "off", false), svcpipc.PeerInfo{}))
	if st.TUNEnabled {
		t.Fatal("pending takeover not cancelled")
	}
	h.attemptAutoRestart(h.watchGen, t.Context(), []byte(readyTUNProfile), 17897)
	defer h.Shutdown(context.Background())
	if st := h.statusSnapshot(); !st.Running || st.TUNEnabled {
		t.Fatalf("release lost during restart: running=%v tun=%v", st.Running, st.TUNEnabled)
	}
}

func TestTUNReloadRequiresVerifiedState(t *testing.T) {
	for _, tc := range []struct {
		name, dns, readback    string
		ok, uncertain, invalid bool
	}{
		{name: "inject_defaults", readback: `{"tun":{"enable":true}}`, ok: true},
		{name: "enable_existing_dns", dns: "dns: {enable: false}", readback: `{"tun":{"enable":true}}`, ok: true},
		{name: "invalid_dns", dns: "dns: {enable: disabled}", invalid: true},
		{name: "readback_mismatch", readback: `{"tun":{"enable":false}}`},
		{name: "missing_tun", readback: `{}`, uncertain: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{}
			h := NewHandler(HandlerConfig{RunDir: t.TempDir(), KernelExe: "test.exe", Runner: runner, AllowTUN: true, RestrictDir: func(string) error { return nil }})
			defer h.Shutdown(context.Background())
			st := mustDecodeStatus(t, h.Handle(t.Context(), mustNewStartReq(t, "s", svcproto.StartParams{YAML: []byte("proxies: []\n" + tc.dns + "\n")}), svcpipc.PeerInfo{}))
			old, err := os.ReadFile(h.activeCfgPath)
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.invalid || r.Method != http.MethodGet {
					t.Errorf("unexpected %s before DNS is ready", r.Method)
				}
				_, _ = w.Write([]byte(tc.readback))
			}))
			defer srv.Close()
			h.mu.Lock()
			h.ctrlClient = mihomo.NewClient(srv.URL, st.Secret)
			h.mu.Unlock()
			resp := h.Handle(t.Context(), mustNewSetTUNReq(t, "t", true), svcpipc.PeerInfo{})
			snapshot := h.statusSnapshot()
			if resp.OK != tc.ok || snapshot.TUNEnabled != (tc.ok || tc.uncertain) {
				t.Fatalf("ok=%t tun=%t error=%s", resp.OK, snapshot.TUNEnabled, resp.Error)
			}
			if tc.uncertain && (!strings.Contains(snapshot.LastError, unverifiedTUNError) || h.tunEnabled) {
				t.Fatal("unverified result must allow release without authorizing restart")
			}
			if tc.invalid {
				if resp.Code != svcproto.CodeSanitizeRejected || len(runner.lastProc.reloaded) != 0 {
					t.Fatal("malformed DNS reached the controller")
				}
				return
			}
			if len(runner.preflightYAML) != 2 {
				t.Fatal("missing TUN preflight")
			}
			cfg := runner.preflightYAML[1]
			for _, key := range []string{"auto-route: true", "auto-detect-interface: true", "dns-hijack:", "dns:", "nameserver:"} {
				if !strings.Contains(cfg, key) {
					t.Errorf("missing %s", key)
				}
			}
			if strings.Count(cfg, "enable: true") < 2 {
				t.Error("TUN requires DNS to be enabled")
			}
			if !tc.ok {
				if len(runner.lastProc.reloaded) != 2 {
					t.Fatal("previous configuration was not reloaded")
				}
				for _, path := range []string{h.activeCfgPath, h.lastGoodPath} {
					current, err := os.ReadFile(path)
					if err != nil || string(current) != string(old) {
						t.Errorf("previous configuration lost: %v", err)
					}
				}
			}
		})
	}
}

func TestTUNPatchAppliedButResponseLost(t *testing.T) {
	runner := &fakeRunner{}
	h := NewHandler(HandlerConfig{RunDir: t.TempDir(), KernelExe: "test.exe", Runner: runner, AllowTUN: true, RestrictDir: func(string) error { return nil }})
	defer h.Shutdown(context.Background())
	st := mustDecodeStatus(t, h.Handle(t.Context(), mustNewStartReq(t, "s", svcproto.StartParams{YAML: []byte(readyTUNProfile)}), svcpipc.PeerInfo{}))
	var mu sync.Mutex
	var changes []bool
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodPatch {
			var patch map[string]map[string]bool
			if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
				t.Error(err)
				return
			}
			enabled := patch["tun"]["enable"]
			changes = append(changes, enabled)
			if enabled {
				cancel()
				w.WriteHeader(500)
				return
			}
			w.WriteHeader(204)
			return
		}
		_, _ = w.Write([]byte(`{"tun":{"enable":false}}`))
	}))
	defer srv.Close()
	h.mu.Lock()
	h.ctrlClient = mihomo.NewClient(srv.URL, st.Secret)
	h.mu.Unlock()
	resp := h.Handle(ctx, mustNewSetTUNReq(t, "t", true), svcpipc.PeerInfo{})
	mu.Lock()
	defer mu.Unlock()
	if resp.OK || !reflect.DeepEqual(changes, []bool{true, false}) || len(runner.preflightYAML) != 1 || h.statusSnapshot().TUNEnabled {
		t.Fatalf("unexpected cancellation outcome: %v %s", changes, resp.Error)
	}
}

func TestStatusReportsStagedCoreWithoutExposingPath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mihomo.exe")
	h := NewHandler(HandlerConfig{RunDir: dir, KernelExe: path})
	check := func(want bool) {
		t.Helper()
		resp := h.handleStatus(svcproto.Request{ID: "status"})
		st := mustDecodeStatus(t, resp)
		if st.CoreAvailable == nil || *st.CoreAvailable != want || strings.Contains(string(resp.Result), "mihomo.exe") {
			t.Fatalf("unexpected status: %s", resp.Result)
		}
	}
	check(false)
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := os.WriteFile(path, []byte("kernel"), 0600); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	check(false)
}
