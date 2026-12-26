package api

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"starline/internal/netguard"
	"starline/internal/profile"
)

func TestRemoteProfileFirstFetchAndActivation(t *testing.T) {
	s, ts, kernel, _, token := newP2ATestEnv(t)
	const yaml = `proxies:
  - { name: NodeA, type: ss, server: 203.0.113.10, port: 443, cipher: aes-128-gcm, password: fake-trial-password }
proxy-groups:
  - { name: Proxy, type: select, proxies: [NodeA] }
rules:
  - MATCH,Proxy
`
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/sub/trial-token" {
			t.Errorf("unexpected provider request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("ETag", `"trial-1"`)
		w.Header().Set("Subscription-Userinfo", "upload=10; download=20; total=500")
		_, _ = w.Write([]byte(yaml))
	}))
	defer provider.Close()

	// Exercise normal public-host validation without making a DNS lookup or
	// dialing anything outside the local fixture.
	s.fetcher = profile.NewFetcher(netguard.Options{
		LookupIP: func(_ context.Context, _, host string) ([]net.IP, error) {
			if host != "trial.example" {
				t.Errorf("unexpected host %q", host)
			}
			return []net.IP{net.ParseIP("93.184.216.34")}, nil
		},
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", provider.Listener.Addr().String())
		},
	}, profile.DefaultMaxBodyBytes)

	// Omitting fetch_now must fetch the subscription before returning.
	resp, raw := doAuthJSON(t, ts, token, http.MethodPost, "/api/profiles", map[string]any{
		"name": "Trial", "kind": "remote", "url": "http://trial.example/sub/trial-token",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create profile: %d %s", resp.StatusCode, raw)
	}
	if strings.Contains(string(raw), "trial-token") || strings.Contains(string(raw), "fake-trial-password") {
		t.Fatal("create response leaked subscription credentials")
	}
	var p ProfileDTO
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if !p.HasContent || p.Active || p.LastError != "" || p.UploadBytes != 10 || p.DownloadBytes != 20 || p.TotalBytes != 500 {
		t.Fatalf("unexpected profile after first fetch: %+v", p)
	}
	rec, err := s.store.GetProfile(t.Context(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	content, err := s.decryptBytes(rec.ContentYAMLEnc)
	if err != nil || string(content) != yaml || rec.ETag != `"trial-1"` || rec.LastUpdatedAt.IsZero() {
		t.Fatalf("first fetch was not persisted correctly: decrypt=%v etag=%q updated=%v", err, rec.ETag, rec.LastUpdatedAt)
	}

	resp, raw = doAuthJSON(t, ts, token, http.MethodPost, "/api/profiles/"+p.ID+"/activate", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("activate profile: %d %s", resp.StatusCode, raw)
	}
	rec, err = s.store.GetProfile(t.Context(), p.ID)
	if err != nil || !rec.Active || kernel.reloadedCount != 1 || requests.Load() != 1 {
		t.Fatalf("expected activation from stored content: err=%v active=%v reloads=%d fetches=%d", err, rec.Active, kernel.reloadedCount, requests.Load())
	}
}
