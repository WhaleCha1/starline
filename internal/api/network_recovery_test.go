package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"starline/internal/kernel"
	"starline/internal/sysproxy"
)

type brokenProxy struct {
	fakeSysProxyBackend
	fail bool
}

func (b *brokenProxy) Write(st sysproxy.ProxySettings) error {
	if b.fail {
		return errors.New("registry unavailable")
	}
	return b.fakeSysProxyBackend.Write(st)
}

func TestNetworkRecovery(t *testing.T) {
	for _, tc := range []struct {
		name                                     string
		proxyError, tunError, external, portable bool
		proxy, tun                               string
	}{
		{"both", false, false, false, false, "restored", "disabled"},
		{"foreign PAC", false, false, true, false, "unchanged", "disabled"},
		{"proxy failed", true, false, false, false, "failed", "disabled"},
		{"tun failed", false, true, false, false, "restored", "failed"},
		{"portable", false, false, false, true, "restored", "not_managed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := &fakeServiceKernel{state: kernel.StateRunning, tunEnabled: true}
			srv, _, tok := newP2BTestServer(t, k, nil)
			srv.portable = tc.portable
			b := &brokenProxy{}
			original := sysproxy.ProxySettings{Enabled: true, Server: "127.0.0.1:2345"}
			b.settings = original
			srv.sysProxy = sysproxy.NewManager(t.TempDir(), b)
			if err := srv.sysProxy.Enable("127.0.0.1:7890", "localhost"); err != nil {
				t.Fatal(err)
			}
			if tc.external {
				original = sysproxy.ProxySettings{AutoConfigURL: "http://localhost/proxy.pac"}
				b.settings = original
			}
			b.fail = tc.proxyError
			if tc.tunError {
				k.setTUNErr = errors.New("pipe unavailable")
			}
			post := func(token string, confirm bool, want int) networkRecovery {
				t.Helper()
				w := doP2BReq(t, srv, http.MethodPost, "/api/network/recover", token, map[string]bool{"confirm": confirm})
				if w.Code != want {
					t.Fatalf("HTTP %d: %s", w.Code, w.Body.String())
				}
				var result networkRecovery
				if want == 200 {
					if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
						t.Fatal(err)
					}
				}
				return result
			}
			post("", true, 401)
			post(tok, false, 400)
			if k.setTUNCalls != 0 || (!tc.external && b.settings == original) {
				t.Fatal("mutated without confirmation")
			}
			got := post(tok, true, 200)
			if got.OK != (!tc.proxyError && !tc.tunError) || got.SystemProxy != tc.proxy || got.TUN != tc.tun {
				t.Fatalf("bad result %+v", got)
			}
			if !tc.proxyError && b.settings != original {
				t.Fatal("wrong system proxy after recovery")
			}
			if k.tunEnabled != (tc.tunError || tc.portable) || k.state != kernel.StateRunning {
				t.Fatal("wrong kernel state")
			}
			b.fail = false
			k.setTUNErr = nil
			if !post(tok, true, 200).OK {
				t.Fatal("retry failed")
			}
			if tc.portable && k.setTUNCalls != 0 || !tc.portable && !tc.tunError && k.setTUNCalls != 1 {
				t.Fatal("unexpected TUN mutation")
			}
		})
	}
}
