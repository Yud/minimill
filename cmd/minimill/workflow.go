package main

import (
	"fmt"
	"io"
	"strings"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

// workflowCmd runs `minimill workflow list|changes|accept`. These read and
// write only config files, so they run in-process.
func workflowCmd(args []string, stdout io.Writer) error {
	const use = "usage: minimill workflow list <project> | changes <project> | accept <project> <name>"
	if len(args) < 2 {
		return fmt.Errorf(use)
	}
	reg, err := newRegistry()
	if err != nil {
		return err
	}
	project := args[1]
	switch {
	case args[0] == "list" && len(args) == 2:
		infos, err := reg.Workflows(project)
		if err != nil {
			return err
		}
		for _, in := range infos {
			var notes []string
			if !in.Startable {
				notes = append(notes, "child workflow")
			}
			if len(in.Problems.Errors()) > 0 {
				notes = append(notes, fmt.Sprintf("%d problem(s)", len(in.Problems.Errors())))
			}
			if len(in.Changes) > 0 {
				notes = append(notes, fmt.Sprintf("%d change(s) to accept", len(in.Changes)))
			}
			line := fmt.Sprintf("%-28s %-8s %s", in.Name, in.Source.Origin, in.Description)
			if len(notes) > 0 {
				line += "  [" + strings.Join(notes, ", ") + "]"
			}
			fmt.Fprintln(stdout, strings.TrimRight(line, " "))
		}
		return nil
	case args[0] == "changes" && len(args) == 2:
		changes, err := reg.Changes(project)
		if err != nil {
			return err
		}
		if len(changes) == 0 {
			fmt.Fprintln(stdout, "nothing to accept")
		}
		for _, c := range changes {
			printChange(stdout, c)
		}
		return nil
	case args[0] == "accept" && len(args) == 3:
		kind, name, one := strings.Cut(args[2], ":")
		if !one {
			accepted, err := reg.AcceptWorkflow(project, args[2])
			for _, c := range accepted {
				fmt.Fprintf(stdout, "accepted %s %s (%s)\n", c.Kind, c.Name, c.State)
			}
			if err == nil && len(accepted) == 0 {
				fmt.Fprintf(stdout, "nothing to accept for %s\n", args[2])
			}
			return err
		}
		changes, err := reg.Changes(project)
		if err != nil {
			return err
		}
		for _, c := range changes {
			if c.Kind == kind && c.Name == name {
				if err := reg.Accept(project, kind, name, c.Current); err != nil {
					return err
				}
				fmt.Fprintf(stdout, "accepted %s %s (%s)\n", c.Kind, c.Name, c.State)
				return nil
			}
		}
		return fmt.Errorf("%s %s has no change to accept", kind, name)
	}
	return fmt.Errorf(use)
}

func printChange(w io.Writer, c contract.Change) {
	fmt.Fprintf(w, "%-8s %s %s  %s\n", c.State, c.Kind, c.Name, c.Path)
	if c.AcceptedPath != "" && c.State == contract.ChangeModified {
		fmt.Fprintf(w, "         diff -ru %s %s\n", c.AcceptedPath, c.Path)
	}
	for _, p := range c.Problems {
		fmt.Fprintf(w, "         %s\n", p)
	}
}
