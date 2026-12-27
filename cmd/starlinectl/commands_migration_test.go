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

func TestSubscriptionMigration(t *testing.T) {
	t.Setenv("STARLINE_AUTH_TOKEN", "fake")
	path := filepath.Join(t.TempDir(), "profiles")
	key, local := strings.Repeat("a", 64), strings.Repeat("b", 64)
	var writes atomic.Int32
	var portable atomic.Bool
	var duplicate atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Path, Selection string
			Subscription    *bool
			LinkProfileID   string `json:"link_profile_id"`
			Activate        bool
		}
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Path != path {
			t.Error("unexpected migration request")
			return
		}
		switch r.URL.Path {
		case migrationRoot + "preview":
			if req.Subscription != nil || req.Selection != "" || req.LinkProfileID != "" {
				t.Error("preview received import parameters")
			}
			existing := ""
			if duplicate.Load() {
				existing = "sub"
			}
			fmt.Fprintf(w, `{"portable":%t,"profiles":[{"name":"https://example.org/private-value","selection":%q,"subscription":true,"matching_profile_id":"snapshot","existing_subscription_id":%q,"update_interval_min":0,"url":"private-value"},{"name":"Local","selection":%q}]}`, portable.Load(), key, existing, local)
		case migrationRoot + "import":
			n := writes.Add(1)
			if req.Selection != key {
				t.Error("wrong selection")
			}
			if n == 1 {
				if req.Subscription != nil {
					t.Error("snapshot should omit subscription")
				}
				fmt.Fprint(w, `{"profile":{"id":"snapshot","kind":"local"}}`)
				return
			}
			if req.Subscription == nil || !*req.Subscription {
				t.Error("missing subscription opt-in")
			}
			if n == 2 {
				fmt.Fprint(w, `{"profile":{"id":"sub","kind":"remote","has_url":true,"update_interval_min":0,"url":"private-value"}}`)
				return
			}
			if n == 3 {
				if req.LinkProfileID != "snapshot" || req.Activate {
					t.Error("unexpected in-place link request")
				}
				fmt.Fprint(w, `{"profile":{"id":"snapshot","kind":"remote","has_url":true,"update_interval_min":120}}`)
				return
			}
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"code":"duplicate_subscription","error":"private-value"}`)
		default:
			t.Error("unexpected endpoint")
		}
	}))
	defer srv.Close()
	run := func(want int, args ...string) string {
		t.Helper()
		base := []string{"--addr", srv.URL, "--json", "--compact", "profile", "migration"}
		out, stderr, code := execCtl(t, append(base, args...)...)
		if code != want || strings.Contains(out+stderr, "private-value") || strings.Contains(out+stderr, "https://") {
			t.Fatalf("unexpected result: exit=%d stdout=%s stderr=%s", code, out, stderr)
		}
		return out + stderr
	}
	for _, out := range []string{
		run(0, "preview", path),
		run(0, "import", path, "--selection", key, "--subscription", "--dry-run"),
	} {
		if !strings.Contains(out, `"subscription":true`) || !strings.Contains(out, `"update_interval_min":0`) {
			t.Fatal(out)
		}
	}
	run(apiclient.ExitValidationFail, "import", path, "--selection", local, "--subscription", "--dry-run")
	portable.Store(true)
	run(apiclient.ExitBadArgs, "import", path, "--selection", key, "--subscription", "--dry-run")
	if out := run(0, "import", path, "--selection", key, "--dry-run"); !strings.Contains(out, `"subscription":true`) {
		t.Fatal(out)
	}
	portable.Store(false)
	run(apiclient.ExitBadArgs, "import", path, "--selection", key, "--link-profile", "snapshot", "--yes")
	run(apiclient.ExitBadArgs, "import", path, "--selection", key, "--subscription", "--link-profile", "snapshot", "--activate", "--yes")
	run(apiclient.ExitValidationFail, "import", path, "--selection", key, "--subscription", "--link-profile", "wrong", "--dry-run")
	if out := run(0, "import", path, "--selection", key, "--subscription", "--link-profile", "snapshot", "--dry-run"); !strings.Contains(out, `"link_profile_id":"snapshot"`) {
		t.Fatal(out)
	}
	duplicate.Store(true)
	if out := run(0, "preview", path); !strings.Contains(out, `"existing_subscription_id":"sub"`) || !strings.Contains(out, `"matching_profile_id":"snapshot"`) {
		t.Fatal(out)
	}
	if out := run(apiclient.ExitValidationFail, "import", path, "--selection", key, "--subscription", "--dry-run"); !strings.Contains(out, "duplicate_subscription") {
		t.Fatal(out)
	}
	if out := run(0, "import", path, "--selection", key, "--dry-run"); !strings.Contains(out, `"subscription":false`) {
		t.Fatal(out)
	}
	duplicate.Store(false)
	if writes.Load() != 0 {
		t.Fatal("dry-run mutated profiles")
	}
	run(0, "import", path, "--selection", key, "--yes")
	if out := run(0, "import", path, "--selection", key, "--subscription", "--yes"); !strings.Contains(out, `"has_url":true`) || !strings.Contains(out, `"update_interval_min":0`) {
		t.Fatal(out)
	}
	if out := run(0, "import", path, "--selection", key, "--subscription", "--link-profile", "snapshot", "--yes"); !strings.Contains(out, `"link_profile_id":"snapshot"`) {
		t.Fatal(out)
	}
	if out := run(apiclient.ExitValidationFail, "import", path, "--selection", key, "--subscription", "--yes"); !strings.Contains(out, "duplicate_subscription") {
		t.Fatal(out)
	}
	if writes.Load() != 4 {
		t.Fatal("unexpected mutation count")
	}
}
