package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"starline/internal/apiclient"
)

func TestWebsiteCommands(t *testing.T) {
	t.Setenv("STARLINE_AUTH_TOKEN", "fake")
	const base = "/api/websites"
	const host = "lab.example"
	for _, tc := range []struct {
		name string
		args []string
		path string
		body map[string]any
	}{
		{"list", []string{"list"}, base, nil},
		{"preview", []string{"preview", "Lab.Example.", "--group", "AI"}, base + "/preview", map[string]any{"host": host, "group": "AI"}},
		{"apply", []string{"apply", host, "--group", "AI", "--revision", "r1"}, base + "/apply", map[string]any{"host": host, "group": "AI", "revision": "r1"}},
		{"apply dry", []string{"apply", host, "--group", "AI", "--dry-run"}, base + "/preview", map[string]any{"host": host, "group": "AI"}},
		{"undo", []string{"undo", host, "--change-id", "c1"}, base + "/preview", map[string]any{"host": host, "group": "", "undo_change_id": "c1"}},
		{"undo dry", []string{"undo", host, "--change-id", "c1", "--revision", "r2", "--dry-run"}, base + "/preview", map[string]any{"host": host, "group": "", "undo_change_id": "c1"}},
		{"undo commit", []string{"undo", host, "--change-id", "c1", "--revision", "r2"}, base + "/apply", map[string]any{"host": host, "group": "", "undo_change_id": "c1", "revision": "r2"}},
		{"remove", []string{"remove", host}, base + "/preview", map[string]any{"host": host, "group": "", "remove": true}},
		{"remove commit", []string{"remove", host, "--revision", "r3"}, base + "/apply", map[string]any{"host": host, "group": "", "remove": true, "revision": "r3"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				method := http.MethodGet
				var body map[string]any
				if tc.body != nil {
					method = http.MethodPost
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
				}
				if r.Method != method || r.URL.RequestURI() != tc.path || !reflect.DeepEqual(body, tc.body) {
					t.Errorf("unexpected request %s %s %+v", r.Method, r.URL, body)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"sample":"ok","groups":["AI"],"rules":[{"host":"lab.example","status":"pending"}]}`))
			}))
			defer srv.Close()
			args := append([]string{"--addr", srv.URL, "--json", "--compact", "website"}, tc.args...)
			out, stderr, code := execCtl(t, args...)
			if code != 0 || stderr != "" || calls.Load() != 1 || !json.Valid([]byte(out)) || !strings.Contains(out, `"sample":"ok"`) {
				t.Fatalf("exit=%d calls=%d stdout=%s stderr=%s", code, calls.Load(), out, stderr)
			}
		})
	}
}

func TestAssignmentCommands(t *testing.T) {
	t.Setenv("STARLINE_AUTH_TOKEN", "fake")
	const base = "/api/assignments"
	const reply = `{"services":[{"id":"chatgpt","name":"ChatGPT","hosts":["catalog.example"]}],"processes":["browser.exe"],"rules":[{"kind":"service","target":"chatgpt","hosts":["one.example","two.example"],"matched_hosts":["one.example"],"status":"partial","group":"Work"}],"revision":"r1","shared_process":true,"previous_hosts":["old.example"],"hosts":["new.example"]}`
	for _, tc := range []struct {
		name     string
		args     []string
		path     string
		body     map[string]any
		expected []string
	}{
		{"list", []string{"list"}, base, nil, []string{"catalog.example", "browser.exe", "pinned hosts: one.example, two.example", "matched hosts: one.example", "status=partial"}},
		{"service", []string{"preview", "service", "ChatGPT", "--group", "Work"}, base + "/preview", map[string]any{"kind": "service", "target": "chatgpt", "group": "Work"}, []string{"previous hosts: old.example", "exact hosts: new.example", "revision: r1"}},
		{"process", []string{"preview", "process", "Chrome.EXE", "--group", "Work"}, base + "/preview", map[string]any{"kind": "process", "target": "chrome.exe", "group": "Work"}, []string{"shared executable", "chrome.exe"}},
		{"website", []string{"preview", "website", "Lab.Example.", "--group", "Work", "--json"}, base + "/preview", map[string]any{"kind": "website", "target": "lab.example", "group": "Work"}, nil},
		{"apply", []string{"apply", "process", "My App.exe", "--group", "Work", "--revision", "r1", "--json"}, base + "/apply", map[string]any{"kind": "process", "target": "my app.exe", "group": "Work", "revision": "r1"}, nil},
		{"dry", []string{"apply", "service", "claude", "--group", "Work", "--revision", "r1", "--dry-run", "--json"}, base + "/preview", map[string]any{"kind": "service", "target": "claude", "group": "Work"}, nil},
		{"undo", []string{"undo", "service", "gemini", "--change-id", "c1", "--json"}, base + "/preview", map[string]any{"kind": "service", "target": "gemini", "group": "", "undo_change_id": "c1"}, nil},
		{"undo commit", []string{"undo", "service", "gemini", "--change-id", "c1", "--revision", "r2", "--json"}, base + "/apply", map[string]any{"kind": "service", "target": "gemini", "group": "", "undo_change_id": "c1", "revision": "r2"}, nil},
		{"remove", []string{"remove", "process", "App.exe", "--json"}, base + "/preview", map[string]any{"kind": "process", "target": "app.exe", "group": "", "remove": true}, nil},
		{"remove commit", []string{"remove", "service", "claude", "--revision", "r3", "--json"}, base + "/apply", map[string]any{"kind": "service", "target": "claude", "group": "", "remove": true, "revision": "r3"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				method := http.MethodGet
				var body map[string]any
				if tc.body != nil {
					method = http.MethodPost
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
				}
				if r.Method != method || r.URL.RequestURI() != tc.path || !reflect.DeepEqual(body, tc.body) {
					t.Errorf("unexpected request %s %s %+v", r.Method, r.URL, body)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(reply))
			}))
			defer srv.Close()
			args := append([]string{"--addr", srv.URL, "assignment"}, tc.args...)
			out, stderr, code := execCtl(t, args...)
			if code != 0 || stderr != "" || calls.Load() != 1 {
				t.Fatalf("exit=%d calls=%d stdout=%s stderr=%s", code, calls.Load(), out, stderr)
			}
			if tc.expected == nil {
				var actual, want any
				if json.Unmarshal([]byte(out), &actual) != nil || json.Unmarshal([]byte(reply), &want) != nil || !reflect.DeepEqual(actual, want) {
					t.Fatalf("lost JSON response: %s", out)
				}
			}
			for _, expected := range tc.expected {
				if !strings.Contains(out, expected) {
					t.Fatalf("missing %q in %s", expected, out)
				}
			}
		})
	}
}

func TestAssignmentRejectsUnsafeInputAndStaleRevision(t *testing.T) {
	t.Setenv("STARLINE_AUTH_TOKEN", "fake")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"preview expired"}`))
	}))
	defer srv.Close()
	run := func(args ...string) (string, string, int) {
		return execCtl(t, append([]string{"--json", "--addr", srv.URL, "assignment"}, args...)...)
	}
	for _, args := range [][]string{
		{"preview", "service", "https://secret.example/?token=secret", "--group", "Work"},
		{"preview", "website", "https://secret.example/?token=secret", "--group", "Work"},
		{"remove", "process", `C:\secret\app.exe`, "--revision", "r1"},
		{"preview", "process", "secret.exe,Other", "--group", "Work"},
		{"preview", "secret", "x", "--group", "Work"},
		{"apply", "service", "chatgpt", "--group", "Work", "--yes"},
		{"undo", "service", "claude", "--revision", "r1"},
	} {
		out, stderr, code := run(args...)
		if code != apiclient.ExitBadArgs || out != "" || strings.Contains(stderr, "secret") || !json.Valid([]byte(stderr)) || calls.Load() != 0 {
			t.Fatalf("invalid input: exit=%d calls=%d stdout=%s stderr=%s", code, calls.Load(), out, stderr)
		}
	}
	if _, stderr, code := run("apply", "process", "editor.exe", "--group", "Work", "--revision", "expired"); code != apiclient.ExitBusy || calls.Load() != 1 {
		t.Fatalf("stale preview: exit=%d calls=%d stderr=%s", code, calls.Load(), stderr)
	}
}

func TestWebsiteRejectsUnsafeInputAndStaleRevision(t *testing.T) {
	t.Setenv("STARLINE_AUTH_TOKEN", "fake")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"preview expired"}`))
	}))
	defer srv.Close()
	run := func(args ...string) (string, string, int) {
		return execCtl(t, append([]string{"--json", "--addr", srv.URL, "website"}, args...)...)
	}
	for _, args := range [][]string{
		{"preview", "https://secret@lab.example/api?key=secret", "--group", "AI"},
		{"remove", "secret@lab.example", "--revision", "r1"},
		{"preview", "lab.example:443", "--group", "AI"},
		{"undo", "lab.example"},
		{"apply", "lab.example", "--group", "AI", "--yes"},
		{"apply", "lab.example", "--revision", "r1"},
	} {
		out, stderr, code := run(args...)
		if code != apiclient.ExitBadArgs || out != "" || strings.Contains(stderr, "secret") || !json.Valid([]byte(stderr)) || calls.Load() != 0 {
			t.Fatalf("invalid input: exit=%d calls=%d stdout=%s stderr=%s", code, calls.Load(), out, stderr)
		}
	}
	if _, stderr, code := run("apply", "lab.example", "--group", "AI", "--revision", "expired"); code != apiclient.ExitBusy || calls.Load() != 1 {
		t.Fatalf("stale preview: exit=%d calls=%d stderr=%s", code, calls.Load(), stderr)
	}
}
