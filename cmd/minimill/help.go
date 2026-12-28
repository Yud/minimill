package main

import (
	"fmt"
	"strings"
)

// overviewText is what `minimill --help` shows: one line per command or group.
const overviewText = `minimill: a tiny, local software factory

Usage: minimill <command>

  start        run Minimill and open the GUI, until Ctrl-C
  stop         stop the running Minimill
  ui           open the GUI of the running Minimill
  logs         print Minimill's log file; -f follows it
  version      show the version and the commit

  project      list, add, rename or remove projects
  workflow     list a project's workflows, and accept changed ones
  run          export a run's history, or start an agent session on it
  config       check or show your settings
  connector    list, check, build and test connectors
  docs         print the guides to connectors and file formats

minimill <command> --help shows a command's options.
`

// usageText is the help of each command. A line that starts with
// "  minimill " starts a command's entry: helpFor picks entries by it.
const usageText = `  minimill version                           show the version and the commit
  minimill start [--addr 127.0.0.1:7745]     run Minimill: workflows, the API and the GUI,
          [--no-ui] [--replace]              until Ctrl-C; opens the GUI. If one is already
                                             running, asks to stop it (--replace: don't ask)
  minimill stop                              stop the running Minimill
  minimill ui                                open the GUI of the running Minimill
  minimill logs [-f]                         print the log file, ~/.minimill/logs/minimill.log
                                             (-f: keep printing new lines); needs no daemon
  minimill config validate [repo…]           check your settings, projects, triggers,
                                             workflows and the folder configs of every
                                             project (and of repo…)
  minimill config show <repo>                print the layered settings for a repo
  minimill project list                      list your projects
  minimill project add <path> [--name n]     add a checkout as a project
  minimill project rename <name> <new name>  rename a project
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
  minimill docs formats                      print the guide to the file formats and
                                             what changed in them
`

const commandStart = "  minimill "

func isHelp(a string) bool { return a == "-h" || a == "--help" }

func unknownCommand(name string) error {
	return fmt.Errorf("unknown command %q: `minimill --help` lists them", name)
}

// helpFor returns the help that args ask for, and whether they ask for any:
// no arguments, `help [command]`, or -h or --help anywhere. The command
// itself must not run then: `stop --help` once stopped Minimill.
func helpFor(args []string) (text string, asked bool, err error) {
	if len(args) == 0 {
		return overviewText, true, nil
	}
	var words []string // the command, such as "connector", "new"
	if args[0] == "help" {
		asked, args = true, args[1:]
	}
	for _, a := range args {
		switch {
		case isHelp(a):
			asked = true
		case strings.HasPrefix(a, "-"):
		default:
			words = append(words, a)
		}
	}
	if !asked {
		return "", false, nil
	}
	if len(words) == 0 {
		return overviewText, true, nil
	}
	// `connector new my-name --help`: the most exact match, else the group.
	for n := min(len(words), 2); n > 0; n-- {
		if t := entries(words[:n]); t != "" {
			return "Usage:\n" + t, true, nil
		}
	}
	return "", true, unknownCommand(words[0])
}

// entries returns the usage entries of the commands that start with words.
func entries(words []string) string {
	var b strings.Builder
	in := false
	for _, line := range strings.SplitAfter(usageText, "\n") {
		if rest, ok := strings.CutPrefix(line, commandStart); ok {
			f := strings.Fields(rest)
			in = len(f) >= len(words)
			for i := 0; in && i < len(words); i++ {
				in = f[i] == words[i]
			}
		}
		if in {
			b.WriteString(line)
		}
	}
	return b.String()
}
