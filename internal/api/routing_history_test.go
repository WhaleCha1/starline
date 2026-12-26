package api

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"starline/internal/config"
	"starline/internal/store"
)

func TestRoutingHistoryOptInAndLiveSwitch(t *testing.T) {
	env := newMockAPIEnv(t)
	const endpoint = "/api/routing?group=AI-Failover&window=1h"
	get := func(suffix string) RoutingResponse {
		t.Helper()
		resp, raw := env.doReq(http.MethodGet, endpoint+suffix, nil, nil)
		var rt RoutingResponse
		if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &rt) != nil || len(rt.Candidates) != 2 {
			t.Fatalf("unexpected routing response: %d %s", resp.StatusCode, raw)
		}
		return rt
	}
	ctx := context.Background()
	now := time.Now().UTC()
	insert := func(id, node, group string) {
		t.Helper()
		if err := env.st.InsertConnSessions(ctx, []store.ConnSession{{
			ConnID: id, Host: "sample.test", Chain: []string{node, group},
			OpenTS: now.Add(-2 * time.Minute), CloseTS: now.Add(-time.Minute), DurationMS: 60000,
		}}); err != nil {
			t.Fatal(err)
		}
	}
	insert("other-primary", "Exit-Primary", "Other")
	insert("other-backup", "Exit-Backup", "Other")
	const cached = "&history_cache=1"
	first := get(cached)
	if first.Kpis.ClosedCount != 0 || first.Candidates[0].SurvivalSampleCount != 0 || first.Candidates[1].SurvivalSampleCount != 1 {
		t.Fatalf("only inactive backups can use global statistics: %+v", first.Candidates)
	}
	insert("local", "Exit-Primary", "AI-Failover")
	if got := get(cached); got.Kpis.ClosedCount != 0 {
		t.Fatal("opt-in read did not reuse recent history")
	}
	if got := get(""); got.Kpis.ClosedCount != 1 || got.Candidates[0].SurvivalSampleCount != 1 {
		t.Fatal("default API reads must stay exact and prefer group statistics")
	}
	env.pp.RecordExpectedSwitch("AI-Failover", "Exit-Backup")
	got := get(cached)
	if got.Group.Now != "Exit-Backup" || got.Kpis.ClosedCount != 1 || got.Candidates[1].SurvivalSampleCount != 0 {
		t.Fatalf("switch reused stale fallback statistics: %+v", got.Candidates)
	}
	insert("new", "Exit-Backup", "AI-Failover")
	if err := env.st.SetAppSetting(ctx, store.AppSettingDetectionKey, `{"long_conn_min_s":120}`); err != nil {
		t.Fatal(err)
	}
	if got := get(cached); got.Kpis.ClosedCount != 2 || got.Candidates[1].LongConnSampleCount != 0 {
		t.Fatal("detection change failed to invalidate the snapshot")
	}
}

func TestRoutingHistoryCacheCoalescingAndExpiry(t *testing.T) {
	var cache routingHistoryCache
	var calls atomic.Int32
	now := time.Now()
	started, release := make(chan struct{}), make(chan struct{})
	load := func(ctx context.Context) (routingHistory, bool) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		return routingHistory{end: now, hasGroup: ctx.Err() == nil}, ctx.Err() == nil
	}
	first, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		cache.get(first, "k", now, load)
	}()
	<-started
	cancel()
	<-done
	close(release)
	if got := cache.get(context.Background(), "k", now, load); !got.hasGroup || calls.Load() != 1 {
		t.Fatal("canceling a waiter canceled the shared query")
	}
	cache.get(context.Background(), "k", now.Add(routingHistoryTTL), load)
	if calls.Load() != 2 {
		t.Fatal("expired history was returned")
	}
}

func TestRoutingHistoryScope(t *testing.T) {
	env := newMockAPIEnv(t)
	now := time.Now().UTC()
	det := config.DefaultDetection()
	query := func(host, leaf string) time.Time {
		return env.srv.queryRoutingHistory(context.Background(), now.Add(-time.Hour), now,
			"custom", host, "A", []routingTarget{{Name: "B", Leaf: leaf}}, det, true).end
	}
	initial := query("a.test", "x")
	now = now.Add(time.Second)
	if query("a.test", "x") != initial || query("b.test", "x") != now {
		t.Fatal("host-specific history was mixed")
	}
	now = now.Add(time.Second)
	if query("b.test", "y") != now {
		t.Fatal("nested proxy target change was ignored")
	}
}
