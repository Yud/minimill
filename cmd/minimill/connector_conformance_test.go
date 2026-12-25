package main

import (
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Yud/minimill/internal/connectors/build"
	"github.com/Yud/minimill/internal/connectors/builtin"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/connector"
	sbcontract "github.com/Yud/minimill/internal/contracts/sandbox"
)

// TestConnectorTestCommand runs `minimill connector test` on each built-in
// connector, as a real subprocess, and on a connector `connector new`
// makes. They all follow the contract, so the suite must pass them; the
// suite's own tests check that it fails broken ones.
func TestConnectorTestCommand(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	bin := filepath.Join(t.TempDir(), "minimill")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	configs := map[string]string{"jira": `{"base_url": "https://acme.atlassian.net"}`}
	for _, name := range builtin.Names() {
		args := []string{"connector", "test", name}
		if c, ok := configs[name]; ok {
			args = append(args, "--config", c)
		}
		out, err := exec.Command(bin, args...).CombinedOutput()
		if err != nil || !strings.Contains(string(out), "follows the contract") {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
		// It says what the manifest reaches, for the build-connector
		// workflow's approval.
		if !strings.Contains(string(out), "manifest of "+name) || !strings.Contains(string(out), "  hosts: ") {
			t.Errorf("%s: no manifest summary\n%s", name, out)
		}
	}

	// Without its required setting, jira fails, and says which one.
	out, err := exec.Command(bin, "connector", "test", "jira").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "base_url") {
		t.Errorf("jira without base_url: %v\n%s", err, out)
	}

	if _, err := build.FindGo(); err != nil {
		t.Skip(err)
	}
	needSandbox(t)
	project := t.TempDir()
	if _, err := newConnector(project, "notes"); err != nil {
		t.Fatal(err)
	}
	// A custom connector runs in the sandbox, and not at all where there
	// is none, unless --no-sandbox says so.
	args := []string{"connector", "test", "notes", project}
	if runtime.GOOS != "darwin" {
		out, err = exec.Command(bin, args...).CombinedOutput()
		if err == nil || !strings.Contains(string(out), "--no-sandbox") {
			t.Errorf("a new connector with no sandbox: %v\n%s", err, out)
		}
		args = append(args, "--no-sandbox")
	}
	out, err = exec.Command(bin, args...).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "follows the contract") {
		t.Errorf("a new connector: %v\n%s", err, out)
	}
}

// TestManifestSummary: the summary names the hosts, the credential and
// its mode, and marks outward actions.
func TestManifestSummary(t *testing.T) {
	var b strings.Builder
	writeManifestSummary(&b, connector.Manifest{
		Name: "notes", Version: "0.1.0", Hosts: []string{"api.example.com"}, Auth: []connector.CredentialKind{connector.CredentialToken},
		Reads:   map[string]connector.Operation{"note.get": {}},
		Actions: map[string]connector.Operation{"note.create": {Outward: true}, "note.draft": {}},
	}, true)
	for _, want := range []string{"manifest of notes 0.1.0", "hosts:       api.example.com", "credential:  token, proxy mode", "implements:  none", "reads:       note.get", "actions:     note.create (outward), note.draft"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("no %q in\n%s", want, b.String())
		}
	}
}

type recordingSandbox struct{ policies []sbcontract.Policy }

func (s *recordingSandbox) Wrap(spec base.ProcSpec, p sbcontract.Policy) (base.ProcSpec, error) {
	s.policies = append(s.policies, p)
	spec.Args = append([]string{spec.Path}, spec.Args...)
	spec.Path = "sandboxed"
	return spec, nil
}

func (s *recordingSandbox) Explain(string) string { return "" }

// TestSandboxTestSpec checks that a custom connector under test runs
// isolated, with only the fake upstream's port, and that with no sandbox
// it runs only with --no-sandbox.
func TestSandboxTestSpec(t *testing.T) {
	spec := base.ProcSpec{Path: "/bin/notes", Name: "connector:notes"}
	tmp := t.TempDir()
	sb := &recordingSandbox{}
	out, err := sandboxTestSpec(spec, sb, tmp, 4242, false, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if out.Path != "sandboxed" || len(sb.policies) != 1 {
		t.Fatalf("not sandboxed: %+v", out)
	}
	p := sb.policies[0]
	run := filepath.Join(tmp, "run")
	if !p.Isolated || !slices.Equal(p.Ports, []int{4242}) || !slices.Equal(p.Write, []string{run}) {
		t.Errorf("policy %+v", p)
	}
	if !slices.Contains(out.Env, "TMPDIR="+run) {
		t.Errorf("env %v", out.Env)
	}

	if _, err := sandboxTestSpec(spec, nil, tmp, 4242, false, io.Discard); err == nil {
		t.Error("ran with no sandbox")
	}
	var warn strings.Builder
	out, err = sandboxTestSpec(spec, nil, tmp, 4242, true, &warn)
	if err != nil || out.Path != spec.Path || !strings.Contains(warn.String(), "outside the sandbox") {
		t.Errorf("--no-sandbox: %v %+v %q", err, out, warn.String())
	}
}

// needSandbox skips a test that starts a sandbox where macOS won't: inside
// another one, such as a strict run's.
func needSandbox(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		return
	}
	if out, err := exec.Command("/usr/bin/sandbox-exec", "-p", "(version 1)(allow default)", "/usr/bin/true").CombinedOutput(); err != nil {
		t.Skipf("sandbox-exec can't run here (already sandboxed?): %s", out)
	}
}
