//go:build embed_web

package main

import (
	"io/fs"

	webassets "starline/web"
)

func embeddedWebFS() fs.FS {
	return webassets.DistFS()
}
