package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"starline/internal/api"
	"starline/internal/apply"
	"starline/internal/collector"
	"starline/internal/config"
	"starline/internal/kernel"
	"starline/internal/mihomo"
	"starline/internal/profile"
	"starline/internal/store"
	"starline/internal/svcmgr"
	"starline/internal/svcproto"
)

type capMetaStubKernel struct {
	recoveryStubKernel
	canUpgrade bool
	svcVersion string
	protoVer   int
}

func (k *capMetaStubKernel) SupportsUpgradeKernel() bool { return k.canUpgrade }
func (k *capMetaStubKernel) ServiceVersion() string      { return k.svcVersion }
func (k *capMetaStubKernel) ProtocolVersion() int        { return k.protoVer }

func TestServiceStatusCapabilityGating(t *testing.T) {
	for _, tc := range []struct {
		name string
		km   kernel.Manager
		want bool
	}{
		{name: "without-capability-method", km: &recoveryStubKernel{status: kernel.Status{Mode: "service", State: kernel.StateRunning, Connected: true}}, want: false},
		{name: "explicit-false", km: &capMetaStubKernel{recoveryStubKernel: recoveryStubKernel{status: kernel.Status{Mode: "service", State: kernel.StateRunning, Connected: true}}, canUpgrade: false, svcVersion: "0.2.0", protoVer: 1}, want: false},
		{name: "explicit-true", km: &capMetaStubKernel{recoveryStubKernel: recoveryStubKernel{status: kernel.Status{Mode: "service", State: kernel.StateRunning, Connected: true}}, canUpgrade: true, svcVersion: "0.2.1", protoVer: 2}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			avail := true
			srv := api.NewServerWithDeps(api.Deps{
				Kernel:             tc.km,
				ServiceAvailableFn: func() bool { return avail },
				Options:            api.ServerOptions{AuthToken: "tok123"},
			})
			req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9099/api/service/status", nil)
			req.Header.Set("Authorization", "Bearer tok123")
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			var resp api.ServiceStatusResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if resp.CanUpgradeKernel != tc.want {
				t.Fatalf("can_upgrade_kernel=%v, want %v (resp=%+v)", resp.CanUpgradeKernel, tc.want, resp)
			}
		})
	}
}

type failingStopTUNStubKernel struct {
	restoreTUNStubKernel
	stopErr error
}

func (k *failingStopTUNStubKernel) Stop(context.Context) error {
	k.mu.Lock()
	k.stopCalls++
	k.mu.Unlock()
	return k.stopErr
}

func TestServiceUninstallRestoresTUNEvenWhenStopFails(t *testing.T) {
	km := &failingStopTUNStubKernel{
		restoreTUNStubKernel: restoreTUNStubKernel{
			recoveryStubKernel: recoveryStubKernel{status: kernel.Status{Mode: "service", State: kernel.StateRunning, Connected: true}},
			tunEnabled:         true,
		},
		stopErr: errors.New("stop timeout"),
	}
	srv := api.NewServerWithDeps(api.Deps{
		Kernel:           km,
		ServiceInstaller: &uninstallStubInstaller{err: svcmgr.ErrCancelled},
		Options:          api.ServerOptions{AuthToken: "tok123"},
	})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9099/api/service/uninstall", strings.NewReader(`{"confirm":true}`))
	req.Header.Set("Authorization", "Bearer tok123")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	km.mu.Lock()
	tunCalls := append([]bool(nil), km.tunCalls...)
	startCalls := km.startCalls
	km.mu.Unlock()
	if startCalls != 0 || len(tunCalls) != 2 || tunCalls[0] != false || tunCalls[1] != true {
		t.Fatalf("expected TUN false->true restore without Start when Stop failed, got start=%d tun=%v", startCalls, tunCalls)
	}
}

func TestControllerAddrFromURLStripsQueryAndFragment(t *testing.T) {
	cases := map[string]string{
		"http://127.0.0.1:9098/path?a=1#frag": "127.0.0.1:9098",
		"https://127.0.0.1:9099?secret=x":     "127.0.0.1:9099",
		"http://[::1]:9097#top":               "[::1]:9097",
		"":                                    "127.0.0.1:9097",
	}
	for in, want := range cases {
		if got := controllerAddrFromURL(in); got != want {
			t.Errorf("controllerAddrFromURL(%q) = %q, want %q", in, got, want)
		}
	}
}

type failingUpsertStore struct {
	mu      sync.Mutex
	rec     store.ProfileRecord
	failErr error
}

func (f *failingUpsertStore) ListProfiles(context.Context) ([]store.ProfileRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return []store.ProfileRecord{f.rec}, nil
}
func (f *failingUpsertStore) GetProfile(_ context.Context, id string) (store.ProfileRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rec.ID != id {
		return store.ProfileRecord{}, errors.New("not found")
	}
	return f.rec, nil
}
func (f *failingUpsertStore) UpsertProfile(_ context.Context, rec store.ProfileRecord) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failErr != nil && len(rec.ContentYAMLEnc) > 0 {
		return f.failErr
	}
	f.rec = rec
	return nil
}

type staticFetcher struct {
	body []byte
}

func (s staticFetcher) Fetch(context.Context, string, string, string) (profile.FetchResult, error) {
	return profile.FetchResult{
		Body:      s.body,
		FetchedAt: time.Now().UTC(),
	}, nil
}

func TestSchedulerCommitFailureRollsBackKernel(t *testing.T) {
	const yamlBody = "proxies:\n  - name: p1\n    type: ss\n    server: 1.1.1.1\n    port: 443\n    cipher: aes-128-gcm\n    password: test\nproxy-groups:\n  - name: PROXY\n    type: select\n    proxies: [p1]\nrules:\n  - MATCH,PROXY\n"

	st, err := store.Open(filepath.Join(t.TempDir(), "sched.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rec := store.ProfileRecord{
		ID:                "p-active",
		Name:              "Active",
		Kind:              store.ProfileKindRemote,
		URLEnc:            []byte("https://example.com/sub.yaml"),
		Active:            true,
		UpdateIntervalMin: 60,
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
	cfg := config.DefaultConfig()
	cfg.MihomoURL = "http://127.0.0.1:9097"
	cfgDir := t.TempDir()

	commitFail := errors.New("sqlite write failed")
	fakeStore := &failingUpsertStore{rec: rec, failErr: commitFail}
	sched := profile.NewScheduler(profile.SchedulerOptions{
		Store:     fakeStore,
		Fetcher:   staticFetcher{body: []byte(yamlBody)},
		DecryptFn: func(b []byte) ([]byte, error) { return b, nil },
		EncryptFn: func(b []byte) ([]byte, error) { return b, nil },
		ValidateAndApplyActiveWithCommit: func(uCtx context.Context, profileID string, body []byte, commit func(context.Context) error) error {
			return validateAndApplyActiveProfileWithCommit(uCtx, st, coord, cfg, cfgDir, profileID, body, commit)
		},
	})
	_ = sched.TriggerNow(context.Background())
	if km.rbCalled.Load() != 1 {
		t.Fatalf("expected scheduler commit failure to trigger kernel rollback, got %d", km.rbCalled.Load())
	}
}

func TestHandleProxiesCompactAndGroupFilter(t *testing.T) {
	srvMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"proxies":{"GLOBAL":{"type":"Selector","now":"PROXY","all":["PROXY"],"history":[{"time":"2026-12-26T00:00:00Z","delay":42}]},"PROXY":{"type":"Selector","now":"n1","all":["n1"],"history":[{"time":"2026-12-26T00:00:00Z","delay":55}]},"n1":{"type":"Shadowsocks","alive":true,"history":[{"time":"2026-12-26T00:00:00Z","delay":55}]}}}`))
	}))
	defer srvMock.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	pp := collector.NewProxyPoller(mihomo.NewClient(srvMock.URL, ""), st, time.Hour)
	pp.PollOnce(context.Background())

	srv := api.NewServerWithDeps(api.Deps{
		Store:   st,
		Proxies: pp,
		Options: api.ServerOptions{AuthToken: "tok123"},
	})
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9099/api/proxies?compact=1&group=proxy", nil)
	req.Header.Set("Authorization", "Bearer tok123")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp api.ProxiesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Groups) != 1 || resp.Groups[0].Name != "PROXY" {
		t.Fatalf("expected only PROXY group, got %+v", resp.Groups)
	}
	if len(resp.Groups[0].History) != 0 || len(resp.Groups[0].MemberMeta) != 0 {
		t.Fatalf("expected compact mode to omit history & member_meta, got %+v", resp.Groups[0])
	}
	if resp.Groups[0].DelayMS != 55 {
		t.Fatalf("expected compact mode delay_ms=55, got %d", resp.Groups[0].DelayMS)
	}
}

func TestConvertServiceStatusCopiesProtocolAndCapabilities(t *testing.T) {
	src := svcproto.StatusResult{
		Running:         true,
		State:           kernel.StateRunning,
		ServiceVersion:  "0.2.0",
		ProtocolVersion: 2,
		Capabilities:    []string{"status", "upgrade_kernel"},
	}
	got := convertServiceStatus(src)
	src.Capabilities[1] = "mutated"
	if got.ProtocolVersion != 2 {
		t.Fatalf("ProtocolVersion = %d, want 2", got.ProtocolVersion)
	}
	if len(got.Capabilities) != 2 || got.Capabilities[1] != "upgrade_kernel" {
		t.Fatalf("expected cloned Capabilities, got %v", got.Capabilities)
	}
}

func TestValidateAndApplyDeactivatedProfileReturnsError(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "deact.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	rec := store.ProfileRecord{
		ID:     "p-inactive",
		Name:   "Inactive",
		Kind:   store.ProfileKindRemote,
		Active: false,
	}
	if err := st.UpsertProfile(context.Background(), rec); err != nil {
		t.Fatal(err)
	}

	coord := NewRuntimeCoordinator(RuntimeCoordinatorOptions{
		Ctx: context.Background(),
	})
	defer coord.EventBus().Close()

	commitCalled := false
	err = validateAndApplyActiveProfileWithCommit(
		context.Background(),
		st,
		coord,
		config.DefaultConfig(),
		t.TempDir(),
		rec.ID,
		[]byte("rules: []\n"),
		func(context.Context) error {
			commitCalled = true
			return nil
		},
	)
	if err == nil || !strings.Contains(err.Error(), "deactivated") {
		t.Fatalf("expected deactivated error, got %v", err)
	}
	if commitCalled {
		t.Fatal("commit must not run for deactivated profile")
	}
}
