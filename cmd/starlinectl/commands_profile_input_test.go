package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"starline/internal/apiclient"
)

func runProfileInput(t *testing.T, addr, input string, flags ...string) (string, int) {
	t.Helper()
	var out, stderr bytes.Buffer
	opts := &cliOptions{out: &out, err: &stderr}
	root := newRootCmd(opts)
	root.SetIn(strings.NewReader(input))
	root.SetArgs(append([]string{"--addr", addr, "--json", "--compact", "profile", "add", "--name", "Demo"}, flags...))
	code := 0
	if err := root.Execute(); err != nil {
		code = apiclient.ReportErrorCompact(&stderr, opts.jsonOut, opts.compactJSON, err)
	}
	raw := strings.TrimSpace(out.String() + stderr.String())
	if strings.Contains(raw, "private-value") || !json.Valid([]byte(raw)) || strings.Contains(raw, "\n") {
		t.Fatal("profile add leaked private input or violated compact JSON")
	}
	return raw, code
}

func TestProfileAddInputAndReceipt(t *testing.T) {
	t.Setenv("STARLINE_AUTH_TOKEN", "test")
	const remote = "https://example.org/path?token=private-value&filter=a%20b"
	const local = "proxies: []\nsecret: private-value\n"
	file := filepath.Join(t.TempDir(), "private-value.yaml")
	if err := os.WriteFile(file, []byte(local), 0600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body map[string]any
		if r.Method != "POST" || r.URL.RequestURI() != "/api/profiles" || r.Header.Get("Authorization") != "Bearer test" || json.NewDecoder(r.Body).Decode(&body) != nil || body["activate"] != nil {
			t.Error("unexpected profile creation request")
		}
		switch body["kind"] {
		case "remote":
			if body["url"] != remote || body["fetch_now"] != true || body["content_yaml"] != nil {
				t.Error("invalid subscription payload")
			}
			fmt.Fprint(w, `{"id":"p1","last_error":"private-value","user_agent":"private-value","has_url":true,"url":"private-value"}`)
		case "local":
			if body["content_yaml"] != local || body["url"] != nil {
				t.Error("invalid local payload")
			}
			fmt.Fprint(w, `{"id":"p2","has_content":true,"content_yaml":"private-value"}`)
		default:
			t.Error("missing kind")
		}
	}))
	defer srv.Close()
	for _, tc := range []struct {
		input, id  string
		flags      []string
		hasContent bool
	}{
		{"\ufeff" + remote + "\r\n", "p1", []string{"--url-stdin"}, false},
		{"", "p2", []string{"--kind", "local", "--file", file}, true},
	} {
		if raw, code := runProfileInput(t, srv.URL, tc.input, append(tc.flags, "--dry-run")...); code != 0 || !strings.Contains(raw, `"dry_run":true`) {
			t.Fatalf("dry-run: %d %s", code, raw)
		}
		raw, code := runProfileInput(t, srv.URL, tc.input, tc.flags...)
		var receipt map[string]any
		if code != 0 || json.Unmarshal([]byte(raw), &receipt) != nil || receipt["id"] != tc.id || receipt["has_content"] != tc.hasContent || receipt["has_error"] == tc.hasContent || receipt["active"] != false {
			t.Fatalf("unexpected receipt: %d %s", code, raw)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("unexpected requests: %d", calls.Load())
	}
}

func TestProfileAddRejectsPrivateInputSafely(t *testing.T) {
	t.Setenv("STARLINE_AUTH_TOKEN", "test")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		fmt.Fprint(w, `{"error":"private-value"}`)
	}))
	defer srv.Close()
	const remote = "https://example.org/private-value"
	for _, tc := range []struct {
		input string
		flags []string
	}{
		{"", []string{"--url-stdin"}},
		{"ftp://private-value", []string{"--url-stdin"}},
		{remote + "\n" + remote, []string{"--url-stdin"}},
		{remote + strings.Repeat("x", 64<<10), []string{"--url-stdin"}},
		{remote, []string{"--url-stdin", "--url", remote}},
		{remote, []string{"--url-stdin", "--kind", "local", "--file", "private-value"}},
		{"", []string{"--kind", "local", "--file", filepath.Join(t.TempDir(), "private-value")}},
		{"", []string{"--url-stdin=" + remote}},
		{"", []string{remote}},
	} {
		if raw, code := runProfileInput(t, srv.URL, tc.input, tc.flags...); code != apiclient.ExitBadArgs {
			t.Fatalf("bad args: %d %s", code, raw)
		}
	}
	if raw, code := runProfileInput(t, srv.URL, remote, "--url-stdin"); code != apiclient.ExitValidationFail || !strings.Contains(raw, "422") {
		t.Fatalf("server rejection: %d %s", code, raw)
	}
}
