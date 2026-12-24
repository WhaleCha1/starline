package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"starline/internal/collector"
	"starline/internal/mihomo"
	"starline/internal/store"
)

func TestAPIContractAndCORS(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	// Mock read-only Mihomo controller.
	mockMihomo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/version":
			_ = json.NewEncoder(w).Encode(map[string]any{"meta": true, "version": "v1.19.35"})
		case "/connections":
			_ = json.NewEncoder(w).Encode(mihomo.ConnectionsSnapshot{
				Connections: []mihomo.Connection{
					{
						ID:       "active-1",
						Start:    time.Now().UTC().Add(-70 * time.Second).Format(time.RFC3339Nano),
						Upload:   123,
						Download: 456,
						Chains:   []string{"Exit-Primary", "AI-Failover", "AI-Primary"},
						Metadata: mihomo.Metadata{Host: "api.example.com", DestinationPort: "443", Network: "tcp", Process: "client.exe"},
					},
				},
			})
		case "/proxies":
			_ = json.NewEncoder(w).Encode(mihomo.ProxiesResponse{
				Proxies: map[string]mihomo.ProxyInfo{
					"AI-Primary":  {Name: "AI-Primary", Type: "Selector", Now: "AI-Failover", All: []string{"AI-Failover"}, Alive: true},
					"AI-Failover": {Name: "AI-Failover", Type: "Fallback", Now: "Exit-Primary", All: []string{"Exit-Primary"}, Alive: true},
					"Exit-Primary": {Name: "Exit-Primary", Type: "VLESS", Alive: true, History: []mihomo.DelayHistory{{Time: time.Now().UTC().Format(time.RFC3339Nano), Delay: 215}}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockMihomo.Close()

	mc := mihomo.NewClient(mockMihomo.URL, "test-secret-never-return")
	tr := collector.NewConnTracker(mc, st, time.Hour)
	pp := collector.NewProxyPoller(mc, st, time.Hour)

	// Run one synchronous snapshot via short-lived cancelled context after immediate tick.
	ctx, cancel := context.WithCancel(context.Background())
	go tr.Run(ctx)
	go pp.Run(ctx)
	time.Sleep(150 * time.Millisecond)
	cancel()

	srv := NewServerWithDeps(Deps{
		Store:   st,
		Tracker: tr,
		Proxies: pp,
		Options: ServerOptions{AllowDevCORS: true},
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Verify CORS header for Vite dev origin when explicitly enabled.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/health", nil)
	req.Header.Set("Origin", "http://localhost:5173")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/health: %v", err)
	}
	bodyBytes := new(bytes.Buffer)
	_, _ = bodyBytes.ReadFrom(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("health status=%d", res.StatusCode)
	}
	if res.Header.Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
		t.Fatalf("missing CORS header: %q", res.Header.Get("Access-Control-Allow-Origin"))
	}
	if bytes.Contains(bodyBytes.Bytes(), []byte("test-secret-never-return")) {
		t.Fatalf("secret leaked in health response!")
	}

	endpoints := []string{
		"/api/overview?window=24h",
		"/api/active",
		"/api/sessions?window=24h&cliff_only=0&limit=50",
		"/api/histogram?window=24h",
		"/api/timeline?window=6h&limit=50",
		"/api/reliability?window=24h",
		"/api/proxies",
		"/api/probes",
	}
	for _, ep := range endpoints {
		reqEP, _ := http.NewRequest(http.MethodGet, ts.URL+ep, nil)
		reqEP.Header.Set("Authorization", "Bearer "+srv.AuthToken())
		r, err := http.DefaultClient.Do(reqEP)
		if err != nil {
			t.Fatalf("GET %s: %v", ep, err)
		}
		buf := new(bytes.Buffer)
		_, _ = buf.ReadFrom(r.Body)
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", ep, r.StatusCode, buf.String())
		}
		if bytes.Contains(buf.Bytes(), []byte("test-secret-never-return")) {
			t.Fatalf("secret leaked in %s", ep)
		}
		var obj map[string]any
		if err := json.Unmarshal(buf.Bytes(), &obj); err != nil {
			t.Fatalf("invalid JSON from %s: %v", ep, err)
		}
	}
}
