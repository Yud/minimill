package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunSessionRejectsInvalidID(t *testing.T) {
	dir := t.TempDir()
	for _, id := range []string{".", "..", "runs/one", "/one", "run\x00id"} {
		err := runSession(dir, []string{id, "--open"}, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "invalid run ID") {
			t.Errorf("runSession(%q) = %v, want invalid run ID", id, err)
		}
	}
}

func TestLocalSessionScript(t *testing.T) {
	for _, test := range []struct {
		name string
		link string
	}{
		{name: "local script"},
		{name: "mismatched response"},
		{name: "writable script"},
		{name: "symlinked sessions directory", link: "sessions"},
		{name: "symlinked run directory", link: "sessions/run"},
		{name: "symlinked script", link: "sessions/run/session.command"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			script := filepath.Join(dir, "sessions", "run", "session.command")
			if err := os.MkdirAll(filepath.Dir(script), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(script, nil, 0o700); err != nil {
				t.Fatal(err)
			}
			reported := script
			switch test.name {
			case "mismatched response":
				reported = filepath.Join(dir, "other.command")
			case "writable script":
				if err := os.Chmod(script, 0o722); err != nil {
					t.Fatal(err)
				}
			}
			if test.link != "" {
				path := filepath.Join(dir, test.link)
				target := filepath.Join(dir, "moved")
				if err := os.Rename(path, target); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			}
			got, err := localSessionScript(dir, "run", reported)
			if test.name == "local script" {
				if err != nil || got != script {
					t.Fatalf("localSessionScript() = %q, %v, want %q", got, err, script)
				}
			} else if err == nil {
				t.Fatalf("localSessionScript() accepted %q", got)
			}
		})
	}
}
