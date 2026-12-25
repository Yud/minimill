package connectorsdk

import (
	"embed"
	"io/fs"
)

// source is this package's own Go files, for `minimill connector new`,
// which copies them into a new connector while the SDK can't be
// downloaded. A connector doesn't need it.
//
//go:embed *.go
var source embed.FS

// Source returns this package's Go files, tests and this file included.
func Source() fs.FS { return source }
