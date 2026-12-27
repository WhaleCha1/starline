package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"starline/internal/collector"
	"starline/internal/mihomo"
	"starline/internal/store"
)

func TestDiagnosticsHistogramReliabilityAndTimelineFilters(t *testing.T) {
	env := newMockAPIEnv(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	tShort := now.Add(-12 * time.Minute)
	t60 := now.Add(-10 * time.Minute)
	t90 := now.Add(-8 * time.Minute)
	t120 := now.Add(-6 * time.Minute)
	t180 := now.Add(-4 * time.Minute)
	tMyChrome := now.Add(-3 * time.Minute)
	tUnderscore := now.Add(-2 * time.Minute)

	sessions := []store.ConnSession{
		{
			ConnID: "short-18s", Host: "static.example.com", Process: `C:\Apps\agy.exe`,
			Chain: []string{"Exit-Primary", "AI-Primary"}, ChainHead: "Exit-Primary",
			OpenTS: tShort.Add(-18 * time.Second), CloseTS: tShort, LastActiveTS: tShort.Add(-17 * time.Second),
			DurationMS: 18000, IdleBeforeCloseMS: 17000, IsAIHost: false,
		},
		{
			ConnID: "drop-60", Host: "api.example.com", Process: `C:\Apps\agy.exe`,
			Chain: []string{"Exit-Primary", "AI-Primary"}, ChainHead: "Exit-Primary",
			OpenTS: t60.Add(-60 * time.Second), CloseTS: t60, LastActiveTS: t60.Add(-58 * time.Second),
			DurationMS: 60000, IdleBeforeCloseMS: 58000, IsAIHost: true,
		},
		{
			ConnID: "recycle-90", Host: "api.example.com", Process: `C:\Program Files\Browser\chrome.exe`,
			Chain: []string{"Exit-Primary", "AI-Primary"}, ChainHead: "Exit-Primary",
			OpenTS: t90.Add(-90 * time.Second), CloseTS: t90, LastActiveTS: t90.Add(-85 * time.Second),
			DurationMS: 90000, IdleBeforeCloseMS: 85000, IsAIHost: true,
		},
		{
			ConnID: "recycle-120", Host: "api.example.com", Process: "msedge.exe",
			Chain: []string{"Exit-Backup", "AI-Primary"}, ChainHead: "Exit-Backup",
			OpenTS: t120.Add(-120 * time.Second), CloseTS: t120, LastActiveTS: t120.Add(-110 * time.Second),
			DurationMS: 120000, IdleBeforeCloseMS: 110000, IsAIHost: true,
		},
		{
			ConnID: "recycle-180", Host: "api.example.com", Process: "/usr/bin/mychrome.exe",
			Chain: []string{"Exit-Primary", "AI-Primary"}, ChainHead: "Exit-Primary",
			OpenTS: t180.Add(-180 * time.Second), CloseTS: t180, LastActiveTS: t180.Add(-170 * time.Second),
			DurationMS: 180000, IdleBeforeCloseMS: 170000, IsAIHost: true,
		},
		{
			ConnID: "mychrome-90", Host: "api.example.com", Process: "mychrome.exe",
			Chain: []string{"Exit-Primary", "AI-Primary"}, ChainHead: "Exit-Primary",
			OpenTS: tMyChrome.Add(-90 * time.Second), CloseTS: tMyChrome, LastActiveTS: tMyChrome.Add(-88 * time.Second),
			DurationMS: 90000, IdleBeforeCloseMS: 88000, IsAIHost: true,
		},
		{
			ConnID: "underscore-90", Host: "api.example.com", Process: `D:\Tools\my_app.exe`,
			Chain: []string{"Exit-Primary", "AI-Primary"}, ChainHead: "Exit-Primary",
			OpenTS: tUnderscore.Add(-90 * time.Second), CloseTS: tUnderscore, LastActiveTS: tUnderscore.Add(-86 * time.Second),
			DurationMS: 90000, IdleBeforeCloseMS: 86000, IsAIHost: true,
		},
		{
			ConnID: "wildcard-trap-90", Host: "api.example.com", Process: `D:\Tools\myXapp.exe`,
			Chain: []string{"Exit-Primary", "AI-Primary"}, ChainHead: "Exit-Primary",
			OpenTS: tUnderscore.Add(-90 * time.Second), CloseTS: tUnderscore.Add(-5 * time.Second), LastActiveTS: tUnderscore.Add(-88 * time.Second),
			DurationMS: 90000, IdleBeforeCloseMS: 83000, IsAIHost: true,
		},
	}
	if err := env.st.InsertConnSessions(ctx, sessions); err != nil {
		t.Fatalf("InsertConnSessions: %v", err)
	}
	if _, err := env.st.InsertAgyEvents(ctx, []store.AgyEvent{
		{TS: now.Add(-1 * time.Minute), SourceFile: "test.log", LineNo: 1, Level: "E", Kind: "agy_retry", Host: "api.example.com", Title: "EOF", Detail: "unexpected EOF"},
	}); err != nil {
		t.Fatalf("InsertAgyEvents: %v", err)
	}
	if err := env.st.InsertProxySwitch(ctx, store.ProxySwitchRecord{
		TS: now.Add(-1 * time.Minute), GroupName: "AI-Primary", FromNode: "Exit-Backup", ToNode: "Exit-Primary", Source: "api",
	}); err != nil {
		t.Fatalf("InsertProxySwitch: %v", err)
	}

	// 1. GET /api/histogram under standard preset.
	var hStd HistogramResponse
	res, err := env.get("/api/histogram?window=1h")
	if err != nil {
		t.Fatalf("GET histogram: %v", err)
	}
	_ = json.NewDecoder(res.Body).Decode(&hStd)
	res.Body.Close()
	byLabel := map[string]HistogramBucket{}
	for _, b := range hStd.Buckets {
		byLabel[b.Label] = b
	}
	if b := byLabel["30-55s"]; b.BandKind != "normal" || b.CliffDanger || b.AnomalyCount != 0 || b.RecycleCount != 0 {
		t.Fatalf("standard 30-55s mismatch: %+v", b)
	}
	if b := byLabel["55-65s"]; b.BandKind != "anomaly" || !b.CliffDanger || b.AnomalyCount != 0 || b.SuspectedTimeoutCount != 1 || b.RecycleCount != 0 {
		t.Fatalf("standard 55-65s mismatch: %+v", b)
	}
	if b := byLabel["85-95s"]; b.BandKind != "recycle" || b.CliffDanger || b.AnomalyCount != 0 || b.RecycleCount != 4 {
		t.Fatalf("standard 85-95s mismatch: %+v", b)
	}
	if b := byLabel["115-125s"]; b.BandKind != "recycle" || b.CliffDanger || b.AnomalyCount != 0 || b.RecycleCount != 1 {
		t.Fatalf("standard 115-125s mismatch: %+v", b)
	}
	if b := byLabel["125-185s"]; b.BandKind != "recycle" || b.CliffDanger || b.AnomalyCount != 0 || b.RecycleCount != 1 {
		t.Fatalf("standard 125-185s mismatch: %+v", b)
	}

	// 2. GET /api/reliability exposes anomaly_drops and idle_recycles separately.
	var relStd ReliabilityResponse
	res, err = env.get("/api/reliability?window=1h")
	if err != nil {
		t.Fatalf("GET reliability: %v", err)
	}
	_ = json.NewDecoder(res.Body).Decode(&relStd)
	res.Body.Close()
	relByName := map[string]ReliabilityNode{}
	for _, n := range relStd.Nodes {
		relByName[n.Name] = n
	}
	if n := relByName["Exit-Primary"]; n.CliffDrops != 0 || n.AnomalyDrops != 0 || n.SuspectedTimeouts != 1 || n.IdleRecycles != 5 {
		t.Fatalf("standard reliability Exit-Primary mismatch: %+v", n)
	}
	if n := relByName["Exit-Backup"]; n.CliffDrops != 0 || n.AnomalyDrops != 0 || n.IdleRecycles != 1 {
		t.Fatalf("standard reliability Exit-Backup mismatch: %+v", n)
	}

	// 3. GET /api/timeline unfiltered exposes sorted unique processes + all event kinds.
	var tlAll TimelineResponse
	res, err = env.get("/api/timeline?window=1h&limit=50")
	if err != nil {
		t.Fatalf("GET timeline: %v", err)
	}
	_ = json.NewDecoder(res.Body).Decode(&tlAll)
	res.Body.Close()
	wantProcs := []string{"agy.exe", "chrome.exe", "msedge.exe", "my_app.exe", "mychrome.exe", "myXapp.exe"}
	if !reflect.DeepEqual(tlAll.Processes, wantProcs) {
		t.Fatalf("timeline processes mismatch: got %v want %v", tlAll.Processes, wantProcs)
	}

	// 4. ?process=CHROME.EXE matches exact basename only, omits agy/switch, preserves processes dropdown.
	var tlChrome TimelineResponse
	res, err = env.get("/api/timeline?window=1h&process=CHROME.EXE")
	if err != nil {
		t.Fatalf("GET timeline?process=CHROME.EXE: %v", err)
	}
	_ = json.NewDecoder(res.Body).Decode(&tlChrome)
	res.Body.Close()
	if len(tlChrome.Events) != 1 || tlChrome.Events[0].ConnID != "recycle-90" || tlChrome.Events[0].Kind != "conn_drop" {
		t.Fatalf("process filter chrome.exe mismatch: %+v", tlChrome.Events)
	}
	if !reflect.DeepEqual(tlChrome.Processes, wantProcs) {
		t.Fatalf("process filter should preserve dropdown options: got %v want %v", tlChrome.Processes, wantProcs)
	}

	// 5. ?process=my_app.exe escapes '_' wildcard so myXapp.exe is NOT matched.
	var tlUnder TimelineResponse
	res, err = env.get("/api/timeline?window=1h&process=my_app.exe")
	if err != nil {
		t.Fatalf("GET timeline?process=my_app.exe: %v", err)
	}
	_ = json.NewDecoder(res.Body).Decode(&tlUnder)
	res.Body.Close()
	if len(tlUnder.Events) != 1 || tlUnder.Events[0].ConnID != "underscore-90" {
		t.Fatalf("process filter my_app.exe mismatch: %+v", tlUnder.Events)
	}

	// 6. ?min_s=10&max_s=25 returns short non-AI sessions in 0-30s bucket, omits agy/switch.
	var tlShort TimelineResponse
	res, err = env.get("/api/timeline?window=1h&min_s=10&max_s=25")
	if err != nil {
		t.Fatalf("GET timeline?min_s=10&max_s=25: %v", err)
	}
	_ = json.NewDecoder(res.Body).Decode(&tlShort)
	res.Body.Close()
	if len(tlShort.Events) != 1 || tlShort.Events[0].ConnID != "short-18s" {
		t.Fatalf("duration filter 10..25s mismatch: %+v", tlShort.Events)
	}

	// 7. Invalid min_s / max_s return 400.
	for _, qs := range []string{"min_s=-1", "min_s=abc", "max_s=bad", "min_s=100&max_s=50"} {
		r, err := env.get("/api/timeline?window=1h&" + qs)
		if err != nil {
			t.Fatalf("GET %s: %v", qs, err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", qs, r.StatusCode)
		}
	}

	// 8. Switch to long_conn -> 85-95s and 115-125s become suspected without same-host retries.
	putRes := putDetectionJSON(t, env.ts.URL+"/api/settings/detection", env.srv.csrfToken, env.csrfToken, `{"preset":"long_conn"}`)
	putRes.Body.Close()
	if putRes.StatusCode != http.StatusOK {
		t.Fatalf("PUT long_conn status=%d", putRes.StatusCode)
	}

	var hLC HistogramResponse
	res, _ = env.get("/api/histogram?window=1h")
	_ = json.NewDecoder(res.Body).Decode(&hLC)
	res.Body.Close()
	lcByLabel := map[string]HistogramBucket{}
	for _, b := range hLC.Buckets {
		lcByLabel[b.Label] = b
	}
	if b := lcByLabel["85-95s"]; b.BandKind != "anomaly" || !b.CliffDanger || b.AnomalyCount != 0 || b.SuspectedTimeoutCount != 4 || b.RecycleCount != 0 {
		t.Fatalf("long_conn 85-95s mismatch: %+v", b)
	}
	if b := lcByLabel["115-125s"]; b.BandKind != "anomaly" || !b.CliffDanger || b.AnomalyCount != 0 || b.SuspectedTimeoutCount != 1 || b.RecycleCount != 0 {
		t.Fatalf("long_conn 115-125s mismatch: %+v", b)
	}
	if b := lcByLabel["125-185s"]; b.BandKind != "recycle" || b.CliffDanger || b.AnomalyCount != 0 || b.RecycleCount != 1 {
		t.Fatalf("long_conn 125-185s mismatch: %+v", b)
	}

	var relLC ReliabilityResponse
	res, _ = env.get("/api/reliability?window=1h")
	_ = json.NewDecoder(res.Body).Decode(&relLC)
	res.Body.Close()
	relLCByName := map[string]ReliabilityNode{}
	for _, n := range relLC.Nodes {
		relLCByName[n.Name] = n
	}
	if n := relLCByName["Exit-Primary"]; n.CliffDrops != 0 || n.AnomalyDrops != 0 || n.SuspectedTimeouts != 5 || n.IdleRecycles != 1 {
		t.Fatalf("long_conn reliability Exit-Primary mismatch: %+v", n)
	}

	// 9. Overlapping anomaly & recycle windows -> anomaly wins.
	putOverlap := putDetectionJSON(t, env.ts.URL+"/api/settings/detection", env.srv.csrfToken, env.csrfToken, `{"preset":"custom","anomaly_windows_s":[60],"recycle_windows_s":[62]}`)
	putOverlap.Body.Close()
	if putOverlap.StatusCode != http.StatusOK {
		t.Fatalf("PUT overlap status=%d", putOverlap.StatusCode)
	}
	var hOv HistogramResponse
	res, _ = env.get("/api/histogram?window=1h")
	_ = json.NewDecoder(res.Body).Decode(&hOv)
	res.Body.Close()
	for _, b := range hOv.Buckets {
		if b.Label == "55-65s" && (b.BandKind != "anomaly" || !b.CliffDanger) {
			t.Fatalf("overlap 55-65s expected anomaly, got %+v", b)
		}
	}
}

func TestRulesHitCount(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "rules_hit.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	mockMihomo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/connections":
			_ = json.NewEncoder(w).Encode(mihomo.ConnectionsSnapshot{
				Connections: []mihomo.Connection{
					{
						ID:       "c1",
						Start:    time.Now().UTC().Add(-10 * time.Second).Format(time.RFC3339Nano),
						Chains:   []string{"Exit-Primary", "AI-Primary"},
						Rule:     "RuleSet",
						Payload:  "AI-Endpoints",
						Metadata: mihomo.Metadata{Host: "api.example.com", DestinationPort: "443", Network: "tcp"},
					},
					{
						ID:       "c2",
						Start:    time.Now().UTC().Add(-8 * time.Second).Format(time.RFC3339Nano),
						Chains:   []string{"Exit-Primary", "AI-Primary"},
						Rule:     "RULE-SET",
						Payload:  "ai-endpoints",
						Metadata: mihomo.Metadata{Host: "chat.example.com", DestinationPort: "443", Network: "tcp"},
					},
					{
						ID:       "c3",
						Start:    time.Now().UTC().Add(-5 * time.Second).Format(time.RFC3339Nano),
						Chains:   []string{"DIRECT"},
						Rule:     "DomainSuffix",
						Payload:  "local.example",
						Metadata: mihomo.Metadata{Host: "a.local.example", DestinationPort: "443", Network: "tcp"},
					},
					{
						ID:       "c4",
						Start:    time.Now().UTC().Add(-2 * time.Second).Format(time.RFC3339Nano),
						Chains:   []string{"DIRECT"},
						Rule:     "Match",
						Payload:  "",
						Metadata: mihomo.Metadata{Host: "other.example", DestinationPort: "443", Network: "tcp"},
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/rules":
			_ = json.NewEncoder(w).Encode(mihomo.RulesResponse{
				Rules: []mihomo.Rule{
					{Type: "RULE-SET", Payload: "ai-endpoints", Proxy: "AI-Primary", Size: 12},
					{Type: "DOMAIN-SUFFIX", Payload: "local.example", Proxy: "DIRECT"},
					{Type: "DOMAIN-SUFFIX", Payload: "unused.example", Proxy: "DIRECT"},
					{Type: "MATCH", Payload: "", Proxy: "DIRECT"},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/providers/rules":
			_ = json.NewEncoder(w).Encode(mihomo.RuleProvidersResponse{
				Providers: map[string]mihomo.RuleProvider{
					"ai-endpoints": {Name: "ai-endpoints", Behavior: "domain", RuleCount: 12, UpdatedAt: "2026-12-22T00:00:00Z"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockMihomo.Close()

	mc := mihomo.NewClient(mockMihomo.URL, "")
	tracker := collector.NewConnTracker(mc, st, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go tracker.Run(ctx)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(tracker.Active(time.Now().UTC())) >= 4 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	srv := NewServerWithDeps(Deps{Store: st, Tracker: tracker, Mihomo: mc})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	res, err := testBearerGet(t, srv.AuthToken(), ts.URL+"/api/rules")
	if err != nil {
		t.Fatalf("GET /api/rules: %v", err)
	}
	var rr RulesResponse
	if err := json.NewDecoder(res.Body).Decode(&rr); err != nil {
		res.Body.Close()
		t.Fatalf("decode rules response: %v", err)
	}
	res.Body.Close()

	wantHits := map[int]int{0: 2, 1: 1, 2: 0, 3: 1}
	for _, r := range rr.Rules {
		if want, ok := wantHits[r.Index]; ok && r.HitCount != want {
			t.Fatalf("rule #%d (%s %s) hit_count=%d, want %d", r.Index, r.Type, r.Payload, r.HitCount, want)
		}
	}
	if len(rr.Providers) != 1 || rr.Providers[0].UpdatedAt != "2026-12-22T00:00:00Z" {
		t.Fatalf("unexpected providers: %+v", rr.Providers)
	}
}

func TestLongConnSurvivalExcludesOver60sAnomalyDrops(t *testing.T) {
	env := newMockAPIEnv(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	// 9 healthy 120s sessions (low idle -> normal, NOT idle_recycle) + 1 62s anomaly_drop (high idle in 60±5s window).
	// All 10 sessions have duration >= 60s; long_conn_survival_pct MUST be 90.0 (NOT 100.0!).
	sessions := make([]store.ConnSession, 0, 10)
	for i := 0; i < 9; i++ {
		closeTS := now.Add(-time.Duration(i+2) * time.Minute)
		sessions = append(sessions, store.ConnSession{
			ConnID:            "ok-120-" + string(rune('a'+i)),
			Host:              "api.example.com",
			Process:           "agy.exe",
			Chain:             []string{"Exit-Primary", "AI-Primary"},
			ChainHead:         "Exit-Primary",
			OpenTS:            closeTS.Add(-120 * time.Second),
			CloseTS:           closeTS,
			LastActiveTS:      closeTS.Add(-2 * time.Second),
			DurationMS:        120000,
			IdleBeforeCloseMS: 2000,
			IsAIHost:          true,
		})
	}
	dropTS := now.Add(-1 * time.Minute)
	sessions = append(sessions, store.ConnSession{
		ConnID:            "drop-62s",
		Host:              "api.example.com",
		Process:           "agy.exe",
		Chain:             []string{"Exit-Primary", "AI-Primary"},
		ChainHead:         "Exit-Primary",
		OpenTS:            dropTS.Add(-62 * time.Second),
		CloseTS:           dropTS,
		LastActiveTS:      dropTS.Add(-58 * time.Second),
		DurationMS:        62000,
		IdleBeforeCloseMS: 58000,
		IsAIHost:          true,
	})
	if err := env.st.InsertConnSessions(ctx, sessions); err != nil {
		t.Fatalf("InsertConnSessions: %v", err)
	}

	if _, err := env.st.InsertAgyEvents(ctx, []store.AgyEvent{{TS: dropTS, Host: "api.example.com"}}); err != nil {
		t.Fatal(err)
	}
	// Verify GET /api/reliability.
	var rel ReliabilityResponse
	res, err := env.get("/api/reliability?window=1h")
	if err != nil {
		t.Fatalf("GET /api/reliability: %v", err)
	}
	_ = json.NewDecoder(res.Body).Decode(&rel)
	res.Body.Close()

	var found *ReliabilityNode
	for i := range rel.Nodes {
		if rel.Nodes[i].Name == "Exit-Primary" {
			found = &rel.Nodes[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("Exit-Primary missing from reliability response: %+v", rel.Nodes)
	}
	if found.AnomalyDrops != 1 || found.LongConnSampleCount != 10 || found.LongConnSurvivalPct != 90.0 || found.ShortConnCount != 0 {
		t.Fatalf("reliability Exit-Primary survival mismatch: %+v (want anomaly_drops=1, long_samples=10, long_pct=90.0, short=0)", *found)
	}

	// Verify GET /api/routing candidate stats (QueryGroupStatsWithDetection path).
	var rr RoutingResponse
	rRes, err := env.get("/api/routing?group=AI-Primary&window=1h")
	if err != nil {
		t.Fatalf("GET /api/routing: %v", err)
	}
	_ = json.NewDecoder(rRes.Body).Decode(&rr)
	rRes.Body.Close()

	var cand *RoutingCandidate
	for i := range rr.Candidates {
		if rr.Candidates[i].Name == "Exit-Primary" {
			cand = &rr.Candidates[i]
			break
		}
	}
	if cand == nil {
		t.Fatalf("Exit-Primary missing from routing candidates: %+v", rr.Candidates)
	}
	if cand.CliffDrops != 1 || cand.LongConnSampleCount != 10 || cand.LongConnSurvivalPct != 90.0 {
		t.Fatalf("routing candidate Exit-Primary survival mismatch: %+v (want cliff_drops=1, long_samples=10, long_pct=90.0)", *cand)
	}
}
