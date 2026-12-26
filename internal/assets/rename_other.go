//go:build !windows

package assets

func isTransientRenameErr(error) bool { return false }
