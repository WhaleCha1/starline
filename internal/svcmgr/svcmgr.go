package svcmgr

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"starline/internal/coreinstall"
	"starline/internal/svcpipc"
)

var (
	// ErrUnsupportedPlatform is returned when UAC elevation is requested on non-Windows hosts.
	ErrUnsupportedPlatform = errors.New("privileged service installation is only supported on Windows")
	// ErrCancelled indicates the user dismissed or denied the Windows UAC prompt.
	ErrCancelled = errors.New("administrator elevation was cancelled by the user")
	// ErrBinaryNotFound indicates starline-svc.exe or mihomo.exe could not be located locally.
	ErrBinaryNotFound = errors.New("required service binary not found")
	// ErrInvalidArg indicates an invalid or disallowed argument was passed to Install/Uninstall.
	ErrInvalidArg = errors.New("invalid service manager argument")

	sidPattern = regexp.MustCompile(`^S-1-[0-9]+(?:-[0-9]+)+$`)
)

// BinaryInfo describes the availability of local binaries required for one-click service setup.
type BinaryInfo struct {
	SvcExeFound        bool   `json:"svc_exe_found"`
	KernelExeFound     bool   `json:"kernel_exe_found"`
	CanOneClickInstall bool   `json:"can_one_click_install"`
	SvcExePath         string `json:"svc_exe_path,omitempty"`
	KernelExePath      string `json:"kernel_exe_path,omitempty"`
	InstalledSvcPath   string `json:"installed_svc_path,omitempty"`
	StagedHash         string `json:"staged_hash,omitempty"`
	InstalledHash      string `json:"installed_hash,omitempty"`
	NeedsUpgrade       bool   `json:"needs_upgrade"`
}

// InstallOptions configures a single-UAC elevated service installation.
type InstallOptions struct {
	DataDir          string
	RunDir           string // Optional override passed as --run-dir when non-empty
	SvcExe           string // Optional override; defaults to LocateBinaries(DataDir)
	KernelExe        string // Optional override; defaults to LocateBinaries(DataDir)
	AllowedUserSID   string // Optional override; defaults to svcpipc.CurrentProcessUserSID()
	AllowedCallerDir string // Optional override; defaults to current executable directory
	NoStart          bool
}

// Elevator runs a strictly whitelisted starline-svc invocation with elevated privileges.
// Tests inject a fake Elevator so no real UAC dialog or Windows Service mutation occurs.
type Elevator interface {
	RunElevated(ctx context.Context, exePath string, args []string) error
}

// Manager coordinates binary discovery and single-UAC install/uninstall of starline-svc.
type Manager struct {
	dataDir           string
	elevator          Elevator
	locateFn          func(dataDir string) (svcExe, mihomoExe string)
	currentSIDFn      func() (string, error)
	callerDirFn       func() (string, error)
	platformSupported bool
	stagedSvcPath     string
}

// Option customizes a Manager instance (primarily for dependency injection in tests).
type Option func(*Manager)

// WithDataDir sets the default data directory used by Uninstall and fallback lookups.
func WithDataDir(dataDir string) Option {
	return func(m *Manager) { m.dataDir = dataDir }
}

// WithElevator overrides the platform UAC elevator.
func WithElevator(e Elevator) Option {
	return func(m *Manager) {
		if e != nil {
			m.elevator = e
		}
	}
}

// WithBinaryLocator overrides LocateBinaries.
func WithBinaryLocator(fn func(dataDir string) (string, string)) Option {
	return func(m *Manager) {
		if fn != nil {
			m.locateFn = fn
		}
	}
}

// WithCurrentSID overrides current process user SID lookup.
func WithCurrentSID(fn func() (string, error)) Option {
	return func(m *Manager) {
		if fn != nil {
			m.currentSIDFn = fn
		}
	}
}

// WithCallerDir overrides caller executable directory detection.
func WithCallerDir(fn func() (string, error)) Option {
	return func(m *Manager) {
		if fn != nil {
			m.callerDirFn = fn
		}
	}
}

// WithPlatformSupported overrides platform capability detection (for cross-platform tests).
func WithPlatformSupported(supported bool) Option {
	return func(m *Manager) { m.platformSupported = supported }
}

// WithStagedSvcPath overrides the fallback staged service executable path checked by Uninstall.
func WithStagedSvcPath(path string) Option {
	return func(m *Manager) { m.stagedSvcPath = path }
}

// NewManager creates a Manager configured for the host platform.
func NewManager(opts ...Option) *Manager {
	m := &Manager{
		elevator:          defaultElevator{},
		locateFn:          LocateBinaries,
		currentSIDFn:      svcpipc.CurrentProcessUserSID,
		callerDirFn:       defaultCallerDir,
		platformSupported: platformUACSupported,
		stagedSvcPath:     defaultStagedSvcPath(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

// LocateBinaries searches for starline-svc.exe and mihomo.exe in strict order
// (preferring immutable install locations before user-writable dataDir):
//  1. <exeDir>\core\
//  2. <exeDir>\
//  3. %ProgramFiles%\Starline\
//  4. <dataDir>\core\ (managed kernel only, never an elevation helper)
func LocateBinaries(dataDir string) (svcExe, mihomoExe string) {
	var exeDir string
	if exe, err := os.Executable(); err == nil {
		exeDir = filepath.Dir(exe)
	}
	return locateBinariesInDirs(binarySearchDirs(exeDir, os.Getenv("ProgramFiles")), dataDir)
}

func binarySearchDirs(exeDir, programFiles string) []string {
	var dirs []string
	if d := strings.TrimSpace(exeDir); d != "" {
		dirs = append(dirs, filepath.Join(d, "core"), d)
	}
	if pf := strings.TrimSpace(programFiles); pf != "" {
		dirs = append(dirs, filepath.Join(pf, "Starline"))
	}
	return dirs
}

func locateBinariesInDirs(dirs []string, dataDir string) (svcExe, mihomoExe string) {
	svcNames := svcCandidateNames()
	kernelNames := kernelCandidateNames()

	for _, dir := range dirs {
		if svcExe == "" {
			svcExe = findRegularInDir(dir, svcNames)
		}
		if mihomoExe == "" {
			mihomoExe = findRegularInDir(dir, kernelNames)
		}
		if svcExe != "" && mihomoExe != "" {
			break
		}
	}
	if mihomoExe == "" && strings.TrimSpace(dataDir) != "" {
		mihomoExe = findRegularInDir(filepath.Join(dataDir, "core"), kernelNames)
	}
	return svcExe, mihomoExe
}

func isManagedKernel(dataDir, path string) bool {
	if strings.TrimSpace(dataDir) == "" || path == "" {
		return false
	}
	dir, err := filepath.Abs(filepath.Join(dataDir, "core"))
	return err == nil && strings.EqualFold(dir, filepath.Dir(path))
}

func svcCandidateNames() []string {
	if runtime.GOOS == "windows" {
		return []string{"starline-svc.exe"}
	}
	return []string{"starline-svc.exe", "starline-svc"}
}

func kernelCandidateNames() []string {
	if runtime.GOOS == "windows" {
		return []string{"mihomo.exe"}
	}
	return []string{"mihomo.exe", "mihomo"}
}

func findRegularInDir(dir string, names []string) string {
	d := strings.TrimSpace(dir)
	if d == "" {
		return ""
	}
	for _, name := range names {
		cand := filepath.Join(d, name)
		if isRegularNonSymlink(cand) {
			if abs, err := filepath.Abs(cand); err == nil {
				return abs
			}
			return cand
		}
	}
	return ""
}

func isRegularNonSymlink(path string) bool {
	if reparse, err := isReparsePoint(path); err != nil || reparse {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	return info.Mode().IsRegular()
}

// BinaryStatus inspects whether local binaries required for one-click service installation exist
// and whether an installed starline-svc or adjacent staged mihomo.exe differs from the candidate.
func (m *Manager) BinaryStatus(dataDir string) BinaryInfo {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = m.dataDir
	}
	svcExe, mihomoExe := m.locateFn(dataDir)
	svcFound := svcExe != ""
	kernelFound := mihomoExe != ""
	info := BinaryInfo{
		SvcExeFound:        svcFound,
		KernelExeFound:     kernelFound,
		CanOneClickInstall: m.platformSupported && svcFound && kernelFound,
		SvcExePath:         svcExe,
		KernelExePath:      mihomoExe,
	}
	var candidateHash string
	if info.CanOneClickInstall && isManagedKernel(dataDir, mihomoExe) {
		if err := coreinstall.VerifyBinary(mihomoExe); err != nil {
			info.CanOneClickInstall = false
		} else {
			candidateHash = coreinstall.BinarySHA256
		}
	}
	if svcFound && isRegularNonSymlink(svcExe) {
		if h, err := fileSHA256Hex(svcExe); err == nil {
			info.StagedHash = h
		}
	}
	if m.stagedSvcPath != "" && isRegularNonSymlink(m.stagedSvcPath) {
		info.InstalledSvcPath = m.stagedSvcPath
		if h, err := fileSHA256Hex(m.stagedSvcPath); err == nil {
			info.InstalledHash = h
		}
	}
	if info.StagedHash != "" && info.InstalledHash != "" && info.StagedHash != info.InstalledHash {
		info.NeedsUpgrade = true
	}
	if !info.NeedsUpgrade && svcFound && info.InstalledSvcPath != "" && kernelFound && isRegularNonSymlink(mihomoExe) {
		stagedKernel := filepath.Join(filepath.Dir(info.InstalledSvcPath), "mihomo.exe")
		if !isRegularNonSymlink(stagedKernel) {
			info.NeedsUpgrade = true
		} else if info.CanOneClickInstall {
			if candidateHash == "" {
				candidateHash, _ = fileSHA256Hex(mihomoExe)
			}
			if instHash, err2 := fileSHA256Hex(stagedKernel); err2 == nil && candidateHash != "" && candidateHash != instHash {
				info.NeedsUpgrade = true
			}
		}
	}
	return info
}

func fileSHA256Hex(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Install elevates starline-svc.exe exactly once with strictly whitelisted install arguments.
func (m *Manager) Install(ctx context.Context, opts InstallOptions) error {
	if !m.platformSupported {
		return ErrUnsupportedPlatform
	}
	dataDir := strings.TrimSpace(opts.DataDir)
	if dataDir == "" {
		dataDir = m.dataDir
	}

	locatedSvc, locatedKernel := m.locateFn(dataDir)
	svcExe := strings.TrimSpace(opts.SvcExe)
	if svcExe == "" {
		svcExe = locatedSvc
	}
	kernelExe := strings.TrimSpace(opts.KernelExe)
	if kernelExe == "" {
		kernelExe = locatedKernel
	}

	svcExe, err := validateServiceExe(svcExe)
	if err != nil {
		return err
	}
	kernelExe, err = validateKernelExe(kernelExe)
	if err != nil {
		return err
	}

	managed := strings.TrimSpace(opts.KernelExe) == "" && isManagedKernel(dataDir, kernelExe)
	if managed {
		if err := coreinstall.VerifyBinary(kernelExe); err != nil {
			return fmt.Errorf("%w: verify managed kernel before elevation: %v", ErrInvalidArg, err)
		}
	}

	userSID := strings.TrimSpace(opts.AllowedUserSID)
	if userSID == "" {
		userSID, err = m.currentSIDFn()
		if err != nil {
			return fmt.Errorf("detect current user SID: %w", err)
		}
	}
	if err := validateSID(userSID); err != nil {
		return err
	}

	callerDir := strings.TrimSpace(opts.AllowedCallerDir)
	if callerDir == "" {
		callerDir, err = m.callerDirFn()
		if err != nil {
			return fmt.Errorf("detect caller directory: %w", err)
		}
	}
	callerDir, err = validateCleanArgPath(callerDir, "allowed-caller-dir")
	if err != nil {
		return err
	}

	args := []string{
		"install",
		"--reinstall",
		"--allowed-user-sid", userSID,
		"--allowed-caller-dir", callerDir,
		"--kernel-exe", kernelExe,
	}
	if managed {
		args = append(args, "--verify-managed-kernel")
	}
	if strings.TrimSpace(opts.RunDir) != "" {
		runDir, err := validateCleanArgPath(opts.RunDir, "run-dir")
		if err != nil {
			return err
		}
		args = append(args, "--run-dir", runDir)
	}
	if opts.NoStart {
		args = append(args, "--no-start")
	}

	return m.elevator.RunElevated(ctx, svcExe, args)
}

// Uninstall elevates starline-svc.exe exactly once with the strict "uninstall" command.
// It prefers the SY/BA-protected staged service binary over user-writable lookup locations.
func (m *Manager) Uninstall(ctx context.Context) error {
	if !m.platformSupported {
		return ErrUnsupportedPlatform
	}
	svcExe := ""
	if m.stagedSvcPath != "" && isRegularNonSymlink(m.stagedSvcPath) {
		svcExe = m.stagedSvcPath
	} else {
		svcExe, _ = m.locateFn(m.dataDir)
	}
	svcExe, err := validateServiceExe(svcExe)
	if err != nil {
		return err
	}
	return m.elevator.RunElevated(ctx, svcExe, []string{"uninstall"})
}

func checkParentDirsNoReparse(absPath string) error {
	dir := filepath.Dir(absPath)
	for {
		reparse, err := isReparsePoint(dir)
		if err != nil {
			return fmt.Errorf("%w: inspect parent dir %q: %v", ErrInvalidArg, dir, err)
		}
		if reparse {
			return fmt.Errorf("%w: parent dir %q must not be a symlink or reparse point", ErrInvalidArg, dir)
		}
		info, err := os.Lstat(dir)
		if err != nil {
			return fmt.Errorf("%w: stat parent dir %q: %v", ErrInvalidArg, dir, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: parent dir %q must not be a symlink", ErrInvalidArg, dir)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return nil
}

func validateServiceExe(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", fmt.Errorf("%w: starline-svc executable", ErrBinaryNotFound)
	}
	p, err := validateCleanArgPath(raw, "service executable")
	if err != nil {
		return "", err
	}
	base := strings.ToLower(filepath.Base(p))
	allowed := base == "starline-svc.exe" || (runtime.GOOS != "windows" && base == "starline-svc")
	if !allowed {
		return "", fmt.Errorf("%w: unexpected service executable name %q", ErrInvalidArg, filepath.Base(p))
	}
	if !isRegularNonSymlink(p) {
		return "", fmt.Errorf("%w: %s", ErrBinaryNotFound, p)
	}
	if err := checkParentDirsNoReparse(p); err != nil {
		return "", err
	}
	return p, nil
}

func validateKernelExe(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", fmt.Errorf("%w: mihomo executable", ErrBinaryNotFound)
	}
	p, err := validateCleanArgPath(raw, "kernel executable")
	if err != nil {
		return "", err
	}
	if !isRegularNonSymlink(p) {
		return "", fmt.Errorf("%w: %s", ErrBinaryNotFound, p)
	}
	if err := checkParentDirsNoReparse(p); err != nil {
		return "", err
	}
	return p, nil
}

func validateSID(sid string) error {
	s := strings.TrimSpace(sid)
	if hasUnsafeArgChars(s) || !sidPattern.MatchString(s) {
		return fmt.Errorf("%w: invalid Windows SID %q", ErrInvalidArg, sid)
	}
	return nil
}

func validateCleanArgPath(raw, label string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("%w: empty %s", ErrInvalidArg, label)
	}
	if hasUnsafeArgChars(s) {
		return "", fmt.Errorf("%w: %s contains disallowed characters", ErrInvalidArg, label)
	}
	abs, err := filepath.Abs(s)
	if err != nil {
		return "", fmt.Errorf("%w: invalid %s: %v", ErrInvalidArg, label, err)
	}
	return filepath.Clean(abs), nil
}

func hasUnsafeArgChars(s string) bool {
	if strings.ContainsAny(s, "\"\r\n\x00") {
		return true
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func defaultCallerDir() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Dir(exe), nil
}

// joinEscapedWinArgs formats argv entries into a Windows command line strictly
// following CommandLineToArgvW quoting rules (including trailing backslash escaping).
func joinEscapedWinArgs(args []string) string {
	parts := make([]string, len(args))
	for i, arg := range args {
		parts[i] = escapeWinArg(arg)
	}
	return strings.Join(parts, " ")
}

func escapeWinArg(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\"") {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	backslashes := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' {
			backslashes++
			continue
		}
		if c == '"' {
			for j := 0; j < backslashes*2+1; j++ {
				b.WriteByte('\\')
			}
			b.WriteByte('"')
			backslashes = 0
			continue
		}
		for j := 0; j < backslashes; j++ {
			b.WriteByte('\\')
		}
		backslashes = 0
		b.WriteByte(c)
	}
	for j := 0; j < backslashes*2; j++ {
		b.WriteByte('\\')
	}
	b.WriteByte('"')
	return b.String()
}
