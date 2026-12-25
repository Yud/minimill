// Package web holds the GUI's built files, embedded in the binary.
// `make web` builds them into dist/; without that,
// Files returns nil and the daemon serves a page saying so.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// Files returns the built GUI, or nil when the binary was built without it.
func Files() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		return nil
	}
	if _, err := fs.Stat(sub, "index.html"); err != nil {
		return nil
	}
	return sub
}
