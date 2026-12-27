//go:build !windows

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"

	"starline/internal/svcproto"
)

var errWindowsOnly = errors.New("starline-svc Windows service management is only supported on Windows")

func defaultProgramDataBaseDir() string {
	return "/var/lib/starline"
}

func defaultBinDir() string {
	return "/var/lib/starline/bin"
}

func defaultRunDir() string {
	return "/var/lib/starline/run"
}

func isReparsePoint(string) (bool, error) {
	return false, nil
}

func openRegularNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
}

func ensureExclusiveRunDir(dir string) error {
	return errWindowsOnly
}

type svcJobObject struct{}

func newSvcJobObject() (*svcJobObject, error) { return &svcJobObject{}, nil }
func (*svcJobObject) attach(int) error        { return nil }
func (*svcJobObject) close() error            { return nil }

type spawnedProcess struct {
	cmd      *exec.Cmd
	waitDone chan error
}

func (p *spawnedProcess) PID() int {
	if p != nil && p.cmd != nil && p.cmd.Process != nil {
		return p.cmd.Process.Pid
	}
	return 0
}

func (p *spawnedProcess) Wait() <-chan error {
	if p == nil {
		return nil
	}
	return p.waitDone
}

func (p *spawnedProcess) Kill() error {
	if p != nil && p.cmd != nil && p.cmd.Process != nil {
		return p.cmd.Process.Kill()
	}
	return nil
}

func startSuspendedKernelProcess(exePath, runDir string, args, env []string, _ *svcJobObject) (*spawnedProcess, error) {
	cmd := exec.Command(exePath, args...)
	cmd.Dir = runDir
	if env != nil {
		cmd.Env = env
	}
	configureHiddenProc(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()
	return &spawnedProcess{cmd: cmd, waitDone: waitDone}, nil
}

func configureHiddenProc(*exec.Cmd) {}

type defaultUWPExempter struct{}

func (defaultUWPExempter) SetExempt(context.Context, string, bool) (svcproto.UWPExemptResult, error) {
	return svcproto.UWPExemptResult{}, errWindowsOnly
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

func runService(runConfig) error          { return errWindowsOnly }
func installService(installConfig) error  { return errWindowsOnly }
func uninstallService() error             { return errWindowsOnly }
func queryServiceStatus() (string, error) { return "unsupported_platform", errWindowsOnly }
