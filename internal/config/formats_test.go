package config_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/goccy/go-yaml"

	"github.com/Yud/minimill/internal/config"
	contract "github.com/Yud/minimill/internal/contracts/config"
)

// testdata/formats/<kind>/v<N>/ holds sample files in version N of a kind's
// format: workflow, agent, shared_step, folder_config, projects or triggers
// (the schema's file name). Keep every sample, so an old file stays proof
// that old files still load. A sample that no longer loads must fail with
// its changelog entry. See "Breaking changes to a file format" in
// guides/backend.md.
const formatsDir = "testdata/formats"

// formatKinds are the kinds of file, each with a schema in schemas/.
var formatKinds = []string{"workflow", "agent", "shared_step", "folder_config", "projects", "triggers"}

// supportFiles are the files a sample may point to. Agent and shared step
// samples are loaded through the workflow w.
var supportFiles = map[string]string{
	"workflows/w/prompts/p.md":      "Do the work.\n",
	"workflows/w/schemas/out.json":  `{"type": "object"}`,
	"workflows/child/workflow.yaml": "name: child\ninputs:\n  a: { type: number }\noutcomes: { done: succeeded }\nsteps:\n  - { id: a, shell: 'true' }\n  - end: done\n",
	"agents/dev.md":                 "---\nname: dev\n---\nYou write code.\n",
	"steps/gate.yaml":               "step:\n  shell: 'true'\n",
}

// loadSample loads one sample file the way Minimill does and returns its
// problems that are errors.
func loadSample(t *testing.T, kind, name string, data []byte) string {
	t.Helper()
	files := map[string]string{}
	for k, v := range supportFiles {
		files[k] = v
	}
	switch kind {
	case "workflow":
		files["workflows/w/workflow.yaml"] = string(data)
	case "agent":
		delete(files, "agents/dev.md")
		files["agents/dev.md"] = string(data)
		files["workflows/w/workflow.yaml"] = "name: w\nsteps:\n  - { id: a, agent: dev, prompt: hi }\n"
	case "shared_step":
		delete(files, "steps/gate.yaml")
		files["steps/gate.yaml"] = string(data)
		files["workflows/w/workflow.yaml"] = "name: w\noutcomes: { rejected: failed }\nsteps:\n  - { id: a, step: gate }\n"
	default:
		return loadSettingsSample(t, kind, filepath.Base(name), data)
	}
	fsys := fstest.MapFS{}
	for p, c := range files {
		fsys[p] = &fstest.MapFile{Data: []byte(c)}
	}
	_, problems := config.LoadWorkflow([]config.Tier{{Origin: contract.OriginProject, FS: fsys, Root: "p"}}, "w", config.LoadOptions{})
	return errorsOf(problems)
}

// loadSettingsSample loads a folder_config, projects or triggers sample in a
// fresh Minimill folder.
func loadSettingsSample(t *testing.T, kind, name string, data []byte) string {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, ".minimill")
	repo := filepath.Join(home, "repo")
	for _, d := range []string{dir, filepath.Join(repo, ".git")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p, s string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	projects := "- { id: prj_aaaaaaaaaaaaaaaa, name: proj, path: " + repo + " }\n"
	switch kind {
	case "folder_config":
		write(filepath.Join(dir, "projects.yaml"), projects)
		file := filepath.Join(dir, "config.yaml")
		if strings.HasPrefix(name, "project-") { // the project's own settings
			r, err := config.New(config.Options{Home: home, Dir: dir})
			if err != nil || len(r.Projects()) != 1 {
				t.Fatalf("projects: %v, %v", r.Projects(), err)
			}
			if err := r.EnsureProjectDir(r.Projects()[0]); err != nil {
				t.Fatal(err)
			}
			file = r.ProjectSettingsFile(r.Projects()[0])
		}
		write(file, string(data))
	case "projects":
		write(filepath.Join(dir, "projects.yaml"), strings.ReplaceAll(string(data), "$REPO", repo))
	case "triggers":
		write(filepath.Join(dir, "projects.yaml"), projects)
		write(filepath.Join(dir, "triggers.yaml"), string(data))
	}
	reg, err := config.New(config.Options{Home: home, Dir: dir, Changelog: currentChangelog(t)})
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Projects()) == 1 && reg.Projects()[0].Broken == "" {
		_, err := reg.SaveWorkflow(reg.Projects()[0].Name, "w", contract.WorkflowEdit{Origin: contract.OriginProject, Files: wfFiles("name: w\nworkspace: { source: new_branch }\nvars: { greeting: hi }\ninputs:\n  title: { type: string }\n  size: { type: number }\n  fast: { type: boolean }\nsteps:\n  - { id: a, shell: 'true' }\n")})
		if err != nil {
			t.Fatal(err)
		}
	}

	return errorsOf(reg.Validate())
}

func errorsOf(ps []contract.Problem) string {
	var errs contract.Problems
	for _, p := range ps {
		if !p.Warning {
			errs = append(errs, p)
		}
	}
	return errs.Error()
}

func currentChangelog(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("../../shipped/docs/changelog.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// currentVersion is a kind's newest format version: the changelog's newest
// entry for it, or 1.
func currentVersion(t *testing.T, kind string) int {
	t.Helper()
	var f struct {
		Changes []struct {
			Kind    string `yaml:"kind"`
			Version int    `yaml:"version"`
		} `yaml:"changes"`
	}
	if err := yaml.Unmarshal(currentChangelog(t), &f); err != nil {
		t.Fatal(err)
	}
	v := 1
	for _, c := range f.Changes {
		if c.Kind == kind {
			v = max(v, c.Version)
		}
	}
	return v
}

// sampleDoc is a sample as data: an agent's front matter, or the YAML.
func sampleDoc(t *testing.T, kind string, data []byte) any {
	t.Helper()
	if kind == "agent" {
		parts := strings.SplitN(string(data), "---\n", 3)
		if len(parts) < 3 {
			t.Fatal("an agent sample starts with front matter")
		}
		data = []byte(parts[1])
	}
	var doc any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func collectKeys(v any, keys map[string]bool) {
	switch n := v.(type) {
	case map[string]any:
		for k, child := range n {
			keys[k] = true
			collectKeys(child, keys)
		}
	case []any:
		for _, child := range n {
			collectKeys(child, keys)
		}
	}
}

// schemaFields collects the name of every property a schema lists.
func schemaFields(v any, names map[string]bool) {
	switch n := v.(type) {
	case map[string]any:
		if props, ok := n["properties"].(map[string]any); ok {
			for k := range props {
				names[k] = true
			}
		}
		for _, child := range n {
			schemaFields(child, names)
		}
	case []any:
		for _, child := range n {
			schemaFields(child, names)
		}
	}
}

// TestFormatSamples: each sample file of each version of each kind loads, or
// fails with its changelog entry. The samples cover every field, which also
// catches rules that are in Go code and not in a schema.
func TestFormatSamples(t *testing.T) {
	if _, err := config.New(config.Options{Home: t.TempDir(), Changelog: currentChangelog(t)}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { config.New(config.Options{Home: t.TempDir()}) })
	for _, kind := range formatKinds {
		t.Run(kind, func(t *testing.T) {
			current := currentVersion(t, kind)
			if _, err := os.Stat(filepath.Join(formatsDir, kind, "v"+itoa(current))); err != nil {
				t.Fatalf("no samples for %s format version %d: add them in %s/%s/v%d", kind, current, formatsDir, kind, current)
			}
			seen := map[string]bool{}
			versions, _ := filepath.Glob(filepath.Join(formatsDir, kind, "v*"))
			for _, vdir := range versions {
				version := atoi(strings.TrimPrefix(filepath.Base(vdir), "v"))
				samples, _ := filepath.Glob(filepath.Join(vdir, "*"))
				if len(samples) == 0 {
					t.Errorf("%s: no samples", vdir)
				}
				for _, sample := range samples {
					data, err := os.ReadFile(sample)
					if err != nil {
						t.Fatal(err)
					}
					doc := sampleDoc(t, kind, data)
					collectKeys(doc, seen)
					if m, _ := doc.(map[string]any); version > 1 && m["version"] != uint64(version) {
						t.Errorf("%s: a version %d sample says `version: %d`", sample, version, version)
					}
					got := loadSample(t, kind, sample, data)
					switch {
					case got == "":
					case version < current && strings.Contains(got, "changed in format version"):
						// An old file that the current format refuses, with its entry.
					case version < current:
						t.Errorf("%s fails without its changelog entry:\n%s", sample, got)
					default:
						t.Errorf("%s doesn't load:\n%s", sample, got)
					}
				}
			}
			schema, err := os.ReadFile("schemas/" + kind + ".json")
			if err != nil {
				t.Fatal(err)
			}
			var doc any
			if err := json.Unmarshal(schema, &doc); err != nil {
				t.Fatal(err)
			}
			fields := map[string]bool{}
			schemaFields(doc, fields)
			for f := range fields {
				if !seen[f] {
					t.Errorf("no %s sample uses the field %q: add it to a sample", kind, f)
				}
			}
		})
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func atoi(s string) int {
	var n int
	_ = json.Unmarshal([]byte(s), &n)
	return n
}
