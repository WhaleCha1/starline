package updater

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"starline/internal/netguard"
)

func TestUpdaterVersionMismatchAndAssetNotFound(t *testing.T) {
	pub, priv := testKeyPair(t)
	newBin := []byte("kernel-v1.19.35")
	_, manifestURL := newTestUpdaterServer(t, priv, "v1.19.35", newBin, newBin, false)

	target := filepath.Join(t.TempDir(), "mihomo.exe")
	u, err := New(Options{
		ManifestURL: manifestURL,
		PublicKey:   pub,
		TargetPath:  target,
		NetGuard:    netguard.Options{AllowLoopbackForTest: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Upgrade(context.Background(), "v1.20.0"); !errors.Is(err, ErrVersionMismatch) {
		t.Fatalf("expected ErrVersionMismatch, got %v", err)
	}

	uWrongArch, err := New(Options{
		ManifestURL: manifestURL,
		PublicKey:   pub,
		TargetPath:  target,
		OS:          "plan9",
		Arch:        "mips64",
		NetGuard:    netguard.Options{AllowLoopbackForTest: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := uWrongArch.Upgrade(context.Background(), "v1.19.35"); !errors.Is(err, ErrAssetNotFound) {
		t.Fatalf("expected ErrAssetNotFound, got %v", err)
	}
}

func TestUpdaterEnvelopeStrictnessSizeBoundsAndHTTPStatus(t *testing.T) {
	pub, priv := testKeyPair(t)
	payload := []byte("0123456789abcdef")

	var mode string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/asset":
			if mode == "asset-500" {
				http.Error(w, "boom", http.StatusInternalServerError)
				return
			}
			_, _ = w.Write(payload)
		case "/manifest":
			switch mode {
			case "manifest-500":
				http.Error(w, "unavailable", http.StatusInternalServerError)
			case "manifest-huge":
				_, _ = w.Write(bytes.Repeat([]byte(" "), 2048))
			case "unknown-field":
				_, _ = w.Write([]byte(`{"manifest":{},"signature":"AA==","evil":true}`))
			case "trailing-json":
				m := Manifest{Version: "v1.0.0", PublishedAt: "2026-12-26T00:00:00Z", Assets: []ManifestAsset{{
					OS: runtime.GOOS, Arch: runtime.GOARCH, FileName: "mihomo.exe",
					URL: srv.URL + "/asset", SHA256: sha256Hex(payload), SizeBytes: int64(len(payload)),
				}}}
				sm, _ := SignManifest(priv, m)
				b, _ := json.Marshal(sm)
				_, _ = w.Write(append(b, []byte(`{"extra":1}`)...))
			case "asset-too-big", "asset-500":
				m := Manifest{Version: "v1.0.0", PublishedAt: "2026-12-26T00:00:00Z", Assets: []ManifestAsset{{
					OS: runtime.GOOS, Arch: runtime.GOARCH, FileName: "mihomo.exe",
					URL: srv.URL + "/asset", SHA256: sha256Hex(payload), SizeBytes: int64(len(payload)),
				}}}
				sm, _ := SignManifest(priv, m)
				_ = json.NewEncoder(w).Encode(sm)
			}
		}
	}))
	defer srv.Close()

	makeUpdater := func(maxManifest, maxAsset int64) *Updater {
		t.Helper()
		u, err := New(Options{
			ManifestURL:      srv.URL + "/manifest",
			PublicKey:        pub,
			TargetPath:       filepath.Join(t.TempDir(), "mihomo.exe"),
			MaxManifestBytes: maxManifest,
			MaxAssetBytes:    maxAsset,
			NetGuard:         netguard.Options{AllowLoopbackForTest: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		return u
	}

	mode = "manifest-500"
	if _, err := makeUpdater(1024, 1024).Upgrade(context.Background(), "v1.0.0"); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("expected HTTP 500 error for manifest, got %v", err)
	}

	mode = "manifest-huge"
	if _, err := makeUpdater(512, 1024).Upgrade(context.Background(), "v1.0.0"); err == nil || !strings.Contains(err.Error(), "exceeds limit") {
		t.Fatalf("expected maxManifestBytes error, got %v", err)
	}

	mode = "unknown-field"
	if _, err := makeUpdater(4096, 1024).Upgrade(context.Background(), "v1.0.0"); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest for unknown envelope field, got %v", err)
	}

	mode = "trailing-json"
	if _, err := makeUpdater(4096, 1024).Upgrade(context.Background(), "v1.0.0"); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest for trailing envelope JSON, got %v", err)
	}

	mode = "asset-too-big"
	if _, err := makeUpdater(4096, int64(len(payload)-1)).Upgrade(context.Background(), "v1.0.0"); err == nil || !strings.Contains(err.Error(), "max size") {
		t.Fatalf("expected maxAssetBytes error, got %v", err)
	}

	mode = "asset-500"
	if _, err := makeUpdater(4096, 1024).Upgrade(context.Background(), "v1.0.0"); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("expected HTTP 500 error for asset, got %v", err)
	}
}

func TestUpdaterCrossDirStagingAndConcurrentOpMu(t *testing.T) {
	pub, priv := testKeyPair(t)
	oldBin := []byte("old-kernel-v1")
	newBin := []byte("new-kernel-v2-cross-dir")
	_, manifestURL := newTestUpdaterServer(t, priv, "v1.19.35", newBin, newBin, false)

	targetDir := t.TempDir()
	stagingDir := t.TempDir()
	target := filepath.Join(targetDir, "mihomo.exe")
	if err := os.WriteFile(target, oldBin, 0o755); err != nil {
		t.Fatal(err)
	}

	u, err := New(Options{
		ManifestURL: manifestURL,
		PublicKey:   pub,
		TargetPath:  target,
		StagingDir:  stagingDir,
		NetGuard:    netguard.Options{AllowLoopbackForTest: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := u.Upgrade(context.Background(), "v1.19.35")
	if err != nil {
		t.Fatalf("cross-dir Upgrade failed: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(got, newBin) || res.SizeBytes != int64(len(newBin)) {
		t.Fatalf("unexpected target after cross-dir swap: got=%q err=%v res=%+v", got, err, res)
	}
	if entries, _ := os.ReadDir(stagingDir); len(entries) != 0 {
		t.Fatalf("expected cross-dir staging cleaned up, got %d files", len(entries))
	}

	// Concurrent Upgrade + Rollback must serialize cleanly under opMu with -race.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 3; j++ {
				if (id+j)%2 == 0 {
					_, _ = u.Upgrade(context.Background(), "v1.19.35")
				} else {
					_ = u.Rollback()
				}
			}
		}(i)
	}
	wg.Wait()
	// Ensure target remains one of the two exact valid binaries (never torn/missing).
	finalBytes, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("target missing after concurrent Upgrade/Rollback: %v", err)
	}
	if !bytes.Equal(finalBytes, oldBin) && !bytes.Equal(finalBytes, newBin) {
		t.Fatalf("target corrupted after concurrent ops: %q", finalBytes)
	}

	// Sanity check wrong pubkey length rejected in New.
	if _, err := New(Options{
		ManifestURL: manifestURL,
		PublicKey:   ed25519.PublicKey([]byte("short")),
		TargetPath:  target,
	}); err == nil {
		t.Fatal("expected New to reject short Ed25519 public key")
	}
}
