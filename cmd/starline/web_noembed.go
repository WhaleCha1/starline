//go:build !embed_web

package main

import "io/fs"

func embeddedWebFS() fs.FS {
	return nil
}
