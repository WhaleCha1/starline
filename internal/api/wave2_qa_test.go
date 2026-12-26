package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"starline/internal/cfgcheck"
	"starline/internal/collector"
	"starline/internal/config"
	"starline/internal/logging"
	"starline/internal/mihomo"
	"starline/internal/store"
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

func TestRulesFilterAndPaginationBoundaries(t *testing.T) {
	mockMihomo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rules":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"rules": []map[string]any{
					{"type": "DomainSuffix", "payload": "alpha.example", "proxy": "AI-Primary"},
					{"type": "DomainSuffix", "payload": "beta.example", "proxy": "DIRECT"},
					{"type": "DomainSuffix", "payload": "gamma.example", "proxy": "AI-Primary"},
					{"type": "DomainSuffix", "payload": "delta.example", "proxy": "AI-Primary"},
					{"type": "Match", "payload": "", "proxy": "Proxy"},
				},
			})
		case "/providers/rules":
			_ = json.NewEncoder(w).Encode(map[string]any{"providers": map[string]any{}})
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

	// Invalid limit and offset return 400.
	for _, qs := range []string{"limit=0", "limit=-1", "limit=10001", "limit=abc", "offset=-1", "offset=xyz"} {
		res, _ := doAuthJSON(t, ts, "tok", http.MethodGet, "/api/rules?"+qs, nil)
		if res.StatusCode != http.StatusBadRequest {
			t.Errorf("GET /api/rules?%s: status=%d, want 400", qs, res.StatusCode)
		}
	}

	// Filtered + paginated query returns accurate total_count, offset, limit, truncated.
	res, raw := doAuthJSON(t, ts, "tok", http.MethodGet, "/api/rules?q=ai-primary&limit=2&offset=1", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/rules paged: status=%d body=%s", res.StatusCode, raw)
	}
	var paged struct {
		Rules      []RuleEntry `json:"rules"`
		TotalCount int         `json:"total_count"`
		Offset     int         `json:"offset"`
		Limit      int         `json:"limit"`
		Truncated  bool        `json:"truncated"`
	}
	if err := json.Unmarshal(raw, &paged); err != nil {
		t.Fatalf("decode paged rules: %v", err)
	}
	if paged.TotalCount != 3 || paged.Offset != 1 || paged.Limit != 2 || paged.Truncated || len(paged.Rules) != 2 {
		t.Fatalf("unexpected paged rules: %+v", paged)
	}
	if paged.Rules[0].Payload != "gamma.example" || paged.Rules[1].Payload != "delta.example" {
		t.Fatalf("unexpected rule slice: %+v", paged.Rules)
	}

	// Truncation flag is true when more rules remain.
	resT, rawT := doAuthJSON(t, ts, "tok", http.MethodGet, "/api/rules?q=ai-primary&limit=2&offset=0", nil)
	if resT.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/rules truncated: status=%d body=%s", resT.StatusCode, rawT)
	}
	_ = json.Unmarshal(rawT, &paged)
	if !paged.Truncated || len(paged.Rules) != 2 || paged.TotalCount != 3 {
		t.Fatalf("expected truncated=true len=2 total=3, got %+v", paged)
	}

	// Offset past end returns empty slice.
	resE, rawE := doAuthJSON(t, ts, "tok", http.MethodGet, "/api/rules?offset=99", nil)
	if resE.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/rules high offset: status=%d body=%s", resE.StatusCode, rawE)
	}
	_ = json.Unmarshal(rawE, &paged)
	if len(paged.Rules) != 0 || paged.TotalCount != 5 {
		t.Fatalf("expected empty slice with total_count=5, got %+v", paged)
	}
}

func TestLogsBeforeIDPagination(t *testing.T) {
	logs, err := logging.NewManager(t.TempDir(), "info")
	if err != nil {
		t.Fatal(err)
	}
	defer logs.Close()

	var ids []int64
	for i := 1; i <= 5; i++ {
		e := logs.Emit("system", "info", fmt.Sprintf("msg-%d", i))
		ids = append(ids, e.ID)
	}

	srv := NewServerWithDeps(Deps{
		Logs:    logs,
		Options: ServerOptions{AuthToken: "tok"},
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Invalid before_id and before_id <= since_id return 400.
	for _, qs := range []string{"before_id=0", "before_id=-5", "before_id=abc", fmt.Sprintf("since_id=%d&before_id=%d", ids[2], ids[2])} {
		res, _ := doAuthJSON(t, ts, "tok", http.MethodGet, "/api/logs?"+qs, nil)
		if res.StatusCode != http.StatusBadRequest {
			t.Errorf("GET /api/logs?%s: status=%d, want 400", qs, res.StatusCode)
		}
	}

	// Page backwards before ids[4] with limit=2 -> returns ids[2], ids[3], has_more=true, next_before_id=ids[2].
	res, raw := doAuthJSON(t, ts, "tok", http.MethodGet, fmt.Sprintf("/api/logs?before_id=%d&limit=2", ids[4]), nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/logs before_id: status=%d body=%s", res.StatusCode, raw)
	}
	var p1 logsPagedResponse
	if err := json.Unmarshal(raw, &p1); err != nil {
		t.Fatalf("decode p1: %v", err)
	}
	if !p1.HasMore || p1.NextBeforeID != ids[2] || len(p1.Logs) != 2 || p1.Logs[0].ID != ids[2] || p1.Logs[1].ID != ids[3] {
		t.Fatalf("unexpected page 1: %+v (ids=%v)", p1, ids)
	}

	// Next page before next_before_id -> returns ids[0], ids[1], has_more=false.
	res2, raw2 := doAuthJSON(t, ts, "tok", http.MethodGet, fmt.Sprintf("/api/logs?before_id=%d&limit=2", p1.NextBeforeID), nil)
	if res2.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/logs page 2: status=%d body=%s", res2.StatusCode, raw2)
	}
	var p2 logsPagedResponse
	if err := json.Unmarshal(raw2, &p2); err != nil {
		t.Fatalf("decode p2: %v", err)
	}
	if p2.HasMore || p2.NextBeforeID != 0 || len(p2.Logs) != 2 || p2.Logs[0].ID != ids[0] || p2.Logs[1].ID != ids[1] {
		t.Fatalf("unexpected page 2: %+v (ids=%v)", p2, ids)
	}
}

func TestProxiesCompactAndGroupFilters(t *testing.T) {
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	mockMihomo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/proxies" {
			_ = json.NewEncoder(w).Encode(mihomo.ProxiesResponse{
				Proxies: map[string]mihomo.ProxyInfo{
					"AI-Primary": {Name: "AI-Primary", Type: "Selector", Now: "Node-A", All: []string{"Node-A"}, Alive: true},
					"Dev-Pool":   {Name: "Dev-Pool", Type: "URLTest", Now: "Node-B", All: []string{"Node-B"}, Alive: true},
					"Node-A":     {Name: "Node-A", Type: "VLESS", Alive: true, History: []mihomo.DelayHistory{{Time: nowStr, Delay: 120}}},
					"Node-B":     {Name: "Node-B", Type: "SS", Alive: true, History: []mihomo.DelayHistory{{Time: nowStr, Delay: 85}}},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer mockMihomo.Close()

	pp := collector.NewProxyPoller(mihomo.NewClient(mockMihomo.URL, ""), nil, time.Hour)
	pp.PollOnce(t.Context())
	srv := NewServerWithDeps(Deps{
		Proxies: pp,
		Options: ServerOptions{AuthToken: "tok"},
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Full response includes member_meta and both groups.
	rFull, rawFull := doAuthJSON(t, ts, "tok", http.MethodGet, "/api/proxies", nil)
	if rFull.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/proxies: status=%d body=%s", rFull.StatusCode, rawFull)
	}
	var fullResp ProxiesResponse
	if err := json.Unmarshal(rawFull, &fullResp); err != nil {
		t.Fatalf("decode full proxies: %v", err)
	}
	if len(fullResp.Groups) != 2 {
		t.Fatalf("expected 2 groups, got %d", len(fullResp.Groups))
	}

	// compact=1 + case-insensitive group filter omits history and member_meta while preserving delay_ms.
	rCmp, rawCmp := doAuthJSON(t, ts, "tok", http.MethodGet, "/api/proxies?compact=1&group=ai-primary", nil)
	if rCmp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/proxies compact: status=%d body=%s", rCmp.StatusCode, rawCmp)
	}
	var cmpResp ProxiesResponse
	if err := json.Unmarshal(rawCmp, &cmpResp); err != nil {
		t.Fatalf("decode compact proxies: %v", err)
	}
	if len(cmpResp.Groups) != 1 || cmpResp.Groups[0].Name != "AI-Primary" {
		t.Fatalf("expected single AI-Primary group, got %+v", cmpResp.Groups)
	}
	g := cmpResp.Groups[0]
	if g.DelayMS != 120 || len(g.History) != 0 || len(g.MemberMeta) != 0 {
		t.Fatalf("expected compact group delay=120 with empty history/member_meta, got %+v", g)
	}

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.InsertProxyHealthBatch(t.Context(), []store.ProxyHealthRecord{
		{NodeName: "AI-Primary", TS: time.Now().Add(time.Minute), DelayMS: 185},
	}); err != nil {
		t.Fatal(err)
	}
	withHistory := NewServerWithDeps(Deps{Store: st, Proxies: pp})
	for _, mode := range []string{"0", "1"} {
		out := httptest.NewRecorder()
		withHistory.handleProxies(out, httptest.NewRequest("GET", "/api/proxies?group=AI-Primary&compact="+mode, nil))
		var got ProxiesResponse
		if err := json.Unmarshal(out.Body.Bytes(), &got); err != nil || len(got.Groups) != 1 || got.Groups[0].DelayMS != 185 {
			t.Fatalf("compact=%s: newer stored delay not used: %s", mode, out.Body.String())
		}
	}
}
