package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var validPNGBytes = []byte{
	0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n',
	0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R',
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53, 0xde,
}

var validJPEGBytes = []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00}

var validWEBPBytes = []byte{'R', 'I', 'F', 'F', 0x10, 0x00, 0x00, 0x00, 'W', 'E', 'B', 'P', 'V', 'P', '8', ' '}

const validSVGContent = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6" fill="currentColor"/></svg>`

func doCookieCSRFReq(t *testing.T, ts *httptest.Server, cookieVal, csrf, method, path, contentType string, body []byte) (*http.Response, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, ts.URL+path, rdr)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if cookieVal != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: cookieVal})
	}
	if csrf != "" {
		req.Header.Set(csrfHeaderName, csrf)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, raw
}

func doBearerRaw(t *testing.T, ts *httptest.Server, token, method, path, contentType string, body []byte) (*http.Response, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, ts.URL+path, rdr)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, raw
}

func TestThemeAuthAndCSRFEnforcement(t *testing.T) {
	srv, ts, _, _, _ := newP2ATestEnv(t)

	// Unauthenticated requests must be rejected with 401.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/theme/status"},
		{http.MethodGet, "/api/theme/custom.css"},
		{http.MethodPut, "/api/theme/custom.css"},
		{http.MethodDelete, "/api/theme/custom.css"},
		{http.MethodGet, "/api/theme/assets/a.png"},
		{http.MethodPost, "/api/theme/assets"},
		{http.MethodDelete, "/api/theme/assets/a.png"},
	} {
		resp, _ := doBearerRaw(t, ts, "", tc.method, tc.path, "", nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s without auth: want 401, got %d", tc.method, tc.path, resp.StatusCode)
		}
	}

	// Cookie auth without CSRF must fail with 403 on all mutating endpoints.
	for _, tc := range []struct {
		method string
		path   string
		ct     string
		body   []byte
	}{
		{http.MethodPut, "/api/theme/custom.css", "text/css", []byte(":root {}")},
		{http.MethodDelete, "/api/theme/custom.css", "", nil},
		{http.MethodPost, "/api/theme/assets", "application/json", []byte(`{"name":"a.png","data_base64":"AAAA"}`)},
		{http.MethodDelete, "/api/theme/assets/a.png", "", nil},
	} {
		resp, _ := doCookieCSRFReq(t, ts, srv.csrfToken, "", tc.method, tc.path, tc.ct, tc.body)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s cookie without CSRF: want 403, got %d", tc.method, tc.path, resp.StatusCode)
		}
	}

	// Cookie auth with CSRF must succeed for plain text CSS PUT.
	resp, _ := doCookieCSRFReq(t, ts, srv.csrfToken, srv.csrfHeaderValue(), http.MethodPut, "/api/theme/custom.css", "text/css; charset=utf-8", []byte(":root { --x: 1; }"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT custom.css with cookie+CSRF: want 200, got %d", resp.StatusCode)
	}

	// Other endpoints must still reject non-JSON Content-Type with 415.
	resp, _ = doBearerRaw(t, ts, srv.AuthToken(), http.MethodPut, "/api/mode", "text/plain", []byte("rule"))
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("PUT /api/mode with text/plain: want 415, got %d", resp.StatusCode)
	}
}

func TestThemeCustomCSSLifecycleAndSecurity(t *testing.T) {
	srv, ts, _, _, token := newP2ATestEnv(t)

	// Initial status: no custom CSS, empty assets.
	resp, raw := doBearerRaw(t, ts, token, http.MethodGet, "/api/theme/status", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/theme/status: want 200, got %d (%s)", resp.StatusCode, raw)
	}
	var st ThemeStatusResponse
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if st.HasCustomCSS || st.CustomCSSBytes != 0 || len(st.Assets) != 0 {
		t.Fatalf("unexpected initial theme status: %+v", st)
	}
	if filepath.Base(st.Dir) != "themes" {
		t.Fatalf("expected themes dir, got %q", st.Dir)
	}

	// Missing custom.css returns empty 200 with required security headers.
	resp, raw = doBearerRaw(t, ts, token, http.MethodGet, "/api/theme/custom.css", "", nil)
	if resp.StatusCode != http.StatusOK || len(raw) != 0 {
		t.Fatalf("missing custom.css: want empty 200, got %d (%q)", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control: want no-store, got %q", got)
	}
	if got := resp.Header.Get("Content-Type"); !strings.HasPrefix(got, "text/css") {
		t.Errorf("Content-Type: want text/css, got %q", got)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options: want nosniff, got %q", got)
	}

	// Save valid CSS via JSON payload (including local asset url and comment mentioning https://).
	cssJSON := `:root { /* inspired by https://example.com */ --bg-img: url("/api/theme/assets/bg.png"); }`
	body, _ := json.Marshal(map[string]string{"css": cssJSON})
	resp, raw = doBearerRaw(t, ts, token, http.MethodPut, "/api/theme/custom.css", "application/json", body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT custom.css JSON: want 200, got %d (%s)", resp.StatusCode, raw)
	}
	resp, raw = doBearerRaw(t, ts, token, http.MethodGet, "/api/theme/custom.css", "", nil)
	if resp.StatusCode != http.StatusOK || string(raw) != cssJSON {
		t.Fatalf("GET custom.css mismatch: got %d %q", resp.StatusCode, raw)
	}

	// Save valid CSS via plain text.
	cssPlain := `:root { --accent-custom: oklch(0.7 0.1 240); }`
	resp, raw = doBearerRaw(t, ts, token, http.MethodPut, "/api/theme/custom.css", "text/plain", []byte(cssPlain))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT custom.css text/plain: want 200, got %d (%s)", resp.StatusCode, raw)
	}
	resp, raw = doBearerRaw(t, ts, token, http.MethodGet, "/api/theme/custom.css", "", nil)
	if string(raw) != cssPlain {
		t.Fatalf("GET custom.css plain mismatch: got %q", raw)
	}

	// Dangerous CSS payloads must all be rejected with 400.
	dangerous := []struct {
		name string
		css  string
	}{
		{"import http", `@import url(http://evil.test/x.css);`},
		{"import https", `@import "https://evil.test/x.css";`},
		{"import proto-rel", `@import url("//evil.test/x.css");`},
		{"import comment obfuscation", `@im/*x*/port url("https://evil.test/x.css");`},
		{"import hex escape", `@\69 mport url("https://evil.test/x.css");`},
		{"javascript url", `.a { background: url(javascript:alert(1)); }`},
		{"javascript hex escape", `.a { background: url(\6a avascript:alert(1)); }`},
		{"vbscript url", `.a { background: url(vbscript:msgbox(1)); }`},
		{"expression", `.a { width: expression(alert(1)); }`},
		{"expression comment", `.a { width: ex/*x*/pression(1); }`},
		{"behavior", `.a { behavior: url(x.htc); }`},
		{"moz-binding", `.a { -moz-binding: url(x.xml); }`},
		{"script tag", `.a::after { content: "<script>alert(1)</script>"; }`},
		{"style break", `</style><script>alert(1)</script>`},
		{"data html", `.a { background: url(data:text/html,<script>alert(1)</script>); }`},
		{"data svg", `.a { background: url(data:image/svg+xml,<svg/>); }`},
		{"oversized", strings.Repeat("a", maxCustomCSSBytes+1)},
	}
	for _, tc := range dangerous {
		resp, raw = doBearerRaw(t, ts, token, http.MethodPut, "/api/theme/custom.css", "text/css", []byte(tc.css))
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("dangerous CSS %q: want 400, got %d (%s)", tc.name, resp.StatusCode, raw)
		}
	}

	// Read-time filtering: if malicious CSS is written directly to disk, GET must block it.
	diskPath := filepath.Join(srv.dataDir, "themes", "custom.css")
	if err := os.WriteFile(diskPath, []byte(`@import url("https://evil.test/disk.css");`), 0o600); err != nil {
		t.Fatalf("write disk css: %v", err)
	}
	resp, raw = doBearerRaw(t, ts, token, http.MethodGet, "/api/theme/custom.css", "", nil)
	if resp.StatusCode != http.StatusOK || len(raw) != 0 {
		t.Fatalf("unsafe disk custom.css must be blocked (empty 200), got %d %q", resp.StatusCode, raw)
	}

	// DELETE twice (idempotent).
	for i := 0; i < 2; i++ {
		resp, raw = doBearerRaw(t, ts, token, http.MethodDelete, "/api/theme/custom.css", "", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("DELETE custom.css #%d: want 200, got %d (%s)", i+1, resp.StatusCode, raw)
		}
	}
}

func TestThemeAssetsUploadServeDeleteAndSecurity(t *testing.T) {
	srv, ts, _, _, token := newP2ATestEnv(t)

	// 1. JSON base64 upload: PNG, JPEG, WEBP, SVG.
	for _, tc := range []struct {
		name     string
		wantName string
		wantCT   string
		data     []byte
		wantCSP  bool
	}{
		{"My Bg (1).png", "My-Bg-1.png", "image/png", validPNGBytes, false},
		{"photo.jpeg", "photo.jpeg", "image/jpeg", validJPEGBytes, false},
		{"wall.webp", "wall.webp", "image/webp", validWEBPBytes, false},
		{"motif.svg", "motif.svg", "image/svg+xml", []byte(validSVGContent), true},
	} {
		payload, _ := json.Marshal(map[string]string{
			"name":        tc.name,
			"data_base64": base64.StdEncoding.EncodeToString(tc.data),
		})
		resp, raw := doBearerRaw(t, ts, token, http.MethodPost, "/api/theme/assets", "application/json", payload)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("upload %s: want 200, got %d (%s)", tc.name, resp.StatusCode, raw)
		}
		var dto ThemeAssetDTO
		if err := json.Unmarshal(raw, &dto); err != nil {
			t.Fatalf("decode dto: %v", err)
		}
		if dto.Name != tc.wantName || dto.ContentType != tc.wantCT || dto.URL != "/api/theme/assets/"+tc.wantName || dto.Size != int64(len(tc.data)) {
			t.Fatalf("unexpected upload dto for %s: %+v", tc.name, dto)
		}

		// Serve back and verify headers.
		resp, got := doBearerRaw(t, ts, token, http.MethodGet, dto.URL, "", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: want 200, got %d", dto.URL, resp.StatusCode)
		}
		if !bytes.Equal(got, tc.data) {
			t.Fatalf("GET %s bytes mismatch", dto.URL)
		}
		if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("GET %s missing nosniff", dto.URL)
		}
		if resp.Header.Get("Cache-Control") != "public, max-age=3600" {
			t.Errorf("GET %s wrong Cache-Control: %q", dto.URL, resp.Header.Get("Cache-Control"))
		}
		if tc.wantCSP {
			if gotCSP := resp.Header.Get("Content-Security-Policy"); gotCSP != svgSandboxCSP {
				t.Errorf("SVG CSP mismatch: got %q, want %q", gotCSP, svgSandboxCSP)
			}
		}
	}

	// 2. Multipart upload.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", `form-data; name="file"; filename="mp-bg.png"`)
	hdr.Set("Content-Type", "image/png")
	pw, err := mw.CreatePart(hdr)
	if err != nil {
		t.Fatalf("CreatePart: %v", err)
	}
	_, _ = pw.Write(validPNGBytes)
	_ = mw.Close()

	resp, raw := doBearerRaw(t, ts, token, http.MethodPost, "/api/theme/assets", mw.FormDataContentType(), buf.Bytes())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("multipart upload: want 200, got %d (%s)", resp.StatusCode, raw)
	}

	// 3. Status lists all 5 assets.
	resp, raw = doBearerRaw(t, ts, token, http.MethodGet, "/api/theme/status", "", nil)
	var st ThemeStatusResponse
	_ = json.Unmarshal(raw, &st)
	if len(st.Assets) != 5 {
		t.Fatalf("expected 5 assets in status, got %d: %+v", len(st.Assets), st.Assets)
	}

	// 4. Reject traversal, hidden files, bad extensions, bad magic, XSS SVG, and >4MiB payloads.
	badUploads := []struct {
		name string
		data []byte
	}{
		{"../evil.png", validPNGBytes},
		{`..\evil.png`, validPNGBytes},
		{"sub/evil.png", validPNGBytes},
		{".hidden.png", validPNGBytes},
		{"CON.png", validPNGBytes},
		{"evil.html", []byte("<h1>x</h1>")},
		{"fake.png", []byte("not a png at all")},
		{"fake.jpg", validPNGBytes},
		{"fake.webp", validPNGBytes},
		{"evil-script.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)},
		{"evil-onload.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"></svg>`)},
		{"evil-onerror.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><image onerror="alert(1)"/></svg>`)},
		{"evil-js.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><a href="javascript:alert(1)">x</a></svg>`)},
		{"evil-entity.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><a href="java&#115;cript:alert(1)">x</a></svg>`)},
		{"evil-doctype.svg", []byte(`<!DOCTYPE svg [<!ENTITY xxe "x">]><svg>&xxe;</svg>`)},
		{"oversized.png", append(append([]byte(nil), validPNGBytes...), make([]byte, maxThemeAssetBytes)...)},
	}
	for _, tc := range badUploads {
		payload, _ := json.Marshal(map[string]string{
			"name":        tc.name,
			"data_base64": base64.StdEncoding.EncodeToString(tc.data),
		})
		resp, raw = doBearerRaw(t, ts, token, http.MethodPost, "/api/theme/assets", "application/json", payload)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("bad upload %q: want 400, got %d (%s)", tc.name, resp.StatusCode, raw)
		}
	}

	// 5. Traversal and bad basename rejected on GET and DELETE.
	for _, bad := range []string{"..%2Fsecret.png", ".hidden.png", "bad.exe", "a%5Cb.png"} {
		resp, _ = doBearerRaw(t, ts, token, http.MethodGet, "/api/theme/assets/"+bad, "", nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("GET bad asset %q: want 400, got %d", bad, resp.StatusCode)
		}
		resp, _ = doBearerRaw(t, ts, token, http.MethodDelete, "/api/theme/assets/"+bad, "", nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("DELETE bad asset %q: want 400, got %d", bad, resp.StatusCode)
		}
	}

	// 6. Read-time defense: unsafe SVG planted on disk must be blocked.
	diskSVG := filepath.Join(srv.dataDir, "themes", "assets", "disk-evil.svg")
	if err := os.WriteFile(diskSVG, []byte(`<svg onload="alert(1)"></svg>`), 0o600); err != nil {
		t.Fatalf("write disk svg: %v", err)
	}
	resp, _ = doBearerRaw(t, ts, token, http.MethodGet, "/api/theme/assets/disk-evil.svg", "", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unsafe disk SVG: want 400, got %d", resp.StatusCode)
	}

	// 7. Delete valid asset (idempotent).
	for i := 0; i < 2; i++ {
		resp, raw = doBearerRaw(t, ts, token, http.MethodDelete, "/api/theme/assets/mp-bg.png", "", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("DELETE mp-bg.png #%d: want 200, got %d (%s)", i+1, resp.StatusCode, raw)
		}
	}
	resp, _ = doBearerRaw(t, ts, token, http.MethodGet, "/api/theme/assets/mp-bg.png", "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET deleted asset: want 404, got %d", resp.StatusCode)
	}
}
