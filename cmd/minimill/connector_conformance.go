package main

// `minimill connector test <name>` runs the conformance suite
// (internal/connectors/conformance) on a connector: a built-in one, or a
// custom one in a project's .minimill/connectors/<name>/, built from its
// folder as it is now. Nothing needs to be accepted first, so a custom
// connector's code may be code nobody has reviewed. It gets no real
// credential, and it runs in the sandbox, as strict mode runs it: it may
// write only to a temp folder, and connect only to the suite's fake
// upstream. Where there is no sandbox (Linux, for now), it runs only with
// --no-sandbox, outside it, with all your rights.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Yud/minimill/internal/connectors/build"
	"github.com/Yud/minimill/internal/connectors/builtin"
	"github.com/Yud/minimill/internal/connectors/conformance"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/connector"
	contract "github.com/Yud/minimill/internal/contracts/proc"
	sbcontract "github.com/Yud/minimill/internal/contracts/sandbox"
	"github.com/Yud/minimill/internal/proc"
	"github.com/Yud/minimill/internal/sandbox"
)

const connectorTestUsage = "usage: minimill connector test <name> [project folder] [--config <json>] [--no-sandbox]"

// connectorTestCmd runs `minimill connector test <name> [project folder]
// [--config <json>] [--no-sandbox]`. The project folder defaults to the git checkout
// around the current folder, as for `connector new`.
func connectorTestCmd(args []string, stdout, stderr io.Writer) error {
	fl := flag.NewFlagSet("connector test", flag.ContinueOnError)
	config := fl.String("config", "", `the connector's settings, as JSON, such as {"base_url": "https://acme.atlassian.net"}`)
	noSandbox := fl.Bool("no-sandbox", false, "run a custom connector outside the sandbox, with all your rights, where there is no sandbox")
	// The name and folder may come before or after the flags.
	var pos []string
	for len(args) > 0 && len(args[0]) > 0 && args[0][0] != '-' {
		pos, args = append(pos, args[0]), args[1:]
	}
	if err := fl.Parse(args); err != nil {
		return err
	}
	pos = append(pos, fl.Args()...)
	if len(pos) < 1 || len(pos) > 2 {
		return errors.New(connectorTestUsage)
	}
	if *config != "" && !json.Valid([]byte(*config)) {
		return fmt.Errorf("--config isn't JSON: %s", *config)
	}
	name := pos[0]

	ctx, cancel := context.WithTimeout(context.Background(), buildTimeout+2*time.Minute)
	defer cancel()
	spec, tmp, cleanup, err := connectorTestSpec(ctx, name, pos[1:], stderr)
	if err != nil {
		return err
	}
	defer cleanup()

	// The fake upstream's port is the only one a sandboxed connector may
	// connect to.
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer upstream.Close()
	logger := slog.New(slog.NewTextHandler(stderr, nil))
	if tmp != "" {
		// A custom connector.
		dir, err := minimillDir()
		if err != nil {
			return err
		}
		sb, closeSandbox, err := sandbox.New(dir, logger)
		if err != nil {
			return err
		}
		defer func() { _ = closeSandbox() }()
		if spec, err = sandboxTestSpec(spec, sb, tmp, upstream.Addr().(*net.TCPAddr).Port, *noSandbox, stderr); err != nil {
			return err
		}
	}

	// The connector's stderr is its log: pass it on.
	sup := &proc.Supervisor{Logger: logger}
	var described *connector.Manifest
	res, err := conformance.Run(ctx, conformance.Options{
		Start:     func(ctx context.Context) (contract.Proc, error) { return sup.Start(ctx, spec) },
		Config:    json.RawMessage(*config),
		Upstream:  upstream,
		Described: func(m connector.Manifest) { described = &m },
	})
	if err != nil {
		return err
	}
	failed := 0
	for _, r := range res {
		switch {
		case r.Err != nil:
			failed++
			fmt.Fprintf(stdout, "FAIL  %s\n      %v\n", r.Name, r.Err)
		case r.Skipped != "":
			fmt.Fprintf(stdout, "skip  %s: %s\n", r.Name, r.Skipped)
		default:
			fmt.Fprintf(stdout, "ok    %s\n", r.Name)
		}
	}
	if described != nil {
		writeManifestSummary(stdout, *described, tmp != "")
	}
	if failed > 0 {
		return fmt.Errorf("connector %s: %d of %d checks failed", name, failed, len(res))
	}
	fmt.Fprintf(stdout, "connector %s follows the contract\n", name)
	return nil
}

// writeManifestSummary says what a connector's manifest says it reaches
// and does: its hosts, credential, interfaces, reads and actions. The
// build-connector workflow shows it when it asks you to approve one. A
// custom connector with no auth_mode runs in proxy mode; a built-in one,
// direct.
func writeManifestSummary(w io.Writer, m connector.Manifest, custom bool) {
	list := func(items []string) string {
		if len(items) == 0 {
			return "none"
		}
		return strings.Join(items, ", ")
	}
	mode := m.AuthMode
	if mode == "" && custom {
		mode = "proxy"
	} else if mode == "" {
		mode = "direct"
	}
	var auth []string
	for _, k := range m.Auth {
		auth = append(auth, string(k))
	}
	var actions []string
	for _, name := range slices.Sorted(maps.Keys(m.Actions)) {
		if m.Actions[name].Outward {
			name += " (outward)"
		}
		actions = append(actions, name)
	}
	fmt.Fprintf(w, "\nmanifest of %s %s:\n", m.Name, m.Version)
	fmt.Fprintf(w, "  hosts:       %s\n", list(m.Hosts))
	fmt.Fprintf(w, "  credential:  %s, %s mode\n", list(auth), mode)
	fmt.Fprintf(w, "  implements:  %s\n", list(slices.Sorted(maps.Keys(m.Implements))))
	fmt.Fprintf(w, "  reads:       %s\n", list(slices.Sorted(maps.Keys(m.Reads))))
	fmt.Fprintf(w, "  actions:     %s\n", list(actions))
	fmt.Fprintf(w, "  events:      %s\n\n", list(slices.Sorted(maps.Keys(m.Events))))
}

// sandboxTestSpec wraps a custom connector's spec in the sandbox, as
// strict mode runs it: it may write only to a folder in tmp, its TMPDIR,
// and connect only to port on localhost. With no sandbox here it fails,
// unless noSandbox is set; then it warns, and returns spec as it is.
func sandboxTestSpec(spec base.ProcSpec, sb sbcontract.Sandbox, tmp string, port int, noSandbox bool, stderr io.Writer) (base.ProcSpec, error) {
	if sb == nil {
		if !noSandbox {
			return spec, errors.New("a custom connector runs here only in the sandbox, and there is none on this system: pass --no-sandbox to run its code outside it, with all your rights")
		}
		fmt.Fprintln(stderr, "warning: --no-sandbox: the connector's code runs outside the sandbox, with all your rights")
		return spec, nil
	}
	run := filepath.Join(tmp, "run")
	if err := os.Mkdir(run, 0o700); err != nil {
		return spec, err
	}
	spec.Env = append(append([]string(nil), spec.Env...), "TMPDIR="+run)
	out, err := sb.Wrap(spec, sbcontract.Policy{Write: []string{run}, Isolated: true, Ports: []int{port}})
	if err != nil {
		return spec, fmt.Errorf("sandboxing connector %s: %w", spec.Name, err)
	}
	return out, nil
}

// connectorTestSpec says how to start the connector: this binary's
// `connector serve <name>` for a built-in one, else the binary built from
// the project's folder for it, in a temporary folder, tmp, that cleanup
// removes. tmp is empty for a built-in connector.
func connectorTestSpec(ctx context.Context, name string, project []string, stderr io.Writer) (spec base.ProcSpec, tmp string, cleanup func(), err error) {
	cleanup = func() {}
	if _, ok := builtin.New(name); ok && len(project) == 0 {
		self, err := os.Executable()
		if err != nil {
			return spec, "", cleanup, err
		}
		return base.ProcSpec{Path: self, Args: []string{"connector", "serve", name}, Name: "connector:" + name}, "", cleanup, nil
	}
	root := ""
	if len(project) == 1 {
		root = project[0]
	} else {
		wd, err := os.Getwd()
		if err != nil {
			return spec, "", cleanup, err
		}
		root = checkoutRoot(wd)
	}
	dir := filepath.Join(root, ".minimill", "connectors", name)
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		return spec, "", cleanup, fmt.Errorf("no connector %q: it isn't built in, and %s has no go.mod", name, dir)
	}
	tmp, err = os.MkdirTemp("", "minimill-connector-test-")
	if err != nil {
		return spec, "", cleanup, err
	}
	cleanup = func() { _ = os.RemoveAll(tmp) }
	fmt.Fprintf(stderr, "building %s\n", dir)
	bin, err := (&build.Builder{Cache: tmp}).Binary(ctx, name, "test", dir)
	if err != nil {
		cleanup()
		return spec, "", func() {}, err
	}
	return base.ProcSpec{Path: bin, Name: "connector:" + name}, tmp, cleanup, nil
}
