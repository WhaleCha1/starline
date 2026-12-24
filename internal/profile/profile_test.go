package profile

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"starline/internal/netguard"
)

func TestParseUserinfo(t *testing.T) {
	ui := ParseUserinfo("upload=1024; download=2048; total=1048576; expire=1735689600")
	if ui.UploadBytes != 1024 || ui.DownloadBytes != 2048 || ui.TotalBytes != 1048576 {
		t.Fatalf("unexpected bytes: %+v", ui)
	}
	wantExp := time.Unix(1735689600, 0).UTC()
	if !ui.ExpireAt.Equal(wantExp) {
		t.Fatalf("got expire %v, want %v", ui.ExpireAt, wantExp)
	}

	// Malformed or negative values ignored gracefully.
	ui2 := ParseUserinfo("upload=-5; download=abc; total=999; foo=bar")
	if ui2.UploadBytes != 0 || ui2.DownloadBytes != 0 || ui2.TotalBytes != 999 || !ui2.ExpireAt.IsZero() {
		t.Fatalf("unexpected lenient parse: %+v", ui2)
	}

	if empty := ParseUserinfo("   "); empty.TotalBytes != 0 || !empty.ExpireAt.IsZero() {
		t.Fatalf("expected zero Userinfo for blank header, got %+v", empty)
	}
}

func TestFetcherETagLimitAndRedactedErrors(t *testing.T) {
	var sawETag string
	var sawUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawETag = r.Header.Get("If-None-Match")
		sawUA = r.Header.Get("User-Agent")
		switch r.URL.Path {
		case "/ok":
			if sawETag == `"v1"` {
				w.Header().Set("ETag", `"v1"`)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"v1"`)
			w.Header().Set("Subscription-Userinfo", "upload=10; download=20; total=100; expire=1800000000")
			w.Header().Set("Content-Type", "text/yaml")
			_, _ = w.Write([]byte("mixed-port: 7890\n"))
		case "/big":
			_, _ = w.Write([]byte(strings.Repeat("x", 2048)))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	f := NewFetcher(netguard.Options{
		AllowLoopbackForTest: true,
		Timeout:              5 * time.Second,
	}, 1024)

	ctx := context.Background()
	res, err := f.Fetch(ctx, srv.URL+"/ok?token=topsecret999", "", "custom-agent/2.0")
	if err != nil {
		t.Fatalf("Fetch ok: %v", err)
	}
	if sawUA != "custom-agent/2.0" {
		t.Fatalf("got UA=%q, want custom-agent/2.0", sawUA)
	}
	if res.NotModified || res.ETag != `"v1"` || res.Userinfo.TotalBytes != 100 || string(res.Body) != "mixed-port: 7890\n" {
		t.Fatalf("unexpected fetch result: %+v", res)
	}

	res304, err := f.Fetch(ctx, srv.URL+"/ok?token=topsecret999", `"v1"`, "")
	if err != nil {
		t.Fatalf("Fetch 304: %v", err)
	}
	if !res304.NotModified || res304.StatusCode != http.StatusNotModified || res304.ETag != `"v1"` {
		t.Fatalf("unexpected 304 result: %+v", res304)
	}
	if !strings.Contains(sawUA, "clash.meta") {
		t.Fatalf("expected default clash-compatible UA, got %q", sawUA)
	}

	// Body limit exceeded.
	if _, err := f.Fetch(ctx, srv.URL+"/big?token=topsecret999", "", ""); err == nil {
		t.Fatal("expected body limit error")
	} else if strings.Contains(err.Error(), "topsecret999") {
		t.Fatalf("error leaked secret token: %v", err)
	}

	// HTTP 500 redacts URL token.
	if _, err := f.Fetch(ctx, srv.URL+"/err?token=topsecret999", "", ""); err == nil {
		t.Fatal("expected HTTP 500 error")
	} else if strings.Contains(err.Error(), "topsecret999") {
		t.Fatalf("HTTP error leaked secret token: %v", err)
	}
}

func TestFetcherBlocksSSRFRedirect(t *testing.T) {
	// Default Fetcher (AllowLoopbackForTest=false) must block loopback URLs and redirects.
	f := NewFetcher(netguard.Options{Timeout: 3 * time.Second}, 1024)
	_, err := f.Fetch(context.Background(), "http://127.0.0.1:1/sub-abcdefgh1234.yaml?token=leakme", "", "")
	if err == nil {
		t.Fatal("expected SSRF block for loopback IP")
	}
	if strings.Contains(err.Error(), "leakme") || strings.Contains(err.Error(), "abcdefgh1234") {
		t.Fatalf("SSRF error leaked sensitive URL components: %v", err)
	}
	if _, err := f.Fetch(context.Background(), "file:///etc/passwd", "", ""); err == nil {
		t.Fatal("expected scheme block for file://")
	}
}

func TestImportClashDirDetectsScriptsWithoutExecuting(t *testing.T) {
	dir := t.TempDir()
	profilesDir := filepath.Join(dir, "profiles")
	if err := os.MkdirAll(profilesDir, 0o755); err != nil {
		t.Fatal(err)
	}

	indexYAML := `items:
  - name: "Main Config"
    file: "main.yaml"
    type: "remote"
  - name: "Legacy Hook"
    file: "hook.js"
    type: "script"
`
	if err := os.WriteFile(filepath.Join(dir, "profiles.yaml"), []byte(indexYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	mainYAML := `mixed-port: 7890
proxies: []
proxy-groups: []
rules:
  - MATCH,DIRECT
`
	if err := os.WriteFile(filepath.Join(profilesDir, "main.yaml"), []byte(mainYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	withScriptYAML := `mixed-port: 7890
Script:
  code: "function main(config) { return config; }"
proxies: []
`
	if err := os.WriteFile(filepath.Join(profilesDir, "legacy.yaml"), []byte(withScriptYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profilesDir, "hook.js"), []byte("throw new Error('must not execute');"), 0o600); err != nil {
		t.Fatal(err)
	}

	bundle, err := ImportClashDir(dir)
	if err != nil {
		t.Fatalf("ImportClashDir: %v", err)
	}
	if !bundle.HasUnsupportedScripts {
		t.Fatal("expected HasUnsupportedScripts=true")
	}
	if len(bundle.Profiles) != 2 {
		t.Fatalf("expected 2 imported YAML profiles, got %d (%+v)", len(bundle.Profiles), bundle.Profiles)
	}
	foundMain := false
	foundLegacyScriptWarn := false
	for _, p := range bundle.Profiles {
		if p.Name == "Main Config" && p.SourceFile == "profiles/main.yaml" {
			foundMain = true
		}
		if p.SourceFile == "profiles/legacy.yaml" && p.HasScripts {
			foundLegacyScriptWarn = true
		}
	}
	if !foundMain || !foundLegacyScriptWarn {
		t.Fatalf("unexpected imported profiles: %+v", bundle.Profiles)
	}
	if len(bundle.ScriptFiles) == 0 || len(bundle.Warnings) == 0 {
		t.Fatalf("expected ScriptFiles and Warnings populated: %+v", bundle)
	}

	// Single JS file path reports warning without executing.
	jsBundle, err := ImportClashDir(filepath.Join(profilesDir, "hook.js"))
	if err != nil {
		t.Fatalf("ImportClashDir single js: %v", err)
	}
	if !jsBundle.HasUnsupportedScripts || len(jsBundle.ScriptFiles) != 1 || len(jsBundle.Warnings) == 0 {
		t.Fatalf("unexpected single js bundle: %+v", jsBundle)
	}

	// Single YAML file path.
	yamlBundle, err := ImportClashDir(filepath.Join(profilesDir, "main.yaml"))
	if err != nil {
		t.Fatalf("ImportClashDir single yaml: %v", err)
	}
	if yamlBundle.HasUnsupportedScripts || len(yamlBundle.Profiles) != 1 {
		t.Fatalf("unexpected single yaml bundle: %+v", yamlBundle)
	}
}
