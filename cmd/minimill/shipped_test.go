package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Yud/minimill/internal/config"
	"github.com/Yud/minimill/internal/connectors/builtin"
	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
	"github.com/Yud/minimill/internal/lib/expr"
	"github.com/Yud/minimill/shipped"
)

// Copy the shipped templates into the test project with their original IDs,
// as when adopting them for an existing trigger or a waiting run.
func installShippedWorkflows(t *testing.T, app string, reg *config.Registry) {
	t.Helper()
	root := filepath.Join(app, ".minimill")
	for _, dir := range []string{"workflows", "agents", "steps"} {
		if err := fs.WalkDir(shipped.FS(), dir, func(name string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			switch name {
			case "workflows/build-connector", "workflows/check-go", "workflows/connector-test-and-fix":
				return fs.SkipDir
			case "agents/chief-of-staff.md", "agents/connector-builder.md":
				return nil
			}
			target := filepath.Join(root, name)
			if entry.IsDir() {
				return os.MkdirAll(target, 0o755)
			}
			data, err := fs.ReadFile(shipped.FS(), name)
			if err != nil {
				return err
			}
			return os.WriteFile(target, data, 0o644)
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := reg.AcceptWorkflow("app", "ticket-to-pr"); err != nil {
		t.Fatal(err)
	}
}

// TestShippedWorkflows loads the built-in workflows as a project sees
// them, checked against the built-in connectors' actions: they have no
// problems, not even warnings, and ticket-to-pr freezes into a run for
// either tracker: they call interfaces, which the connectors serve.
func TestShippedWorkflows(t *testing.T) {
	home := t.TempDir()
	app := filepath.Join(home, "work", "app")
	for _, dir := range []string{filepath.Join(app, ".git"), filepath.Join(home, ".minimill")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, ".minimill", "projects.yaml"), []byte("- { path: ~/work/app }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := config.New(config.Options{Home: home, Builtin: shipped.FS(), Actions: builtinActions(), Events: builtinEvents()})
	if err != nil {
		t.Fatal(err)
	}
	installShippedWorkflows(t, app, reg)
	infos, err := reg.Workflows("app")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	ids := map[string]string{}
	var startable []string
	// Built-in ids are written by hand: they must look like generated ones,
	// so triggers and state can name them.
	generated := regexp.MustCompile(`^wf_[a-z2-7]{16}$`)
	for _, in := range infos {
		seen[in.Name] = true
		if in.Startable {
			startable = append(startable, in.Name)
		}
		if !generated.MatchString(in.ID) {
			t.Errorf("%s: id %q isn't wf_ and 16 of a-z2-7", in.Name, in.ID)
		}
		if other, ok := ids[in.ID]; ok {
			t.Errorf("%s and %s share the id %s", in.Name, other, in.ID)
		}
		ids[in.ID] = in.Name
		for _, p := range in.Problems {
			t.Errorf("%s: %s", in.Name, p)
		}
	}
	// The rest are child workflows: only a parent runs them.
	if want := []string{"build-connector", "ticket-to-pr"}; !slices.Equal(startable, want) {
		t.Errorf("startable workflows = %v, want %v", startable, want)
	}
	for _, name := range []string{"ticket-to-pr", "test-and-fix", "security-review-and-fix", "fix-ci", "resolve-conflicts", "address-review", "after-merge", "after-close", "check-pr", "build-connector"} {
		if !seen[name] {
			t.Errorf("%s isn't shipped", name)
		}
	}

	// test-and-fix runs repo.commands.test: a project without one can still
	// start ticket-to-pr; its test step is skipped then (TestMissingCommand
	// in internal/core).

	// The workflows name interfaces, never a vendor:
	// the project's connectors serve them.
	snap, err := reg.Snapshot("app", "ticket-to-pr", map[string]any{"ticket": "ACME-1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkQuestionText(t, snap.Workflows["ticket-to-pr"].Steps)
	if snap.Agents["implementer"] == nil || snap.Agents["security-expert"] == nil {
		t.Errorf("agents %v", snap.Agents)
	}
	actions := map[string]map[string]any{}
	for _, st := range snap.Workflows["ticket-to-pr"].Steps {
		if st.Action != nil {
			actions[st.Action.Name] = st.Action.With
		}
	}
	if _, ok := actions["tracker.ticket.get"]; !ok {
		t.Errorf("ticket-to-pr doesn't read the ticket with tracker.ticket.get: %v", actions)
	}
	// code_host.pr.open gets every field it requires.
	for _, field := range []string{"repo", "head", "base", "title"} {
		if actions["code_host.pr.open"][field] == nil {
			t.Errorf("the pr step doesn't pass %s to code_host.pr.open", field)
		}
	}
	// The PR says when the tests didn't run (skipped, or no test command).
	body, err := expr.Parse(actions["code_host.pr.open"]["body"].(string))
	if err != nil {
		t.Fatal(err)
	}
	for _, skipped := range []bool{false, true} {
		got, err := body.Render(map[string]any{"steps": map[string]any{
			"implement": map[string]any{"output": map[string]any{"summary": "Did it."}},
			"tests":     map[string]any{"skipped": skipped},
			"ticket":    map[string]any{"output": map[string]any{"url": "https://t/1"}},
		}}, expr.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		if want := "Tests weren't run"; strings.Contains(got, want) != skipped || !strings.HasSuffix(got, "Ticket: https://t/1") {
			t.Errorf("skipped=%v: body %q", skipped, got)
		}
	}
	// A folder config that still sets ticket-to-pr's old tracker var: the
	// run starts, and validate warns to remove it.
	if err := os.WriteFile(filepath.Join(home, "work", ".minimill.yaml"), []byte("workflows:\n  ticket-to-pr:\n    vars: { tracker: asana }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Snapshot("app", "ticket-to-pr", map[string]any{"ticket": "ACME-1"}, nil); err != nil {
		t.Errorf("old tracker var: %v", err)
	}
	warned := false
	for _, p := range reg.Validate() {
		if p.Field == "workflows.ticket-to-pr.vars.tracker" {
			warned = p.Warning && strings.Contains(p.Message, "interfaces: { tracker: asana }")
		}
	}
	if !warned {
		t.Errorf("no warning for the old tracker var: %v", reg.Validate())
	}
	for _, child := range []string{"test-and-fix", "security-review-and-fix"} {
		if snap.Workflows[child] == nil {
			t.Errorf("%s isn't frozen with the run", child)
		}
	}
	review, err := expr.Parse(snap.Workflows["security-review-and-fix"].Steps[1].Agent.Prompt)
	if err != nil {
		t.Fatal(err)
	}
	for _, ticket := range []any{nil, "TEST-42"} {
		out, err := review.Render(map[string]any{"inputs": map[string]any{"ticket": ticket}}, expr.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		prompt := fmt.Sprint(out)
		if !strings.Contains(prompt, "git diff refs/minimill/base...HEAD") ||
			strings.Contains(prompt, "tracker") != (ticket != nil) ||
			strings.Contains(prompt, "TEST-42") != (ticket != nil) {
			t.Errorf("review with ticket %v: %s", ticket, prompt)
		}
	}
	// It follows its PR with a route step whose children end it with
	// merged or closed, and checks which in wrap_up.
	var follow *configc.Step
	for _, st := range snap.Workflows["ticket-to-pr"].Steps {
		if st.Route != nil {
			follow = &st
		}
	}
	if follow == nil || !slices.Equal(follow.Route.DoneWhen, []string{"merged", "closed"}) {
		t.Fatalf("ticket-to-pr's route step: %+v", follow)
	}
	// Each case's with, rendered as the run renders it from the GitHub
	// connector's example events, gives inputs its child accepts.
	m, _ := builtin.Manifest("github")
	for _, c := range follow.Route.On {
		data := map[string]any{"repo": map[string]any{"slug": "acme/app"}, "steps": map[string]any{"pr": map[string]any{"output": map[string]any{"number": 4}}}}
		if c.Event != "" {
			var payload any
			if err := json.Unmarshal(m.Events[m.OwnEvent(c.Event)].Example, &payload); err != nil {
				t.Fatalf("%s's example: %v", c.Event, err)
			}
			data["event"] = map[string]any{"payload": payload}
		}
		inputs := map[string]any{}
		for name, src := range c.With {
			tmpl, err := expr.Parse(src.(string))
			if err != nil {
				t.Fatal(err)
			}
			if inputs[name], err = tmpl.Value(data, expr.Limits{}); err != nil {
				t.Fatalf("%s: with.%s: %v", c.Run, name, err)
			}
		}
		child, err := reg.RouteChild("app", c.RunID, c.Run, inputs)
		if err != nil || child.Workflows[c.Run] == nil {
			t.Errorf("route child %s, with %v: %v", c.Run, inputs, err)
		}
	}
	for name, wf := range snap.Workflows {
		for _, st := range wf.Steps {
			if st.Action == nil || st.Action.Name == "git.push" || st.Action.Name == "git.merge" {
				continue
			}
			if _, _, ok := connector.SplitInterface(st.Action.Name); !ok {
				t.Errorf("%s: step %s calls %s, not an interface", name, st.ID, st.Action.Name)
			}
		}
	}
	// A local child forces the import to rewrite a route case. The copy then
	// differs from the template the project uses, so it gets its own name.
	child := follow.Route.On[0].Run
	dir := filepath.Join(app, ".minimill", "workflows", child)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "workflow.yaml"), []byte("name: "+child+"\nsteps: [{ id: local, shell: test }]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	req := configc.ImportRequest{Source: "builtin", Kind: "workflow", Name: "ticket-to-pr"}
	preview, err := reg.Import("app", req, true)
	if err != nil {
		t.Fatal(err)
	}
	req.SourceHashes = make(map[string]string, len(preview.Items))
	for _, item := range preview.Items {
		req.SourceHashes[item.Kind+":"+item.Name] = item.SourceHash
	}
	result, err := reg.Import("app", req, false)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(app, ".minimill", "workflows", "ticket-to-pr-builtin", "workflow.yaml"))
	if err != nil || !strings.Contains(string(b), "run: "+child+"-builtin") {
		t.Fatalf("route child %s was not renamed: %v", child, err)
	}
	for _, c := range follow.Route.On {
		if !slices.ContainsFunc(result.Items, func(i configc.ImportItem) bool { return i.Kind == "workflow" && i.Name == c.Run }) {
			t.Errorf("missing route child %s", c.Run)
		}
	}
}

// TestShippedTriggers: fix-ci and address-review are child workflows, but a
// project can give its copies a workspace to start them on their own.
// Triggers on such copies, naming them by id, load unbroken,
// pass the checks saving makes (the file's schema too), and, rendered
// from the GitHub connector's own examples, give inputs the workflows
// accept: the seams between the built-in workflows, the triggers file and
// the real manifest.
func TestShippedTriggers(t *testing.T) {
	home := t.TempDir()
	app := filepath.Join(home, "work", "app")
	for _, dir := range []string{filepath.Join(app, ".git"), filepath.Join(home, ".minimill")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, path), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".minimill/projects.yaml", "- { path: ~/work/app }\n")
	write("work/.minimill.yaml", "connectors:\n  github: {}\nrepos:\n  app:\n    commands: { test: make test }\n")
	opts := config.Options{Home: home, Builtin: shipped.FS(), Actions: builtinActions(), Events: builtinEvents()}
	reg, err := config.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	installShippedWorkflows(t, app, reg)
	for _, name := range []string{"fix-ci", "address-review"} {
		path := filepath.Join("work", "app", ".minimill", "workflows", name, "workflow.yaml")
		b, err := os.ReadFile(filepath.Join(home, path))
		if err != nil {
			t.Fatal(err)
		}
		write(path, string(b)+"\nworkspace: { source: work_item }\n")
		if _, err := reg.AcceptWorkflow("app", name); err != nil {
			t.Fatal(err)
		}
	}
	infos, err := reg.Workflows("app")
	if err != nil {
		t.Fatal(err)
	}
	id := map[string]string{}
	for _, in := range infos {
		id[in.Name] = in.ID
	}
	write(".minimill/triggers.yaml", `
- workflow: `+id["fix-ci"]+`
  project: app
  on: { event: code_host.checks.completed, if: "event.payload.conclusion == 'failure'" }
  work_item: { match: links }
  inputs: { pr: "{{ event.payload.url }}", repo: "{{ event.payload.repo }}", number: "{{ event.payload.number }}", sha: "{{ event.payload.sha }}" }
  repeat: always
  when: "work_item.runs < 3"
- workflow: `+id["address-review"]+`
  project: app
  on: { event: code_host.review.submitted, if: "event.payload.state == 'changes_requested'" }
  work_item: { match: links }
  inputs: { pr: "{{ event.payload.url }}", repo: "{{ event.payload.repo }}", number: "{{ event.payload.number }}" }
  repeat: always
`)
	if reg, err = config.New(opts); err != nil {
		t.Fatal(err)
	}
	m, ok := builtin.Manifest("github")
	if !ok {
		t.Fatal("no built-in github connector")
	}
	triggers := reg.Triggers()
	if len(triggers) != 2 {
		t.Fatalf("triggers = %+v", triggers)
	}
	for _, tr := range triggers {
		if tr.Broken != "" {
			t.Errorf("%s: broken: %s", tr.Workflow, tr.Broken)
			continue
		}
		for _, p := range reg.TriggerProblems(tr) {
			t.Errorf("%s: %s: %s", tr.Workflow, p.Field, p.Message)
		}
		// The inputs as routing renders them, from the manifest's example.
		var payload any
		if err := json.Unmarshal(m.Events[m.OwnEvent(tr.On.Event)].Example, &payload); err != nil {
			t.Fatalf("%s's example: %v", tr.On.Event, err)
		}
		data := map[string]any{"event": map[string]any{"payload": payload}}
		inputs := map[string]any{}
		for name, src := range tr.Inputs {
			tmpl, err := expr.Parse(src)
			if err != nil {
				t.Fatal(err)
			}
			if inputs[name], err = tmpl.Value(data, expr.Limits{}); err != nil {
				t.Fatalf("%s: inputs.%s: %v", tr.Workflow, name, err)
			}
		}
		if _, err := reg.Snapshot("app", tr.Workflow, inputs, nil); err != nil {
			t.Errorf("%s: the inputs from %s's example: %v", tr.Workflow, tr.On.Event, err)
		}
	}
}

// TestInterfaceEventFields: an interface event's schema takes the fields
// of the connectors implementing it, so a trigger on
// tracker.ticket.assigned can read Asana's project.
func TestInterfaceEventFields(t *testing.T) {
	events := builtinEvents()
	for event, field := range map[string]string{
		"tracker.ticket.assigned":    `"project"`,
		"code_host.checks.completed": `"conclusion"`,
		"asana.task.assigned":        `"project"`,
	} {
		schema, ok := events(event)
		if !ok {
			t.Fatalf("%s: unknown", event)
		}
		if !strings.Contains(string(schema), field) {
			t.Errorf("%s: no %s in %s", event, field, schema)
		}
	}
	if _, ok := events("tracker.ticket.exploded"); ok {
		t.Error("unknown event found")
	}
}

// TestBaseFromTicketFields: a project's base_from_ticket field is checked
// against its tracker's tickets as the built-in manifests give them: a
// field the connector adds, such as Linear's id, is allowed only with
// that connector configured.
func TestBaseFromTicketFields(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "work", "app", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".minimill"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".minimill", "projects.yaml"), []byte("- { path: ~/work/app }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := config.New(config.Options{Home: home, TicketSchema: builtinTicketSchemas()})
	if err != nil {
		t.Fatal(err)
	}
	rule := map[string]any{"field": "id", "regex": "(.+)"}
	if _, err := reg.SaveProjectSettings("app", map[string]any{"base_from_ticket": rule}, ""); err == nil {
		t.Error("id was accepted without a tracker that has it")
	}
	ps, err := reg.SaveProjectSettings("app", map[string]any{"base_from_ticket": rule, "connectors": map[string]any{"linear": map[string]any{}}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if ps.Effective.BaseFromTicket == nil || ps.Effective.BaseFromTicket.Field != "id" {
		t.Errorf("effective: %+v", ps.Effective.BaseFromTicket)
	}
}

// TestBuiltinAgentTools: agents name the built-in connectors' reads, as
// their own or an interface's.
func TestBuiltinAgentTools(t *testing.T) {
	known := builtinAgentTools()
	for _, name := range []string{"github.checks.logs", "code_host.checks.logs"} {
		if !known(name) {
			t.Errorf("%s isn't known", name)
		}
	}
	for _, name := range []string{"github.pr.open", "code_host.pr.open", "checks.logs"} {
		if known(name) {
			t.Errorf("%s is known, but isn't a read offered to agents", name)
		}
	}
}

// TestShippedExternalMCPs: only the chief of staff and connector-builder
// disable external MCPs; the other built-in agents use what you set up.
func TestShippedExternalMCPs(t *testing.T) {
	entries, err := fs.ReadDir(shipped.FS(), "agents")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		b, err := fs.ReadFile(shipped.FS(), "agents/"+e.Name())
		if err != nil {
			t.Fatal(err)
		}
		want := e.Name() == "chief-of-staff.md" || e.Name() == "connector-builder.md"
		if got := strings.Contains(string(b), "\ndisable_external_mcps: true\n"); got != want {
			t.Errorf("%s: disable_external_mcps %v, want %v", e.Name(), got, want)
		}
	}
}

// TestBuildConnectorWorkflow: build-connector freezes with its agent and
// child workflows, and its install step, run as a shell step runs it,
// copies the connector to your checkout and accepts it, also when it's
// accepted as it is already. It copies what git sees, so not gitignored
// files, and refuses what the diff can't show as code.
func TestBuildConnectorWorkflow(t *testing.T) {
	home := t.TempDir()
	app := filepath.Join(home, "work", "app")
	for _, dir := range []string{filepath.Join(app, ".git"), filepath.Join(home, ".minimill")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, ".minimill", "projects.yaml"), []byte("- { path: ~/work/app }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := config.New(config.Options{Home: home, Builtin: shipped.FS(), Actions: builtinActions(), Events: builtinEvents()})
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{
		"workflows/build-connector/workflow.yaml",
		"workflows/check-go/workflow.yaml",
		"workflows/connector-test-and-fix/workflow.yaml",
		"agents/connector-builder.md",
		"agents/chief-of-staff.md",
	} {
		target := filepath.Join(app, ".minimill", file)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte("invalid local definition"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	agents, err := reg.Agents("app")
	if err != nil || len(agents) != 1 || agents[0].Name != "chief-of-staff" || agents[0].Source.Origin != configc.OriginBuiltin || agents[0].Problems.Errors() != nil {
		t.Fatalf("chief agent: %+v, %v", agents, err)
	}
	for _, name := range []string{"build-connector", "check-go", "connector-test-and-fix"} {
		if _, err := reg.AcceptWorkflow("app", name); err == nil || !strings.Contains(err.Error(), "reserved") {
			t.Errorf("accept local %s: %v", name, err)
		}
	}
	snap, err := reg.Snapshot("app", "build-connector", map[string]any{"name": "notes", "api": "https://api.example.com/openapi.json"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkQuestionText(t, snap.Workflows["build-connector"].Steps)
	// The form offers every interface a connector can implement, and none.
	for _, in := range snap.Workflows["build-connector"].Inputs {
		if in.Name != "interface" {
			continue
		}
		want := append(slices.Collect(maps.Keys(connector.Interfaces)), "none")
		slices.Sort(want)
		if got := slices.Sorted(slices.Values(in.Values)); !slices.Equal(got, want) {
			t.Errorf("interface choices = %v, want %v", got, want)
		}
	}
	if snap.Agents["connector-builder"] == nil {
		t.Errorf("agents %v", snap.Agents)
	}
	for _, child := range []string{"check-go", "connector-test-and-fix"} {
		if snap.Workflows[child] == nil {
			t.Errorf("%s isn't frozen with the run", child)
		}
	}
	// A step's script and env, rendered as a shell step renders them: the
	// command sees only repo and vars; env sees inputs too.
	checkout := filepath.Join(t.TempDir(), "my \"checkout\" $(x)")
	if err := os.MkdirAll(filepath.Join(checkout, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	data := map[string]any{
		"repo":   map[string]any{"checkout": checkout, "name": "app"},
		"inputs": map[string]any{"name": "notes"},
	}
	render := func(text string, d map[string]any) string {
		tmpl, err := expr.Parse(text)
		if err != nil {
			t.Fatal(err)
		}
		out, err := tmpl.Render(d, expr.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(out)
	}
	stepScript := func(id string) (string, []string) {
		for _, st := range snap.Workflows["build-connector"].Steps {
			if st.ID != id || st.Shell == nil {
				continue
			}
			var env []string
			for k, v := range st.Shell.Env {
				env = append(env, k+"="+render(v, data))
			}
			return render(st.Shell.Command, map[string]any{"repo": data["repo"]}), env
		}
		t.Fatalf("no %s shell step", id)
		return "", nil
	}

	// The run's clone, a git repo that keeps .minimill/ out of git, with
	// the connector and a gitignored file in it, and a fake minimill that
	// records what it's asked.
	clone, bin := t.TempDir(), t.TempDir()
	src := filepath.Join(clone, ".minimill", "connectors", "notes")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"go.mod": "module notes\n", ".gitignore": "cache/\n", "cache/x.go": "package x\n"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(src, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-c", "user.name=a", "-c", "user.email=a@example.com"}, args...)...)
		cmd.Dir = clone
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(clone, ".gitignore"), []byte("/.minimill/"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("init", "-q")
	git("add", ".gitignore")
	git("commit", "-q", "-m", "base")
	fake := "#!/bin/sh\necho \"$@\" >> \"$LOG\"\nif [ -n \"$ACCEPTED\" ]; then echo 'connector notes is accepted as it is: no change' >&2; exit 1; fi\necho accepted\n"
	if err := os.WriteFile(filepath.Join(bin, "minimill"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "log")
	runStep := func(id, accepted string) error {
		script, env := stepScript(id)
		cmd := exec.Command("/bin/sh", "-c", script)
		cmd.Dir = clone
		cmd.Env = append([]string{"PATH=" + bin + ":/usr/bin:/bin", "LOG=" + log, "ACCEPTED=" + accepted, "TMPDIR=" + os.TempDir()}, env...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%v: %s", err, out)
		}
		return nil
	}
	run := func(accepted string) error { return runStep("install", accepted) }

	// Before scaffold, git doesn't see the connector, and nor did the diff.
	if err := run(""); err == nil || !strings.Contains(err.Error(), "didn't show the connector") {
		t.Errorf("install with the connector gitignored: %v", err)
	}
	// Scaffold stops ignoring .minimill/connectors/, once. The folder is
	// there already, as on a retry, so it doesn't run connector new.
	for range 2 {
		if err := runStep("scaffold", ""); err != nil {
			t.Fatal(err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(clone, ".gitignore")); string(b) != "/.minimill/\n# Added by build-connector, in its own clone only.\n!/.minimill/\n/.minimill/*\n!/.minimill/connectors/\n" {
		t.Errorf(".gitignore after scaffold:\n%s", b)
	}
	if err := run(""); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(checkout, ".minimill", "connectors", "notes", "go.mod")); err != nil || string(b) != "module notes\n" {
		t.Errorf("installed go.mod: %q %v", b, err)
	}
	if b, _ := os.ReadFile(log); string(b) != "connector accept app notes\n" {
		t.Errorf("minimill was run with %q", b)
	}
	if _, err := os.Stat(filepath.Join(checkout, ".minimill", "connectors", "notes", "cache")); !os.IsNotExist(err) {
		t.Errorf("the gitignored folder was copied: %v", err)
	}
	if err := run("yes"); err != nil {
		t.Errorf("accepted as it is: %v", err)
	}

	// A .gitattributes can mark code as binary, so the diff hides it.
	if err := os.WriteFile(filepath.Join(src, ".gitattributes"), []byte("*.go binary\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run(""); err == nil || !strings.Contains(err.Error(), "a .gitattributes file") {
		t.Errorf("a .gitattributes file: %v", err)
	}
}

// TestShippedReviews: which reviews ticket-to-pr hands to address-review,
// and which of those address-review works on. A host doesn't let you ask
// for changes on your own PR, so its author's comments count as asking.
// Both workflows must agree, or a review is started and then dropped.
func TestShippedReviews(t *testing.T) {
	home := t.TempDir()
	app := filepath.Join(home, "work", "app")
	for _, dir := range []string{filepath.Join(app, ".git"), filepath.Join(home, ".minimill")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, ".minimill", "projects.yaml"), []byte("- { path: ~/work/app }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := config.New(config.Options{Home: home, Builtin: shipped.FS(), Actions: builtinActions(), Events: builtinEvents()})
	if err != nil {
		t.Fatal(err)
	}
	installShippedWorkflows(t, app, reg)
	condition := func(src string) *expr.Expr {
		t.Helper()
		e, err := expr.ParseExpr(src)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	snap, err := reg.Snapshot("app", "ticket-to-pr", map[string]any{"ticket": "ACME-1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var starts *expr.Expr
	for _, st := range snap.Workflows["ticket-to-pr"].Steps {
		if st.Route == nil {
			continue
		}
		for _, c := range st.Route.On {
			if c.Run == "address-review" {
				starts = condition(c.If)
			}
		}
	}
	child, err := reg.RouteChild("app", "", "address-review", map[string]any{"pr": "https://h/1", "repo": "acme/app", "number": 1})
	if err != nil {
		t.Fatal(err)
	}
	var ends []*expr.Expr
	for _, st := range child.Workflows["address-review"].Steps {
		if st.ID == "still_open" {
			for _, c := range st.Branch {
				ends = append(ends, condition(c.When))
			}
		}
	}
	if starts == nil || len(ends) != 2 {
		t.Fatalf("starts = %v, ends = %v", starts, ends)
	}

	for _, tc := range []struct {
		name, state, author, prAuthor string
		want                          bool
		noWrite                       bool
	}{
		{"someone asks for changes", "changes_requested", "dana", "lee", true, false},
		{"the PR's author comments", "commented", "lee", "lee", true, false},
		{"someone else comments", "commented", "dana", "lee", false, false},
		{"someone approves", "approved", "dana", "lee", false, false},
		{"deleted accounts", "commented", "", "", false, false},
		{"a reviewer without write access", "changes_requested", "dana", "lee", false, true},
	} {
		got, err := starts.Bool(map[string]any{"event": map[string]any{"payload": map[string]any{
			"state": tc.state, "author": tc.author, "pr_author": tc.prAuthor, "author_can_write": !tc.noWrite}}}, expr.Limits{})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("%s: starts address-review = %v", tc.name, got)
		}
		if tc.author == "" || tc.noWrite {
			continue
		}
		dropped := false
		for _, e := range ends {
			d, err := e.Bool(map[string]any{
				"inputs": map[string]any{"reviewer": tc.author},
				"steps": map[string]any{"now": map[string]any{"output": map[string]any{
					"state": "open", "author": tc.prAuthor, "reviews": map[string]any{tc.author: tc.state}}}},
			}, expr.Limits{})
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			dropped = dropped || d
		}
		if dropped == tc.want {
			t.Errorf("%s: address-review ends at once = %v", tc.name, dropped)
		}
	}
}

func checkQuestionText(t *testing.T, steps []configc.Step) {
	t.Helper()
	const log = "failed\n  expected  value\n```\n\tactual"
	const fenced = "````\n" + log + "\n````"
	findings := []any{
		map[string]any{"severity": "high", "file": "a`\r.go", "line": 12, "problem": "Token logged.\n\n# Fake finding\n```", "fix": "Redact it.\r\n~~~"},
		map[string]any{"severity": "low", "file": "b.go", "problem": "Missing check.", "fix": "Check input."},
	}
	data := map[string]any{"steps": map[string]any{
		"tests":    map[string]any{"output": map[string]any{"log": log}},
		"security": map[string]any{"output": map[string]any{"findings": findings}},
	}}
	for _, st := range steps {
		var src, want string
		switch st.ID {
		case "tests_result":
			show := st.Branch[0].Step.AskHuman.Show
			src, want = show[len(show)-1], fenced
		case "security_result":
			src = st.Branch[0].Step.AskHuman.Show[1]
			want = "**high** · a\\` \\.go:12\n\n**Problem:** Token logged\\. \\# Fake finding \\`\\`\\`\n\n**Fix:** Redact it\\. \\~\\~\\~\n\n\n" +
				"**low** · b\\.go\n\n**Problem:** Missing check\\.\n\n**Fix:** Check input\\."
		case "approve":
			if len(st.AskHuman.Show) != 3 {
				continue
			}
			src, want = st.AskHuman.Show[1], fenced
		default:
			continue
		}
		tmpl, err := expr.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		got, err := tmpl.Render(data, expr.Limits{})
		if err != nil || strings.TrimSpace(got) != want {
			t.Errorf("%s rendered %q, want %q (err %v)", st.ID, got, want, err)
		}
	}
}
