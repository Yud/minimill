// Package schema holds the connector contract as schemas, embedded in the
// binary: manifest.schema.json, a JSON Schema for the manifest, and
// protocol.openrpc.json, an OpenRPC document for the methods, their
// parameters and results, and the error codes.
package schema

import (
	"embed"
	"io/fs"
)

// The files' names.
const (
	Manifest = "manifest.schema.json"
	Protocol = "protocol.openrpc.json"
)

//go:embed *.json
var files embed.FS

// FS returns the schemas.
func FS() fs.FS { return files }
