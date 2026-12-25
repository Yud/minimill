package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/config"
	"github.com/Yud/minimill/internal/connectors/build"
	"github.com/Yud/minimill/internal/connectors/builtin"
	"github.com/Yud/minimill/internal/connectors/connectortest"
	"github.com/Yud/minimill/internal/connectors/host"
	"github.com/Yud/minimill/internal/contracts/base"
	sandboxc "github.com/Yud/minimill/internal/contracts/sandbox"
	"github.com/Yud/minimill/internal/proc"
	"github.com/Yud/minimill/internal/sandbox"
)

// echoConnector is a custom connector's source with no dependencies: it
// answers describe and shutdown over JSON-RPC on stdio.
const echoConnector = `package main

import (
	"bufio"
	"encoding/json"
	"os"
)

func main() {
	in := bufio.NewScanner(os.Stdin)
	out := json.NewEncoder(os.Stdout)
	for in.Scan() {
		var req struct {
			ID     json.RawMessage ` + "`json:\"id\"`" + `
			Method string          ` + "`json:\"method\"`" + `
		}
		if json.Unmarshal(in.Bytes(), &req) != nil || req.ID == nil {
			continue
		}
		var result any = map[string]any{}
		if req.Method == "describe" {
			result = map[string]any{"name": "echo", "version": "VERSION", "protocol": 1}
		}
		out.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		if req.Method == "shutdown" {
			return
		}
	}
}
`

// A project's connector runs only once accepted, built from source into
// Minimill's cache; a new version needs accepting again.
func TestCustomConnectorIsBuiltAndRun(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a connector")
	}
	if _, err := build.FindGo(); err != nil {
		t.Skip(err)
	}
	home, _ := filepath.EvalSymlinks(t.TempDir())
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("work/a/.git/HEAD", "")
	write(".minimill/projects.yaml", "- { path: ~/work/a }\n")
	write("work/a/.minimill/connectors/echo/go.mod", "module example.com/echo\n\ngo 1.21\n")
	write("work/a/.minimill/connectors/echo/main.go", strings.Replace(echoConnector, "VERSION", "1.0.0", 1))
	write("work/a/.minimill/connectors/github/go.mod", "module example.com/github\n")
	write("work/a/.minimill.yaml", "connectors:\n  echo: {}\n")
	reg, err := config.New(config.Options{Home: home, BuiltinConnector: func(n string) bool { _, ok := builtin.New(n); return ok }})
	if err != nil {
		t.Fatal(err)
	}
	b := registryBindings{reg: reg, exe: "/minimill", builds: newBuilder(reg)}
	project := base.Scope(filepath.Join(home, "work/a"))
	manifestIn := func(scope base.Scope) (string, error) {
		h := host.New(host.Options{Supervisor: &proc.Supervisor{}, Secrets: &connectortest.Secrets{}, Bindings: b})
		defer h.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		m, err := h.Manifest(ctx, scope, "echo")
		return m.Version, err
	}
	manifest := func() (string, error) { return manifestIn(project) }

	if _, err := manifest(); err == nil || !strings.Contains(err.Error(), "accept") {
		t.Fatalf("an unaccepted connector doesn't run: %v", err)
	}
	if _, err := reg.AcceptConnector("a", "echo"); err != nil {
		t.Fatal(err)
	}
	if v, err := manifest(); err != nil || v != "1.0.0" {
		t.Fatalf("accepted: %q %v", v, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(home, ".minimill/connector-builds")); len(entries) != 1 {
		t.Errorf("built into the cache: %v", entries)
	}
	// With no scope, it's a global connector's manifest: never a
	// project's, whose code would then decide for others.
	if _, err := manifestIn(""); err == nil {
		t.Error("a project's connector answered for no scope")
	}

	// An edit runs only once accepted.
	write("work/a/.minimill/connectors/echo/main.go", strings.Replace(echoConnector, "VERSION", "2.0.0", 1))
	if v, _ := manifest(); v != "1.0.0" {
		t.Errorf("the accepted version runs until the edit is accepted: %q", v)
	}
	if _, err := reg.AcceptConnector("a", "echo"); err != nil {
		t.Fatal(err)
	}
	if v, _ := manifest(); v != "2.0.0" {
		t.Errorf("the new version runs once accepted: %q", v)
	}

	// In strict mode, a custom connector runs only in the sandbox, even
	// to describe itself; with none, it doesn't run.
	ps, err := reg.ProjectSettings("a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.SaveProjectSettings("a", map[string]any{"strict": true}, ps.Hash); err != nil {
		t.Fatal(err)
	}
	if _, err := manifest(); err == nil || !strings.Contains(err.Error(), "sandbox") {
		t.Errorf("a strict project's connector ran with no sandbox: %v", err)
	}

	// A built-in's name means the built-in one.
	spec, custom, err := b.launch("", "github")
	if err != nil || custom || spec.Path != "/minimill" {
		t.Errorf("github is the built-in one: %+v %v %v", spec, custom, err)
	}
	list, err := connectorList{reg: reg, builds: b.builds}.List("a")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range list {
		if c.Name == "github" && c.Origin == "project" && len(c.Problems.Errors()) == 0 {
			t.Errorf("a custom connector named like a built-in has a problem: %+v", c)
		}
		if c.Name == "echo" && (c.Origin != "project" || c.State != "" || c.Unavailable != "") {
			t.Errorf("echo: %+v", c)
		}
	}
}

// A project's own connector that nothing sets up yet still describes
// itself for the project, as the Connectors page asks: in the sandbox,
// with no network, and not at all with no sandbox.
func TestCustomConnectorNotSetUp(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a connector")
	}
	if _, err := build.FindGo(); err != nil {
		t.Skip(err)
	}
	home, _ := filepath.EvalSymlinks(t.TempDir())
	for rel, body := range map[string]string{
		"work/a/.git/HEAD":                         "",
		".minimill/projects.yaml":                  "- { path: ~/work/a }\n",
		"work/a/.minimill/connectors/echo/go.mod":  "module example.com/echo\n\ngo 1.21\n",
		"work/a/.minimill/connectors/echo/main.go": strings.Replace(echoConnector, "VERSION", "1.0.0", 1),
	} {
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	reg, err := config.New(config.Options{Home: home, BuiltinConnector: func(n string) bool { _, ok := builtin.New(n); return ok }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.AcceptConnector("a", "echo"); err != nil {
		t.Fatal(err)
	}
	b := registryBindings{reg: reg, exe: "/minimill", builds: newBuilder(reg)}
	project := base.Scope(filepath.Join(home, "work/a"))
	manifest := func(sb sandboxc.Sandbox) (string, error) {
		h := host.New(host.Options{Supervisor: &proc.Supervisor{}, Secrets: &connectortest.Secrets{}, Bindings: b, Sandbox: sb})
		defer h.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		m, err := h.Manifest(ctx, project, "echo")
		return m.Version, err
	}
	if _, err := manifest(nil); err == nil || !strings.Contains(err.Error(), "sandbox") {
		t.Errorf("with no sandbox: %v", err)
	}
	sb, stop, err := sandbox.New(filepath.Join(home, ".minimill"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if sb == nil {
		t.Skip("no sandbox on this OS")
	}
	needSandbox(t)
	if v, err := manifest(sb); err != nil || v != "1.0.0" {
		t.Errorf("in the sandbox: %q %v", v, err)
	}
}
