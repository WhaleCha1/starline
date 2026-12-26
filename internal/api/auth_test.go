package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"starline/internal/collector"
	"starline/internal/logging"
	"starline/internal/store"
)

func newAuthTestServer(t *testing.T, opts ServerOptions, webDist string) (*Server, *httptest.Server, *store.Store, *logging.Manager) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "auth.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	logs, err := logging.NewManager(t.TempDir(), "info")
	if err != nil {
		t.Fatalf("logging.NewManager: %v", err)
	}
	t.Cleanup(func() { _ = logs.Close() })

	srv := NewServerWithDeps(Deps{
		Store:      st,
		Tracker:    collector.NewConnTracker(nil, st, time.Hour),
		Proxies:    collector.NewProxyPoller(nil, st, time.Hour),
		Logs:       logs,
		WebDistDir: webDist,
		Options:    opts,
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return srv, ts, st, logs
}

func TestFailClosedRandomGeneration(t *testing.T) {
	orig := randRead
	t.Cleanup(func() { randRead = orig })
	randRead = func([]byte) (int, error) {
		return 0, errors.New("csprng unavailable")
	}

	assertPanics := func(name string, fn func()) {
		t.Helper()
		defer func() {
			if r := recover(); r == nil {
				t.Fatalf("%s did not panic when randRead failed", name)
			}
		}()
		fn()
	}

	assertPanics("generateCSRFToken", func() { _ = generateCSRFToken() })
	assertPanics("generateAuthToken", func() { _ = generateAuthToken() })
	assertPanics("newTraceID", func() { _ = newTraceID() })
}

func TestAuthTokenGenerationAndOverride(t *testing.T) {
	srvDefault, _, _, _ := newAuthTestServer(t, ServerOptions{}, "")
	if len(srvDefault.AuthToken()) != 64 {
		t.Fatalf("expected auto-generated 64-char hex AuthToken, got len=%d", len(srvDefault.AuthToken()))
	}

	srvCustom, _, _, _ := newAuthTestServer(t, ServerOptions{AuthToken: "custom-secret-token-123"}, "")
	if got := srvCustom.AuthToken(); got != "custom-secret-token-123" {
		t.Fatalf("expected custom AuthToken, got %q", got)
	}
}

func TestUnauthenticatedRejectedAndMinimalHealth(t *testing.T) {
	_, ts, _, _ := newAuthTestServer(t, ServerOptions{}, "")

	// Minimal liveness on GET /api/health without leaking metadata.
	hRes, err := http.Get(ts.URL + "/api/health")
	if err != nil {
		t.Fatalf("GET /api/health: %v", err)
	}
	hBody, _ := io.ReadAll(hRes.Body)
	hRes.Body.Close()
	if hRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /api/health, got %d", hRes.StatusCode)
	}
	var hMap map[string]any
	if err := json.Unmarshal(hBody, &hMap); err != nil {
		t.Fatalf("decode /api/health: %v", err)
	}
	if len(hMap) != 1 || hMap["ok"] != true {
		t.Fatalf("unauthenticated /api/health must return minimal {ok:true}, got %s", hBody)
	}

	// All other API endpoints (GET + mutating + SSE + /api/session) must return 401.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/session", ""},
		{http.MethodGet, "/api/overview", ""},
		{http.MethodGet, "/api/active", ""},
		{http.MethodGet, "/api/logs/stream", ""},
		{http.MethodPost, "/api/mode", `{"mode":"rule"}`},
		{http.MethodPut, "/api/mode", `{"mode":"rule"}`},
		{http.MethodPut, "/api/settings/detection", `{"preset":"standard"}`},
		{http.MethodDelete, "/api/settings/detection", ""},
	} {
		var reader io.Reader
		if tc.body != "" {
			reader = strings.NewReader(tc.body)
		}
		req, _ := http.NewRequest(tc.method, ts.URL+tc.path, reader)
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", tc.method, tc.path, err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 for unauth %s %s, got %d", tc.method, tc.path, res.StatusCode)
		}
	}

	// Forged Origin without credentials must be rejected (403).
	evilReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/mode", strings.NewReader(`{"mode":"global"}`))
	evilReq.Header.Set("Origin", "https://evil.example")
	evilReq.Header.Set("Content-Type", "application/json")
	evilRes, err := http.DefaultClient.Do(evilReq)
	if err != nil {
		t.Fatalf("evil origin PUT: %v", err)
	}
	evilRes.Body.Close()
	if evilRes.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for forged Origin, got %d", evilRes.StatusCode)
	}
}

func TestBearerAuthAndActorAttribution(t *testing.T) {
	srv, ts, st, logs := newAuthTestServer(t, ServerOptions{AuthToken: "cli-bearer-token-xyz"}, "")
	token := srv.AuthToken()

	// Wrong Bearer token rejected with 401.
	badReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/overview", nil)
	badReq.Header.Set("Authorization", "Bearer wrong-token")
	badRes, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatalf("bad bearer GET: %v", err)
	}
	badRes.Body.Close()
	if badRes.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong bearer, got %d", badRes.StatusCode)
	}

	// Invalid Bearer must NOT fall back to a valid cookie.
	mixedReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/overview", nil)
	mixedReq.Header.Set("Authorization", "Bearer wrong-token")
	mixedReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: srv.csrfToken})
	mixedRes, err := http.DefaultClient.Do(mixedReq)
	if err != nil {
		t.Fatalf("bad bearer + cookie GET: %v", err)
	}
	mixedRes.Body.Close()
	if mixedRes.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 when explicit Bearer is invalid even with cookie, got %d", mixedRes.StatusCode)
	}

	// Valid Bearer returns full /api/health.
	hReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/health", nil)
	hReq.Header.Set("Authorization", "Bearer "+token)
	hRes, err := http.DefaultClient.Do(hReq)
	if err != nil {
		t.Fatalf("authed /api/health: %v", err)
	}
	var hFull HealthResponse
	_ = json.NewDecoder(hRes.Body).Decode(&hFull)
	hRes.Body.Close()
	if hRes.StatusCode != http.StatusOK || hFull.DBPath == "" || hFull.Version == "" {
		t.Fatalf("expected full HealthResponse with bearer, got status=%d %+v", hRes.StatusCode, hFull)
	}

	// Valid Bearer GET /api/overview -> 200.
	getReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/overview", nil)
	getReq.Header.Set("Authorization", "Bearer "+token)
	getRes, err := http.DefaultClient.Do(getReq)
	if err != nil {
		t.Fatalf("bearer GET /api/overview: %v", err)
	}
	getRes.Body.Close()
	if getRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on bearer GET /api/overview, got %d", getRes.StatusCode)
	}

	// Valid Bearer GET /api/session -> 200 no-store.
	sessReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/session", nil)
	sessReq.Header.Set("Authorization", "Bearer "+token)
	sessRes, err := http.DefaultClient.Do(sessReq)
	if err != nil {
		t.Fatalf("bearer GET /api/session: %v", err)
	}
	var sess SessionResponse
	_ = json.NewDecoder(sessRes.Body).Decode(&sess)
	sessRes.Body.Close()
	if sessRes.StatusCode != http.StatusOK || sessRes.Header.Get("Cache-Control") != "no-store" || len(sess.CSRFToken) != 64 {
		t.Fatalf("unexpected bearer /api/session: status=%d cc=%q len=%d", sessRes.StatusCode, sessRes.Header.Get("Cache-Control"), len(sess.CSRFToken))
	}

	// Valid Bearer mutating POST without Origin and without CSRF -> 200 and actor="cli".
	postReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/system/cleanup", strings.NewReader("{}"))
	postReq.Header.Set("Authorization", "Bearer "+token)
	postReq.Header.Set("Content-Type", "application/json")
	postRes, err := http.DefaultClient.Do(postReq)
	if err != nil {
		t.Fatalf("bearer POST cleanup: %v", err)
	}
	postBody, _ := io.ReadAll(postRes.Body)
	postRes.Body.Close()
	if postRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on bearer POST cleanup, got %d body=%s", postRes.StatusCode, postBody)
	}

	// Non-JSON Content-Type still returns 415 even with valid Bearer.
	ctReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/system/cleanup", strings.NewReader("x=1"))
	ctReq.Header.Set("Authorization", "Bearer "+token)
	ctReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	ctRes, err := http.DefaultClient.Do(ctReq)
	if err != nil {
		t.Fatalf("bearer bad Content-Type: %v", err)
	}
	ctRes.Body.Close()
	if ctRes.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for non-JSON with valid bearer, got %d", ctRes.StatusCode)
	}

	// Verify audit actor is "cli".
	audits, err := st.QueryControlAudit(context.Background(), time.Now().Add(-time.Minute), "system.cleanup", 10)
	if err != nil || len(audits) == 0 || audits[0].Actor != "cli" {
		t.Fatalf("expected audit actor=cli, got err=%v audits=%+v", err, audits)
	}

	// SSE with Bearer works.
	sseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/api/logs/stream", nil)
	sseReq.Header.Set("Authorization", "Bearer "+token)
	sseRes, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("bearer SSE: %v", err)
	}
	defer sseRes.Body.Close()
	if sseRes.StatusCode != http.StatusOK || !strings.HasPrefix(sseRes.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected bearer SSE response: status=%d ct=%q", sseRes.StatusCode, sseRes.Header.Get("Content-Type"))
	}
	go func() {
		time.Sleep(40 * time.Millisecond)
		logs.Info("system", "cli-token sse event")
	}()
	reader := bufio.NewReader(sseRes.Body)
	for {
		line, err := reader.ReadString('\n')
		if strings.Contains(line, "cli-token sse event") {
			break
		}
		if err != nil {
			t.Fatalf("did not receive SSE event over bearer auth: %v", err)
		}
	}
}

func TestCookieCSRFAndIndexInjection(t *testing.T) {
	distDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(distDir, "index.html"), []byte("<!doctype html><html><body>starline</body></html>"), 0o600); err != nil {
		t.Fatalf("write index.html: %v", err)
	}
	if err := os.WriteFile(filepath.Join(distDir, "app.js"), []byte("console.log('ok');"), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}

	srv, ts, st, logs := newAuthTestServer(t, ServerOptions{}, distDir)

	// Static non-index asset must NOT issue session cookie.
	assetRes, err := http.Get(ts.URL + "/app.js")
	if err != nil {
		t.Fatalf("GET /app.js: %v", err)
	}
	assetRes.Body.Close()
	if len(assetRes.Cookies()) != 0 {
		t.Fatalf("expected no session cookie on /app.js, got %+v", assetRes.Cookies())
	}

	// Serving index.html sets HttpOnly; SameSite=Strict cookie and Cache-Control: no-store.
	idxRes, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	idxRes.Body.Close()
	if idxRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /, got %d", idxRes.StatusCode)
	}
	if idxRes.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store on index.html, got %q", idxRes.Header.Get("Cache-Control"))
	}
	var sid *http.Cookie
	for _, c := range idxRes.Cookies() {
		if c.Name == sessionCookieName {
			sid = c
		}
	}
	if sid == nil || !sid.HttpOnly || sid.SameSite != http.SameSiteStrictMode || sid.Value != srv.csrfToken {
		t.Fatalf("unexpected starline_sid cookie: %+v", sid)
	}

	// Cookie grants GET /api/session.
	sessReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/session", nil)
	sessReq.AddCookie(sid)
	sessRes, err := http.DefaultClient.Do(sessReq)
	if err != nil {
		t.Fatalf("cookie GET /api/session: %v", err)
	}
	var sess SessionResponse
	_ = json.NewDecoder(sessRes.Body).Decode(&sess)
	sessRes.Body.Close()
	if sessRes.StatusCode != http.StatusOK || sessRes.Header.Get("Cache-Control") != "no-store" || sess.CSRFToken != srv.csrfHeaderValue() || sess.CSRFToken == srv.csrfToken {
		t.Fatalf("unexpected cookie /api/session: status=%d cc=%q body=%+v", sessRes.StatusCode, sessRes.Header.Get("Cache-Control"), sess)
	}

	// Cookie without CSRF on mutating POST MUST return 403 even when Origin is EMPTY.
	noCSRFReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/system/cleanup", strings.NewReader("{}"))
	noCSRFReq.AddCookie(sid)
	noCSRFReq.Header.Set("Content-Type", "application/json")
	noCSRFRes, err := http.DefaultClient.Do(noCSRFReq)
	if err != nil {
		t.Fatalf("cookie no-csrf POST: %v", err)
	}
	noCSRFRes.Body.Close()
	if noCSRFRes.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for cookie mutating POST with empty Origin and no CSRF, got %d", noCSRFRes.StatusCode)
	}

	// Cookie with wrong CSRF MUST return 403.
	badCSRFReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/system/cleanup", strings.NewReader("{}"))
	badCSRFReq.AddCookie(sid)
	badCSRFReq.Header.Set("Content-Type", "application/json")
	badCSRFReq.Header.Set(csrfHeaderName, "wrong-csrf")
	badCSRFRes, err := http.DefaultClient.Do(badCSRFReq)
	if err != nil {
		t.Fatalf("cookie bad-csrf POST: %v", err)
	}
	badCSRFRes.Body.Close()
	if badCSRFRes.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for cookie POST with wrong CSRF, got %d", badCSRFRes.StatusCode)
	}

	// Cookie + matching CSRF POST succeeds and records actor="ui".
	okReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/system/cleanup", strings.NewReader("{}"))
	okReq.AddCookie(sid)
	okReq.Header.Set("Content-Type", "application/json")
	okReq.Header.Set(csrfHeaderName, sess.CSRFToken)
	okRes, err := http.DefaultClient.Do(okReq)
	if err != nil {
		t.Fatalf("cookie+csrf POST: %v", err)
	}
	okBody, _ := io.ReadAll(okRes.Body)
	okRes.Body.Close()
	if okRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on cookie+csrf POST, got %d body=%s", okRes.StatusCode, okBody)
	}

	audits, err := st.QueryControlAudit(context.Background(), time.Now().Add(-time.Minute), "system.cleanup", 10)
	if err != nil || len(audits) == 0 || audits[0].Actor != "ui" {
		t.Fatalf("expected audit actor=ui, got err=%v audits=%+v", err, audits)
	}

	// Cookie works for SSE /api/logs/stream.
	sseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/api/logs/stream", nil)
	sseReq.AddCookie(sid)
	sseRes, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("cookie SSE: %v", err)
	}
	defer sseRes.Body.Close()
	if sseRes.StatusCode != http.StatusOK || !strings.HasPrefix(sseRes.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected cookie SSE response: status=%d ct=%q", sseRes.StatusCode, sseRes.Header.Get("Content-Type"))
	}
	go func() {
		time.Sleep(40 * time.Millisecond)
		logs.Info("system", "cookie sse event")
	}()
	reader := bufio.NewReader(sseRes.Body)
	for {
		line, err := reader.ReadString('\n')
		if strings.Contains(line, "cookie sse event") {
			break
		}
		if err != nil {
			t.Fatalf("did not receive SSE event over cookie auth: %v", err)
		}
	}

	// Cross-site Sec-Fetch-Site and bad Host are still rejected even with valid Bearer/Cookie+CSRF.
	crossReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/system/cleanup", bytes.NewReader([]byte("{}")))
	crossReq.AddCookie(sid)
	crossReq.Header.Set("Content-Type", "application/json")
	crossReq.Header.Set(csrfHeaderName, sess.CSRFToken)
	crossReq.Header.Set("Sec-Fetch-Site", "cross-site")
	crossRes, _ := http.DefaultClient.Do(crossReq)
	crossRes.Body.Close()
	if crossRes.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site with valid cookie+csrf, got %d", crossRes.StatusCode)
	}
}

func TestDevCORSDefaultDisabledAndExplicitlyEnabled(t *testing.T) {
	// Default: AllowDevCORS=false must NOT emit CORS headers or allow 5173 origins.
	srvOff, tsOff, _, _ := newAuthTestServer(t, ServerOptions{AllowDevCORS: false}, "")

	optOff, _ := http.NewRequest(http.MethodOptions, tsOff.URL+"/api/overview", nil)
	optOff.Header.Set("Origin", "http://localhost:5173")
	optOffRes, err := http.DefaultClient.Do(optOff)
	if err != nil {
		t.Fatalf("OPTIONS dev off: %v", err)
	}
	optOffRes.Body.Close()
	if optOffRes.StatusCode != http.StatusForbidden || optOffRes.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("expected 403 and no CORS header when AllowDevCORS=false, got status=%d acao=%q",
			optOffRes.StatusCode, optOffRes.Header.Get("Access-Control-Allow-Origin"))
	}

	getOff, _ := http.NewRequest(http.MethodGet, tsOff.URL+"/api/overview", nil)
	getOff.Header.Set("Origin", "http://localhost:5173")
	getOff.Header.Set("Authorization", "Bearer "+srvOff.AuthToken())
	getOffRes, err := http.DefaultClient.Do(getOff)
	if err != nil {
		t.Fatalf("GET dev off: %v", err)
	}
	getOffRes.Body.Close()
	if getOffRes.StatusCode != http.StatusForbidden || getOffRes.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("expected 403 for 5173 Origin when AllowDevCORS=false, got status=%d acao=%q",
			getOffRes.StatusCode, getOffRes.Header.Get("Access-Control-Allow-Origin"))
	}

	// Enabled: AllowDevCORS=true allows both localhost:5173 and 127.0.0.1:5173 with Authorization header.
	srvOn, tsOn, _, _ := newAuthTestServer(t, ServerOptions{AllowDevCORS: true}, "")

	for _, devOrigin := range []string{"http://localhost:5173", "http://127.0.0.1:5173"} {
		optOn, _ := http.NewRequest(http.MethodOptions, tsOn.URL+"/api/overview", nil)
		optOn.Header.Set("Origin", devOrigin)
		optOnRes, err := http.DefaultClient.Do(optOn)
		if err != nil {
			t.Fatalf("OPTIONS dev on %s: %v", devOrigin, err)
		}
		optOnRes.Body.Close()
		if optOnRes.StatusCode != http.StatusNoContent {
			t.Fatalf("expected 204 for OPTIONS %s, got %d", devOrigin, optOnRes.StatusCode)
		}
		if got := optOnRes.Header.Get("Access-Control-Allow-Origin"); got != devOrigin {
			t.Fatalf("expected ACAO=%q, got %q", devOrigin, got)
		}
		if allowHeaders := optOnRes.Header.Get("Access-Control-Allow-Headers"); !strings.Contains(allowHeaders, "Authorization") || !strings.Contains(allowHeaders, csrfHeaderName) {
			t.Fatalf("expected Authorization and %s in ACAH, got %q", csrfHeaderName, allowHeaders)
		}

		getOn, _ := http.NewRequest(http.MethodGet, tsOn.URL+"/api/overview", nil)
		getOn.Header.Set("Origin", devOrigin)
		getOn.Header.Set("Authorization", "Bearer "+srvOn.AuthToken())
		getOnRes, err := http.DefaultClient.Do(getOn)
		if err != nil {
			t.Fatalf("GET dev on %s: %v", devOrigin, err)
		}
		getOnRes.Body.Close()
		if getOnRes.StatusCode != http.StatusOK || getOnRes.Header.Get("Access-Control-Allow-Origin") != devOrigin {
			t.Fatalf("expected 200 and ACAO=%q, got status=%d acao=%q", devOrigin, getOnRes.StatusCode, getOnRes.Header.Get("Access-Control-Allow-Origin"))
		}
	}
}

func TestIsAllowedHostAndWithSecurityMatrix(t *testing.T) {
	t.Run("isAllowedHost", func(t *testing.T) {
		cases := []struct {
			host string
			want bool
		}{
			{"127.0.0.1:9099", true},
			{"localhost:8080", true},
			{"LOCALHOST:65535", true},
			{"127.0.0.1:1", true},
			{"[::1]:9099", true},
			{"", false},
			{"127.0.0.1", false},
			{"localhost", false},
			{"127.0.0.1:0", false},
			{"127.0.0.1:65536", false},
			{"127.0.0.1:-1", false},
			{"127.0.0.1:abc", false},
			{"evil.example:9099", false},
			{"0.0.0.0:9099", false},
			{"10.0.0.1:9099", false},
			{"[2001:db8::1]:9099", false},
			{"[::]:9099", false},
			{"[::ffff:192.168.1.1]:9099", false},
		}
		for _, tc := range cases {
			if got := isAllowedHost(tc.host); got != tc.want {
				t.Errorf("isAllowedHost(%q) = %v, want %v", tc.host, got, tc.want)
			}
		}
	})

	distDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(distDir, "index.html"), []byte("<!doctype html><html><body>ok</body></html>"), 0o600); err != nil {
		t.Fatalf("write index.html: %v", err)
	}
	srv, ts, _, _ := newAuthTestServer(t, ServerOptions{AuthToken: "matrix-bearer-token"}, distDir)

	// Obtain cookie and CSRF token exclusively via public HTTP endpoints so tests do not depend on internal token fields.
	idxRes, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	idxRes.Body.Close()
	var sid *http.Cookie
	for _, c := range idxRes.Cookies() {
		if c.Name == sessionCookieName {
			sid = c
		}
	}
	if sid == nil {
		t.Fatal("expected starline_sid cookie from GET /")
	}
	sessReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/session", nil)
	sessReq.AddCookie(sid)
	sessRes, err := http.DefaultClient.Do(sessReq)
	if err != nil {
		t.Fatalf("GET /api/session: %v", err)
	}
	var sess SessionResponse
	_ = json.NewDecoder(sessRes.Body).Decode(&sess)
	sessRes.Body.Close()
	if sessRes.StatusCode != http.StatusOK || sess.CSRFToken == "" {
		t.Fatalf("unexpected /api/session: status=%d body=%+v", sessRes.StatusCode, sess)
	}

	do := func(method, path, host, body, contentType string, headers map[string]string, useCookie bool) *http.Response {
		t.Helper()
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, _ := http.NewRequest(method, ts.URL+path, rdr)
		if host != "" {
			req.Host = host
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		if useCookie {
			req.AddCookie(sid)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s (host=%q): %v", method, path, host, err)
		}
		return res
	}

	// Valid Bearer + spoofed Host -> 403.
	res := do(http.MethodGet, "/api/overview", "evil.example:9099", "", "", map[string]string{
		"Authorization": "Bearer " + srv.AuthToken(),
	}, false)
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("valid Bearer + bad Host: got %d, want 403", res.StatusCode)
	}

	// Valid Cookie+CSRF + spoofed Host -> 403.
	res = do(http.MethodPost, "/api/system/cleanup", "evil.example:9099", "{}", "application/json", map[string]string{
		csrfHeaderName: sess.CSRFToken,
	}, true)
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("valid Cookie+CSRF + bad Host: got %d, want 403", res.StatusCode)
	}

	// Valid Bearer + IPv6 loopback Host -> 200.
	res = do(http.MethodGet, "/api/overview", "[::1]:9099", "", "", map[string]string{
		"Authorization": "Bearer " + srv.AuthToken(),
	}, false)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("valid Bearer + [::1]:9099 Host: got %d, want 200", res.StatusCode)
	}

	// OPTIONS with spoofed Host -> 403.
	res = do(http.MethodOptions, "/api/overview", "evil.example:9099", "", "", nil, false)
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("OPTIONS bad Host: got %d, want 403", res.StatusCode)
	}

	// Non-API mutating request guards.
	res = do(http.MethodPost, "/not-api", "", "{}", "application/json", nil, false)
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauth non-API POST: got %d, want 401", res.StatusCode)
	}
	res = do(http.MethodPost, "/not-api", "evil.example:9099", "{}", "application/json", map[string]string{
		"Authorization": "Bearer " + srv.AuthToken(),
	}, false)
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("non-API POST bad Host: got %d, want 403", res.StatusCode)
	}
	res = do(http.MethodPost, "/not-api", "", "{}", "application/json", map[string]string{
		"Authorization":  "Bearer " + srv.AuthToken(),
		"Sec-Fetch-Site": "cross-site",
	}, false)
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("non-API POST cross-site: got %d, want 403", res.StatusCode)
	}
	res = do(http.MethodPost, "/not-api", "", "{}", "application/json", map[string]string{
		"Authorization": "Bearer " + srv.AuthToken(),
		"Origin":        "https://evil.example",
	}, false)
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("non-API POST forged Origin: got %d, want 403", res.StatusCode)
	}

	// Theme content-type allowlists.
	res = do(http.MethodPut, "/api/theme/custom.css", "", "body{}", "text/html", map[string]string{
		"Authorization": "Bearer " + srv.AuthToken(),
	}, false)
	res.Body.Close()
	if res.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("PUT /api/theme/custom.css text/html: got %d, want 415", res.StatusCode)
	}
	res = do(http.MethodPut, "/api/theme/custom.css", "", "body{}", "text/css", map[string]string{
		"Authorization": "Bearer " + srv.AuthToken(),
	}, false)
	res.Body.Close()
	if res.StatusCode == http.StatusUnsupportedMediaType {
		t.Errorf("PUT /api/theme/custom.css text/css unexpectedly rejected with 415")
	}
	res = do(http.MethodPost, "/api/theme/assets", "", "a=1", "application/x-www-form-urlencoded", map[string]string{
		"Authorization": "Bearer " + srv.AuthToken(),
	}, false)
	res.Body.Close()
	if res.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("POST /api/theme/assets form-urlencoded: got %d, want 415", res.StatusCode)
	}
	res = do(http.MethodPost, "/api/theme/assets", "", "--abc--\r\n", "multipart/form-data; boundary=abc", map[string]string{
		"Authorization": "Bearer " + srv.AuthToken(),
	}, false)
	res.Body.Close()
	if res.StatusCode == http.StatusUnsupportedMediaType {
		t.Errorf("POST /api/theme/assets multipart/form-data unexpectedly rejected with 415")
	}

	// DELETE empty body bypasses Content-Type requirement; DELETE with body enforces it.
	res = do(http.MethodDelete, "/api/settings/detection", "", "", "", map[string]string{
		"Authorization": "Bearer " + srv.AuthToken(),
	}, false)
	res.Body.Close()
	if res.StatusCode == http.StatusUnsupportedMediaType {
		t.Errorf("DELETE empty body unexpectedly rejected with 415")
	}
	res = do(http.MethodDelete, "/api/settings/detection", "", "x=1", "text/plain", map[string]string{
		"Authorization": "Bearer " + srv.AuthToken(),
	}, false)
	res.Body.Close()
	if res.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("DELETE with non-JSON body: got %d, want 415", res.StatusCode)
	}

	// Invalid Authorization header on /api/health returns minimal liveness (200 {ok:true}) without leaking metadata.
	res = do(http.MethodGet, "/api/health", "", "", "", map[string]string{
		"Authorization": "Bearer invalid-token",
	}, false)
	var hMap map[string]any
	_ = json.NewDecoder(res.Body).Decode(&hMap)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || len(hMap) != 1 || hMap["ok"] != true {
		t.Errorf("invalid Bearer on /api/health: status=%d body=%v, want 200 {ok:true}", res.StatusCode, hMap)
	}
}

func TestDecodeJSONBodyBoundaries(t *testing.T) {
	type payload struct {
		Name string `json:"name"`
	}

	t.Run("valid", func(t *testing.T) {
		var dst payload
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"ok"}`))
		rec := httptest.NewRecorder()
		if err := decodeJSONBody(rec, req, 64, &dst, true); err != nil || dst.Name != "ok" {
			t.Fatalf("got dst=%+v err=%v", dst, err)
		}
	})

	t.Run("empty_body", func(t *testing.T) {
		var dst payload
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("   "))
		rec := httptest.NewRecorder()
		if err := decodeJSONBody(rec, req, 64, &dst, true); err != nil {
			t.Fatalf("empty body unexpected err=%v", err)
		}
	})

	t.Run("trailing_garbage", func(t *testing.T) {
		var dst payload
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"ok"}{"extra":1}`))
		rec := httptest.NewRecorder()
		if err := decodeJSONBody(rec, req, 64, &dst, true); err == nil {
			t.Fatal("expected error for trailing JSON content")
		}
	})

	t.Run("unknown_field", func(t *testing.T) {
		var dst payload
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"ok","evil":true}`))
		rec := httptest.NewRecorder()
		if err := decodeJSONBody(rec, req, 64, &dst, true); err == nil {
			t.Fatal("expected error for unknown field")
		}
	})

	t.Run("oversized", func(t *testing.T) {
		var dst payload
		big := `{"name":"` + strings.Repeat("a", 128) + `"}`
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(big))
		rec := httptest.NewRecorder()
		if err := decodeJSONBody(rec, req, 32, &dst, true); err == nil {
			t.Fatal("expected MaxBytesReader error for oversized body")
		}
	})
}

