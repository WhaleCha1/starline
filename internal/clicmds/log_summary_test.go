package clicmds

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"starline/internal/apiclient"
)

func TestLogSummary(t *testing.T) {
	const reply = `{"window":"6h","bucket":"5m","since":"2026-12-26T10:00:00Z","until":"2026-12-26T16:00:00Z","earliest":"2026-12-26T12:04:00Z","truncated":true,"total":101,"dropped_count":9,"buckets":[{"start":"2026-12-26T13:05:00Z","source":"kernel","level":"warn","count":101}]}`
	want := url.Values{"window": {"6h"}, "bucket": {"5m"}, "source": {"kernel"}, "level": {"warn"}, "q": {"a + b"}, "group": {"Work & AI"}, "conn_id": {"abc"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/logs/summary" || r.URL.Query().Encode() != want.Encode() || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("unexpected summary request %s %s", r.Method, r.URL)
		}
		_, _ = w.Write([]byte(reply))
	}))
	defer srv.Close()
	for _, jsonMode := range []bool{false, true} {
		var out bytes.Buffer
		env, asJSON, _, _, window := newTestEnv(srv.URL, jsonMode, &out)
		*window = "6h"
		*asJSON = jsonMode
		env.CompactJSON = asJSON
		cmd := NewLogsCmd(env)
		cmd.SetArgs([]string{"--bucket", "5m", "--level", "warn", "--source", "kernel", "--group", "Work & AI", "--conn", "abc", "-q", "a + b"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if jsonMode {
			var got, expected any
			if strings.Contains(strings.TrimSpace(out.String()), "\n") || json.Unmarshal(out.Bytes(), &got) != nil || json.Unmarshal([]byte(reply), &expected) != nil || !reflect.DeepEqual(got, expected) {
				t.Fatal(out.String())
			}
			continue
		}
		for _, value := range []string{"window=6h bucket=5m total=101 truncated=true", "earliest_buffered=2026-12-26T12:04:00Z", "lifetime_dropped=9", "2026-12-26T13:05:00Z", "WARN", "kernel"} {
			if !strings.Contains(out.String(), value) {
				t.Errorf("missing %q in %s", value, out.String())
			}
		}
	}
}

func TestLogSummaryRejectsBadFlagsBeforeConnecting(t *testing.T) {
	for _, tc := range []struct {
		window string
		args   []string
	}{
		{"24h", []string{"--bucket", ""}},
		{"24h", []string{"--bucket", "1m"}},
		{"30d", []string{"--bucket", "1d"}},
		{"24h", []string{"--bucket", "1h", "--tail", "100"}},
		{"24h", []string{"--bucket", "1h", "--before-id", "42"}},
		{"24h", []string{"--bucket", "1h", "-f"}},
	} {
		cmd := NewLogsCmd(&Env{Window: &tc.window})
		cmd.SilenceErrors, cmd.SilenceUsage = true, true
		cmd.SetArgs(tc.args)
		err := cmd.Execute()
		if ce, ok := err.(*apiclient.CLIError); !ok || ce.Code != apiclient.ExitBadArgs {
			t.Errorf("args %v window %s: %v", tc.args, tc.window, err)
		}
	}
}
