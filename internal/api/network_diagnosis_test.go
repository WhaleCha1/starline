package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"starline/internal/collector"
	"starline/internal/logging"
	"starline/internal/store"
)

func TestNetworkDiagnosis(t *testing.T) {
	s, ts, _, _, token := newP2ATestEnv(t)
	ctx := t.Context()
	now := time.Now().UTC()
	s.logs.AttachStore(s.store)
	const id = "hidden-connection"
	const msg = "[TCP] dial DIRECT (match GeoIP) hidden.example: i/o timeout"
	if err := s.store.InsertConnSessions(ctx, []store.ConnSession{{ConnID: id, Process: "Codex.exe", OpenTS: now.Add(-time.Minute), CloseTS: now, Host: "hidden.example", Chain: []string{"hidden-node"}, UpBytes: 123}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.InsertSystemLog(ctx, store.SystemLogRecord{TS: now.Add(-time.Minute), Source: "mihomo", Level: "warn", Message: msg, ConnID: id}); err != nil {
		t.Fatal(err)
	}
	s.logs.Warn("mihomo", msg, logging.WithConnID(id))
	s.logs.Error("hidden-source", "hidden.example no such host")
	s.logs.Info("system", "hidden")
	for _, mode := range []string{"network", "anomalies"} {
		path := "/api/diagnostics/" + mode
		res, raw := doAuthJSON(t, ts, token, http.MethodGet, path+"?window=1h", nil)
		var got networkDiagnosis
		if res.StatusCode != 200 || strings.Contains(string(raw), "hidden") || json.Unmarshal(raw, &got) != nil || res.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("unsafe or invalid response for %s: %d", mode, res.StatusCode)
		}
		if got.ClosedCount != 1 || got.UpBytes != 123 || got.WarningCount != 2 || got.ErrorCount != 1 || len(got.Patterns) != 2 || !got.LogsTruncated || got.LogEarliest == nil {
			t.Fatalf("%+v", got)
		}
		if p := got.Patterns[0]; p.Count != 2 || p.Category != "direct_timeout" || p.Process != "codex.exe" || p.LastSeen.Before(now.Truncate(time.Millisecond)) {
			t.Fatalf("%+v", p)
		}
		if p := got.Patterns[1]; p.Category != "dns" || p.Process != "" || p.Source != "other" {
			t.Fatalf("%+v", p)
		}
		if (got.Connected != nil) != (mode == "network") {
			t.Fatal("wrong live scope")
		}
		if res, _ := doAuthJSON(t, ts, token, http.MethodGet, path+"?window=-1h", nil); res.StatusCode != 400 {
			t.Fatal("invalid window accepted")
		}
	}
}

func TestNetworkDiagnosisAmbiguousIDs(t *testing.T) {
	s, ts, _, _, token := newP2ATestEnv(t)
	now := time.Now().UTC()
	for _, process := range []string{"a.exe", "b.exe"} {
		if err := s.store.InsertConnSessions(t.Context(), []store.ConnSession{{ConnID: "same", Process: process, OpenTS: now.Add(-time.Minute), CloseTS: now}}); err != nil {
			t.Fatal(err)
		}
	}
	s.logs.Warn("collector", "connection reset", logging.WithConnID("same"))
	_, raw := doAuthJSON(t, ts, token, http.MethodGet, "/api/diagnostics/anomalies", nil)
	var got networkDiagnosis
	if json.Unmarshal(raw, &got) != nil || len(got.Patterns) != 1 || got.Patterns[0].Process != "" {
		t.Fatal("ambiguous process attribution")
	}
}
func TestCountLivePaths(t *testing.T) {
	got := countLivePaths([]collector.ActiveConnection{
		{Chain: []string{"one", "middle", "A"}}, {Chain: []string{"one", "A"}}, {Chain: []string{"one", "B"}},
		{Chain: []string{"two", "C"}}, {Chain: []string{"two", "A"}, IsTransport: true},
		{Chain: []string{"COMPATIBLE", "D"}}, {Chain: []string{"DIRECT", "D"}}, {Chain: []string{"unknown"}},
	})
	if *got != (livePathCounts{Groups: 3, Exits: 2, SharedExits: 1}) {
		t.Fatal(got)
	}
}
