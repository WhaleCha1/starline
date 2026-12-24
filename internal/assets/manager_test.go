package assets

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"starline/internal/netguard"
)

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestAssetsDefaultClientBlocksLoopbackSSRF(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("should-be-blocked"))
	}))
	defer srv.Close()

	mgr := NewManager(Options{
		CoreDir: t.TempDir(),
		Specs: []AssetSpec{
			{Name: "geoip", FileName: "geoip.metadb", URLs: []string{srv.URL + "/geoip.metadb"}},
		},
	})

	err := mgr.Sync(context.Background(), nil)
	if err == nil {
		t.Fatalf("expected default netguard client to block loopback URL")
	}
	st := mgr.Status()
	if len(st) != 1 || st[0].Exists || st[0].State != StateError {
		t.Fatalf("unexpected status after SSRF block: %+v", st)
	}
}

func TestAssetsSyncMirrorFallbackAndStatus(t *testing.T) {
	geoipBytes := []byte("fake-geoip-database-payload")
	geositeBytes := []byte("fake-geosite-payload")
	asnBytes := []byte("fake-asn-mmdb-payload")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/primary/geoip.metadb":
			http.Error(w, "mirror unavailable", http.StatusBadGateway)
		case "/mirror/geoip.metadb":
			_, _ = w.Write(geoipBytes)
		case "/geosite.dat":
			_, _ = w.Write(geositeBytes)
		case "/GeoLite2-ASN.mmdb":
			_, _ = w.Write(asnBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	coreDir := t.TempDir()
	mgr := NewManager(Options{
		CoreDir:    coreDir,
		HTTPClient: netguard.NewSafeHTTPClient(netguard.Options{AllowLoopbackForTest: true, Timeout: 5 * time.Second}),
		Specs: []AssetSpec{
			{
				Name:     "geoip",
				FileName: "geoip.metadb",
				URLs:     []string{srv.URL + "/primary/geoip.metadb", srv.URL + "/mirror/geoip.metadb"},
				SHA256:   sha256Hex(geoipBytes),
			},
			{
				Name:     "geosite",
				FileName: "geosite.dat",
				URLs:     []string{srv.URL + "/geosite.dat"},
				SHA256:   sha256Hex(geositeBytes),
			},
			{
				Name:     "asn",
				FileName: "GeoLite2-ASN.mmdb",
				URLs:     []string{srv.URL + "/GeoLite2-ASN.mmdb"},
				SHA256:   sha256Hex(asnBytes),
			},
		},
	})

	// Before sync, all assets report missing.
	initial := mgr.Status()
	if len(initial) != 3 {
		t.Fatalf("expected 3 assets, got %d", len(initial))
	}
	for _, st := range initial {
		if st.Exists || st.State != StateMissing {
			t.Fatalf("expected missing state before sync, got %+v", st)
		}
	}

	var events []AssetStatus
	if err := mgr.Sync(context.Background(), func(st AssetStatus) {
		events = append(events, st)
	}); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if len(events) == 0 {
		t.Fatalf("expected progress callbacks during Sync")
	}

	after := mgr.Status()
	for _, st := range after {
		if !st.Exists || st.State != StateReady || st.Progress != 100 || st.SHA256 == "" || st.SizeBytes <= 0 {
			t.Fatalf("expected ready asset after sync, got %+v", st)
		}
	}
	got, err := os.ReadFile(filepath.Join(coreDir, "geoip.metadb"))
	if err != nil || !bytes.Equal(got, geoipBytes) {
		t.Fatalf("geoip content mismatch: err=%v", err)
	}
}

func TestAssetsSyncSHA256MismatchIntercepted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("corrupted-or-tampered-bytes"))
	}))
	defer srv.Close()

	coreDir := t.TempDir()
	target := filepath.Join(coreDir, "geoip.metadb")
	existing := []byte("known-good-previous")
	if err := os.WriteFile(target, existing, 0o600); err != nil {
		t.Fatalf("seed existing file: %v", err)
	}

	mgr := NewManager(Options{
		CoreDir:    coreDir,
		HTTPClient: netguard.NewSafeHTTPClient(netguard.Options{AllowLoopbackForTest: true}),
		Specs: []AssetSpec{
			{
				Name:     "geoip",
				FileName: "geoip.metadb",
				URLs:     []string{srv.URL + "/geoip.metadb"},
				SHA256:   strings.Repeat("a", 64),
			},
		},
	})

	err := mgr.Sync(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("expected SHA-256 mismatch error, got %v", err)
	}

	// Original file must remain intact and no temp files left behind.
	got, _ := os.ReadFile(target)
	if !bytes.Equal(got, existing) {
		t.Fatalf("existing file was corrupted on SHA-256 mismatch: %q", string(got))
	}
	entries, _ := os.ReadDir(coreDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".asset-") {
			t.Fatalf("leftover temp file found: %s", e.Name())
		}
	}
}

func TestAssetsSyncSizeLimitEnforced(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), 1024))
	}))
	defer srv.Close()

	coreDir := t.TempDir()
	mgr := NewManager(Options{
		CoreDir:    coreDir,
		HTTPClient: netguard.NewSafeHTTPClient(netguard.Options{AllowLoopbackForTest: true}),
		Specs: []AssetSpec{
			{
				Name:     "geoip",
				FileName: "geoip.metadb",
				URLs:     []string{srv.URL + "/geoip.metadb"},
				MaxBytes: 128,
			},
		},
	})

	err := mgr.Sync(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "size limit") {
		t.Fatalf("expected size limit error, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(coreDir, "geoip.metadb")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("oversized asset should not have been committed")
	}
}

func TestAssetsSyncInProgressGuard(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	mgr := NewManager(Options{
		CoreDir:    t.TempDir(),
		HTTPClient: netguard.NewSafeHTTPClient(netguard.Options{AllowLoopbackForTest: true}),
		Specs: []AssetSpec{
			{Name: "geoip", FileName: "geoip.metadb", URLs: []string{srv.URL + "/geoip.metadb"}},
		},
	})

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = mgr.Sync(context.Background(), nil)
	}()

	<-started
	err := mgr.Sync(context.Background(), nil)
	close(release)
	wg.Wait()

	if !errors.Is(err, ErrSyncInProgress) {
		t.Fatalf("expected ErrSyncInProgress, got %v", err)
	}
}
