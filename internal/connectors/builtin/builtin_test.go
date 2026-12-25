package builtin

import (
	"testing"

	"github.com/Yud/minimill/internal/connectors/host"
)

// TestManifests checks every built-in's manifest as the host does when it
// loads it: its schemas compile, and it implements its interfaces as it
// says, with examples that fit them.
func TestManifests(t *testing.T) {
	for _, name := range Names() {
		m, _ := Manifest(name)
		if err := host.ValidateManifest(m); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if m.Display.Label == "" || m.Display.Credential.Help == "" {
			t.Errorf("%s: display needs a label and credential help", name)
		}
		if len(m.Implements) == 0 {
			t.Errorf("%s implements no interface", name)
		}
		for _, r := range m.Resources {
			if r.Noun == "" || r.NounPlural == "" {
				t.Errorf("%s: resource %s has no noun", name, r.Ref)
			}
		}
	}
}
