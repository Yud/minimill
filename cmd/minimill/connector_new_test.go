package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/connectors/build"
	"github.com/Yud/minimill/internal/connectors/host"
	"github.com/Yud/minimill/internal/contracts/connector"
	"github.com/Yud/minimill/internal/lib/jsonrpc"
)

// TestConnectorNew makes a connector, builds it as Minimill builds custom
// connectors, and runs it: its manifest is valid, and a read works.
func TestConnectorNew(t *testing.T) {
	project := t.TempDir()
	dir, err := newConnector(project, "notes")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(project, ".minimill", "connectors", "notes"); dir != want {
		t.Fatalf("made %s, want %s", dir, want)
	}
	for _, f := range []string{"go.mod", "main.go", "manifest.json", "connectorsdk/go.mod", "connectorsdk/sdk.go", "connectorsdk/schema/manifest.schema.json"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Error(err)
		}
	}
	for _, f := range []string{"connectorsdk/source.go", "connectorsdk/sdk_test.go"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			t.Errorf("%s was copied", f)
		}
	}
	if _, err := newConnector(project, "notes"); err == nil {
		t.Error("made the same connector twice")
	}
	if _, err := newConnector(project, "github"); err == nil {
		t.Error("made a connector with a built-in's name")
	}
	if _, err := newConnector(project, "Bad Name"); err == nil {
		t.Error("made a connector with an invalid name")
	}

	if _, err := build.FindGo(); err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	bin, err := (&build.Builder{Cache: t.TempDir()}).Binary(ctx, "notes", "sha256:test", dir)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, bin)
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	conn := jsonrpc.NewConn(stdout, stdin, nil)
	defer conn.Close()

	var m connector.Manifest
	if err := conn.Call(ctx, "describe", struct{}{}, &m); err != nil {
		t.Fatal(err)
	}
	if m.Name != "notes" {
		t.Errorf("name %q", m.Name)
	}
	if err := host.ValidateManifest(m); err != nil {
		t.Error(err)
	}
	init := map[string]any{"protocol": connector.ProtocolVersion, "credential": map[string]string{"kind": "token", "token": "placeholder"}, "proxy_base_url": "http://127.0.0.1:1"}
	if err := conn.Call(ctx, "initialize", init, nil); err != nil {
		t.Fatal(err)
	}
	var out json.RawMessage
	if err := conn.Call(ctx, "read", map[string]any{"name": "echo", "input": map[string]int{"n": 1}}, &out); err != nil || string(out) != `{"n":1}` {
		t.Fatalf("echo: %s %v", out, err)
	}
	if err := conn.Call(ctx, "shutdown", struct{}{}, nil); err != nil && !strings.Contains(err.Error(), "closed") {
		t.Fatal(err)
	}
}
