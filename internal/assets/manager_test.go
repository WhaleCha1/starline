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

func TestAssetsConditionalGET304AndOnUpdated(t *testing.T) {
	const (
		etagV1    = `"geoip-v1"`
		etagV2    = `"geoip-v2"`
		lastModV1 = "Mon, 01 Dec 2026 00:00:00 GMT"
		lastModV2 = "Tue, 02 Dec 2026 00:00:00 GMT"
	)
	payloadV1 := []byte("geoip-payload-v1")
	payloadV2 := []byte("geoip-payload-v2")

	var mu sync.Mutex
	round := 1
	var gotIfNoneMatch, gotIfModSince string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		curRound := round
		gotIfNoneMatch = r.Header.Get("If-None-Match")
		gotIfModSince = r.Header.Get("If-Modified-Since")
		mu.Unlock()

		switch curRound {
		case 1:
			w.Header().Set("ETag", etagV1)
			w.Header().Set("Last-Modified", lastModV1)
			_, _ = w.Write(payloadV1)
		case 2:
			if r.Header.Get("If-None-Match") == etagV1 && r.Header.Get("If-Modified-Since") == lastModV1 {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			http.Error(w, "expected conditional headers for 304", http.StatusBadRequest)
		case 3:
			w.Header().Set("ETag", etagV2)
			w.Header().Set("Last-Modified", lastModV2)
			_, _ = w.Write(payloadV2)
		}
	}))
	defer srv.Close()

	coreDir := t.TempDir()
	var mgr *Manager
	var updated []string
	var callbackSawReady bool

	mgr = NewManager(Options{
		CoreDir:    coreDir,
		HTTPClient: netguard.NewSafeHTTPClient(netguard.Options{AllowLoopbackForTest: true, Timeout: 5 * time.Second}),
		Specs: []AssetSpec{
			{Name: "geoip", FileName: "geoip.metadb", URLs: []string{srv.URL + "/geoip.metadb"}},
		},
		OnUpdated: func(name string) {
			// Must be callable without deadlocking on mgr locks.
			statuses := mgr.Status()
			if len(statuses) == 1 && statuses[0].State == StateReady {
				callbackSawReady = true
			}
			updated = append(updated, name)
		},
	})

	// Round 1: initial download returns 200 and stores validators + fires OnUpdated.
	if err := mgr.Sync(context.Background(), nil); err != nil {
		t.Fatalf("round 1 Sync: %v", err)
	}
	if len(updated) != 1 || updated[0] != "geoip" {
		t.Fatalf("expected OnUpdated([geoip]) after round 1, got %v", updated)
	}
	if !callbackSawReady {
		t.Fatalf("expected OnUpdated to observe StateReady without deadlock")
	}
	st1 := mgr.Status()
	if st1[0].SHA256 != sha256Hex(payloadV1) {
		t.Fatalf("round 1 SHA256 = %q, want %q", st1[0].SHA256, sha256Hex(payloadV1))
	}

	// Round 2: file exists on disk -> conditional headers sent, 304 treated as success, OnUpdated NOT fired.
	mu.Lock()
	round = 2
	mu.Unlock()
	if err := mgr.Sync(context.Background(), nil); err != nil {
		t.Fatalf("round 2 Sync (304): %v", err)
	}
	mu.Lock()
	inm2, ims2 := gotIfNoneMatch, gotIfModSince
	mu.Unlock()
	if inm2 != etagV1 || ims2 != lastModV1 {
		t.Fatalf("round 2 headers: If-None-Match=%q If-Modified-Since=%q", inm2, ims2)
	}
	if len(updated) != 1 {
		t.Fatalf("expected OnUpdated NOT called on 304, got %v", updated)
	}
	st2 := mgr.Status()
	if st2[0].State != StateReady || st2[0].Progress != 100 || st2[0].SHA256 != sha256Hex(payloadV1) {
		t.Fatalf("unexpected status after 304: %+v", st2[0])
	}

	// Round 3: file removed from disk -> conditional headers MUST be omitted, downloads fresh copy & fires OnUpdated.
	target := filepath.Join(coreDir, "geoip.metadb")
	if err := os.Remove(target); err != nil {
		t.Fatalf("remove target: %v", err)
	}
	mu.Lock()
	round = 3
	mu.Unlock()
	if err := mgr.Sync(context.Background(), nil); err != nil {
		t.Fatalf("round 3 Sync: %v", err)
	}
	mu.Lock()
	inm3, ims3 := gotIfNoneMatch, gotIfModSince
	mu.Unlock()
	if inm3 != "" || ims3 != "" {
		t.Fatalf("expected no conditional headers when file missing, got If-None-Match=%q If-Modified-Since=%q", inm3, ims3)
	}
	if len(updated) != 2 || updated[1] != "geoip" {
		t.Fatalf("expected OnUpdated called again on fresh download, got %v", updated)
	}
	got, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(got, payloadV2) {
		t.Fatalf("round 3 payload mismatch: err=%v got=%q", err, string(got))
	}
}

func TestAssetsMultiMirrorTimeoutFallback(t *testing.T) {
	payload := []byte("mirror-fallback-ok")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/slow":
			<-r.Context().Done()
		case "/fast":
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	coreDir := t.TempDir()
	var updated []string
	mgr := NewManager(Options{
		CoreDir:    coreDir,
		HTTPClient: netguard.NewSafeHTTPClient(netguard.Options{AllowLoopbackForTest: true, Timeout: 10 * time.Second}),
		Timeout:    10 * time.Second,
		Specs: []AssetSpec{
			{
				Name:     "geoip",
				FileName: "geoip.metadb",
				URLs:     []string{srv.URL + "/slow", srv.URL + "/fast"},
			},
		},
		OnUpdated: func(name string) {
			updated = append(updated, name)
		},
	})

	if DefaultMirrorTimeout != 20*time.Second {
		t.Fatalf("DefaultMirrorTimeout = %v, want 20s", DefaultMirrorTimeout)
	}
	if got := mgr.mirrorAttemptTimeout(1); got != 0 {
		t.Fatalf("expected no extra mirror cap for single URL, got %v", got)
	}
	if got := mgr.mirrorAttemptTimeout(2); got != 10*time.Second {
		t.Fatalf("expected mirrorTimeout capped by shorter Options.Timeout (10s), got %v", got)
	}
	// Tighten mirrorTimeout for a fast test.
	mgr.mirrorTimeout = 80 * time.Millisecond

	start := time.Now()
	if err := mgr.Sync(context.Background(), nil); err != nil {
		t.Fatalf("Sync with slow primary mirror failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("mirror fallback took too long: %v", elapsed)
	}
	if len(updated) != 1 || updated[0] != "geoip" {
		t.Fatalf("expected OnUpdated([geoip]), got %v", updated)
	}
	got, err := os.ReadFile(filepath.Join(coreDir, "geoip.metadb"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("payload mismatch: err=%v got=%q", err, string(got))
	}
}

func TestAssetsPerMirrorValidatorsAndPreserveSHAOnError(t *testing.T) {
	payloadA := []byte("mirror-a-payload")
	payloadB := []byte("mirror-b-payload")
	var mu sync.Mutex
	failA := false
	failB := false
	var mirrorBGotINM, mirrorBGotIMS string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		curFailA := failA
		curFailB := failB
		mu.Unlock()
		switch r.URL.Path {
		case "/a/geoip.metadb":
			if curFailA {
				http.Error(w, "down", http.StatusBadGateway)
				return
			}
			w.Header().Set("ETag", `"etag-from-a"`)
			w.Header().Set("Last-Modified", "Mon, 01 Dec 2026 00:00:00 GMT")
			_, _ = w.Write(payloadA)
		case "/b/geoip.metadb":
			if curFailB {
				http.Error(w, "down", http.StatusBadGateway)
				return
			}
			mu.Lock()
			mirrorBGotINM = r.Header.Get("If-None-Match")
			mirrorBGotIMS = r.Header.Get("If-Modified-Since")
			mu.Unlock()
			w.Header().Set("ETag", `"etag-from-b"`)
			_, _ = w.Write(payloadB)
		}
	}))
	defer srv.Close()

	mgr := NewManager(Options{
		CoreDir:    t.TempDir(),
		HTTPClient: netguard.NewSafeHTTPClient(netguard.Options{AllowLoopbackForTest: true, Timeout: 5 * time.Second}),
		Specs: []AssetSpec{
			{
				Name:     "geoip",
				FileName: "geoip.metadb",
				URLs:     []string{srv.URL + "/a/geoip.metadb", srv.URL + "/b/geoip.metadb"},
			},
		},
	})

	// Round 1: mirror A succeeds and caches its ETag/Last-Modified.
	if err := mgr.Sync(context.Background(), nil); err != nil {
		t.Fatalf("round 1 Sync: %v", err)
	}

	// Round 2: mirror A fails, fallback to mirror B MUST NOT send mirror A's validators.
	mu.Lock()
	failA = true
	mu.Unlock()
	if err := mgr.Sync(context.Background(), nil); err != nil {
		t.Fatalf("round 2 Sync: %v", err)
	}
	mu.Lock()
	inm, ims := mirrorBGotINM, mirrorBGotIMS
	mu.Unlock()
	if inm != "" || ims != "" {
		t.Fatalf("mirror B leaked mirror A validators: If-None-Match=%q If-Modified-Since=%q", inm, ims)
	}
	wantSHA := sha256Hex(payloadB)
	if st := mgr.Status(); len(st) != 1 || st[0].SHA256 != wantSHA {
		t.Fatalf("expected SHA256 %q after mirror B sync, got %+v", wantSHA, st)
	}

	// Round 3: both mirrors fail; existing file remains on disk so SHA256 must be preserved.
	mu.Lock()
	failB = true
	mu.Unlock()
	if err := mgr.Sync(context.Background(), nil); err == nil {
		t.Fatal("expected Sync error when all mirrors fail")
	}
	st := mgr.Status()
	if len(st) != 1 || !st[0].Exists || st[0].State != StateError || st[0].SHA256 != wantSHA {
		t.Fatalf("expected preserved SHA256 %q on StateError with existing file, got %+v", wantSHA, st)
	}
}

func TestAssetsRenameRetryAndPruneStaleTempFiles(t *testing.T) {
	transientErr := errors.New("sharing violation")
	var attempts int
	err := renameWithRetryImpl(
		func(_, _ string) error {
			attempts++
			if attempts < 3 {
				return transientErr
			}
			return nil
		},
		func(time.Duration) {},
		func(err error) bool { return errors.Is(err, transientErr) },
		"a", "b",
	)
	if err != nil || attempts != 3 {
		t.Fatalf("renameWithRetryImpl got err=%v attempts=%d, want nil/3", err, attempts)
	}

	dir := t.TempDir()
	stale := filepath.Join(dir, ".asset-old.tmp")
	fresh := filepath.Join(dir, ".asset-fresh.tmp")
	keep := filepath.Join(dir, "geoip.metadb")
	for _, p := range []string{stale, fresh, keep} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	oldTime := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(stale, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(keep, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	pruneStaleTempFiles(dir, time.Now().Add(-1*time.Hour))
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale temp file removed, err=%v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("expected fresh temp file preserved, err=%v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("expected non-temp asset preserved, err=%v", err)
	}
}
