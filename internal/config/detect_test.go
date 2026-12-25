package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Yud/minimill/internal/config"
)

func TestDetectCommands(t *testing.T) {
	for _, c := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"make target", map[string]string{"Makefile": ".PHONY: test\ntest:\n\tgo test ./...\n", "go.mod": "module x\n"}, "make test"},
		{"make variable isn't a target", map[string]string{"Makefile": "test := 1\nbuild:\n", "go.mod": "module x\n"}, "go test ./..."},
		{"npm", map[string]string{"package.json": `{"scripts":{"test":"node --test"}}`}, "npm test"},
		{"pnpm", map[string]string{"package.json": `{"scripts":{"test":"vitest"}}`, "pnpm-lock.yaml": ""}, "pnpm test"},
		{"npm init placeholder", map[string]string{"package.json": `{"scripts":{"test":"echo \"Error: no test specified\" && exit 1"}}`}, ""},
		{"cargo", map[string]string{"Cargo.toml": "[package]\n"}, "cargo test"},
		{"nothing", map[string]string{"README.md": "hi\n"}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, body := range c.files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if got := config.DetectCommands(dir)["test"]; got != c.want {
				t.Errorf("test = %q, want %q", got, c.want)
			}
		})
	}
}

// TestAddProjectDetectsCommands: a new project gets the test command its
// files suggest; one a folder config sets already isn't written again, and
// Settings suggests detected commands that nothing sets.
func TestAddProjectDetectsCommands(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/projects.yaml": "[]\n",
		"work/app/.git/":          "",
		"work/app/Makefile":       "test:\n\tgo test ./...\n",
		"work/lib/.git/":          "",
		"work/lib/go.mod":         "module lib\n",
		"work/lib/.minimill.yaml": "commands: { test: make check }\n",
		"work/old/.git/":          "",
		"work/old/Cargo.toml":     "[package]\n",
	})
	p, err := f.reg.AddProject("", string(f.path("work/app")))
	if err != nil {
		t.Fatal(err)
	}
	ps, err := f.reg.ProjectSettings(p.Name)
	if err != nil {
		t.Fatal(err)
	}
	if ps.Effective == nil || ps.Effective.Repo.Commands["test"] != "make test" || ps.Detected != nil {
		t.Errorf("app: %+v, detected %v", ps.Effective, ps.Detected)
	}

	lib, err := f.reg.AddProject("", string(f.path("work/lib")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.reg.ProjectSettingsFile(lib)); !os.IsNotExist(err) {
		t.Errorf("lib's folder config sets test: no settings file wanted (%v)", err)
	}

	// A project added before detection: Settings offers the command.
	if err := os.WriteFile(f.reg.ProjectsFile(), append(must(os.ReadFile(f.reg.ProjectsFile())), []byte("- { name: old, path: ~/work/old }\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	ps, err = f.reg.ProjectSettings("old")
	if err != nil {
		t.Fatal(err)
	}
	if ps.Detected["test"] != "cargo test" {
		t.Errorf("old: detected %v", ps.Detected)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
