package updater

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"starline/internal/netguard"
	"starline/internal/redact"
)

const (
	// DefaultMaxManifestBytes caps signed manifest downloads at 1 MiB.
	DefaultMaxManifestBytes int64 = 1 << 20
	// DefaultMaxAssetBytes caps kernel binary downloads at 128 MiB.
	DefaultMaxAssetBytes int64 = 128 << 20
	// DefaultTimeout is the default HTTP timeout for manifest and asset downloads.
	DefaultTimeout = 60 * time.Second
)

var (
	// ErrVersionMismatch indicates the signed manifest version differs from the requested version.
	ErrVersionMismatch = errors.New("manifest version does not match requested version")
	// ErrAssetNotFound indicates the manifest has no asset matching the configured OS/Arch.
	ErrAssetNotFound = errors.New("no manifest asset matching target os/arch")
	// ErrSizeMismatch indicates the downloaded binary size differs from the signed manifest.
	ErrSizeMismatch = errors.New("downloaded asset size mismatch")
	// ErrSHA256Mismatch indicates the downloaded binary SHA-256 differs from the signed manifest.
	ErrSHA256Mismatch = errors.New("downloaded asset sha256 mismatch")
	// ErrNoBackup indicates no *.bak executable exists for Rollback.
	ErrNoBackup = errors.New("no backup executable available for rollback")
	// ErrDowngradeRejected indicates the requested or signed manifest version is older than MinVersion.
	ErrDowngradeRejected = errors.New("version downgrade rejected")
)

const (
	renameRetryAttempts = 6
	renameRetryDelay    = 50 * time.Millisecond
)

// Options configures a kernel Updater.
type Options struct {
	ManifestURL      string                                            // Fixed manifest URL (callers can only supply version, never URLs)
	PublicKey        ed25519.PublicKey                                 // Trusted Ed25519 public key for manifest verification
	TargetPath       string                                            // Current kernel binary path to replace atomically
	StagingDir       string                                            // Optional staging directory; defaults to <dir(TargetPath)>/.staging
	MinVersion       string                                            // Optional minimum allowed semver version to block signed downgrade replay
	OS               string                                            // Target OS; defaults to runtime.GOOS
	Arch             string                                            // Target arch; defaults to runtime.GOARCH
	HTTPClient       *http.Client                                      // Optional; defaults to netguard.NewSafeHTTPClient
	NetGuard         netguard.Options                                  // Options passed to netguard.NewSafeHTTPClient when HTTPClient is nil
	MaxManifestBytes int64                                             // Defaults to DefaultMaxManifestBytes
	MaxAssetBytes    int64                                             // Defaults to DefaultMaxAssetBytes
	Timeout          time.Duration                                     // Defaults to DefaultTimeout
	Preflight        func(ctx context.Context, stagedPath string) error // Optional validation hook (e.g. mihomo -v / -t)
}

// UpgradeResult summarizes a completed kernel binary upgrade.
type UpgradeResult struct {
	Version    string `json:"version"`
	FileName   string `json:"file_name"`
	TargetPath string `json:"target_path"`
	BackupPath string `json:"backup_path,omitempty"`
	SHA256     string `json:"sha256"`
	SizeBytes  int64  `json:"size_bytes"`
}

// Updater performs Ed25519-verified kernel binary upgrades with staging,
// SizeBytes+SHA256 verification, optional preflight, *.bak backup, atomic rename,
// and automatic rollback on failure.
type Updater struct {
	manifestURL      string
	pubKey           ed25519.PublicKey
	targetPath       string
	stagingDir       string
	minVersion       string
	goos             string
	goarch           string
	client           *http.Client
	maxManifestBytes int64
	maxAssetBytes    int64
	preflight        func(ctx context.Context, stagedPath string) error
	renameFn         func(src, dst string) error

	opMu sync.Mutex
}

// New constructs an Updater bound strictly to opts.ManifestURL and opts.PublicKey.
func New(opts Options) (*Updater, error) {
	manifestURL := strings.TrimSpace(opts.ManifestURL)
	if err := validateUpdateURL(manifestURL); err != nil {
		return nil, fmt.Errorf("updater requires a valid https ManifestURL (or loopback http): %w", err)
	}
	if len(opts.PublicKey) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("updater requires a %d-byte ed25519 public key", ed25519.PublicKeySize)
	}
	targetPath := strings.TrimSpace(opts.TargetPath)
	if targetPath == "" {
		return nil, errors.New("updater requires a non-empty TargetPath")
	}
	minVersion := strings.TrimSpace(opts.MinVersion)
	if minVersion != "" {
		if err := ValidateVersion(minVersion); err != nil {
			return nil, fmt.Errorf("invalid MinVersion: %w", err)
		}
	}
	stagingDir := strings.TrimSpace(opts.StagingDir)
	if stagingDir == "" {
		stagingDir = filepath.Join(filepath.Dir(targetPath), ".staging")
	}
	goos := strings.TrimSpace(opts.OS)
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := strings.TrimSpace(opts.Arch)
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	maxManifest := opts.MaxManifestBytes
	if maxManifest <= 0 {
		maxManifest = DefaultMaxManifestBytes
	}
	maxAsset := opts.MaxAssetBytes
	if maxAsset <= 0 {
		maxAsset = DefaultMaxAssetBytes
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	client := opts.HTTPClient
	if client == nil {
		ng := opts.NetGuard
		if ng.Timeout <= 0 {
			ng.Timeout = timeout
		}
		client = netguard.NewSafeHTTPClient(ng)
	}

	pubCopy := make(ed25519.PublicKey, ed25519.PublicKeySize)
	copy(pubCopy, opts.PublicKey)

	return &Updater{
		manifestURL:      manifestURL,
		pubKey:           pubCopy,
		targetPath:       targetPath,
		stagingDir:       stagingDir,
		minVersion:       minVersion,
		goos:             goos,
		goarch:           goarch,
		client:           client,
		maxManifestBytes: maxManifest,
		maxAssetBytes:    maxAsset,
		preflight:        opts.Preflight,
	}, nil
}

// TargetPath returns the destination executable path managed by this updater.
func (u *Updater) TargetPath() string {
	return u.targetPath
}

// BackupPath returns the *.bak path used to preserve the previous executable.
func (u *Updater) BackupPath() string {
	return u.targetPath + ".bak"
}

// FetchManifest downloads and strictly verifies the signed manifest from the fixed ManifestURL.
func (u *Updater) FetchManifest(ctx context.Context) (Manifest, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.manifestURL, nil)
	if err != nil {
		return Manifest{}, fmt.Errorf("build manifest request: %s", redact.Text(err.Error()))
	}
	resp, err := u.client.Do(req)
	if err != nil {
		return Manifest{}, fmt.Errorf("fetch manifest: %s", redact.Text(err.Error()))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return Manifest{}, fmt.Errorf("fetch manifest returned HTTP %d", resp.StatusCode)
	}
	body, err := netguard.ReadLimited(resp.Body, u.maxManifestBytes)
	if err != nil {
		return Manifest{}, fmt.Errorf("read manifest: %w", err)
	}
	var sm SignedManifest
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&sm); err != nil {
		return Manifest{}, fmt.Errorf("%w: decode signed manifest envelope: %v", ErrInvalidManifest, err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return Manifest{}, fmt.Errorf("%w: trailing data after signed manifest envelope", ErrInvalidManifest)
	}
	return VerifyManifest(u.pubKey, sm)
}

// Upgrade downloads, verifies, preflights, backs up, and atomically installs the requested version.
// Callers may pass only a target version string; URLs and filesystem paths are forbidden.
func (u *Updater) Upgrade(ctx context.Context, version string) (UpgradeResult, error) {
	if err := ValidateVersion(version); err != nil {
		return UpgradeResult{}, err
	}
	wantVersion := strings.TrimSpace(version)
	if u.minVersion != "" {
		if cmp, ok := compareSemver(wantVersion, u.minVersion); ok && cmp < 0 {
			return UpgradeResult{}, fmt.Errorf("%w: requested %q < min %q", ErrDowngradeRejected, wantVersion, u.minVersion)
		}
	}

	u.opMu.Lock()
	defer u.opMu.Unlock()

	manifest, err := u.FetchManifest(ctx)
	if err != nil {
		return UpgradeResult{}, err
	}
	if manifest.Version != wantVersion {
		return UpgradeResult{}, fmt.Errorf("%w: requested %q, manifest has %q", ErrVersionMismatch, wantVersion, manifest.Version)
	}
	if u.minVersion != "" {
		if cmp, ok := compareSemver(manifest.Version, u.minVersion); ok && cmp < 0 {
			return UpgradeResult{}, fmt.Errorf("%w: manifest %q < min %q", ErrDowngradeRejected, manifest.Version, u.minVersion)
		}
	}

	asset, ok := selectAsset(manifest.Assets, u.goos, u.goarch)
	if !ok {
		return UpgradeResult{}, fmt.Errorf("%w: %s/%s", ErrAssetNotFound, u.goos, u.goarch)
	}
	if asset.SizeBytes > u.maxAssetBytes {
		return UpgradeResult{}, fmt.Errorf("manifest asset exceeds max size (%d > %d)", asset.SizeBytes, u.maxAssetBytes)
	}

	if err := os.MkdirAll(u.stagingDir, 0o700); err != nil {
		return UpgradeResult{}, fmt.Errorf("create staging dir: %w", err)
	}

	stagedPath, actualSHA, actualSize, err := u.downloadAndVerify(ctx, asset)
	if err != nil {
		return UpgradeResult{}, err
	}
	defer func() {
		if stagedPath != "" {
			_ = os.Remove(stagedPath)
		}
	}()

	if runtime.GOOS != "windows" {
		if err := os.Chmod(stagedPath, 0o755); err != nil {
			return UpgradeResult{}, fmt.Errorf("chmod staged binary: %w", err)
		}
	}

	if u.preflight != nil {
		if err := u.preflight(ctx, stagedPath); err != nil {
			return UpgradeResult{}, fmt.Errorf("preflight failed: %s", redact.Text(err.Error()))
		}
	}

	targetDir := filepath.Dir(u.targetPath)
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		return UpgradeResult{}, fmt.Errorf("create target dir: %w", err)
	}

	// Ensure the swap source resides in targetDir so rename is atomic on the same volume.
	swapSrc := stagedPath
	cleanupSwap := false
	if !sameDir(filepath.Dir(stagedPath), targetDir) {
		tmpSwap, err := copyToTempFile(stagedPath, targetDir, ".swap-*")
		if err != nil {
			return UpgradeResult{}, fmt.Errorf("stage sibling swap file: %w", err)
		}
		swapSrc = tmpSwap
		cleanupSwap = true
	}
	defer func() {
		if cleanupSwap && swapSrc != "" {
			_ = os.Remove(swapSrc)
		}
	}()

	backupPath := u.BackupPath()
	prevBakTmp := ""
	targetExists, err := checkRegularTargetOrMissing(u.targetPath)
	if err != nil {
		return UpgradeResult{}, fmt.Errorf("inspect target executable: %w", err)
	}

	if targetExists {
		bakExists, bakErr := checkRegularTargetOrMissing(backupPath)
		if bakErr != nil {
			return UpgradeResult{}, fmt.Errorf("inspect backup executable: %w", bakErr)
		}
		if bakExists {
			prevBakTmp = backupPath + ".prev"
			_ = os.Remove(prevBakTmp)
			if err := u.rename(backupPath, prevBakTmp); err != nil {
				return UpgradeResult{}, fmt.Errorf("preserve previous backup: %w", err)
			}
		}
		if err := u.rename(u.targetPath, backupPath); err != nil {
			var restoreErr error
			if prevBakTmp != "" {
				restoreErr = u.rename(prevBakTmp, backupPath)
			}
			return UpgradeResult{}, errors.Join(fmt.Errorf("backup current executable: %w", err), wrapIfErr("restore previous backup", restoreErr))
		}
	}

	if err := u.rename(swapSrc, u.targetPath); err != nil {
		var rbErrs []error
		if targetExists {
			if rerr := u.rename(backupPath, u.targetPath); rerr != nil {
				rbErrs = append(rbErrs, fmt.Errorf("rollback target from backup: %w", rerr))
			}
			if prevBakTmp != "" {
				if rerr := u.rename(prevBakTmp, backupPath); rerr != nil {
					rbErrs = append(rbErrs, fmt.Errorf("restore previous backup: %w", rerr))
				}
			}
		}
		return UpgradeResult{}, errors.Join(fmt.Errorf("atomic replace executable: %w", err), errors.Join(rbErrs...))
	}
	cleanupSwap = false
	if swapSrc == stagedPath {
		stagedPath = ""
	}

	// Post-swap integrity check; automatically restore *.bak on mismatch and surface rollback errors.
	if err := verifyFileDigest(u.targetPath, actualSize, actualSHA); err != nil {
		var rbErrs []error
		if targetExists {
			if rmErr := os.Remove(u.targetPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				rbErrs = append(rbErrs, fmt.Errorf("remove corrupt target: %w", rmErr))
			}
			if rerr := u.rename(backupPath, u.targetPath); rerr != nil {
				rbErrs = append(rbErrs, fmt.Errorf("rollback target from backup: %w", rerr))
			}
			if prevBakTmp != "" {
				if rerr := u.rename(prevBakTmp, backupPath); rerr != nil {
					rbErrs = append(rbErrs, fmt.Errorf("restore previous backup: %w", rerr))
				}
			}
		}
		if len(rbErrs) > 0 {
			return UpgradeResult{}, errors.Join(fmt.Errorf("post-install verification failed (rollback incomplete): %w", err), errors.Join(rbErrs...))
		}
		return UpgradeResult{}, fmt.Errorf("post-install verification failed (rolled back): %w", err)
	}

	if prevBakTmp != "" {
		_ = os.Remove(prevBakTmp)
	}

	res := UpgradeResult{
		Version:    manifest.Version,
		FileName:   asset.FileName,
		TargetPath: u.targetPath,
		SHA256:     actualSHA,
		SizeBytes:  actualSize,
	}
	if targetExists {
		res.BackupPath = backupPath
	}
	return res, nil
}

// Rollback restores TargetPath from TargetPath+".bak" atomically.
func (u *Updater) Rollback() error {
	u.opMu.Lock()
	defer u.opMu.Unlock()

	backupPath := u.BackupPath()
	bakExists, err := checkRegularTargetOrMissing(backupPath)
	if err != nil {
		return fmt.Errorf("inspect backup executable: %w", err)
	}
	if !bakExists {
		return ErrNoBackup
	}

	targetExists, err := checkRegularTargetOrMissing(u.targetPath)
	if err != nil {
		return fmt.Errorf("inspect target executable: %w", err)
	}
	failedTmp := ""
	if targetExists {
		failedTmp = u.targetPath + ".rollback-tmp"
		_ = os.Remove(failedTmp)
		if err := u.rename(u.targetPath, failedTmp); err != nil {
			return fmt.Errorf("move current executable aside: %w", err)
		}
	}

	if err := u.rename(backupPath, u.targetPath); err != nil {
		var restoreErr error
		if failedTmp != "" {
			restoreErr = u.rename(failedTmp, u.targetPath)
		}
		return errors.Join(fmt.Errorf("restore backup executable: %w", err), wrapIfErr("restore previous target", restoreErr))
	}

	if failedTmp != "" {
		_ = os.Remove(failedTmp)
	}
	return nil
}

func (u *Updater) rename(src, dst string) error {
	if u.renameFn != nil {
		return u.renameFn(src, dst)
	}
	return renameWithRetry(src, dst, renameRetryAttempts, renameRetryDelay)
}

func renameWithRetry(src, dst string, attempts int, delay time.Duration) error {
	if attempts <= 0 {
		attempts = 1
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		lastErr = os.Rename(src, dst)
		if lastErr == nil {
			return nil
		}
		if i < attempts-1 {
			time.Sleep(delay)
		}
	}
	return lastErr
}

func wrapIfErr(label string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", label, err)
}

func (u *Updater) downloadAndVerify(ctx context.Context, asset ManifestAsset) (string, string, int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.URL, nil)
	if err != nil {
		return "", "", 0, fmt.Errorf("build asset request: %s", redact.Text(err.Error()))
	}
	resp, err := u.client.Do(req)
	if err != nil {
		return "", "", 0, fmt.Errorf("download asset: %s", redact.Text(err.Error()))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", "", 0, fmt.Errorf("download asset returned HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > 0 && resp.ContentLength != asset.SizeBytes {
		return "", "", 0, fmt.Errorf("%w: content-length %d, manifest %d", ErrSizeMismatch, resp.ContentLength, asset.SizeBytes)
	}

	f, err := os.CreateTemp(u.stagingDir, ".staged-*.tmp")
	if err != nil {
		return "", "", 0, fmt.Errorf("create staging file: %w", err)
	}
	stagedPath := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = f.Close()
			_ = os.Remove(stagedPath)
		}
	}()

	hasher := sha256.New()
	limited := io.LimitReader(resp.Body, asset.SizeBytes+1)
	written, err := io.Copy(io.MultiWriter(f, hasher), limited)
	if err != nil {
		return "", "", 0, fmt.Errorf("stream asset: %w", err)
	}
	if err := f.Sync(); err != nil {
		return "", "", 0, fmt.Errorf("sync staging file: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", "", 0, fmt.Errorf("close staging file: %w", err)
	}
	if written != asset.SizeBytes {
		return "", "", 0, fmt.Errorf("%w: downloaded %d bytes, manifest expects %d", ErrSizeMismatch, written, asset.SizeBytes)
	}

	actualSHA := hex.EncodeToString(hasher.Sum(nil))
	expectedSHA := strings.ToLower(strings.TrimSpace(asset.SHA256))
	if subtle.ConstantTimeCompare([]byte(actualSHA), []byte(expectedSHA)) != 1 {
		return "", "", 0, fmt.Errorf("%w: got %s, expected %s", ErrSHA256Mismatch, actualSHA, expectedSHA)
	}

	cleanup = false
	return stagedPath, actualSHA, written, nil
}

func selectAsset(assets []ManifestAsset, goos, goarch string) (ManifestAsset, bool) {
	for _, a := range assets {
		if strings.EqualFold(strings.TrimSpace(a.OS), goos) && strings.EqualFold(strings.TrimSpace(a.Arch), goarch) {
			return a, true
		}
	}
	return ManifestAsset{}, false
}

func isRegularFile(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode().IsRegular()
}

func checkRegularTargetOrMissing(path string) (bool, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if !fi.Mode().IsRegular() {
		return false, fmt.Errorf("%q is not a regular file (symlink/dir rejected)", path)
	}
	return true, nil
}

func sameDir(a, b string) bool {
	aa, errA := filepath.Abs(a)
	bb, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(aa, bb)
	}
	return aa == bb
}

func copyToTempFile(srcPath, dstDir, pattern string) (string, error) {
	src, err := os.Open(srcPath)
	if err != nil {
		return "", err
	}
	defer src.Close()

	dst, err := os.CreateTemp(dstDir, pattern)
	if err != nil {
		return "", err
	}
	dstPath := dst.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = dst.Close()
			_ = os.Remove(dstPath)
		}
	}()

	if _, err := io.Copy(dst, src); err != nil {
		return "", err
	}
	if err := dst.Sync(); err != nil {
		return "", err
	}
	if err := dst.Close(); err != nil {
		return "", err
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(dstPath, 0o755)
	}
	cleanup = false
	return dstPath, nil
}

func verifyFileDigest(path string, expectedSize int64, expectedSHA string) error {
	if !isRegularFile(path) {
		return fmt.Errorf("%q is not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if fi.Size() != expectedSize {
		return fmt.Errorf("%w: installed %d bytes, expected %d", ErrSizeMismatch, fi.Size(), expectedSize)
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(got), []byte(expectedSHA)) != 1 {
		return fmt.Errorf("%w: installed %s, expected %s", ErrSHA256Mismatch, got, expectedSHA)
	}
	return nil
}

type semverParts struct {
	core   [3]uint64
	preRel []string
}

func parseAllDigits(s string) (uint64, bool) {
	if s == "" {
		return 0, false
	}
	var n uint64
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		d := uint64(c - '0')
		if n > (^uint64(0)-d)/10 {
			return 0, false
		}
		n = n*10 + d
	}
	return n, true
}

func parseSemverParts(v string) (semverParts, bool) {
	s := strings.TrimSpace(v)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "v"), "V")
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	var pre []string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		rawPre := s[idx+1:]
		if rawPre == "" {
			return semverParts{}, false
		}
		pre = strings.Split(rawPre, ".")
		for _, id := range pre {
			if id == "" {
				return semverParts{}, false
			}
		}
		s = s[:idx]
	}
	segs := strings.Split(s, ".")
	if len(segs) != 3 {
		return semverParts{}, false
	}
	var out semverParts
	out.preRel = pre
	for i := 0; i < 3; i++ {
		n, ok := parseAllDigits(segs[i])
		if !ok {
			return semverParts{}, false
		}
		out.core[i] = n
	}
	return out, true
}

func isASCIIAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func compareNumericString(a, b string) int {
	na := strings.TrimLeft(a, "0")
	nb := strings.TrimLeft(b, "0")
	if na == "" {
		na = "0"
	}
	if nb == "" {
		nb = "0"
	}
	if len(na) != len(nb) {
		if len(na) < len(nb) {
			return -1
		}
		return 1
	}
	if na < nb {
		return -1
	}
	if na > nb {
		return 1
	}
	return 0
}

func compareSemver(a, b string) (int, bool) {
	pa, okA := parseSemverParts(a)
	pb, okB := parseSemverParts(b)
	if !okA || !okB {
		return 0, false
	}
	for i := 0; i < 3; i++ {
		if pa.core[i] != pb.core[i] {
			if pa.core[i] < pb.core[i] {
				return -1, true
			}
			return 1, true
		}
	}
	if len(pa.preRel) == 0 && len(pb.preRel) == 0 {
		return 0, true
	}
	if len(pa.preRel) == 0 {
		return 1, true
	}
	if len(pb.preRel) == 0 {
		return -1, true
	}
	minLen := len(pa.preRel)
	if len(pb.preRel) < minLen {
		minLen = len(pb.preRel)
	}
	for i := 0; i < minLen; i++ {
		ia, ib := pa.preRel[i], pb.preRel[i]
		if ia == ib {
			continue
		}
		aNum, bNum := isASCIIAllDigits(ia), isASCIIAllDigits(ib)
		switch {
		case aNum && bNum:
			if cmp := compareNumericString(ia, ib); cmp != 0 {
				return cmp, true
			}
		case aNum && !bNum:
			return -1, true
		case !aNum && bNum:
			return 1, true
		default:
			if ia < ib {
				return -1, true
			}
			return 1, true
		}
	}
	if len(pa.preRel) < len(pb.preRel) {
		return -1, true
	}
	if len(pa.preRel) > len(pb.preRel) {
		return 1, true
	}
	return 0, true
}
