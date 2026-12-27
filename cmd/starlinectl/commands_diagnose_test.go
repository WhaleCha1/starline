package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"starline/internal/apiclient"
)

func TestDiagnoseService(t *testing.T) {
	t.Setenv("STARLINE_AUTH_TOKEN", "fake")
	const partial = `{"service":"claude","group":"Work","status":"partial","hosts":["claude.ai","api.anthropic.com"],"matched_hosts":["claude.ai"],"live_available":true,"routes":[{"host":"claude.ai","count":2,"chain":["Work","Exit"]}],"history":{"total":12,"anomaly":1,"idle":3,"suspected":2},"next_step":"reconnect","comparison":{"previous_group":"Old","window_seconds":3600,"minimum_samples":20,"hosts":[{"host":"claude.ai","trend":"lower","before":{"total":40,"anomaly":14},"after":{"total":26,"anomaly":0}}]},"extra":true}`
	const offline = `{"service":"claude","status":"unassigned","live_available":false,"history":null,"next_step":"start_core"}`
	for _, tc := range []struct {
		name, reply string
		flags, want []string
	}{
		{"compact", partial, []string{"--json", "--compact", "--window", "24h"}, nil},
		{"human", partial, nil, []string{"status=partial", "exact hosts: claude.ai, api.anthropic.com", "matched hosts: claude.ai", "claude.ai (2)", "Work -> Exit", "closed=12 anomaly=1 idle=3 suspected_timeout=2", "14/40 -> 0/26 trend=lower", "next: reconnect"}},
		{"offline", offline, nil, []string{"live routes: unavailable", "24h (all profiles): unavailable", "next: start_core"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodGet || r.URL.RequestURI() != "/api/diagnostics/service?service=claude" || r.Header.Get("Authorization") != "Bearer fake" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
				}
				_, _ = w.Write([]byte(tc.reply))
			}))
			defer srv.Close()
			args := append([]string{"--addr", srv.URL, "diagnose", "service", "Claude"}, tc.flags...)
			out, stderr, code := execCtl(t, args...)
			if code != 0 || stderr != "" || calls.Load() != 1 {
				t.Fatalf("exit=%d calls=%d stdout=%s stderr=%s", code, calls.Load(), out, stderr)
			}
			if tc.want == nil {
				var got, want any
				if strings.Contains(strings.TrimSpace(out), "\n") || json.Unmarshal([]byte(out), &got) != nil || json.Unmarshal([]byte(tc.reply), &want) != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("expected complete single-line JSON, got %s", out)
				}
			}
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q in %s", want, out)
				}
			}
		})
	}
}

func TestDiagnoseServiceRejectsInvalidInputLocally(t *testing.T) {
	t.Setenv("STARLINE_AUTH_TOKEN", "fake")
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected HTTP request")
	}))
	defer srv.Close()
	for _, args := range [][]string{{"https://claude.ai/?secret"}, {"claude", "--window", "7d"}} {
		base := []string{"--addr", srv.URL, "--json", "diagnose", "service"}
		out, stderr, code := execCtl(t, append(base, args...)...)
		if code != apiclient.ExitBadArgs || out != "" || !json.Valid([]byte(stderr)) || strings.Contains(stderr, "secret") {
			t.Fatalf("exit=%d stdout=%s stderr=%s", code, out, stderr)
		}
	}
}
