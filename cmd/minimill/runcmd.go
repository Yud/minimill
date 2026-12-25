package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
)

func runCmd(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: minimill run export <run-id> [--no-artifacts] [-o file]")
	}
	switch args[0] {
	case "export":
		dir, err := minimillDir()
		if err != nil {
			return err
		}
		return runExport(dir, args[1:], stdout)
	case "session":
		dir, err := minimillDir()
		if err != nil {
			return err
		}
		return runSession(dir, args[1:], stdout)
	}
	return fmt.Errorf("unknown run command %q", args[0])
}

// runExport writes a run's full history as JSON: to stdout, or to
// the file -o names.
func runExport(dir string, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("run export", flag.ContinueOnError)
	noArtifacts := fs.Bool("no-artifacts", false, "give the paths of transcripts and logs instead of their content")
	out := fs.String("o", "", "write to this file instead of stdout")
	// The run id may come before or after the flags.
	var id string
	if len(args) > 0 && len(args[0]) > 0 && args[0][0] != '-' {
		id, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if id == "" && fs.NArg() > 0 {
		id = fs.Arg(0)
	} else if fs.NArg() > 0 {
		return fmt.Errorf("unexpected %q", fs.Arg(0))
	}
	if id == "" {
		return fmt.Errorf("usage: minimill run export <run-id> [--no-artifacts] [-o file]")
	}
	c, err := newClient(dir)
	if err != nil {
		return err
	}
	artifacts := "inline"
	if *noArtifacts {
		artifacts = "paths"
	}
	body, err := c.get("/api/runs/" + url.PathEscape(id) + "/export?artifacts=" + artifacts)
	if err != nil {
		return err
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, body, "", "  "); err != nil {
		return err
	}
	if *out == "" {
		_, err = stdout.Write(pretty.Bytes())
		return err
	}
	if err := os.WriteFile(*out, pretty.Bytes(), 0o600); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Wrote run %s to %s\n", id, *out)
	return nil
}

// runSession prepares an agent session on a run and prints the
// command that starts it, or with --open, starts it in a new terminal.
func runSession(dir string, args []string, stdout io.Writer) error {
	usage := fmt.Errorf("usage: minimill run session <run-id> [--open]")
	var id string
	open := false
	for _, a := range args {
		switch {
		case a == "--open":
			open = true
		case a != "" && a[0] != '-' && id == "":
			id = a
		default:
			return usage
		}
	}
	if id == "" {
		return usage
	}
	c, err := newClient(dir)
	if err != nil {
		return err
	}
	body, err := c.post("/api/runs/"+url.PathEscape(id)+"/session", map[string]bool{"open": open})
	if err != nil {
		return err
	}
	var s struct {
		Command   string `json:"command"`
		Brief     string `json:"brief"`
		OpenError string `json:"open_error"`
		Recreated bool   `json:"recreated"`
		Active    bool   `json:"active"`
		Opened    bool   `json:"opened"`
	}
	if err := json.Unmarshal(body, &s); err != nil {
		return err
	}
	if s.Recreated {
		fmt.Fprintln(stdout, "The workspace had been deleted: it's a new clone of the run's pushed branch (or its base).")
	}
	if s.Active {
		fmt.Fprintln(stdout, "The run is still going: commit or undo your changes before its next step, which needs the workspace clean.")
	}
	fmt.Fprintf(stdout, "Brief: %s\n", s.Brief)
	if s.Opened {
		fmt.Fprintln(stdout, "Opened in a new terminal.")
		return nil
	}
	if s.OpenError != "" {
		fmt.Fprintf(stdout, "Couldn't open a terminal: %s\n", s.OpenError)
	}
	fmt.Fprintf(stdout, "Start it with:\n\n%s\n", s.Command)
	return nil
}
