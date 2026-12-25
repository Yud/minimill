package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

// projectCmd runs `minimill project list|add|rename|remove`. Like the workflow
// commands, they read and write only config files, so they run in-process;
// a running daemon sees the change at once.
func projectCmd(args []string, stdout io.Writer) error {
	const use = "usage: minimill project list | add <path> [--name <name>] | rename <name> <new name> | remove <name>"
	if len(args) == 0 {
		return errors.New(use)
	}
	reg, err := newRegistry()
	if err != nil {
		return err
	}
	switch args[0] {
	case "list":
		if len(args) != 1 {
			return errors.New(use)
		}
		for _, p := range reg.Projects() {
			line := fmt.Sprintf("%-24s %-22s %s", p.Name, p.ID, p.Path)
			if p.Broken != "" {
				line += "  [broken: " + p.Broken + "]"
			}
			fmt.Fprintln(stdout, line)
		}
		return nil
	case "add":
		fs := flag.NewFlagSet("project add", flag.ContinueOnError)
		name := fs.String("name", "", "the project's name (default: the folder's name)")
		// The path may come before or after --name.
		var path string
		rest := args[1:]
		if len(rest) > 0 && len(rest[0]) > 0 && rest[0][0] != '-' {
			path, rest = rest[0], rest[1:]
		}
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if path == "" && fs.NArg() == 1 {
			path = fs.Arg(0)
		} else if fs.NArg() != 0 || path == "" {
			return errors.New(use)
		}
		p, err := reg.AddProject(*name, path)
		var ps contract.Problems
		if errors.As(err, &ps) && len(ps) > 0 {
			return fmt.Errorf("%s: %s", ps[0].Field, ps[0].Message)
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "added project %s (%s); its settings go in %s\n", p.Name, p.Path, reg.ProjectSettingsFile(p))
		return nil
	case "rename":
		if len(args) != 3 {
			return errors.New(use)
		}
		p, err := reg.RenameProject(args[1], args[2])
		var ps contract.Problems
		if errors.As(err, &ps) && len(ps) > 0 {
			return fmt.Errorf("%s: %s", ps[0].Field, ps[0].Message)
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "renamed project %s to %s; its runs, triggers and settings stay with it (id %s)\n", args[1], p.Name, p.ID)
		return nil
	case "remove":
		if len(args) != 2 {
			return errors.New(use)
		}
		p, err := reg.Project(args[1])
		if err != nil {
			return err
		}
		if err := reg.RemoveProject(args[1]); err != nil {
			return err
		}
		msg := "removed project " + args[1] + "; its checkout is kept"
		if dir := reg.ProjectDir(p); exists(dir) {
			msg += ", and so are its settings and tokens in " + dir + " (adding the checkout again brings them back)"
		}
		fmt.Fprintln(stdout, msg)
		return nil
	}
	return errors.New(use)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
