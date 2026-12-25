package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestDocsCmd(t *testing.T) {
	var out bytes.Buffer
	if err := docsCmd([]string{"connectors"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "# Writing a Minimill connector") {
		t.Errorf("guide: %.80q", out.String())
	}
	out.Reset()
	if err := docsCmd([]string{"connectors", "manifest.schema.json"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"$schema"`) {
		t.Errorf("schema: %.80q", out.String())
	}
	if err := docsCmd([]string{"connectors", "nope.json"}, &out); err == nil || !strings.Contains(err.Error(), "protocol.openrpc.json") {
		t.Errorf("unknown file: %v", err)
	}
	if err := docsCmd(nil, &out); err == nil {
		t.Error("no topic: want an error")
	}
}
