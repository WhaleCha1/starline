package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestStageServiceAssetsCopiesBinariesAndGeoAssets(t *testing.T) {
	srcDir := t.TempDir()
	coreDir := filepath.Join(srcDir, "core")
	if err := os.MkdirAll(coreDir, 0o700); err != nil {
		t.Fatalf("mkdir core: %v", err)
	}

	srcSvc := filepath.Join(srcDir, "starline-svc.exe")
	srcKernel := filepath.Join(coreDir, "mihomo.exe")
	if err := os.WriteFile(srcSvc, []byte("svc-bin"), 0o600); err != nil {
		t.Fatalf("write svc: %v", err)
	}
	if err := os.WriteFile(srcKernel, []byte("kernel-bin"), 0o600); err != nil {
		t.Fatalf("write kernel: %v", err)
	}
	if err := os.WriteFile(filepath.Join(coreDir, "geoip.metadb"), []byte("geoip"), 0o600); err != nil {
		t.Fatalf("write geoip: %v", err)
	}
	if err := os.WriteFile(filepath.Join(coreDir, "geosite.dat"), []byte("geosite"), 0o600); err != nil {
		t.Fatalf("write geosite: %v", err)
	}
	if err := os.WriteFile(filepath.Join(coreDir, "unrelated.txt"), []byte("ignore"), 0o600); err != nil {
		t.Fatalf("write unrelated: %v", err)
	}

	base := t.TempDir()
	binDir := filepath.Join(base, "bin")
	runDir := filepath.Join(base, "run")

	var restricted []string
	restrict := func(dir string) error {
		restricted = append(restricted, dir)
		return os.MkdirAll(dir, 0o700)
	}

	res, err := stageServiceAssets(srcSvc, srcKernel, binDir, runDir, restrict)
	if err != nil {
		t.Fatalf("stageServiceAssets: %v", err)
	}

	wantSvc := filepath.Join(binDir, stagedServiceExeName)
	wantKernel := filepath.Join(binDir, stagedKernelExeName)
	if res.ServiceExe != wantSvc || res.KernelExe != wantKernel {
		t.Fatalf("unexpected staged paths: %+v", res)
	}
	if !reflect.DeepEqual(restricted, []string{binDir, runDir}) {
		t.Fatalf("expected both binDir and runDir restricted, got %v", restricted)
	}

	for path, want := range map[string]string{
		wantSvc:                               "svc-bin",
		wantKernel:                            "kernel-bin",
		filepath.Join(runDir, "geoip.metadb"): "geoip",
		filepath.Join(runDir, "geosite.dat"):  "geosite",
	} {
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read staged %q: %v", path, err)
		}
		if string(got) != want {
			t.Fatalf("staged %q content=%q want=%q", path, got, want)
		}
	}
	if _, err := os.Stat(filepath.Join(runDir, "GeoLite2-ASN.mmdb")); !os.IsNotExist(err) {
		t.Fatalf("absent geo asset should not be created")
	}
	if _, err := os.Stat(filepath.Join(runDir, "unrelated.txt")); !os.IsNotExist(err) {
		t.Fatalf("unrelated file must not be copied")
	}
}

func TestStageServiceAssetsSkipsSamePathAndRejectsSymlink(t *testing.T) {
	base := t.TempDir()
	binDir := filepath.Join(base, "bin")
	runDir := filepath.Join(base, "run")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}

	inPlaceSvc := filepath.Join(binDir, stagedServiceExeName)
	if err := os.WriteFile(inPlaceSvc, []byte("same-svc"), 0o600); err != nil {
		t.Fatalf("write in-place svc: %v", err)
	}

	res, err := stageServiceAssets(inPlaceSvc, "", binDir, runDir, nil)
	if err != nil {
		t.Fatalf("in-place stageServiceAssets failed: %v", err)
	}
	if res.ServiceExe != inPlaceSvc || res.KernelExe != "" {
		t.Fatalf("unexpected result: %+v", res)
	}

	// Reject symlink source.
	target := filepath.Join(base, "real.exe")
	if err := os.WriteFile(target, []byte("real"), 0o600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	sym := filepath.Join(base, "sym.exe")
	if err := os.Symlink(target, sym); err != nil {
		t.Skipf("symlink creation not permitted: %v", err)
	}
	if _, err := stageServiceAssets(inPlaceSvc, sym, binDir, runDir, nil); err == nil {
		t.Fatal("expected symlink kernel source to be rejected")
	}
}

func TestCleanupStagedDirsToleratesMissing(t *testing.T) {
	base := t.TempDir()
	existing := filepath.Join(base, "bin")
	missing := filepath.Join(base, "run-does-not-exist")
	if err := os.MkdirAll(existing, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(existing, "starline-svc.exe"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	errs := cleanupStagedDirs(existing, missing)
	if len(errs) != 0 {
		t.Fatalf("expected zero cleanup errors, got %v", errs)
	}
	if _, err := os.Stat(existing); !os.IsNotExist(err) {
		t.Fatalf("expected %q to be deleted", existing)
	}
}

func TestStageServiceAssetsToPendingAndRollback(t *testing.T) {
	srcDir := t.TempDir()
	srcSvc := filepath.Join(srcDir, "starline-svc.exe")
	srcKernel := filepath.Join(srcDir, "mihomo.exe")
	if err := os.WriteFile(srcSvc, []byte("svc-v2"), 0o600); err != nil {
		t.Fatalf("write svc-v2: %v", err)
	}
	if err := os.WriteFile(srcKernel, []byte("kernel-v2"), 0o600); err != nil {
		t.Fatalf("write kernel-v2: %v", err)
	}

	base := t.TempDir()
	binDir := filepath.Join(base, "bin")
	runDir := filepath.Join(base, "run")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatalf("mkdir run: %v", err)
	}

	dstSvc := filepath.Join(binDir, stagedServiceExeName)
	dstKernel := filepath.Join(binDir, stagedKernelExeName)
	if err := os.WriteFile(dstSvc, []byte("svc-v1"), 0o600); err != nil {
		t.Fatalf("write svc-v1: %v", err)
	}
	if err := os.WriteFile(dstKernel, []byte("kernel-v1"), 0o600); err != nil {
		t.Fatalf("write kernel-v1: %v", err)
	}

	// Stage to .new and abort via cleanup(): v1 binaries must remain untouched.
	pending, err := stageServiceAssetsToPending(srcSvc, srcKernel, binDir, runDir, nil)
	if err != nil {
		t.Fatalf("stageServiceAssetsToPending: %v", err)
	}
	if got, _ := os.ReadFile(dstSvc); string(got) != "svc-v1" {
		t.Fatalf("existing service exe modified before promote: %q", got)
	}
	if got, _ := os.ReadFile(dstKernel); string(got) != "kernel-v1" {
		t.Fatalf("existing kernel exe modified before promote: %q", got)
	}
	if got, _ := os.ReadFile(dstSvc + ".new"); string(got) != "svc-v2" {
		t.Fatalf("expected pending .new service binary, got %q", got)
	}
	pending.cleanup()
	if _, err := os.Stat(dstSvc + ".new"); !os.IsNotExist(err) {
		t.Fatalf("expected .new service binary removed by cleanup")
	}
	if got, _ := os.ReadFile(dstSvc); string(got) != "svc-v1" {
		t.Fatalf("existing service exe altered after cleanup: %q", got)
	}

	// Stage again and promote: v2 binaries replace v1 atomically.
	pending2, err := stageServiceAssetsToPending(srcSvc, srcKernel, binDir, runDir, nil)
	if err != nil {
		t.Fatalf("stageServiceAssetsToPending 2: %v", err)
	}
	if err := pending2.promote(); err != nil {
		t.Fatalf("promote: %v", err)
	}
	if got, _ := os.ReadFile(dstSvc); string(got) != "svc-v2" {
		t.Fatalf("expected svc-v2 after promote, got %q", got)
	}
	if got, _ := os.ReadFile(dstKernel); string(got) != "kernel-v2" {
		t.Fatalf("expected kernel-v2 after promote, got %q", got)
	}
	if _, err := os.Stat(dstSvc + ".new"); !os.IsNotExist(err) {
		t.Fatalf("expected .new file removed after promote")
	}
}

func TestValidateRegularSourceFileRejectsParentSymlink(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatalf("mkdir real: %v", err)
	}
	realExe := filepath.Join(realDir, "starline-svc.exe")
	if err := os.WriteFile(realExe, []byte("bin"), 0o600); err != nil {
		t.Fatalf("write exe: %v", err)
	}
	linkDir := filepath.Join(base, "linkdir")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Skipf("symlink creation not permitted: %v", err)
	}
	viaLink := filepath.Join(linkDir, "starline-svc.exe")
	if _, err := validateRegularSourceFile(viaLink, "service executable"); err == nil {
		t.Fatalf("expected parent symlink path %q to be rejected", viaLink)
	}
	// Direct real path must still pass.
	if _, err := validateRegularSourceFile(realExe, "service executable"); err != nil {
		t.Fatalf("expected regular path %q to pass, got %v", realExe, err)
	}
}

func TestPendingPromotePartialFailureRollsBackPriorPairs(t *testing.T) {
	srcDir := t.TempDir()
	srcSvc := filepath.Join(srcDir, "starline-svc.exe")
	srcKernel := filepath.Join(srcDir, "mihomo.exe")
	if err := os.WriteFile(srcSvc, []byte("svc-v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcKernel, []byte("kernel-v2"), 0o600); err != nil {
		t.Fatal(err)
	}

	base := t.TempDir()
	binDir := filepath.Join(base, "bin")
	runDir := filepath.Join(base, "run")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dstSvc := filepath.Join(binDir, stagedServiceExeName)
	dstKernel := filepath.Join(binDir, stagedKernelExeName)
	if err := os.WriteFile(dstSvc, []byte("svc-v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dstKernel, []byte("kernel-v1"), 0o600); err != nil {
		t.Fatal(err)
	}

	pending, err := stageServiceAssetsToPending(srcSvc, srcKernel, binDir, runDir, nil)
	if err != nil {
		t.Fatalf("stageServiceAssetsToPending: %v", err)
	}
	pending.renameFn = func(src, dst string) error {
		// Fail when promoting kernel .new -> final after svc was already replaced.
		if src == dstKernel+".new" && dst == dstKernel {
			return os.ErrPermission
		}
		return os.Rename(src, dst)
	}

	if err := pending.promote(); err == nil {
		t.Fatal("expected promote() to fail on kernel rename")
	}
	if got, _ := os.ReadFile(dstSvc); string(got) != "svc-v1" {
		t.Fatalf("expected svc rolled back to svc-v1, got %q", got)
	}
	if got, _ := os.ReadFile(dstKernel); string(got) != "kernel-v1" {
		t.Fatalf("expected kernel preserved as kernel-v1, got %q", got)
	}
	for _, leftover := range []string{dstSvc + ".new", dstKernel + ".new", dstSvc + ".old", dstKernel + ".old"} {
		if _, err := os.Stat(leftover); !os.IsNotExist(err) {
			t.Fatalf("expected leftover %q cleaned up after rollback", leftover)
		}
	}
}

func TestCopyAndValidateFileRejectsSymlinkSource(t *testing.T) {
	base := t.TempDir()
	realFile := filepath.Join(base, "real.bin")
	if err := os.WriteFile(realFile, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	sym := filepath.Join(base, "sym.bin")
	if err := os.Symlink(realFile, sym); err != nil {
		t.Skipf("symlink creation not permitted: %v", err)
	}
	dst := filepath.Join(base, "dst.bin")
	if err := copyAndValidateFile(sym, dst, dst+".new", 0o600); err == nil {
		t.Fatal("expected copyAndValidateFile to reject symlink source")
	}
}

func TestManagedStagingRejectsInvalidCopyBeforePromotion(t *testing.T) {
	base := t.TempDir()
	srcSvc := filepath.Join(base, "starline-svc.exe")
	srcKernel := filepath.Join(base, "mihomo.exe")
	binDir := filepath.Join(base, "bin")
	if err := os.Mkdir(binDir, 0700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(binDir, "mihomo.exe")
	for _, p := range []string{srcSvc, srcKernel, old} {
		if err := os.WriteFile(p, []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	pending, err := stageServiceAssetsToPending(srcSvc, srcKernel, binDir, filepath.Join(base, "run"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer pending.cleanup()
	if err := os.WriteFile(pending.KernelExe+".new", []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := pending.verifyManagedKernel(); err == nil {
		t.Fatal("tampered staged kernel passed verification")
	}
	pending.cleanup()
	if got, err := os.ReadFile(old); err != nil || string(got) != "original" {
		t.Fatalf("previous kernel changed: %q, %v", got, err)
	}
	if _, err := os.Stat(old + ".new"); !os.IsNotExist(err) {
		t.Fatalf("unexpected pending copy: %v", err)
	}
}
