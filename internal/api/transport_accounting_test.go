package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"starline/internal/mihomo"
)

func TestTransportAccountingActiveAndClosed(t *testing.T) {
	s, ts, _, _, token := newP2ATestEnv(t)
	now := time.Now().UTC()
	// Identical route labels and destinations cannot prove transport identity.
	outer := mihomo.Connection{ID: "outer", Metadata: mihomo.Metadata{Type: "Inner", Network: "tcp"}, Upload: 110, Download: 230, Chains: []string{"COMPATIBLE", "pool"}}
	app := mihomo.Connection{ID: "app", Metadata: mihomo.Metadata{Type: "Tun", Network: "tcp"}, Upload: 100, Download: 200, Chains: outer.Chains}
	s.tracker.IngestSnapshotWithTotals([]mihomo.Connection{outer, app}, 150, 260, now)
	get := func(path string, target any) {
		t.Helper()
		resp, raw := doAuthJSON(t, ts, token, http.MethodGet, path, nil)
		if resp.StatusCode != 200 {
			t.Fatalf("%s: HTTP %d: %s", path, resp.StatusCode, raw)
		}
		if err := json.Unmarshal(raw, target); err != nil {
			t.Fatal(err)
		}
	}
	check := func(hasCounters bool) {
		t.Helper()
		var ov OverviewResponse
		get("/api/overview", &ov)
		if hasCounters {
			if ov.KernelUpBytes == nil || *ov.KernelUpBytes != 150 || ov.KernelDownBytes == nil || *ov.KernelDownBytes != 260 || ov.KernelCountersObservedAt == nil || ov.KernelEpochObservedAt == nil {
				t.Fatalf("missing or incorrect independent kernel counters: %+v", ov)
			}
		} else if ov.KernelUpBytes != nil || ov.KernelDownBytes != nil || ov.KernelCountersObservedAt != nil || ov.KernelEpochObservedAt != nil {
			t.Fatal("exposed counters without a sample")
		}
		if ov.TodayUpBytes != 100 || ov.TodayDownBytes != 200 || ov.TodayTransportUpBytes != 110 || ov.TodayTransportDownBytes != 230 {
			t.Fatalf("overview included transport in application totals or lost raw bytes: %+v", ov)
		}
	}
	check(true)
	var active ActiveResponse
	get("/api/active", &active)
	if len(active.Connections) != 2 {
		t.Fatal("raw connections missing")
	}
	for _, c := range active.Connections {
		if c.IsTransport != (c.ID == "outer") || (c.IsTransport && c.UpBytes != 110) {
			t.Fatalf("bad active attribution: %+v", c)
		}
	}
	closed := s.tracker.IngestSnapshot(nil, now)
	if err := s.store.InsertConnSessions(t.Context(), closed); err != nil {
		t.Fatal(err)
	}
	check(false)
	var sessions SessionsResponse
	get("/api/sessions", &sessions)
	if len(sessions.Sessions) != 2 {
		t.Fatal("raw sessions missing")
	}
	for _, c := range sessions.Sessions {
		if c.IsTransport != (c.ConnID == "outer") || (c.IsTransport && c.DownBytes != 230) {
			t.Fatalf("bad session attribution: %+v", c)
		}
	}
	up, down, err := s.store.QueryTrafficSince(t.Context(), now)
	if err != nil || up != 100 || down != 200 {
		t.Fatalf("traffic since: %d/%d, %v", up, down, err)
	}
}
