// Command schemadiff compares the file schemas with the last release and
// fails on a breaking change that has no new format version and changelog
// entry. CI runs it. Run it from the repo root: go run ./cmd/schemadiff
//
// -base names the release to compare with: a git tag or commit. The default
// is the newest tag. Without a release, it passes and says so.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/goccy/go-yaml"

	"github.com/Yud/minimill/internal/lib/schemadiff"
)

const (
	schemaDir     = "internal/config/schemas"
	changelogFile = "shipped/docs/changelog.yaml"
)

func main() {
	base := flag.String("base", "", "the release to compare with (default: the newest tag)")
	flag.Parse()
	if err := run(*base); err != nil {
		fmt.Fprintln(os.Stderr, "schemadiff:", err)
		os.Exit(2)
	}
}

func run(base string) error {
	if base == "" {
		out, _ := exec.Command("git", "describe", "--tags", "--abbrev=0").Output()
		base = strings.TrimSpace(string(out))
	}
	if base == "" {
		fmt.Println("No release yet, so there is nothing to compare the schemas with. Passing.")
		return nil
	}
	files, err := filepath.Glob(filepath.Join(schemaDir, "*.json"))
	if err != nil {
		return err
	}
	cur, old := schemadiff.Schemas{}, schemadiff.Schemas{}
	for _, f := range files {
		name := filepath.Base(f)
		if cur[name], err = os.ReadFile(f); err != nil {
			return err
		}
		// A schema that the release didn't have is new, and isn't compared.
		if out, err := exec.Command("git", "show", base+":"+schemaDir+"/"+name).Output(); err == nil {
			old[name] = out
		}
	}
	curLog, err := os.ReadFile(changelogFile)
	if err != nil {
		return err
	}
	var releasedLog []byte
	if out, err := exec.Command("git", "show", base+":"+changelogFile).Output(); err == nil {
		releasedLog = out
	}
	released, err := entries(releasedLog)
	if err != nil {
		return fmt.Errorf("the release's changelog: %w", err)
	}
	current, err := entries(curLog)
	if err != nil {
		return fmt.Errorf("the changelog: %w", err)
	}
	breaks, err := schemadiff.Diff(old, cur)
	if err != nil {
		return err
	}
	bad := schemadiff.Unexplained(breaks, released, current)
	if len(bad) == 0 {
		fmt.Printf("No unexplained breaking changes since %s.\n", base)
		return nil
	}
	fmt.Printf("Breaking changes to the file formats since %s, with no new version and changelog entry:\n\n", base)
	for _, b := range bad {
		fmt.Println(schemadiff.Advice(b, released))
		fmt.Println()
	}
	os.Exit(1)
	return nil
}

func entries(data []byte) ([]schemadiff.Entry, error) {
	var f struct {
		Changes []schemadiff.Entry `yaml:"changes"`
	}
	if len(data) == 0 {
		return nil, nil
	}
	if err := yaml.Unmarshal(data, &f); err != nil {
		return nil, err
	}
	return f.Changes, nil
}
