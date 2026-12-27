package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"starline/internal/apiclient"
)

func TestProfileMigration(t *testing.T) {
	t.Setenv("STARLINE_AUTH_TOKEN", "fake")
	path := filepath.Join(t.TempDir(), "my config.yaml")
	key := strings.Repeat("a", 64)
	stale := strings.Repeat("b", 64)
	var reads, writes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fake" || r.URL.RawQuery != "" {
			t.Error("unexpected auth or query")
		}
		if r.Method == "GET" && r.URL.Path == "/api/profiles/migration/sources" {
			_, _ = fmt.Fprint(w, `{"candidates":[{"label":"Demo","path":"example","has_profiles_yaml":true}],"extra":"private-value"}`)
			return
		}
		var req struct {
			Path, Selection string
			Activate        bool
		}
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Path != path {
			t.Errorf("unexpected migration request %s %s", r.Method, r.URL)
			return
		}
		switch r.URL.Path {
		case "/api/profiles/migration/preview":
			reads.Add(1)
			if req.Selection != "" || req.Activate {
				t.Error("preview received write parameters")
			}
			_, _ = fmt.Fprintf(w, `{"profiles":[{"name":"Demo","current":true,"selection":%q,"has_scripts":true,"yaml":"private-value"}],"has_unsupported_scripts":true}`, key)
		case "/api/profiles/migration/import":
			writes.Add(1)
			if req.Selection == stale {
				http.Error(w, "private-value", http.StatusConflict)
				return
			}
			if req.Selection != key {
				t.Error("wrong selection")
			}
			if req.Activate {
				_, _ = fmt.Fprint(w, `{"profile":{"id":"saved"},"reload_error":"private-value"}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"profile":{"id":"saved","name":"private-value"},"warnings":["private-value"],"has_unsupported_scripts":true}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	run := func(want int, args ...string) string {
		t.Helper()
		base := []string{"--addr", srv.URL, "--json", "--compact", "profile", "migration"}
		out, stderr, code := execCtl(t, append(base, args...)...)
		if code != want || strings.Contains(out+stderr, "private-value") ||
			(out != "" && (!json.Valid([]byte(out)) || strings.Contains(strings.TrimSpace(out), "\n"))) ||
			(code != 0 && !json.Valid([]byte(stderr))) {
			t.Fatalf("exit=%d stdout=%s stderr=%s", code, out, stderr)
		}
		return out
	}
	if !strings.Contains(run(0, "sources"), "Demo") || !strings.Contains(run(0, "preview", path), key) {
		t.Fatal("missing discovery or selection")
	}
	run(apiclient.ExitBadArgs, "preview", "https://example.com/private-value")
	run(apiclient.ExitBadArgs, "import", path, "--yes")
	run(apiclient.ExitBadArgs, "import", path, "--selection", "private-value", "--yes")
	run(apiclient.ExitConfirmRefused, "import", path, "--selection", key)
	run(apiclient.ExitValidationFail, "import", path, "--selection", stale, "--dry-run")
	if out := run(0, "import", path, "--selection", key, "--activate", "--dry-run", "--yes"); !strings.Contains(out, `"dry_run":true`) || !strings.Contains(out, `"activate":true`) {
		t.Fatal(out)
	}
	if reads.Load() != 3 || writes.Load() != 0 {
		t.Fatal("unexpected dry-run or refused write")
	}
	run(apiclient.ExitValidationFail, "import", path, "--selection", stale, "--yes")
	if out := run(0, "import", path, "--selection", key, "--yes"); !strings.Contains(out, `"id":"saved"`) || !strings.Contains(out, `"has_unsupported_scripts":true`) {
		t.Fatal(out)
	}
	if out := run(apiclient.ExitValidationFail, "import", path, "--selection", key, "--activate", "--yes"); !strings.Contains(out, `"activation_failed":true`) || !strings.Contains(out, `"id":"saved"`) {
		t.Fatal(out)
	}
	if writes.Load() != 3 {
		t.Fatal("unexpected mutation count")
	}
}
