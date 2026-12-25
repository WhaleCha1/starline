package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"starline/internal/collector"
	"starline/internal/kernel"
	"starline/internal/logging"
	"starline/internal/mihomo"
	"starline/internal/store"
	"starline/internal/svcmgr"
)

func TestWaveASwitchAndUnpinNoDoubleUnescapeAndSnapshotFirst(t *testing.T) {
	const literalGroup = "Group%2FA%20B"

	var (
		mu             sync.Mutex
		proxiesGetHits int
		lastPutGroup   string
		lastDelGroup   string
		proxyMap       = map[string]mihomo.ProxyInfo{
			literalGroup: {
				Name:  literalGroup,
				Type:  "Fallback",
				Now:   "Node-1",
				Fixed: "Node-1",
				All:   []string{"Node-1", "Node-2"},
				Alive: true,
			},
			"Group/A B": {
				Name:  "Group/A B",
				Type:  "Selector",
				Now:   "Wrong-Group",
				All:   []string{"Wrong-Group"},
				Alive: true,
			},
		}
	)

	mockMihomo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/proxies":
			proxiesGetHits++
			_ = json.NewEncoder(w).Encode(mihomo.ProxiesResponse{Proxies: proxyMap})
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/proxies/"):
			esc := strings.TrimPrefix(r.URL.EscapedPath(), "/proxies/")
			decoded, _ := url.PathUnescape(esc)
			lastPutGroup = decoded
			var body struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			info, ok := proxyMap[decoded]
			if !ok {
				http.NotFound(w, r)
				return
			}
			info.Now = body.Name
			proxyMap[decoded] = info
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/proxies/"):
			esc := strings.TrimPrefix(r.URL.EscapedPath(), "/proxies/")
			decoded, _ := url.PathUnescape(esc)
			lastDelGroup = decoded
			info, ok := proxyMap[decoded]
			if !ok {
				http.NotFound(w, r)
				return
			}
			info.Fixed = ""
			proxyMap[decoded] = info
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockMihomo.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "wave_a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	mc := mihomo.NewClient(mockMihomo.URL, "")
	pp := collector.NewProxyPoller(mc, st, time.Hour)
	pp.PollOnce(context.Background())

	mu.Lock()
	proxiesGetHits = 0
	mu.Unlock()

	srv := NewServerWithDeps(Deps{
		Store:   st,
		Tracker: collector.NewConnTracker(mc, st, time.Hour),
		Proxies: pp,
		Mihomo:  mc,
		Options: ServerOptions{AuthToken: "wave-a-tok"},
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Double-encoded in URL so ServeMux decodes once to literal "Group%2FA%20B".
	encodedTwice := url.PathEscape(literalGroup)
	resp, raw := doAuthJSON(t, ts, "wave-a-tok", http.MethodPut, "/api/proxies/"+encodedTwice, map[string]any{
		"target": "Node-2",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/proxies/%s = %d: %s", encodedTwice, resp.StatusCode, raw)
	}
	var swResp SwitchProxyResponse
	if err := json.Unmarshal(raw, &swResp); err != nil {
		t.Fatal(err)
	}
	if swResp.Group != literalGroup || swResp.Previous != "Node-1" || swResp.Now != "Node-2" {
		t.Fatalf("unexpected switch response: %+v", swResp)
	}

	mu.Lock()
	gotPut := lastPutGroup
	gotHits := proxiesGetHits
	mu.Unlock()
	if gotPut != literalGroup {
		t.Fatalf("mihomo PUT received group %q, want %q (double-unescaped?)", gotPut, literalGroup)
	}
	// Pre-switch read came from snapshot; only the authoritative post-switch read-back hit /proxies.
	if gotHits != 1 {
		t.Fatalf("expected exactly 1 live GET /proxies (post-switch read-back only), got %d", gotHits)
	}

	// Verify DELETE /api/proxies/{group}/fixed does not double-unescape either.
	resp, raw = doAuthJSON(t, ts, "wave-a-tok", http.MethodDelete, "/api/proxies/"+encodedTwice+"/fixed", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /api/proxies/%s/fixed = %d: %s", encodedTwice, resp.StatusCode, raw)
	}
	var unpinResp UnpinProxyResponse
	if err := json.Unmarshal(raw, &unpinResp); err != nil {
		t.Fatal(err)
	}
	if unpinResp.Group != literalGroup || unpinResp.Fixed != "" {
		t.Fatalf("unexpected unpin response: %+v", unpinResp)
	}
	mu.Lock()
	gotDel := lastDelGroup
	mu.Unlock()
	if gotDel != literalGroup {
		t.Fatalf("mihomo DELETE received group %q, want %q (double-unescaped?)", gotDel, literalGroup)
	}
}

func TestWaveAPutProfileOverridesRejectsInvalidWithoutDBMutation(t *testing.T) {
	srv, ts, fk, _, tok := newP2ATestEnv(t)

	sampleYAML := `
proxies:
  - { name: "NodeA", type: ss, server: 203.0.113.10, port: 443, cipher: aes-128-gcm, password: "pw" }
proxy-groups:
  - { name: "Proxy", type: select, proxies: ["NodeA"] }
rules:
  - MATCH,Proxy
`
	resp, raw := doAuthJSON(t, ts, tok, http.MethodPost, "/api/profiles", map[string]any{
		"name":         "Atomicity Test",
		"kind":         "local",
		"content_yaml": sampleYAML,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create profile = %d: %s", resp.StatusCode, raw)
	}
	var created ProfileDTO
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}

	// Save a known-good override first.
	goodCustom := "dns:\n  enable: true\n"
	goodPreset := "long_conn"
	resp, raw = doAuthJSON(t, ts, tok, http.MethodPut, "/api/profiles/"+created.ID+"/overrides", map[string]any{
		"preset":      goodPreset,
		"custom_yaml": goodCustom,
		"apply":       false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save valid override = %d: %s", resp.StatusCode, raw)
	}

	// Now send an invalid custom_yaml override with apply=false; must fail 422 without mutating DB.
	badCustom := ":\n  - [unterminated"
	badPreset := "balanced"
	resp, raw = doAuthJSON(t, ts, tok, http.MethodPut, "/api/profiles/"+created.ID+"/overrides", map[string]any{
		"preset":      badPreset,
		"custom_yaml": badCustom,
		"apply":       false,
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid override = %d, want 422: %s", resp.StatusCode, raw)
	}

	storedOV, err := srv.store.GetProfileOverride(context.Background(), created.ID)
	if err != nil {
		t.Fatalf("GetProfileOverride: %v", err)
	}
	if storedOV.Preset != goodPreset || storedOV.CustomYAML != goodCustom {
		t.Fatalf("invalid override mutated DB! got preset=%q custom_yaml=%q, want preset=%q custom_yaml=%q",
			storedOV.Preset, storedOV.CustomYAML, goodPreset, goodCustom)
	}
	if fk.reloadedCount != 0 {
		t.Fatalf("expected 0 kernel reloads, got %d", fk.reloadedCount)
	}
}

func TestWaveAServiceStatusDriftFields(t *testing.T) {
	fk := &fakeServiceKernel{state: kernel.StateRunning, version: "v1.19.0"}
	avail := true
	srv, _, tok := newP2BTestServer(t, fk, &avail)
	srv.serviceInstaller = &autoFakeServiceInstaller{
		binaryInfo: svcmgr.BinaryInfo{
			SvcExeFound:        true,
			KernelExeFound:     true,
			CanOneClickInstall: true,
			InstalledSvcPath:   `C:\Program Files\Starline\starline-svc.exe`,
			StagedHash:         "aaa111",
			InstalledHash:      "bbb222",
			NeedsUpgrade:       true,
		},
	}

	w := doP2BReq(t, srv, http.MethodGet, "/api/service/status", tok, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/service/status = %d: %s", w.Code, w.Body.String())
	}
	var got ServiceStatusResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.InstalledSvcPath != `C:\Program Files\Starline\starline-svc.exe` ||
		got.StagedHash != "aaa111" ||
		got.InstalledHash != "bbb222" ||
		!got.NeedsUpgrade {
		t.Fatalf("unexpected drift fields in ServiceStatusResponse: %+v", got)
	}
}

type failingSSEWriter struct {
	header    http.Header
	failAfter int
	writes    int
	buf       bytes.Buffer
	flushed   int
}

func (w *failingSSEWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *failingSSEWriter) WriteHeader(int) {}

func (w *failingSSEWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes > w.failAfter {
		return 0, errors.New("broken pipe")
	}
	return w.buf.Write(p)
}

func (w *failingSSEWriter) Flush() {
	w.flushed++
}

func TestWaveALogsStreamExitsCleanlyOnWriteError(t *testing.T) {
	logs, err := logging.NewManager(t.TempDir(), "info")
	if err != nil {
		t.Fatal(err)
	}
	defer logs.Close()

	srv := NewServerWithDeps(Deps{Logs: logs})

	// Case 1: initial ": connected\n\n" write fails immediately.
	fw1 := &failingSSEWriter{failAfter: 0}
	req1 := httptest.NewRequest(http.MethodGet, "/api/logs/stream", nil)
	done1 := make(chan struct{})
	go func() {
		defer close(done1)
		srv.handleLogsStream(fw1, req1)
	}()
	select {
	case <-done1:
	case <-time.After(2 * time.Second):
		t.Fatal("handleLogsStream did not exit on initial write error")
	}

	// Case 2: initial write succeeds, event write fails -> exits immediately.
	fw2 := &failingSSEWriter{failAfter: 1}
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	req2 := httptest.NewRequest(http.MethodGet, "/api/logs/stream", nil).WithContext(ctx2)
	done2 := make(chan struct{})
	go func() {
		defer close(done2)
		srv.handleLogsStream(fw2, req2)
	}()

	time.Sleep(30 * time.Millisecond)
	logs.Emit("system", "info", "trigger write error")

	select {
	case <-done2:
	case <-time.After(2 * time.Second):
		t.Fatal("handleLogsStream did not exit on SSE event write error")
	}
}

func TestWaveAResolveMixedProxyURLPrefersCache(t *testing.T) {
	var configHits atomic.Int32
	mockMihomo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/configs" {
			configHits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"mixed-port": 9999})
			return
		}
		http.NotFound(w, r)
	}))
	defer mockMihomo.Close()

	mc := mihomo.NewClient(mockMihomo.URL, "")
	srv := NewServerWithDeps(Deps{Mihomo: mc})
	srv.setCurrentProxyURL("http://127.0.0.1:7897")

	if got := srv.resolveMixedProxyURL(context.Background()); got != "http://127.0.0.1:7897" {
		t.Fatalf("resolveMixedProxyURL() = %q, want cached http://127.0.0.1:7897", got)
	}
	if configHits.Load() != 0 {
		t.Fatalf("expected 0 live /configs RPC calls when proxyURL cached, got %d", configHits.Load())
	}

	// Clearing cache falls back to live /configs.
	srv.setCurrentProxyURL("")
	if got := srv.resolveMixedProxyURL(context.Background()); got != "http://127.0.0.1:9999" {
		t.Fatalf("resolveMixedProxyURL() fallback = %q, want http://127.0.0.1:9999", got)
	}
	if configHits.Load() != 1 {
		t.Fatalf("expected 1 live /configs fallback call, got %d", configHits.Load())
	}
}
