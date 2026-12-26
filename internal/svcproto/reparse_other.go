//go:build !windows

package svcproto

func isReparsePoint(string) (bool, error) {
	return false, nil
}
