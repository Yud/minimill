package docs

import (
	"encoding/json"
	"errors"
	"io/fs"
	"strings"
	"testing"

	"github.com/Yud/minimill/internal/contracts/connector"
)

// TestConnectors: the guide names each file that comes with it, and each
// file can be read.
func TestConnectors(t *testing.T) {
	guide, err := Read(Connectors, "")
	if err != nil {
		t.Fatal(err)
	}
	files := Files(Connectors)
	if len(files) != 3 {
		t.Fatalf("files: %v", files)
	}
	for _, f := range files {
		if !strings.Contains(string(guide), f) {
			t.Errorf("the guide doesn't name %s", f)
		}
		if b, err := Read(Connectors, f); err != nil || len(b) == 0 {
			t.Errorf("%s: %v", f, err)
		}
	}
}

// TestInterfaces: interfaces.json has every interface Minimill checks, with
// its schemas, and the guide names each operation and event.
func TestInterfaces(t *testing.T) {
	guide, err := Read(Connectors, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := Read(Connectors, Interfaces)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]connector.Interface
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	for name, want := range connector.Interfaces {
		has := got[name]
		names := func(kind, op string, schemas ...json.RawMessage) {
			for _, s := range schemas {
				if len(s) == 0 {
					t.Errorf("%s has no schema for %s %s", Interfaces, kind, op)
				}
			}
			if !strings.Contains(string(guide), "`"+op+"`") {
				t.Errorf("the guide doesn't name %s's %s %s", name, kind, op)
			}
		}
		for op := range want.Actions {
			names("action", op, has.Actions[op].InputSchema, has.Actions[op].OutputSchema)
		}
		for op := range want.Reads {
			names("read", op, has.Reads[op].InputSchema, has.Reads[op].OutputSchema)
		}
		for ev := range want.Events {
			names("event", ev, has.Events[ev].PayloadSchema)
		}
	}
}

func TestReadUnknown(t *testing.T) {
	for _, c := range []struct{ topic, file string }{{"nope", ""}, {Connectors, "nope.json"}, {Connectors, "../docs.go"}, {Connectors, "."}} {
		if _, err := Read(c.topic, c.file); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%q %q: %v", c.topic, c.file, err)
		}
	}
}
