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
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"starline/internal/cfgcheck"
	"starline/internal/collector"
	"starline/internal/config"
	"starline/internal/kernel"
	"starline/internal/logging"
	"starline/internal/mihomo"
	"starline/internal/redact"
	"starline/internal/rules"
	"starline/internal/store"
)

type mockAPIEnv struct {
	t         *testing.T
	st        *store.Store
	logs      *logging.Manager
	mc        *mihomo.Client
	tracker   *collector.ConnTracker
	pp        *collector.ProxyPoller
	checker   *cfgcheck.Checker
	srv       *Server
	ts        *httptest.Server
	csrfToken string

	mu            sync.Mutex
	proxies       map[string]mihomo.ProxyInfo
	mode          string
	closedIDs     []string
	delayHitCount int
	checkFail     bool
}

func newMockAPIEnv(t *testing.T) *mockAPIEnv {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "phase1_api.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	logs, err := logging.NewManager(t.TempDir(), "info")
	if err != nil {
		t.Fatalf("logging.NewManager: %v", err)
	}
	logs.AttachStore(st)
	t.Cleanup(func() { _ = logs.Close() })

	env := &mockAPIEnv{
		t:    t,
		st:   st,
		logs: logs,
		mode: "rule",
		proxies: map[string]mihomo.ProxyInfo{
			"AI-Primary": {
				Name: "AI-Primary", Type: "Selector", Now: "AI-Failover",
				All: []string{"AI-Failover", "Exit-Primary"}, Alive: true,
			},
			"AI-Failover": {
				Name: "AI-Failover", Type: "Fallback", Now: "Exit-Primary",
				Fixed:   "Exit-Primary",
				TestURL: "http://198.51.100.77:8080/generate_204?token=abc123",
				All:     []string{"Exit-Primary", "Exit-Backup"}, Alive: true,
			},
			"Exit-Primary": {
				Name: "Exit-Primary", Type: "VLESS", Alive: true,
				DialerProxy: "Relay-A",
				History:     []mihomo.DelayHistory{{Time: time.Now().UTC().Format(time.RFC3339Nano), Delay: 210}},
			},
			"Exit-Backup": {
				Name: "Exit-Backup", Type: "VLESS", Alive: true,
				DialerProxy: "Relay-B",
			},
			"Relay-A": {
				Name: "Relay-A", Type: "Selector", Now: "Relay-Fallback", All: []string{"Relay-Fallback", "Edge-HK"}, Alive: true,
			},
			"Relay-Fallback": {
				Name: "Relay-Fallback", Type: "Fallback", Now: "Edge-HK", All: []string{"Edge-HK"}, Alive: true,
			},
			"Relay-B": {
				Name: "Relay-B", Type: "Fallback", Now: "Edge-HK", All: []string{"Edge-HK"}, Alive: true,
			},
			"Edge-HK": {
				Name: "Edge-HK", Type: "Trojan", Alive: true,
				History: []mihomo.DelayHistory{{Time: time.Now().UTC().Format(time.RFC3339Nano), Delay: 85}},
			},
			"Pool-Asia": {
				Name: "Pool-Asia", Type: "URLTest", Now: "Edge-HK", All: []string{"Edge-HK"}, Alive: true,
				ProviderName: "bulk-provider",
			},
			"Custom-Group": {
				Name: "Custom-Group", Type: "Selector", Now: "Edge-HK", All: []string{"Edge-HK"}, Alive: true,
			},
			"Hidden-Group": {
				Name: "Hidden-Group", Type: "Selector", Now: "Edge-HK", All: []string{"Edge-HK"}, Alive: true, Hidden: true,
			},
			"Direct-Group": {
				Name: "Direct-Group", Type: "Selector", Now: "DIRECT", All: []string{"DIRECT"}, Alive: true,
			},
		},
	}

	mockMihomo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env.mu.Lock()
		defer env.mu.Unlock()

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/version":
			_ = json.NewEncoder(w).Encode(map[string]any{"meta": true, "version": "v1.19.35"})
		case r.Method == http.MethodGet && r.URL.Path == "/connections":
			_ = json.NewEncoder(w).Encode(mihomo.ConnectionsSnapshot{
				Connections: []mihomo.Connection{
					{
						ID:       "conn-ai-1",
						Start:    time.Now().UTC().Add(-62 * time.Second).Format(time.RFC3339Nano),
						Upload:   1000,
						Download: 2000,
						Chains:   []string{"Exit-Primary", "AI-Failover", "AI-Primary"},
						Rule:     "RULE-SET",
						Payload:  "ai-endpoints",
						Metadata: mihomo.Metadata{Host: "api.example.com", DestinationPort: "443", Network: "tcp", Process: "client.exe"},
					},
					{
						ID:       "conn-other-2",
						Start:    time.Now().UTC().Add(-15 * time.Second).Format(time.RFC3339Nano),
						Upload:   50,
						Download: 120,
						Chains:   []string{"Edge-HK", "Custom-Group"},
						Metadata: mihomo.Metadata{Host: "example.org", DestinationPort: "443", Network: "tcp", Process: "curl.exe"},
					},
				},
			})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/connections/"):
			id := strings.TrimPrefix(r.URL.Path, "/connections/")
			env.closedIDs = append(env.closedIDs, id)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/proxies":
			_ = json.NewEncoder(w).Encode(mihomo.ProxiesResponse{Proxies: env.proxies})
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/proxies/"):
			g, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/proxies/"))
			var body struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			info, ok := env.proxies[g]
			if !ok {
				http.NotFound(w, r)
				return
			}
			info.Now = body.Name
			if info.Type == "Fallback" || info.Type == "URLTest" {
				info.Fixed = body.Name
			}
			env.proxies[g] = info
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/proxies/"):
			g, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/proxies/"))
			info, ok := env.proxies[g]
			if !ok {
				http.NotFound(w, r)
				return
			}
			info.Fixed = ""
			env.proxies[g] = info
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/proxies/") && strings.HasSuffix(r.URL.Path, "/delay"):
			env.delayHitCount++
			_ = json.NewEncoder(w).Encode(map[string]int{"delay": 123})
		case r.Method == http.MethodGet && r.URL.Path == "/configs":
			_ = json.NewEncoder(w).Encode(map[string]any{"mode": env.mode, "mixed-port": 7897, "log-level": "info", "tun": map[string]bool{"enable": true}})
		case r.Method == http.MethodPatch && r.URL.Path == "/configs":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if m := body["mode"]; m != "" {
				env.mode = m
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/rules":
			_ = json.NewEncoder(w).Encode(mihomo.RulesResponse{
				Rules: []mihomo.Rule{
					{Type: "IP-CIDR", Payload: "203.0.113.0/24", Proxy: "DIRECT"},
					{Type: "DOMAIN-SUFFIX", Payload: "api.example.com", Proxy: "AI-Primary"},
					{Type: "MATCH", Payload: "", Proxy: "Default-Route"},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/providers/rules":
			_ = json.NewEncoder(w).Encode(mihomo.RuleProvidersResponse{
				Providers: map[string]mihomo.RuleProvider{
					"ai-endpoints": {Name: "ai-endpoints", Behavior: "domain", RuleCount: 12},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(mockMihomo.Close)

	redact.SetBlacklist([]string{"SUPER-SECRET-TOKEN-999"})
	t.Cleanup(func() { redact.SetBlacklist(nil) })

	env.mc = mihomo.NewClient(mockMihomo.URL, "SUPER-SECRET-TOKEN-999")
	env.tracker = collector.NewConnTracker(env.mc, st, time.Hour)
	env.pp = collector.NewProxyPoller(env.mc, st, time.Hour)

	ctx := context.Background()
	env.tracker.PollOnce(ctx)
	env.pp.PollOnce(ctx)

	repoDir := t.TempDir()
	repoYAML := filepath.Join(repoDir, "repo.yaml")
	minimalYAML := `dns:
  nameserver:
    - "https://1.1.1.1/dns-query#Pool-Asia"
profile:
  store-selected: true
proxies:
  - name: "Exit-Primary"
    type: vless
    dialer-proxy: "Relay-A"
proxy-groups:
  - name: "AI-Primary"
    type: select
    proxies: ["AI-Failover"]
  - name: "AI-Failover"
    type: fallback
    lazy: false
    proxies: ["Exit-Primary"]
  - name: "Relay-A"
    type: select
    proxies: ["Relay-Fallback"]
  - name: "Relay-Fallback"
    type: fallback
    lazy: false
    exclude-filter: "info|expired"
    proxies: ["Edge-HK"]
  - name: "Pool-Asia"
    type: url-test
    lazy: false
    exclude-filter: "info|expired"
    use: ["bulk-provider"]
rules:
  - "DOMAIN-SUFFIX,api.example.com,AI-Primary"
  - "MATCH,Default-Route"
`
	if err := os.WriteFile(repoYAML, []byte(minimalYAML), 0o600); err != nil {
		t.Fatalf("write minimal repo.yaml: %v", err)
	}
	deployStub := filepath.Join(repoDir, "deploy.ps1")
	if err := os.WriteFile(deployStub, []byte("# stub\n"), 0o600); err != nil {
		t.Fatalf("write deploy stub: %v", err)
	}
	cfg := config.Config{
		MihomoURL:          mockMihomo.URL,
		MihomoExePath:      "mihomo.exe",
		ClashProfilesDir:   repoDir,
		RepoConfigPath:     repoYAML,
		ValidateScriptPath: filepath.Join(repoDir, "validate.py"),
		DeployScriptPath:   deployStub,
	}
	checker := cfgcheck.NewChecker(cfg, env.mc)
	checker.SetCooldown(5 * time.Second)
	checker.SetRunner(func(ctx context.Context, name string, args ...string) (string, string, error) {
		env.mu.Lock()
		fail := env.checkFail
		env.mu.Unlock()

		joined := strings.Join(args, " ")
		if strings.Contains(joined, "validate.py") {
			if fail {
				return "PASS: 1 | WARN: 0 | FAIL: 2\nRAW SECRET SUPER-SECRET-TOKEN-999", "raw stderr", errors.New("exit 1")
			}
			return "PASS: 37 | WARN: 0 | FAIL: 0", "", nil
		}
		if strings.Contains(joined, "deploy.ps1") {
			return "Verified remote sub -> HTTP 200, 12345 bytes, 107 rules. /sub-abcdef123456.yaml", "", nil
		}
		// mihomo -t
		if fail {
			return "", "bad syntax SUPER-SECRET-TOKEN-999", errors.New("syntax error")
		}
		return "configuration file test is successful", "", nil
	})
	env.checker = checker

	meta := &config.PolicyMeta{
		StoreSelected: true,
		ProxyGroups: []config.ProxyGroupMeta{
			{Name: "AI-Primary", Type: "Selector", ConfiguredFirst: "Exit-Primary", Proxies: []string{"Exit-Primary", "AI-Failover"}},
			{Name: "Pool-Asia", Type: "URLTest", Use: []string{"bulk-provider"}},
		},
		Proxies: []config.ProxyNodeMeta{
			{Name: "Exit-Primary", Type: "VLESS", DialerProxy: "Relay-A"},
			{Name: "Exit-Backup", Type: "VLESS", DialerProxy: "Relay-B"},
		},
		RuleProviders: map[string]config.RuleProviderMeta{
			"ai-endpoints": {Name: "ai-endpoints", Behavior: "domain", Path: "./ruleset/ai-endpoints.yaml"},
		},
	}

	profile := config.Profile{
		Name: "test-profile",
		Classification: config.ProfileClassify{
			PriorityGroups: []string{"AI-Primary", "Custom-Group"},
			NoiseGroups:    []string{"AdBlock"},
			NoiseHosts:     []string{"telemetry.example.com"},
		},
		Isolation: []config.IsolationRule{
			{
				ID:                 "ai_single_exit",
				Name:               "AI Single Exit",
				Groups:             []string{"AI-Primary", "AI-Failover"},
				AllowedProxies:     []string{"AI-Failover", "Exit-Primary", "Exit-Backup"},
				ForbiddenProviders: []string{"bulk-provider"},
			},
		},
		UI: config.ProfileUI{
			DefaultGroup:    "AI-Primary",
			ProbeTargets:    []string{"www.gstatic.com", "cp.cloudflare.com"},
			HostFilterChips: []string{"api.example.com"},
			ZashboardURL:    "http://127.0.0.1:9097/ui/",
		},
	}

	env.srv = NewServerWithDeps(Deps{
		Store:         st,
		Tracker:       env.tracker,
		Proxies:       env.pp,
		Mihomo:        env.mc,
		MihomoURL:     mockMihomo.URL,
		Kernel:        kernel.NewExternalMihomoAdapter(env.mc, mockMihomo.URL),
		Logs:          logs,
		PolicyMeta:    meta,
		RepoRules:     []string{"DOMAIN-SUFFIX,api.example.com,AI-Primary", "MATCH,Default-Route"},
		RuleMatcher:   rules.NewMatcher(""),
		Checker:       checker,
		Profile:       &profile,
		ProfileLoaded: true,
		Options:       ServerOptions{AllowDevCORS: true},
	})
	env.ts = httptest.NewServer(env.srv.Handler())
	t.Cleanup(env.ts.Close)

	sessReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/api/session", nil)
	sessReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: env.srv.csrfToken})
	resp, err := http.DefaultClient.Do(sessReq)
	if err != nil {
		t.Fatalf("GET /api/session: %v", err)
	}
	var sess SessionResponse
	_ = json.NewDecoder(resp.Body).Decode(&sess)
	resp.Body.Close()
	if len(sess.CSRFToken) != 64 {
		t.Fatalf("expected 64-char hex CSRF token, got len=%d (%q)", len(sess.CSRFToken), sess.CSRFToken)
	}
	env.csrfToken = sess.CSRFToken
	return env
}

func testBearerGet(t *testing.T, token, rawURL string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return http.DefaultClient.Do(req)
}

func (e *mockAPIEnv) get(path string) (*http.Response, error) {
	e.t.Helper()
	return testBearerGet(e.t, e.srv.AuthToken(), e.ts.URL+path)
}

func (e *mockAPIEnv) doReq(method, path string, body any, headers map[string]string) (*http.Response, []byte) {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			e.t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.ts.URL+path, reader)
	if err != nil {
		e.t.Fatalf("NewRequest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hasOrigin := false
	hasAuth := false
	for k, v := range headers {
		req.Header.Set(k, v)
		if strings.EqualFold(k, "Origin") {
			hasOrigin = true
		}
		if strings.EqualFold(k, "Authorization") {
			hasAuth = true
		}
	}
	if !hasAuth {
		if hasOrigin {
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: e.srv.csrfToken})
		} else {
			req.Header.Set("Authorization", "Bearer "+e.srv.AuthToken())
		}
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	data, _ := io.ReadAll(res.Body)
	res.Body.Close()
	return res, data
}

func TestNewHTTPServerNoWriteTimeout(t *testing.T) {
	s := NewHTTPServer("127.0.0.1:0", http.NewServeMux())
	if s.WriteTimeout != 0 {
		t.Fatalf("expected WriteTimeout=0 for SSE safety, got %v", s.WriteTimeout)
	}
	if s.ReadHeaderTimeout != 10*time.Second {
		t.Fatalf("expected ReadHeaderTimeout=10s, got %v", s.ReadHeaderTimeout)
	}
	if s.IdleTimeout != 60*time.Second {
		t.Fatalf("expected IdleTimeout=60s, got %v", s.IdleTimeout)
	}
}

func TestSecurityMiddlewareCSRFHostSecFetchSite(t *testing.T) {
	env := newMockAPIEnv(t)

	// 1. Disallowed Host header must return 403.
	req, _ := http.NewRequest(http.MethodPut, env.ts.URL+"/api/mode", bytes.NewReader([]byte(`{"mode":"global"}`)))
	req.Host = "evil.example.com:9099"
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("bad host request: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for bad Host, got %d", res.StatusCode)
	}

	// 2. Sec-Fetch-Site: cross-site must return 403.
	res, _ = env.doReq(http.MethodPut, "/api/mode", map[string]string{"mode": "global"}, map[string]string{
		"Sec-Fetch-Site": "cross-site",
	})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site Sec-Fetch-Site, got %d", res.StatusCode)
	}

	// 3. Missing Content-Type: application/json must return 415.
	req, _ = http.NewRequest(http.MethodPut, env.ts.URL+"/api/mode", bytes.NewReader([]byte(`mode=global`)))
	req.Header.Set("Authorization", "Bearer "+env.srv.AuthToken())
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("bad content-type request: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for non-JSON Content-Type, got %d", res.StatusCode)
	}

	// 4. Origin header without CSRF token must return 403.
	res, _ = env.doReq(http.MethodPut, "/api/mode", map[string]string{"mode": "global"}, map[string]string{
		"Origin": "http://127.0.0.1:5173",
	})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for Origin without CSRF, got %d", res.StatusCode)
	}

	// 5. Disallowed Origin even with CSRF token must return 403.
	res, _ = env.doReq(http.MethodPut, "/api/mode", map[string]string{"mode": "global"}, map[string]string{
		"Origin":       "http://evil.example.com",
		"X-Starline-CSRF": env.csrfToken,
	})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for disallowed Origin, got %d", res.StatusCode)
	}

	// 6. Valid dev Origin + matching CSRF succeeds with strict CORS header.
	res, raw := env.doReq(http.MethodPut, "/api/mode", map[string]string{"mode": "global"}, map[string]string{
		"Origin":       "http://127.0.0.1:5173",
		"X-Starline-CSRF": env.csrfToken,
	})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with valid CSRF, got %d body=%s", res.StatusCode, raw)
	}
	if got := res.Header.Get("Access-Control-Allow-Origin"); got != "http://127.0.0.1:5173" {
		t.Fatalf("expected strict CORS origin header, got %q", got)
	}

	// 7. CLI without Origin (still valid Host + JSON Content-Type) succeeds.
	res, raw = env.doReq(http.MethodPut, "/api/mode", map[string]string{"mode": "rule"}, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for CLI mode switch, got %d body=%s", res.StatusCode, raw)
	}
}

func TestDelaySSRFRejectionAndPreset(t *testing.T) {
	env := newMockAPIEnv(t)

	// Arbitrary url field MUST be rejected (400).
	res, raw := env.doReq(http.MethodPost, "/api/proxies/delay", map[string]any{
		"name": "Edge-HK",
		"url":  "http://169.254.169.254/latest/meta-data",
	}, nil)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for arbitrary url, got %d body=%s", res.StatusCode, raw)
	}

	// Unknown preset MUST be rejected (400).
	res, raw = env.doReq(http.MethodPost, "/api/proxies/delay", map[string]any{
		"name":   "Edge-HK",
		"preset": "http://internal.local",
	}, nil)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid preset, got %d body=%s", res.StatusCode, raw)
	}

	// Valid preset works.
	res, raw = env.doReq(http.MethodPost, "/api/proxies/delay", map[string]any{
		"group":      "AI-Primary",
		"preset":     "cloudflare_204",
		"timeout_ms": 3000,
	}, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for valid delay preset, got %d body=%s", res.StatusCode, raw)
	}
	var resp DelayTestResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal delay resp: %v", err)
	}
	if len(resp.Results) != 2 {
		t.Fatalf("expected 2 delay results, got %d", len(resp.Results))
	}
}

func TestCloseConnectionsConfirmationAndDryRun(t *testing.T) {
	env := newMockAPIEnv(t)

	// scope=all without confirm MUST return 400.
	res, raw := env.doReq(http.MethodPost, "/api/connections/close", map[string]any{
		"scope": "all",
	}, nil)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for scope=all without confirm, got %d body=%s", res.StatusCode, raw)
	}

	// dry_run=true returns matched_count & preview without closing, and writes audit result=dry_run.
	res, raw = env.doReq(http.MethodPost, "/api/connections/close", map[string]any{
		"scope":   "all",
		"dry_run": true,
	}, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for dry_run, got %d body=%s", res.StatusCode, raw)
	}
	var dry CloseConnectionsResponse
	_ = json.Unmarshal(raw, &dry)
	if !dry.DryRun || dry.MatchedCount != 2 || dry.ClosedCount != 0 {
		t.Fatalf("unexpected dry_run resp: %+v", dry)
	}

	audits, err := env.st.QueryControlAudit(context.Background(), time.Now().Add(-time.Minute), "conn.close_bulk", 10)
	if err != nil {
		t.Fatalf("QueryControlAudit: %v", err)
	}
	foundDry := false
	for _, a := range audits {
		if a.Result == "dry_run" {
			foundDry = true
		}
	}
	if !foundDry {
		t.Fatalf("expected control_audit row with result=dry_run, got %+v", audits)
	}

	// Real close with confirm="close_all".
	res, raw = env.doReq(http.MethodPost, "/api/connections/close", map[string]any{
		"scope":   "all",
		"confirm": "close_all",
	}, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for confirmed close_all, got %d body=%s", res.StatusCode, raw)
	}
	var closed CloseConnectionsResponse
	_ = json.Unmarshal(raw, &closed)
	if closed.ClosedCount != 2 {
		t.Fatalf("expected ClosedCount=2, got %+v", closed)
	}
}

func TestRoutingPreferencesSkipLeafNodes(t *testing.T) {
	env := newMockAPIEnv(t)
	env.srv.profile.UI.DefaultGroup = "Exit-Primary"
	env.srv.profile.Classification.PriorityGroups = []string{"Edge-HK", "Custom-Group"}
	res, raw := env.doReq(http.MethodGet, "/api/routing?window=15m", nil, nil)
	var rt RoutingResponse
	if res.StatusCode != http.StatusOK || json.Unmarshal(raw, &rt) != nil || rt.Group == nil || rt.Group.Name != "Custom-Group" {
		t.Fatalf("expected first valid policy group, got status=%d group=%+v", res.StatusCode, rt.Group)
	}
}

func TestRoutingPayloadAndSoftSort(t *testing.T) {
	env := newMockAPIEnv(t)

	// Overview must soft-sort: priority groups first AND unknown non-hidden group included; hidden excluded.
	res, raw := env.doReq(http.MethodGet, "/api/overview?window=24h", nil, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("overview status=%d", res.StatusCode)
	}
	var ov OverviewResponse
	_ = json.Unmarshal(raw, &ov)
	foundCustom := false
	foundHidden := false
	for _, c := range ov.CurrentChains {
		if c.Group == "Custom-Group" {
			foundCustom = true
		}
		if c.Group == "Hidden-Group" {
			foundHidden = true
		}
	}
	if !foundCustom || foundHidden {
		t.Fatalf("overview soft-sort mismatch: foundCustom=%v foundHidden=%v chains=%+v", foundCustom, foundHidden, ov.CurrentChains)
	}

	// Routing payload for AI-Primary with configured isolation profile.
	res, raw = env.doReq(http.MethodGet, "/api/routing?group=AI-Primary&window=15m", nil, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("routing status=%d body=%s", res.StatusCode, raw)
	}
	var rt RoutingResponse
	if err := json.Unmarshal(raw, &rt); err != nil {
		t.Fatalf("unmarshal routing: %v", err)
	}
	if rt.IsolationStatus != "isolated" {
		t.Fatalf("expected isolation_status=isolated, got %q (rationale=%q)", rt.IsolationStatus, rt.Rationale)
	}
	if !strings.Contains(rt.Rationale, "AI Single Exit") {
		t.Fatalf("expected generic rule name in rationale, got %q", rt.Rationale)
	}
	if rt.Group == nil || !rt.Group.CacheDiverged || !rt.Group.StoreSelected {
		t.Fatalf("expected cache_diverged=true & store_selected=true, got %+v", rt.Group)
	}
	if rt.Activity.Scope != "group" || rt.Activity.Bucketed {
		t.Fatalf("expected hot group activity, got %+v", rt.Activity)
	}
	hasHopTree := false
	for _, c := range rt.Candidates {
		if c.IsActive && len(c.HopTree) > 0 {
			hasHopTree = true
		}
	}
	if !hasHopTree {
		t.Fatalf("expected active candidate hop_tree, got %+v", rt.Candidates)
	}
}

func TestSwitchUnpinRulesLogsSSE(t *testing.T) {
	env := newMockAPIEnv(t)

	// Switch & Unpin Fallback group.
	targetGroup := url.PathEscape("AI-Failover")
	res, raw := env.doReq(http.MethodPut, "/api/proxies/"+targetGroup, map[string]any{
		"target":      "Exit-Backup",
		"close_conns": false,
	}, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("switch status=%d body=%s", res.StatusCode, raw)
	}
	var sw SwitchProxyResponse
	_ = json.Unmarshal(raw, &sw)
	if sw.Now != "Exit-Backup" || sw.Fixed != "Exit-Backup" {
		t.Fatalf("unexpected switch response: %+v", sw)
	}

	res, raw = env.doReq(http.MethodDelete, "/api/proxies/"+targetGroup+"/fixed", nil, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("unpin status=%d body=%s", res.StatusCode, raw)
	}
	var up UnpinProxyResponse
	_ = json.Unmarshal(raw, &up)
	if up.Fixed != "" {
		t.Fatalf("expected empty fixed after unpin, got %q", up.Fixed)
	}

	// Rules & ambiguous sequential match.
	res, raw = env.doReq(http.MethodGet, "/api/rules", nil, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("rules status=%d body=%s", res.StatusCode, raw)
	}
	res, raw = env.doReq(http.MethodGet, "/api/rules/match?target=api.example.com&port=443&network=tcp", nil, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("rules/match status=%d body=%s", res.StatusCode, raw)
	}
	var mr RuleMatchResponse
	_ = json.Unmarshal(raw, &mr)
	if mr.Exact || mr.Confidence != "ambiguous" || len(mr.PriorSkippedRules) == 0 {
		t.Fatalf("expected ambiguous downgrade due to prior IP-CIDR, got %+v", mr)
	}

	// SSE /api/logs/stream.
	streamCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, env.ts.URL+"/api/logs/stream", nil)
	req.Header.Set("Authorization", "Bearer "+env.srv.AuthToken())
	sseResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/logs/stream: %v", err)
	}
	defer sseResp.Body.Close()
	if !strings.HasPrefix(sseResp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected text/event-stream, got %q", sseResp.Header.Get("Content-Type"))
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		env.logs.Info("system", "sse hello with SUPER-SECRET-TOKEN-999")
	}()
	reader := bufio.NewReader(sseResp.Body)
	gotEvent := false
	for {
		line, err := reader.ReadString('\n')
		if strings.Contains(line, "SUPER-SECRET-TOKEN-999") {
			t.Fatalf("secret leaked over SSE: %s", line)
		}
		if strings.Contains(line, "sse hello") {
			gotEvent = true
			break
		}
		if err != nil {
			break
		}
	}
	if !gotEvent {
		t.Fatalf("did not receive expected SSE log event")
	}
}

func TestConfigCheckCooldownAndPublishGating(t *testing.T) {
	env := newMockAPIEnv(t)

	// Publish without confirm -> 400.
	res, raw := env.doReq(http.MethodPost, "/api/config/publish", map[string]any{}, nil)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 without confirm, got %d body=%s", res.StatusCode, raw)
	}

	// Publish when check fails -> 409 Conflict (and secret redacted!).
	env.mu.Lock()
	env.checkFail = true
	env.mu.Unlock()
	res, raw = env.doReq(http.MethodPost, "/api/config/publish", map[string]any{"confirm": "publish"}, nil)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on failed check, got %d body=%s", res.StatusCode, raw)
	}
	if bytes.Contains(raw, []byte("SUPER-SECRET-TOKEN-999")) {
		t.Fatalf("secret leaked in publish 409 response")
	}

	// Check directly when failing -> cooldown triggers 429 on immediate repeat.
	env.checker.SetCooldown(5 * time.Second)
	res, raw = env.doReq(http.MethodPost, "/api/config/check", map[string]any{}, nil)
	if res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 during cooldown, got %d body=%s", res.StatusCode, raw)
	}

	// Clear cooldown and make check succeed -> publish succeeds with zero leaked sub route.
	env.mu.Lock()
	env.checkFail = false
	env.mu.Unlock()
	env.checker.SetCooldown(0)
	res, raw = env.doReq(http.MethodPost, "/api/config/publish", map[string]any{"confirm": "publish", "skip_fetch": true}, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on passing publish, got %d body=%s", res.StatusCode, raw)
	}
	if bytes.Contains(raw, []byte("/sub-abcdef123456.yaml")) {
		t.Fatalf("sub route leaked in publish response: %s", raw)
	}
	var pub ConfigPublishResponse
	_ = json.Unmarshal(raw, &pub)
	if !pub.OK || pub.HTTPStatus != 200 || pub.Bytes != 12345 || pub.RuleCount != 107 || pub.AuditID == 0 {
		t.Fatalf("unexpected publish resp: %+v", pub)
	}
}

func TestProxiesRedactsTestURL(t *testing.T) {
	env := newMockAPIEnv(t)

	res, raw := env.doReq(http.MethodGet, "/api/proxies", nil, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/proxies status=%d body=%s", res.StatusCode, raw)
	}
	if bytes.Contains(raw, []byte("198.51.100.77")) {
		t.Fatalf("IPv4 literal leaked in /api/proxies test_url: %s", raw)
	}
	if bytes.Contains(raw, []byte("token=abc123")) {
		t.Fatalf("query token leaked in /api/proxies test_url: %s", raw)
	}
	var resp ProxiesResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal /api/proxies: %v", err)
	}
	found := false
	for _, g := range resp.Groups {
		if g.Name == "AI-Failover" {
			found = true
			if g.TestURL == "" {
				t.Fatalf("expected redacted non-empty test_url for AI-Failover")
			}
			if strings.Contains(g.TestURL, "198.51.100.77") || strings.Contains(g.TestURL, "abc123") {
				t.Fatalf("unredacted test_url: %q", g.TestURL)
			}
		}
	}
	if !found {
		t.Fatalf("expected AI-Failover in /api/proxies response")
	}
}

func TestRuntimeConfigUIBlockProfileAndGeneric(t *testing.T) {
	// Configured-profile mode.
	env := newMockAPIEnv(t)
	res, raw := env.doReq(http.MethodGet, "/api/config/runtime", nil, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/config/runtime status=%d body=%s", res.StatusCode, raw)
	}
	var rt RuntimeConfigResponse
	if err := json.Unmarshal(raw, &rt); err != nil {
		t.Fatalf("unmarshal runtime: %v", err)
	}
	if !rt.UI.ProfileLoaded || rt.UI.ProfileName != "test-profile" || rt.UI.DefaultGroup != "AI-Primary" {
		t.Fatalf("unexpected runtime.ui: %+v", rt.UI)
	}
	if !rt.UI.HasValidateScript || !rt.UI.HasDeployScript {
		t.Fatalf("expected scripts detected: %+v", rt.UI)
	}
	if len(rt.UI.ProbeTargets) != 2 || len(rt.UI.HostFilterChips) != 1 || rt.UI.ZashboardURL != "http://127.0.0.1:9097/ui/" {
		t.Fatalf("unexpected UI lists/url: %+v", rt.UI)
	}
	if len(rt.UI.NoiseGroups) != 1 || len(rt.UI.NoiseHosts) != 1 {
		t.Fatalf("unexpected noise filters: %+v", rt.UI)
	}

	// Zero-profile generic mode: non-nil empty slices, profile_loaded=false, isolation_status=unknown.
	zeroSrv := NewServerWithDeps(Deps{
		Store:     env.st,
		Tracker:   env.tracker,
		Proxies:   env.pp,
		Mihomo:    env.mc,
		MihomoURL: "http://127.0.0.1:9097",
	})
	zeroTS := httptest.NewServer(zeroSrv.Handler())
	defer zeroTS.Close()

	zRes, err := testBearerGet(t, zeroSrv.AuthToken(), zeroTS.URL+"/api/config/runtime")
	if err != nil {
		t.Fatalf("GET zero runtime: %v", err)
	}
	defer zRes.Body.Close()
	zRaw, _ := io.ReadAll(zRes.Body)
	if bytes.Contains(zRaw, []byte(":null")) {
		t.Fatalf("expected empty arrays instead of null in zero-profile runtime.ui: %s", zRaw)
	}
	var zrt RuntimeConfigResponse
	if err := json.Unmarshal(zRaw, &zrt); err != nil {
		t.Fatalf("unmarshal zero runtime: %v", err)
	}
	if zrt.UI.ProfileLoaded || zrt.UI.ProfileName != "" || zrt.UI.DefaultGroup != "" || zrt.UI.HasValidateScript || zrt.UI.HasDeployScript {
		t.Fatalf("unexpected zero-profile runtime.ui: %+v", zrt.UI)
	}

	rRes, err := testBearerGet(t, zeroSrv.AuthToken(), zeroTS.URL+"/api/routing?group=AI-Primary&window=15m")
	if err != nil {
		t.Fatalf("GET zero routing: %v", err)
	}
	defer rRes.Body.Close()
	var zRoute RoutingResponse
	if err := json.NewDecoder(rRes.Body).Decode(&zRoute); err != nil {
		t.Fatalf("decode zero routing: %v", err)
	}
	if zRoute.IsolationStatus != "unknown" {
		t.Fatalf("expected unknown isolation in zero-profile mode, got %q (rationale=%q)", zRoute.IsolationStatus, zRoute.Rationale)
	}

	dRes, err := testBearerGet(t, zeroSrv.AuthToken(), zeroTS.URL+"/api/routing?group=Direct-Group&window=15m")
	if err != nil {
		t.Fatalf("GET zero direct routing: %v", err)
	}
	defer dRes.Body.Close()
	var dRoute RoutingResponse
	if err := json.NewDecoder(dRes.Body).Decode(&dRoute); err != nil {
		t.Fatalf("decode direct routing: %v", err)
	}
	if dRoute.IsolationStatus != "direct" {
		t.Fatalf("expected direct isolation for DIRECT group, got %q", dRoute.IsolationStatus)
	}

	// Default routing in zero-profile mode should auto-pick a business-tier group.
	autoRes, err := testBearerGet(t, zeroSrv.AuthToken(), zeroTS.URL+"/api/routing?window=15m")
	if err != nil {
		t.Fatalf("GET zero default routing: %v", err)
	}
	defer autoRes.Body.Close()
	var autoRoute RoutingResponse
	if err := json.NewDecoder(autoRes.Body).Decode(&autoRoute); err != nil {
		t.Fatalf("decode auto routing: %v", err)
	}
	if autoRoute.Group == nil || autoRoute.Group.Tier != "business" {
		t.Fatalf("expected zero-profile default group to be business tier, got %+v", autoRoute.Group)
	}
}
