// Command minimill is a tiny, local software factory.
//
// This is the composition root: the only package that imports the modules
// and wires them together.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/connectors/builtin"
)

// version and commit are set at build time with
// -ldflags "-X main.version=… -X main.commit=…".
var (
	version = "dev"
	commit  = "unknown"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "minimill:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		usage()
		return nil
	}
	switch args[0] {
	case "version":
		fmt.Println("minimill", version, "("+commit+")")
		return nil
	case "start":
		return startCmd(args[1:], os.Stdin, os.Stderr)
	case "stop":
		return stopCmd(os.Stdout)
	case "ui":
		return uiCmd(os.Stdout)
	case "connector":
		return connectorCmd(args[1:])
	case "config":
		return configCmd(args[1:], os.Stdout)
	case "docs":
		return docsCmd(args[1:], os.Stdout)
	case "project":
		return projectCmd(args[1:], os.Stdout)
	case "workflow":
		return workflowCmd(args[1:], os.Stdout)
	case "run":
		return runCmd(args[1:], os.Stdout)
	case "mcp":
		// Internal: an agent session's MCP server, started by
		// the session's MCP config.
		return mcpCmd(args[1:], os.Stdin, os.Stdout)
	case "help", "-h", "--help":
		usage()
		return nil
	}
	usage()
	return fmt.Errorf("unknown command %q", args[0])
}

func usage() {
	fmt.Fprint(os.Stderr, `minimill: a tiny, local software factory

Usage:
  minimill version
  minimill start [--addr 127.0.0.1:7745]     run Minimill: workflows, the API and the GUI,
          [--no-ui] [--replace]              until Ctrl-C; opens the GUI. If one is already
                                             running, asks to stop it (--replace: don't ask)
  minimill stop                              stop the running Minimill
  minimill ui                                open the GUI of the running Minimill
  minimill config validate [repo…]           check your settings, projects, triggers,
                                             workflows and the folder configs of every
                                             project (and of repo…)
  minimill config show <repo>                print the layered settings for a repo
  minimill project list                      list your projects
  minimill project add <path> [--name n]     add a checkout as a project
  minimill project remove <name>             stop working on a project (keeps its
                                             checkout and its settings)
  minimill workflow list <project>           list the workflows a project can run
  minimill workflow changes <project>        list workflows, shared steps, agents and
                                             prompts changed since you accepted them
  minimill workflow accept <project> <name>  accept a workflow and every changed file it
                                             uses; or <kind>:<name> for one file (kind is
                                             workflow, connector, step, agent or prompt)
  minimill run export <run-id>               print a run's full history as JSON: events,
          [--no-artifacts] [-o file]         steps, attempts, transcripts, logs and diffs
                                             (--no-artifacts: files' paths, not content)
  minimill run session <run-id> [--open]     prepare an agent session on a run: its
                                             workspace and a brief; prints the command
                                             (--open: start it in a new terminal)
  minimill connector list [project]          list the built-in connectors; with a project,
                                             its custom ones too, and where they come from
  minimill connector check <repo> <name>     start a connector with the repo's config and
                                             check that it can authenticate
  minimill connector accept <project> <name> accept a custom connector's folder as it is
                                             now: the project's own, else the global one
  minimill connector share <project> <name>  copy a project's connector to
                                             ~/.minimill/connectors, accepted, for every
                                             project; the project keeps its copy
  minimill connector delete <project> <name> delete a custom connector's folder: the
                                             project's own, else the global one, for
                                             every project; settings that use it stay
  minimill connector new <name> [folder]     start a connector in the project's
                                             .minimill/connectors: go.mod, main.go,
                                             manifest.json and a copy of the SDK
  minimill connector test <name> [folder]    check that a connector follows the contract:
          [--config <json>] [--no-sandbox]   a built-in one, or the project's own, built
                                             from its folder, run in the sandbox;
                                             against a fake service
  minimill docs connectors [file]            print the guide to writing a connector, or
                                             one of its files (manifest.schema.json,
                                             protocol.openrpc.json, interfaces.json);
                                             needs no daemon
`)
}

func connectorCmd(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: minimill connector list [project] | check <repo> <name> | accept <project> <name> | share <project> <name> | delete <project> <name> | new <name> [folder] | test <name> [folder]")
	}
	switch args[0] {
	case "list":
		return connectorListCmd(args[1:], os.Stdout)
	case "check":
		return connectorCheck(args[1:], os.Stdout)
	case "accept":
		return connectorAcceptCmd(args[1:], os.Stdout)
	case "share":
		return connectorShareCmd(args[1:], os.Stdout)
	case "delete":
		return connectorDeleteCmd(args[1:], os.Stdout)
	case "new":
		return connectorNewCmd(args[1:], os.Stdout)
	case "test":
		return connectorTestCmd(args[1:], os.Stdout, os.Stderr)
	case "serve":
		// Internal: the connector host starts built-in connectors this way,
		// so they run as subprocesses exactly like external ones.
		if len(args) != 2 {
			return fmt.Errorf("usage: minimill connector serve <name>")
		}
		c, ok := builtin.New(args[1])
		if !ok {
			return fmt.Errorf("no built-in connector %q", args[1])
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return connectorsdk.Serve(ctx, os.Stdin, os.Stdout, c)
	}
	return fmt.Errorf("unknown connector command %q", args[0])
}
