package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"starline/internal/coexist"
	"starline/internal/kernel"
	"starline/internal/sysproxy"
)

func TestTUNPreflightSharedByStartupAndManual(t *testing.T) {
	sk := &fakePIDPrimingKernel{fakeServiceKernel: fakeServiceKernel{state: kernel.StateRunning}, pid: 9123}
	srv, _, tok := newP2BTestServer(t, sk, nil)
	sp := &autoFakeSysProxyBackend{}
	srv.sysProxy = sysproxy.NewManager(t.TempDir(), sp)
	var snapshot coexist.Status
	var checks int
	t.Cleanup(setCoexistDetectorForTest(func(opts coexist.DetectOptions) coexist.Status {
		checks++
		if !opts.TUNPreflight || opts.ManagedPID != sk.pid {
			t.Fatal("preflight must request fresh state with the service PID")
		}
		return snapshot
	}))
	for _, tc := range []struct {
		name string
		co   coexist.Status
		code string
	}{
		{"proxy", coexist.Status{ExternalSysProxy: true, ExternalAutoConfigURL: "https://example.org/private-url"}, codeTUNConflict},
		{"process", coexist.Status{ExternalKernels: []string{"mihomo.exe"}}, codeTUNConflict},
		{"adapter", coexist.Status{HasWintunAdapter: true}, codeTUNConflict},
		{"unreadable", coexist.Status{ChecksIncomplete: true}, codeTUNPreflightFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot = tc.co
			before := checks
			calls := sk.statusCalls
			srv.ApplyStartupTakeover(t.Context(), AutomationConfig{AutoEnableTUN: true, AutoEnableSysProxy: true})
			w := doP2BReq(t, srv, http.MethodPost, "/api/tun", tok, map[string]bool{"enabled": true})
			var blocked tunConflictResponse
			if w.Code != 409 || json.Unmarshal(w.Body.Bytes(), &blocked) != nil || blocked.Code != tc.code || blocked.ExternalSysProxy != tc.co.ExternalSysProxy || blocked.HasWintunAdapter != tc.co.HasWintunAdapter || strings.Contains(w.Body.String(), "private-url") {
				t.Fatalf("unexpected block %d: %s", w.Code, w.Body.String())
			}
			if checks-before != 2 || sk.statusCalls-calls != 2 || sk.setTUNCalls != 0 || sp.writes != 0 {
				t.Fatal("preflight skipped a check or changed the network")
			}
		})
	}
	snapshot = coexist.Status{ChecksIncomplete: true, ExternalSysProxy: true}
	forced := doP2BReq(t, srv, http.MethodPost, "/api/tun", tok, map[string]bool{"enabled": true, "force": true})
	if forced.Code != 409 || !strings.Contains(forced.Body.String(), codeTUNPreflightFailed) || sk.setTUNCalls != 0 {
		t.Fatalf("force bypassed incomplete inspection: %d %s", forced.Code, forced.Body.String())
	}
	// A previously blocked request must not poison a later clean transition.
	snapshot = coexist.Status{}
	srv.ApplyStartupTakeover(t.Context(), AutomationConfig{AutoEnableTUN: true})
	if !sk.tunEnabled || sk.setTUNCalls != 1 {
		t.Fatal("fresh clean preflight did not enable TUN")
	}
	w := doP2BReq(t, srv, http.MethodPost, "/api/tun", tok, map[string]bool{"enabled": true})
	if w.Code != 200 || sk.setTUNCalls != 1 {
		t.Fatal("already enabled TUN must not be reloaded")
	}
}

type unavailableStatusKernel struct{ fakeServiceKernel }

func (k *unavailableStatusKernel) Status(context.Context) (kernel.Status, error) {
	return kernel.Status{State: kernel.StateRunning, Connected: true}, errors.New("private pipe details")
}

func TestTUNPreflightServiceReadinessAndEmergencyDisable(t *testing.T) {
	t.Cleanup(setCoexistDetectorForTest(func(coexist.DetectOptions) coexist.Status {
		t.Fatal("must not probe after failed status or before disabling")
		return coexist.Status{}
	}))
	for _, tc := range []struct {
		name string
		k    kernel.Manager
	}{
		{"stopped", &fakeServiceKernel{state: kernel.StateStopped}},
		{"error", &unavailableStatusKernel{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, tok := newP2BTestServer(t, tc.k, nil)
			srv.ApplyStartupTakeover(t.Context(), AutomationConfig{AutoEnableTUN: true})
			for _, force := range []bool{false, true} {
				w := doP2BReq(t, srv, http.MethodPost, "/api/tun", tok, map[string]bool{"enabled": true, "force": force})
				if w.Code != 409 || !strings.Contains(w.Body.String(), codeServiceUnavailable) || strings.Contains(w.Body.String(), "private") || srv.kernelTUNEnabled() {
					t.Fatalf("invalid readiness result: %d %s", w.Code, w.Body.String())
				}
			}
			if err := tc.k.SetTUN(t.Context(), true); err != nil {
				t.Fatal(err)
			}
			srv.setServiceAvailable(false)
			w := doP2BReq(t, srv, http.MethodPost, "/api/tun", tok, map[string]bool{"enabled": false})
			if w.Code != 200 || srv.kernelTUNEnabled() {
				t.Fatalf("disable blocked: %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestStartupPreservesPACAndSkipsCancelledTakeover(t *testing.T) {
	backend := &autoFakeSysProxyBackend{cur: sysproxy.ProxySettings{AutoConfigURL: "https://example.org/proxy.pac"}}
	port, _ := loopbackListener(t)
	srv := &Server{kernel: &fakeManagedKernel{state: kernel.StateRunning, mixedPort: port}, sysProxy: sysproxy.NewManager(t.TempDir(), backend)}
	cfg := AutomationConfig{AutoEnableSysProxy: true}
	srv.ApplyStartupTakeover(t.Context(), cfg)
	if backend.writes != 0 {
		t.Fatal("overwrote external PAC")
	}
	backend.cur = sysproxy.ProxySettings{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	srv.ApplyStartupTakeover(ctx, cfg)
	if backend.writes != 0 {
		t.Fatal("took over on cancelled startup")
	}
}

type uncertainTUNKernel struct{ fakeServiceKernel }

func (k *uncertainTUNKernel) Status(ctx context.Context) (kernel.Status, error) {
	st, err := k.fakeServiceKernel.Status(ctx)
	st.LastError = "TUN rollback could not be verified"
	return st, err
}

func TestTUNPreflightUnverifiedRollbackAllowsOnlyRelease(t *testing.T) {
	sk := &uncertainTUNKernel{fakeServiceKernel{state: kernel.StateRunning, tunEnabled: true}}
	srv, _, tok := newP2BTestServer(t, sk, nil)
	sp := &autoFakeSysProxyBackend{}
	srv.sysProxy = sysproxy.NewManager(t.TempDir(), sp)
	srv.ApplyStartupTakeover(t.Context(), AutomationConfig{AutoEnableTUN: true, AutoEnableSysProxy: true})
	w := doP2BReq(t, srv, http.MethodPost, "/api/tun", tok, map[string]bool{"enabled": true})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), codeTUNPreflightFailed) || sk.setTUNCalls != 0 || sp.writes != 0 {
		t.Fatalf("unverified takeover: %d %s", w.Code, w.Body.String())
	}
	w = doP2BReq(t, srv, http.MethodPost, "/api/tun", tok, map[string]bool{"enabled": false})
	if w.Code != http.StatusOK || sk.tunEnabled || sk.setTUNCalls != 1 {
		t.Fatalf("disable blocked: %d %s", w.Code, w.Body.String())
	}
}
