package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"starline/internal/apiclient"
)

func execCtl(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var out, errBuf bytes.Buffer
	opts := &cliOptions{out: &out, err: &errBuf}
	root := newRootCmd(opts)
	root.SetArgs(args)
	err := root.Execute()
	if err == nil {
		return out.String(), errBuf.String(), apiclient.ExitOK
	}
	code := apiclient.ReportError(&errBuf, opts.jsonOut, err)
	return out.String(), errBuf.String(), code
}

func TestStarlinectlHelpListsCommands(t *testing.T) {
	out, _, code := execCtl(t, "--help")
	if code != apiclient.ExitOK {
		t.Fatalf("--help exited %d", code)
	}
	for _, sub := range []string{
		"status", "health", "route", "routing", "drops", "timeline",
		"active", "logs", "events", "switch", "unpin", "delay", "kill", "probe", "mode", "cache",
		"profile", "override", "kernel", "sysproxy", "rollback", "export-diag", "assets",
		"service", "tun",
	} {
		if !strings.Contains(out, sub) {
			t.Errorf("help missing subcommand %q", sub)
		}
	}
}

func TestStarlinectlProfilesOverridesKernelSysproxy(t *testing.T) {
	var lastMethod, lastPath, lastAuth, lastIfMatch string
	var lastBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastMethod = r.Method
		lastPath = r.URL.Path
		lastAuth = r.Header.Get("Authorization")
		lastIfMatch = r.Header.Get("If-Match")
		lastBody = nil
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&lastBody)
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/profiles":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"profiles": []map[string]any{
					{"id": "p1", "name": "Demo", "kind": "remote", "active": true, "has_url": true, "url_host": "sub.example.com"},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/profiles/import-clash":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"profile":                 map[string]any{"id": "p2", "name": "Imported"},
				"has_unsupported_scripts": true,
				"warnings":                []string{"JS script ignored"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/profiles/p1/overrides":
			w.Header().Set("ETag", `W/"abc123"`)
			_ = json.NewEncoder(w).Encode(map[string]any{"profile_id": "p1", "preset": "balanced", "updated_at": "2026-12-26T00:00:00Z", "etag": `W/"abc123"`})
		case r.Method == http.MethodPut && r.URL.Path == "/api/profiles/p1/overrides":
			w.Header().Set("ETag", `W/"def456"`)
			_ = json.NewEncoder(w).Encode(map[string]any{"applied": true})
		case r.Method == http.MethodPost && r.URL.Path == "/api/kernel/switch-port":
			_ = json.NewEncoder(w).Encode(map[string]any{"port": 7899, "mixed_proxy_url": "http://127.0.0.1:7899", "sysproxy_updated": true})
		case r.Method == http.MethodPost && r.URL.Path == "/api/sysproxy":
			_ = json.NewEncoder(w).Encode(map[string]any{"enabled": true, "dirty": true})
		case r.Method == http.MethodPost && r.URL.Path == "/api/rollback":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "active_config_path": "active.yaml"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/diag/export":
			var buf bytes.Buffer
			zw := zip.NewWriter(&buf)
			f, _ := zw.Create("manifest.json")
			_, _ = f.Write([]byte(`{"version":"0.2.0"}`))
			_ = zw.Close()
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(buf.Bytes())
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "state": "running"})
		}
	}))
	defer srv.Close()

	tokPath := filepath.Join(t.TempDir(), "control.token")
	if err := os.WriteFile(tokPath, []byte("test-tok-xyz\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STARLINE_AUTH_TOKEN", "")

	out, _, code := execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "profile", "list")
	if code != apiclient.ExitOK || !strings.Contains(out, "sub.example.com") || lastAuth != "Bearer test-tok-xyz" {
		t.Fatalf("profile list failed: code=%d auth=%q out=%q", code, lastAuth, out)
	}

	// Delete requires --yes.
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "profile", "delete", "p1"); code != apiclient.ExitConfirmRefused {
		t.Fatalf("profile delete without --yes = %d, want 4", code)
	}

	// Import clash explicit path.
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "profile", "import-clash", `C:\fake\clash.yaml`)
	if code != apiclient.ExitOK || !strings.Contains(out, "JS script ignored") || lastBody["path"] != `C:\fake\clash.yaml` {
		t.Fatalf("import-clash unexpected: code=%d body=%v out=%q", code, lastBody, out)
	}

	// Dry-run profile add must not leak URL.
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "--dry-run", "profile", "add", "--name", "X", "--kind", "remote", "--url", "https://secret.example.com/tok123")
	if code != apiclient.ExitOK || strings.Contains(out, "tok123") {
		t.Fatalf("profile add dry-run leaked secret URL: code=%d out=%q", code, out)
	}

	// Override get prints ETag.
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "override", "get", "p1")
	if code != apiclient.ExitOK || !strings.Contains(out, `etag=W/"abc123"`) {
		t.Fatalf("override get unexpected: code=%d out=%q", code, out)
	}

	// Override set dry-run includes has_patch/has_custom_yaml/if_match.
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "--dry-run", "--json", "override", "set", "p1", "--patch", `{"dns_mode":"fake-ip"}`, "--if-match", `W/"abc123"`)
	var dryPreview map[string]any
	if code != apiclient.ExitOK || json.Unmarshal([]byte(out), &dryPreview) != nil ||
		dryPreview["has_patch"] != true || dryPreview["has_custom_yaml"] != false || dryPreview["if_match"] != `W/"abc123"` {
		t.Fatalf("override set dry-run unexpected: code=%d out=%q", code, out)
	}

	// Override set forwards If-Match header and prints updated ETag.
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "override", "set", "p1", "--preset", "long_conn", "--if-match", `W/"abc123"`)
	if code != apiclient.ExitOK {
		t.Fatalf("override set exited %d", code)
	}
	if lastMethod != http.MethodPut || lastPath != "/api/profiles/p1/overrides" || lastBody["preset"] != "long_conn" || lastIfMatch != `W/"abc123"` || !strings.Contains(out, `etag=W/"def456"`) {
		t.Fatalf("override set request mismatch: %s %s if-match=%q body=%v out=%q", lastMethod, lastPath, lastIfMatch, lastBody, out)
	}

	// Switch-port requires --yes.
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "kernel", "switch-port", "--port", "7899"); code != apiclient.ExitConfirmRefused {
		t.Fatalf("switch-port without --yes = %d, want 4", code)
	}
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "kernel", "switch-port", "--port", "7899", "--yes")
	if code != apiclient.ExitOK || lastBody["confirm"] != true || !strings.Contains(out, "7899") {
		t.Fatalf("switch-port unexpected: code=%d body=%v out=%q", code, lastBody, out)
	}

	// Sysproxy enable & rollback.
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "sysproxy", "enable"); code != apiclient.ExitOK {
		t.Fatalf("sysproxy enable exited %d", code)
	}
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "rollback"); code != apiclient.ExitOK {
		t.Fatalf("rollback exited %d", code)
	}

	// export-diag writes valid zip atomically, refuses overwrite without --yes, and rejects symlinks.
	tmpDir := t.TempDir()
	zipPath := filepath.Join(tmpDir, "diag.zip")
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "export-diag", "-o", zipPath); code != apiclient.ExitOK {
		t.Fatalf("export-diag exited %d", code)
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("open exported zip: %v", err)
	}
	if len(zr.File) != 1 || zr.File[0].Name != "manifest.json" {
		t.Fatalf("unexpected zip entries: %v", zr.File)
	}
	_ = zr.Close()
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "export-diag", "-o", zipPath); code != apiclient.ExitConfirmRefused {
		t.Fatalf("overwrite without --yes = %d, want 4", code)
	}
	symPath := filepath.Join(tmpDir, "diag-link.zip")
	if err := os.Symlink(zipPath, symPath); err == nil {
		if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "export-diag", "-o", symPath, "--yes"); code != apiclient.ExitBadArgs {
			t.Fatalf("export-diag symlink = %d, want 2", code)
		}
	}
}

func TestStarlinectlExitCodes(t *testing.T) {
	status := http.StatusUnauthorized
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"error":"err"}`))
	}))
	defer srv.Close()

	tokPath := filepath.Join(t.TempDir(), "control.token")
	_ = os.WriteFile(tokPath, []byte("tok\n"), 0o600)
	t.Setenv("STARLINE_AUTH_TOKEN", "")

	if _, _, code := execCtl(t, "--addr", srv.URL, "--token-file", filepath.Join(t.TempDir(), "missing"), "health"); code != apiclient.ExitAuthFail {
		t.Fatalf("missing token = %d, want 7", code)
	}
	if _, _, code := execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "status"); code != apiclient.ExitAuthFail {
		t.Fatalf("401 = %d, want 7", code)
	}
	status = http.StatusConflict
	if _, _, code := execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "kernel", "start"); code != apiclient.ExitBusy {
		t.Fatalf("409 port conflict = %d, want 8", code)
	}
	status = http.StatusUnprocessableEntity
	if _, _, code := execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "profile", "activate", "p1"); code != apiclient.ExitValidationFail {
		t.Fatalf("422 = %d, want 5", code)
	}
	status = http.StatusGatewayTimeout
	if _, _, code := execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "kernel", "reload"); code != apiclient.ExitTimeout {
		t.Fatalf("504 = %d, want 6", code)
	}
	if _, _, code := execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "override", "set", "p1", "--preset", "invalid"); code != apiclient.ExitBadArgs {
		t.Fatalf("bad preset = %d, want 2", code)
	}
}

func TestStarlinectlP2BServiceTunAndUpgrade(t *testing.T) {
	var lastMethod, lastPath string
	var lastBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastMethod = r.Method
		lastPath = r.URL.Path
		lastBody = nil
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&lastBody)
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/service/status":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"available":      true,
				"connected":      true,
				"state":          "running",
				"tun_enabled":    false,
				"kernel_version": "v1.19.0",
				"mode":           "service",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/tun":
			enabled, _ := lastBody["enabled"].(bool)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":          true,
				"tun_enabled": enabled,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/kernel/upgrade":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":      true,
				"version": lastBody["version"],
			})
		default:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "not found"})
		}
	}))
	defer srv.Close()

	tokPath := filepath.Join(t.TempDir(), "control.token")
	if err := os.WriteFile(tokPath, []byte("p2b-tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STARLINE_AUTH_TOKEN", "")

	// service status --json
	out, _, code := execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "--json", "service", "status")
	if code != apiclient.ExitOK || !strings.Contains(out, `"available": true`) {
		t.Fatalf("service status failed: code=%d out=%q", code, out)
	}

	// tun status
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "tun", "status")
	if code != apiclient.ExitOK || !strings.Contains(out, "tun_enabled=false") {
		t.Fatalf("tun status failed: code=%d out=%q", code, out)
	}

	// tun enable requires --yes
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "tun", "enable"); code != apiclient.ExitConfirmRefused {
		t.Fatalf("tun enable without --yes = %d, want 4", code)
	}

	// tun enable --yes
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "tun", "enable", "--yes")
	if code != apiclient.ExitOK || lastMethod != http.MethodPost || lastPath != "/api/tun" || lastBody["enabled"] != true || !strings.Contains(out, "tun_enabled=true") {
		t.Fatalf("tun enable failed: code=%d method=%s path=%s body=%v out=%q", code, lastMethod, lastPath, lastBody, out)
	}

	// tun disable --yes
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "tun", "disable", "--yes")
	if code != apiclient.ExitOK || lastBody["enabled"] != false || !strings.Contains(out, "tun_enabled=false") {
		t.Fatalf("tun disable failed: code=%d body=%v out=%q", code, lastBody, out)
	}

	// kernel upgrade rejects URL/path before hitting server
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "kernel", "upgrade", "https://evil.example/m.exe", "--yes"); code != apiclient.ExitBadArgs {
		t.Fatalf("kernel upgrade URL = %d, want 2", code)
	}
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "kernel", "upgrade", "../v1.19.5", "--yes"); code != apiclient.ExitBadArgs {
		t.Fatalf("kernel upgrade traversal = %d, want 2", code)
	}

	// kernel upgrade requires --yes
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "kernel", "upgrade", "v1.19.5"); code != apiclient.ExitConfirmRefused {
		t.Fatalf("kernel upgrade without --yes = %d, want 4", code)
	}

	// kernel upgrade --yes --json
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "--json", "kernel", "upgrade", "v1.19.5", "--yes")
	if code != apiclient.ExitOK || lastMethod != http.MethodPost || lastPath != "/api/kernel/upgrade" || lastBody["version"] != "v1.19.5" || lastBody["confirm"] != true || !strings.Contains(out, `"version": "v1.19.5"`) {
		t.Fatalf("kernel upgrade failed: code=%d method=%s path=%s body=%v out=%q", code, lastMethod, lastPath, lastBody, out)
	}
}

func TestStarlinectlEventsAndCacheFlush(t *testing.T) {
	var lastMethod, lastPath, lastTypes, lastSinceID string
	var lastBody map[string]any
	flushCalls := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastMethod = r.Method
		lastPath = r.URL.Path
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/events":
			lastTypes = r.URL.Query().Get("types")
			lastSinceID = r.URL.Query().Get("since_id")
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(": keepalive\n\n"))
			_, _ = w.Write([]byte("id: 6\nevent: snapshot\ndata: {\"id\":6,\"type\":\"snapshot\",\"ts\":\"2026-12-25T10:00:00.000Z\",\"data\":{\"mode\":\"rule\"}}\n\n"))
			_, _ = w.Write([]byte("event: dropped\ndata: {\"reason\":\"replay_gap\",\"since_id\":5}\n\n"))
			_, _ = w.Write([]byte("id: 7\nevent: mode.changed\ndata: {\"id\":7,\"type\":\"mode.changed\",\"ts\":\"2026-12-25T10:00:01.000Z\",\"data\":{\"mode\":\"global\"}}\n\n"))
			_, _ = w.Write([]byte("id: 8\nevent: mode.changed\ndata: {\"id\":8,\"type\":\"mode.changed\",\"ts\":\"2026-12-25T10:00:02.000Z\",\"data\":{\"mode\":\"direct\"}}\n\n"))
		case r.Method == http.MethodPost && r.URL.Path == "/api/cache/flush":
			flushCalls++
			lastBody = nil
			_ = json.NewDecoder(r.Body).Decode(&lastBody)
			target, _ := lastBody["target"].(string)
			flushed := []string{"dns", "fakeip"}
			if target == "dns" || target == "fakeip" {
				flushed = []string{target}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":      true,
				"target":  target,
				"flushed": flushed,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "not found"})
		}
	}))
	defer srv.Close()

	tokPath := filepath.Join(t.TempDir(), "control.token")
	if err := os.WriteFile(tokPath, []byte("w3-tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STARLINE_AUTH_TOKEN", "")

	// events --help advertises canonical snake_case event types (not mode.changed,kernel.state).
	helpOut, _, code := execCtl(t, "events", "--help")
	if code != apiclient.ExitOK || !strings.Contains(helpOut, "routing_mode,kernel_state") || strings.Contains(helpOut, "mode.changed") {
		t.Fatalf("events --help unexpected: code=%d out=%q", code, helpOut)
	}

	// events text mode: dropped goes to stderr and does not count toward --limit 2.
	out, errOut, code := execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "events", "--types", "routing_mode,kernel_state", "--since-id", "5", "--limit", "2")
	if code != apiclient.ExitOK {
		t.Fatalf("events text failed: code=%d err=%q", code, errOut)
	}
	if lastTypes != "routing_mode,kernel_state" || lastSinceID != "5" {
		t.Errorf("events query = types:%q since_id:%q", lastTypes, lastSinceID)
	}
	if !strings.Contains(errOut, "warning: events dropped") || !strings.Contains(errOut, "replay_gap") {
		t.Errorf("expected dropped notice on stderr, got %q", errOut)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "#6") || !strings.Contains(lines[1], "#7") {
		t.Errorf("unexpected events text lines: %q", out)
	}

	// events --json NDJSON mode: dropped emitted as compact JSON line with type=dropped.
	out, errOut, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "--json", "events", "--limit", "2")
	if code != apiclient.ExitOK {
		t.Fatalf("events --json failed: code=%d err=%q", code, errOut)
	}
	if errOut != "" {
		t.Errorf("expected empty stderr in --json mode, got %q", errOut)
	}
	jsonLines := strings.Split(strings.TrimSpace(out), "\n")
	if len(jsonLines) != 3 {
		t.Fatalf("got %d NDJSON lines (want snapshot + dropped + event 7): %q", len(jsonLines), out)
	}
	if !strings.Contains(jsonLines[1], `"type":"dropped"`) || !strings.Contains(jsonLines[1], `"replay_gap"`) {
		t.Errorf("expected dropped NDJSON frame on line 1, got %q", jsonLines[1])
	}

	// events negative --limit exits 2.
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "events", "--limit", "-1"); code != apiclient.ExitBadArgs {
		t.Fatalf("events --limit -1 = %d, want %d", code, apiclient.ExitBadArgs)
	}

	// cache flush defaults to all.
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "cache", "flush")
	if code != apiclient.ExitOK || lastMethod != http.MethodPost || lastPath != "/api/cache/flush" || lastBody["target"] != "all" || !strings.Contains(out, "dns, fakeip") {
		t.Fatalf("cache flush default failed: code=%d method=%s path=%s body=%v out=%q", code, lastMethod, lastPath, lastBody, out)
	}

	// cache flush dns --json.
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "--json", "cache", "flush", "dns")
	if code != apiclient.ExitOK || lastBody["target"] != "dns" || !strings.Contains(out, `"target": "dns"`) {
		t.Fatalf("cache flush dns --json failed: code=%d body=%v out=%q", code, lastBody, out)
	}

	// cache flush invalid target exits 2 without HTTP call.
	prevCalls := flushCalls
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "cache", "flush", "invalid"); code != apiclient.ExitBadArgs || flushCalls != prevCalls {
		t.Fatalf("cache flush invalid = code:%d calls:%d (want 2, %d)", code, flushCalls, prevCalls)
	}

	// cache flush --dry-run does not hit server.
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "--dry-run", "cache", "flush", "fakeip")
	if code != apiclient.ExitOK || flushCalls != prevCalls || !strings.Contains(out, "[dry-run]") {
		t.Fatalf("cache flush --dry-run unexpected: code=%d calls=%d out=%q", code, flushCalls, out)
	}
}

func TestStarlinectlWave2CommandsAndReloadErrors(t *testing.T) {
	var lastMethod, lastPath string
	var lastBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastMethod = r.Method
		lastPath = r.URL.Path
		lastBody = nil
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&lastBody)
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/coexistence/status":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"default_port":             7897,
				"port_in_use":              true,
				"suggested_parallel_port":  7898,
				"external_sysproxy":        true,
				"external_auto_config_url": "http://127.0.0.1:9999/pac",
				"external_kernels":         []string{"clash-verge.exe"},
				"has_wintun_adapter":       true,
				"conflict_detected":        true,
				"recommended_mode":         "parallel",
				"summary":                  "conflict detected",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/profiles/p1/compile-preview":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"rule_count":        12,
				"proxy_group_count": 3,
				"filtered_count":    1,
				"dns_enabled":       true,
				"sniffer_enabled":   false,
				"warnings":          []string{"preview warn"},
				"rules_preview":     []string{"DOMAIN-SUFFIX,example.com,DIRECT"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/profiles/p1/refresh":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"not_modified": false,
				"reloaded":     false,
				"reload_error": "invalid yaml",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/profiles/import-clash":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"profile":      map[string]any{"id": "p2", "name": "Bad"},
				"activated":    false,
				"reload_error": "syntax failed",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	tokPath := filepath.Join(t.TempDir(), "control.token")
	_ = os.WriteFile(tokPath, []byte("w2-tok\n"), 0o600)
	t.Setenv("STARLINE_AUTH_TOKEN", "")

	// coexistence (human + compact json)
	out, _, code := execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "coexistence")
	if code != apiclient.ExitOK || !strings.Contains(out, "conflict=true") || !strings.Contains(out, "clash-verge.exe") || !strings.Contains(out, "external_auto_config_url:") {
		t.Fatalf("coexistence human failed: code=%d out=%q", code, out)
	}
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "--json", "--compact", "coexistence")
	if code != apiclient.ExitOK || strings.Contains(strings.TrimSpace(out), "\n") || !strings.Contains(out, `"conflict_detected":true`) {
		t.Fatalf("coexistence --json --compact failed: code=%d out=%q", code, out)
	}

	// profile compile-preview sends patch_json string and prints preview.
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "profile", "compile-preview", "p1", "--preset", "long_conn", "--patch", `{"dns_mode":"fake-ip"}`)
	if code != apiclient.ExitOK || lastMethod != http.MethodPost || lastPath != "/api/profiles/p1/compile-preview" {
		t.Fatalf("compile-preview failed: code=%d %s %s out=%q", code, lastMethod, lastPath, out)
	}
	if _, ok := lastBody["patch_json"].(string); !ok || !strings.Contains(out, "rules=12") || !strings.Contains(out, "DOMAIN-SUFFIX,example.com,DIRECT") {
		t.Fatalf("compile-preview mismatch: body=%v out=%q", lastBody, out)
	}

	// profile refresh with reload_error prints output AND exits ExitValidationFail (5).
	out, errOut, code := execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "profile", "refresh", "p1")
	if code != apiclient.ExitValidationFail || !strings.Contains(out, "reload_error: invalid yaml") || !strings.Contains(errOut, "invalid yaml") {
		t.Fatalf("refresh reload_error = code:%d out:%q err:%q", code, out, errOut)
	}

	// profile import-clash --activate with reload_error prints output AND exits ExitValidationFail (5).
	out, errOut, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "profile", "import-clash", `C:\fake\bad.yaml`, "--activate")
	if code != apiclient.ExitValidationFail || !strings.Contains(out, "activated=false") || !strings.Contains(out, "reload_error: syntax failed") || !strings.Contains(errOut, "syntax failed") {
		t.Fatalf("import-clash reload_error = code:%d out:%q err:%q", code, out, errOut)
	}

	// kill --help clarifies exact group match vs substring host/process match.
	killHelp, _, code := execCtl(t, "kill", "--help")
	if code != apiclient.ExitOK || !strings.Contains(killHelp, "exact case-sensitive") {
		t.Fatalf("kill --help missing exact match note: code=%d out=%q", code, killHelp)
	}
}
