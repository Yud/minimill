package config_test

import (
	"errors"
	"maps"
	"os"
	"strings"
	"testing"

	"github.com/Yud/minimill/internal/contracts/base"
	contract "github.com/Yud/minimill/internal/contracts/config"
)

func TestProjectSettings(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/projects.yaml": "- { path: ~/work/a/backend }\n",
		"work/a/backend/.git/":    "",
		"work/a/.minimill.yaml": `
git: { user_name: Folder, user_email: folder@a.com }
commands: { test: make test, lint: make lint }
`,
		"work/a/backend/.minimill.yaml": "commands: { test: make repo-test }\n",
		".minimill/projects/backend.yaml": `
runtime: cursor
git: { user_name: Project }
commands: { test: make project-test }
connectors:
  jira:
    config: { base_url: https://a.atlassian.net }
    credential: { kind: token, ref: "keychain://minimill/backend/jira" }
`,
	})
	s, err := f.reg.Settings(f.path("work/a/backend"))
	if err != nil {
		t.Fatal(err)
	}
	// The project's settings are innermost: they win over the repo's own.
	if s.Git.UserName != "Project" || s.Git.UserEmail != "folder@a.com" {
		t.Errorf("git: %+v", s.Git)
	}
	if c := s.Repo.Commands; c["test"] != "make project-test" || c["lint"] != "make lint" {
		t.Errorf("commands: %v", c)
	}
	if s.Runtime != "cursor" {
		t.Errorf("runtime = %q", s.Runtime)
	}
	// Settings kept under the project's name are moved to its id's folder.
	if last := s.Sources[len(s.Sources)-1]; !strings.Contains(last, "/.minimill/projects/prj_") || !strings.HasSuffix(last, "/settings.yaml") {
		t.Errorf("sources: %v", s.Sources)
	}
	// Its credentials resolve for the project's folder.
	if c := s.Connectors["jira"]; c.Scope != base.Scope(f.path("work/a/backend")) {
		t.Errorf("jira scope = %q", c.Scope)
	}
	d, err := f.reg.Declared()
	if err != nil {
		t.Fatal(err)
	}
	if got := d[base.Scope(f.path("work/a/backend"))]; len(got) != 1 || got[0] != "keychain://minimill/backend/jira" {
		t.Errorf("declared: %v", d)
	}

	// Another folder under the same parent doesn't see it.
	other, err := f.reg.Settings(f.path("work/a/frontend"))
	if err != nil {
		t.Fatal(err)
	}
	if other.Runtime != contract.DefaultRuntime || other.Git.UserName != "Folder" {
		t.Errorf("frontend: runtime %q, git %+v", other.Runtime, other.Git)
	}
}

func TestProjectSettingsHaveNoRepos(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/projects.yaml":         "- { path: ~/work/backend }\n",
		"work/backend/.git/":              "",
		".minimill/projects/backend.yaml": "repos:\n  backend: { setup: make deps }\n",
	})
	if _, err := f.reg.Settings(f.path("work/backend")); err == nil || !strings.Contains(err.Error(), "already about one repo") {
		t.Fatalf("want a problem with repos, got %v", err)
	}
}

func TestProjectsMayShareASecret(t *testing.T) {
	gh := "connectors:\n  github:\n    credential: { kind: token, ref: \"gh://me\" }\n"
	files := map[string]string{
		".minimill/projects.yaml":   "- { name: a, path: ~/work/a/r }\n- { name: b, path: ~/work/b/r }\n",
		"work/a/r/.git/":            "",
		"work/b/r/.git/":            "",
		".minimill/projects/a.yaml": gh,
		".minimill/projects/b.yaml": gh,
	}
	f := newFixture(t, files)
	if ps := f.reg.Validate(); len(ps) != 0 {
		t.Fatalf("two projects may each declare gh://me: %v", ps)
	}
	if _, err := f.reg.Declared(); err != nil {
		t.Fatal(err)
	}

	// A folder config still can't borrow it.
	files = maps.Clone(files)
	files["work/b/.minimill.yaml"] = gh
	f = newFixture(t, files)
	if ps := f.reg.Validate(); len(ps) == 0 || !strings.Contains(ps[0].Message, "also declared") {
		t.Fatalf("want a conflict with a folder config, got %v", ps)
	}
}

func TestDefaultRuntime(t *testing.T) {
	files := maps.Clone(runFiles)
	files["work/a/backend/.minimill/agents/dev.md"] = "---\nname: dev\n---\nYou write code.\n"
	files["work/a/.minimill.yaml"] = "commands: { test: make test }\n"

	f := accepted(t, files, "fix")
	snap, err := f.reg.Snapshot("backend", "fix", map[string]any{"ticket": "ABC-1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if a := snap.Agents["dev"]; a.Runtime != contract.DefaultRuntime {
		t.Errorf("no settings: runtime = %q", a.Runtime)
	}

	files[".minimill/projects/backend.yaml"] = "runtime: codex\n"
	f = accepted(t, files, "fix")
	snap, err = f.reg.Snapshot("backend", "fix", map[string]any{"ticket": "ABC-1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if a := snap.Agents["dev"]; a.Runtime != "codex" {
		t.Errorf("project default: runtime = %q", a.Runtime)
	}
	agents, err := f.reg.Agents("backend")
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 1 || agents[0].Runtime != "" || agents[0].RunsOn != "codex" {
		t.Errorf("agents: %+v", agents)
	}

	// An agent's own runtime wins over the default; an override wins over both.
	files["work/a/backend/.minimill/agents/dev.md"] = "---\nname: dev\nruntime: cursor\n---\nYou write code.\n"
	f = accepted(t, files, "fix")
	snap, _ = f.reg.Snapshot("backend", "fix", map[string]any{"ticket": "ABC-1"}, nil)
	if a := snap.Agents["dev"]; a.Runtime != "cursor" {
		t.Errorf("agent's own: runtime = %q", a.Runtime)
	}
	files[".minimill/projects/backend.yaml"] = "runtime: codex\nagents:\n  dev: { runtime: claude-code }\n"
	f = accepted(t, files, "fix")
	snap, _ = f.reg.Snapshot("backend", "fix", map[string]any{"ticket": "ABC-1"}, nil)
	if a := snap.Agents["dev"]; a.Runtime != "claude-code" {
		t.Errorf("override: runtime = %q", a.Runtime)
	}
}

func TestAddAndRemoveProjects(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/projects.yaml":       "- { path: ~/work/a }\n",
		"work/a/.git/":                  "",
		"work/b/.git/":                  "",
		"work/notrepo/":                 "",
		".minimill/projects/b-api.yaml": "runtime: codex\n",
		".minimill/triggers.yaml":       "- { workflow: fix, project: a, on: { event: x.y }, work_item: { key: k } }\n",
	})
	before, _ := f.reg.Project("a") // written without an id
	p, err := f.reg.AddProject("b-api", string(f.path("work/b")))
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "b-api" || p.Path != f.path("work/b") {
		t.Fatalf("added %+v", p)
	}
	// Its settings were waiting for it.
	if s, _ := f.reg.Settings(p.Path); s.Runtime != "codex" {
		t.Errorf("runtime = %q", s.Runtime)
	}
	data, _ := os.ReadFile(f.reg.ProjectsFile())
	if !strings.Contains(string(data), "path: ~/work/b") {
		t.Errorf("projects file:\n%s", data)
	}

	var ps contract.Problems
	if _, err := f.reg.AddProject("", string(f.path("work/notrepo"))); !errors.As(err, &ps) || ps[0].Field != "path" {
		t.Errorf("not a checkout: %v", err)
	}
	if !strings.Contains(ps.Error(), "isn't a git repo") {
		t.Errorf("not a repo: %v", ps)
	}
	if _, err := f.reg.AddProject("", string(f.path("work/nowhere"))); !errors.As(err, &ps) || !strings.HasSuffix(ps[0].Message, "nowhere doesn't exist") {
		t.Errorf("a folder that doesn't exist: %v", err)
	}
	if _, err := f.reg.AddProject("bad name", string(f.path("work/b"))); !errors.As(err, &ps) || ps[0].Field != "name" {
		t.Errorf("bad name: %v", err)
	}
	if _, err := f.reg.AddProject("", string(f.path("work/b"))); !errors.Is(err, contract.ErrExists) {
		t.Errorf("same path again: %v", err)
	}
	if _, err := f.reg.AddProject("a", string(f.path("work/b"))); !errors.Is(err, contract.ErrExists) {
		t.Errorf("same name again: %v", err)
	}

	if err := f.reg.RemoveProject("a"); !errors.Is(err, contract.ErrInUse) {
		t.Errorf("a trigger uses a: %v", err)
	}
	if err := f.reg.RemoveProject("nope"); !errors.Is(err, contract.ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
	if err := f.reg.RemoveProject("b-api"); err != nil {
		t.Fatal(err)
	}
	if got := f.reg.Projects(); len(got) != 1 || got[0].Name != "a" {
		t.Errorf("after removing: %+v", got)
	}
	if _, err := os.Stat(f.reg.ProjectSettingsFile(p)); err != nil {
		t.Errorf("its settings must be kept: %v", err)
	}
	// Adding the checkout again, under any name, finds its folder: the
	// same id, so its settings and tokens come back.
	again, err := f.reg.AddProject("b-renamed", string(f.path("work/b")))
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != p.ID {
		t.Errorf("id %s, want %s again", again.ID, p.ID)
	}
	if s, _ := f.reg.Settings(again.Path); s.Runtime != "codex" {
		t.Errorf("after adding again: runtime = %q", s.Runtime)
	}
	// Entries written before ids get theirs written out, unchanged.
	data, _ = os.ReadFile(f.reg.ProjectsFile())
	a, _ := f.reg.Project("a")
	if !strings.Contains(string(data), "id: "+a.ID) || a.ID != before.ID {
		t.Errorf("projects file:\n%s", data)
	}
}

func TestSaveProjectSettings(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/projects.yaml": "- { path: ~/work/api }\n",
		"work/api/.git/":          "",
	})
	ps, err := f.reg.ProjectSettings("api")
	if err != nil {
		t.Fatal(err)
	}
	if ps.Hash != "" || len(ps.Settings) != 0 || ps.Effective == nil || ps.Effective.Runtime != contract.DefaultRuntime {
		t.Fatalf("no file yet: %+v", ps)
	}
	if l := ps.Effective.AgentLimits; len(l) != 1 || l[0].Scope != base.Everywhere || l[0].Max != contract.DefaultAgentLimit {
		t.Errorf("no limit set, so the default: %+v", l)
	}

	// Create it.
	ps, err = f.reg.SaveProjectSettings("api", map[string]any{
		"git":     map[string]any{"user_name": "Ada"},
		"runtime": "codex",
		"limits":  map[string]any{"agents": float64(2)},
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if ps.YAML != "version: 1\nruntime: codex\ngit:\n  user_name: Ada\nlimits:\n  agents: 2\n" {
		t.Errorf("created:\n%s", ps.YAML)
	}
	if ps.Effective.Runtime != "codex" {
		t.Errorf("effective runtime = %q", ps.Effective.Runtime)
	}

	// You add comments by hand; saving from the GUI keeps them.
	commented := "# Client project\nruntime: codex # they pay for Codex\ngit:\n  # who commits\n  user_name: Ada\nlimits:\n  agents: 2\n"
	if err := os.WriteFile(f.settingsFile(t, "api"), []byte(commented), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.reg.SaveProjectSettings("api", map[string]any{"runtime": "cursor"}, ps.Hash); !errors.Is(err, contract.ErrChanged) {
		t.Fatalf("stale hash: %v", err)
	}
	ps, _ = f.reg.ProjectSettings("api")
	ps, err = f.reg.SaveProjectSettings("api", map[string]any{
		"runtime": "cursor",
		"git":     map[string]any{"user_name": "Ada", "user_email": "i@a.com"},
		"limits":  map[string]any{"agents": float64(2)},
	}, ps.Hash)
	if err != nil {
		t.Fatal(err)
	}
	want := "# Client project\nruntime: cursor # they pay for Codex\ngit:\n  # who commits\n  user_name: Ada\n  user_email: i@a.com\nlimits:\n  agents: 2\nversion: 1\n"
	if ps.YAML != want {
		t.Errorf("comments lost:\n%s\nwant:\n%s", ps.YAML, want)
	}

	// Invalid settings write nothing.
	_, err = f.reg.SaveProjectSettings("api", map[string]any{"runtime": "Not A Name"}, ps.Hash)
	var probs contract.Problems
	if !errors.As(err, &probs) || probs[0].Field != "runtime" {
		t.Errorf("invalid: %v", err)
	}
	if data, _ := os.ReadFile(f.settingsFile(t, "api")); string(data) != want {
		t.Errorf("an invalid save changed the file:\n%s", data)
	}
	if _, err := f.reg.SaveProjectSettings("api", map[string]any{"repos": map[string]any{}}, ps.Hash); !errors.As(err, &probs) {
		t.Errorf("repos: %v", err)
	}
	if _, err := f.reg.SaveProjectSettings("nope", nil, ""); !errors.Is(err, contract.ErrNotFound) {
		t.Errorf("unknown project: %v", err)
	}
}

func TestImportProjectSettings(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/projects.yaml":   "- { path: ~/work/a }\n- { path: ~/work/b }\n",
		"work/a/.git/":              "",
		"work/b/.git/":              "",
		".minimill/projects/a.yaml": "# exported from a\nruntime: codex\n",
	})
	a, _ := f.reg.ProjectSettings("a")
	b, err := f.reg.ImportProjectSettings("b", []byte(a.YAML), "")
	if err != nil {
		t.Fatal(err)
	}
	if b.YAML != a.YAML || b.Effective.Runtime != "codex" {
		t.Errorf("imported: %+v", b)
	}
	if _, err := f.reg.ImportProjectSettings("b", []byte("runtime: [x]\n"), b.Hash); err == nil {
		t.Error("invalid YAML must be refused")
	}
	if _, err := f.reg.ImportProjectSettings("b", []byte(a.YAML), ""); !errors.Is(err, contract.ErrExists) {
		t.Errorf("creating over an existing file: %v", err)
	}
}

func TestSaveRefusesASecretAFolderConfigDeclares(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/projects.yaml": "- { name: a, path: ~/work/a/r }\n- { name: b, path: ~/work/b/r }\n",
		"work/a/r/.git/":          "",
		"work/b/r/.git/":          "",
		"work/b/.minimill.yaml":   "connectors:\n  github:\n    credential: { kind: token, ref: \"gh://me\" }\n",
	})
	_, err := f.reg.SaveProjectSettings("a", map[string]any{
		"connectors": map[string]any{"github": map[string]any{"credential": map[string]any{"kind": "token", "ref": "gh://me"}}},
	}, "")
	var probs contract.Problems
	if !errors.As(err, &probs) || !strings.Contains(probs[0].Message, "also declared") {
		t.Fatalf("want a conflict, got %v", err)
	}
	if _, err := os.Stat(f.settingsFile(t, "a")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused file must be gone: %v", err)
	}
}

// settingsFile is the path of a project's settings, found by its name.
func (f fixture) settingsFile(t *testing.T, name string) string {
	t.Helper()
	p, err := f.reg.Project(name)
	if err != nil {
		t.Fatal(err)
	}
	return f.reg.ProjectSettingsFile(p)
}

func TestRenameProject(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/projects.yaml": "- { path: ~/work/a }\n- { name: b, path: ~/work/b }\n",
		"work/a/.git/":            "",
		"work/b/.git/":            "",
		".minimill/triggers.yaml": "- { workflow: fix, project: a, on: { event: x.y }, work_item: { key: k } }\n",
	})
	a, _ := f.reg.Project("a") // written without an id
	if byID, err := f.reg.Project(a.ID); err != nil || byID.Name != "a" {
		t.Fatalf("by id: %+v, %v", byID, err)
	}

	var ps contract.Problems
	for _, bad := range []string{"bad name", "prj_abc"} {
		if _, err := f.reg.RenameProject("a", bad); !errors.As(err, &ps) || ps[0].Field != "name" {
			t.Errorf("rename to %q: %v", bad, err)
		}
	}
	if _, err := f.reg.RenameProject("a", "b"); !errors.Is(err, contract.ErrExists) {
		t.Errorf("rename to a taken name: %v", err)
	}
	if _, err := f.reg.RenameProject("nope", "c"); !errors.Is(err, contract.ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}

	p, err := f.reg.RenameProject(a.ID, "app")
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != a.ID || p.Name != "app" || p.Path != a.Path {
		t.Fatalf("renamed %+v, was %+v", p, a)
	}
	if _, err := f.reg.Project("a"); !errors.Is(err, contract.ErrNotFound) {
		t.Errorf("the old name still finds it: %v", err)
	}
	// The trigger names it by id now, so it still finds it.
	data, _ := os.ReadFile(f.reg.TriggersFile())
	if !strings.Contains(string(data), "project: "+a.ID) {
		t.Errorf("triggers file:\n%s", data)
	}
	ts := f.reg.Triggers()
	if len(ts) != 1 || ts[0].Project != a.ID || ts[0].ProjectName != "app" || strings.Contains(ts[0].Broken, "isn't in") {
		t.Errorf("triggers: %+v", ts)
	}
	// Removing it still sees the trigger.
	if err := f.reg.RemoveProject("app"); !errors.Is(err, contract.ErrInUse) {
		t.Errorf("a trigger uses it: %v", err)
	}
}
