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

func defaultRunDir() string {
	pd := strings.TrimSpace(os.Getenv("ProgramData"))
	if pd == "" {
		pd = `C:\ProgramData`
	}
	return filepath.Join(pd, "starline", "run")
}

// ensureExclusiveRunDir creates dir and restricts its protected DACL strictly to
// SYSTEM and BUILTIN\Administrators when running with sufficient privileges.
func ensureExclusiveRunDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// Protected DACL: SYSTEM and Administrators full control, inherited by files/subdirs.
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return fmt.Errorf("build runDir security descriptor: %w", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("extract runDir DACL: %w", err)
	}
	err = windows.SetNamedSecurityInfo(
		dir,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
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

func installService(cfg installConfig) error {
	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable path: %w", err)
	}
	exePath, err = filepath.Abs(exePath)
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
		callerDir = filepath.Dir(exePath)
	}
	runDir := strings.TrimSpace(cfg.RunDir)
	if runDir == "" {
		runDir = defaultRunDir()
	}
	if err := ensureExclusiveRunDir(runDir); err != nil {
		return fmt.Errorf("create exclusive run dir: %w", err)
	}

	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect SCM: %w", err)
	}
	defer func() { _ = m.Disconnect() }()

	if existing, openErr := m.OpenService(ServiceName); openErr == nil {
		_ = existing.Close()
		return fmt.Errorf("service %q already exists (run uninstall first)", ServiceName)
	}

	args := []string{
		"run",
		"--run-dir", runDir,
		"--allowed-user-sid", userSID,
		"--allowed-caller-dir", callerDir,
	}
	if strings.TrimSpace(cfg.KernelExe) != "" {
		args = append(args, "--kernel-exe", cfg.KernelExe)
	}

	s, err := m.CreateService(ServiceName, exePath, mgr.Config{
		DisplayName: "Starline Privileged Kernel Service",
		Description: "Manages the local Starline Mihomo kernel and TUN interface over a restricted Named Pipe.",
		StartType:   mgr.StartAutomatic,
	}, args...)
	if err != nil {
		return fmt.Errorf("create service %q: %w", ServiceName, err)
	}
	defer func() { _ = s.Close() }()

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
		return fmt.Errorf("open service %q: %w", ServiceName, err)
	}
	defer func() { _ = s.Close() }()

	st, err := s.Query()
	if err == nil && st.State != svc.Stopped && st.State != svc.StopPending {
		_, _ = s.Control(svc.Stop)
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		st, err = s.Query()
		if err != nil || st.State == svc.Stopped {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}

	if err := s.Delete(); err != nil {
		return fmt.Errorf("delete service %q: %w", ServiceName, err)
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
