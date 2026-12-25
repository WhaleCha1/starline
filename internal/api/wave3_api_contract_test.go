package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"starline/internal/mihomo"
	"starline/internal/store"
)

func seedLocalProfile(t *testing.T, srv *Server, st *store.Store, id, name, rawYAML string) store.ProfileRecord {
	t.Helper()
	enc, err := srv.encryptBytes([]byte(rawYAML))
	if err != nil {
		t.Fatalf("encrypt profile yaml: %v", err)
	}
	rec := store.ProfileRecord{
		ID:             id,
		Name:           name,
		Kind:           store.ProfileKindLocal,
		ContentYAMLEnc: enc,
		LastUpdatedAt:  time.Now().UTC(),
		Warnings:       []string{},
	}
	if err := st.UpsertProfile(context.Background(), rec); err != nil {
		t.Fatalf("UpsertProfile: %v", err)
	}
	return rec
}

func TestProfileOverridesETagOptimisticConcurrency(t *testing.T) {
	st := newTestStore(t)
	srv := NewServerWithDeps(Deps{
		Store:     st,
		ConfigDir: t.TempDir(),
		Options:   ServerOptions{AuthToken: "tok"},
	})
	// Use deterministic passthrough encryption in unit tests (no OS DPAPI dependency).
	srv.protectFn = func(b []byte) ([]byte, error) { return append([]byte(nil), b...), nil }
	srv.unprotectFn = func(b []byte) ([]byte, error) { return append([]byte(nil), b...), nil }

	baseYAML := `mixed-port: 7890
proxies:
  - name: NodeA
    type: ss
    server: node-a.example.com
    port: 443
    cipher: aes-128-gcm
    password: test-password-1234
proxy-groups:
  - name: Proxy
    type: select
    proxies:
      - NodeA
      - DIRECT
rules:
  - MATCH,Proxy
`
	seedLocalProfile(t, srv, st, "prof-etag", "ETag Test", baseYAML)

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	do := func(method, path, body, ifMatch string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set("Content-Type", "application/json")
		if ifMatch != "" {
			req.Header.Set("If-Match", ifMatch)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 1. Initial GET returns deterministic weak ETag header and JSON field.
	g1 := do(http.MethodGet, "/api/profiles/prof-etag/overrides", "", "")
	var dto1 ProfileOverrideDTO
	if err := json.NewDecoder(g1.Body).Decode(&dto1); err != nil {
		t.Fatalf("decode g1: %v", err)
	}
	g1.Body.Close()
	etag1 := g1.Header.Get("ETag")
	if g1.StatusCode != http.StatusOK {
		t.Fatalf("g1 status = %d, want 200", g1.StatusCode)
	}
	if !strings.HasPrefix(etag1, `W/"`) || !strings.HasSuffix(etag1, `"`) {
		t.Fatalf("etag1 = %q, want weak ETag W/\"<hex>\"", etag1)
	}
	if dto1.ETag != etag1 {
		t.Fatalf("dto1.ETag = %q, header = %q", dto1.ETag, etag1)
	}

	g2 := do(http.MethodGet, "/api/profiles/prof-etag/overrides", "", "")
	etag2 := g2.Header.Get("ETag")
	g2.Body.Close()
	if etag2 != etag1 {
		t.Fatalf("repeated GET etag changed: %q vs %q", etag1, etag2)
	}

	// 2. Mismatched If-Match returns 412 with code=etag_mismatch and does not mutate store.
	badPut := do(http.MethodPut, "/api/profiles/prof-etag/overrides", `{"preset":"long_conn"}`, `W/"00000000000000000000000000000000"`)
	var errBody struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	_ = json.NewDecoder(badPut.Body).Decode(&errBody)
	badPut.Body.Close()
	if badPut.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("mismatch PUT status = %d, want 412", badPut.StatusCode)
	}
	if errBody.Code != "etag_mismatch" || errBody.Error == "" {
		t.Fatalf("unexpected 412 body: %+v", errBody)
	}
	if badPut.Header.Get("ETag") != etag1 {
		t.Fatalf("412 ETag header = %q, want %q", badPut.Header.Get("ETag"), etag1)
	}

	// 3. Matching If-Match succeeds and rotates ETag.
	okPut := do(http.MethodPut, "/api/profiles/prof-etag/overrides", `{"preset":"long_conn"}`, etag1)
	var putResp1 UpdateProfileOverrideResponse
	if err := json.NewDecoder(okPut.Body).Decode(&putResp1); err != nil {
		t.Fatalf("decode okPut: %v", err)
	}
	okPut.Body.Close()
	if okPut.StatusCode != http.StatusOK {
		t.Fatalf("matching PUT status = %d, want 200", okPut.StatusCode)
	}
	etagAfter1 := okPut.Header.Get("ETag")
	if etagAfter1 == "" || etagAfter1 == etag1 {
		t.Fatalf("expected rotated ETag after PUT, got %q (prev %q)", etagAfter1, etag1)
	}
	if putResp1.Override.ETag != etagAfter1 || putResp1.Override.Preset != "long_conn" {
		t.Fatalf("unexpected PUT response: %+v", putResp1.Override)
	}

	// 4. Reusing stale etag1 now fails with 412.
	stalePut := do(http.MethodPut, "/api/profiles/prof-etag/overrides", `{"preset":"balanced"}`, etag1)
	stalePut.Body.Close()
	if stalePut.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("stale PUT status = %d, want 412", stalePut.StatusCode)
	}

	// 5. Wildcard If-Match: * succeeds.
	wildPut := do(http.MethodPut, "/api/profiles/prof-etag/overrides", `{"preset":"balanced"}`, "*")
	wildETag := wildPut.Header.Get("ETag")
	wildPut.Body.Close()
	if wildPut.StatusCode != http.StatusOK {
		t.Fatalf("wildcard PUT status = %d, want 200", wildPut.StatusCode)
	}

	// 6. Omitting If-Match continues to succeed.
	noHdrPut := do(http.MethodPut, "/api/profiles/prof-etag/overrides", `{"preset":"long_conn"}`, "")
	noHdrETag := noHdrPut.Header.Get("ETag")
	noHdrPut.Body.Close()
	if noHdrPut.StatusCode != http.StatusOK {
		t.Fatalf("no-header PUT status = %d, want 200", noHdrPut.StatusCode)
	}
	if noHdrETag == "" || noHdrETag == wildETag {
		t.Fatalf("expected fresh ETag after PUT without If-Match, got %q (prev %q)", noHdrETag, wildETag)
	}
}

func TestCompilePreviewSafeSummaryNoSecretLeak(t *testing.T) {
	st := newTestStore(t)
	cfgDir := t.TempDir()
	srv := NewServerWithDeps(Deps{
		Store:     st,
		ConfigDir: cfgDir,
		Options:   ServerOptions{AuthToken: "tok"},
	})
	srv.protectFn = func(b []byte) ([]byte, error) { return append([]byte(nil), b...), nil }
	srv.unprotectFn = func(b []byte) ([]byte, error) { return append([]byte(nil), b...), nil }

	var rulesBuf strings.Builder
	rulesBuf.WriteString("  - DOMAIN-SUFFIX,leak-check.example.com?token=secret-rule-token-9999,Proxy\n")
	for i := 0; i < 249; i++ {
		fmt.Fprintf(&rulesBuf, "  - DOMAIN,host-%03d.example.com,Proxy\n", i)
	}
	rulesBuf.WriteString("  - MATCH,Proxy\n")

	baseYAML := fmt.Sprintf(`mixed-port: 7890
dns:
  enable: true
sniffer:
  enable: true
proxies:
  - name: SecretNode
    type: vless
    server: secret-origin.example.com
    port: 443
    uuid: 12345678-1234-1234-1234-123456789abc
    password: ultra-secret-password-7777
proxy-groups:
  - name: Proxy
    type: select
    proxies:
      - SecretNode
      - DIRECT
rules:
%s`, rulesBuf.String())

	seedLocalProfile(t, srv, st, "prof-preview", "Preview Test", baseYAML)

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	doPreview := func(path, body string) (*http.Response, []byte) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, ts.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, raw
	}

	// Empty body defaults to saved override.
	r1, raw1 := doPreview("/api/profiles/prof-preview/compile-preview", "")
	if r1.StatusCode != http.StatusOK {
		t.Fatalf("preview empty body status = %d body=%s", r1.StatusCode, string(raw1))
	}
	var p1 CompilePreviewResponse
	if err := json.Unmarshal(raw1, &p1); err != nil {
		t.Fatalf("decode p1: %v", err)
	}
	if p1.RuleCount < 250 {
		t.Fatalf("rule_count = %d, want >= 250", p1.RuleCount)
	}
	if len(p1.RulesPreview) != 200 {
		t.Fatalf("len(rules_preview) = %d, want 200", len(p1.RulesPreview))
	}
	if p1.ProxyGroupCount < 1 {
		t.Fatalf("proxy_group_count = %d, want >= 1", p1.ProxyGroupCount)
	}
	if !p1.DNSEnabled || !p1.SnifferEnabled {
		t.Fatalf("expected dns_enabled=true & sniffer_enabled=true, got dns=%v sniffer=%v", p1.DNSEnabled, p1.SnifferEnabled)
	}
	if p1.Warnings == nil {
		t.Fatal("expected non-nil warnings slice")
	}

	// Draft override with custom_yaml containing a subscription URL & secret must NOT leak or persist.
	draftBody := `{"preset":"long_conn","patch_json":"{\"prepend_rules\":[\"DOMAIN,https://sub.example.com/sub/abcdef1234567890,DIRECT\"]}","custom_yaml":"# comment password=draft-secret-pw\n"}`
	r2, raw2 := doPreview("/api/profiles/prof-preview/compile-preview", draftBody)
	if r2.StatusCode != http.StatusOK {
		t.Fatalf("preview draft status = %d body=%s", r2.StatusCode, string(raw2))
	}
	for _, secret := range []string{
		"12345678-1234-1234-1234-123456789abc",
		"ultra-secret-password-7777",
		"secret-rule-token-9999",
		"abcdef1234567890",
		"draft-secret-pw",
		"secret-origin.example.com",
	} {
		if bytes.Contains(raw1, []byte(secret)) || bytes.Contains(raw2, []byte(secret)) {
			t.Fatalf("compile-preview leaked sensitive value %q", secret)
		}
	}

	// Verify saved override was NOT modified and no files were written to ConfigDir.
	if _, err := st.GetProfileOverride(context.Background(), "prof-preview"); err == nil {
		t.Fatal("compile-preview must not persist draft override to store")
	}
	entries, err := os.ReadDir(cfgDir)
	if err != nil {
		t.Fatalf("ReadDir(cfgDir): %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("compile-preview must not write files to config dir, found %d entries", len(entries))
	}

	// Validation errors.
	r3, _ := doPreview("/api/profiles/prof-preview/compile-preview", `{"preset":"bogus"}`)
	if r3.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid preset status = %d, want 400", r3.StatusCode)
	}
	r4, _ := doPreview("/api/profiles/prof-preview/compile-preview", `{"patch_json":"{bad"}`)
	if r4.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid patch_json status = %d, want 400", r4.StatusCode)
	}
	r5, _ := doPreview("/api/profiles/does-not-exist/compile-preview", `{}`)
	if r5.StatusCode != http.StatusNotFound {
		t.Fatalf("missing profile status = %d, want 404", r5.StatusCode)
	}
}

func TestProxyProvidersAndRefreshValidation(t *testing.T) {
	st := newTestStore(t)

	// Without Mihomo client both endpoints return 503.
	srvNoClient := NewServerWithDeps(Deps{
		Store:   st,
		Options: ServerOptions{AuthToken: "tok"},
	})
	tsNo := httptest.NewServer(srvNoClient.Handler())
	defer tsNo.Close()

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/providers/proxies"},
		{http.MethodPost, "/api/providers/proxies/alpha/refresh"},
	} {
		req, _ := http.NewRequest(tc.method, tsNo.URL+tc.path, nil)
		req.Header.Set("Authorization", "Bearer tok")
		if tc.method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("%s %s without client = %d, want 503", tc.method, tc.path, resp.StatusCode)
		}
	}

	var mu sync.Mutex
	var calls []string
	mockMihomo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/providers/proxies":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"providers": {
					"beta": {
						"name": "beta",
						"type": "Proxy",
						"vehicleType": "HTTP",
						"proxies": [{"name":"B1"},{"name":"B2"}],
						"updatedAt": "2026-12-25T10:00:00Z",
						"testUrl": "https://example.com/generate_204?token=secret-query"
					},
					"alpha": {
						"name": "alpha",
						"type": "Proxy",
						"vehicleType": "File",
						"proxies": [{"name":"A1"}],
						"updatedAt": "2026-12-25T09:00:00Z"
					}
				}
			}`))
		case r.Method == http.MethodPut && r.URL.Path == "/providers/proxies/alpha":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut && r.URL.Path == "/providers/proxies/boom":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"upstream failed"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockMihomo.Close()

	srv := NewServerWithDeps(Deps{
		Store:   st,
		Mihomo:  mihomo.NewClient(mockMihomo.URL, ""),
		Options: ServerOptions{AuthToken: "tok"},
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	doReq := func(method, path string) (*http.Response, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method, ts.URL+path, nil)
		req.Header.Set("Authorization", "Bearer tok")
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, raw
	}

	// GET /api/providers/proxies returns sorted list with redacted test_url.
	rList, rawList := doReq(http.MethodGet, "/api/providers/proxies")
	if rList.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/providers/proxies status = %d body=%s", rList.StatusCode, string(rawList))
	}
	if bytes.Contains(rawList, []byte("secret-query")) {
		t.Fatalf("GET /api/providers/proxies leaked testUrl query token: %s", string(rawList))
	}
	var listResp ProxyProvidersResponse
	if err := json.Unmarshal(rawList, &listResp); err != nil {
		t.Fatalf("decode listResp: %v", err)
	}
	if len(listResp.Providers) != 2 || listResp.Providers[0].Name != "alpha" || listResp.Providers[0].ProxyCount != 1 ||
		listResp.Providers[1].Name != "beta" || listResp.Providers[1].ProxyCount != 2 {
		t.Fatalf("unexpected providers list: %+v", listResp.Providers)
	}

	// Valid refresh.
	rOK, rawOK := doReq(http.MethodPost, "/api/providers/proxies/alpha/refresh")
	if rOK.StatusCode != http.StatusOK {
		t.Fatalf("refresh alpha status = %d body=%s", rOK.StatusCode, string(rawOK))
	}
	var refResp RefreshProxyProviderResponse
	_ = json.Unmarshal(rawOK, &refResp)
	if !refResp.OK || refResp.Name != "alpha" {
		t.Fatalf("unexpected refresh response: %+v", refResp)
	}

	// Invalid names rejected with 400.
	for _, badPath := range []string{
		"/api/providers/proxies/a..b/refresh",
		"/api/providers/proxies/%20/refresh",
		"/api/providers/proxies/a%5Cb/refresh",
		"/api/providers/proxies/a%07b/refresh",
	} {
		rBad, _ := doReq(http.MethodPost, badPath)
		if rBad.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400", badPath, rBad.StatusCode)
		}
	}

	// Upstream error maps to 502.
	rBoom, _ := doReq(http.MethodPost, "/api/providers/proxies/boom/refresh")
	if rBoom.StatusCode != http.StatusBadGateway {
		t.Fatalf("refresh boom status = %d, want 502", rBoom.StatusCode)
	}

	mu.Lock()
	joined := strings.Join(calls, ",")
	mu.Unlock()
	for _, want := range []string{"GET /providers/proxies", "PUT /providers/proxies/alpha"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected upstream call %q in %q", want, joined)
		}
	}
}
