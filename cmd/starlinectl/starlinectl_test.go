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
		"active", "logs", "switch", "unpin", "delay", "kill", "probe", "mode",
		"profile", "override", "kernel", "sysproxy", "rollback", "export-diag", "assets",
		"service", "tun",
	} {
		if !strings.Contains(out, sub) {
			t.Errorf("help missing subcommand %q", sub)
		}
	}
}

func TestStarlinectlProfilesOverridesKernelSysproxy(t *testing.T) {
	var lastMethod, lastPath, lastAuth string
	var lastBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastMethod = r.Method
		lastPath = r.URL.Path
		lastAuth = r.Header.Get("Authorization")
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
		case r.Method == http.MethodPut && r.URL.Path == "/api/profiles/p1/overrides":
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

	// Override set.
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "override", "set", "p1", "--preset", "long_conn"); code != apiclient.ExitOK {
		t.Fatalf("override set exited %d", code)
	}
	if lastMethod != http.MethodPut || lastPath != "/api/profiles/p1/overrides" || lastBody["preset"] != "long_conn" {
		t.Fatalf("override set request mismatch: %s %s %v", lastMethod, lastPath, lastBody)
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

	// export-diag writes valid zip atomically and refuses overwrite without --yes.
	zipPath := filepath.Join(t.TempDir(), "diag.zip")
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
