package svcmgr

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"starline/internal/coreinstall"
)

type fakeElevator struct {
	calls []struct {
		exe  string
		args []string
	}
	err error
}

func (f *fakeElevator) RunElevated(_ context.Context, exePath string, args []string) error {
	cp := append([]string(nil), args...)
	f.calls = append(f.calls, struct {
		exe  string
		args []string
	}{exe: exePath, args: cp})
	return f.err
}

func TestLocateBinariesOrder(t *testing.T) {
	base := t.TempDir()
	dataDir := filepath.Join(base, "data")
	exeDir := filepath.Join(base, "app")
	pfDir := filepath.Join(base, "pf")

	dDataCore := filepath.Join(dataDir, "core")
	dExeCore := filepath.Join(exeDir, "core")
	dPfStar := filepath.Join(pfDir, "Starline")
	for _, d := range []string{dDataCore, dExeCore, exeDir, dPfStar} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("mkdir %q: %v", d, err)
		}
	}

	// Immutable install dirs must take precedence over user-writable <dataDir>/core.
	dataMihomo := filepath.Join(dDataCore, "mihomo.exe")
	dataSvc := filepath.Join(dDataCore, "starline-svc.exe")
	exeCoreSvc := filepath.Join(dExeCore, "starline-svc.exe")
	exeRootSvc := filepath.Join(exeDir, "starline-svc.exe")
	pfMihomo := filepath.Join(dPfStar, "mihomo.exe")

	for _, f := range []string{dataMihomo, dataSvc, exeCoreSvc, exeRootSvc, pfMihomo} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatalf("write %q: %v", f, err)
		}
	}

	dirs := binarySearchDirs(exeDir, pfDir)
	gotSvc, gotKernel := locateBinariesInDirs(dirs, dataDir)
	if gotSvc != exeCoreSvc {
		t.Fatalf("expected exe/core starline-svc.exe %q, got %q", exeCoreSvc, gotSvc)
	}
	if gotKernel != pfMihomo {
		t.Fatalf("expected ProgramFiles mihomo.exe %q, got %q", pfMihomo, gotKernel)
	}

	// When install dirs lack mihomo.exe, <dataDir>/core still works as fallback.
	if err := os.Remove(pfMihomo); err != nil {
		t.Fatal(err)
	}
	if svc, _ := locateBinariesInDirs(nil, dataDir); svc != "" {
		t.Fatalf("unexpected elevation helper from user data: %q", svc)
	}
	_, gotKernelFallback := locateBinariesInDirs(dirs, dataDir)
	if gotKernelFallback != dataMihomo {
		t.Fatalf("expected fallback data/core mihomo.exe %q, got %q", dataMihomo, gotKernelFallback)
	}
}

func TestManagerBinaryStatusAndInstallUninstallMocked(t *testing.T) {
	base := t.TempDir()
	callerDir := filepath.Join(base, "Starline App")
	coreDir := filepath.Join(callerDir, "core")
	if err := os.MkdirAll(coreDir, 0o700); err != nil {
		t.Fatalf("mkdir core: %v", err)
	}
	if err := os.MkdirAll(callerDir, 0o700); err != nil {
		t.Fatalf("mkdir caller: %v", err)
	}
	svcExe := filepath.Join(coreDir, "starline-svc.exe")
	kernelExe := filepath.Join(coreDir, "mihomo.exe")
	if err := os.WriteFile(svcExe, []byte("svc"), 0o600); err != nil {
		t.Fatalf("write svc: %v", err)
	}
	if err := os.WriteFile(kernelExe, []byte("kernel"), 0o600); err != nil {
		t.Fatalf("write kernel: %v", err)
	}

	elev := &fakeElevator{}
	mgr := NewManager(
		WithDataDir(base),
		WithElevator(elev),
		WithBinaryLocator(func(string) (string, string) { return svcExe, kernelExe }),
		WithCurrentSID(func() (string, error) { return "S-1-5-21-1000-2000-3000-1001", nil }),
		WithCallerDir(func() (string, error) { return callerDir, nil }),
		WithPlatformSupported(true),
	)

	st := mgr.BinaryStatus(base)
	if !st.SvcExeFound || !st.KernelExeFound || !st.CanOneClickInstall {
		t.Fatalf("unexpected BinaryStatus: %+v", st)
	}

	if err := mgr.Install(context.Background(), InstallOptions{DataDir: base}); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if len(elev.calls) != 1 {
		t.Fatalf("expected exactly 1 UAC call, got %d", len(elev.calls))
	}
	call := elev.calls[0]
	if call.exe != svcExe {
		t.Fatalf("expected exe=%q, got %q", svcExe, call.exe)
	}
	wantArgs := []string{
		"install",
		"--reinstall",
		"--allowed-user-sid", "S-1-5-21-1000-2000-3000-1001",
		"--allowed-caller-dir", callerDir,
		"--kernel-exe", kernelExe,
	}
	if !reflect.DeepEqual(call.args, wantArgs) {
		t.Fatalf("args mismatch:\ngot:  %#v\nwant: %#v", call.args, wantArgs)
	}

	// Install with explicit RunDir preserves --run-dir.
	customRunDir := filepath.Join(base, "custom-run")
	if err := mgr.Install(context.Background(), InstallOptions{DataDir: base, RunDir: customRunDir}); err != nil {
		t.Fatalf("Install with RunDir: %v", err)
	}
	wantRunArgs := append(append([]string(nil), wantArgs...), "--run-dir", customRunDir)
	if !reflect.DeepEqual(elev.calls[1].args, wantRunArgs) {
		t.Fatalf("args with RunDir mismatch:\ngot:  %#v\nwant: %#v", elev.calls[1].args, wantRunArgs)
	}

	// Uninstall uses strictly ["uninstall"].
	if err := mgr.Uninstall(context.Background()); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if len(elev.calls) != 3 || !reflect.DeepEqual(elev.calls[2].args, []string{"uninstall"}) {
		t.Fatalf("unexpected uninstall call: %#v", elev.calls[2])
	}
}

func TestManagerRejectsUnsafeInputsAndNonWindows(t *testing.T) {
	base := t.TempDir()
	svcExe := filepath.Join(base, "starline-svc.exe")
	evilExe := filepath.Join(base, "cmd.exe")
	kernelExe := filepath.Join(base, "mihomo.exe")
	for _, f := range []string{svcExe, evilExe, kernelExe} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatalf("write %q: %v", f, err)
		}
	}

	elev := &fakeElevator{}
	mgr := NewManager(
		WithDataDir(base),
		WithElevator(elev),
		WithBinaryLocator(func(string) (string, string) { return svcExe, kernelExe }),
		WithCurrentSID(func() (string, error) { return "S-1-5-21-100-200-300-1001", nil }),
		WithCallerDir(func() (string, error) { return base, nil }),
		WithPlatformSupported(true),
	)

	// Reject arbitrary binary override.
	if err := mgr.Install(context.Background(), InstallOptions{SvcExe: evilExe, KernelExe: kernelExe}); !errors.Is(err, ErrInvalidArg) {
		t.Fatalf("expected ErrInvalidArg for non-starline-svc exe, got %v", err)
	}
	// Reject SID injection.
	if err := mgr.Install(context.Background(), InstallOptions{AllowedUserSID: "S-1-5-18 & calc.exe"}); !errors.Is(err, ErrInvalidArg) {
		t.Fatalf("expected ErrInvalidArg for bad SID, got %v", err)
	}
	// Reject embedded quote in caller dir.
	if err := mgr.Install(context.Background(), InstallOptions{AllowedCallerDir: `C:\foo" --evil`}); !errors.Is(err, ErrInvalidArg) {
		t.Fatalf("expected ErrInvalidArg for quoted caller dir, got %v", err)
	}
	// Ensure zero elevated calls were made.
	if len(elev.calls) != 0 {
		t.Fatalf("expected 0 elevated calls on invalid inputs, got %d", len(elev.calls))
	}

	// Reject service exe under symlinked parent directory.
	linkDir := filepath.Join(base, "linkdir")
	if err := os.Symlink(base, linkDir); err == nil {
		if err := mgr.Install(context.Background(), InstallOptions{SvcExe: filepath.Join(linkDir, "starline-svc.exe"), KernelExe: kernelExe}); !errors.Is(err, ErrInvalidArg) {
			t.Fatalf("expected ErrInvalidArg for parent symlink svc exe, got %v", err)
		}
	}

	// Non-platform-supported reports CanOneClickInstall=false and ErrUnsupportedPlatform.
	unsupportedMgr := NewManager(
		WithDataDir(base),
		WithElevator(elev),
		WithBinaryLocator(func(string) (string, string) { return svcExe, kernelExe }),
		WithPlatformSupported(false),
	)
	if unsupportedMgr.BinaryStatus(base).CanOneClickInstall {
		t.Fatal("expected CanOneClickInstall=false when platform unsupported")
	}
	if err := unsupportedMgr.Install(context.Background(), InstallOptions{}); !errors.Is(err, ErrUnsupportedPlatform) {
		t.Fatalf("expected ErrUnsupportedPlatform, got %v", err)
	}
}

func TestManagerUninstallPrefersStagedSvcExe(t *testing.T) {
	base := t.TempDir()
	stagedDir := filepath.Join(base, "staged")
	dataDir := filepath.Join(base, "data")
	if err := os.MkdirAll(stagedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(stagedDir, "starline-svc.exe")
	located := filepath.Join(dataDir, "starline-svc.exe")
	if err := os.WriteFile(staged, []byte("staged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(located, []byte("located"), 0o600); err != nil {
		t.Fatal(err)
	}
	elev := &fakeElevator{}
	mgr := NewManager(
		WithElevator(elev),
		WithBinaryLocator(func(string) (string, string) { return located, "" }),
		WithStagedSvcPath(staged),
		WithPlatformSupported(true),
	)
	if err := mgr.Uninstall(context.Background()); err != nil {
		t.Fatalf("Uninstall failed: %v", err)
	}
	if len(elev.calls) != 1 || elev.calls[0].exe != staged {
		t.Fatalf("expected staged exe %q to be preferred, got %#v", staged, elev.calls)
	}
}

func TestJoinEscapedWinArgs(t *testing.T) {
	got := joinEscapedWinArgs([]string{
		"install",
		"--reinstall",
		"--allowed-caller-dir",
		`C:\Program Files\Starline\`,
		"--kernel-exe",
		`C:\Users\Alice Smith\AppData\Local\Starline\core\mihomo.exe`,
	})
	if !strings.Contains(got, `"C:\Program Files\Starline\\"`) {
		t.Fatalf("expected trailing backslash doubled before closing quote, got: %s", got)
	}
	if !strings.Contains(got, `"C:\Users\Alice Smith\AppData\Local\Starline\core\mihomo.exe"`) {
		t.Fatalf("expected spaced path quoted, got: %s", got)
	}
}

func TestBinaryStatusHashDriftDetection(t *testing.T) {
	base := t.TempDir()
	stagedExe := filepath.Join(base, "staged", "starline-svc.exe")
	installedExe := filepath.Join(base, "installed", "starline-svc.exe")
	kernelExe := filepath.Join(base, "staged", "mihomo.exe")
	installedKernel := filepath.Join(base, "installed", "mihomo.exe")
	for _, p := range []string{stagedExe, installedExe, kernelExe, installedKernel} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
	}
	if err := os.WriteFile(kernelExe, []byte("kernel-v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(installedKernel, []byte("kernel-v1"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Matching service + kernel hashes -> NeedsUpgrade=false.
	if err := os.WriteFile(stagedExe, []byte("same-binary-v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(installedExe, []byte("same-binary-v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(
		WithBinaryLocator(func(string) (string, string) { return stagedExe, kernelExe }),
		WithStagedSvcPath(installedExe),
		WithPlatformSupported(true),
	)
	stMatch := mgr.BinaryStatus(base)
	if stMatch.NeedsUpgrade {
		t.Fatalf("expected NeedsUpgrade=false on matching hashes, got %+v", stMatch)
	}
	if stMatch.StagedHash == "" || stMatch.StagedHash != stMatch.InstalledHash {
		t.Fatalf("expected matching non-empty hashes, got %+v", stMatch)
	}
	if stMatch.InstalledSvcPath != installedExe {
		t.Fatalf("expected InstalledSvcPath=%q, got %q", installedExe, stMatch.InstalledSvcPath)
	}

	// 2. Updated candidate mihomo.exe -> NeedsUpgrade=true even when svc binary matches.
	if err := os.WriteFile(kernelExe, []byte("kernel-v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !mgr.BinaryStatus(base).NeedsUpgrade {
		t.Fatal("expected NeedsUpgrade=true on mismatched mihomo.exe hash")
	}

	// 3. Missing installed mihomo.exe while candidate exists -> NeedsUpgrade=true.
	if err := os.Remove(installedKernel); err != nil {
		t.Fatal(err)
	}
	if !mgr.BinaryStatus(base).NeedsUpgrade {
		t.Fatal("expected NeedsUpgrade=true when installed mihomo.exe is missing")
	}

	// 4. Mismatched service hash -> NeedsUpgrade=true.
	if err := os.WriteFile(stagedExe, []byte("new-binary-v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	stDiff := mgr.BinaryStatus(base)
	if !stDiff.NeedsUpgrade {
		t.Fatalf("expected NeedsUpgrade=true on mismatched hash, got %+v", stDiff)
	}
	if stDiff.StagedHash == "" || stDiff.InstalledHash == "" || stDiff.StagedHash == stDiff.InstalledHash {
		t.Fatalf("expected differing non-empty hashes, got %+v", stDiff)
	}

	// 5. Missing installed exe -> NeedsUpgrade=false (never false-positive).
	missingInstalled := filepath.Join(base, "missing", "starline-svc.exe")
	mgrMissingInstalled := NewManager(
		WithBinaryLocator(func(string) (string, string) { return stagedExe, kernelExe }),
		WithStagedSvcPath(missingInstalled),
		WithPlatformSupported(true),
	)
	stMissing := mgrMissingInstalled.BinaryStatus(base)
	if stMissing.NeedsUpgrade || stMissing.InstalledSvcPath != "" || stMissing.InstalledHash != "" {
		t.Fatalf("expected no upgrade / empty installed fields when not installed, got %+v", stMissing)
	}
	if stMissing.StagedHash == "" {
		t.Fatalf("expected StagedHash populated even when installed exe missing, got %+v", stMissing)
	}

	// 6. Missing staged exe -> NeedsUpgrade=false.
	mgrNoStaged := NewManager(
		WithBinaryLocator(func(string) (string, string) { return "", kernelExe }),
		WithStagedSvcPath(installedExe),
		WithPlatformSupported(true),
	)
	stNoStaged := mgrNoStaged.BinaryStatus(base)
	if stNoStaged.NeedsUpgrade || stNoStaged.StagedHash != "" {
		t.Fatalf("expected NeedsUpgrade=false and empty StagedHash when candidate missing, got %+v", stNoStaged)
	}
}

func TestManagedKernelInstallValidatesBeforeElevation(t *testing.T) {
	base := t.TempDir()
	svc := filepath.Join(base, "starline-svc.exe")
	kernel := filepath.Join(base, "core", "mihomo.exe")
	if err := os.Mkdir(filepath.Dir(kernel), 0700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{svc, kernel} {
		if err := os.WriteFile(p, []byte("unverified"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	elev := &fakeElevator{}
	mgr := NewManager(WithDataDir(base), WithElevator(elev), WithPlatformSupported(true),
		WithBinaryLocator(func(string) (string, string) { return svc, kernel }),
		WithCurrentSID(func() (string, error) { return "S-1-5-21-100-200-300-1001", nil }),
		WithCallerDir(func() (string, error) { return base, nil }))
	if mgr.BinaryStatus(base).CanOneClickInstall {
		t.Fatal("unverified managed kernel advertised for install")
	}
	if err := mgr.Install(t.Context(), InstallOptions{}); !errors.Is(err, ErrInvalidArg) || len(elev.calls) != 0 {
		t.Fatalf("unverified managed kernel: err=%v, calls=%v", err, elev.calls)
	}
	// A trusted, explicitly selected local binary is a separate installation path.
	if err := mgr.Install(t.Context(), InstallOptions{KernelExe: kernel}); err != nil || len(elev.calls) != 1 || slices.Contains(elev.calls[0].args, "--verify-managed-kernel") {
		t.Fatalf("explicit custom kernel: err=%v, calls=%v", err, elev.calls)
	}
	t.Run("pinned release", func(t *testing.T) {
		path := os.Getenv("STARLINE_TEST_MIHOMO_ZIP")
		if path == "" || runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
			t.Skip("requires pinned ZIP on Windows amd64")
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := os.Remove(kernel); err != nil {
			t.Fatal(err)
		}
		if err := coreinstall.Install(t.Context(), base, f); err != nil {
			t.Fatal(err)
		}
		if !mgr.BinaryStatus(base).CanOneClickInstall {
			t.Fatal("verified kernel not offered for installation")
		}
		if err := mgr.Install(t.Context(), InstallOptions{}); err != nil || len(elev.calls) != 2 || !slices.Contains(elev.calls[1].args, "--verify-managed-kernel") || !slices.Contains(elev.calls[1].args, "--reinstall") {
			t.Fatalf("verified reinstall: err=%v, calls=%v", err, elev.calls)
		}
	})
}
