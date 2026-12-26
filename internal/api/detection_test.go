package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"starline/internal/config"
	"starline/internal/store"
)

func putDetectionJSON(t *testing.T, url, cookieCSRF, headerCSRF, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPut, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new PUT request: %v", err)
	}
	req.Header.Set("Origin", "http://localhost:5173")
	req.Header.Set("Content-Type", "application/json")
	if cookieCSRF != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: cookieCSRF})
	}
	if headerCSRF != "" {
		req.Header.Set("X-Starline-CSRF", headerCSRF)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT %s: %v", url, err)
	}
	return res
}

func deleteDetection(t *testing.T, url, cookieCSRF, headerCSRF string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodDelete, url, nil)
	if err != nil {
		t.Fatalf("new DELETE request: %v", err)
	}
	req.Header.Set("Origin", "http://localhost:5173")
	if cookieCSRF != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: cookieCSRF})
	}
	if headerCSRF != "" {
		req.Header.Set("X-Starline-CSRF", headerCSRF)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("DELETE %s: %v", url, err)
	}
	return res
}

func TestDetectionClassificationAndSettingsLifecycle(t *testing.T) {
	env := newMockAPIEnv(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	// Seed closed proxy connections:
	// 1. 90s Go idle pool with NO nearby error -> idle_recycle under standard, anomaly_drop under long_conn
	// 2. 90s connection WITH agy_events error at +3s -> anomaly_drop even under standard
	// 3. 120s connection WITH agy_events error at +8s -> idle_recycle under standard (corr=5s), anomaly_drop under long_conn (corr=10s)
	// 4. 180s connection with NO error -> idle_recycle under both standard and long_conn
	// 5. DIRECT 60s idle connection -> ALWAYS normal
	close90Quiet := now.Add(-10 * time.Minute)
	close90Err := now.Add(-8 * time.Minute)
	close120FarErr := now.Add(-6 * time.Minute)
	close180Quiet := now.Add(-4 * time.Minute)
	closeDirect := now.Add(-2 * time.Minute)

	sessions := []store.ConnSession{
		{
			ConnID: "go-pool-90", Host: "api.example.com", Process: `C:\Apps\agy.exe`,
			Rule: "DOMAIN-SUFFIX", RulePayload: "example.com",
			Chain: []string{"Exit-Primary", "AI-Failover", "AI-Primary"}, ChainHead: "Exit-Primary",
			OpenTS: close90Quiet.Add(-90 * time.Second), CloseTS: close90Quiet, LastActiveTS: close90Quiet.Add(-88 * time.Second),
			DurationMS: 90000, IdleBeforeCloseMS: 88000, IsAIHost: true,
		},
		{
			ConnID: "go-pool-90-err", Host: "api.example.com", Process: "chrome.exe",
			Rule: "DOMAIN-SUFFIX", RulePayload: "example.com",
			Chain: []string{"Exit-Primary", "AI-Failover", "AI-Primary"}, ChainHead: "Exit-Primary",
			OpenTS: close90Err.Add(-90 * time.Second), CloseTS: close90Err, LastActiveTS: close90Err.Add(-50 * time.Second),
			DurationMS: 90000, IdleBeforeCloseMS: 50000, IsAIHost: true,
		},
		{
			ConnID: "pool-120-far-err", Host: "api.example.com", Process: "msedge.exe",
			Rule: "DOMAIN-SUFFIX", RulePayload: "example.com",
			Chain: []string{"Exit-Primary", "AI-Failover", "AI-Primary"}, ChainHead: "Exit-Primary",
			OpenTS: close120FarErr.Add(-120 * time.Second), CloseTS: close120FarErr, LastActiveTS: close120FarErr.Add(-75 * time.Second),
			DurationMS: 120000, IdleBeforeCloseMS: 75000, IsAIHost: true,
		},
		{
			ConnID: "pool-180-quiet", Host: "api.example.com", Process: "agy.exe",
			Rule: "DOMAIN-SUFFIX", RulePayload: "example.com",
			Chain: []string{"Exit-Primary", "AI-Failover", "AI-Primary"}, ChainHead: "Exit-Primary",
			OpenTS: close180Quiet.Add(-180 * time.Second), CloseTS: close180Quiet, LastActiveTS: close180Quiet.Add(-140 * time.Second),
			DurationMS: 180000, IdleBeforeCloseMS: 140000, IsAIHost: true,
		},
		{
			ConnID: "direct-60", Host: "local.example", Process: "agy.exe",
			Chain: []string{"DIRECT"}, ChainHead: "DIRECT",
			OpenTS: closeDirect.Add(-60 * time.Second), CloseTS: closeDirect, LastActiveTS: closeDirect.Add(-59 * time.Second),
			DurationMS: 60000, IdleBeforeCloseMS: 59000,
		},
	}
	if err := env.st.InsertConnSessions(ctx, sessions); err != nil {
		t.Fatalf("InsertConnSessions: %v", err)
	}
	if _, err := env.st.InsertAgyEvents(ctx, []store.AgyEvent{
		{TS: close90Err.Add(3 * time.Second), SourceFile: "cli-test.log", LineNo: 1, Level: "E", Kind: "agy_retry", Host: "api.example.com", Title: "EOF", Detail: "unexpected EOF"},
		{TS: close120FarErr.Add(8 * time.Second), SourceFile: "cli-test.log", LineNo: 2, Level: "E", Kind: "agy_retry", Host: "api.example.com", Title: "EOF", Detail: "unexpected EOF"},
	}); err != nil {
		t.Fatalf("InsertAgyEvents: %v", err)
	}

	// 1. Verify initial GET /api/settings/detection returns default standard preset.
	getRes, err := env.get("/api/settings/detection")
	if err != nil {
		t.Fatalf("GET /api/settings/detection: %v", err)
	}
	var ds DetectionSettingsResponse
	if err := json.NewDecoder(getRes.Body).Decode(&ds); err != nil {
		getRes.Body.Close()
		t.Fatalf("decode detection settings: %v", err)
	}
	getRes.Body.Close()
	if ds.Source != "default" || ds.Preset != "standard" || len(ds.OverriddenKeys) != 0 {
		t.Fatalf("unexpected default settings: %+v", ds)
	}

	// 2. Under standard: only go-pool-90-err is anomaly_drop (1); go-pool-90, pool-120-far-err, pool-180-quiet are idle_recycle (3); direct-60 is normal.
	var ov OverviewResponse
	ovRes, _ := env.get("/api/overview?window=1h")
	_ = json.NewDecoder(ovRes.Body).Decode(&ov)
	ovRes.Body.Close()
	if ov.AnomalyDropCount != 1 || ov.IdleRecycleCount != 3 || ov.CliffDropCount != 1 {
		t.Fatalf("standard overview mismatch: anomaly=%d recycle=%d cliff=%d (want 1/3/1)", ov.AnomalyDropCount, ov.IdleRecycleCount, ov.CliffDropCount)
	}

	var rr RoutingResponse
	rRes, _ := env.get("/api/routing?group=AI-Primary&window=1h")
	_ = json.NewDecoder(rRes.Body).Decode(&rr)
	rRes.Body.Close()
	if rr.Kpis.AnomalyDropCount != 1 || rr.Kpis.IdleRecycleCount != 3 || rr.Kpis.CliffDropCount != 1 {
		t.Fatalf("standard routing mismatch: %+v", rr.Kpis)
	}

	var sr SessionsResponse
	sRes, _ := env.get("/api/sessions?window=1h&limit=50")
	_ = json.NewDecoder(sRes.Body).Decode(&sr)
	sRes.Body.Close()
	if sr.AnomalyDropCount != 1 || sr.IdleRecycleCount != 3 {
		t.Fatalf("standard sessions counts mismatch: anomaly=%d recycle=%d", sr.AnomalyDropCount, sr.IdleRecycleCount)
	}
	byConn := map[string]SessionDTO{}
	for _, s := range sr.Sessions {
		byConn[s.ConnID] = s
	}
	if byConn["go-pool-90"].CloseReason != "idle_recycle" || byConn["go-pool-90"].MatchedWindowS != 90 || byConn["go-pool-90"].CorrelatedError || byConn["go-pool-90"].Process != "agy.exe" {
		t.Fatalf("unexpected go-pool-90: %+v", byConn["go-pool-90"])
	}
	if byConn["go-pool-90-err"].CloseReason != "anomaly_drop" || byConn["go-pool-90-err"].MatchedWindowS != 90 || !byConn["go-pool-90-err"].CorrelatedError {
		t.Fatalf("unexpected go-pool-90-err: %+v", byConn["go-pool-90-err"])
	}
	if byConn["pool-120-far-err"].CloseReason != "idle_recycle" || byConn["pool-120-far-err"].MatchedWindowS != 120 {
		t.Fatalf("unexpected pool-120-far-err under standard: %+v", byConn["pool-120-far-err"])
	}
	if byConn["direct-60"].CloseReason != "normal" || byConn["direct-60"].MatchedWindowS != 0 {
		t.Fatalf("unexpected direct-60: %+v", byConn["direct-60"])
	}

	// Verify GET /api/timeline exposes process basename + close_reason + correlated_error + matched_window_s + rule.
	var tr TimelineResponse
	tRes, _ := env.get("/api/timeline?window=1h&limit=50")
	_ = json.NewDecoder(tRes.Body).Decode(&tr)
	tRes.Body.Close()
	tlByConn := map[string]TimelineEvent{}
	for _, ev := range tr.Events {
		if ev.Kind == "conn_drop" {
			tlByConn[ev.ConnID] = ev
		}
	}
	if tl := tlByConn["go-pool-90"]; tl.Process != "agy.exe" || tl.CloseReason != "idle_recycle" || tl.Severity != "info" || tl.MatchedWindowS == nil || *tl.MatchedWindowS != 90 || tl.CorrelatedError == nil || *tl.CorrelatedError || tl.Rule != "DOMAIN-SUFFIX" {
		t.Fatalf("unexpected timeline go-pool-90: %+v", tl)
	}
	if tl := tlByConn["go-pool-90-err"]; tl.Process != "chrome.exe" || tl.CloseReason != "anomaly_drop" || tl.Severity != "error" || tl.CorrelatedError == nil || !*tl.CorrelatedError {
		t.Fatalf("unexpected timeline go-pool-90-err: %+v", tl)
	}

	// 3. CSRF enforcement on PUT and DELETE.
	noCSRF := putDetectionJSON(t, env.ts.URL+"/api/settings/detection", env.srv.csrfToken, "", `{"preset":"long_conn"}`)
	noCSRF.Body.Close()
	if noCSRF.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on PUT without CSRF, got %d", noCSRF.StatusCode)
	}
	noCSRFD := deleteDetection(t, env.ts.URL+"/api/settings/detection", env.srv.csrfToken, "")
	noCSRFD.Body.Close()
	if noCSRFD.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on DELETE without CSRF, got %d", noCSRFD.StatusCode)
	}

	// 4. Validation rejects invalid payloads.
	badCases := []string{
		`{}`,
		`{"preset":"unknown"}`,
		`{"anomaly_windows_s":[5]}`,
		`{"recycle_windows_s":[4000]}`,
		`{"anomaly_windows_s":[10,20,30,40,50,60,70,80,90,100,110]}`,
		`{"delay_ok_ms":600,"delay_warn_ms":600}`,
		`{"delay_ok_ms":700,"delay_warn_ms":500}`,
		`{"correlation_window_s":-1}`,
		`{"correlation_window_s":61}`,
		`{"unknown_field":123}`,
	}
	for _, body := range badCases {
		res := putDetectionJSON(t, env.ts.URL+"/api/settings/detection", env.srv.csrfToken, env.csrfToken, body)
		res.Body.Close()
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", body, res.StatusCode)
		}
	}

	// 5. Switch to long_conn preset -> 90s & 120s promote to anomaly_drop (3), 180s stays idle_recycle (1).
	putRes := putDetectionJSON(t, env.ts.URL+"/api/settings/detection", env.srv.csrfToken, env.csrfToken, `{"preset":"long_conn"}`)
	var dsLC DetectionSettingsResponse
	if err := json.NewDecoder(putRes.Body).Decode(&dsLC); err != nil {
		putRes.Body.Close()
		t.Fatalf("decode long_conn settings: %v", err)
	}
	putRes.Body.Close()
	if putRes.StatusCode != http.StatusOK || dsLC.Source != "ui" || dsLC.Preset != "long_conn" || len(dsLC.OverriddenKeys) == 0 {
		t.Fatalf("unexpected long_conn response: status=%d %+v", putRes.StatusCode, dsLC)
	}

	ovRes2, _ := env.get("/api/overview?window=1h")
	var ov2 OverviewResponse
	_ = json.NewDecoder(ovRes2.Body).Decode(&ov2)
	ovRes2.Body.Close()
	if ov2.AnomalyDropCount != 3 || ov2.IdleRecycleCount != 1 || ov2.CliffDropCount != 3 {
		t.Fatalf("long_conn overview mismatch: anomaly=%d recycle=%d cliff=%d (want 3/1/3)", ov2.AnomalyDropCount, ov2.IdleRecycleCount, ov2.CliffDropCount)
	}

	// Verify delay_ok_ms=250 from long_conn updates classifyDelayHealth on /api/routing (mock AI-Primary is 274ms -> warn instead of ok!).
	rResLC, _ := env.get("/api/routing?group=AI-Primary&window=1h")
	var rrLC RoutingResponse
	_ = json.NewDecoder(rResLC.Body).Decode(&rrLC)
	rResLC.Body.Close()
	if rrLC.Kpis.CurrentDelayMS >= 250 && rrLC.Kpis.DelayHealth != "warn" {
		t.Fatalf("expected delay_health=warn under long_conn (delay_ok=250, cur=%d), got %q", rrLC.Kpis.CurrentDelayMS, rrLC.Kpis.DelayHealth)
	}

	// 6. Explicit correlation_window_s=0 disables error correlation (go-pool-90-err becomes idle_recycle!).
	putZero := putDetectionJSON(t, env.ts.URL+"/api/settings/detection", env.srv.csrfToken, env.csrfToken, `{"correlation_window_s":0}`)
	putZero.Body.Close()
	if putZero.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for correlation_window_s=0, got %d", putZero.StatusCode)
	}
	ovResZero, _ := env.get("/api/overview?window=1h")
	var ovZero OverviewResponse
	_ = json.NewDecoder(ovResZero.Body).Decode(&ovZero)
	ovResZero.Body.Close()
	if ovZero.AnomalyDropCount != 0 || ovZero.IdleRecycleCount != 4 {
		t.Fatalf("corr=0 overview mismatch: anomaly=%d recycle=%d (want 0/4)", ovZero.AnomalyDropCount, ovZero.IdleRecycleCount)
	}

	// 7. DELETE /api/settings/detection reverts cleanly to default/standard.
	delRes := deleteDetection(t, env.ts.URL+"/api/settings/detection", env.srv.csrfToken, env.csrfToken)
	var dsReset DetectionSettingsResponse
	_ = json.NewDecoder(delRes.Body).Decode(&dsReset)
	delRes.Body.Close()
	if delRes.StatusCode != http.StatusOK || dsReset.Source != "default" || dsReset.Preset != "standard" || len(dsReset.OverriddenKeys) != 0 {
		t.Fatalf("unexpected reset response: status=%d %+v", delRes.StatusCode, dsReset)
	}

	ovRes3, _ := env.get("/api/overview?window=1h")
	var ov3 OverviewResponse
	_ = json.NewDecoder(ovRes3.Body).Decode(&ov3)
	ovRes3.Body.Close()
	if ov3.AnomalyDropCount != 1 || ov3.IdleRecycleCount != 3 {
		t.Fatalf("after DELETE overview mismatch: anomaly=%d recycle=%d (want 1/3)", ov3.AnomalyDropCount, ov3.IdleRecycleCount)
	}

	// Verify control_audit entries were recorded.
	audits, err := env.st.QueryControlAudit(ctx, now.Add(-time.Hour), "", 50)
	if err != nil {
		t.Fatalf("QueryControlAudit: %v", err)
	}
	var updOK, resetOK int
	for _, a := range audits {
		if a.Action == "settings.detection.update" && a.Result == "ok" {
			updOK++
		}
		if a.Action == "settings.detection.reset" && a.Result == "ok" {
			resetOK++
		}
	}
	if updOK < 2 || resetOK < 1 {
		t.Fatalf("expected detection audit rows, got updOK=%d resetOK=%d", updOK, resetOK)
	}
}

func TestDetectionProfilePrecedence(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/prof.db")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	prof := &config.Profile{
		Name: "test-prof",
		Detection: &config.DetectionConfig{
			Preset:             "custom",
			AnomalyWindowsS:    []int{60, 120},
			RecycleWindowsS:    []int{90, 180},
			CorrelationWindowS: 8,
			DelayOkMS:          200,
			DelayWarnMS:        450,
		},
	}
	srv := NewServerWithDeps(Deps{
		Store:         st,
		Profile:       prof,
		ProfileLoaded: true,
		Options:       ServerOptions{AllowDevCORS: true},
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	res, err := testBearerGet(t, srv.AuthToken(), ts.URL+"/api/settings/detection")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	var ds DetectionSettingsResponse
	_ = json.NewDecoder(res.Body).Decode(&ds)
	res.Body.Close()
	if ds.Source != "profile" || ds.Base.DelayOkMS != 200 || ds.Effective.CorrelationWindowS != 8 || len(ds.OverriddenKeys) != 0 {
		t.Fatalf("unexpected profile-backed detection settings: %+v", ds)
	}

	// Override via UI, then DELETE -> reverts cleanly back to profile (NOT built-in default!).
	putRes := putDetectionJSON(t, ts.URL+"/api/settings/detection", srv.csrfToken, srv.csrfHeaderValue(), `{"delay_ok_ms":150}`)
	var dsUI DetectionSettingsResponse
	_ = json.NewDecoder(putRes.Body).Decode(&dsUI)
	putRes.Body.Close()
	if dsUI.Source != "ui" || dsUI.Effective.DelayOkMS != 150 || dsUI.Base.DelayOkMS != 200 || dsUI.Defaults.DelayOkMS != 300 {
		t.Fatalf("unexpected UI-overridden settings: %+v", dsUI)
	}
	if !bytes.Contains([]byte(strings.Join(dsUI.OverriddenKeys, ",")), []byte("delay_ok_ms")) {
		t.Fatalf("expected delay_ok_ms in overridden_keys, got %v", dsUI.OverriddenKeys)
	}

	delRes := deleteDetection(t, ts.URL+"/api/settings/detection", srv.csrfToken, srv.csrfHeaderValue())
	var dsReverted DetectionSettingsResponse
	_ = json.NewDecoder(delRes.Body).Decode(&dsReverted)
	delRes.Body.Close()
	if dsReverted.Source != "profile" || dsReverted.Effective.DelayOkMS != 200 || len(dsReverted.OverriddenKeys) != 0 {
		t.Fatalf("expected revert to profile, got %+v", dsReverted)
	}
}
