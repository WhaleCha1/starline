package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestScenariosCLI(t *testing.T) {
	t.Setenv("STARLINE_AUTH_TOKEN", "fake")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.RequestURI() != "/api/proxies?compact=1" || r.Header.Get("Authorization") != "Bearer fake" {
			t.Error("unexpected request")
		}
		w.Write([]byte(`{"groups":[{"name":"AI","scenario":"ai","scenario_ready":true,"now":"private-value","all":["private-value"]},{"name":"Video","scenario":"video"},{"name":"private-value"}]}`))
	}))
	defer ts.Close()
	for _, id := range []string{"ai", "video", "daily"} {
		out, stderr, code := execCtl(t, "--addr", ts.URL, "--json", "--compact", "scenarios", id)
		var got struct{ Groups []scenarioGroup }
		if code != 0 || stderr != "" || strings.Contains(out, "private-value") || json.Unmarshal([]byte(out), &got) != nil {
			t.Fatal(out, stderr)
		}
		if id == "daily" {
			if out != "{\"groups\":[]}\n" {
				t.Fatal(out)
			}
			continue
		}
		if len(got.Groups) != 1 || got.Groups[0].Scenario != id || got.Groups[0].Ready != (id == "ai") {
			t.Fatal(out)
		}
	}
}
