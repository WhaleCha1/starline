//go:build !windows

package coreinstall

import "os"

func reparse(info os.FileInfo) bool { return info.Mode()&os.ModeSymlink != 0 }

func moveNoReplace(core *os.Root, tmp string) error { return core.Link(tmp, target) }
