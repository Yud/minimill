package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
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
	if !filepath.IsLocal(id) || filepath.Base(id) != id || id == "." || strings.ContainsRune(id, 0) {
		return fmt.Errorf("invalid run ID %q", id)
	}
	c, err := newClient(dir)
	if err != nil {
		return err
	}
	body, err := c.post("/api/runs/"+url.PathEscape(id)+"/session", struct{}{})
	if err != nil {
		return err
	}
	var s struct {
		Command   string `json:"command"`
		Brief     string `json:"brief"`
		Script    string `json:"script"`
		Recreated bool   `json:"recreated"`
		Active    bool   `json:"active"`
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
	if open {
		if launch := terminalOpener(); launch != nil {
			script, err := localSessionScript(dir, id, s.Script)
			if err != nil {
				return err
			}
			if err := launch(script); err == nil {
				fmt.Fprintln(stdout, "Opened in a new terminal.")
				return nil
			} else {
				fmt.Fprintf(stdout, "Couldn't open a terminal: %s\n", err)
			}
		} else {
			fmt.Fprintln(stdout, "Minimill can't open a terminal here.")
		}
	}
	fmt.Fprintf(stdout, "Start it with:\n\n%s\n", s.Command)
	return nil
}

// localSessionScript checks each component inside the Minimill home before
// handing the path to the terminal, which opens it separately.
func localSessionScript(dir, id, reported string) (string, error) {
	sessions := filepath.Join(dir, "sessions")
	run := filepath.Join(sessions, id)
	script := filepath.Join(run, "session.command")
	if reported != script {
		return "", fmt.Errorf("daemon returned an unexpected session script for run %q", id)
	}
	for _, path := range []string{dir, sessions, run, script} {
		info, err := os.Lstat(path)
		if err != nil {
			return "", fmt.Errorf("checking session path: %w", err)
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || stat.Uid != uint32(os.Geteuid()) || info.Mode().Perm()&0o022 != 0 {
			return "", fmt.Errorf("unsafe ownership or permissions on session path %q", path)
		}
		if (path == script && !info.Mode().IsRegular()) || (path != script && !info.IsDir()) {
			return "", fmt.Errorf("unexpected file type on session path %q", path)
		}
	}
	return script, nil
}
