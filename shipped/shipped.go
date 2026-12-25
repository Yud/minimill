// Package shipped holds the workflows, shared steps and agents built into
// the binary, laid out like
// ~/.minimill. They're accepted with the binary.
package shipped

import (
	"embed"
	"io/fs"
)

//go:embed workflows steps agents
var files embed.FS

// FS returns the shipped files.
func FS() fs.FS { return files }
