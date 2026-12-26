package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"starline/internal/collector"
	"starline/internal/mihomo"
	"starline/internal/nodes"
	"starline/internal/store"
)

func TestWaveBParseNodeLabelCachedBoundedEviction(t *testing.T) {
	resetNodeLabelCache()
	t.Cleanup(resetNodeLabelCache)

	// Insert up to the exact cap.
	for i := 0; i < maxNodeLabelCacheEntries; i++ {
		raw := fmt.Sprintf("HK Node %04d | IEPL 1x", i)
		got := parseNodeLabelCached(raw, "trojan")
		want := nodes.ParseNodeLabel(raw, "trojan")
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("entry %d mismatch: got %+v want %+v", i, got, want)
		}
	}
	if got := nodeLabelCacheLen(); got != maxNodeLabelCacheEntries {
		t.Fatalf("cache len=%d, want %d", got, maxNodeLabelCacheEntries)
	}

	// Hitting an existing entry keeps cache size intact.
	_ = parseNodeLabelCached("HK Node 0000 | IEPL 1x", "trojan")
	if got := nodeLabelCacheLen(); got != maxNodeLabelCacheEntries {
		t.Fatalf("cache len after hit=%d, want %d", got, maxNodeLabelCacheEntries)
	}

	// Inserting one more distinct entry should retain the rest of the cache.
	overflow := "SG Node Overflow | Hy2 2x"
	got := parseNodeLabelCached(overflow, "hysteria2")
	want := nodes.ParseNodeLabel(overflow, "hysteria2")
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("overflow mismatch: got %+v want %+v", got, want)
	}
	if gotLen := nodeLabelCacheLen(); gotLen != maxNodeLabelCacheEntries {
		t.Fatalf("cache len after overflow=%d, want %d", gotLen, maxNodeLabelCacheEntries)
	}

	// Inserting another burst stays strictly bounded.
	for i := 0; i < maxNodeLabelCacheEntries+50; i++ {
		_ = parseNodeLabelCached(fmt.Sprintf("JP-%d", i), "vless")
	}
	if gotLen := nodeLabelCacheLen(); gotLen > maxNodeLabelCacheEntries {
		t.Fatalf("cache len=%d exceeds bound %d", gotLen, maxNodeLabelCacheEntries)
	}
}

func TestWaveBCollectRuleTargetsDoesNotCacheErrorsAndInvalidates(t *testing.T) {
	var (
		mu       sync.Mutex
		calls    int
		failNext bool
		rules    []mihomo.Rule
	)
	failNext = true

	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rules" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		calls++
		fail := failNext
		out := append([]mihomo.Rule(nil), rules...)
		mu.Unlock()
		if fail {
			http.Error(w, "temporary failure", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(mihomo.RulesResponse{Rules: out})
	}))
	defer mock.Close()

	srv := NewServerWithDeps(Deps{
		Mihomo: mihomo.NewClient(mock.URL, "secret"),
	})

	// 1. First call fails -> returns empty map and MUST NOT cache.
	targets := srv.collectRuleTargets(context.Background())
	if len(targets) != 0 {
		t.Fatalf("expected empty targets on error, got %+v", targets)
	}

	// 2. Controller recovers -> next call must hit controller again and cache result.
	mu.Lock()
	failNext = false
	rules = []mihomo.Rule{{Type: "DomainSuffix", Payload: "example.com", Proxy: "GroupA"}}
	mu.Unlock()

	targets = srv.collectRuleTargets(context.Background())
	if !targets["GroupA"] {
		t.Fatalf("expected GroupA after recovery, got %+v", targets)
	}
	mu.Lock()
	if calls != 2 {
		mu.Unlock()
		t.Fatalf("expected 2 controller calls after recovery, got %d", calls)
	}
	mu.Unlock()

	// 3. Third call hits cache (no extra controller request).
	mu.Lock()
	rules = []mihomo.Rule{{Type: "DomainSuffix", Payload: "example.org", Proxy: "GroupB"}}
	mu.Unlock()

	targets = srv.collectRuleTargets(context.Background())
	if !targets["GroupA"] || targets["GroupB"] {
		t.Fatalf("expected cached GroupA, got %+v", targets)
	}
	mu.Lock()
	if calls != 2 {
		mu.Unlock()
		t.Fatalf("expected cache hit with calls==2, got %d", calls)
	}
	mu.Unlock()

	// 4. Explicit invalidation clears cache -> next call fetches GroupB.
	srv.invalidateLiveTargets()
	targets = srv.collectRuleTargets(context.Background())
	if !targets["GroupB"] || targets["GroupA"] {
		t.Fatalf("expected refreshed GroupB after invalidateLiveTargets, got %+v", targets)
	}
	mu.Lock()
	if calls != 3 {
		mu.Unlock()
		t.Fatalf("expected 3 controller calls after invalidation, got %d", calls)
	}
	mu.Unlock()
}

func TestWaveBHandleCloseConnectionsBulkBoundedConcurrency(t *testing.T) {
	const totalConns = 24
	var (
		inFlight atomic.Int64
		maxSeen  atomic.Int64
		closedMu sync.Mutex
		closed   = make(map[string]bool, totalConns)
	)

	conns := make([]mihomo.Connection, 0, totalConns)
	for i := 0; i < totalConns; i++ {
		conns = append(conns, mihomo.Connection{
			ID:     fmt.Sprintf("conn-%02d", i),
			Start:  time.Now().UTC().Add(-10 * time.Second).Format(time.RFC3339Nano),
			Chains: []string{"Leaf", "BulkGroup"},
			Metadata: mihomo.Metadata{
				Host:            "bulk.example.com",
				DestinationPort: "443",
				Network:         "tcp",
				Process:         "client.exe",
			},
		})
	}

	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/connections":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(mihomo.ConnectionsSnapshot{Connections: conns})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/connections/"):
			id, err := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/connections/"))
			if err != nil {
				http.Error(w, "bad id", http.StatusBadRequest)
				return
			}
			cur := inFlight.Add(1)
			for {
				prev := maxSeen.Load()
				if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(35 * time.Millisecond)
			inFlight.Add(-1)
			closedMu.Lock()
			closed[id] = true
			closedMu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mock.Close()

	mc := mihomo.NewClient(mock.URL, "secret")
	st, err := store.Open(filepath.Join(t.TempDir(), "bulk.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	tr := collector.NewConnTracker(mc, st, time.Hour)
	tr.PollOnce(context.Background())

	srv := NewServerWithDeps(Deps{
		Store:   st,
		Tracker: tr,
		Mihomo:  mc,
		Options: ServerOptions{AuthToken: "wave-b-token"},
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, raw := doAuthJSON(t, ts, "wave-b-token", http.MethodPost, "/api/connections/close", map[string]any{
		"scope": "host",
		"value": "bulk.example.com",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/connections/close status=%d body=%s", resp.StatusCode, raw)
	}
	var out CloseConnectionsResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out.MatchedCount != totalConns || out.ClosedCount != totalConns {
		t.Fatalf("matched=%d closed=%d, want %d/%d", out.MatchedCount, out.ClosedCount, totalConns, totalConns)
	}
	peak := maxSeen.Load()
	if peak <= 1 {
		t.Fatalf("expected concurrent closes (>1), got peak=%d", peak)
	}
	if peak > teardownMaxWorkers {
		t.Fatalf("peak concurrency %d exceeded limit %d", peak, teardownMaxWorkers)
	}
	closedMu.Lock()
	defer closedMu.Unlock()
	if len(closed) != totalConns {
		t.Fatalf("expected %d unique closes, got %d", totalConns, len(closed))
	}
}

func TestWaveBHandleProxiesBatchHistoryParity(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "proxies.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	base := time.Now().UTC().Add(-120 * time.Minute).Truncate(time.Second)

	// Seed >60 points for GroupA and 5 points for GroupB to verify per-group limit & chronological order.
	recs := make([]store.ProxyHealthRecord, 0, 75)
	for i := 0; i < 70; i++ {
		recs = append(recs, store.ProxyHealthRecord{
			TS:        base.Add(time.Duration(i) * time.Minute),
			GroupName: "GroupA",
			NodeName:  "GroupA",
			Alive:     true,
			DelayMS:   100 + i,
		})
	}
	for i := 0; i < 5; i++ {
		recs = append(recs, store.ProxyHealthRecord{
			TS:        base.Add(time.Duration(i*2) * time.Minute),
			GroupName: "GroupB",
			NodeName:  "GroupB",
			Alive:     true,
			DelayMS:   200 + i*10,
		})
	}
	if err := st.InsertProxyHealthBatch(ctx, recs); err != nil {
		t.Fatalf("InsertProxyHealthBatch: %v", err)
	}

	liveTS := base.Add(90 * time.Minute).Format(time.RFC3339Nano)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/proxies":
			_ = json.NewEncoder(w).Encode(mihomo.ProxiesResponse{
				Proxies: map[string]mihomo.ProxyInfo{
					"GroupA": {
						Name:    "GroupA",
						Type:    "Selector",
						Now:     "LeafA",
						All:     []string{"LeafA"},
						Alive:   true,
						History: []mihomo.DelayHistory{{Time: liveTS, Delay: 333}},
					},
					"GroupB": {
						Name:    "GroupB",
						Type:    "Selector",
						Now:     "LeafB",
						All:     []string{"LeafB"},
						Alive:   true,
						History: []mihomo.DelayHistory{},
					},
					"LeafA": {Name: "LeafA", Type: "Trojan", Alive: true},
					"LeafB": {Name: "LeafB", Type: "VLESS", Alive: true},
				},
			})
		case "/rules":
			_ = json.NewEncoder(w).Encode(mihomo.RulesResponse{
				Rules: []mihomo.Rule{
					{Type: "Match", Payload: "", Proxy: "GroupA"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mock.Close()

	mc := mihomo.NewClient(mock.URL, "secret")
	pp := collector.NewProxyPoller(mc, st, time.Hour)
	pp.PollOnce(ctx)

	srv := NewServerWithDeps(Deps{
		Store:   st,
		Proxies: pp,
		Mihomo:  mc,
		Options: ServerOptions{AuthToken: "wave-b-token"},
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, raw := doAuthJSON(t, ts, "wave-b-token", http.MethodGet, "/api/proxies", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/proxies status=%d body=%s", resp.StatusCode, raw)
	}
	var out ProxiesResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode /api/proxies: %v", err)
	}
	byName := make(map[string]ProxyGroupDTO, len(out.Groups))
	for _, g := range out.Groups {
		byName[g.Name] = g
	}

	proxyMap := pp.Snapshot()
	for _, name := range []string{"GroupA", "GroupB"} {
		g, ok := byName[name]
		if !ok {
			t.Fatalf("missing group %q in response", name)
		}
		dbHist, err := st.QueryProxyHistory(ctx, name, 60)
		if err != nil {
			t.Fatalf("QueryProxyHistory(%s): %v", name, err)
		}
		want := mergeProxyHistory(proxyMap, name, dbHist)
		if got := latestMergedDelay(proxyMap, name, dbHist); got != lastPoint(want).Delay {
			t.Fatalf("%s compact delay %d differs from history tail %+v", name, got, lastPoint(want))
		}
		if !reflect.DeepEqual(g.History, want) {
			t.Fatalf("%s history mismatch:\ngot  len=%d first=%+v last=%+v\nwant len=%d first=%+v last=%+v",
				name, len(g.History), firstPoint(g.History), lastPoint(g.History),
				len(want), firstPoint(want), lastPoint(want))
		}
		if len(g.History) > 60 {
			t.Fatalf("%s history len=%d exceeds 60", name, len(g.History))
		}
	}
	if len(byName["GroupA"].History) != 60 || byName["GroupA"].History[len(byName["GroupA"].History)-1].Delay != 333 {
		t.Fatalf("unexpected GroupA history tail: len=%d tail=%+v", len(byName["GroupA"].History), lastPoint(byName["GroupA"].History))
	}
	if len(byName["GroupB"].History) < 5 {
		t.Fatalf("unexpected GroupB history len=%d", len(byName["GroupB"].History))
	}
}

func firstPoint(pts []ProxyHistoryPoint) ProxyHistoryPoint {
	if len(pts) == 0 {
		return ProxyHistoryPoint{}
	}
	return pts[0]
}

func lastPoint(pts []ProxyHistoryPoint) ProxyHistoryPoint {
	if len(pts) == 0 {
		return ProxyHistoryPoint{}
	}
	return pts[len(pts)-1]
}

func TestWaveBProfileMetaCacheAndGlobalRulesRev(t *testing.T) {
	srv, ts, _, _, token := newP2ATestEnv(t)

	var decryptCalls atomic.Int64
	origUnprotect := srv.unprotectFn
	srv.unprotectFn = func(enc []byte) ([]byte, error) {
		decryptCalls.Add(1)
		return origUnprotect(enc)
	}

	// Create and activate a profile.
	resp, raw := doAuthJSON(t, ts, token, http.MethodPost, "/api/profiles", map[string]any{
		"name":         "Cached Profile",
		"kind":         "local",
		"content_yaml": rawNodesYAML,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create profile: %d %s", resp.StatusCode, raw)
	}
	var prof ProfileDTO
	if err := json.Unmarshal(raw, &prof); err != nil {
		t.Fatalf("decode profile: %v", err)
	}
	resp, raw = doAuthJSON(t, ts, token, http.MethodPost, "/api/profiles/"+prof.ID+"/activate", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("activate profile: %d %s", resp.StatusCode, raw)
	}

	// Cold GET /api/profiles populates cache.
	decryptCalls.Store(0)
	resp, raw = doAuthJSON(t, ts, token, http.MethodGet, "/api/profiles", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cold list profiles: %d %s", resp.StatusCode, raw)
	}
	if decryptCalls.Load() == 0 {
		t.Fatalf("expected cold GET /api/profiles to inspect profile once")
	}

	// Warm GET /api/profiles MUST NOT decrypt BLOBs again.
	decryptCalls.Store(0)
	resp, raw = doAuthJSON(t, ts, token, http.MethodGet, "/api/profiles", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("warm list profiles: %d %s", resp.StatusCode, raw)
	}
	if got := decryptCalls.Load(); got != 0 {
		t.Fatalf("expected 0 decrypt calls on warm GET /api/profiles, got %d", got)
	}
	var listResp ProfilesListResponse
	_ = json.Unmarshal(raw, &listResp)
	if len(listResp.Profiles) != 1 || listResp.Profiles[0].Shape == nil || listResp.Profiles[0].Shape.Kind != "raw_nodes" {
		t.Fatalf("unexpected cached profile list: %+v", listResp)
	}

	// Put global rule with a dangling group -> bumps globalRulesRev and primes rule stack cache.
	revBefore := srv.globalRulesRev.Load()
	resp, raw = doAuthJSON(t, ts, token, http.MethodPut, "/api/rules/global", map[string]any{
		"rules": []string{"DOMAIN-SUFFIX,dangling.example,NonExistentGroup"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/rules/global: %d %s", resp.StatusCode, raw)
	}
	if srv.globalRulesRev.Load() <= revBefore {
		t.Fatalf("expected globalRulesRev to advance after PUT /api/rules/global")
	}

	// Warm GET /api/rules/stack MUST NOT decrypt BLOBs or recompile YAML.
	decryptCalls.Store(0)
	resp, raw = doAuthJSON(t, ts, token, http.MethodGet, "/api/rules/stack", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("warm GET /api/rules/stack: %d %s", resp.StatusCode, raw)
	}
	if got := decryptCalls.Load(); got != 0 {
		t.Fatalf("expected 0 decrypt calls on warm GET /api/rules/stack, got %d", got)
	}
	var stack RuleStackResponse
	if err := json.Unmarshal(raw, &stack); err != nil {
		t.Fatalf("decode stack: %v", err)
	}
	if len(stack.DanglingGlobalRules) != 1 {
		t.Fatalf("expected 1 cached dangling rule, got %+v", stack.DanglingGlobalRules)
	}
	if stack.ProfileShape == nil || stack.ProfileShape.Kind != "raw_nodes" {
		t.Fatalf("expected cached profile shape, got %+v", stack.ProfileShape)
	}
}
