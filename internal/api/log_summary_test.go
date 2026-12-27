package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"starline/internal/logging"
)

func TestLogSummary(t *testing.T) {
	logs, err := logging.NewManager("", "silent")
	if err != nil {
		t.Fatal(err)
	}
	defer logs.Close()
	opts := []logging.Option{logging.WithConnID("hidden-id"), logging.WithGroup("hidden-group"), logging.WithFields(map[string]string{"hidden": "value"})}
	logs.Warn("kernel", "hidden retry message", opts...)
	logs.Error("kernel", "hidden retry message", opts...)
	logs.Warn("kernel", "unrelated", opts...)
	logs.Info("kernel", "retry", opts...)
	logs.Warn("kernel", "retry")
	logs.Warn("system", "retry", opts...)
	s := NewServerWithDeps(Deps{Logs: logs, Options: ServerOptions{AuthToken: "test"}})
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	const path = "/api/logs/summary"
	res, raw := doAuthJSON(t, ts, "test", http.MethodGet, path+"?source=kernel&level=warn&q=RETRY&conn_id=hidden-id&group=hidden-group", nil)
	var payload struct {
		Window, Bucket string
		logging.Summary
	}
	if res.StatusCode != 200 || strings.Contains(string(raw), "hidden") || strings.Contains(string(raw), "retry") || json.Unmarshal(raw, &payload) != nil {
		t.Fatalf("unexpected summary %d: %s", res.StatusCode, raw)
	}
	if payload.Window != "24h" || payload.Bucket != "1h" || payload.Total != 2 || len(payload.Buckets) != 2 || !payload.Truncated || payload.Earliest == nil {
		t.Fatal(payload)
	}
	for _, query := range []string{"window=1h&bucket=5m", "window=6h", "window=7d&bucket=1d"} {
		res, raw := doAuthJSON(t, ts, "test", http.MethodGet, path+"?"+query, nil)
		if res.StatusCode != 200 || json.Unmarshal(raw, &payload) != nil || payload.Total != 6 {
			t.Fatalf("%s: %d %s", query, res.StatusCode, raw)
		}
	}
	for _, query := range []string{"window=30d", "window=-1h", "bucket=2m", "bucket=0", "level=wrong", "limit=1", "since_id=1", "before_id=1"} {
		res, _ := doAuthJSON(t, ts, "test", http.MethodGet, path+"?"+query, nil)
		if res.StatusCode != 400 {
			t.Errorf("%s: expected HTTP 400, got %d", query, res.StatusCode)
		}
	}
}
