package clicmds

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"starline/internal/apiclient"
)

func newTestEnv(srvURL string, compact bool, out *bytes.Buffer) (*Env, *bool, *bool, *bool, *string) {
	jsonOut := false
	dryRun := false
	yes := false
	window := "24h"
	timeout := 5 * time.Second
	env := &Env{
		Client: func() (*apiclient.Client, error) {
			return apiclient.NewWithToken(srvURL, timeout, "tok")
		},
		Window:  &window,
		DryRun:  &dryRun,
		Yes:     &yes,
		JSONOut: &jsonOut,
		Timeout: &timeout,
		Out:     out,
		Compact: compact,
	}
	return env, &jsonOut, &dryRun, &yes, &window
}

func TestSplitTargetPort(t *testing.T) {
	cases := []struct {
		in, wantHost, wantPort string
	}{
		{"example.com", "example.com", ""},
		{"example.com:443", "example.com", "443"},
		{"https://api.example.com:8443/v1", "api.example.com", "8443"},
		{"[::1]:7897", "::1", "7897"},
	}
	for _, tc := range cases {
		h, p := splitTargetPort(tc.in)
		if h != tc.wantHost || p != tc.wantPort {
			t.Errorf("splitTargetPort(%q) = (%q, %q), want (%q, %q)", tc.in, h, p, tc.wantHost, tc.wantPort)
		}
	}
}

func TestStatusModes(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/health":
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "0.2.0", "mihomo_connected": true, "sample_count": 10, "uptime_s": 12})
		case "/api/overview":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"window": "24h", "active_count": 2, "closed_count": 5,
				"cliff_drop_count": 1, "agy_retry_count": 3, "anomaly_drop_count": 4, "suspected_timeout_count": 2,
				"longest_ai_duration_ms": 61000,
				"current_chains":         []map[string]any{{"group": "AI", "chain": []string{"G", "N"}}},
			})
		case "/api/config/runtime":
			_ = json.NewEncoder(w).Encode(map[string]any{"mode": "rule"})
		case "/api/kernel/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"state": "running", "mode": "managed", "connected": true, "mixed_port": 7897})
		case "/api/sysproxy":
			_ = json.NewEncoder(w).Encode(map[string]any{"enabled": true, "server": "127.0.0.1:7897", "dirty": false})
		}
	}))
	defer srv.Close()

	// Full (starline) mode does not query kernel/sysproxy.
	var fullOut bytes.Buffer
	fullEnv, _, _, _, _ := newTestEnv(srv.URL, false, &fullOut)
	cmd := NewStatusCmd(fullEnv)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("full status: %v", err)
	}
	if !strings.Contains(fullOut.String(), "cliff_drops=1 agy_retries=3 suspected_timeout=2") || !strings.Contains(fullOut.String(), "G › N") {
		t.Fatalf("unexpected full output: %s", fullOut.String())
	}
	for _, p := range paths {
		if p == "/api/kernel/status" || p == "/api/sysproxy" {
			t.Fatalf("full mode unexpectedly queried %s", p)
		}
	}

	// Compact (starlinectl) mode queries kernel/sysproxy and prints anomaly_drops.
	paths = nil
	var cmpOut bytes.Buffer
	cmpEnv, _, _, _, _ := newTestEnv(srv.URL, true, &cmpOut)
	cmd = NewStatusCmd(cmpEnv)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("compact status: %v", err)
	}
	if !strings.Contains(cmpOut.String(), "kernel:") || !strings.Contains(cmpOut.String(), "sysproxy:") || !strings.Contains(cmpOut.String(), "anomaly_drops=4") {
		t.Fatalf("unexpected compact output: %s", cmpOut.String())
	}
}

func TestRouteDropsAndProbeFollowFlag(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/rules/match":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"confidence": "high", "exact": true,
				"rule":                map[string]any{"index": 1, "type": "DOMAIN", "payload": "a.com", "proxy": "G"},
				"chain":               []string{"G", "N"},
				"prior_skipped_rules": []map[string]any{{"index": 0, "type": "IP-CIDR", "reason": "no_ip"}},
			})
		case "/api/sessions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"anomaly_drop_count": 2, "idle_recycle_count": 1, "suspected_timeout_count": 3,
				"sessions": []map[string]any{
					{"close_ts": "2026-01-01T00:00:00Z", "cliff_bucket": "59s", "close_reason": "reset", "duration_ms": 59000, "idle_before_close_ms": 58000, "host": "h.example", "chain": []string{"G", "N"}},
				},
			})
		case "/api/proxies/delay":
			_ = json.NewEncoder(w).Encode(map[string]any{"elapsed_ms": 42, "results": map[string]any{"N1": 120}})
		}
	}))
	defer srv.Close()

	var fullOut, cmpOut bytes.Buffer
	fullEnv, _, _, _, _ := newTestEnv(srv.URL, false, &fullOut)
	cmpEnv, _, _, _, _ := newTestEnv(srv.URL, true, &cmpOut)

	// route output formatting differs cleanly.
	rFull := NewRouteCmd(fullEnv)
	rFull.SetArgs([]string{"a.com"})
	if err := rFull.Execute(); err != nil {
		t.Fatalf("full route: %v", err)
	}
	if !strings.Contains(fullOut.String(), "G › N") || !strings.Contains(fullOut.String(), "prior_skipped_rules") {
		t.Fatalf("unexpected full route: %s", fullOut.String())
	}

	rCmp := NewRouteCmd(cmpEnv)
	rCmp.SetArgs([]string{"a.com"})
	if err := rCmp.Execute(); err != nil {
		t.Fatalf("compact route: %v", err)
	}
	if !strings.Contains(cmpOut.String(), "G > N") || strings.Contains(cmpOut.String(), "prior_skipped_rules") {
		t.Fatalf("unexpected compact route: %s", cmpOut.String())
	}

	// drops output formatting differs cleanly.
	fullOut.Reset()
	cmpOut.Reset()
	if err := NewDropsCmd(fullEnv).Execute(); err != nil {
		t.Fatalf("full drops: %v", err)
	}
	if !strings.Contains(fullOut.String(), "cliff_only=false") || !strings.Contains(fullOut.String(), "59s") {
		t.Fatalf("unexpected full drops: %s", fullOut.String())
	}
	if err := NewDropsCmd(cmpEnv).Execute(); err != nil {
		t.Fatalf("compact drops: %v", err)
	}
	if !strings.Contains(cmpOut.String(), "anomaly=2, idle_recycle=1, suspected_timeout=3") || !strings.Contains(cmpOut.String(), "reset") {
		t.Fatalf("unexpected compact drops: %s", cmpOut.String())
	}

	// delay handles map results in full mode.
	fullOut.Reset()
	dFull := NewDelayCmd(fullEnv)
	dFull.SetArgs([]string{"--node", "N1"})
	if err := dFull.Execute(); err != nil {
		t.Fatalf("full delay: %v", err)
	}
	if !strings.Contains(fullOut.String(), "delay test (gstatic_204, 42ms)") || !strings.Contains(fullOut.String(), "N1") {
		t.Fatalf("unexpected full delay: %s", fullOut.String())
	}

	// probe --follow is exposed in both full and compact modes.
	if f := NewProbeCmd(fullEnv).Flags().Lookup("follow"); f == nil {
		t.Fatal("expected --follow flag in full mode")
	}
	if f := NewProbeCmd(cmpEnv).Flags().Lookup("follow"); f == nil {
		t.Fatal("expected --follow flag in compact mode")
	}

	// Verify cobra root can register all 12 commands cleanly.
	root := &cobra.Command{Use: "test"}
	root.AddCommand(
		NewStatusCmd(fullEnv), NewRouteCmd(fullEnv), NewRoutingCmd(fullEnv),
		NewDropsCmd(fullEnv), NewTimelineCmd(fullEnv), NewActiveCmd(fullEnv),
		NewLogsCmd(fullEnv), NewSwitchCmd(fullEnv), NewUnpinCmd(fullEnv),
		NewDelayCmd(fullEnv), NewKillCmd(fullEnv), NewProbeCmd(fullEnv),
	)
	if len(root.Commands()) != 12 {
		t.Fatalf("registered %d commands, want 12", len(root.Commands()))
	}
}

func TestSwitchFailClosedAndCompactValidation(t *testing.T) {
	putCalled := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/api/proxies" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"proxies unavailable"}`))
			return
		}
		if r.Method == http.MethodPut {
			putCalled = true
			_, _ = w.Write([]byte(`{"group":"Auto","previous":"A","now":"B"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	var out bytes.Buffer
	cmpEnv, _, _, yes, _ := newTestEnv(srv.URL, true, &out)

	sw := NewSwitchCmd(cmpEnv)
	sw.SetArgs([]string{"Auto", "B"})
	if err := sw.Execute(); err == nil || putCalled {
		t.Fatalf("expected switch to fail closed on /api/proxies error (err=%v, putCalled=%v)", err, putCalled)
	}

	// With --yes, explicit operator override proceeds even if lookup failed.
	*yes = true
	sw2 := NewSwitchCmd(cmpEnv)
	sw2.SetArgs([]string{"Auto", "B"})
	if err := sw2.Execute(); err != nil || !putCalled {
		t.Fatalf("expected switch --yes to proceed (err=%v, putCalled=%v)", err, putCalled)
	}
	*yes = false

	// Compact mode enforces delay --timeout-ms, kill conn_id/scope, and probe --host validation.
	for _, tc := range []struct {
		name string
		cmd  func() *cobra.Command
		args []string
	}{
		{"delay timeout zero", func() *cobra.Command { return NewDelayCmd(cmpEnv) }, []string{"--node", "--timeout-ms", "0", "N1"}},
		{"kill blank id", func() *cobra.Command { return NewKillCmd(cmpEnv) }, []string{"   "}},
		{"kill invalid scope", func() *cobra.Command { return NewKillCmd(cmpEnv) }, []string{"--scope", "bogus"}},
		{"probe empty host", func() *cobra.Command { return NewProbeCmd(cmpEnv) }, []string{"--host", "   "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := tc.cmd()
			c.SetArgs(tc.args)
			err := c.Execute()
			ce, ok := err.(*apiclient.CLIError)
			if !ok || ce.Code != apiclient.ExitBadArgs {
				t.Fatalf("got err=%v, want ExitBadArgs", err)
			}
		})
	}
}

func TestLogsFollowSurfacesDroppedAndCompactsJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: dropped\ndata: {\"reason\":\"replay_gap\",\"since_id\":1,\"last_id\":10}\n\n"))
		_, _ = w.Write([]byte("id: 10\ndata: {\"id\":10,\ndata: \"level\":\"info\",\"message\":\"ok\"}\n\n"))
	}))
	defer srv.Close()

	var out, errBuf bytes.Buffer
	env, jsonOut, _, _, _ := newTestEnv(srv.URL, true, &out)
	env.Err = &errBuf
	*jsonOut = true

	cmd := NewLogsCmd(env)
	cmd.SetArgs([]string{"--follow"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("logs -f --json: %v", err)
	}
	if errBuf.Len() != 0 {
		t.Errorf("expected empty stderr in --json mode, got %q", errBuf.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d NDJSON lines, want 2: %q", len(lines), out.String())
	}
	if !strings.Contains(lines[0], `"type":"dropped"`) || !strings.Contains(lines[0], `"replay_gap"`) {
		t.Errorf("line 0 missing dropped payload: %q", lines[0])
	}
	if !strings.Contains(lines[1], `"message":"ok"`) || strings.Contains(lines[1], "\n") {
		t.Errorf("line 1 not compact JSON: %q", lines[1])
	}
}

func TestStatusPartialErrorsAndCompactJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/health":
			_, _ = w.Write([]byte(`{"ok":true,"version":"0.2.0","mihomo_connected":true,"sample_count":1,"uptime_s":5}`))
		case "/api/overview":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"overview db busy"}`))
		case "/api/config/runtime":
			_, _ = w.Write([]byte(`{"mode":"rule"}`))
		case "/api/kernel/status":
			_, _ = w.Write([]byte(`{"state":"running"}`))
		case "/api/sysproxy":
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"sysproxy down"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var out, errBuf bytes.Buffer
	env, jsonOut, _, _, _ := newTestEnv(srv.URL, true, &out)
	env.Err = &errBuf
	compact := true
	env.CompactJSON = &compact
	*jsonOut = true

	if err := NewStatusCmd(env).Execute(); err != nil {
		t.Fatalf("status --json --compact: %v", err)
	}
	trimmed := strings.TrimSpace(out.String())
	if strings.Contains(trimmed, "\n") {
		t.Fatalf("expected single-line compact JSON, got %q", trimmed)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		t.Fatalf("decode status JSON: %v", err)
	}
	errsMap := apiclient.AsMap(parsed, "errors")
	if errsMap == nil || !strings.Contains(apiclient.AsString(errsMap, "overview"), "overview db busy") || !strings.Contains(apiclient.AsString(errsMap, "sysproxy"), "sysproxy down") {
		t.Fatalf("expected errors map with overview & sysproxy, got %v", parsed)
	}

	out.Reset()
	errBuf.Reset()
	*jsonOut = false
	if err := NewStatusCmd(env).Execute(); err != nil {
		t.Fatalf("status human: %v", err)
	}
	if !strings.Contains(errBuf.String(), "warning: overview unavailable") || !strings.Contains(errBuf.String(), "warning: sysproxy unavailable") {
		t.Fatalf("expected warnings on stderr, got %q", errBuf.String())
	}
}

func TestKillGroupExactMatchHint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/connections/close":
			_, _ = w.Write([]byte(`{"matched_count":0,"closed_count":0,"dry_run":true}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/active":
			_, _ = w.Write([]byte(`{"connections":[{"id":"1","host":"a.com","chain":["AI-Nodes","US-1"]},{"id":"2","host":"b.com","chain":["Other","HK"]}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var out, errBuf bytes.Buffer
	env, _, dryRun, _, _ := newTestEnv(srv.URL, true, &out)
	env.Err = &errBuf
	*dryRun = true

	cmd := NewKillCmd(env)
	if usage := cmd.Flags().Lookup("value").Usage; !strings.Contains(usage, "exact") {
		t.Fatalf("expected --value usage to document exact group match, got %q", usage)
	}
	cmd.SetArgs([]string{"--scope", "group", "--value", "ai"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("kill dry-run: %v", err)
	}
	if !strings.Contains(out.String(), "matched_count=0") {
		t.Fatalf("unexpected stdout: %q", out.String())
	}
	if !strings.Contains(errBuf.String(), "exact case-sensitive") || !strings.Contains(errBuf.String(), "AI-Nodes") {
		t.Fatalf("expected exact-match group hint with AI-Nodes on stderr, got %q", errBuf.String())
	}
}

func TestLogsBeforeID(t *testing.T) {
	var lastBeforeID string
	var hasBeforeID bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/logs" {
			http.NotFound(w, r)
			return
		}
		hasBeforeID = r.URL.Query().Has("before_id")
		lastBeforeID = r.URL.Query().Get("before_id")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"logs":[{"id":4,"ts":"2026-12-26T00:00:00Z","source":"system","level":"info","message":"older"}],"dropped_count":0,"level":"info"}`))
	}))
	defer srv.Close()

	var out bytes.Buffer
	env, _, _, _, _ := newTestEnv(srv.URL, true, &out)

	// Unset omits before_id query param.
	cmd := NewLogsCmd(env)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("logs without --before-id: %v", err)
	}
	if hasBeforeID {
		t.Fatalf("expected before_id omitted when unset, got %q", lastBeforeID)
	}

	// Positive --before-id forwards query param.
	out.Reset()
	cmd = NewLogsCmd(env)
	cmd.SetArgs([]string{"--before-id", "42"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("logs --before-id 42: %v", err)
	}
	if !hasBeforeID || lastBeforeID != "42" || !strings.Contains(out.String(), "older") {
		t.Fatalf("unexpected result: has=%v val=%q out=%q", hasBeforeID, lastBeforeID, out.String())
	}

	// Zero, negative, and --follow combinations fail with ExitBadArgs.
	for _, args := range [][]string{{"--before-id", "0"}, {"--before-id", "-5"}, {"--before-id", "10", "--follow"}} {
		cmd = NewLogsCmd(env)
		cmd.SetArgs(args)
		err := cmd.Execute()
		ce, ok := err.(*apiclient.CLIError)
		if !ok || ce.Code != apiclient.ExitBadArgs {
			t.Fatalf("args %v: got err=%v, want ExitBadArgs", args, err)
		}
	}
}
