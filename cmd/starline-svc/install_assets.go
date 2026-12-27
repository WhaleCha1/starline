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

	"starline/internal/coreinstall"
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
	pending  string
	final    string
	backup   string
	hadFinal bool
	promoted bool
}

type pendingStagedAssets struct {
	stagedAssets
	pairs    []pendingAssetPair
	renameFn func(src, dst string) error
}

func (p *pendingStagedAssets) rename(src, dst string) error {
	if p != nil && p.renameFn != nil {
		return p.renameFn(src, dst)
	}
	return renameWithRetry(src, dst, stageRenameAttempts, stageRenameDelay)
}

// Verify the protected copy before stopping any working service. The
// source in the user directory may have changed during UAC approval.
func (p *pendingStagedAssets) verifyManagedKernel() error {
	for _, pair := range p.pairs {
		if pair.final == p.KernelExe && pair.pending != "" {
			return coreinstall.VerifyBinary(pair.pending)
		}
	}
	return errors.New("managed kernel was not staged")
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

// rollback restores any pairs promoted during promote() back to their previous
// files (or removes newly created targets) and cleans up pending .new files.
func (p *pendingStagedAssets) rollback() []error {
	if p == nil {
		return nil
	}
	var errs []error
	for i := len(p.pairs) - 1; i >= 0; i-- {
		pair := &p.pairs[i]
		if !pair.promoted {
			if pair.pending != "" {
				_ = os.Remove(pair.pending)
			}
			continue
		}
		if pair.hadFinal {
			if err := p.rename(pair.backup, pair.final); err != nil {
				errs = append(errs, fmt.Errorf("restore %q from %q: %w", pair.final, pair.backup, err))
				continue
			}
			pair.backup = ""
		} else {
			if err := os.Remove(pair.final); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, fmt.Errorf("remove newly promoted %q: %w", pair.final, err))
				continue
			}
		}
		pair.promoted = false
	}
	return errs
}

// commit removes *.old backups created during promote() after service registration succeeds.
func (p *pendingStagedAssets) commit() {
	if p == nil {
		return
	}
	for i := range p.pairs {
		if p.pairs[i].backup != "" {
			_ = os.Remove(p.pairs[i].backup)
			p.pairs[i].backup = ""
		}
	}
}

func (p *pendingStagedAssets) promote() error {
	if p == nil {
		return nil
	}
	for i := range p.pairs {
		pair := &p.pairs[i]
		reparse, err := isReparsePoint(pair.final)
		if err != nil {
			rbErrs := p.rollback()
			p.cleanup()
			return errors.Join(fmt.Errorf("inspect %q: %w", pair.final, err), errors.Join(rbErrs...))
		}
		if reparse {
			rbErrs := p.rollback()
			p.cleanup()
			return errors.Join(fmt.Errorf("destination %q must not be a symlink or reparse point", pair.final), errors.Join(rbErrs...))
		}
		if info, statErr := os.Lstat(pair.final); statErr == nil {
			if info.Mode()&os.ModeSymlink != 0 || info.IsDir() {
				rbErrs := p.rollback()
				p.cleanup()
				return errors.Join(fmt.Errorf("destination %q must be a regular file", pair.final), errors.Join(rbErrs...))
			}
			backupPath := pair.final + ".old"
			if bpReparse, bpErr := isReparsePoint(backupPath); bpErr != nil {
				rbErrs := p.rollback()
				p.cleanup()
				return errors.Join(fmt.Errorf("inspect backup %q: %w", backupPath, bpErr), errors.Join(rbErrs...))
			} else if bpReparse {
				rbErrs := p.rollback()
				p.cleanup()
				return errors.Join(fmt.Errorf("backup %q must not be a symlink or reparse point", backupPath), errors.Join(rbErrs...))
			}
			_ = os.Remove(backupPath)
			if err := p.rename(pair.final, backupPath); err != nil {
				rbErrs := p.rollback()
				p.cleanup()
				return errors.Join(fmt.Errorf("backup %q to %q: %w", pair.final, backupPath, err), errors.Join(rbErrs...))
			}
			pair.backup = backupPath
			pair.hadFinal = true
		} else if !errors.Is(statErr, os.ErrNotExist) {
			rbErrs := p.rollback()
			p.cleanup()
			return errors.Join(fmt.Errorf("stat %q: %w", pair.final, statErr), errors.Join(rbErrs...))
		}

		if err := p.rename(pair.pending, pair.final); err != nil {
			var rbErrs []error
			if pair.hadFinal && pair.backup != "" {
				if rerr := p.rename(pair.backup, pair.final); rerr != nil {
					rbErrs = append(rbErrs, fmt.Errorf("restore %q from %q: %w", pair.final, pair.backup, rerr))
				} else {
					pair.backup = ""
				}
			}
			rbErrs = append(rbErrs, p.rollback()...)
			p.cleanup()
			return errors.Join(fmt.Errorf("replace %q: %w", pair.final, err), errors.Join(rbErrs...))
		}
		pair.promoted = true
	}
	return nil
}

func checkExistingAncestorsNoReparse(absPath string) error {
	dir := filepath.Dir(absPath)
	for {
		reparse, err := isReparsePoint(dir)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("inspect parent dir %q: %w", dir, err)
			}
		} else if reparse {
			return fmt.Errorf("parent directory %q must not be a symlink or reparse point", dir)
		}
		info, err := os.Lstat(dir)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("stat parent dir %q: %w", dir, err)
			}
		} else if info.Mode()&os.ModeSymlink != 0 {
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
	pending.commit()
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
	in, err := openRegularNoFollow(src)
	if err != nil {
		return fmt.Errorf("open source %q: %w", src, err)
	}
	defer func() { _ = in.Close() }()

	fInfo, err := in.Stat()
	if err != nil {
		return fmt.Errorf("fstat source %q: %w", src, err)
	}
	if !fInfo.Mode().IsRegular() {
		return fmt.Errorf("source %q is not a regular file", src)
	}
	if !os.SameFile(srcInfo, fInfo) {
		return fmt.Errorf("source %q changed between stat and open", src)
	}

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
	if written != fInfo.Size() {
		cleanupTmp()
		return fmt.Errorf("staged size mismatch for %q: wrote %d want %d", src, written, fInfo.Size())
	}
	stInfo, err := os.Lstat(tmpName)
	if err != nil || !stInfo.Mode().IsRegular() || stInfo.Size() != fInfo.Size() {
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
