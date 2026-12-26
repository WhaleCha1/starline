package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSecurityWave1SessionCSRFSeparationAndHeaders(t *testing.T) {
	distDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(distDir, "index.html"), []byte("<!doctype html><html><body>ok</body></html>"), 0o600); err != nil {
		t.Fatalf("write index.html: %v", err)
	}
	srv, ts, _, _ := newAuthTestServer(t, ServerOptions{}, distDir)

	idxRes, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	idxRes.Body.Close()

	// Baseline security headers & CSP on HTML responses.
	if got := idxRes.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := idxRes.Header.Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("X-Frame-Options = %q, want DENY", got)
	}
	if got := idxRes.Header.Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("Referrer-Policy = %q, want no-referrer", got)
	}
	if got := idxRes.Header.Get("Content-Security-Policy"); !strings.Contains(got, "frame-ancestors 'none'") || !strings.Contains(got, "script-src 'self'") {
		t.Errorf("unexpected Content-Security-Policy: %q", got)
	}

	var sid *http.Cookie
	for _, c := range idxRes.Cookies() {
		if c.Name == sessionCookieName {
			sid = c
		}
	}
	if sid == nil || !sid.HttpOnly || sid.SameSite != http.SameSiteStrictMode {
		t.Fatalf("missing or insecure session cookie: %+v", sid)
	}

	// /api/session returns derived CSRF token that MUST NOT equal the HttpOnly cookie value.
	sessReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/session", nil)
	sessReq.AddCookie(sid)
	sessRes, err := http.DefaultClient.Do(sessReq)
	if err != nil {
		t.Fatalf("GET /api/session: %v", err)
	}
	var sess SessionResponse
	if err := json.NewDecoder(sessRes.Body).Decode(&sess); err != nil {
		t.Fatalf("decode /api/session: %v", err)
	}
	sessRes.Body.Close()
	if sess.CSRFToken == "" || sess.CSRFToken == sid.Value {
		t.Fatalf("derived CSRF token must be non-empty and distinct from session cookie")
	}
	if sessRes.Header.Get("X-Content-Type-Options") != "nosniff" || sessRes.Header.Get("X-Frame-Options") != "DENY" {
		t.Fatalf("API responses must include nosniff and X-Frame-Options: DENY")
	}

	// Sending the raw session cookie in X-Starline-CSRF must be rejected (403).
	rawCookieCSRFReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/system/cleanup", strings.NewReader("{}"))
	rawCookieCSRFReq.AddCookie(sid)
	rawCookieCSRFReq.Header.Set("Content-Type", "application/json")
	rawCookieCSRFReq.Header.Set(csrfHeaderName, sid.Value)
	rawRes, err := http.DefaultClient.Do(rawCookieCSRFReq)
	if err != nil {
		t.Fatalf("raw cookie CSRF POST: %v", err)
	}
	rawRes.Body.Close()
	if rawRes.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when raw session cookie sent as CSRF header, got %d", rawRes.StatusCode)
	}

	// Sending the derived CSRF token as the session cookie must be rejected (401).
	derivedAsCookieReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/overview", nil)
	derivedAsCookieReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess.CSRFToken})
	derivedRes, err := http.DefaultClient.Do(derivedAsCookieReq)
	if err != nil {
		t.Fatalf("derived token as cookie GET: %v", err)
	}
	derivedRes.Body.Close()
	if derivedRes.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 when derived CSRF token sent as session cookie, got %d", derivedRes.StatusCode)
	}

	// Proper pair (starline_sid cookie + derived X-Starline-CSRF) succeeds.
	okReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/system/cleanup", strings.NewReader("{}"))
	okReq.AddCookie(sid)
	okReq.Header.Set("Content-Type", "application/json")
	okReq.Header.Set(csrfHeaderName, sess.CSRFToken)
	okRes, err := http.DefaultClient.Do(okReq)
	if err != nil {
		t.Fatalf("valid cookie+derived CSRF POST: %v", err)
	}
	okRes.Body.Close()
	if okRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for valid cookie+derived CSRF, got %d", okRes.StatusCode)
	}

	// Ensure unused var check stays clean and server derived helper matches /api/session.
	if srv.csrfHeaderValue() != sess.CSRFToken {
		t.Fatalf("server csrfHeaderValue mismatch")
	}
}

func TestSecurityWave1IsAllowedHostIPv6(t *testing.T) {
	for _, allowed := range []string{
		"127.0.0.1:8080",
		"127.0.0.2:9099",
		"localhost:8080",
		"LOCALHOST:1",
		"[::1]:8080",
		"[::1]:65535",
	} {
		if !isAllowedHost(allowed) {
			t.Errorf("isAllowedHost(%q) = false, want true", allowed)
		}
	}
	for _, blocked := range []string{
		"",
		"127.0.0.1",
		"127.0.0.1:0",
		"127.0.0.1:65536",
		"[::1]:0",
		"[::1%eth0]:8080",
		"[::ffff:127.0.0.1]:8080",
		"evil.example:8080",
		"192.168.1.1:8080",
		"[fe80::1]:8080",
	} {
		if isAllowedHost(blocked) {
			t.Errorf("isAllowedHost(%q) = true, want false", blocked)
		}
	}
}

func TestSecurityWave1CustomCSSAndAssetGuards(t *testing.T) {
	srv, ts, _, _, token := newP2ATestEnv(t)

	// Allowed local asset and SVG fragment references still pass.
	for _, okCSS := range []string{
		`.a { background: url("/api/theme/assets/bg.png"); }`,
		`.b { filter: url(#glass-blur); }`,
		`/* https://example.com in comment */ :root { --ok: 1; }`,
	} {
		resp, raw := doBearerRaw(t, ts, token, http.MethodPut, "/api/theme/custom.css", "text/css", []byte(okCSS))
		if resp.StatusCode != http.StatusOK {
			t.Errorf("expected 200 for valid CSS %q, got %d (%s)", okCSS, resp.StatusCode, raw)
		}
	}

	// External url() and image-set() targets must be rejected (400).
	for _, badCSS := range []string{
		`.a { background-image: url(https://evil.test/track.png); }`,
		`.a { background-image: url("//evil.test/track.png"); }`,
		`@font-face { font-family: X; src: url("https://evil.test/x.woff2"); }`,
		`.a { background-image: url(\68 ttps://evil.test/track.png); }`,
		`.a { background-image: u/*x*/rl(https://evil.test/track.png); }`,
		`.a { background-image: url("/api/theme/assets/../secret.png"); }`,
		`.a { background-image: url("/api/health"); }`,
		`.a { background-image: image-set("https://evil.test/a.png" 1x); }`,
		`.a { background-image: image-set(url(/api/theme/assets/ok.png) 1x, "https://evil.com/leak.png" 2x); }`,
		`.a { background-image: image-set("/api/session" 1x); }`,
		`.a { background-image: -webkit-image-set(url(/api/theme/assets/ok.png) 1x, "/api/health" 2x); }`,
	} {
		resp, raw := doBearerRaw(t, ts, token, http.MethodPut, "/api/theme/custom.css", "text/css", []byte(badCSS))
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("expected 400 for dangerous CSS %q, got %d (%s)", badCSS, resp.StatusCode, raw)
		}
	}

	// Valid multi-candidate image-set() using local theme assets passes.
	okImgSet := `.a { background-image: image-set(url("/api/theme/assets/ok.png") 1x, "/api/theme/assets/ok2.png" 2x); }`
	if resp, raw := doBearerRaw(t, ts, token, http.MethodPut, "/api/theme/custom.css", "text/css", []byte(okImgSet)); resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for local image-set(), got %d (%s)", resp.StatusCode, raw)
	}

	// Oversized pre-existing asset on disk must be rejected before reading the full file.
	assetsDir := srv.themeAssetsDir()
	if err := os.MkdirAll(assetsDir, 0o700); err != nil {
		t.Fatalf("mkdir assetsDir: %v", err)
	}
	hugePath := filepath.Join(assetsDir, "huge.png")
	huge := append(bytes.Clone(validPNGBytes), make([]byte, maxThemeAssetBytes)...)
	if err := os.WriteFile(hugePath, huge, 0o600); err != nil {
		t.Fatalf("write huge.png: %v", err)
	}
	resp, _ := doBearerRaw(t, ts, token, http.MethodGet, "/api/theme/assets/huge.png", "", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for oversized theme asset on disk, got %d", resp.StatusCode)
	}

	// SVG XML allowlist rejects disallowed elements, PIs, CDATA, external hrefs, and unsafe CSS.
	for _, badSVG := range []string{
		`<svg xmlns="http://www.w3.org/2000/svg"><animate attributeName="href" values="javascript:alert(1)"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><set attributeName="onload" to="alert(1)"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><use href="https://evil.test/x.svg#a"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><image href="https://evil.test/x.png"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><filter><feImage href="https://evil.test/x.png"/></filter></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><style>@import url(https://evil.test/x.css);</style></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><rect style="fill:url(https://evil.test/x)"/></svg>`,
		`<?xml-stylesheet type="text/xsl" href="https://evil.test/x.xsl"?><svg xmlns="http://www.w3.org/2000/svg"/>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><desc><![CDATA[raw]]></desc></svg>`,
	} {
		payload, _ := json.Marshal(map[string]string{
			"name":        "bad.svg",
			"data_base64": base64.StdEncoding.EncodeToString([]byte(badSVG)),
		})
		bResp, bRaw := doBearerRaw(t, ts, token, http.MethodPost, "/api/theme/assets", "application/json", payload)
		if bResp.StatusCode != http.StatusBadRequest {
			t.Errorf("expected 400 for disallowed SVG %s, got %d (%s)", badSVG, bResp.StatusCode, bRaw)
		}
	}

	// Safe SVG with local style and #fragment fill succeeds and overrides default CSP with svgSandboxCSP.
	safeSVG := `<?xml version="1.0" encoding="UTF-8"?><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><defs><linearGradient id="g"><stop offset="0%"/></linearGradient></defs><style>.c { fill: url(#g); }</style><circle class="c" cx="8" cy="8" r="6"/></svg>`
	svgBody, _ := json.Marshal(map[string]string{
		"name":        "icon.svg",
		"data_base64": base64.StdEncoding.EncodeToString([]byte(safeSVG)),
	})
	svgResp, _ := doBearerRaw(t, ts, token, http.MethodPost, "/api/theme/assets", "application/json", svgBody)
	if svgResp.StatusCode != http.StatusOK {
		t.Fatalf("upload svg failed: %d", svgResp.StatusCode)
	}
	svgGet, _ := doBearerRaw(t, ts, token, http.MethodGet, "/api/theme/assets/icon.svg", "", nil)
	if svgGet.Header.Get("Content-Security-Policy") != svgSandboxCSP {
		t.Fatalf("SVG CSP = %q, want %q", svgGet.Header.Get("Content-Security-Policy"), svgSandboxCSP)
	}

	// Symlinked assets directory must be rejected.
	outsideDir := t.TempDir()
	outsideImg := filepath.Join(outsideDir, "ext.png")
	if err := os.WriteFile(outsideImg, validPNGBytes, 0o600); err != nil {
		t.Fatalf("write outside png: %v", err)
	}
	if err := os.RemoveAll(assetsDir); err != nil {
		t.Fatalf("remove assetsDir: %v", err)
	}
	if err := os.Symlink(outsideDir, assetsDir); err != nil {
		t.Skipf("symlink not permitted: %v", err)
	}
	symResp, body := doBearerRaw(t, ts, token, http.MethodGet, "/api/theme/assets/ext.png", "", nil)
	if symResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for symlinked assets dir, got %d (%s)", symResp.StatusCode, body)
	}
}
