//go:build !windows

package svcmgr

import "context"

const platformUACSupported = false

func defaultStagedSvcPath() string {
	return ""
}

func isReparsePoint(string) (bool, error) {
	return false, nil
}

type defaultElevator struct{}

func (defaultElevator) RunElevated(context.Context, string, []string) error {
	return ErrUnsupportedPlatform
}
