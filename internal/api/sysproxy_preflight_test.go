package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"

	"starline/internal/coexist"
	"starline/internal/kernel"
	"starline/internal/sysproxy"
)

func loopbackListener(t *testing.T) (int, string) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln.Addr().(*net.TCPAddr).Port, ln.Addr().String()
}

func cleanTakeoverChecks(t *testing.T) {
	t.Helper()
	t.Cleanup(setCoexistDetectorForTest(func(coexist.DetectOptions) coexist.Status { return coexist.Status{} }))
}

type proxyTestKernel struct {
	autoFakeKernel
	connected bool
	err       error
}

func (k *proxyTestKernel) Status(context.Context) (kernel.Status, error) {
	return kernel.Status{State: k.state, Mode: k.mode, Connected: k.connected, MixedPort: k.mixedPort}, k.err
}

func TestSysProxyPreflight(t *testing.T) {
	port, addr := loopbackListener(t)
	k := &proxyTestKernel{autoFakeKernel: autoFakeKernel{mode: "managed", mixedPort: port}}
	srv, _, tok := newP2BTestServer(t, k, nil)
	backend := &autoFakeSysProxyBackend{}
	srv.sysProxy = sysproxy.NewManager(t.TempDir(), backend)
	var co coexist.Status
	t.Cleanup(setCoexistDetectorForTest(func(opts coexist.DetectOptions) coexist.Status {
		if !opts.TUNPreflight {
			t.Fatal("expected fresh inspection")
		}
		return co
	}))
	post := func(action string, server string) (int, string) {
		w := doP2BReq(t, srv, http.MethodPost, "/api/sysproxy", tok, map[string]string{"action": action, "server": server})
		return w.Code, w.Body.String()
	}
	blocked := func(code string) {
		t.Helper()
		initial := backend.cur
		srv.ApplyStartupTakeover(t.Context(), AutomationConfig{AutoEnableSysProxy: true})
		if err := srv.EnableSysProxy(t.Context()); err == nil {
			t.Fatal("tray bypassed guard")
		}
		status, body := post("enable", "")
		if status != 409 || !strings.Contains(body, code) || strings.Contains(body, "private") || backend.writes != 0 || backend.cur != initial {
			t.Fatalf("expected %s, got %d %s, writes %d", code, status, body, backend.writes)
		}
	}
	srv.kernel = nil
	blocked("kernel_not_running")
	srv.kernel = k
	for _, state := range []string{kernel.StateStopped, kernel.StateStarting, kernel.StateDegraded, kernel.StateRunning} {
		k.state = state
		blocked("kernel_not_running")
	}
	k.connected = true
	k.err = errors.New("private status failure")
	blocked("kernel_not_running")
	k.err = nil
	backend.cur = sysproxy.ProxySettings{AutoConfigURL: "https://example.org/private.pac"}
	blocked("sysproxy_conflict")
	backend.cur = sysproxy.ProxySettings{Enabled: true, Server: addr}
	blocked("sysproxy_conflict")
	backend.cur = sysproxy.ProxySettings{}
	co = coexist.Status{ChecksIncomplete: true}
	blocked("sysproxy_preflight_failed")
	co = coexist.Status{ExternalKernels: []string{"mihomo.exe"}}
	blocked("sysproxy_conflict")
	co = coexist.Status{HasWintunAdapter: true}
	blocked("sysproxy_conflict")
	co = coexist.Status{}
	_, other := loopbackListener(t)
	if status, body := post("enable", other); status != 409 || !strings.Contains(body, "proxy_not_ready") {
		t.Fatalf("accepted unrelated listener: %d %s", status, body)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	k.mixedPort = ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	blocked("proxy_not_ready")
	k.mixedPort = port
	k.mode = "external"
	k.state = kernel.StateExternal
	co = coexist.Status{ExternalKernels: []string{"mihomo.exe"}}
	for _, action := range []string{"disable", "recover"} {
		if status, body := post("enable", ""); status != 200 || backend.cur.Server != addr {
			t.Fatalf("external proxy not enabled: %d %s", status, body)
		}
		srv.kernel = nil
		if status, body := post(action, ""); status != 200 || backend.cur.Enabled {
			t.Fatalf("release blocked: %d %s", status, body)
		}
		srv.kernel = k
	}
}
