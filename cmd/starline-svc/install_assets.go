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

func validateRegularSourceFile(path, label string) (string, error) {
	p := strings.TrimSpace(path)
	if p == "" {
		return "", fmt.Errorf("%s path is empty", label)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("resolve %s path %q: %w", label, p, err)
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

// stageServiceAssets atomically copies starline-svc.exe, optional mihomo.exe, and
// any Geo assets found alongside mihomo.exe into SY/BA-protected directories so
// the SYSTEM service never executes binaries from user-writable locations.
func stageServiceAssets(srcSvcExe, srcKernelExe, binDir, runDir string, restrictDir func(string) error) (stagedAssets, error) {
	absSvc, err := validateRegularSourceFile(srcSvcExe, "service executable")
	if err != nil {
		return stagedAssets{}, err
	}

	var absKernel string
	if strings.TrimSpace(srcKernelExe) != "" {
		absKernel, err = validateRegularSourceFile(srcKernelExe, "kernel executable")
		if err != nil {
			return stagedAssets{}, err
		}
	}

	absBinDir, err := filepath.Abs(binDir)
	if err != nil {
		return stagedAssets{}, fmt.Errorf("resolve bin dir: %w", err)
	}
	absRunDir, err := filepath.Abs(runDir)
	if err != nil {
		return stagedAssets{}, fmt.Errorf("resolve run dir: %w", err)
	}

	if restrictDir != nil {
		if err := restrictDir(absBinDir); err != nil {
			return stagedAssets{}, fmt.Errorf("secure bin dir %q: %w", absBinDir, err)
		}
		if err := restrictDir(absRunDir); err != nil {
			return stagedAssets{}, fmt.Errorf("secure run dir %q: %w", absRunDir, err)
		}
	} else {
		if err := os.MkdirAll(absBinDir, 0o700); err != nil {
			return stagedAssets{}, fmt.Errorf("create bin dir %q: %w", absBinDir, err)
		}
		if err := os.MkdirAll(absRunDir, 0o700); err != nil {
			return stagedAssets{}, fmt.Errorf("create run dir %q: %w", absRunDir, err)
		}
	}

	dstSvc := filepath.Join(absBinDir, stagedServiceExeName)
	if err := atomicCopyFile(absSvc, dstSvc, 0o700); err != nil {
		return stagedAssets{}, fmt.Errorf("stage service executable: %w", err)
	}

	out := stagedAssets{ServiceExe: dstSvc}
	if absKernel != "" {
		dstKernel := filepath.Join(absBinDir, stagedKernelExeName)
		if err := atomicCopyFile(absKernel, dstKernel, 0o700); err != nil {
			return stagedAssets{}, fmt.Errorf("stage kernel executable: %w", err)
		}
		out.KernelExe = dstKernel

		copiedGeo, err := stageGeoAssets(filepath.Dir(absKernel), absRunDir)
		if err != nil {
			return stagedAssets{}, err
		}
		out.GeoAssets = copiedGeo
	}

	return out, nil
}

func stageGeoAssets(srcDir, runDir string) ([]string, error) {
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
		if err := atomicCopyFile(srcPath, dstPath, 0o600); err != nil {
			return nil, fmt.Errorf("stage geo asset %q: %w", canonical, err)
		}
		copied = append(copied, dstPath)
	}
	return copied, nil
}

func atomicCopyFile(src, dst string, perm os.FileMode) error {
	if sameFilePath(src, dst) {
		return nil
	}
	reparse, err := isReparsePoint(dst)
	if err != nil {
		return err
	}
	if reparse {
		return fmt.Errorf("destination %q must not be a symlink or reparse point", dst)
	}
	if info, statErr := os.Lstat(dst); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("destination %q must not be a symlink", dst)
		}
		if info.IsDir() {
			return fmt.Errorf("destination %q is a directory", dst)
		}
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

	if _, err := io.Copy(tmp, in); err != nil {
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

	// Retry briefly in case Windows takes a moment to release a freshly stopped exe image.
	var renameErr error
	for attempt := 0; attempt < 6; attempt++ {
		renameErr = os.Rename(tmpName, dst)
		if renameErr == nil {
			return nil
		}
		if attempt < 5 {
			time.Sleep(250 * time.Millisecond)
		}
	}
	cleanupTmp()
	return fmt.Errorf("replace %q: %w", dst, renameErr)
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
