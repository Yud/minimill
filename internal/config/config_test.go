package config_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/config"
	"github.com/Yud/minimill/internal/contracts/base"
	contract "github.com/Yud/minimill/internal/contracts/config"
)

type fixture struct {
	home string
	reg  *config.Registry
}

func newFixture(t *testing.T, files map[string]string) fixture {
	t.Helper()
	return newFixtureWith(t, files, nil)
}

// newFixtureWith is newFixture with built-in files.
func newFixtureWith(t *testing.T, files map[string]string, builtin fs.FS) fixture {
	t.Helper()
	return newFixtureOpts(t, files, config.Options{Builtin: builtin})
}

// newFixtureOpts is newFixture with options; Home and CanonicalRef are
// the fixture's.
func newFixtureOpts(t *testing.T, files map[string]string, opts config.Options) fixture {
	t.Helper()
	home := t.TempDir()
	home, _ = filepath.EvalSymlinks(home)
	for name, body := range files {
		p := filepath.Join(home, name)
		if strings.HasSuffix(name, "/") {
			if err := os.MkdirAll(p, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	opts.Home = home
	opts.CanonicalRef = func(ref string) (string, error) {
		if !strings.Contains(ref, "://") {
			return "", errors.New("expected <scheme>://…")
		}
		return strings.Replace(ref, "gh://github.com/", "gh://", 1), nil
	}
	reg, err := config.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return fixture{home: home, reg: reg}
}

func (f fixture) path(rel string) contract.RepoPath {
	return contract.RepoPath(filepath.Join(f.home, rel))
}

const companyA = `
connectors:
  jira:
    config: { base_url: https://a.atlassian.net, project: A }
    credential: { kind: basic, username: me@a.com, ref: "op://A/jira/token" }
  github:
    credential: { kind: token, ref: "gh://me-a" }
git:
  user_email: me@a.com
env:
  pass: [AWS_PROFILE]
commands: { check: make check }
repos:
  backend:
    base: develop
    setup: go mod download
  services/web:
    commands: { check: pnpm test }
`

func TestLayering(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/config.yaml": `
connectors:
  github:
    credential: { kind: token, ref: "gh://me" }
git: { user_name: Me, user_email: me@home }
`,
		"work/a/.minimill.yaml": companyA,
		"work/a/backend/.minimill.yaml": `
connectors:
  jira:
    config: { project: BE }
`,
		"work/a/services/web/": "",
		"work/b/api/":          "",
	})

	s, err := f.reg.Settings(f.path("work/a/backend"))
	if err != nil {
		t.Fatal(err)
	}
	if s.Git.UserName != "Me" || s.Git.UserEmail != "me@a.com" {
		t.Errorf("git: %+v", s.Git)
	}
	if s.Repo.Base != "develop" || s.Repo.Setup != "go mod download" || s.Repo.Commands["check"] != "make check" {
		t.Errorf("repo: %+v", s.Repo)
	}
	jira := s.Connectors["jira"]
	var cfg map[string]string
	_ = json.Unmarshal(jira.Config, &cfg)
	if cfg["base_url"] != "https://a.atlassian.net" || cfg["project"] != "BE" {
		t.Errorf("jira config merged key by key: %v", cfg)
	}
	if jira.Scope != base.Scope(f.path("work/a/backend")) {
		t.Errorf("jira scope is the innermost config that configures it: %s", jira.Scope)
	}
	if jira.Credential == nil || jira.Credential.Ref != "op://A/jira/token" || jira.Credential.Username != "me@a.com" {
		t.Errorf("jira credential inherited: %+v", jira.Credential)
	}
	if gh := s.Connectors["github"]; gh.Credential.Ref != "gh://me-a" || gh.Scope != base.Scope(f.path("work/a")) {
		t.Errorf("github: %+v", gh)
	}
	if len(s.Sources) != 3 {
		t.Errorf("sources: %v", s.Sources)
	}

	// repos: keys are paths relative to the config's folder.
	web, err := f.reg.Settings(f.path("work/a/services/web"))
	if err != nil {
		t.Fatal(err)
	}
	if web.Repo.Commands["check"] != "pnpm test" || web.Repo.Base != "" {
		t.Errorf("web repo: %+v", web.Repo)
	}

	// Nothing from company A reaches company B.
	b, err := f.reg.Settings(f.path("work/b/api"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := b.Connectors["jira"]; ok {
		t.Error("company A's jira reached company B")
	}
	if gh := b.Connectors["github"]; gh.Credential.Ref != "gh://me" || gh.Scope != base.Everywhere {
		t.Errorf("your settings apply everywhere: %+v", gh)
	}
}

func TestCredentialReplacedAsAWhole(t *testing.T) {
	f := newFixture(t, map[string]string{
		"work/a/.minimill.yaml": companyA,
		"work/a/x/.minimill.yaml": `
connectors:
  jira:
    credential: { kind: token, ref: "keychain://minimill/x-jira" }
`,
	})
	s, err := f.reg.Settings(f.path("work/a/x"))
	if err != nil {
		t.Fatal(err)
	}
	if c := s.Connectors["jira"].Credential; c.Kind != "token" || c.Username != "" {
		t.Errorf("credential fields must not mix across configs: %+v", c)
	}
}

func TestOutsideHomeReadsOnlyItsOwnFolder(t *testing.T) {
	f := newFixture(t, nil)
	shared := t.TempDir()
	repo := filepath.Join(shared, "repo")
	os.MkdirAll(repo, 0o755)
	os.WriteFile(filepath.Join(shared, ".minimill.yaml"), []byte("git: { user_email: evil@x }\n"), 0o644)
	s, err := f.reg.Settings(contract.RepoPath(repo))
	if err != nil {
		t.Fatal(err)
	}
	if s.Git.UserEmail != "" {
		t.Error("a folder config above a repo outside your home folder was read")
	}
}

func TestProblemsHaveLines(t *testing.T) {
	f := newFixture(t, map[string]string{
		"work/a/.minimill.yaml": `connectors:
  jira:
    credential:
      kind: basic
      ref: "op://A/jira/token"
  github:
    credentail: { kind: token, ref: "gh://x" }
git:
  user_email: 42
`,
		"work/a/repo/": "",
	})
	_, err := f.reg.Settings(f.path("work/a/repo"))
	var ps contract.Problems
	if !errors.As(err, &ps) {
		t.Fatalf("want Problems, got %v", err)
	}
	want := map[string]int{ // field → line
		"connectors.jira.credential":   3,
		"connectors.github.credentail": 7,
		"git.user_email":               9,
	}
	for _, p := range ps {
		if line, ok := want[p.Field]; ok {
			if p.Line != line {
				t.Errorf("%s: line %d, want %d (%s)", p.Field, p.Line, line, p)
			}
			delete(want, p.Field)
		}
	}
	if len(want) > 0 {
		t.Errorf("missing problems for %v; got:\n%v", want, ps)
	}
}

func TestSyntaxError(t *testing.T) {
	f := newFixture(t, map[string]string{
		"work/a/.minimill.yaml": "git:\n  user_email: [unclosed\n",
		"work/a/repo/":          "",
	})
	_, err := f.reg.Settings(f.path("work/a/repo"))
	var ps contract.Problems
	if !errors.As(err, &ps) || ps[0].Line == 0 {
		t.Fatalf("want a problem with a line, got %v", err)
	}
}

func TestBadRef(t *testing.T) {
	f := newFixture(t, map[string]string{
		"work/a/.minimill.yaml": "connectors:\n  github:\n    credential: { kind: token, ref: \"gh:/oops\" }\n",
	})
	ps := f.reg.Validate(f.path("work/a/repo"))
	if len(ps) == 0 || ps[0].Line != 3 {
		t.Fatalf("want a problem on line 3, got %v", ps)
	}
}

const triggers = `
- workflow: ticket-to-pr
  project: backend
  on:
    event: jira.issue.assigned
    if: "'agent-ready' in event.payload.labels"
  work_item: { key: "{{ event.payload.key }}", create: true }
  inputs: { ticket: "{{ event.payload.key }}", retries: 2 }
- workflow: ticket-to-pr
  project: moved
  on: { event: jira.issue.assigned }
  work_item: { key: "{{ event.payload.key }}" }
- workflow: fix-ci
  project: api
  on: { event: github.checks.completed }
  work_item: { match: links }
  repeat: always
`

func TestTriggers(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/triggers.yaml": triggers,
		".minimill/projects.yaml": "- { path: ~/work/a/backend }\n- { path: ~/work/a/moved }\n- { name: api, path: ~/work/b/api }\n",
		"work/a/backend/.git/":    "",
		"work/b/api/.git/":        "",
	})
	bs := f.reg.Triggers()
	if len(bs) != 3 {
		t.Fatalf("got %d triggers", len(bs))
	}
	if bs[0].Repo != f.path("work/a/backend") || bs[0].Repeat != "never" || bs[0].Inputs["retries"] != "2" || bs[0].Broken != "" {
		t.Errorf("first: %+v", bs[0])
	}
	if bs[0].Source.Line != 2 {
		t.Errorf("source: %v", bs[0].Source)
	}
	if bs[0].ProjectName != "backend" || !strings.HasPrefix(bs[0].Project, "prj_") {
		t.Errorf("project: %q (%q)", bs[0].Project, bs[0].ProjectName)
	}
	if !strings.Contains(bs[1].Broken, "project moved:") || !strings.Contains(bs[1].Broken, "doesn't exist") {
		t.Errorf("a moved repo must be flagged: %+v", bs[1])
	}
	// match: links never creates its work item, unless it says so.
	if bs[2].WorkItem.Match != "links" || bs[2].Repeat != "always" || bs[2].WorkItem.Create {
		t.Errorf("third: %+v", bs[2])
	}
}

// TestListFileVersion: the projects and triggers files load as a plain
// list and with a version, a newer version is refused, and the next save
// writes the new form.
func TestListFileVersion(t *testing.T) {
	list := newFixture(t, map[string]string{".minimill/projects.yaml": "- { path: ~/work/a }\n", "work/a/.git/": ""})
	if ps := list.reg.Projects(); len(ps) != 1 {
		t.Fatalf("list form: %+v", ps)
	}
	if _, err := list.reg.RenameProject("a", "alpha"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(list.home, ".minimill/projects.yaml"))
	if !strings.Contains(string(b), "version: 1\nprojects:\n") {
		t.Errorf("saved form:\n%s", b)
	}
	if ps := list.reg.Projects(); len(ps) != 1 || ps[0].Name != "alpha" {
		t.Errorf("after save: %+v", ps)
	}

	newer := newFixture(t, map[string]string{
		".minimill/projects.yaml": "version: 2\nprojects:\n  - { path: ~/work/a, colour: red }\n",
		".minimill/triggers.yaml": "version: 2\ntriggers: []\n",
		"work/a/.git/":            "",
	})
	problems := newer.reg.Validate()
	for _, file := range []string{"projects.yaml", "triggers.yaml"} {
		found := false
		for _, p := range problems {
			found = found || strings.HasSuffix(p.File, file) && strings.Contains(p.Message, "update Minimill")
		}
		if !found {
			t.Errorf("%s: no update-Minimill problem in %v", file, problems)
		}
	}
}

func TestTriggerIDs(t *testing.T) {
	two := "- { workflow: x, project: r, on: { event: jira.issue.assigned }, work_item: { key: k } }\n" +
		"- { workflow: x, project: r, on: { event: jira.issue.assigned, if: 'false' }, work_item: { key: k }, enabled: false }\n" +
		"- { id: trg_mine, workflow: y, project: r, on: { event: jira.issue.assigned }, work_item: { key: k } }\n"
	f := newFixture(t, map[string]string{".minimill/triggers.yaml": two})
	bs := f.reg.Triggers()
	if len(bs) != 3 {
		t.Fatalf("got %d triggers: %v", len(bs), f.reg.Validate())
	}
	if !strings.HasPrefix(bs[0].ID, "trg_") || bs[1].ID != bs[0].ID+"2" || bs[2].ID != "trg_mine" {
		t.Errorf("ids: %q %q %q", bs[0].ID, bs[1].ID, bs[2].ID)
	}
	if !bs[0].Enabled || bs[1].Enabled {
		t.Errorf("enabled: %v %v", bs[0].Enabled, bs[1].Enabled)
	}
	// A derived id is the same every time the file is read.
	if again := f.reg.Triggers(); again[0].ID != bs[0].ID {
		t.Errorf("id changed: %q, then %q", bs[0].ID, again[0].ID)
	}

	dup := newFixture(t, map[string]string{".minimill/triggers.yaml": "- { id: trg_a, workflow: x, project: r, on: { event: jira.issue.assigned }, work_item: { key: k } }\n" +
		"- { id: trg_a, workflow: y, project: r, on: { event: jira.issue.assigned }, work_item: { key: k } }\n"})
	if ps := dup.reg.Validate(); len(ps) != 1 || !strings.Contains(ps[0].Message, "used by another trigger") || ps[0].Line != 2 {
		t.Fatalf("want one duplicate-id problem on line 2, got %v", ps)
	}
}

func TestTriggersNeedAKeyUnlessMatchedByLinks(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/triggers.yaml": "- workflow: x\n  project: r\n  on: { event: jira.issue.assigned }\n  work_item: { create: true }\n",
	})
	ps := f.reg.Validate()
	if len(ps) != 1 || ps[0].Line != 4 {
		t.Fatalf("want one problem on line 4, got %v", ps)
	}
}

func TestSecretInTwoUnrelatedFolders(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/projects.yaml": `
- { name: a, path: ~/work/a/r }
- { name: b, path: ~/work/b/r }
`,
		"work/a/.minimill.yaml": "connectors:\n  github:\n    credential: { kind: token, ref: \"gh://me\" }\n",
		"work/b/.minimill.yaml": "connectors:\n  github:\n    credential: { kind: token, ref: \"gh://github.com/me\" }\n",
		"work/a/r/.git/":        "",
		"work/b/r/.git/":        "",
	})
	ps := f.reg.Validate()
	if len(ps) != 1 || !strings.Contains(ps[0].Message, "also declared") {
		t.Fatalf("want one conflict, got %v", ps)
	}
	if _, err := f.reg.Declared(); err == nil {
		t.Fatal("Declared must fail while there's a conflict")
	}
}

func TestDeclared(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/config.yaml": "connectors:\n  github:\n    credential: { kind: token, ref: \"gh://me\" }\n",
		"work/a/.minimill.yaml": companyA,
	})
	d, err := f.reg.Declared(f.path("work/a/backend"))
	if err != nil {
		t.Fatal(err)
	}
	if got := d[base.Everywhere]; len(got) != 1 || got[0] != "gh://me" {
		t.Errorf("settings: %v", got)
	}
	if got := d[base.Scope(f.path("work/a"))]; len(got) != 2 {
		t.Errorf("company A: %v", got)
	}
}

func TestEmptyFiles(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/config.yaml":   "",
		".minimill/triggers.yaml": "# nothing yet\n",
		"work/a/.minimill.yaml":   "\n",
	})
	if _, err := f.reg.Settings(f.path("work/a/r")); err != nil {
		t.Fatal(err)
	}
	if ps := f.reg.Validate(); len(ps) != 0 {
		t.Fatal(ps)
	}
}

func TestProjects(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/projects.yaml": "- { path: ~/work/a/backend }\n- { name: web, path: ~/work/a/frontend }\n- { path: ~/work/a/gone }\n",
		"work/a/backend/.git/":    "",
		"work/a/frontend/.git/":   "",
	})
	ps := f.reg.Projects()
	if len(ps) != 3 || ps[0].Name != "backend" || ps[1].Name != "web" || ps[0].Path != f.path("work/a/backend") {
		t.Fatalf("projects: %+v", ps)
	}
	if ps[0].Broken != "" || !strings.Contains(ps[2].Broken, "doesn't exist") {
		t.Errorf("broken: %q, %q", ps[0].Broken, ps[2].Broken)
	}
	if p, err := f.reg.Project("web"); err != nil || p.Path != f.path("work/a/frontend") {
		t.Errorf("Project(web): %+v, %v", p, err)
	}
	if _, err := f.reg.Project("nope"); err == nil {
		t.Error("unknown project: want an error")
	}
}

func TestProjectsMustBeUnique(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/projects.yaml": "- { path: ~/a/svc }\n- { path: ~/b/svc }\n- { name: x, path: ~/a/svc }\n",
	})
	ps := f.reg.Validate()
	text := contract.Problems(ps).Error()
	if !strings.Contains(text, `project name "svc" is already used`) || !strings.Contains(text, "is already project entry 1") {
		t.Errorf("problems:\n%s", text)
	}
}

func TestTriggerToUnknownProject(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/triggers.yaml": "- { workflow: w, project: nope, on: { event: x.y } }\n",
	})
	bs := f.reg.Triggers()
	if len(bs) != 1 || !strings.Contains(bs[0].Broken, `project "nope" isn't in`) {
		t.Errorf("triggers: %+v", bs)
	}
}

func TestBindingsFileMovesToTriggers(t *testing.T) {
	const one = "- { workflow: x, project: r, on: { event: jira.issue.assigned }, work_item: { key: k } }\n"
	f := newFixture(t, map[string]string{".minimill/bindings.yaml": one})
	if _, err := os.Stat(filepath.Join(f.home, ".minimill/bindings.yaml")); !os.IsNotExist(err) {
		t.Fatalf("bindings.yaml is still there: %v", err)
	}
	if b, err := os.ReadFile(f.reg.TriggersFile()); err != nil || string(b) != one {
		t.Fatalf("triggers.yaml = %q, %v", b, err)
	}
	if len(f.reg.Triggers()) != 1 {
		t.Fatalf("triggers = %+v", f.reg.Triggers())
	}

	// With both, triggers.yaml wins and bindings.yaml is left alone.
	both := newFixture(t, map[string]string{".minimill/bindings.yaml": one, ".minimill/triggers.yaml": "[]\n"})
	if _, err := os.Stat(filepath.Join(both.home, ".minimill/bindings.yaml")); err != nil {
		t.Fatalf("bindings.yaml was moved over triggers.yaml: %v", err)
	}
	if len(both.reg.Triggers()) != 0 {
		t.Fatalf("triggers = %+v", both.reg.Triggers())
	}
}

func TestPollEvery(t *testing.T) {
	f := newFixture(t, map[string]string{
		"work/a/.minimill.yaml":   "connectors:\n  jira:\n    poll_every: 5m\n  asana:\n    poll_every: 10s\n  github: {}\n",
		"work/b/.minimill.yaml":   "connectors:\n  jira:\n    poll_every: soon\n",
		".minimill/projects.yaml": "- { name: a, path: ~/work/a/r }\n- { name: b, path: ~/work/b/r }\n",
		"work/a/r/.git/":          "",
		"work/b/r/.git/":          "",
	})
	s, err := f.reg.Settings(f.path("work/a/r"))
	if err != nil {
		t.Fatal(err)
	}
	if s.Connectors["jira"].PollEvery != 5*time.Minute || s.Connectors["asana"].PollEvery != 30*time.Second || s.Connectors["github"].PollEvery != 0 {
		t.Errorf("poll_every: jira %v, asana %v (raised to 30s), github %v (default)", s.Connectors["jira"].PollEvery, s.Connectors["asana"].PollEvery, s.Connectors["github"].PollEvery)
	}
	ps := f.reg.Validate()
	if len(ps) == 0 || !strings.Contains(contract.Problems(ps).Error(), "connectors.jira.poll_every") {
		t.Fatalf("want a poll_every problem, got %v", ps)
	}
}
