package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

// makeTest is a Makefile rule for a test target (not a test := variable).
var makeTest = regexp.MustCompile(`(?m)^test\s*:([^=]|$)`)

// DetectCommands reads how a checkout runs its tests from its own files,
// for the project's commands: {"test": "make test"}, or empty when nothing
// says. An explicit Makefile target wins over the language's default.
func DetectCommands(dir string) map[string]string {
	read := func(name string) []byte {
		b, _ := os.ReadFile(filepath.Join(dir, name))
		return b
	}
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}
	found := func(cmd string) map[string]string { return map[string]string{"test": cmd} }

	for _, name := range []string{"GNUmakefile", "makefile", "Makefile"} {
		if makeTest.Match(read(name)) {
			return found("make test")
		}
	}
	if b := read("package.json"); b != nil {
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		// npm init writes a test script that only fails.
		if json.Unmarshal(b, &pkg) == nil && pkg.Scripts["test"] != "" && !strings.Contains(pkg.Scripts["test"], "no test specified") {
			switch {
			case exists("pnpm-lock.yaml"):
				return found("pnpm test")
			case exists("yarn.lock"):
				return found("yarn test")
			case exists("bun.lock"), exists("bun.lockb"):
				return found("bun run test")
			}
			return found("npm test")
		}
	}
	if exists("go.mod") {
		return found("go test ./...")
	}
	if exists("Cargo.toml") {
		return found("cargo test")
	}
	return map[string]string{}
}

// detected is what DetectCommands finds that the settings don't set.
func detected(dir string, set map[string]string) map[string]string {
	out := map[string]string{}
	for name, cmd := range DetectCommands(dir) {
		if strings.TrimSpace(set[name]) == "" {
			out[name] = cmd
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// seedCommands writes the commands a new project's checkout suggests into
// its settings, so its workflows' test steps run from the start. A project
// added again keeps the settings file it had; a folder config that sets
// them wins. It does its best: a failure leaves the project without them.
func (r *Registry) seedCommands(p contract.Project) {
	s, err := r.Settings(p.Path) // first: it moves settings kept under the project's name
	if err != nil {
		return
	}
	if _, err := os.Stat(r.ProjectSettingsFile(p)); !errors.Is(err, os.ErrNotExist) {
		return
	}
	cmds := detected(string(p.Path), s.Repo.Commands)
	if cmds == nil {
		return
	}
	m := map[string]any{}
	for k, v := range cmds {
		m[k] = v
	}
	_, _ = r.SaveProjectSettings(p.Name, map[string]any{"commands": m}, "")
}
