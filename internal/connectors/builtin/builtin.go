// Package builtin lists the connectors compiled into the binary. They speak
// the same protocol as external connectors and run as subprocesses of the
// same binary (`minimill connector serve <name>`).
package builtin

import (
	"encoding/json"
	"slices"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/connectors/builtin/asana"
	"github.com/Yud/minimill/internal/connectors/builtin/github"
	"github.com/Yud/minimill/internal/connectors/builtin/gitlab"
	"github.com/Yud/minimill/internal/connectors/builtin/jira"
	"github.com/Yud/minimill/internal/connectors/builtin/linear"
	"github.com/Yud/minimill/internal/connectors/builtin/notion"
	"github.com/Yud/minimill/internal/contracts/connector"
)

var registry = map[string]func() connectorsdk.Connector{
	"asana":  func() connectorsdk.Connector { return asana.New() },
	"github": func() connectorsdk.Connector { return github.New() },
	"gitlab": func() connectorsdk.Connector { return gitlab.New() },
	"jira":   func() connectorsdk.Connector { return jira.New() },
	"linear": func() connectorsdk.Connector { return linear.New() },
	"notion": func() connectorsdk.Connector { return notion.New() },
}

// New returns a fresh instance of the named built-in connector.
func New(name string) (connectorsdk.Connector, bool) {
	f, ok := registry[name]
	if !ok {
		return nil, false
	}
	return f(), true
}

// Manifest returns the named built-in connector's manifest as the core's
// type. The SDK has its own types; the wire format is the same, so the
// manifest goes through JSON, as it does over the protocol.
func Manifest(name string) (connector.Manifest, bool) {
	c, ok := New(name)
	if !ok {
		return connector.Manifest{}, false
	}
	return ManifestOf(c), true
}

// ManifestOf returns a connector's manifest as the core's type.
func ManifestOf(c connectorsdk.Connector) connector.Manifest {
	raw, err := json.Marshal(c.Manifest())
	if err != nil {
		panic(err) // the SDK's types always encode
	}
	var m connector.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		panic(err) // the same wire format; the drift test checks it
	}
	return m
}

// Names lists the built-in connectors.
func Names() []string {
	names := make([]string, 0, len(registry))
	for n := range registry {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}
