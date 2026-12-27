//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	"golang.org/x/sys/windows/svc/eventlog"
	"golang.org/x/sys/windows/svc/mgr"
	"gopkg.in/natefinch/lumberjack.v2"

	"starline/internal/svcpipc"
	"starline/internal/svcproto"
)

const (
	createNoWindow = windows.CREATE_NO_WINDOW

	// Service log rotation parameters for Session 0 background runs.
	serviceLogFileName   = "starline-svc.log"
	serviceLogMaxSizeMB  = 5
	serviceLogMaxBackups = 2

	// Standard Win32 power broadcast event types (winuser.h).
	pbtAPMSuspend           = 0x0004
	pbtAPMResumeSuspend     = 0x0007
	pbtAPMPowerStatusChange = 0x000A
	pbtAPMResumeAutomatic   = 0x0012
	pbtPowerSettingChange   = 0x8013
)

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

func openRegularNoFollow(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(
		p,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_SEQUENTIAL_SCAN,
		0,
	)
	if err != nil {
		return nil, err
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("source %q must not be a symlink or reparse point", path)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("source %q is a directory", path)
	}
	return os.NewFile(uintptr(h), path), nil
}

func reportServiceEventLog(isSvc bool, msg string) {
	if !isSvc {
		return
	}
	el, err := eventlog.Open(ServiceName)
	if err != nil {
		return
	}
	defer func() { _ = el.Close() }()
	_ = el.Error(1, msg)
}

// ensureExclusiveRunDir creates dir and restricts its protected DACL strictly to
// SYSTEM and BUILTIN\Administrators when running with sufficient privileges.
func ensureExclusiveRunDir(dir string) error {
	return ensureExclusiveDir(dir)
}

func ensureExclusiveDir(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("resolve dir %q: %w", dir, err)
	}
	if err := checkExistingAncestorsNoReparse(abs); err != nil {
		return fmt.Errorf("directory %q rejected: %w", abs, err)
	}
	reparse, err := isReparsePoint(abs)
	if err != nil {
		return fmt.Errorf("inspect dir %q: %w", abs, err)
	}
	if reparse {
		return fmt.Errorf("directory %q must not be a symlink or reparse point", abs)
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return err
	}
	if err := checkParentDirsNoReparse(abs); err != nil {
		return fmt.Errorf("directory %q rejected: %w", abs, err)
	}
	reparse, err = isReparsePoint(abs)
	if err != nil {
		return fmt.Errorf("re-inspect dir %q: %w", abs, err)
	}
	if reparse {
		return fmt.Errorf("directory %q must not be a symlink or reparse point", abs)
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return fmt.Errorf("stat dir %q: %w", abs, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("path %q is not a regular directory", abs)
	}
	dir = abs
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

func (j *svcJobObject) attachHandle(proc windows.Handle) error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.handle == 0 {
		return errors.New("job object is closed")
	}
	if err := windows.AssignProcessToJobObject(j.handle, proc); err != nil {
		return fmt.Errorf("AssignProcessToJobObject: %w", err)
	}
	return nil
}

func (j *svcJobObject) attach(pid int) error {
	if j == nil {
		return nil
	}
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("OpenProcess(%d): %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(proc) }()
	if err := j.attachHandle(proc); err != nil {
		return fmt.Errorf("attach pid %d: %w", pid, err)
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

type spawnedProcess struct {
	pid      int
	mu       sync.Mutex
	handle   windows.Handle
	closed   bool
	waitDone chan error
}

func (p *spawnedProcess) PID() int {
	if p == nil {
		return 0
	}
	return p.pid
}

func (p *spawnedProcess) Wait() <-chan error {
	if p == nil {
		return nil
	}
	return p.waitDone
}

func (p *spawnedProcess) Kill() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.handle == 0 {
		return nil
	}
	err := windows.TerminateProcess(p.handle, 1)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return nil
	}
	return err
}

func utf16EnvBlock(env []string) (*uint16, error) {
	if len(env) == 0 {
		return nil, nil
	}
	var block []uint16
	for _, entry := range env {
		u, err := windows.UTF16FromString(entry)
		if err != nil {
			return nil, fmt.Errorf("encode environment entry: %w", err)
		}
		block = append(block, u...)
	}
	block = append(block, 0)
	return &block[0], nil
}

// startSuspendedKernelProcess spawns exePath with CREATE_SUSPENDED|CREATE_NO_WINDOW,
// assigns the process handle to job atomically while suspended, resumes the primary
// thread, and immediately closes the thread handle.
func startSuspendedKernelProcess(exePath, runDir string, args, env []string, job *svcJobObject) (*spawnedProcess, error) {
	appPtr, err := windows.UTF16PtrFromString(exePath)
	if err != nil {
		return nil, fmt.Errorf("encode kernel path: %w", err)
	}
	fullArgs := make([]string, 0, len(args)+1)
	fullArgs = append(fullArgs, exePath)
	fullArgs = append(fullArgs, args...)
	cmdLinePtr, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(fullArgs))
	if err != nil {
		return nil, fmt.Errorf("encode kernel command line: %w", err)
	}
	var dirPtr *uint16
	if strings.TrimSpace(runDir) != "" {
		dirPtr, err = windows.UTF16PtrFromString(runDir)
		if err != nil {
			return nil, fmt.Errorf("encode kernel working dir: %w", err)
		}
	}

	flags := uint32(windows.CREATE_NO_WINDOW | windows.CREATE_SUSPENDED)
	var envPtr *uint16
	if env != nil {
		envPtr, err = utf16EnvBlock(env)
		if err != nil {
			return nil, err
		}
		if envPtr != nil {
			flags |= windows.CREATE_UNICODE_ENVIRONMENT
		}
	}

	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESHOWWINDOW
	si.ShowWindow = windows.SW_HIDE

	var pi windows.ProcessInformation
	if err := windows.CreateProcess(appPtr, cmdLinePtr, nil, nil, false, flags, envPtr, dirPtr, &si, &pi); err != nil {
		return nil, fmt.Errorf("CreateProcess: %w", err)
	}

	threadClosed := false
	closeThread := func() {
		if !threadClosed && pi.Thread != 0 {
			threadClosed = true
			_ = windows.CloseHandle(pi.Thread)
		}
	}
	abortProcess := func() {
		closeThread()
		if pi.Process != 0 {
			_ = windows.TerminateProcess(pi.Process, 1)
			_, _ = windows.WaitForSingleObject(pi.Process, 2000)
			_ = windows.CloseHandle(pi.Process)
		}
	}

	if err := job.attachHandle(pi.Process); err != nil {
		abortProcess()
		return nil, fmt.Errorf("attach job object: %w", err)
	}

	ret, err := windows.ResumeThread(pi.Thread)
	if ret == 0xFFFFFFFF {
		abortProcess()
		return nil, fmt.Errorf("ResumeThread: %w", err)
	}
	closeThread()

	p := &spawnedProcess{
		pid:      int(pi.ProcessId),
		handle:   pi.Process,
		waitDone: make(chan error, 1),
	}
	go func() {
		event, waitErr := windows.WaitForSingleObject(p.handle, windows.INFINITE)
		var exitErr error
		if waitErr != nil {
			exitErr = fmt.Errorf("WaitForSingleObject: %w", waitErr)
		} else if event != windows.WAIT_OBJECT_0 {
			exitErr = fmt.Errorf("WaitForSingleObject unexpected event %d", event)
		} else {
			var code uint32
			if gcErr := windows.GetExitCodeProcess(p.handle, &code); gcErr != nil {
				exitErr = fmt.Errorf("GetExitCodeProcess: %w", gcErr)
			} else if code != 0 {
				exitErr = fmt.Errorf("exit status %d", code)
			}
		}
		p.mu.Lock()
		h := p.handle
		p.handle = 0
		p.closed = true
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
		p.mu.Unlock()
		p.waitDone <- exitErr
	}()

	return p, nil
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
	RunDir              string
	KernelExe           string
	AllowedUserSID      string
	AllowedCallerDir    string
	NoStart             bool
	Reinstall           bool
	VerifyManagedKernel bool
}

type winServiceHandler struct {
	cfg     runConfig
	logger  func(level, msg string)
	handler *Handler
	srv     *svcpipc.Server
}

func serviceLogDir(runDir string) string {
	if rd := strings.TrimSpace(runDir); rd != "" {
		if abs, err := filepath.Abs(rd); err == nil && strings.EqualFold(filepath.Base(abs), "run") {
			return filepath.Join(filepath.Dir(abs), "logs")
		}
	}
	return filepath.Join(defaultProgramDataBaseDir(), "logs")
}

func openServiceLogWriter(runDir string, isSvc bool, secureDir func(string) error) (io.Writer, func() error) {
	logDir, err := filepath.Abs(serviceLogDir(runDir))
	if err != nil {
		reportServiceEventLog(isSvc, fmt.Sprintf("resolve log dir failed: %v", err))
		return io.Discard, func() error { return nil }
	}
	if err := secureDir(logDir); err != nil {
		reportServiceEventLog(isSvc, fmt.Sprintf("secure log dir %q failed: %v", logDir, err))
		return io.Discard, func() error { return nil }
	}
	logPath := filepath.Join(logDir, serviceLogFileName)
	reparse, err := isReparsePoint(logPath)
	if err != nil || reparse {
		reportServiceEventLog(isSvc, fmt.Sprintf("log file %q rejected (reparse=%t err=%v)", logPath, reparse, err))
		return io.Discard, func() error { return nil }
	}
	if info, statErr := os.Lstat(logPath); statErr == nil && (info.Mode()&os.ModeSymlink != 0 || info.IsDir()) {
		reportServiceEventLog(isSvc, fmt.Sprintf("log file %q must be a regular file", logPath))
		return io.Discard, func() error { return nil }
	}
	rotator := &lumberjack.Logger{
		Filename:   logPath,
		MaxSize:    serviceLogMaxSizeMB,
		MaxBackups: serviceLogMaxBackups,
		Compress:   false,
	}
	return rotator, rotator.Close
}

func newServiceLogger(runDir string, isSvc bool) (func(level, msg string), func() error) {
	fileWriter, closeFn := openServiceLogWriter(runDir, isSvc, ensureExclusiveDir)
	return serviceLogger(fileWriter, isSvc), closeFn
}

func serviceLogger(fileWriter io.Writer, isSvc bool) func(level, msg string) {
	var out io.Writer = fileWriter
	if !isSvc {
		if fileWriter == io.Discard {
			out = os.Stderr
		} else {
			out = io.MultiWriter(os.Stderr, fileWriter)
		}
	}
	var mu sync.Mutex
	return func(level, msg string) {
		mu.Lock()
		defer mu.Unlock()
		_, _ = fmt.Fprintf(out, "[starline-svc] %s %s: %s\n", time.Now().UTC().Format(time.RFC3339), level, msg)
	}
}

func formatPowerEvent(eventType uint32) string {
	switch eventType {
	case pbtAPMSuspend:
		return "suspend"
	case pbtAPMResumeSuspend:
		return "resume_suspend"
	case pbtAPMResumeAutomatic:
		return "resume_automatic"
	case pbtAPMPowerStatusChange:
		return "power_status_change"
	case pbtPowerSettingChange:
		return "power_setting_change"
	default:
		return fmt.Sprintf("event(%d)", eventType)
	}
}

func formatSessionChange(eventType uint32) string {
	switch eventType {
	case windows.WTS_CONSOLE_CONNECT:
		return "console_connect"
	case windows.WTS_CONSOLE_DISCONNECT:
		return "console_disconnect"
	case windows.WTS_REMOTE_CONNECT:
		return "remote_connect"
	case windows.WTS_REMOTE_DISCONNECT:
		return "remote_disconnect"
	case windows.WTS_SESSION_LOGON:
		return "session_logon"
	case windows.WTS_SESSION_LOGOFF:
		return "session_logoff"
	case windows.WTS_SESSION_LOCK:
		return "session_lock"
	case windows.WTS_SESSION_UNLOCK:
		return "session_unlock"
	case windows.WTS_SESSION_REMOTE_CONTROL:
		return "session_remote_control"
	case windows.WTS_SESSION_CREATE:
		return "session_create"
	case windows.WTS_SESSION_TERMINATE:
		return "session_terminate"
	default:
		return fmt.Sprintf("event(%d)", eventType)
	}
}

func (w *winServiceHandler) Execute(_ []string, req <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	const accepted = svc.AcceptStop | svc.AcceptShutdown | svc.AcceptPowerEvent | svc.AcceptSessionChange
	changes <- svc.Status{State: svc.StartPending}

	// The installer treats Running as the point at which it can remove backups.
	ln, err := w.srv.Listen()
	if err != nil {
		w.logger("error", fmt.Sprintf("ipc listen failed: %v", err))
		return true, 1
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- w.srv.ServeListener(ctx, ln)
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
			// Only an explicit stop/shutdown request is a clean exit.
			return true, 2
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				changes <- c.CurrentStatus
			case svc.PowerEvent:
				w.logger("info", fmt.Sprintf("power event: %s", formatPowerEvent(c.EventType)))
			case svc.SessionChange:
				w.logger("info", fmt.Sprintf("session change: %s", formatSessionChange(c.EventType)))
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
	isSvc, svcErr := svc.IsWindowsService()
	runningAsSvc := svcErr == nil && isSvc
	logger, closeLog := newServiceLogger(cfg.RunDir, runningAsSvc)
	defer func() { _ = closeLog() }()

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
		logger("error", fmt.Sprintf("failed to initialize ipc server: %v", err))
		return err
	}

	if runningAsSvc {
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

func stopAndDeleteService(m *mgr.Mgr, s *mgr.Service, deleteWait time.Duration, requireStopped bool) error {
	var st svc.Status
	var err error
	stopSent := false
	stopDeadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(stopDeadline) {
		st, err = s.Query()
		if err != nil {
			if !requireStopped {
				break
			}
			_ = s.Close()
			return fmt.Errorf("query service %q while waiting to stop: %w", ServiceName, err)
		}
		if st.State == svc.Stopped {
			break
		}
		// A timed-out start may still be pending and unable to accept Stop.
		// Retry when it reaches a controllable state.
		if !stopSent && st.State != svc.StartPending && st.State != svc.StopPending {
			_, controlErr := s.Control(svc.Stop)
			stopSent = controlErr == nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	if requireStopped && (err != nil || st.State != svc.Stopped) {
		_ = s.Close()
		return fmt.Errorf("service %q did not reach stopped state before reinstall (state=%d err=%v)", ServiceName, st.State, err)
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

type serviceStarter interface {
	Start(...string) error
	Query() (svc.Status, error)
}

// Start only asks SCM to launch the service. Keep the previous binaries until
// the service reports that it has bound its IPC endpoint.
func startAndWait(s serviceStarter, timeout time.Duration) error {
	if err := s.Start(); err != nil {
		return err
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	poll := time.NewTicker(100 * time.Millisecond)
	defer poll.Stop()
	for {
		st, err := s.Query()
		if err != nil {
			return fmt.Errorf("query startup status: %w", err)
		}
		switch st.State {
		case svc.Running:
			return nil
		case svc.StartPending:
		default:
			return fmt.Errorf("service failed to start (state=%d win32=%d service=%d)", st.State, st.Win32ExitCode, st.ServiceSpecificExitCode)
		}
		select {
		case <-deadline.C:
			return fmt.Errorf("service still starting after %s", timeout)
		case <-poll.C:
		}
	}
}

type serviceSnapshot struct {
	config      mgr.Config
	recovery    []mgr.RecoveryAction
	resetPeriod uint32
	running     bool
}

func snapshotService(s *mgr.Service) (*serviceSnapshot, error) {
	cfg, err := s.Config()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.BinaryPathName) == "" {
		return nil, errors.New("previous BinaryPathName is empty")
	}
	actions, err := s.RecoveryActions()
	if err != nil {
		return nil, err
	}
	reset, err := s.ResetPeriod()
	if err != nil {
		return nil, err
	}
	st, err := s.Query()
	if err != nil {
		return nil, err
	}
	return &serviceSnapshot{config: cfg, recovery: actions, resetPeriod: reset, running: st.State == svc.Running || st.State == svc.StartPending}, nil
}

func (prev *serviceSnapshot) restore(m *mgr.Mgr) error {
	prevCfg := prev.config
	namePtr, err := windows.UTF16PtrFromString(ServiceName)
	if err != nil {
		return err
	}
	displayPtr, err := windows.UTF16PtrFromString(prevCfg.DisplayName)
	if err != nil {
		return err
	}
	binPtr, err := windows.UTF16PtrFromString(prevCfg.BinaryPathName)
	if err != nil {
		return err
	}
	var h windows.Handle
	for attempt := 0; attempt < 10; attempt++ {
		h, err = windows.CreateService(
			m.Handle,
			namePtr,
			displayPtr,
			windows.SERVICE_ALL_ACCESS,
			prevCfg.ServiceType,
			prevCfg.StartType,
			prevCfg.ErrorControl,
			binPtr,
			nil, nil, nil, nil, nil,
		)
		if err == nil {
			break
		}
		if !errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) || attempt == 9 {
			return fmt.Errorf("recreate previous service %q: %w", ServiceName, err)
		}
		time.Sleep(300 * time.Millisecond)
	}
	s := &mgr.Service{Name: ServiceName, Handle: h}
	defer func() { _ = s.Close() }()
	if err := s.UpdateConfig(prevCfg); err != nil {
		return fmt.Errorf("restore configuration: %w", err)
	}
	var errs []error
	if len(prev.recovery) > 0 {
		if err := s.SetRecoveryActions(prev.recovery, prev.resetPeriod); err != nil {
			errs = append(errs, fmt.Errorf("restore recovery actions: %w", err))
		}
	}
	if prev.running {
		if err := startAndWait(s, 15*time.Second); err != nil {
			errs = append(errs, fmt.Errorf("restart previous service: %w", err))
		}
	}
	return errors.Join(errs...)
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
	var previous *serviceSnapshot
	if s, openErr := m.OpenService(ServiceName); openErr == nil {
		if !cfg.Reinstall {
			_ = s.Close()
			return fmt.Errorf("service %q already exists (use --reinstall or run uninstall first)", ServiceName)
		}
		previous, err = snapshotService(s)
		if err != nil {
			_ = s.Close()
			return fmt.Errorf("snapshot previous service before reinstall: %w", err)
		}
		existing = s
	} else if !errors.Is(openErr, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return fmt.Errorf("open service %q: %w", ServiceName, openErr)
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

	if cfg.VerifyManagedKernel {
		if err := pending.verifyManagedKernel(); err != nil {
			pending.cleanup()
			if existing != nil {
				_ = existing.Close()
			}
			return fmt.Errorf("verify staged managed kernel: %w", err)
		}
	}
	if existing != nil {
		// Stop and delete only after new assets are staged and validated, and abort
		// without deleting if the existing service refuses to reach STOPPED.
		if err := stopAndDeleteService(m, existing, 10*time.Second, true); err != nil {
			pending.cleanup()
			return fmt.Errorf("reinstall cleanup failed: %w", err)
		}
	}

	if err := pending.promote(); err != nil {
		// promote performs its own rollback. A remaining backup or promoted
		// target means restoration failed and the binaries no longer match.
		for _, pair := range pending.pairs {
			if pair.backup != "" || pair.promoted {
				return fmt.Errorf("incomplete asset rollback, previous service not restarted: %w", err)
			}
		}
		if previous != nil {
			if restoreErr := previous.restore(m); restoreErr != nil {
				return errors.Join(fmt.Errorf("promote staged binaries: %w", err), fmt.Errorf("restore previous service: %w", restoreErr))
			}
		}
		return fmt.Errorf("promote staged binaries: %w", err)
	}
	staged := pending.stagedAssets

	rollbackAll := func(cause error, created *mgr.Service) error {
		errs := []error{cause}
		if created != nil {
			if delErr := stopAndDeleteService(m, created, 10*time.Second, true); delErr != nil {
				errs = append(errs, fmt.Errorf("cleanup failed service registration: %w", delErr))
				// Never overwrite binaries while the replacement may be running.
				return errors.Join(errs...)
			}
		}
		if restoreErrs := pending.rollback(); len(restoreErrs) != 0 {
			// Never start the previous service against a mix of old and new assets.
			return errors.Join(append(errs, restoreErrs...)...)
		}
		if previous != nil {
			if restoreErr := previous.restore(m); restoreErr != nil {
				errs = append(errs, fmt.Errorf("restore previous service: %w", restoreErr))
			}
		}
		return errors.Join(errs...)
	}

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
			return rollbackAll(fmt.Errorf("create service %q: %w", ServiceName, err), nil)
		}
		time.Sleep(300 * time.Millisecond)
	}

	if err := s.SetRecoveryActions(defaultRecoveryActions(), defaultRecoveryResetPeriod); err != nil {
		return rollbackAll(fmt.Errorf("configure service recovery actions for %q: %w", ServiceName, err), s)
	}

	if !cfg.NoStart {
		if err := startAndWait(s, 15*time.Second); err != nil {
			return rollbackAll(fmt.Errorf("start service %q: %w", ServiceName, err), s)
		}
	}
	_ = s.Close()
	pending.commit()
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
		if err := stopAndDeleteService(m, s, 5*time.Second, false); err != nil {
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
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return "not_installed", nil
		}
		return "", fmt.Errorf("open service %q: %w", ServiceName, err)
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
