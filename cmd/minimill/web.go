package main

import (
	"io/fs"

	"github.com/Yud/minimill/web"
)

// webFiles returns the GUI's built files, served by the daemon, or nil when
// the binary was built without them (`make build` builds them in).
func webFiles() fs.FS { return web.Files() }
