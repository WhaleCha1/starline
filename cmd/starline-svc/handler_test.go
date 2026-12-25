package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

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

func TestStartDerivesTUNFromSanitizedYAMLAndPreservesOnReload(t *testing.T) {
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
	// EnableTUN is nil; handler must read tun.enable: true from sanitized YAML.
	st1 := mustDecodeStatus(t, h.Handle(context.Background(), mustNewStartReq(t, "s1", svcproto.StartParams{
		YAML:      startYAML,
		MixedPort: 17897,
	}), svcpipc.PeerInfo{}))
	if !st1.TUNEnabled {
		t.Fatalf("expected TUNEnabled=true derived from YAML when EnableTUN is nil, got %+v", st1)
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

	startYAML := []byte("mixed-port: 7897\ntun:\n  enable: false\n  stack: mixed\nproxies: []\n")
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

			startYAML := []byte("mixed-port: 7897\nproxies: []\n")
			stStart := mustDecodeStatus(t, h.Handle(context.Background(), mustNewStartReq(t, "s1", svcproto.StartParams{
				YAML: startYAML,
			}), svcpipc.PeerInfo{}))

			srv := httptest.NewServer(http.HandlerFunc(tc.handler))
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
	if ServiceVersion != "0.2.0" {
		t.Fatalf("expected default ServiceVersion 0.2.0, got %q", ServiceVersion)
	}
	// Confirm ServiceVersion is an injectable var, not a const.
	orig := ServiceVersion
	ServiceVersion = "9.9.9-test"
	defer func() { ServiceVersion = orig }()
	if ServiceVersion != "9.9.9-test" {
		t.Fatal("ServiceVersion must be assignable")
	}
}
