package updater

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"starline/internal/netguard"
)

func testKeyPair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	return pub, priv
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestSignAndVerifyManifest(t *testing.T) {
	pub, priv := testKeyPair(t)
	otherPub, _ := testKeyPair(t)
	payload := []byte("fake-mihomo-binary-v1.2.3")

	m := Manifest{
		Version:     "v1.2.3",
		PublishedAt: "2026-12-24T00:00:00Z",
		Assets: []ManifestAsset{
			{
				OS:        runtime.GOOS,
				Arch:      runtime.GOARCH,
				FileName:  "mihomo.exe",
				URL:       "https://downloads.example.invalid/mihomo-v1.2.3.exe",
				SHA256:    sha256Hex(payload),
				SizeBytes: int64(len(payload)),
			},
		},
	}

	sm, err := SignManifest(priv, m)
	if err != nil {
		t.Fatalf("SignManifest: %v", err)
	}

	got, err := VerifyManifest(pub, sm)
	if err != nil {
		t.Fatalf("VerifyManifest: %v", err)
	}
	if got.Version != m.Version || len(got.Assets) != 1 || got.Assets[0].SHA256 != m.Assets[0].SHA256 {
		t.Fatalf("verified manifest mismatch: %+v", got)
	}

	// Wrong public key rejected.
	if _, err := VerifyManifest(otherPub, sm); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for wrong key, got %v", err)
	}

	// Tampered manifest bytes rejected.
	tampered := sm
	tampered.Manifest = json.RawMessage(bytes.Replace(sm.Manifest, []byte("v1.2.3"), []byte("v1.2.4"), 1))
	if _, err := VerifyManifest(pub, tampered); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for tampered manifest, got %v", err)
	}

	// Tampered signature byte rejected.
	sigBytes, _ := base64.StdEncoding.DecodeString(sm.Signature)
	sigBytes[0] ^= 0xff
	tamperedSig := sm
	tamperedSig.Signature = base64.StdEncoding.EncodeToString(sigBytes)
	if _, err := VerifyManifest(pub, tamperedSig); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for tampered signature, got %v", err)
	}

	// Forged path-traversal filename rejected even if validly signed.
	badAsset := m
	badAsset.Assets = []ManifestAsset{
		{
			OS:        runtime.GOOS,
			Arch:      runtime.GOARCH,
			FileName:  `..\evil.exe`,
			URL:       "https://downloads.example.invalid/evil.exe",
			SHA256:    sha256Hex(payload),
			SizeBytes: int64(len(payload)),
		},
	}
	if _, err := SignManifest(priv, badAsset); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest for traversal filename, got %v", err)
	}
}

func TestValidateVersionRejectsUnsafeInputs(t *testing.T) {
	valid := []string{"1.19.35", "v1.19.35", "v2.0.0-alpha.1", "1.0.0+build.42", "V1.2.3-alpha.01+build.42", " 1.2.3 "}
	for _, v := range valid {
		if err := ValidateVersion(v); err != nil {
			t.Fatalf("expected valid version %q, got error %v", v, err)
		}
	}
	invalid := []string{
		"",
		"../1.0.0",
		"https://evil.invalid/mihomo.exe",
		"C:\\mihomo.exe",
		"1.0.0;calc",
		"1.0.0\n",
		"latest",
		"v1",
		"1.2",
		"1.2.3.",
		"1.2.3-alpha.",
		"01.2.3",
		"18446744073709551616.2.3",
		"1.2.3+" + strings.Repeat("a", 59),
	}
	for _, v := range invalid {
		if err := ValidateVersion(v); !errors.Is(err, ErrInvalidVersion) {
			t.Fatalf("expected ErrInvalidVersion for %q, got %v", v, err)
		}
	}
}

func newTestUpdaterServer(
	t *testing.T,
	priv ed25519.PrivateKey,
	version string,
	assetBody []byte,
	servedBody []byte,
	tamperManifest bool,
) (*httptest.Server, string) {
	t.Helper()
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/mihomo.bin", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(servedBody)
	})
	mux.HandleFunc("/manifest.json", func(w http.ResponseWriter, r *http.Request) {
		m := Manifest{
			Version:     version,
			PublishedAt: "2026-12-24T00:00:00Z",
			Assets: []ManifestAsset{
				{
					OS:        runtime.GOOS,
					Arch:      runtime.GOARCH,
					FileName:  "mihomo.exe",
					URL:       srv.URL + "/mihomo.bin",
					SHA256:    sha256Hex(assetBody),
					SizeBytes: int64(len(assetBody)),
				},
			},
		}
		sm, err := SignManifest(priv, m)
		if err != nil {
			t.Fatalf("SignManifest: %v", err)
		}
		if tamperManifest {
			sm.Manifest = json.RawMessage(bytes.Replace(sm.Manifest, []byte(version), []byte("v9.9.9"), 1))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(sm)
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, srv.URL + "/manifest.json"
}

func TestUpdaterUpgradeSuccessAndRollback(t *testing.T) {
	pub, priv := testKeyPair(t)
	oldBin := []byte("old-kernel-v1.18.0")
	newBin := []byte("new-kernel-v1.19.35")

	_, manifestURL := newTestUpdaterServer(t, priv, "v1.19.35", newBin, newBin, false)

	dir := t.TempDir()
	target := filepath.Join(dir, "core", "mihomo.exe")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, oldBin, 0o755); err != nil {
		t.Fatal(err)
	}

	preflightCalled := false
	u, err := New(Options{
		ManifestURL: manifestURL,
		PublicKey:   pub,
		TargetPath:  target,
		NetGuard:    netguard.Options{AllowLoopbackForTest: true},
		Preflight: func(ctx context.Context, stagedPath string) error {
			preflightCalled = true
			got, err := os.ReadFile(stagedPath)
			if err != nil {
				return err
			}
			if !bytes.Equal(got, newBin) {
				return errors.New("staged content mismatch")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("New updater: %v", err)
	}

	res, err := u.Upgrade(context.Background(), "v1.19.35")
	if err != nil {
		t.Fatalf("Upgrade: %v", err)
	}
	if !preflightCalled {
		t.Fatal("expected preflight hook to be called")
	}
	if res.Version != "v1.19.35" || res.SHA256 != sha256Hex(newBin) || res.SizeBytes != int64(len(newBin)) {
		t.Fatalf("unexpected upgrade result: %+v", res)
	}
	if res.BackupPath != target+".bak" {
		t.Fatalf("expected backup path %s, got %s", target+".bak", res.BackupPath)
	}

	gotNew, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(gotNew, newBin) {
		t.Fatalf("target binary mismatch after upgrade: err=%v got=%q", err, gotNew)
	}
	gotBak, err := os.ReadFile(target + ".bak")
	if err != nil || !bytes.Equal(gotBak, oldBin) {
		t.Fatalf("backup binary mismatch after upgrade: err=%v got=%q", err, gotBak)
	}

	// Rollback restores *.bak.
	if err := u.Rollback(); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	restored, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(restored, oldBin) {
		t.Fatalf("target binary mismatch after rollback: err=%v got=%q", err, restored)
	}
	// Second rollback fails cleanly with ErrNoBackup.
	if err := u.Rollback(); !errors.Is(err, ErrNoBackup) {
		t.Fatalf("expected ErrNoBackup on second rollback, got %v", err)
	}
}

func TestUpdaterRejectsTamperedSignature(t *testing.T) {
	pub, priv := testKeyPair(t)
	oldBin := []byte("old-kernel")
	newBin := []byte("new-kernel")
	_, manifestURL := newTestUpdaterServer(t, priv, "v1.19.35", newBin, newBin, true)

	target := filepath.Join(t.TempDir(), "mihomo.exe")
	if err := os.WriteFile(target, oldBin, 0o755); err != nil {
		t.Fatal(err)
	}

	u, err := New(Options{
		ManifestURL: manifestURL,
		PublicKey:   pub,
		TargetPath:  target,
		NetGuard:    netguard.Options{AllowLoopbackForTest: true},
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = u.Upgrade(context.Background(), "v1.19.35")
	if !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}
	got, _ := os.ReadFile(target)
	if !bytes.Equal(got, oldBin) {
		t.Fatal("original executable was modified after tampered signature")
	}
}

func TestUpdaterRejectsSHA256Mismatch(t *testing.T) {
	pub, priv := testKeyPair(t)
	oldBin := []byte("old-kernel")
	goodBin := []byte("good-new-kernel-123")
	badBin := []byte("evil-new-kernel-123") // same length, different SHA-256

	_, manifestURL := newTestUpdaterServer(t, priv, "v1.19.35", goodBin, badBin, false)

	target := filepath.Join(t.TempDir(), "mihomo.exe")
	if err := os.WriteFile(target, oldBin, 0o755); err != nil {
		t.Fatal(err)
	}

	u, err := New(Options{
		ManifestURL: manifestURL,
		PublicKey:   pub,
		TargetPath:  target,
		NetGuard:    netguard.Options{AllowLoopbackForTest: true},
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = u.Upgrade(context.Background(), "v1.19.35")
	if !errors.Is(err, ErrSHA256Mismatch) {
		t.Fatalf("expected ErrSHA256Mismatch, got %v", err)
	}
	got, _ := os.ReadFile(target)
	if !bytes.Equal(got, oldBin) {
		t.Fatal("original executable was modified after SHA256 mismatch")
	}
	if _, err := os.Stat(target + ".bak"); !os.IsNotExist(err) {
		t.Fatal("unexpected .bak file created on SHA256 mismatch")
	}
}

func TestUpdaterRejectsSizeMismatch(t *testing.T) {
	pub, priv := testKeyPair(t)
	oldBin := []byte("old-kernel")
	goodBin := []byte("good-new-kernel")
	shortBin := []byte("short")

	_, manifestURL := newTestUpdaterServer(t, priv, "v1.19.35", goodBin, shortBin, false)

	target := filepath.Join(t.TempDir(), "mihomo.exe")
	if err := os.WriteFile(target, oldBin, 0o755); err != nil {
		t.Fatal(err)
	}

	u, err := New(Options{
		ManifestURL: manifestURL,
		PublicKey:   pub,
		TargetPath:  target,
		NetGuard:    netguard.Options{AllowLoopbackForTest: true},
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = u.Upgrade(context.Background(), "v1.19.35")
	if !errors.Is(err, ErrSizeMismatch) {
		t.Fatalf("expected ErrSizeMismatch, got %v", err)
	}
	got, _ := os.ReadFile(target)
	if !bytes.Equal(got, oldBin) {
		t.Fatal("original executable was modified after size mismatch")
	}
}

func TestUpdaterPreflightFailurePreservesOriginal(t *testing.T) {
	pub, priv := testKeyPair(t)
	oldBin := []byte("old-kernel-safe")
	newBin := []byte("new-kernel-broken")
	_, manifestURL := newTestUpdaterServer(t, priv, "v1.19.35", newBin, newBin, false)

	dir := t.TempDir()
	target := filepath.Join(dir, "mihomo.exe")
	if err := os.WriteFile(target, oldBin, 0o755); err != nil {
		t.Fatal(err)
	}

	u, err := New(Options{
		ManifestURL: manifestURL,
		PublicKey:   pub,
		TargetPath:  target,
		NetGuard:    netguard.Options{AllowLoopbackForTest: true},
		Preflight: func(ctx context.Context, stagedPath string) error {
			return errors.New("mihomo -v exit status 1")
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = u.Upgrade(context.Background(), "v1.19.35")
	if err == nil || !strings.Contains(err.Error(), "preflight failed") {
		t.Fatalf("expected preflight failure, got %v", err)
	}
	got, _ := os.ReadFile(target)
	if !bytes.Equal(got, oldBin) {
		t.Fatal("original executable was modified after preflight failure")
	}
	entries, _ := os.ReadDir(filepath.Join(dir, ".staging"))
	if len(entries) != 0 {
		t.Fatalf("expected staging dir to be cleaned up, got %d files", len(entries))
	}
}

func TestUpdaterBlocksLoopbackByDefault(t *testing.T) {
	pub, priv := testKeyPair(t)
	bin := []byte("new-kernel")
	_, manifestURL := newTestUpdaterServer(t, priv, "v1.19.35", bin, bin, false)

	target := filepath.Join(t.TempDir(), "mihomo.exe")
	u, err := New(Options{
		ManifestURL: manifestURL,
		PublicKey:   pub,
		TargetPath:  target,
		// AllowLoopbackForTest is false by default -> netguard blocks loopback!
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Upgrade(context.Background(), "v1.19.35"); err == nil {
		t.Fatal("expected netguard to block loopback manifest URL by default")
	}
}

func TestUpdaterRejectsRemotePlaintextHTTP(t *testing.T) {
	pub, _ := testKeyPair(t)
	target := filepath.Join(t.TempDir(), "mihomo.exe")
	if _, err := New(Options{
		ManifestURL: "http://downloads.example.invalid/manifest.json",
		PublicKey:   pub,
		TargetPath:  target,
	}); err == nil {
		t.Fatal("expected New to reject remote plaintext http ManifestURL")
	}

	err := ValidateManifest(Manifest{
		Version: "v1.0.0",
		Assets: []ManifestAsset{
			{
				OS:        runtime.GOOS,
				Arch:      runtime.GOARCH,
				FileName:  "mihomo.exe",
				URL:       "http://downloads.example.invalid/mihomo.exe",
				SHA256:    strings.Repeat("a", 64),
				SizeBytes: 123,
			},
		},
	})
	if err == nil {
		t.Fatal("expected ValidateManifest to reject remote plaintext http asset URL")
	}
}

func TestUpdaterMinVersionRejectsDowngrade(t *testing.T) {
	pub, priv := testKeyPair(t)
	payload := []byte("old-binary")
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			m := Manifest{
				Version: "v1.1.0",
				Assets: []ManifestAsset{{
					OS:        runtime.GOOS,
					Arch:      runtime.GOARCH,
					FileName:  "mihomo",
					URL:       srv.URL + "/bin",
					SHA256:    sha256Hex(payload),
					SizeBytes: int64(len(payload)),
				}},
			}
			sm, err := SignManifest(priv, m)
			if err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			_ = json.NewEncoder(w).Encode(sm)
		default:
			_, _ = w.Write(payload)
		}
	}))
	defer srv.Close()

	u, err := New(Options{
		ManifestURL: srv.URL + "/manifest.json",
		PublicKey:   pub,
		TargetPath:  filepath.Join(t.TempDir(), "mihomo"),
		MinVersion:  "v1.2.0",
		NetGuard:    netguard.Options{AllowLoopbackForTest: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Upgrade(context.Background(), "v1.1.0"); !errors.Is(err, ErrDowngradeRejected) {
		t.Fatalf("expected ErrDowngradeRejected, got %v", err)
	}
}

func TestMinimumVersionMustBeComparable(t *testing.T) {
	pub, _ := testKeyPair(t)
	opts := Options{
		ManifestURL: "https://example.invalid/manifest.json",
		PublicKey:   pub,
		TargetPath:  filepath.Join(t.TempDir(), "mihomo"),
	}
	for _, invalid := range []string{"18446744073709551616.0.0", "1.2.3-rc.", "v1.2", "1.2.3\n", " "} {
		opts.MinVersion = invalid
		if _, err := New(opts); !errors.Is(err, ErrInvalidVersion) {
			t.Errorf("minimum %q: got %v, want ErrInvalidVersion", invalid, err)
		}
	}
}

func TestUpgradeRequiresExactSignedVersionAfterMinimumCheck(t *testing.T) {
	pub, priv := testKeyPair(t)
	payload := []byte("new")
	_, url := newTestUpdaterServer(t, priv, "v1.2.3+build.1", payload, payload, false)
	u, err := New(Options{
		ManifestURL: url,
		PublicKey:   pub,
		TargetPath:  filepath.Join(t.TempDir(), "mihomo"),
		MinVersion:  "1.2.3",
		NetGuard:    netguard.Options{AllowLoopbackForTest: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		version string
		want    error
	}{
		{"1.2.3-rc.01", ErrDowngradeRejected},
		{"1.2.18446744073709551616", ErrInvalidVersion},
		{"1.2.3+build.1", ErrVersionMismatch},
		{"v1.2.3+build.2", ErrVersionMismatch},
	} {
		if _, err := u.Upgrade(context.Background(), tc.version); !errors.Is(err, tc.want) {
			t.Errorf("upgrade %q: got %v, want %v", tc.version, err, tc.want)
		}
	}
}

func TestUpdaterRejectsSymlinkTargetAndBackup(t *testing.T) {
	pub, priv := testKeyPair(t)
	payload := []byte("binary-v2")
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			m := Manifest{
				Version: "v2.0.0",
				Assets: []ManifestAsset{{
					OS:        runtime.GOOS,
					Arch:      runtime.GOARCH,
					FileName:  "mihomo",
					URL:       srv.URL + "/bin",
					SHA256:    sha256Hex(payload),
					SizeBytes: int64(len(payload)),
				}},
			}
			sm, err := SignManifest(priv, m)
			if err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			_ = json.NewEncoder(w).Encode(sm)
		default:
			_, _ = w.Write(payload)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	realBin := filepath.Join(dir, "real")
	if err := os.WriteFile(realBin, []byte("v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	symTarget := filepath.Join(dir, "mihomo")
	if err := os.Symlink(realBin, symTarget); err != nil {
		t.Skipf("symlink creation not permitted: %v", err)
	}

	u, err := New(Options{
		ManifestURL: srv.URL + "/manifest.json",
		PublicKey:   pub,
		TargetPath:  symTarget,
		NetGuard:    netguard.Options{AllowLoopbackForTest: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Upgrade(context.Background(), "v2.0.0"); err == nil {
		t.Fatal("expected Upgrade to reject symlink target")
	}

	// Symlink backup must be rejected by Rollback().
	regularTarget := filepath.Join(dir, "regular")
	if err := os.WriteFile(regularTarget, []byte("v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realBin, regularTarget+".bak"); err != nil {
		t.Fatal(err)
	}
	u2, err := New(Options{
		ManifestURL: srv.URL + "/manifest.json",
		PublicKey:   pub,
		TargetPath:  regularTarget,
		NetGuard:    netguard.Options{AllowLoopbackForTest: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := u2.Rollback(); err == nil {
		t.Fatal("expected Rollback to reject symlink backup")
	}
}

func TestUpdaterSurfacesRollbackRenameError(t *testing.T) {
	pub, priv := testKeyPair(t)
	payload := []byte("binary-v2")
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			m := Manifest{
				Version: "v2.0.0",
				Assets: []ManifestAsset{{
					OS:        runtime.GOOS,
					Arch:      runtime.GOARCH,
					FileName:  "mihomo",
					URL:       srv.URL + "/bin",
					SHA256:    sha256Hex(payload),
					SizeBytes: int64(len(payload)),
				}},
			}
			sm, err := SignManifest(priv, m)
			if err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			_ = json.NewEncoder(w).Encode(sm)
		default:
			_, _ = w.Write(payload)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	target := filepath.Join(dir, "mihomo")
	if err := os.WriteFile(target, []byte("v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	u, err := New(Options{
		ManifestURL: srv.URL + "/manifest.json",
		PublicKey:   pub,
		TargetPath:  target,
		NetGuard:    netguard.Options{AllowLoopbackForTest: true},
	})
	if err != nil {
		t.Fatal(err)
	}

	swapErr := errors.New("swap boom")
	rbErr := errors.New("rollback boom")
	u.renameFn = func(src, dst string) error {
		if src == target && dst == target+".bak" {
			return os.Rename(src, dst)
		}
		if dst == target && src == target+".bak" {
			return rbErr
		}
		if dst == target {
			return swapErr
		}
		return os.Rename(src, dst)
	}

	_, err = u.Upgrade(context.Background(), "v2.0.0")
	if !errors.Is(err, swapErr) || !errors.Is(err, rbErr) {
		t.Fatalf("expected both swap and rollback errors joined, got %v", err)
	}
}
