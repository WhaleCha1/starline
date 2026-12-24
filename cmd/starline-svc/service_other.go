//go:build !windows

package main

import (
	"context"
	"errors"
	"os/exec"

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

func ensureExclusiveRunDir(dir string) error {
	return errWindowsOnly
}

type svcJobObject struct{}

func newSvcJobObject() (*svcJobObject, error) { return &svcJobObject{}, nil }
func (*svcJobObject) attach(int) error       { return nil }
func (*svcJobObject) close() error           { return nil }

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
	RunDir           string
	KernelExe        string
	AllowedUserSID   string
	AllowedCallerDir string
	NoStart          bool
	Reinstall        bool
}

func runService(runConfig) error          { return errWindowsOnly }
func installService(installConfig) error  { return errWindowsOnly }
func uninstallService() error             { return errWindowsOnly }
func queryServiceStatus() (string, error) { return "unsupported_platform", errWindowsOnly }
