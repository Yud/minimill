package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/connectors/connectortest"
	"github.com/Yud/minimill/internal/connectors/host"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/proc"
)

// selfLaunch starts built-in connectors as `minimill connector serve <name>`,
// the way the daemon will.
type selfLaunch struct{ bin string }

func (s selfLaunch) Launch(_ base.Scope, name string) (base.ProcSpec, bool, error) {
	return base.ProcSpec{Path: s.bin, Args: []string{"connector", "serve", name}, Name: "connector:" + name}, false, nil
}

func (s selfLaunch) Binding(base.Scope, string) (host.Binding, error) {
	return host.Binding{}, nil
}

// TestBuiltinConnectorsRunAsSubprocesses builds the binary and reads each
// built-in connector's manifest from a real subprocess, started with an
// empty environment.
func TestBuiltinConnectorsRunAsSubprocesses(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	bin := filepath.Join(t.TempDir(), "minimill")
	build := exec.Command("go", "build", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	h := host.New(host.Options{
		Supervisor: &proc.Supervisor{},
		Secrets:    &connectortest.Secrets{},
		Bindings:   selfLaunch{bin: bin},
	})
	defer h.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, name := range []string{"asana", "github", "jira", "linear"} {
		m, err := h.Manifest(ctx, "", name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if m.Name != name || m.Version == "" {
			t.Fatalf("%s: unexpected manifest %+v", name, m)
		}
	}
}

// TestConfigCommands runs `config validate`, `config show` and
// `connector check` against a home folder made for the test.
func TestConfigCommands(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	bin := filepath.Join(t.TempDir(), "minimill")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	home, _ := filepath.EvalSymlinks(t.TempDir())
	write := func(rel, body string) {
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mm := func(args ...string) (string, error) {
		cmd := exec.Command(bin, args...)
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	write(".minimill/projects.yaml", "- { path: ~/work/a/backend }\n")
	write("work/a/backend/.minimill/workflows/ticket-to-pr/workflow.yaml", "name: ticket-to-pr\nworkspace: { source: new_branch }\nsteps:\n  - { id: ticket, action: jira.issue.get, with: { key: k } }\n")
	write(".minimill/triggers.yaml", "- { workflow: ticket-to-pr, project: backend, on: { event: jira.issue.assigned }, work_item: { key: k } }\n")
	write("work/a/backend/.git/HEAD", "ref: refs/heads/main\n")
	write("work/a/.minimill.yaml", "connectors:\n  jira:\n    credential: { kind: basic, ref: \"env://MM_TEST_UNSET\" }\n")

	if out, err := mm("workflow", "accept", "backend", "ticket-to-pr"); err != nil || !strings.Contains(out, "accepted workflow ticket-to-pr (new)") {
		t.Fatalf("accept: %v\n%s", err, out)
	}

	out, err := mm("config", "validate")
	if err == nil || !strings.Contains(out, ".minimill.yaml:3:") || !strings.Contains(out, "username") {
		t.Fatalf("want a problem on line 3 about username, got %v:\n%s", err, out)
	}

	write("work/a/.minimill.yaml", "connectors:\n  jira:\n    config: { base_url: \"https://a.example\" }\n    credential: { kind: basic, username: me, ref: \"env://MM_TEST_UNSET\" }\n")
	if out, err := mm("config", "validate"); err != nil || !strings.Contains(out, "ok: 1 trigger(s)") {
		t.Fatalf("validate: %v\n%s", err, out)
	}
	// The project's ticket-to-pr wins over the built-in one; the built-in
	// child workflows are listed too.
	if out, err := mm("workflow", "list", "backend"); err != nil || !regexp.MustCompile(`(?m)^ticket-to-pr\s+project`).MatchString(out) || !strings.Contains(out, "test-and-fix") {
		t.Fatalf("list: %v\n%s", err, out)
	}
	repo := filepath.Join(home, "work/a/backend")
	if out, err := mm("config", "show", repo); err != nil || !strings.Contains(out, "base_url: https://a.example") {
		t.Fatalf("show: %v\n%s", err, out)
	}
	// The credential is looked up for the folder that declares it, and the
	// missing variable is reported, without any network call.
	out, err = mm("connector", "check", repo, "jira")
	if err == nil || !strings.Contains(out, "MM_TEST_UNSET") {
		t.Fatalf("check: %v\n%s", err, out)
	}
}
