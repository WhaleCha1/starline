//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"starline/internal/svcpipc"
	"starline/internal/svcproto"
)

const createNoWindow = 0x08000000

func defaultProgramDataBaseDir() string {
	pd := strings.TrimSpace(os.Getenv("ProgramData"))
	if pd == "" {
		pd = `C:\ProgramData`
	}
	return filepath.Join(pd, "starline")
}

func defaultBinDir() string {
	return filepath.Join(defaultProgramDataBaseDir(), "bin")
}

func defaultRunDir() string {
	return filepath.Join(defaultProgramDataBaseDir(), "run")
}

func isReparsePoint(path string) (bool, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return false, nil
		}
		return false, err
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0, nil
}

// ensureExclusiveRunDir creates dir and restricts its protected DACL strictly to
// SYSTEM and BUILTIN\Administrators when running with sufficient privileges.
func ensureExclusiveRunDir(dir string) error {
	return ensureExclusiveDir(dir)
}

func ensureExclusiveDir(dir string) error {
	reparse, err := isReparsePoint(dir)
	if err != nil {
		return fmt.Errorf("inspect dir %q: %w", dir, err)
	}
	if reparse {
		return fmt.Errorf("directory %q must not be a symlink or reparse point", dir)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	reparse, err = isReparsePoint(dir)
	if err != nil {
		return fmt.Errorf("re-inspect dir %q: %w", dir, err)
	}
	if reparse {
		return fmt.Errorf("directory %q must not be a symlink or reparse point", dir)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("stat dir %q: %w", dir, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("path %q is not a regular directory", dir)
	}
	// Take ownership (BUILTIN\Administrators) and enforce a protected DACL granting full
	// control strictly to SYSTEM and BUILTIN\Administrators (inherited by files/subdirs).
	// Taking ownership defeats pre-created %ProgramData% directory LPE where a low-privilege
	// creator would otherwise retain implicit WRITE_DAC.
	sd, err := windows.SecurityDescriptorFromString("O:BAG:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return fmt.Errorf("build directory security descriptor: %w", err)
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return fmt.Errorf("extract directory owner SID: %w", err)
	}
	group, _, err := sd.Group()
	if err != nil || group == nil {
		return fmt.Errorf("extract directory group SID: %w", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("extract directory DACL: %w", err)
	}
	err = windows.SetNamedSecurityInfo(
		dir,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.GROUP_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		owner,
		group,
		dacl,
		nil,
	)
	if err != nil {
		return fmt.Errorf("SetNamedSecurityInfo(%q): %w", dir, err)
	}
	return nil
}

type svcJobObject struct {
	mu     sync.Mutex
	handle windows.Handle
}

func newSvcJobObject() (*svcJobObject, error) {
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("CreateJobObject: %w", err)
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(
		h,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("SetInformationJobObject: %w", err)
	}
	return &svcJobObject{handle: h}, nil
}

func (j *svcJobObject) attach(pid int) error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	h := j.handle
	j.mu.Unlock()
	if h == 0 {
		return errors.New("job object is closed")
	}
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("OpenProcess(%d): %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(proc) }()
	if err := windows.AssignProcessToJobObject(h, proc); err != nil {
		return fmt.Errorf("AssignProcessToJobObject(%d): %w", pid, err)
	}
	return nil
}

func (j *svcJobObject) close() error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	h := j.handle
	j.handle = 0
	j.mu.Unlock()
	if h == 0 {
		return nil
	}
	return windows.CloseHandle(h)
}

func configureHiddenProc(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
}

type defaultUWPExempter struct{}

func (defaultUWPExempter) SetExempt(ctx context.Context, packageFamily string, enable bool) (svcproto.UWPExemptResult, error) {
	if err := svcproto.ValidatePackageFamilyName(packageFamily); err != nil {
		return svcproto.UWPExemptResult{}, err
	}
	flag := "-a"
	if !enable {
		flag = "-d"
	}
	// Pass arguments strictly as separate argv entries (never via cmd.exe /c).
	cmd := exec.CommandContext(ctx, "CheckNetIsolation.exe", "LoopbackExempt", flag, "-n="+packageFamily)
	configureHiddenProc(cmd)
	out, err := cmd.CombinedOutput()
	msg := strings.TrimSpace(string(out))
	if err != nil {
		return svcproto.UWPExemptResult{}, fmt.Errorf("CheckNetIsolation failed: %v (%s)", err, msg)
	}
	return svcproto.UWPExemptResult{
		PackageFamily: packageFamily,
		Enabled:       enable,
		Message:       msg,
	}, nil
}

type runConfig struct {
	PipeName         string
	RunDir           string
	KernelExe        string
	AllowedUserSID   string
	AllowedCallerDir string
	ControllerPort   int
	AllowTUN         bool
}

type installConfig struct {
	RunDir           string
	KernelExe        string
	AllowedUserSID   string
	AllowedCallerDir string
	NoStart          bool
	Reinstall        bool
}

type winServiceHandler struct {
	cfg     runConfig
	logger  func(level, msg string)
	handler *Handler
	srv     *svcpipc.Server
}

func (w *winServiceHandler) Execute(_ []string, req <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	const accepted = svc.AcceptStop | svc.AcceptShutdown
	changes <- svc.Status{State: svc.StartPending}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- w.srv.Serve(ctx)
	}()

	changes <- svc.Status{State: svc.Running, Accepts: accepted}

	for {
		select {
		case err := <-errCh:
			if err != nil {
				w.logger("error", fmt.Sprintf("ipc server exited: %v", err))
			}
			changes <- svc.Status{State: svc.StopPending}
			stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = w.handler.Shutdown(stopCtx)
			stopCancel()
			return false, 0
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				changes <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				changes <- svc.Status{State: svc.StopPending}
				cancel()
				_ = w.srv.Close()
				stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = w.handler.Shutdown(stopCtx)
				stopCancel()
				return false, 0
			}
		}
	}
}

func runService(cfg runConfig) error {
	logger := func(level, msg string) {
		fmt.Fprintf(os.Stderr, "[starline-svc] %s %s: %s\n", time.Now().UTC().Format(time.RFC3339), level, msg)
	}
	h := NewHandler(HandlerConfig{
		RunDir:         cfg.RunDir,
		KernelExe:      cfg.KernelExe,
		ControllerPort: cfg.ControllerPort,
		AllowTUN:       cfg.AllowTUN,
		Logger:         logger,
	})
	srv, err := svcpipc.NewServer(svcpipc.ServerOptions{
		PipeName:         cfg.PipeName,
		AllowedUserSID:   cfg.AllowedUserSID,
		AllowedCallerDir: cfg.AllowedCallerDir,
		Logger:           logger,
		Handler:          h.Handle,
	})
	if err != nil {
		return err
	}

	isSvc, err := svc.IsWindowsService()
	if err == nil && isSvc {
		return svc.Run(ServiceName, &winServiceHandler{
			cfg:     cfg,
			logger:  logger,
			handler: h,
			srv:     srv,
		})
	}

	// Interactive console mode for diagnostics/debugging.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger("info", fmt.Sprintf("running interactively on pipe=%s runDir=%s", cfg.PipeName, cfg.RunDir))
	serveErr := srv.Serve(ctx)
	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = h.Shutdown(stopCtx)
	return serveErr
}

func stopAndDeleteService(m *mgr.Mgr, s *mgr.Service, deleteWait time.Duration) error {
	st, err := s.Query()
	if err == nil && st.State != svc.Stopped && st.State != svc.StopPending {
		_, _ = s.Control(svc.Stop)
	}
	stopDeadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(stopDeadline) {
		st, err = s.Query()
		if err != nil || st.State == svc.Stopped {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}

	if err := s.Delete(); err != nil {
		_ = s.Close()
		return fmt.Errorf("delete service %q: %w", ServiceName, err)
	}
	_ = s.Close()

	if deleteWait > 0 {
		delDeadline := time.Now().Add(deleteWait)
		for time.Now().Before(delDeadline) {
			check, openErr := m.OpenService(ServiceName)
			if openErr != nil {
				break
			}
			_ = check.Close()
			time.Sleep(200 * time.Millisecond)
		}
	}
	return nil
}

const defaultRecoveryResetPeriod uint32 = 86400

func defaultRecoveryActions() []mgr.RecoveryAction {
	return []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 15 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
	}
}

func installService(cfg installConfig) error {
	srcExePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable path: %w", err)
	}
	srcExePath, err = filepath.Abs(srcExePath)
	if err != nil {
		return err
	}

	userSID := strings.TrimSpace(cfg.AllowedUserSID)
	if userSID == "" {
		userSID, err = svcpipc.CurrentProcessUserSID()
		if err != nil {
			return fmt.Errorf("detect installing user SID: %w", err)
		}
	}
	if _, err := svcpipc.BuildPipeSDDL(userSID); err != nil {
		return err
	}

	callerDir := strings.TrimSpace(cfg.AllowedCallerDir)
	if callerDir == "" {
		callerDir = filepath.Dir(srcExePath)
	}
	callerDir, err = filepath.Abs(callerDir)
	if err != nil {
		return fmt.Errorf("resolve caller dir: %w", err)
	}

	baseDir := defaultProgramDataBaseDir()
	binDir := defaultBinDir()
	runDir := strings.TrimSpace(cfg.RunDir)
	if runDir == "" {
		runDir = defaultRunDir()
	} else {
		runDir, err = filepath.Abs(runDir)
		if err != nil {
			return fmt.Errorf("resolve run dir: %w", err)
		}
	}

	// Validate source files (including parent directory reparse-point checks)
	// before touching any existing SCM registration.
	srcExePath, err = validateRegularSourceFile(srcExePath, "service executable")
	if err != nil {
		return err
	}
	srcKernelExe := strings.TrimSpace(cfg.KernelExe)
	if srcKernelExe != "" {
		srcKernelExe, err = validateRegularSourceFile(srcKernelExe, "kernel executable")
		if err != nil {
			return err
		}
	}

	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect SCM: %w", err)
	}
	defer func() { _ = m.Disconnect() }()

	var existing *mgr.Service
	if s, openErr := m.OpenService(ServiceName); openErr == nil {
		if !cfg.Reinstall {
			_ = s.Close()
			return fmt.Errorf("service %q already exists (use --reinstall or run uninstall first)", ServiceName)
		}
		existing = s
	}

	// Harden %ProgramData%\starline parent, binDir, and runDir with SY/BA protected DACL
	// and stage/validate ".new" files BEFORE stopping or deleting any working service.
	if err := ensureExclusiveDir(baseDir); err != nil {
		if existing != nil {
			_ = existing.Close()
		}
		return fmt.Errorf("secure base dir %q: %w", baseDir, err)
	}
	pending, err := stageServiceAssetsToPending(srcExePath, srcKernelExe, binDir, runDir, ensureExclusiveDir)
	if err != nil {
		if existing != nil {
			_ = existing.Close()
		}
		return fmt.Errorf("stage privileged binaries: %w", err)
	}

	if existing != nil {
		// Stop and delete only after new assets are staged and validated so failures
		// leave the previously working service intact.
		if err := stopAndDeleteService(m, existing, 10*time.Second); err != nil {
			pending.cleanup()
			return fmt.Errorf("reinstall cleanup failed: %w", err)
		}
	}

	if err := pending.promote(); err != nil {
		return fmt.Errorf("promote staged binaries: %w", err)
	}
	staged := pending.stagedAssets

	args := []string{
		"run",
		"--run-dir", runDir,
		"--allowed-user-sid", userSID,
		"--allowed-caller-dir", callerDir,
	}
	if staged.KernelExe != "" {
		args = append(args, "--kernel-exe", staged.KernelExe)
	}

	svcCfg := mgr.Config{
		DisplayName: "Starline Privileged Kernel Service",
		Description: "Manages the local Starline Mihomo kernel and TUN interface over a restricted Named Pipe.",
		StartType:   mgr.StartAutomatic,
	}
	var s *mgr.Service
	for attempt := 0; attempt < 10; attempt++ {
		s, err = m.CreateService(ServiceName, staged.ServiceExe, svcCfg, args...)
		if err == nil {
			break
		}
		if !errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) || attempt == 9 {
			return fmt.Errorf("create service %q: %w", ServiceName, err)
		}
		time.Sleep(300 * time.Millisecond)
	}
	defer func() { _ = s.Close() }()

	if err := s.SetRecoveryActions(defaultRecoveryActions(), defaultRecoveryResetPeriod); err != nil {
		return fmt.Errorf("configure service recovery actions for %q: %w", ServiceName, err)
	}

	if !cfg.NoStart {
		if err := s.Start(); err != nil {
			return fmt.Errorf("start service %q: %w", ServiceName, err)
		}
	}
	return nil
}

func uninstallService() error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect SCM: %w", err)
	}
	defer func() { _ = m.Disconnect() }()

	s, err := m.OpenService(ServiceName)
	if err != nil {
		if !errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return fmt.Errorf("open service %q: %w", ServiceName, err)
		}
	} else {
		if err := stopAndDeleteService(m, s, 5*time.Second); err != nil {
			return err
		}
	}

	// Best-effort cleanup of staged binaries and runtime dir (tolerates missing paths
	// and avoids failing uninstall if invoked directly from %ProgramData%\starline\bin).
	for _, rmErr := range cleanupStagedDirs(defaultBinDir(), defaultRunDir()) {
		fmt.Fprintf(os.Stderr, "[starline-svc] cleanup warning: %v\n", rmErr)
	}
	return nil
}

func queryServiceStatus() (string, error) {
	m, err := mgr.Connect()
	if err != nil {
		return "", fmt.Errorf("connect SCM: %w", err)
	}
	defer func() { _ = m.Disconnect() }()

	s, err := m.OpenService(ServiceName)
	if err != nil {
		return "not_installed", nil
	}
	defer func() { _ = s.Close() }()

	st, err := s.Query()
	if err != nil {
		return "", fmt.Errorf("query service %q: %w", ServiceName, err)
	}
	switch st.State {
	case svc.Stopped:
		return "stopped", nil
	case svc.StartPending:
		return "start_pending", nil
	case svc.StopPending:
		return "stop_pending", nil
	case svc.Running:
		return "running", nil
	case svc.ContinuePending:
		return "continue_pending", nil
	case svc.PausePending:
		return "pause_pending", nil
	case svc.Paused:
		return "paused", nil
	default:
		return fmt.Sprintf("unknown(%d)", st.State), nil
	}
}
