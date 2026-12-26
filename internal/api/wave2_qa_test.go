package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"starline/internal/cfgcheck"
	"starline/internal/config"
	"starline/internal/mihomo"
)

func TestConfigCheckCooldown429EnvelopeAndRetryAfter(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "repo.yaml")
	if err := os.WriteFile(cfgPath, []byte("mixed-port: 7897\nproxies: []\nrules:\n  - MATCH,DIRECT\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	checker := cfgcheck.NewChecker(config.Config{RepoConfigPath: cfgPath}, nil)
	srv := NewServerWithDeps(Deps{
		Checker: checker,
		Options: ServerOptions{AuthToken: "tok"},
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// First check populates the cooldown cache.
	r1, _ := doAuthJSON(t, ts, "tok", http.MethodPost, "/api/config/check", map[string]any{})
	if r1.StatusCode != http.StatusOK {
		t.Fatalf("first POST /api/config/check: status=%d, want 200", r1.StatusCode)
	}

	// Second immediate check hits 429 with Retry-After and structured {error, code}.
	r2, raw2 := doAuthJSON(t, ts, "tok", http.MethodPost, "/api/config/check", map[string]any{})
	if r2.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second POST /api/config/check: status=%d body=%s, want 429", r2.StatusCode, raw2)
	}
	retryAfter := r2.Header.Get("Retry-After")
	n, err := strconv.Atoi(retryAfter)
	if err != nil || n < 1 {
		t.Fatalf("expected positive integer Retry-After header, got %q (err=%v)", retryAfter, err)
	}
	var env map[string]any
	if err := json.Unmarshal(raw2, &env); err != nil {
		t.Fatalf("decode 429 body %s: %v", raw2, err)
	}
	if env["code"] != "cooldown" || strings.TrimSpace(toStr(env["error"])) == "" {
		t.Fatalf("expected {code:\"cooldown\", error:\"...\"}; got %+v", env)
	}
}

func TestConfigPublishErrorEnvelopes(t *testing.T) {
	// 1. Nil checker -> 503.
	srvNil := NewServerWithDeps(Deps{Options: ServerOptions{AuthToken: "tok"}})
	tsNil := httptest.NewServer(srvNil.Handler())
	defer tsNil.Close()
	r503, raw503 := doAuthJSON(t, tsNil, "tok", http.MethodPost, "/api/config/publish", map[string]any{"confirm": "publish"})
	if r503.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("nil checker publish: status=%d body=%s, want 503", r503.StatusCode, raw503)
	}

	// 2. Missing confirm="publish" -> 400.
	checker := cfgcheck.NewChecker(config.Config{}, nil)
	srv := NewServerWithDeps(Deps{
		Checker: checker,
		Options: ServerOptions{AuthToken: "tok"},
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	r400, raw400 := doAuthJSON(t, ts, "tok", http.MethodPost, "/api/config/publish", map[string]any{"confirm": "nope"})
	if r400.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad confirm publish: status=%d body=%s, want 400", r400.StatusCode, raw400)
	}

	// 3. No deploy script configured -> 501 with structured {error, code:"unsupported", error_summary}.
	r501, raw501 := doAuthJSON(t, ts, "tok", http.MethodPost, "/api/config/publish", map[string]any{"confirm": "publish"})
	if r501.StatusCode != http.StatusNotImplemented {
		t.Fatalf("no deploy script publish: status=%d body=%s, want 501", r501.StatusCode, raw501)
	}
	var env501 map[string]any
	if err := json.Unmarshal(raw501, &env501); err != nil {
		t.Fatalf("decode 501 body %s: %v", raw501, err)
	}
	if env501["code"] != "unsupported" || strings.TrimSpace(toStr(env501["error"])) == "" || strings.TrimSpace(toStr(env501["error_summary"])) == "" {
		t.Fatalf("expected structured unsupported envelope, got %+v", env501)
	}
}

func TestCacheFlushBoundaries(t *testing.T) {
	// 1. Nil Mihomo client -> 503.
	srvNoCore := NewServerWithDeps(Deps{Options: ServerOptions{AuthToken: "tok"}})
	tsNoCore := httptest.NewServer(srvNoCore.Handler())
	defer tsNoCore.Close()
	r503, _ := doAuthJSON(t, tsNoCore, "tok", http.MethodPost, "/api/cache/flush", map[string]any{"target": "dns"})
	if r503.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("nil mihomo flush: status=%d, want 503", r503.StatusCode)
	}

	// 2. Partial upstream failure (dns ok, fakeip 500) -> 502 with partial flushed=["dns"].
	mockMihomo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/cache/dns/flush":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/cache/fakeip/flush":
			http.Error(w, "fakeip flush boom", http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockMihomo.Close()

	srv := NewServerWithDeps(Deps{
		Mihomo:  mihomo.NewClient(mockMihomo.URL, ""),
		Options: ServerOptions{AuthToken: "tok"},
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Empty body defaults to target="all" -> 502 with partial success.
	rPartial, rawPartial := doAuthJSON(t, ts, "tok", http.MethodPost, "/api/cache/flush", nil)
	if rPartial.StatusCode != http.StatusBadGateway {
		t.Fatalf("partial flush: status=%d body=%s, want 502", rPartial.StatusCode, rawPartial)
	}
	var partial FlushCacheResponse
	if err := json.Unmarshal(rawPartial, &partial); err != nil {
		t.Fatalf("decode partial flush: %v", err)
	}
	if partial.OK || partial.Target != "all" || len(partial.Flushed) != 1 || partial.Flushed[0] != "dns" || !strings.Contains(partial.Error, "fakeip") {
		t.Fatalf("unexpected partial flush payload: %+v", partial)
	}

	// Case-insensitive whitespace-padded dns target -> 200.
	rDNS, rawDNS := doAuthJSON(t, ts, "tok", http.MethodPost, "/api/cache/flush", map[string]any{"target": "  DNS "})
	if rDNS.StatusCode != http.StatusOK {
		t.Fatalf("dns flush: status=%d body=%s, want 200", rDNS.StatusCode, rawDNS)
	}

	// Unknown JSON field -> 400.
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/cache/flush", strings.NewReader(`{"target":"dns","extra":1}`))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	rUnknown, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rUnknown.Body.Close()
	if rUnknown.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown field flush: status=%d, want 400", rUnknown.StatusCode)
	}

	// Malformed JSON -> 400.
	reqBad, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/cache/flush", strings.NewReader(`{bad`))
	reqBad.Header.Set("Authorization", "Bearer tok")
	reqBad.Header.Set("Content-Type", "application/json")
	rBad, err := http.DefaultClient.Do(reqBad)
	if err != nil {
		t.Fatal(err)
	}
	rBad.Body.Close()
	if rBad.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed json flush: status=%d, want 400", rBad.StatusCode)
	}
}

func toStr(v any) string {
	s, _ := v.(string)
	return s
}
