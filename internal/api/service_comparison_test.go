package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"starline/internal/store"
)

func TestAnomalyTrend(t *testing.T) {
	for _, tc := range []struct {
		oldN, oldDrops, newN, newDrops int64
		want                           string
	}{
		{0, 0, 0, 0, "insufficient"}, {19, 19, 100, 0, "insufficient"}, {20, 0, 19, 19, "insufficient"},
		{20, 0, 20, 0, "unclear"}, {40, 3, 80, 5, "unclear"}, {20, 10, 20, 0, "lower"}, {20, 0, 20, 10, "higher"},
		{100, 4, 1000, 40, "unclear"},
	} {
		got := anomalyTrend(store.ServiceHistory{Total: tc.oldN, Anomaly: tc.oldDrops}, store.ServiceHistory{Total: tc.newN, Anomaly: tc.newDrops})
		if got != tc.want {
			t.Errorf("%+v got %s", tc, got)
		}
	}
}

func TestGroupChangeFollowUp(t *testing.T) {
	s, ts, k, _, token := newP2ATestEnv(t)
	ctx := t.Context()
	rec := seedLocalProfile(t, s, s.store, "p", "Test", websiteFixture)
	if err := s.store.SetActiveProfile(ctx, rec.ID); err != nil {
		t.Fatal(err)
	}
	pivot := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second)
	a := store.Assignment{Kind: "service", Target: "claude", Group: "Work", PreviousGroup: "Other", Hosts: []string{"claude.ai", "api.anthropic.com"}, PreviousHosts: []string{"claude.ai"}, ChangedAt: pivot, ChangeID: "fixture"}
	save := func() {
		t.Helper()
		if err := s.store.SaveAssignment(ctx, rec.ID, a); err != nil {
			t.Fatal(err)
		}
	}
	get := func(path string, out any) {
		t.Helper()
		resp, raw := doAuthJSON(t, ts, token, http.MethodGet, "/api/"+path, nil)
		if resp.StatusCode != 200 || strings.Contains(string(raw), "private-value") || json.Unmarshal(raw, out) != nil {
			t.Fatalf("%s: %s", path, raw)
		}
	}
	save()
	if comparisonWindow(a, pivot.Add(-time.Second)) != 0 || comparisonWindow(a, pivot.Add(45*time.Minute)) != 45*time.Minute {
		t.Fatal("wrong observation window")
	}
	var rows []store.ConnSession
	var retries []store.AgyEvent
	for i := 0; i < 20; i++ {
		for _, after := range []bool{false, true} {
			start, group, duration := pivot.Add(-time.Hour), "Other", 60*time.Second
			if after {
				start, group, duration = pivot.Add(time.Hour), "Work", 90*time.Second
			}
			start = start.Add(time.Duration(i) * time.Minute)
			if !after {
				retries = append(retries, store.AgyEvent{Host: "claude.ai", TS: start.Add(duration), LineNo: i + 1})
			}
			rows = append(rows, store.ConnSession{Host: "claude.ai", Rule: "Domain", RulePayload: "claude.ai", Chain: []string{"private-value", group}, OpenTS: start, CloseTS: start.Add(duration), DurationMS: duration.Milliseconds(), IdleBeforeCloseMS: 50000})
		}
	}
	if err := s.store.InsertConnSessions(ctx, rows); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.InsertAgyEvents(ctx, retries); err != nil {
		t.Fatal(err)
	}
	var doc doctorReport
	get("doctor", &doc)
	if !slices.Equal(doc.RecentServiceChanges, []string{"claude"}) {
		t.Fatal(doc)
	}
	var d serviceDiagnosis
	get("diagnostics/service?service=claude", &d)
	c := d.Comparison
	if c == nil || c.WindowSeconds != 86400 || c.PreviousGroup != "Other" || len(c.Hosts) != 1 || c.Hosts[0].Trend != "lower" || c.Hosts[0].Before.Anomaly != 20 || c.Hosts[0].After.Idle != 20 || d.History == nil || d.History.Total != 0 || k.reloadedCount != 0 {
		t.Fatalf("comparison %+v history %+v", c, d.History)
	}
	a.ChangedAt = pivot.Add(-6 * 24 * time.Hour)
	save()
	get("doctor", &doc)
	if len(doc.RecentServiceChanges) != 0 {
		t.Fatal(doc)
	}
	for _, tc := range []struct {
		previous string
		changed  time.Time
		hosts    []string
	}{
		{"Other", a.ChangedAt, a.Hosts},
		{"", pivot, nil},
		{"Work", pivot, a.Hosts},
		{"Other", pivot, []string{"unrelated.example"}},
	} {
		a.PreviousGroup, a.ChangedAt, a.PreviousHosts = tc.previous, tc.changed, tc.hosts
		save()
		d = serviceDiagnosis{}
		get("diagnostics/service?service=claude", &d)
		if d.Comparison != nil {
			t.Fatalf("unexpected comparison for %+v", tc)
		}
	}
}
