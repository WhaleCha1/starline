package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	stagedServiceExeName = "starline-svc.exe"
	stagedKernelExeName  = "mihomo.exe"

	// Mildly extended retry window to tolerate AV scanning or freshly stopped exe handles.
	stageRenameAttempts = 12
	stageRenameDelay    = 300 * time.Millisecond
)

var geoAssetNames = []string{
	"geoip.metadb",
	"geosite.dat",
	"GeoLite2-ASN.mmdb",
}

type stagedAssets struct {
	ServiceExe string
	KernelExe  string
	GeoAssets  []string
}

type pendingAssetPair struct {
	pending string
	final   string
}

type pendingStagedAssets struct {
	stagedAssets
	pairs []pendingAssetPair
}

func (p *pendingStagedAssets) cleanup() {
	if p == nil {
		return
	}
	for _, pair := range p.pairs {
		if pair.pending != "" {
			_ = os.Remove(pair.pending)
		}
	}
}

func (p *pendingStagedAssets) promote() error {
	if p == nil {
		return nil
	}
	for i, pair := range p.pairs {
		if err := renameWithRetry(pair.pending, pair.final, stageRenameAttempts, stageRenameDelay); err != nil {
			// Clean up remaining pending files so stale .new artifacts are not left behind.
			for _, rem := range p.pairs[i:] {
				if rem.pending != "" {
					_ = os.Remove(rem.pending)
				}
			}
			return fmt.Errorf("replace %q: %w", pair.final, err)
		}
	}
	return nil
}

func checkParentDirsNoReparse(absPath string) error {
	dir := filepath.Dir(absPath)
	for {
		reparse, err := isReparsePoint(dir)
		if err != nil {
			return fmt.Errorf("inspect parent dir %q: %w", dir, err)
		}
		if reparse {
			return fmt.Errorf("parent directory %q must not be a symlink or reparse point", dir)
		}
		info, err := os.Lstat(dir)
		if err != nil {
			return fmt.Errorf("stat parent dir %q: %w", dir, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("parent directory %q must not be a symlink", dir)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return nil
}

func validateRegularSourceFile(path, label string) (string, error) {
	p := strings.TrimSpace(path)
	if p == "" {
		return "", fmt.Errorf("%s path is empty", label)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("resolve %s path %q: %w", label, p, err)
	}
	if err := checkParentDirsNoReparse(abs); err != nil {
		return "", fmt.Errorf("%s path %q rejected: %w", label, abs, err)
	}
	reparse, err := isReparsePoint(abs)
	if err != nil {
		return "", fmt.Errorf("inspect %s path %q: %w", label, abs, err)
	}
	if reparse {
		return "", fmt.Errorf("%s path %q must not be a symlink or reparse point", label, abs)
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return "", fmt.Errorf("stat %s %q: %w", label, abs, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%s path %q must not be a symlink", label, abs)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s path %q is not a regular file", label, abs)
	}
	return abs, nil
}

// stageServiceAssetsToPending copies and validates starline-svc.exe, optional mihomo.exe,
// and adjacent Geo assets to ".new" staging files inside SY/BA-protected directories
// without disturbing any currently running binaries. Call promote() only after stopping
// the existing service, or cleanup() on error.
func stageServiceAssetsToPending(srcSvcExe, srcKernelExe, binDir, runDir string, restrictDir func(string) error) (*pendingStagedAssets, error) {
	absSvc, err := validateRegularSourceFile(srcSvcExe, "service executable")
	if err != nil {
		return nil, err
	}

	var absKernel string
	if strings.TrimSpace(srcKernelExe) != "" {
		absKernel, err = validateRegularSourceFile(srcKernelExe, "kernel executable")
		if err != nil {
			return nil, err
		}
	}

	absBinDir, err := filepath.Abs(binDir)
	if err != nil {
		return nil, fmt.Errorf("resolve bin dir: %w", err)
	}
	absRunDir, err := filepath.Abs(runDir)
	if err != nil {
		return nil, fmt.Errorf("resolve run dir: %w", err)
	}

	if restrictDir != nil {
		if err := restrictDir(absBinDir); err != nil {
			return nil, fmt.Errorf("secure bin dir %q: %w", absBinDir, err)
		}
		if err := restrictDir(absRunDir); err != nil {
			return nil, fmt.Errorf("secure run dir %q: %w", absRunDir, err)
		}
	} else {
		if err := os.MkdirAll(absBinDir, 0o700); err != nil {
			return nil, fmt.Errorf("create bin dir %q: %w", absBinDir, err)
		}
		if err := os.MkdirAll(absRunDir, 0o700); err != nil {
			return nil, fmt.Errorf("create run dir %q: %w", absRunDir, err)
		}
	}

	res := &pendingStagedAssets{
		stagedAssets: stagedAssets{
			ServiceExe: filepath.Join(absBinDir, stagedServiceExeName),
		},
	}

	if err := stageOnePending(absSvc, res.ServiceExe, 0o700, res); err != nil {
		res.cleanup()
		return nil, fmt.Errorf("stage service executable: %w", err)
	}

	if absKernel != "" {
		dstKernel := filepath.Join(absBinDir, stagedKernelExeName)
		if err := stageOnePending(absKernel, dstKernel, 0o700, res); err != nil {
			res.cleanup()
			return nil, fmt.Errorf("stage kernel executable: %w", err)
		}
		res.KernelExe = dstKernel

		copiedGeo, err := stageGeoAssetsPending(filepath.Dir(absKernel), absRunDir, res)
		if err != nil {
			res.cleanup()
			return nil, err
		}
		res.GeoAssets = copiedGeo
	}

	return res, nil
}

func stageOnePending(src, dst string, perm os.FileMode, res *pendingStagedAssets) error {
	if sameFilePath(src, dst) {
		return nil
	}
	pendingPath := dst + ".new"
	if err := copyAndValidateFile(src, dst, pendingPath, perm); err != nil {
		return err
	}
	res.pairs = append(res.pairs, pendingAssetPair{
		pending: pendingPath,
		final:   dst,
	})
	return nil
}

// stageServiceAssets atomically copies starline-svc.exe, optional mihomo.exe, and
// any Geo assets found alongside mihomo.exe into SY/BA-protected directories so
// the SYSTEM service never executes binaries from user-writable locations.
func stageServiceAssets(srcSvcExe, srcKernelExe, binDir, runDir string, restrictDir func(string) error) (stagedAssets, error) {
	pending, err := stageServiceAssetsToPending(srcSvcExe, srcKernelExe, binDir, runDir, restrictDir)
	if err != nil {
		return stagedAssets{}, err
	}
	if err := pending.promote(); err != nil {
		return stagedAssets{}, err
	}
	return pending.stagedAssets, nil
}

func stageGeoAssetsPending(srcDir, runDir string, res *pendingStagedAssets) ([]string, error) {
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return nil, fmt.Errorf("read kernel dir %q for geo assets: %w", srcDir, err)
	}
	byLower := make(map[string]string, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		byLower[strings.ToLower(name)] = name
	}

	var copied []string
	for _, canonical := range geoAssetNames {
		actualName, ok := byLower[strings.ToLower(canonical)]
		if !ok {
			continue
		}
		srcPath := filepath.Join(srcDir, actualName)
		reparse, err := isReparsePoint(srcPath)
		if err != nil || reparse {
			continue
		}
		info, err := os.Lstat(srcPath)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		dstPath := filepath.Join(runDir, canonical)
		if err := stageOnePending(srcPath, dstPath, 0o600, res); err != nil {
			return nil, fmt.Errorf("stage geo asset %q: %w", canonical, err)
		}
		copied = append(copied, dstPath)
	}
	return copied, nil
}

func copyAndValidateFile(src, dst, pendingPath string, perm os.FileMode) error {
	for _, check := range []string{dst, pendingPath} {
		reparse, err := isReparsePoint(check)
		if err != nil {
			return err
		}
		if reparse {
			return fmt.Errorf("destination %q must not be a symlink or reparse point", check)
		}
		if info, statErr := os.Lstat(check); statErr == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("destination %q must not be a symlink", check)
			}
			if info.IsDir() {
				return fmt.Errorf("destination %q is a directory", check)
			}
		}
	}

	srcInfo, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("stat source %q: %w", src, err)
	}
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open source %q: %w", src, err)
	}
	defer func() { _ = in.Close() }()

	tmp, err := os.CreateTemp(filepath.Dir(dst), ".starline-stage-*.tmp")
	if err != nil {
		return fmt.Errorf("create staging temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanupTmp := func() { _ = os.Remove(tmpName) }

	written, err := io.Copy(tmp, in)
	if err != nil {
		_ = tmp.Close()
		cleanupTmp()
		return fmt.Errorf("copy %q: %w", src, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanupTmp()
		return fmt.Errorf("sync staging file: %w", err)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		cleanupTmp()
		return fmt.Errorf("chmod staging file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		cleanupTmp()
		return fmt.Errorf("close staging file: %w", err)
	}

	// Validate staged file is regular and complete before promoting to .new.
	if written != srcInfo.Size() {
		cleanupTmp()
		return fmt.Errorf("staged size mismatch for %q: wrote %d want %d", src, written, srcInfo.Size())
	}
	stInfo, err := os.Lstat(tmpName)
	if err != nil || !stInfo.Mode().IsRegular() || stInfo.Size() != srcInfo.Size() {
		cleanupTmp()
		return fmt.Errorf("staged file validation failed for %q", dst)
	}

	if err := renameWithRetry(tmpName, pendingPath, stageRenameAttempts, stageRenameDelay); err != nil {
		cleanupTmp()
		return fmt.Errorf("finalize pending file %q: %w", pendingPath, err)
	}
	return nil
}

func renameWithRetry(src, dst string, attempts int, delay time.Duration) error {
	if attempts <= 0 {
		attempts = 1
	}
	var renameErr error
	for attempt := 0; attempt < attempts; attempt++ {
		renameErr = os.Rename(src, dst)
		if renameErr == nil {
			return nil
		}
		if attempt < attempts-1 {
			time.Sleep(delay)
		}
	}
	return renameErr
}

func sameFilePath(a, b string) bool {
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return false
	}
	absA = filepath.Clean(absA)
	absB = filepath.Clean(absB)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(absA, absB)
	}
	return absA == absB
}

func cleanupStagedDirs(dirs ...string) []error {
	var errs []error
	for _, dir := range dirs {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		reparse, err := isReparsePoint(dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			errs = append(errs, fmt.Errorf("inspect %q: %w", dir, err))
			continue
		}
		if reparse {
			if err := os.Remove(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, fmt.Errorf("remove reparse point %q: %w", dir, err))
			}
			continue
		}
		info, err := os.Lstat(dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			errs = append(errs, fmt.Errorf("stat %q: %w", dir, err))
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if err := os.Remove(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, fmt.Errorf("remove symlink %q: %w", dir, err))
			}
			continue
		}
		if err := os.RemoveAll(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, fmt.Errorf("remove %q: %w", dir, err))
		}
	}
	return errs
}
