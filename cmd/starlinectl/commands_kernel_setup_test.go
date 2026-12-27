package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"starline/internal/apiclient"
)

func TestKernelSetupCLI(t *testing.T) {
	t.Setenv("STARLINE_AUTH_TOKEN", "fake")
	const missing = `{"state":"missing","mode":"managed","portable":true,"can_install":true,"version":"v1","archive_name":"core.zip","sha256":"hash","download_url":"https://example.invalid/core.zip"}`
	const installed = `{"state":"repair_service","mode":"service","can_install":false,"future":42}`
	const zip = "PK\x03\x04\x00test payload"
	archive := filepath.Join(t.TempDir(), "private file.zip")
	if err := os.WriteFile(archive, []byte(zip), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name                              string
		args                              []string
		path, contentType, body, response string
		want                              []string
	}{
		{"setup", []string{"kernel", "setup"}, "/api/kernel/setup", "", "", missing, []string{"state=missing", "can_install=true", "core.zip", "sha256: hash"}},
		{"online preview", []string{"kernel", "install", "--dry-run", "--json"}, "/api/kernel/setup", "", "", missing, []string{`"dry_run":true`, `"source":"download"`, `"can_install":true`}},
		{"offline preview", []string{"kernel", "install", "--archive", archive, "--yes", "--dry-run", "--json"}, "/api/kernel/setup", "", "", missing, []string{`"dry_run":true`, `"source":"archive"`, `"kernel_setup":`}},
		{"online install", []string{"kernel", "install", "--yes", "--json"}, "/api/kernel/install", "application/json", "{}", installed, []string{`"state":"repair_service"`, `"future":42`}},
		{"offline install", []string{"kernel", "install", "--yes", "--archive", archive}, "/api/kernel/install", "application/zip", zip, installed, []string{"state=repair_service", "can_install=false"}},
		{"doctor", []string{"doctor"}, "/api/doctor", "", "", `{"kernel_setup":` + missing + `,"next_step":"install_kernel"}`, []string{"kernel setup: missing can_install=true", "next: install_kernel"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				method := http.MethodGet
				if tc.body != "" {
					method = http.MethodPost
				}
				data, err := io.ReadAll(r.Body)
				if err != nil || string(data) != tc.body || r.ContentLength != int64(len(tc.body)) || r.Method != method || r.URL.RequestURI() != tc.path || r.Header.Get("Content-Type") != tc.contentType || r.Header.Get("Origin") != "" || r.Header.Get("Authorization") != "Bearer fake" || r.Header.Get("Content-Disposition") != "" {
					t.Errorf("unexpected request: %s %s content-type=%s content-length=%d", r.Method, r.URL, r.Header.Get("Content-Type"), r.ContentLength)
				}
				io.WriteString(w, tc.response)
			}))
			defer srv.Close()
			out, stderr, code := execCtl(t, append([]string{"--addr", srv.URL, "--compact"}, tc.args...)...)
			if code != 0 || stderr != "" || calls.Load() != 1 || strings.Contains(out, "private file") {
				t.Fatalf("exit=%d stdout=%s stderr=%s calls=%d", code, out, stderr, calls.Load())
			}
			for _, s := range tc.want {
				if !strings.Contains(out, s) {
					t.Fatalf("missing %s in %s", s, out)
				}
			}
		})
	}
}

func TestKernelInstallRefusals(t *testing.T) {
	t.Setenv("STARLINE_AUTH_TOKEN", "fake")
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.zip")
	large := filepath.Join(dir, "large.zip")
	for _, name := range []string{empty, large} {
		if err := os.WriteFile(name, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Truncate(large, (32<<20)+1); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") }))
	defer srv.Close()
	for _, tc := range []struct {
		args []string
		code int
	}{
		{nil, apiclient.ExitConfirmRefused},
		{[]string{"--archive", empty}, apiclient.ExitConfirmRefused},
		{[]string{"--archive=", "--yes"}, apiclient.ExitBadArgs},
		{[]string{"--archive", dir, "--yes"}, apiclient.ExitBadArgs},
		{[]string{"--archive", empty, "--yes"}, apiclient.ExitBadArgs},
		{[]string{"--archive", large, "--yes"}, apiclient.ExitBadArgs},
		{[]string{"--archive", filepath.Join(dir, "missing.zip"), "--yes"}, apiclient.ExitBadArgs},
		{[]string{"--url", "https://example.invalid", "--yes"}, apiclient.ExitBadArgs},
		{[]string{"--sha256", "hash", "--yes"}, apiclient.ExitBadArgs},
	} {
		out, stderr, code := execCtl(t, append([]string{"--addr", srv.URL, "--json", "kernel", "install"}, tc.args...)...)
		if code != tc.code || out != "" || !json.Valid([]byte(stderr)) {
			t.Errorf("args=%v exit=%d stdout=%s stderr=%s", tc.args, code, out, stderr)
		}
	}
}

func TestKernelInstallErrors(t *testing.T) {
	t.Setenv("STARLINE_AUTH_TOKEN", "fake")
	archive := filepath.Join(t.TempDir(), "core.zip")
	if err := os.WriteFile(archive, []byte("bad archive"), 0600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Type") == "application/zip" {
			w.WriteHeader(422)
			io.WriteString(w, `{"error":"invalid ZIP"}`)
			return
		}
		time.Sleep(120 * time.Millisecond)
		io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"--archive", archive}, apiclient.ExitValidationFail},
		{[]string{"--timeout", "10ms"}, apiclient.ExitTimeout},
		{nil, apiclient.ExitRuntimeErr},
	} {
		out, stderr, code := execCtl(t, append([]string{"--addr", srv.URL, "--json", "kernel", "install", "--yes"}, tc.args...)...)
		if code != tc.code || out != "" || !json.Valid([]byte(stderr)) {
			t.Errorf("args=%v exit=%d stdout=%s stderr=%s", tc.args, code, out, stderr)
		}
	}
}
