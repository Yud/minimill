package config_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Yud/minimill/internal/config"
	contract "github.com/Yud/minimill/internal/contracts/config"
)

// runFiles is a project with a workflow, a child workflow, an agent, and
// folder configs that tune them.
var runFiles = map[string]string{
	".minimill/projects.yaml": "- { path: ~/work/a/backend }\n- { path: ~/work/a/gone }\n",
	"work/a/backend/.git/":    "",
	".minimill/config.yaml":   "workflows:\n  fix:\n    vars: { rounds: 2, mode: quick }\n",
	"work/a/.minimill.yaml": `
commands: { test: make test }
workflows:
  fix:
    vars: { rounds: 4 }
  test-loop:
    vars: { verbose: true }
agents:
  dev: { runtime: codex, model: gpt-5 }
`,
	"work/a/backend/.minimill/workflows/fix/workflow.yaml": `
name: fix
description: Fix something
inputs:
  ticket: { type: string, required: true, label: Ticket link }
  priority: { type: enum, values: [low, { value: high, label: High, description: Fix this first. }], default: low }
  dry_run: { type: boolean }
vars:
  rounds: { default: 3, label: Test rounds, description: How many times to retest. }
  mode: careful
  note: { default: null }
  options: { default: fast, description: Local options, extra: true }
workspace: { source: new_branch }
steps:
  - { id: work, agent: dev, prompt: "Fix {{ inputs.ticket }}" }
  - { id: loop, uses: test-loop }
`,
	"work/a/backend/.minimill/workflows/test-loop/workflow.yaml": `
name: test-loop
vars: { verbose: false }
steps:
  - { id: test, shell: "{{ repo.commands.test }}" }
`,
	"work/a/backend/.minimill/agents/dev.md": "---\nname: dev\nruntime: claude-code\n---\nYou write code.\n",
}

// accepted builds a fixture and accepts the workflows, as you would with
// minimill workflow accept.
func accepted(t *testing.T, files map[string]string, workflows ...string) fixture {
	t.Helper()
	f := newFixture(t, files)
	for _, w := range workflows {
		if _, err := f.reg.AcceptWorkflow("backend", w); err != nil {
			t.Fatalf("accept %s: %v", w, err)
		}
	}
	return f
}

func TestSnapshot(t *testing.T) {
	f := accepted(t, runFiles, "fix")
	snap, err := f.reg.Snapshot("backend", "fix", map[string]any{"ticket": "ABC-1"}, map[string]any{"mode": "thorough"})
	if err != nil {
		t.Fatal(err)
	}
	if snap.Project.Name != "backend" || snap.Workflow != "fix" || len(snap.Workflows) != 2 {
		t.Errorf("snapshot: %+v", snap)
	}
	if got := snap.Inputs; got["ticket"] != "ABC-1" || got["priority"] != "low" || got["dry_run"] != nil {
		t.Errorf("inputs: %v", got)
	}
	// Defaults, then your settings, then folder configs, then the start form.
	if v := snap.Vars["fix"]; v["rounds"] != float64(4) || v["mode"] != "thorough" || v["note"] != nil {
		t.Errorf("fix vars: %v", v)
	}
	if v, ok := snap.Vars["fix"]["options"].(map[string]any); !ok || v["default"] != "fast" || v["description"] != "Local options" || v["extra"] != true {
		t.Errorf("plain map var: %v", snap.Vars["fix"]["options"])
	}
	if v := snap.Vars["test-loop"]; v["verbose"] != true {
		t.Errorf("child vars: %v", v)
	}
	if a := snap.Agents["dev"]; a.Runtime != "codex" || a.Model != "gpt-5" || a.Instructions != "You write code." {
		t.Errorf("agent with folder override: %+v", a)
	}
	if snap.Settings.Repo.Commands["test"] != "make test" {
		t.Errorf("settings: %+v", snap.Settings.Repo)
	}
	for _, k := range []string{"workflow:fix", "workflow:test-loop", "agent:dev"} {
		if !strings.HasPrefix(snap.Versions[k], "sha256:") {
			t.Errorf("version %s = %q", k, snap.Versions[k])
		}
	}
	if _, err := json.Marshal(snap); err != nil {
		t.Errorf("snapshot must be JSON: %v", err)
	}

	// The same file gives the same version.
	again, _ := f.reg.Snapshot("backend", "fix", map[string]any{"ticket": "ABC-2"}, nil)
	if again.Versions["workflow:fix"] != snap.Versions["workflow:fix"] {
		t.Error("versions differ for unchanged files")
	}
}

func TestSnapshotProblems(t *testing.T) {
	f := accepted(t, runFiles, "fix", "test-loop")
	cases := []struct {
		name         string
		project, wf  string
		inputs, vars map[string]any
		want         string
	}{
		{"missing required input", "backend", "fix", map[string]any{}, nil, "inputs.ticket: is required"},
		{"empty required input", "backend", "fix", map[string]any{"ticket": ""}, nil, "inputs.ticket: is required"},
		{"unknown input", "backend", "fix", map[string]any{"ticket": "x", "tikcet": "y"}, nil, "inputs.tikcet: isn't an input"},
		{"wrong type", "backend", "fix", map[string]any{"ticket": "x", "dry_run": "yes"}, nil, "inputs.dry_run: must be a boolean"},
		{"enum value", "backend", "fix", map[string]any{"ticket": "x", "priority": "urgent"}, nil, `"urgent" isn't one of low, high`},
		{"unknown var", "backend", "fix", map[string]any{"ticket": "x"}, map[string]any{"round": 5}, "the start form sets var round, but fix has no such var"},
		{"var of another kind", "backend", "fix", map[string]any{"ticket": "x"}, map[string]any{"rounds": "five"}, "the start form sets var rounds to type string, expected number"},
		{"child workflow only", "backend", "test-loop", nil, nil, "test-loop has no workspace: it runs as part of another workflow"},
		{"broken project", "gone", "fix", nil, nil, "doesn't exist"},
		{"unknown project", "nope", "fix", nil, nil, `project "nope" isn't in`},
		{"unknown workflow", "backend", "nope", nil, nil, "workflow nope not found"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := f.reg.Snapshot(c.project, c.wf, c.inputs, c.vars)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want one containing %q", err, c.want)
			}
		})
	}
}

// A number input takes a number however it reaches the run: a trigger's
// template renders a whole number as int, JSON gives float64, and Go
// callers may pass int64 or json.Number.
func TestNumberInputKinds(t *testing.T) {
	files := map[string]string{}
	for k, v := range runFiles {
		files[k] = v
	}
	const fix = "work/a/backend/.minimill/workflows/fix/workflow.yaml"
	files[fix] = strings.Replace(files[fix], "  dry_run: { type: boolean }\n", "  dry_run: { type: boolean }\n  count: { type: number }\n", 1)
	f := accepted(t, files, "fix", "test-loop")
	if _, err := f.reg.Snapshot("backend", "fix", map[string]any{"ticket": "x", "count": "3"}, nil); err == nil || !strings.Contains(err.Error(), "inputs.count: must be a number") {
		t.Errorf("a string: %v", err)
	}
	for _, n := range []any{3, int64(3), 3.0, json.Number("3")} {
		if _, err := f.reg.Snapshot("backend", "fix", map[string]any{"ticket": "x", "count": n}, nil); err != nil {
			t.Errorf("%T: %v", n, err)
		}
	}
}

func TestFolderConfigVarMustExist(t *testing.T) {
	files := map[string]string{}
	for k, v := range runFiles {
		files[k] = v
	}
	files["work/a/.minimill.yaml"] = "workflows:\n  fix:\n    vars: { rouds: 4 }\n"
	f := accepted(t, files, "fix")
	_, err := f.reg.Snapshot("backend", "fix", map[string]any{"ticket": "x"}, nil)
	if err == nil || !strings.Contains(err.Error(), "a folder config sets var rouds, but fix has no such var") {
		t.Errorf("err = %v", err)
	}
}

func TestWorkflowsList(t *testing.T) {
	files := map[string]string{}
	for k, v := range runFiles {
		files[k] = v
	}
	// Global workflows stay out of the project's list.
	files[".minimill/workflows/global/workflow.yaml"] = "name: global\nworkspace: { source: new_branch }\nsteps:\n  - { id: other, shell: make }\n"
	files["work/a/backend/.minimill/workflows/broken/workflow.yaml"] = "name: broken\nid: wf_broken\nsteps: []\n"
	files["work/a/backend/.minimill/workflows/follow/workflow.yaml"] = "name: follow\nworkspace: { source: work_item }\nsteps:\n  - { id: s, shell: make }\n"
	f := accepted(t, files, "fix", "follow", "test-loop")
	infos, err := f.reg.Workflows("backend")
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]contract.WorkflowInfo{}
	var names []string
	for _, in := range infos {
		byName[in.Name] = in
		names = append(names, in.Name)
	}
	if got := strings.Join(names, ","); got != "broken,fix,follow,test-loop" {
		t.Fatalf("workflows: %s", got)
	}
	fix := byName["fix"]
	if fix.Source.Origin != contract.OriginProject || !fix.Startable || fix.Description != "Fix something" || len(fix.Inputs) != 3 {
		t.Errorf("fix: %+v", fix)
	}
	if fix.Inputs[0].Label != "Ticket link" {
		t.Errorf("ticket label: %+v", fix.Inputs[0])
	}
	priority := fix.Inputs[1]
	if !slices.Equal(priority.Values, []string{"low", "high"}) || len(priority.Options) != 1 ||
		priority.Options["high"] != (contract.InputOption{Label: "High", Description: "Fix this first."}) {
		t.Errorf("priority options: %+v", priority)
	}
	if fix.Vars[0] != (contract.Var{Name: "rounds", Default: float64(4), Label: "Test rounds", Description: "How many times to retest."}) {
		t.Errorf("fix vars after folder configs: %+v", fix.Vars)
	}
	if fix.ContinuesWorkItem {
		t.Error("fix makes a new branch: it doesn't continue a work item")
	}
	if f := byName["follow"]; !f.Startable || !f.ContinuesWorkItem {
		t.Errorf("a workflow that continues a work item's PR: %+v", f)
	}
	if byName["test-loop"].Startable {
		t.Error("a workflow without a workspace isn't startable")
	}
	if got := strings.Join(byName["test-loop"].UsedBy, ","); got != "fix" {
		t.Errorf("test-loop used by %q, want fix", got)
	}
	// A new workflow is listed for review, with its problems and its id,
	// and can't be started.
	if b := byName["broken"]; b.Startable || b.ID != "wf_broken" || len(b.Problems.Errors()) == 0 || len(b.Changes) != 1 || b.Changes[0].State != contract.ChangeNew {
		t.Errorf("broken: %+v", b)
	}
}

func TestWorkflowListKeepsSourceWhenDependencyIsMissing(t *testing.T) {
	const child = "workflows/child/workflow.yaml"
	builtin := fstest.MapFS{
		child: {Data: []byte("name: child\nsteps:\n  - { id: s, shell: make }\n")},
	}
	f := newFixtureWith(t, map[string]string{
		".minimill/projects.yaml":                               "- { path: ~/work/backend }\n",
		"work/backend/.git/":                                    "",
		"work/backend/.minimill/workflows/parent/workflow.yaml": "name: parent\nsteps:\n  - { id: child, uses: child }\n",
	}, builtin)
	f.write(t, ".minimill/"+child, string(builtin[child].Data))
	if _, err := f.reg.RouteChild("backend", "", "child", nil); err == nil || !strings.Contains(err.Error(), "workflow child") || !strings.Contains(err.Error(), "Import") {
		t.Fatalf("missing child: %v", err)
	}

	infos, err := f.reg.Workflows("backend")
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) != 1 || infos[0].Source.Origin != contract.OriginProject || len(infos[0].Problems.Errors()) == 0 {
		t.Fatalf("workflows: %+v", infos)
	}
}

func TestValidateTriggerWorkflows(t *testing.T) {
	files := map[string]string{}
	for k, v := range runFiles {
		files[k] = v
	}
	files[".minimill/triggers.yaml"] = `
- { workflow: fix, project: backend, on: { event: jira.issue.assigned }, work_item: { key: k }, inputs: { ticket: "{{ event.payload.url }}" } }
- { workflow: nope, project: backend, on: { event: jira.issue.assigned }, work_item: { key: k } }
- { workflow: test-loop, project: backend, on: { event: jira.issue.assigned }, work_item: { key: k } }
`
	f := accepted(t, files, "fix", "test-loop")
	text := contract.Problems(f.reg.Validate()).Error()
	if !strings.Contains(text, "project backend has no workflow nope") || !strings.Contains(text, "workflow test-loop can't be started for project backend") {
		t.Errorf("problems:\n%s", text)
	}
	if strings.Contains(text, "workflow fix") {
		t.Errorf("fix is fine:\n%s", text)
	}
}

func TestTriggerChecks(t *testing.T) {
	files := map[string]string{}
	for k, v := range runFiles {
		files[k] = v
	}
	files[".minimill/triggers.yaml"] = `
- workflow: fix
  project: backend
  on: { event: jira.issue.assigned, if: "'x' in labels" }
  work_item: { key: "{{ event.payload.key" }
  inputs: { colour: red }
  when: "work_item.status == 'open' and inputs.x"
`
	f := accepted(t, files, "fix")
	text := contract.Problems(f.reg.Validate()).Error()
	for _, want := range []string{
		"inputs.colour: workflow fix has no input colour",
		"inputs: workflow fix needs input ticket",
		"on.if: labels isn't available here; a trigger has event",
		"work_item.key: ",
		"when: inputs isn't available here; a trigger has event and work_item",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "when: work_item") {
		t.Errorf("work_item is fine in when:\n%s", text)
	}
}

func TestTriggerProblemsOfADraft(t *testing.T) {
	f := accepted(t, runFiles, "fix")
	ok := contract.Trigger{Workflow: "fix", Project: "backend", On: contract.TriggerOn{Event: "jira.issue.assigned"},
		WorkItem: contract.WorkItemRule{Key: "{{ event.payload.key }}"}, Inputs: map[string]string{"ticket": "{{ event.payload.url }}"}}
	if ps := f.reg.TriggerProblems(ok); len(ps) != 0 {
		t.Fatalf("fine trigger: %v", ps)
	}
	for _, c := range []struct {
		edit func(*contract.Trigger)
		want string
	}{
		{func(t *contract.Trigger) { t.Project = "nope" }, "project: there's no project nope"},
		{func(t *contract.Trigger) { t.Workflow = "gone" }, "workflow: project backend has no workflow gone"},
		{func(t *contract.Trigger) { t.Workflow = "wf_gone" }, "workflow: project backend has no workflow with id wf_gone"},
		{func(t *contract.Trigger) { t.Inputs = nil }, "inputs: workflow fix needs input ticket"},
	} {
		tr := ok
		c.edit(&tr)
		if got := f.reg.TriggerProblems(tr).Error(); !strings.Contains(got, c.want) {
			t.Errorf("want %q, got %q", c.want, got)
		}
	}
}

// TestTriggerEventFields: what a trigger reads from its event is checked
// against the event's payload schema, when the registry knows it.
func TestTriggerEventFields(t *testing.T) {
	events := func(name string) (json.RawMessage, bool) {
		if name != "jira.issue.assigned" {
			return nil, false
		}
		return json.RawMessage(`{"type": "object", "properties": {"key": {"type": "string"}, "url": {"type": "string"}, "labels": {"type": "array"}}}`), true
	}
	f := newFixtureOpts(t, runFiles, config.Options{Events: events})
	if _, err := f.reg.AcceptWorkflow("backend", "fix"); err != nil {
		t.Fatal(err)
	}
	ok := contract.Trigger{Workflow: "fix", Project: "backend", On: contract.TriggerOn{Event: "jira.issue.assigned", If: "'x' in event.payload.labels"},
		WorkItem: contract.WorkItemRule{Key: "{{ event.payload.key }}"}, Inputs: map[string]string{"ticket": "{{ event.payload.url }}"}}
	if ps := f.reg.TriggerProblems(ok); len(ps) != 0 {
		t.Fatalf("fine trigger: %v", ps)
	}
	bad := ok
	bad.On.If = "'x' in event.payload.label"
	bad.Inputs = map[string]string{"ticket": "{{ event.payload.link }}"}
	got := f.reg.TriggerProblems(bad).Error()
	for _, want := range []string{
		"on.if: event.payload has no field label in jira.issue.assigned's payload; it has key, labels, url",
		"inputs.ticket: event.payload has no field link",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in:\n%s", want, got)
		}
	}
}

func TestTriggerWorkflowByID(t *testing.T) {
	files := map[string]string{}
	for k, v := range runFiles {
		files[k] = v
	}
	const fix = "work/a/backend/.minimill/workflows/fix/workflow.yaml"
	files[fix] = strings.Replace(files[fix], "name: fix\n", "name: fix\nid: wf_fixfixfixfixfixf\n", 1)
	files[".minimill/triggers.yaml"] = "- { workflow: wf_fixfixfixfixfixf, project: backend, on: { event: jira.issue.assigned }, work_item: { key: k }, inputs: { ticket: x } }\n" +
		"- { workflow: wf_gone, project: backend, on: { event: jira.issue.assigned }, work_item: { key: k } }\n" +
		"- { workflow: fix, project: backend, on: { event: jira.issue.changed }, work_item: { key: k }, inputs: { ticket: x } }\n"
	f := accepted(t, files, "fix")
	ts := f.reg.Triggers()
	if len(ts) != 3 || ts[0].Workflow != "fix" || ts[0].WorkflowID != "wf_fixfixfixfixfixf" || ts[0].Broken != "" {
		t.Fatalf("by id: %+v", ts)
	}
	if !strings.Contains(ts[1].Broken, "no workflow with id wf_gone") {
		t.Fatalf("unknown id: %+v", ts[1])
	}
	if ts[2].WorkflowID != "wf_fixfixfixfixfixf" {
		t.Fatalf("by name: %+v", ts[2])
	}
}

func TestSaveAndDeleteTriggers(t *testing.T) {
	files := map[string]string{}
	for k, v := range runFiles {
		files[k] = v
	}
	const fix = "work/a/backend/.minimill/workflows/fix/workflow.yaml"
	files[fix] = strings.Replace(files[fix], "name: fix\n", "name: fix\nid: wf_fixfixfixfixfixf\n", 1)
	// A hand-written trigger, without an id.
	files[".minimill/triggers.yaml"] = "- { workflow: fix, project: backend, on: { event: jira.issue.assigned }, work_item: { key: k }, inputs: { ticket: x } }\n"
	f := accepted(t, files, "fix")
	before := f.reg.Triggers()
	v, err := f.reg.TriggersVersion()
	if err != nil || v == "" {
		t.Fatalf("version = %q, %v", v, err)
	}

	// Create one.
	created, err := f.reg.SaveTrigger(contract.Trigger{
		Enabled: true, Workflow: "fix", Project: "backend",
		On:       contract.TriggerOn{Event: "jira.issue.changed", If: "'status' in event.payload.changed_fields", With: map[string]any{"jql": "project = ACME", "limit": 5}},
		WorkItem: contract.WorkItemRule{Key: "{{ event.payload.key }}", Create: true},
		Inputs:   map[string]string{"ticket": "{{ event.payload.url }}"},
	}, v)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.ID, "trg_") || created.WorkflowID != "wf_fixfixfixfixfixf" || created.Workflow != "fix" ||
		created.On.With["jql"] != "project = ACME" || fmt.Sprint(created.On.With["limit"]) != "5" {
		t.Fatalf("created = %+v", created)
	}
	text, _ := os.ReadFile(f.reg.TriggersFile())
	// The hand-written one keeps its derived id, now written down, and
	// both name the workflow by id.
	if !strings.Contains(string(text), "id: "+before[0].ID) || strings.Count(string(text), "workflow: wf_fixfixfixfixfixf") != 2 {
		t.Fatalf("file:\n%s", text)
	}
	if ts := f.reg.Triggers(); len(ts) != 2 || ts[0].ID != before[0].ID {
		t.Fatalf("read back: %+v", ts)
	}
	// create is true when left out: the hand-written one creates its work
	// item, and only false is written down.
	if !before[0].WorkItem.Create || strings.Contains(string(text), "create:") {
		t.Fatalf("create: %+v\n%s", before[0].WorkItem, text)
	}

	// An old version is refused.
	if _, err := f.reg.SaveTrigger(created, v); !errors.Is(err, contract.ErrChanged) {
		t.Fatalf("stale version: %v", err)
	}
	v, _ = f.reg.TriggersVersion()

	// A trigger with problems isn't written.
	bad := created
	bad.Inputs = map[string]string{"colour": "red"}
	if _, err := f.reg.SaveTrigger(bad, v); err == nil || !strings.Contains(err.Error(), "no input colour") {
		t.Fatalf("bad trigger: %v", err)
	}
	if again, _ := f.reg.TriggersVersion(); again != v {
		t.Fatal("a refused save changed the file")
	}

	// A trigger that doesn't create its work item says so in the file.
	v, _ = f.reg.TriggersVersion()
	created.WorkItem.Create = false
	if saved, err := f.reg.SaveTrigger(created, v); err != nil || saved.WorkItem.Create {
		t.Fatalf("create false: %+v, %v", saved, err)
	}
	if text, _ := os.ReadFile(f.reg.TriggersFile()); !strings.Contains(string(text), "create: false") {
		t.Fatalf("file:\n%s", text)
	}
	if ts := f.reg.Triggers(); ts[1].WorkItem.Create {
		t.Fatalf("read back create: %+v", ts[1].WorkItem)
	}
	v, _ = f.reg.TriggersVersion()

	// Turn it off, then delete it.
	created.Enabled = false
	if off, err := f.reg.SaveTrigger(created, v); err != nil || off.Enabled {
		t.Fatalf("off: %+v, %v", off, err)
	}
	v, _ = f.reg.TriggersVersion()
	if err := f.reg.DeleteTrigger(created.ID, v); err != nil {
		t.Fatal(err)
	}
	if ts := f.reg.Triggers(); len(ts) != 1 {
		t.Fatalf("after delete: %+v", ts)
	}
	v, _ = f.reg.TriggersVersion()
	if err := f.reg.DeleteTrigger("trg_nope", v); !errors.Is(err, contract.ErrNotFound) {
		t.Fatalf("delete unknown: %v", err)
	}

	// Restoring the deleted one brings it back with its id, once.
	back, err := f.reg.RestoreTrigger(created, v)
	if err != nil || back.ID != created.ID {
		t.Fatalf("restore: %+v, %v", back, err)
	}
	v, _ = f.reg.TriggersVersion()
	if _, err := f.reg.RestoreTrigger(created, v); !errors.Is(err, contract.ErrChanged) {
		t.Fatalf("restore twice: %v", err)
	}
}

// Another workflow's problem doesn't stop you saving a trigger; its own
// workflow's does.
func TestSaveTriggerBesideABrokenWorkflow(t *testing.T) {
	files := map[string]string{}
	for k, v := range runFiles {
		files[k] = v
	}
	files["work/a/backend/.minimill/agents/reader.md"] = "---\nname: reader\nruntime: claude-code\ncolour: red\n---\nYou read.\n"
	files["work/a/backend/.minimill/workflows/broken/workflow.yaml"] = "name: broken\nworkspace: { source: new_branch }\nsteps:\n  - id: read\n    agent: reader\n    prompt: Read.\n"
	f := accepted(t, files, "fix")
	infos, err := f.reg.Workflows("backend")
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(infos, func(in contract.WorkflowInfo) bool { return in.Name == "broken" }); i < 0 || infos[i].Problems.Errors() == nil {
		t.Fatalf("the other workflow isn't broken: %+v", infos)
	}
	v, err := f.reg.TriggersVersion()
	if err != nil {
		t.Fatal(err)
	}
	tr := contract.Trigger{Enabled: true, Workflow: "fix", Project: "backend", On: contract.TriggerOn{Event: "code_host.branch.updated"},
		WorkItem: contract.WorkItemRule{Create: true}, Inputs: map[string]string{"ticket": "x"}}
	if _, err := f.reg.SaveTrigger(tr, v); err != nil {
		t.Fatalf("save: %v", err)
	}
	v, _ = f.reg.TriggersVersion()
	tr.Workflow = "broken"
	if _, err := f.reg.SaveTrigger(tr, v); err == nil {
		t.Fatal("saved a trigger on a broken workflow")
	}
}
