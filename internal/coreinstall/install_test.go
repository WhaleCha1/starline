package coreinstall

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOnlineRelease(t *testing.T) {
	if os.Getenv("STARLINE_TEST_MIHOMO_DOWNLOAD") != "1" {
		t.Skip("set STARLINE_TEST_MIHOMO_DOWNLOAD=1 to test the official GitHub download")
	}
	if err := install(t.Context(), t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
}

func TestPinnedRelease(t *testing.T) {
	path := os.Getenv("STARLINE_TEST_MIHOMO_ZIP")
	if path == "" {
		t.Skip("set STARLINE_TEST_MIHOMO_ZIP to the official pinned ZIP")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dir := t.TempDir()
	if err := install(t.Context(), dir, f); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "core"))
	if err != nil || len(entries) != 1 || entries[0].Name() != target {
		t.Fatalf("unexpected install contents: %v, %v", entries, err)
	}
	if err := install(t.Context(), dir, nil); !errors.Is(err, ErrAlreadyInstalled) {
		t.Fatal(err)
	}
}

func TestRejectBadArchive(t *testing.T) {
	for _, size := range []int64{20, MaxArchiveBytes, MaxArchiveBytes + 10} {
		dir := t.TempDir()
		input := &io.LimitedReader{R: zeroReader{}, N: size}
		if err := install(t.Context(), dir, input); !errors.Is(err, ErrInvalidArchive) {
			t.Fatal(err)
		}
		if size-input.N > MaxArchiveBytes+1 {
			t.Fatal("unbounded read")
		}
		entries, err := os.ReadDir(filepath.Join(dir, "core"))
		if err != nil || len(entries) != 0 {
			t.Fatalf("unexpected file after failure %v, %v", entries, err)
		}
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestRejectUnsafeTarget(t *testing.T) {
	dir := t.TempDir()
	if err := install(t.Context(), "", nil); !errors.Is(err, ErrUnsafePath) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := install(ctx, dir, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "core")); err != nil {
		t.Skip(err)
	}
	if err := install(t.Context(), dir, strings.NewReader("")); !errors.Is(err, ErrUnsafePath) {
		t.Fatal(err)
	}
	if err := install(t.Context(), filepath.Join(dir, "core"), strings.NewReader("")); !errors.Is(err, ErrUnsafePath) {
		t.Fatal(err)
	}
}

func TestPublishNeverReplaces(t *testing.T) {
	dir := t.TempDir()
	core, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	if err := core.WriteFile("stage", []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := core.WriteFile(target, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publish(core, "stage"); !errors.Is(err, ErrAlreadyInstalled) {
		t.Fatal(err)
	}
	b, err := core.ReadFile(target)
	if err != nil || string(b) != "old" {
		t.Fatalf("replaced: %s, %v", b, err)
	}
}

func TestUnsafeZIP(t *testing.T) {
	core, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	for _, names := range [][]string{{"../" + entryName}, {entryName, entryName}, {entryName}} {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for _, name := range names {
			if _, err := zw.Create(name); err != nil {
				t.Fatal(err)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := extract(t.Context(), core, buf.Bytes()); !errors.Is(err, ErrInvalidArchive) {
			t.Fatal(err)
		}
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestDownloadRedirects(t *testing.T) {
	for _, origin := range []string{"https://release-assets.githubusercontent.com", "http://github.com", "https://github.com.evil.invalid", "https://user@github.com", "https://github.com:8443"} {
		hops := 0
		checked := false
		client := &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error { checked = true; return nil },
			Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
				hops++
				resp := &http.Response{StatusCode: 200, ContentLength: MaxArchiveBytes, Body: io.NopCloser(strings.NewReader(""))}
				if hops == 1 {
					if req.URL.String() != DownloadURL {
						t.Fatal(req.URL)
					}
					resp.StatusCode = 302
					resp.Header = http.Header{"Location": []string{origin + "/asset?secret=secret"}}
				}
				return resp, nil
			}),
		}
		body, err := download(t.Context(), client)
		if err == nil {
			body.Close()
		}
		if origin == "https://release-assets.githubusercontent.com" {
			if !checked || err != nil || hops != 2 {
				t.Fatalf("redirect or netguard skipped: %v", err)
			}
		} else if !errors.Is(err, ErrDownload) || hops != 1 || checked || strings.Contains(err.Error(), "secret") {
			t.Fatalf("unsafe redirect: %s, %v", origin, err)
		}
	}
}
