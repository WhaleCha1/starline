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

func TestReadOnlyReports(t *testing.T) {
	t.Setenv("STARLINE_AUTH_TOKEN", "fake")
	const usage = `{"window":"7d","by":"service","scope":"closed_sessions","earliest":"2026-12-25T21:00:00Z","truncated":true,
       "total":{"closed_count":37,"up_bytes":2048,"down_bytes":4096,"anomaly_drop_count":1,"suspected_timeout_count":3,"idle_recycle_count":5},
       "rows":[{"key":"codex","evidence":"ai_client","up_bytes":1024,"closed_count":24},{"key":"chatgpt","evidence":"exact_host","closed_count":8}],"future":true}`
	const diagnostics = `{"window":"90m","earliest":"2026-12-25T21:00:00Z","closed_count":10,"anomaly_drop_count":1,"suspected_timeout_count":2,"idle_recycle_count":4,
       "warning_count":12,"error_count":2,"logs_truncated":true,"log_earliest":"2026-12-25T20:00:00Z","log_dropped_count":3,
       "patterns_scope":"retained_warnings","patterns_truncated":false,
       "patterns":[{"category":"timeout","source":"mihomo","count":8,"process":"app.exe","last_seen":"2026-12-25T21:15:00Z"}],"future":true`
	const network = diagnostics + `,"connected":true,"active_count":17,"system_proxy":"owned","tun_enabled":true}`
	for _, tc := range []struct {
		args, uri, reply string
		want             []string
	}{
		{"usage", "/api/usage?by=app&limit=20&window=24h", `{"window":"24h","by":"app","scope":"closed_sessions","total":{},"rows":[]}`, []string{"No closed sessions"}},
		{"usage --by group --limit 100 --window 15m", "/api/usage?by=group&limit=100&window=15m", `{"window":"15m","by":"group","total":{"closed_count":1},"rows":[{"key":"Work\nGroup","evidence":"outer_group","closed_count":1}]}`, []string{`"Work\nGroup" evidence=outer_group`}},
		{"usage --by service --limit 2 --window 7d", "/api/usage?by=service&limit=2&window=7d", usage, []string{"scope=closed_sessions earliest=2026-12-25T21:00:00Z truncated=true", "up=2.0 KiB down=4.0 KiB closed=37 anomaly=1 suspected_timeout=3 idle=5", `"codex" evidence=ai_client up=1.0 KiB`, `"chatgpt" evidence=exact_host`}},
		{"diagnose network --window 90m", "/api/diagnostics/network?window=90m", network, []string{"connected=true system_proxy=owned tun=true active=17", "closed=10 anomaly=1 suspected_timeout=2 idle=4"}},
		{"diagnose network", "/api/diagnostics/network?window=24h", `{"window":"24h","connected":false,"tun_enabled":false,"system_proxy":"off","log_earliest":null}`, []string{"connected=false system_proxy=off tun=false active=unavailable"}},
		{"diagnose anomalies --window 90m", "/api/diagnostics/anomalies?window=90m", diagnostics + "}", []string{"warnings=12 errors=2 earliest=2026-12-25T20:00:00Z truncated=true lifetime_dropped=3", "scope=retained_warnings truncated=false", `mihomo timeout count=8 last_seen=2026-12-25T21:15:00Z process="app.exe"`}},
	} {
		t.Run(tc.args, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodGet || r.URL.RequestURI() != tc.uri || r.Header.Get("Authorization") != "Bearer fake" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
				}
				_, _ = w.Write([]byte(tc.reply))
			}))
			defer srv.Close()
			args := append([]string{"--addr", srv.URL}, strings.Fields(tc.args)...)
			out, stderr, code := execCtl(t, args...)
			if code != 0 || stderr != "" || calls.Load() != 1 {
				t.Fatalf("exit=%d calls=%d stdout=%s stderr=%s", code, calls.Load(), out, stderr)
			}
			for _, part := range tc.want {
				if !strings.Contains(out, part) {
					t.Errorf("missing %q in %s", part, out)
				}
			}
			if strings.HasPrefix(tc.args, "diagnose anomalies") && strings.Contains(out, "live:") {
				t.Error("invented live status")
			}
			out, stderr, code = execCtl(t, append(args, "--json", "--compact")...)
			var got, want any
			if code != 0 || stderr != "" || calls.Load() != 2 || strings.Contains(strings.TrimSpace(out), "\n") || json.Unmarshal([]byte(out), &got) != nil || json.Unmarshal([]byte(tc.reply), &want) != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("expected complete single-line JSON, got exit=%d stdout=%s stderr=%s", code, out, stderr)
			}
		})
	}
}

func TestReportsRejectBadInputsBeforeRequest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") }))
	defer srv.Close()
	for _, input := range []string{"usage --by host", "usage --limit 0", "usage --limit 101", "usage --window 366d", "diagnose network --window 0s", "diagnose anomalies --window 9000h", "diagnose anomalies --window invalid"} {
		args := append([]string{"--json", "--addr", srv.URL}, strings.Fields(input)...)
		out, stderr, code := execCtl(t, args...)
		if code != apiclient.ExitBadArgs || out != "" || !json.Valid([]byte(stderr)) {
			t.Errorf("%s: exit=%d stdout=%s stderr=%s", input, code, out, stderr)
		}
	}
}
