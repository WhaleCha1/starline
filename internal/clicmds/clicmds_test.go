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
				"cliff_drop_count": 1, "agy_retry_count": 3, "anomaly_drop_count": 4,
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
	if !strings.Contains(fullOut.String(), "cliff_drops=1 agy_retries=3") || !strings.Contains(fullOut.String(), "G › N") {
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
				"anomaly_drop_count": 2, "idle_recycle_count": 1,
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
	if !strings.Contains(cmpOut.String(), "anomaly=2, idle_recycle=1") || !strings.Contains(cmpOut.String(), "reset") {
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

	// probe --follow exists only in full mode.
	if f := NewProbeCmd(fullEnv).Flags().Lookup("follow"); f == nil {
		t.Fatal("expected --follow flag in full mode")
	}
	if f := NewProbeCmd(cmpEnv).Flags().Lookup("follow"); f != nil {
		t.Fatal("did not expect --follow flag in compact mode")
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
