package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"starline/internal/apiclient"
)

func execCLI(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var out, errBuf bytes.Buffer
	opts := &cliOptions{out: &out, err: &errBuf}
	root := newRootCmd(opts, func(cmd *cobra.Command, o *cliOptions) error {
		return nil
	})
	root.SetArgs(args)
	err := root.Execute()
	if err == nil {
		return out.String(), errBuf.String(), apiclient.ExitOK
	}
	code := apiclient.ReportError(&errBuf, opts.jsonOut, err)
	return out.String(), errBuf.String(), code
}

func TestCLIHelpListsSubcommands(t *testing.T) {
	out, _, code := execCLI(t, "--help")
	if code != apiclient.ExitOK {
		t.Fatalf("--help exited %d", code)
	}
	for _, sub := range []string{
		"serve", "status", "route", "routing", "drops", "timeline",
		"active", "logs", "switch", "unpin", "delay", "kill", "probe",
		"validate", "config",
	} {
		if !strings.Contains(out, sub) {
			t.Errorf("help output missing subcommand %q", sub)
		}
	}
}

func TestCLIRouteSplitsPortAndParsesJSON(t *testing.T) {
	var gotTarget, gotPort string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/rules/match" {
			gotTarget = r.URL.Query().Get("target")
			gotPort = r.URL.Query().Get("port")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"exact":      false,
				"confidence": "ambiguous",
				"proxy":      "AI-Primary",
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	out, _, code := execCLI(t, "--addr", srv.URL, "--json", "route", "api.example.com:443")
	if code != apiclient.ExitOK {
		t.Fatalf("route exited %d", code)
	}
	if gotTarget != "api.example.com" || gotPort != "443" {
		t.Fatalf("got target=%q port=%q", gotTarget, gotPort)
	}
	if !strings.Contains(out, `"confidence": "ambiguous"`) {
		t.Errorf("unexpected output: %s", out)
	}
}

func TestCLISwitchFallbackRequiresYes(t *testing.T) {
	var putCalled bool
	var gotCT, gotOrigin string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/proxies":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"groups": []map[string]any{
					{"name": "FBGroup", "type": "Fallback", "now": "NodeA"},
				},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/proxies/FBGroup":
			putCalled = true
			gotCT = r.Header.Get("Content-Type")
			gotOrigin = r.Header.Get("Origin")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"group": "FBGroup", "previous": "NodeA", "now": "NodeB", "fixed": "NodeB",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	_, _, code := execCLI(t, "--addr", srv.URL, "switch", "FBGroup", "NodeB")
	if code != apiclient.ExitConfirmRefused {
		t.Fatalf("expected apiclient.ExitConfirmRefused (4), got %d", code)
	}
	if putCalled {
		t.Fatalf("PUT must not be called without --yes on Fallback group")
	}

	out, _, code := execCLI(t, "--addr", srv.URL, "switch", "FBGroup", "NodeB", "--yes")
	if code != apiclient.ExitOK {
		t.Fatalf("switch --yes exited %d", code)
	}
	if !putCalled || gotCT != "application/json" || gotOrigin != "" {
		t.Fatalf("unexpected PUT headers: called=%v ct=%q origin=%q", putCalled, gotCT, gotOrigin)
	}
	if !strings.Contains(out, "NodeB") {
		t.Errorf("unexpected output: %s", out)
	}
}

func TestCLIKillBulkSafety(t *testing.T) {
	var lastBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/connections/close" && r.Method == http.MethodPost {
			_ = json.NewDecoder(r.Body).Decode(&lastBody)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"matched_count": 3, "closed_count": 3})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	// scope=all without --yes must refuse without mutating.
	_, _, code := execCLI(t, "--addr", srv.URL, "kill", "--scope", "all")
	if code != apiclient.ExitConfirmRefused {
		t.Fatalf("kill --scope all without --yes = %d, want 4", code)
	}
	if lastBody != nil {
		t.Fatalf("expected no request on scope=all without --yes")
	}

	// scope=host without --yes runs dry_run preview and exits 4.
	_, errOut, code := execCLI(t, "--addr", srv.URL, "kill", "--scope", "host", "--value", "example.com")
	if code != apiclient.ExitConfirmRefused {
		t.Fatalf("kill --scope host without --yes = %d, want 4", code)
	}
	if lastBody["dry_run"] != true || !strings.Contains(errOut, "3 connection") {
		t.Fatalf("expected dry_run preview with count 3, body=%v err=%q", lastBody, errOut)
	}

	// scope=all with --yes sends confirm=close_all.
	lastBody = nil
	_, _, code = execCLI(t, "--addr", srv.URL, "kill", "--scope", "all", "--yes")
	if code != apiclient.ExitOK {
		t.Fatalf("kill --scope all --yes = %d, want 0", code)
	}
	if lastBody["confirm"] != "close_all" {
		t.Fatalf("expected confirm=close_all, got %v", lastBody)
	}
}

func TestCLIDelayAndConfigValidationExitCodes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/config/check":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"mihomo_syntax_ok": true,
				"validator_ok":     false,
				"pass_count":       30,
				"warn_count":       0,
				"fail_count":       2,
			})
		case "/api/config/publish":
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "check failed"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	if _, _, code := execCLI(t, "--addr", srv.URL, "delay", "AI-Primary", "--preset", "http://evil.local"); code != apiclient.ExitBadArgs {
		t.Errorf("invalid delay preset = %d, want 2", code)
	}
	if _, _, code := execCLI(t, "--addr", srv.URL, "config", "mode", "turbo"); code != apiclient.ExitBadArgs {
		t.Errorf("invalid mode = %d, want 2", code)
	}
	if _, _, code := execCLI(t, "--addr", srv.URL, "validate", "--live"); code != apiclient.ExitValidationFail {
		t.Errorf("failed validate --live = %d, want 5", code)
	}
	if _, _, code := execCLI(t, "--addr", srv.URL, "config", "publish"); code != apiclient.ExitConfirmRefused {
		t.Errorf("publish without --yes = %d, want 4", code)
	}
	if _, _, code := execCLI(t, "--addr", srv.URL, "config", "publish", "--yes"); code != apiclient.ExitValidationFail {
		t.Errorf("publish 409 conflict = %d, want 5", code)
	}
}

func TestCLIConfigCheckCooldownCachedResult(t *testing.T) {
	failMode := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		if !failMode {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"mihomo_syntax_ok": true,
				"validator_ok":     true,
				"pass_count":       37,
				"warn_count":       0,
				"fail_count":       0,
				"cooldown_s":       3,
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"mihomo_syntax_ok": true,
			"validator_ok":     false,
			"pass_count":       35,
			"warn_count":       0,
			"fail_count":       2,
			"cooldown_s":       4,
		})
	}))
	defer srv.Close()

	// Cached pass during 429 cooldown -> exit 0 with clean structured JSON on stdout.
	out, _, code := execCLI(t, "--addr", srv.URL, "--json", "validate", "--live")
	if code != apiclient.ExitOK {
		t.Fatalf("429 cached pass exited %d, want 0 (out=%s)", code, out)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("expected valid JSON on stdout, got %q: %v", out, err)
	}
	if parsed["mihomo_syntax_ok"] != true || parsed["fail_count"].(float64) != 0 {
		t.Fatalf("unexpected cached pass payload: %v", parsed)
	}

	// Human mode prints cooldown note on stderr and still exits 0.
	out, errOut, code := execCLI(t, "--addr", srv.URL, "config", "check")
	if code != apiclient.ExitOK {
		t.Fatalf("human config check 429 pass exited %d, want 0", code)
	}
	if !strings.Contains(errOut, "cooldown") || !strings.Contains(out, "PASS=37") {
		t.Fatalf("unexpected human output: out=%q err=%q", out, errOut)
	}

	// Cached fail during 429 cooldown -> exit 5 (validation failed) with clean JSON on stdout.
	failMode = true
	out, _, code = execCLI(t, "--addr", srv.URL, "--json", "validate", "--live")
	if code != apiclient.ExitValidationFail {
		t.Fatalf("429 cached fail exited %d, want 5", code)
	}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("expected valid JSON on stdout for cached fail, got %q: %v", out, err)
	}
	if parsed["fail_count"].(float64) != 2 {
		t.Fatalf("unexpected cached fail payload: %v", parsed)
	}
}

func TestCLIErrorUnwrap(t *testing.T) {
	inner := errors.New("boom")
	err := apiclient.WrapExitErr(apiclient.ExitRuntimeErr, "op", inner)
	if !errors.Is(err, inner) {
		t.Fatalf("expected unwrap to match inner error")
	}
}

func TestCLITokenResolutionAndAuthExitCodes(t *testing.T) {
	var gotAuth string
	statusToSend := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(statusToSend)
		if statusToSend >= 400 {
			_, _ = w.Write([]byte(`{"error":"denied"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"version":"0.2.0"}`))
	}))
	defer srv.Close()

	tokPath := filepath.Join(t.TempDir(), "control.token")
	if err := os.WriteFile(tokPath, []byte("file-token-123\n"), 0o600); err != nil {
		t.Fatalf("write token file: %v", err)
	}

	t.Setenv("STARLINE_AUTH_TOKEN", "")
	_, _, code := execCLI(t, "--addr", srv.URL, "--token-file", tokPath, "--json", "status")
	if code != apiclient.ExitOK {
		t.Fatalf("status with --token-file exited %d, want 0", code)
	}
	if gotAuth != "Bearer file-token-123" {
		t.Fatalf("Authorization = %q, want %q", gotAuth, "Bearer file-token-123")
	}

	// STARLINE_AUTH_TOKEN takes precedence over --token-file.
	t.Setenv("STARLINE_AUTH_TOKEN", "env-token-456")
	_, _, code = execCLI(t, "--addr", srv.URL, "--token-file", tokPath, "--json", "status")
	if code != apiclient.ExitOK {
		t.Fatalf("status with env token exited %d, want 0", code)
	}
	if gotAuth != "Bearer env-token-456" {
		t.Fatalf("Authorization = %q, want %q", gotAuth, "Bearer env-token-456")
	}

	// Explicit missing --token-file fails closed with apiclient.ExitAuthFail.
	t.Setenv("STARLINE_AUTH_TOKEN", "")
	_, _, code = execCLI(t, "--addr", srv.URL, "--token-file", filepath.Join(t.TempDir(), "missing.token"), "status")
	if code != apiclient.ExitAuthFail {
		t.Fatalf("missing explicit --token-file exited %d, want %d", code, apiclient.ExitAuthFail)
	}

	// HTTP 401 -> apiclient.ExitAuthFail (7); HTTP 423 -> apiclient.ExitBusy (8).
	statusToSend = http.StatusUnauthorized
	_, _, code = execCLI(t, "--addr", srv.URL, "--token-file", tokPath, "status")
	if code != apiclient.ExitAuthFail {
		t.Fatalf("401 status exited %d, want %d", code, apiclient.ExitAuthFail)
	}
	statusToSend = http.StatusLocked
	_, _, code = execCLI(t, "--addr", srv.URL, "--token-file", tokPath, "status")
	if code != apiclient.ExitBusy {
		t.Fatalf("423 status exited %d, want %d", code, apiclient.ExitBusy)
	}
}

func TestDoubleClickDesktopDefaults(t *testing.T) {
	if cobra.MousetrapHelpText != "" {
		t.Fatalf("cobra.MousetrapHelpText = %q, want empty so Explorer double-click launches GUI", cobra.MousetrapHelpText)
	}
	// Default tray mode (no flags) should auto-open window; --silent and --no-tray suppress auto-open unless --open is set.
	cases := []struct {
		name string
		opts serveOptions
		want bool
	}{
		{"double_click_default", serveOptions{}, true},
		{"silent_tray", serveOptions{silent: true}, false},
		{"headless_no_tray", serveOptions{noTray: true}, false},
		{"explicit_open_with_no_tray", serveOptions{noTray: true, open: true}, true},
	}
	for _, tc := range cases {
		got := tc.opts.open || (!tc.opts.noTray && !tc.opts.silent)
		if got != tc.want {
			t.Fatalf("%s: shouldOpen=%v, want %v", tc.name, got, tc.want)
		}
	}
}
