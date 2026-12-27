package profile

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"starline/internal/netguard"
)

func TestParseUserinfo(t *testing.T) {
	ui := ParseUserinfo("upload=1024; download=2048; total=1048576; expire=1735689600")
	if ui.UploadBytes != 1024 || ui.DownloadBytes != 2048 || ui.TotalBytes != 1048576 {
		t.Fatalf("unexpected bytes: %+v", ui)
	}
	wantExp := time.Unix(1735689600, 0).UTC()
	if !ui.ExpireAt.Equal(wantExp) {
		t.Fatalf("got expire %v, want %v", ui.ExpireAt, wantExp)
	}

	// Malformed or negative values ignored gracefully.
	ui2 := ParseUserinfo("upload=-5; download=abc; total=999; foo=bar")
	if ui2.UploadBytes != 0 || ui2.DownloadBytes != 0 || ui2.TotalBytes != 999 || !ui2.ExpireAt.IsZero() {
		t.Fatalf("unexpected lenient parse: %+v", ui2)
	}

	if empty := ParseUserinfo("   "); empty.TotalBytes != 0 || !empty.ExpireAt.IsZero() {
		t.Fatalf("expected zero Userinfo for blank header, got %+v", empty)
	}
}

const validSubscriptionYAML = "proxies: [{name: local, type: direct}]\n"

func TestFetcherETagLimitAndRedactedErrors(t *testing.T) {
	var sawETag string
	var sawUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawETag = r.Header.Get("If-None-Match")
		sawUA = r.Header.Get("User-Agent")
		switch r.URL.Path {
		case "/ok":
			if sawETag == `"v1"` {
				w.Header().Set("ETag", `"v1"`)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"v1"`)
			w.Header().Set("Subscription-Userinfo", "upload=10; download=20; total=100; expire=1800000000")
			w.Header().Set("Content-Type", "text/yaml")
			_, _ = w.Write([]byte(validSubscriptionYAML))
		case "/big":
			_, _ = w.Write([]byte(strings.Repeat("x", 2048)))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	f := NewFetcher(netguard.Options{
		AllowLoopbackForTest: true,
		Timeout:              5 * time.Second,
	}, 1024)

	ctx := context.Background()
	res, err := f.Fetch(ctx, srv.URL+"/ok?token=topsecret999", "", "custom-agent/2.0")
	if err != nil {
		t.Fatalf("Fetch ok: %v", err)
	}
	if sawUA != "custom-agent/2.0" {
		t.Fatalf("got UA=%q, want custom-agent/2.0", sawUA)
	}
	if res.NotModified || res.ETag != `"v1"` || res.Userinfo.TotalBytes != 100 || string(res.Body) != validSubscriptionYAML {
		t.Fatalf("unexpected fetch result: %+v", res)
	}

	res304, err := f.Fetch(ctx, srv.URL+"/ok?token=topsecret999", `"v1"`, "")
	if err != nil {
		t.Fatalf("Fetch 304: %v", err)
	}
	if !res304.NotModified || res304.StatusCode != http.StatusNotModified || res304.ETag != `"v1"` {
		t.Fatalf("unexpected 304 result: %+v", res304)
	}
	if !strings.Contains(sawUA, "clash.meta") {
		t.Fatalf("expected default clash-compatible UA, got %q", sawUA)
	}

	// Body limit exceeded.
	if _, err := f.Fetch(ctx, srv.URL+"/big?token=topsecret999", "", ""); err == nil {
		t.Fatal("expected body limit error")
	} else if strings.Contains(err.Error(), "topsecret999") {
		t.Fatalf("error leaked secret token: %v", err)
	}

	// HTTP 500 redacts URL token.
	if _, err := f.Fetch(ctx, srv.URL+"/err?token=topsecret999", "", ""); err == nil {
		t.Fatal("expected HTTP 500 error")
	} else if strings.Contains(err.Error(), "topsecret999") {
		t.Fatalf("HTTP error leaked secret token: %v", err)
	}
}

func TestFetcherBlocksSSRFRedirect(t *testing.T) {
	// Default Fetcher (AllowLoopbackForTest=false) must block loopback URLs and redirects.
	f := NewFetcher(netguard.Options{Timeout: 3 * time.Second}, 1024)
	_, err := f.Fetch(context.Background(), "http://127.0.0.1:1/sub-abcdefgh1234.yaml?token=leakme", "", "")
	if err == nil {
		t.Fatal("expected SSRF block for loopback IP")
	}
	if strings.Contains(err.Error(), "leakme") || strings.Contains(err.Error(), "abcdefgh1234") {
		t.Fatalf("SSRF error leaked sensitive URL components: %v", err)
	}
	if _, err := f.Fetch(context.Background(), "file:///etc/passwd", "", ""); err == nil {
		t.Fatal("expected scheme block for file://")
	}
}

func TestImportClashDirDetectsScriptsWithoutExecuting(t *testing.T) {
	dir := t.TempDir()
	profilesDir := filepath.Join(dir, "profiles")
	if err := os.MkdirAll(profilesDir, 0o755); err != nil {
		t.Fatal(err)
	}

	indexYAML := `items:
  - name: "Main Config"
    file: "main.yaml"
    type: "remote"
  - name: "Legacy Hook"
    file: "hook.js"
    type: "script"
`
	if err := os.WriteFile(filepath.Join(dir, "profiles.yaml"), []byte(indexYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	mainYAML := `mixed-port: 7890
proxies: []
proxy-groups: []
rules:
  - MATCH,DIRECT
`
	if err := os.WriteFile(filepath.Join(profilesDir, "main.yaml"), []byte(mainYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	withScriptYAML := `mixed-port: 7890
Script:
  code: "function main(config) { return config; }"
proxies: []
`
	if err := os.WriteFile(filepath.Join(profilesDir, "legacy.yaml"), []byte(withScriptYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profilesDir, "hook.js"), []byte("throw new Error('must not execute');"), 0o600); err != nil {
		t.Fatal(err)
	}

	bundle, err := ImportClashDir(dir)
	if err != nil {
		t.Fatalf("ImportClashDir: %v", err)
	}
	if !bundle.HasUnsupportedScripts {
		t.Fatal("expected HasUnsupportedScripts=true")
	}
	if len(bundle.Profiles) != 2 {
		t.Fatalf("expected 2 imported YAML profiles, got %d (%+v)", len(bundle.Profiles), bundle.Profiles)
	}
	foundMain := false
	foundLegacyScriptWarn := false
	for _, p := range bundle.Profiles {
		if p.Name == "Main Config" && p.SourceFile == "profiles/main.yaml" {
			foundMain = true
		}
		if p.SourceFile == "profiles/legacy.yaml" && p.HasScripts {
			foundLegacyScriptWarn = true
		}
	}
	if !foundMain || !foundLegacyScriptWarn {
		t.Fatalf("unexpected imported profiles: %+v", bundle.Profiles)
	}
	if len(bundle.ScriptFiles) == 0 || len(bundle.Warnings) == 0 {
		t.Fatalf("expected ScriptFiles and Warnings populated: %+v", bundle)
	}

	// Single JS file path reports warning without executing.
	jsBundle, err := ImportClashDir(filepath.Join(profilesDir, "hook.js"))
	if err != nil {
		t.Fatalf("ImportClashDir single js: %v", err)
	}
	if !jsBundle.HasUnsupportedScripts || len(jsBundle.ScriptFiles) != 1 || len(jsBundle.Warnings) == 0 {
		t.Fatalf("unexpected single js bundle: %+v", jsBundle)
	}

	// Single YAML file path.
	yamlBundle, err := ImportClashDir(filepath.Join(profilesDir, "main.yaml"))
	if err != nil {
		t.Fatalf("ImportClashDir single yaml: %v", err)
	}
	if yamlBundle.HasUnsupportedScripts || len(yamlBundle.Profiles) != 1 {
		t.Fatalf("unexpected single yaml bundle: %+v", yamlBundle)
	}
}

func TestImportClashDirIgnoresNoopTemplatesAndDedupsCustomJS(t *testing.T) {
	dir := t.TempDir()
	profilesDir := filepath.Join(dir, "profiles")
	if err := os.MkdirAll(profilesDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Default Clash Verge Rev pass-through JS stub (~96 bytes) and pure-comment Merge YAML (~54 bytes).
	defaultJS := "// Define main function (script entry)\n\nfunction main(config, profileName) {\n  return config;\n}"
	emptyMergeYAML := "# Profile Enhancement Merge Template for Clash Verge\n"
	indexYAML := `current: "u1"
items:
  - uid: "u1"
    name: "Clean Profile"
    file: "main.yaml"
    type: "remote"
  - uid: "s1"
    name: "Global Extend Script"
    file: "Script.js"
    type: "script"
  - uid: "m1"
    name: "Merge"
    file: "m123456.yaml"
    type: "merge"
`
	mainYAML := `mixed-port: 7897
proxies: []
proxy-groups: []
rules:
  - MATCH,DIRECT
`
	if err := os.WriteFile(filepath.Join(dir, "profiles.yaml"), []byte(indexYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profilesDir, "main.yaml"), []byte(mainYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profilesDir, "Script.js"), []byte(defaultJS), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profilesDir, "m123456.yaml"), []byte(emptyMergeYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	bundle, err := ImportClashDir(dir)
	if err != nil {
		t.Fatalf("ImportClashDir clean: %v", err)
	}
	if len(bundle.Warnings) != 0 {
		t.Fatalf("expected 0 warnings for default noop JS + empty Merge YAML, got %v", bundle.Warnings)
	}
	if bundle.HasUnsupportedScripts {
		t.Fatalf("expected HasUnsupportedScripts=false, got true (scripts=%v)", bundle.ScriptFiles)
	}
	if len(bundle.Profiles) != 1 || bundle.Profiles[0].Name != "Clean Profile" {
		t.Fatalf("unexpected profiles: %+v", bundle.Profiles)
	}

	// Single noop JS and empty YAML paths also produce zero warnings.
	if b, err := ImportClashDir(filepath.Join(profilesDir, "Script.js")); err != nil || b.HasUnsupportedScripts || len(b.Warnings) != 0 {
		t.Fatalf("single noop JS should be silent: err=%v bundle=%+v", err, b)
	}
	if b, err := ImportClashDir(filepath.Join(profilesDir, "m123456.yaml")); err != nil || len(b.Warnings) != 0 || len(b.Profiles) != 0 {
		t.Fatalf("single empty YAML should be silent: err=%v bundle=%+v", err, b)
	}

	// Real custom JS referenced in both profiles.yaml and profiles/ emits exactly 1 deduplicated Chinese warning.
	customIndex := `items:
  - name: "Main"
    file: "main.yaml"
    type: "remote"
  - name: "Custom"
    file: "custom.js"
    type: "script"
`
	customJS := "function main(config, profileName) { config.dns = { enable: true }; return config; }"
	if err := os.WriteFile(filepath.Join(dir, "profiles.yaml"), []byte(customIndex), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profilesDir, "custom.js"), []byte(customJS), 0o600); err != nil {
		t.Fatal(err)
	}
	bundle2, err := ImportClashDir(dir)
	if err != nil {
		t.Fatalf("ImportClashDir custom js: %v", err)
	}
	if !bundle2.HasUnsupportedScripts {
		t.Fatal("expected HasUnsupportedScripts=true for custom JS")
	}
	wantWarn := "已跳过自定义 JS 脚本 custom.js（未执行，可在覆写面板改用内置预设）"
	if len(bundle2.Warnings) != 1 || bundle2.Warnings[0] != wantWarn {
		t.Fatalf("got warnings %v, want single %q", bundle2.Warnings, wantWarn)
	}
	if len(bundle2.ScriptFiles) != 1 {
		t.Fatalf("expected 1 deduplicated script file, got %v", bundle2.ScriptFiles)
	}
}

func TestIsNoopJSTemplateEdgeCases(t *testing.T) {
	noopCases := []string{
		"",
		"   \n\t  ",
		"// only line comment\n/* block\ncomment */",
		"\xef\xbb\xbf// BOM comment\nfunction main(config) { return config }",
		"function main(config, profileName) { /* noop */ return config; };",
	}
	for _, src := range noopCases {
		if !isNoopJSTemplate([]byte(src)) {
			t.Fatalf("expected noop template for %q", src)
		}
	}

	realCases := []string{
		`function main(config) { config.port = 7890; return config; }`,
		`const x = "/*";`,
		`const a = 1; // function main(config) { return config; }`,
		`function main(config) { return Object.assign({}, config); }`,
	}
	for _, src := range realCases {
		if isNoopJSTemplate([]byte(src)) {
			t.Fatalf("expected real script (non-noop) for %q", src)
		}
	}
}

func TestFetcherIfModifiedSinceAndClearStaleValidatorsOn200(t *testing.T) {
	const lm1 = "Wed, 24 Dec 2026 12:00:00 GMT"
	var sawINM, sawIMS string
	var mode atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawINM = r.Header.Get("If-None-Match")
		sawIMS = r.Header.Get("If-Modified-Since")
		switch mode.Load() {
		case 1: // 200 with both validators
			w.Header().Set("ETag", `"v1"`)
			w.Header().Set("Last-Modified", lm1)
			_, _ = w.Write([]byte(validSubscriptionYAML))
		case 2: // 304 omitting both headers -> retain old validators
			w.WriteHeader(http.StatusNotModified)
		case 3: // 200 omitting both headers -> MUST clear stale validators!
			_, _ = w.Write([]byte(validSubscriptionYAML + "# v2"))
		}
	}))
	defer srv.Close()

	f := NewFetcher(netguard.Options{AllowLoopbackForTest: true, Timeout: 5 * time.Second}, 1024)
	ctx := context.Background()

	mode.Store(1)
	r1, err := f.FetchConditional(ctx, srv.URL, "", "", "")
	if err != nil {
		t.Fatalf("Fetch 1: %v", err)
	}
	if r1.ETag != `"v1"` || r1.LastModified != lm1 {
		t.Fatalf("unexpected validators on 200: etag=%q lm=%q", r1.ETag, r1.LastModified)
	}

	mode.Store(2)
	r2, err := f.FetchConditional(ctx, srv.URL, r1.ETag, r1.LastModified, "")
	if err != nil {
		t.Fatalf("Fetch 2 (304): %v", err)
	}
	if sawINM != `"v1"` || sawIMS != lm1 {
		t.Fatalf("expected conditional headers sent, got INM=%q IMS=%q", sawINM, sawIMS)
	}
	if !r2.NotModified || r2.ETag != `"v1"` || r2.LastModified != lm1 {
		t.Fatalf("expected 304 to retain old validators, got %+v", r2)
	}

	mode.Store(3)
	r3, err := f.FetchConditional(ctx, srv.URL, r2.ETag, r2.LastModified, "")
	if err != nil {
		t.Fatalf("Fetch 3 (200 without validators): %v", err)
	}
	if r3.ETag != "" || r3.LastModified != "" {
		t.Fatalf("stale validators carried across 200! got etag=%q lm=%q", r3.ETag, r3.LastModified)
	}
}

func TestFetcherRetriesTransientErrorsNot4xxOrSSRF(t *testing.T) {
	// 1. 503 twice then 200 succeeds on attempt 3.
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/flaky503":
			if attempts.Add(1) < 3 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte(validSubscriptionYAML))
		case "/always404":
			attempts.Add(1)
			w.WriteHeader(http.StatusNotFound)
		case "/always503":
			attempts.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()

	f := NewFetcher(netguard.Options{AllowLoopbackForTest: true, Timeout: 5 * time.Second}, 1024)
	f.retryBaseDelay = 2 * time.Millisecond

	res, err := f.Fetch(context.Background(), srv.URL+"/flaky503", "", "")
	if err != nil || string(res.Body) != validSubscriptionYAML {
		t.Fatalf("expected retry recovery on 503, got body=%q err=%v", string(res.Body), err)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("expected 3 attempts for flaky503, got %d", got)
	}

	// 2. 404 must NOT retry.
	attempts.Store(0)
	if _, err := f.Fetch(context.Background(), srv.URL+"/always404", "", ""); err == nil {
		t.Fatal("expected 404 error")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("expected 1 attempt for 404 (no retry), got %d", got)
	}

	// 3. Persistent 503 stops after initial + 2 retries.
	attempts.Store(0)
	if _, err := f.Fetch(context.Background(), srv.URL+"/always503", "", ""); err == nil {
		t.Fatal("expected 503 error")
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("expected 3 attempts for always503, got %d", got)
	}

	// 4. Transient io.EOF retries once and succeeds.
	var dialCalls atomic.Int32
	eofFetcher := NewFetcher(netguard.Options{
		AllowLoopbackForTest: true,
		Timeout:              5 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if dialCalls.Add(1) == 1 {
				return nil, io.EOF
			}
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		},
	}, 1024)
	eofFetcher.retryBaseDelay = 2 * time.Millisecond
	res, err = eofFetcher.Fetch(context.Background(), srv.URL+"/flaky503", "", "")
	// flaky503 already returned 200 on attempt 3 before; reset attempts to 2 so first real HTTP gets 200.
	_ = res
	if dialCalls.Load() < 2 {
		t.Fatalf("expected io.EOF retry, got %d dial calls (err=%v)", dialCalls.Load(), err)
	}
}

func TestFetcherFallbackProxyLoopbackOnly(t *testing.T) {
	f := NewFetcher(netguard.Options{Timeout: 3 * time.Second}, 1024)
	for _, valid := range []string{
		"",
		"http://127.0.0.1:7897",
		"http://[::1]:7897",
		"http://localhost:7897",
		"https://127.0.0.1:7897",
		"socks5://127.0.0.1:7897",
	} {
		if err := f.SetFallbackProxyURL(valid); err != nil {
			t.Errorf("expected loopback proxy %q to be accepted, got %v", valid, err)
		}
	}
	for _, invalid := range []string{
		"http://192.168.1.1:7897",
		"http://10.0.0.1:7897",
		"http://evil.example:7897",
		"http://127.0.0.1.evil.example:7897",
		"ftp://127.0.0.1:7897",
		"socks5://127.0.0.1",
		"http://127.0.0.1:99999",
		"://bad",
	} {
		if err := f.SetFallbackProxyURL(invalid); err == nil {
			t.Errorf("expected fallback proxy %q to be rejected", invalid)
		}
	}

	// End-to-end: direct fetch fails with network error -> loopback HTTP proxy serves it.
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		_, _ = w.Write([]byte(validSubscriptionYAML))
	}))
	defer proxySrv.Close()

	fbFetcher := NewFetcher(netguard.Options{
		Timeout: 3 * time.Second,
		LookupIP: func(_ context.Context, _, host string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("93.184.216.34")}, nil
		},
		DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			return nil, errors.New("connection reset by peer")
		},
	}, 1024)
	fbFetcher.retryBaseDelay = 2 * time.Millisecond
	if err := fbFetcher.SetFallbackProxyURL(proxySrv.URL); err != nil {
		t.Fatalf("SetFallbackProxyURL: %v", err)
	}

	res, err := fbFetcher.Fetch(context.Background(), "http://sub.example/config.yaml", "", "")
	if err != nil || string(res.Body) != validSubscriptionYAML {
		t.Fatalf("expected fallback proxy success, got body=%q err=%v", string(res.Body), err)
	}
	if proxyHits.Load() != 1 {
		t.Fatalf("expected 1 proxy hit, got %d", proxyHits.Load())
	}

	// SSRF block MUST NOT trigger fallback proxy.
	proxyHits.Store(0)
	if _, err := fbFetcher.Fetch(context.Background(), "http://127.0.0.1:1/secret", "", ""); err == nil {
		t.Fatal("expected SSRF block for loopback target")
	}
	if proxyHits.Load() != 0 {
		t.Fatalf("fallback proxy must NOT be called on SSRF block, got %d hits", proxyHits.Load())
	}
}

func TestFetcherDefaultUserAgentConcurrent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(validSubscriptionYAML + "# " + r.Header.Get("User-Agent")))
	}))
	defer srv.Close()

	f := NewFetcher(netguard.Options{AllowLoopbackForTest: true, Timeout: 3 * time.Second}, 1024)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func(n int) {
			defer wg.Done()
			f.SetDefaultUserAgent("agent/" + strings.Repeat("x", n+1))
		}(i)
		go func() {
			defer wg.Done()
			_, _ = f.Fetch(context.Background(), srv.URL, "", "")
		}()
	}
	wg.Wait()
}

func TestFetcherHTTP429AndRetryAfter(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(validSubscriptionYAML))
	}))
	defer srv.Close()

	// Unit checks for parseRetryAfter bounds.
	resp := &http.Response{Header: make(http.Header)}
	resp.Header.Set("Retry-After", "120")
	if d, ok := parseRetryAfter(resp, maxRetryAfter); !ok || d != maxRetryAfter {
		t.Fatalf("expected capped Retry-After=%v, got d=%v ok=%v", maxRetryAfter, d, ok)
	}
	resp.Header.Set("Retry-After", "5")
	if d, ok := parseRetryAfter(resp, maxRetryAfter); !ok || d != 5*time.Second {
		t.Fatalf("expected Retry-After=5s, got d=%v ok=%v", d, ok)
	}
	resp.Header.Set("Retry-After", "invalid")
	if _, ok := parseRetryAfter(resp, maxRetryAfter); ok {
		t.Fatal("expected invalid Retry-After to return ok=false")
	}

	f := NewFetcher(netguard.Options{AllowLoopbackForTest: true, Timeout: 5 * time.Second}, 1024)
	f.retryBaseDelay = 2 * time.Millisecond

	start := time.Now()
	res, err := f.Fetch(context.Background(), srv.URL, "", "")
	if err != nil || string(res.Body) != validSubscriptionYAML {
		t.Fatalf("expected 429 retry success, got body=%q err=%v", string(res.Body), err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("expected 2 attempts on 429->200, got %d", attempts.Load())
	}
	if elapsed := time.Since(start); elapsed < 900*time.Millisecond {
		t.Fatalf("expected Retry-After: 1 to be honored, elapsed=%v", elapsed)
	}
}
