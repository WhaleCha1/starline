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
)

func execCtl(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var out, errBuf bytes.Buffer
	opts := &cliOptions{out: &out, err: &errBuf}
	root := newRootCmd(opts)
	root.SetArgs(args)
	err := root.Execute()
	if err == nil {
		return out.String(), errBuf.String(), ExitOK
	}
	code := reportCLIError(&errBuf, opts.jsonOut, err)
	return out.String(), errBuf.String(), code
}

func TestStarlinectlHelpListsCommands(t *testing.T) {
	out, _, code := execCtl(t, "--help")
	if code != ExitOK {
		t.Fatalf("--help exited %d", code)
	}
	for _, sub := range []string{
		"status", "health", "route", "routing", "drops", "timeline",
		"active", "logs", "switch", "unpin", "delay", "kill", "probe", "mode",
		"profile", "override", "kernel", "sysproxy", "rollback", "export-diag", "assets",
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
	if code != ExitOK || !strings.Contains(out, "sub.example.com") || lastAuth != "Bearer test-tok-xyz" {
		t.Fatalf("profile list failed: code=%d auth=%q out=%q", code, lastAuth, out)
	}

	// Delete requires --yes.
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "profile", "delete", "p1"); code != ExitConfirmRefused {
		t.Fatalf("profile delete without --yes = %d, want 4", code)
	}

	// Import clash explicit path.
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "profile", "import-clash", `C:\fake\clash.yaml`)
	if code != ExitOK || !strings.Contains(out, "JS script ignored") || lastBody["path"] != `C:\fake\clash.yaml` {
		t.Fatalf("import-clash unexpected: code=%d body=%v out=%q", code, lastBody, out)
	}

	// Dry-run profile add must not leak URL.
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "--dry-run", "profile", "add", "--name", "X", "--kind", "remote", "--url", "https://secret.example.com/tok123")
	if code != ExitOK || strings.Contains(out, "tok123") {
		t.Fatalf("profile add dry-run leaked secret URL: code=%d out=%q", code, out)
	}

	// Override set.
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "override", "set", "p1", "--preset", "long_conn"); code != ExitOK {
		t.Fatalf("override set exited %d", code)
	}
	if lastMethod != http.MethodPut || lastPath != "/api/profiles/p1/overrides" || lastBody["preset"] != "long_conn" {
		t.Fatalf("override set request mismatch: %s %s %v", lastMethod, lastPath, lastBody)
	}

	// Switch-port requires --yes.
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "kernel", "switch-port", "--port", "7899"); code != ExitConfirmRefused {
		t.Fatalf("switch-port without --yes = %d, want 4", code)
	}
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "kernel", "switch-port", "--port", "7899", "--yes")
	if code != ExitOK || lastBody["confirm"] != true || !strings.Contains(out, "7899") {
		t.Fatalf("switch-port unexpected: code=%d body=%v out=%q", code, lastBody, out)
	}

	// Sysproxy enable & rollback.
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "sysproxy", "enable"); code != ExitOK {
		t.Fatalf("sysproxy enable exited %d", code)
	}
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "rollback"); code != ExitOK {
		t.Fatalf("rollback exited %d", code)
	}

	// export-diag writes valid zip atomically and refuses overwrite without --yes.
	zipPath := filepath.Join(t.TempDir(), "diag.zip")
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "export-diag", "-o", zipPath); code != ExitOK {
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
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "export-diag", "-o", zipPath); code != ExitConfirmRefused {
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

	if _, _, code := execCtl(t, "--addr", srv.URL, "--token-file", filepath.Join(t.TempDir(), "missing"), "health"); code != ExitAuthFail {
		t.Fatalf("missing token = %d, want 7", code)
	}
	if _, _, code := execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "status"); code != ExitAuthFail {
		t.Fatalf("401 = %d, want 7", code)
	}
	status = http.StatusConflict
	if _, _, code := execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "kernel", "start"); code != ExitBusy {
		t.Fatalf("409 port conflict = %d, want 8", code)
	}
	status = http.StatusUnprocessableEntity
	if _, _, code := execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "profile", "activate", "p1"); code != ExitValidationFail {
		t.Fatalf("422 = %d, want 5", code)
	}
	status = http.StatusGatewayTimeout
	if _, _, code := execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "kernel", "reload"); code != ExitTimeout {
		t.Fatalf("504 = %d, want 6", code)
	}
	if _, _, code := execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "override", "set", "p1", "--preset", "invalid"); code != ExitBadArgs {
		t.Fatalf("bad preset = %d, want 2", code)
	}
}
