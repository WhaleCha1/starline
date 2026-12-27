package mihomo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestClientControlAndStreaming(t *testing.T) {
	const testSecret = "unit-secret-xyz"
	var gotMethod, gotPath, gotAuth string
	var gotBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.RequestURI()
		gotAuth = r.Header.Get("Authorization")
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/proxies":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"proxies": map[string]any{
					"g1": map[string]any{
						"name":          "g1",
						"type":          "Fallback",
						"now":           "n1",
						"fixed":         "n1",
						"hidden":        false,
						"provider-name": "provider-a",
						"testUrl":       "http://www.gstatic.com/generate_204",
						"dialer-proxy":  "front",
						"extra": map[string]any{
							"k1": map[string]any{"alive": true, "history": []any{map[string]any{"time": "t1", "delay": 120}}},
						},
					},
				},
			})
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/proxies/"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/proxies/"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/delay"):
			_ = json.NewEncoder(w).Encode(map[string]int{"delay": 185})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/connections/"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/rules":
			_ = json.NewEncoder(w).Encode(RulesResponse{Rules: []Rule{{Type: "DomainSuffix", Payload: "googleapis.com", Proxy: "AI-Primary", Size: 1}}})
		case r.Method == http.MethodGet && r.URL.Path == "/providers/rules":
			_ = json.NewEncoder(w).Encode(RuleProvidersResponse{Providers: map[string]RuleProvider{"rp1": {Name: "rp1", Behavior: "domain", RuleCount: 42}}})
		case r.Method == http.MethodGet && r.URL.Path == "/configs":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"mixed-port":     7897,
				"mode":           "rule",
				"log-level":      "info",
				"authentication": []string{"never-expose"},
				"tun":            map[string]any{"enable": true},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/configs":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut && r.URL.Path == "/configs":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/logs":
			w.Header().Set("Content-Type", "application/json")
			fl, _ := w.(http.Flusher)
			fmt.Fprintln(w, `{"type":"info","payload":"line1"}`)
			fmt.Fprintln(w, `{"type":"warning","payload":"line2"}`)
			if fl != nil {
				fl.Flush()
			}
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, testSecret)
	ctx := context.Background()

	ps, err := c.Proxies(ctx)
	if err != nil {
		t.Fatalf("Proxies: %v", err)
	}
	g := ps["g1"]
	if g.Fixed != "n1" || g.ProviderName != "provider-a" || g.DialerProxy != "front" || g.TestURL == "" || !g.Extra["k1"].Alive {
		t.Fatalf("unexpected extended ProxyInfo: %+v", g)
	}
	if gotAuth != "Bearer "+testSecret {
		t.Fatalf("missing bearer header: %q", gotAuth)
	}

	if err := c.SwitchProxy(ctx, "AI-Primary", "tw"); err != nil {
		t.Fatalf("SwitchProxy: %v", err)
	}
	if gotMethod != http.MethodPut || gotBody["name"] != "tw" {
		t.Fatalf("unexpected SwitchProxy req: %s %s %+v", gotMethod, gotPath, gotBody)
	}

	if err := c.UnpinProxy(ctx, "AI-Primary"); err != nil {
		t.Fatalf("UnpinProxy: %v", err)
	}
	if gotMethod != http.MethodDelete {
		t.Fatalf("expected DELETE, got %s", gotMethod)
	}

	delay, err := c.GetProxyDelay(ctx, "tw", "https://www.gstatic.com/generate_204", 3000)
	if err != nil || delay != 185 {
		t.Fatalf("GetProxyDelay: delay=%d err=%v", delay, err)
	}

	if err := c.CloseConnection(ctx, "conn-1"); err != nil {
		t.Fatalf("CloseConnection: %v", err)
	}

	rules, err := c.GetRules(ctx)
	if err != nil || len(rules) != 1 || rules[0].Payload != "googleapis.com" {
		t.Fatalf("GetRules: %+v err=%v", rules, err)
	}

	rps, err := c.GetRuleProviders(ctx)
	if err != nil || rps["rp1"].RuleCount != 42 {
		t.Fatalf("GetRuleProviders: %+v err=%v", rps, err)
	}

	cfg, err := c.GetConfigs(ctx)
	if err != nil || cfg.Mode != "rule" || cfg.MixedPort != 7897 || !cfg.TUNEnabled {
		t.Fatalf("GetConfigs: %+v err=%v", cfg, err)
	}

	if err := c.PatchMode(ctx, "global"); err != nil {
		t.Fatalf("PatchMode: %v", err)
	}
	if err := c.PatchMode(ctx, "invalid"); err == nil {
		t.Fatalf("expected invalid mode error")
	}
	if err := c.PatchLogLevel(ctx, "warn"); err != nil {
		t.Fatalf("PatchLogLevel: %v", err)
	}
	if gotBody["log-level"] != "warning" {
		t.Fatalf("expected warn normalized to warning, got %+v", gotBody)
	}

	if err := c.ReloadConfig(ctx, "/tmp/active.yaml"); err != nil {
		t.Fatalf("ReloadConfig: %v", err)
	}
	if gotMethod != http.MethodPut || gotPath != "/configs?force=true" || gotBody["path"] != "/tmp/active.yaml" {
		t.Fatalf("unexpected ReloadConfig req: %s %s %+v", gotMethod, gotPath, gotBody)
	}
	if err := c.ReloadConfig(ctx, "   "); err == nil {
		t.Fatalf("expected empty ReloadConfig path error")
	}

	if err := c.PatchTUN(ctx, true); err != nil {
		t.Fatalf("PatchTUN: %v", err)
	}
	tunMap, ok := gotBody["tun"].(map[string]any)
	if gotMethod != http.MethodPatch || gotPath != "/configs" || !ok || tunMap["enable"] != true {
		t.Fatalf("unexpected PatchTUN req: %s %s %+v", gotMethod, gotPath, gotBody)
	}

	if err := c.PatchMixedPort(ctx, 17897); err != nil {
		t.Fatalf("PatchMixedPort: %v", err)
	}
	if gotMethod != http.MethodPatch || gotPath != "/configs" || gotBody["mixed-port"] != float64(17897) {
		t.Fatalf("unexpected PatchMixedPort req: %s %s %+v", gotMethod, gotPath, gotBody)
	}
	if err := c.PatchMixedPort(ctx, 0); err == nil {
		t.Fatalf("expected invalid mixed-port error")
	}
	if err := c.PatchMixedPort(ctx, 70000); err == nil {
		t.Fatalf("expected out-of-range mixed-port error")
	}

	sCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var lines []LogLine
	_ = c.StreamLogs(sCtx, "info", func(ll LogLine) {
		lines = append(lines, ll)
	})
	if len(lines) != 2 || lines[1].Payload != "line2" {
		t.Fatalf("StreamLogs got %+v", lines)
	}
}

func TestClientPathEscaping(t *testing.T) {
	special := "⚡台湾节点 100%/a?b#c"
	escaped := url.PathEscape(special)
	var gotURI string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotURI = r.RequestURI
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.RequestURI, "/delay?"):
			_ = json.NewEncoder(w).Encode(map[string]int{"delay": 99})
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "")
	ctx := context.Background()

	if err := c.SwitchProxy(ctx, special, "target"); err != nil {
		t.Fatalf("SwitchProxy: %v", err)
	}
	if want := "/proxies/" + escaped; gotURI != want {
		t.Fatalf("SwitchProxy URI = %q, want %q", gotURI, want)
	}

	if err := c.UnpinProxy(ctx, special); err != nil {
		t.Fatalf("UnpinProxy: %v", err)
	}
	if want := "/proxies/" + escaped; gotURI != want {
		t.Fatalf("UnpinProxy URI = %q, want %q", gotURI, want)
	}

	delay, err := c.GetProxyDelay(ctx, special, "https://www.gstatic.com/generate_204", 50000)
	if err != nil || delay != 99 {
		t.Fatalf("GetProxyDelay: delay=%d err=%v", delay, err)
	}
	if !strings.HasPrefix(gotURI, "/proxies/"+escaped+"/delay?") {
		t.Fatalf("GetProxyDelay URI prefix mismatch: %q", gotURI)
	}
	if !strings.Contains(gotURI, "timeout=30000") {
		t.Fatalf("expected timeout clamped to 30000, got URI %q", gotURI)
	}

	if err := c.CloseConnection(ctx, special); err != nil {
		t.Fatalf("CloseConnection: %v", err)
	}
	if want := "/connections/" + escaped; gotURI != want {
		t.Fatalf("CloseConnection URI = %q, want %q", gotURI, want)
	}
}

func TestClientGetProxyDelayTightensLongParentDeadline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "")
	parent, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	start := time.Now()
	_, err := c.GetProxyDelay(parent, "node-a", "https://www.gstatic.com/generate_204", 100)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected timeout error from tightened delay deadline")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "deadline exceeded") {
		t.Fatalf("expected deadline exceeded error, got: %v", err)
	}
	if elapsed < 1500*time.Millisecond || elapsed > 5*time.Second {
		t.Fatalf("expected delay call to time out near 2.1s, took %v", elapsed)
	}
}

func TestClientOversizedResponseRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		chunk := bytes.Repeat([]byte("a"), 64*1024)
		_, _ = w.Write([]byte(`{"version":"`))
		total := maxMihomoResponseBytes + 1024
		for written := 0; written < total; written += len(chunk) {
			n := len(chunk)
			if written+n > total {
				n = total - written
			}
			if _, err := w.Write(chunk[:n]); err != nil {
				return
			}
		}
		_, _ = w.Write([]byte(`"}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := c.Version(ctx)
	if err == nil {
		t.Fatalf("expected oversized response error")
	}
	if !strings.Contains(err.Error(), "exceeded") {
		t.Fatalf("expected error mentioning exceeded limit, got: %v", err)
	}
}

func TestClientCloseIdleConnections(t *testing.T) {
	var closedCount atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(VersionResponse{Meta: true, Version: "v1"})
	}))
	srv.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		if st == http.StateClosed {
			closedCount.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()

	// Nil receiver must be a safe no-op.
	var nilClient *Client
	nilClient.CloseIdleConnections()

	c := NewClient(srv.URL, "")
	if _, err := c.Version(context.Background()); err != nil {
		t.Fatalf("Version: %v", err)
	}
	if err := c.doRequest(context.Background(), c.stream, http.MethodGet, "/version", nil, &VersionResponse{}); err != nil {
		t.Fatalf("stream Version: %v", err)
	}

	c.CloseIdleConnections()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if closedCount.Load() >= 2 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected both http and stream idle connections to close, closed=%d", closedCount.Load())
}

func TestClientStreamLogsCancellation(t *testing.T) {
	firstSent := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fl, _ := w.(http.Flusher)
		fmt.Fprintln(w, `{"type":"info","payload":"first"}`)
		if fl != nil {
			fl.Flush()
		}
		close(firstSent)
		<-r.Context().Done()
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var got []LogLine
	done := make(chan error, 1)
	go func() {
		done <- c.StreamLogs(ctx, "info", func(ll LogLine) {
			got = append(got, ll)
			cancel()
		})
	}()

	<-firstSent
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("StreamLogs did not exit promptly after ctx cancel")
	}
	if len(got) != 1 || got[0].Payload != "first" {
		t.Fatalf("unexpected log lines: %+v", got)
	}
}

func TestClientTypedAPIErrorAndContextUnwrap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/version":
			http.Error(w, "bad secret", http.StatusUnauthorized)
		case "/connections":
			<-r.Context().Done()
		case "/logs":
			http.Error(w, "forbidden", http.StatusForbidden)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "super-secret-value")

	// HTTP 401 returns typed *APIError with StatusCode.
	_, err := c.Version(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected *APIError 401, got %T %v", err, err)
	}

	// StreamLogs 403 returns typed *APIError with StatusCode.
	err = c.StreamLogs(context.Background(), "info", nil)
	apiErr = nil
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
		t.Fatalf("expected *APIError 403 from StreamLogs, got %T %v", err, err)
	}

	// context.Canceled unwraps cleanly.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = c.Connections(cancelCtx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected errors.Is(err, context.Canceled), got %v", err)
	}

	// context.DeadlineExceeded unwraps cleanly.
	dlCtx, dlCancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer dlCancel()
	_, err = c.Connections(dlCtx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected errors.Is(err, context.DeadlineExceeded), got %v", err)
	}

	// Fallback deadlines applied when caller passes context.Background().
	var gotDeadlines atomic.Int32
	dlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer dlSrv.Close()
	dlClient := NewClient(dlSrv.URL, "")
	origTransport := dlClient.stream.Transport
	dlClient.stream.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if _, ok := req.Context().Deadline(); ok {
			gotDeadlines.Add(1)
		}
		return origTransport.RoundTrip(req)
	})
	if err := dlClient.UpdateRuleProvider(context.Background(), "rp1"); err != nil {
		t.Fatalf("UpdateRuleProvider: %v", err)
	}
	if err := dlClient.UpdateProxyProvider(context.Background(), "pp1"); err != nil {
		t.Fatalf("UpdateProxyProvider: %v", err)
	}
	if err := dlClient.UpgradeGeo(context.Background()); err != nil {
		t.Fatalf("UpgradeGeo: %v", err)
	}
	if got := gotDeadlines.Load(); got != 3 {
		t.Fatalf("expected fallback deadline on all 3 stream ops, got %d/3", got)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestConnectionsTotalsPresence(t *testing.T) {
	for _, tc := range []struct {
		body string
		want bool
	}{
		{`{"connections":[]}`, false},
		{`{"uploadTotal":7,"downloadTotal":null}`, false},
		{`{"uploadTotal":0,"downloadTotal":0}`, true},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, tc.body) }))
		s, err := NewClient(srv.URL, "").Connections(t.Context())
		srv.Close()
		if err != nil || s.HasTotals != tc.want {
			t.Fatalf("body %s: got counters=%v, err=%v", tc.body, s.HasTotals, err)
		}
	}
}
