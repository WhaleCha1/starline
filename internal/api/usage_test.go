package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"starline/internal/store"
)

func TestUsageAPI(t *testing.T) {
	s, ts, k, _, token := newP2ATestEnv(t)
	call := func(query string, want int) UsageResponse {
		t.Helper()
		res, body := doAuthJSON(t, ts, token, http.MethodGet, "/api/usage"+query, nil)
		var got UsageResponse
		if res.StatusCode != want || json.Unmarshal(body, &got) != nil || strings.Contains(string(body), "private-value") {
			t.Fatalf("unexpected response %d: %s", res.StatusCode, body)
		}
		if want == 200 && res.Header.Get("Cache-Control") != "no-store" {
			t.Fatal("usage history must not be cached")
		}
		return got
	}
	for _, bad := range []string{"?by=private-value", "?limit=0", "?limit=101", "?limit=private-value", "?window=private-value", "?window=366d"} {
		call(bad, 400)
	}
	empty := call("", 200)
	if empty.Rows == nil || empty.Earliest != "" || empty.Window != "24h" || empty.Scope != "closed_sessions" || empty.By != "app" {
		t.Fatal(empty)
	}
	closeTS := time.Now().Add(-time.Minute)
	err := s.store.InsertConnSessions(t.Context(), []store.ConnSession{
		{CloseTS: closeTS, Host: "CLAUDE.AI.", Chain: []string{"private-value", "Work"}, Process: "codex.exe", DownBytes: 10},
		{CloseTS: closeTS, Host: "private-value", Process: `C:\private-value\codex.exe`, Chain: []string{"private-value"}, UpBytes: 1},
		{CloseTS: closeTS, Host: "private-value", Process: "codex.exe", Chain: []string{"private-value", "https://private-value"}, UpBytes: 5},
	})
	if err != nil {
		t.Fatal(err)
	}
	app := call("?limit=1", 200)
	if !app.Truncated || app.Total.ClosedCount != 3 || len(app.Rows) != 1 || app.Rows[0].Key != "codex.exe" || app.Rows[0].ClosedCount != 2 {
		t.Fatal(app)
	}
	group := call("?by=group", 200)
	if len(group.Rows) != 2 || group.Rows[0].Key != "Work" || group.Rows[1].Evidence != "unknown" {
		t.Fatal(group)
	}
	service := call("?by=service&window=6h", 200)
	if len(service.Rows) != 3 || service.Rows[0].Key != "claude" || service.Rows[1].Evidence != "ai_client" || service.Rows[2].Evidence != "unknown" || k.reloadedCount != 0 {
		t.Fatal(service)
	}
	if err := s.store.InsertConnSessions(t.Context(), []store.ConnSession{
		{CloseTS: closeTS, Host: "aicode.googleapis.com", Chain: []string{"Exit", "Gemini"}, DownBytes: 42},
	}); err != nil {
		t.Fatal(err)
	}
	serviceWithAG := call("?by=service&window=6h", 200)
	if len(serviceWithAG.Rows) != 4 || serviceWithAG.Rows[0].Key != "antigravity" || serviceWithAG.Rows[0].Evidence != "exact_host" || serviceWithAG.Rows[0].DownBytes != 42 {
		t.Fatal(serviceWithAG)
	}
}
