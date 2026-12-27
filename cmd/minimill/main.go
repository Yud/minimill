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
	if text, asked, err := helpFor(args); err != nil {
		return err
	} else if asked {
		fmt.Print(text)
		return nil
	}
	switch args[0] {
	case "version", "stop", "ui":
		// They take nothing, so a typo such as `stop --hlep` does nothing.
		if len(args) > 1 {
			return fmt.Errorf("`minimill %s` takes no arguments, but got %q", args[0], args[1])
		}
	}
	switch args[0] {
	case "version", "--version":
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
	}
	return unknownCommand(args[0])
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
	return fmt.Errorf("unknown connector command %q: `minimill connector --help` lists them", args[0])
}
