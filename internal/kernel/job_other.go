//go:build !windows

package kernel

import "os/exec"

type jobObject struct{}

func newJobObject() (*jobObject, error) {
	return &jobObject{}, nil
}

func (j *jobObject) attach(int) error {
	return nil
}

func (j *jobObject) close() error {
	return nil
}

func configureHiddenProc(*exec.Cmd) {}
