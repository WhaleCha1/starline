//go:build !windows

package svcmgr

import "context"

const platformUACSupported = false

func defaultStagedSvcPath() string {
	return ""
}

type defaultElevator struct{}

func (defaultElevator) RunElevated(context.Context, string, []string) error {
	return ErrUnsupportedPlatform
}
