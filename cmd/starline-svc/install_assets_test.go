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
		wantSvc:                              "svc-bin",
		wantKernel:                           "kernel-bin",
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
