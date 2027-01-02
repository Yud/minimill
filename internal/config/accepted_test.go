package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

func (f fixture) write(t *testing.T, rel, body string) {
	t.Helper()
	p := filepath.Join(f.home, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

const fixFile = "work/a/backend/.minimill/workflows/fix/workflow.yaml"

func snapshotFix(t *testing.T, f fixture) contract.RunSnapshot {
	t.Helper()
	snap, err := f.reg.Snapshot("backend", "fix", map[string]any{"ticket": "x"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func change(t *testing.T, f fixture, kind, name string) contract.Change {
	t.Helper()
	cs, err := f.reg.Changes("backend")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		if c.Kind == kind && c.Name == name {
			return c
		}
	}
	t.Fatalf("no change for %s %s in %+v", kind, name, cs)
	return contract.Change{}
}

func TestChangedWorkflowNeedsAccepting(t *testing.T) {
	f := accepted(t, runFiles, "fix")
	if cs, _ := f.reg.Changes("backend"); len(cs) != 0 {
		t.Fatalf("nothing changed yet: %+v", cs)
	}
	before := snapshotFix(t, f)

	// Someone edits the workflow: runs keep the accepted version.
	f.write(t, fixFile, strings.Replace(runFiles[fixFile], "description: Fix something", "description: Fix it differently", 1))
	if got := snapshotFix(t, f).Workflows["fix"].Description; got != "Fix something" {
		t.Errorf("a run used the changed file: %q", got)
	}
	c := change(t, f, "workflow", "fix")
	if c.State != contract.ChangeModified || c.Accepted != before.Versions["workflow:fix"] || c.Current == c.Accepted || c.AcceptedPath == "" {
		t.Errorf("change: %+v", c)
	}
	// The accepted copy is kept, for a diff.
	if b, err := os.ReadFile(filepath.Join(c.AcceptedPath, "workflow.yaml")); err != nil || !strings.Contains(string(b), "Fix something") {
		t.Errorf("accepted copy: %q, %v", b, err)
	}
	infos, _ := f.reg.Workflows("backend")
	for _, in := range infos {
		if in.Name == "fix" && (len(in.Changes) != 1 || in.Description != "Fix something") {
			t.Errorf("the list shows the accepted version and the change: %+v", in)
		}
	}

	// A stale hash accepts nothing.
	if err := f.reg.Accept("backend", "workflow", "fix", c.Accepted); err == nil {
		t.Error("accepting an old version must fail")
	}
	if err := f.reg.Accept("backend", "workflow", "fix", c.Current); err != nil {
		t.Fatal(err)
	}
	if got := snapshotFix(t, f).Workflows["fix"].Description; got != "Fix it differently" {
		t.Errorf("after accepting: %q", got)
	}
	if cs, _ := f.reg.Changes("backend"); len(cs) != 0 {
		t.Errorf("after accepting: %+v", cs)
	}
}

func TestInvalidVersionCantBeAccepted(t *testing.T) {
	f := accepted(t, runFiles, "fix")
	f.write(t, fixFile, runFiles[fixFile]+"  - { id: work, shell: make }\n") // a duplicate id
	c := change(t, f, "workflow", "fix")
	if len(c.Problems.Errors()) == 0 {
		t.Fatalf("the new version's problems must be shown: %+v", c)
	}
	if err := f.reg.Accept("backend", "workflow", "fix", c.Current); err == nil || !strings.Contains(err.Error(), "can't be accepted") {
		t.Errorf("Accept: %v", err)
	}
	if _, err := f.reg.AcceptWorkflow("backend", "fix"); err == nil {
		t.Error("AcceptWorkflow must refuse too")
	}
	snapshotFix(t, f) // the accepted version still runs
}

func TestNewWorkflowNeedsAccepting(t *testing.T) {
	f := newFixture(t, runFiles)
	_, err := f.reg.Snapshot("backend", "fix", map[string]any{"ticket": "x"}, nil)
	if err == nil || !strings.Contains(err.Error(), "minimill workflow accept backend fix") {
		t.Fatalf("err = %v", err)
	}
	got, err := f.reg.AcceptWorkflow("backend", "fix")
	if err != nil {
		t.Fatal(err)
	}
	// The workflow and everything it uses.
	var names []string
	for _, c := range got {
		names = append(names, c.Kind+":"+c.Name)
	}
	sort.Strings(names)
	if strings.Join(names, " ") != "agent:dev workflow:fix workflow:test-loop" {
		t.Errorf("accepted %v", names)
	}
	snapshotFix(t, f)
}

func TestChangedAgentAndPrompt(t *testing.T) {
	files := map[string]string{}
	for k, v := range runFiles {
		files[k] = v
	}
	files[fixFile] = strings.Replace(files[fixFile], `prompt: "Fix {{ inputs.ticket }}"`, "prompt_file: shared/fix.md", 1)
	files["work/a/backend/.minimill/prompts/fix.md"] = "Fix {{ inputs.ticket }}, version one\n"
	f := accepted(t, files, "fix")

	f.write(t, "work/a/backend/.minimill/agents/dev.md", "---\nname: dev\nruntime: claude-code\n---\nYou write better code.\n")
	f.write(t, "work/a/backend/.minimill/prompts/fix.md", "Fix {{ inputs.ticket }}, version two\n")
	snap := snapshotFix(t, f)
	if snap.Agents["dev"].Instructions != "You write code." || !strings.Contains(snap.Workflows["fix"].Steps[0].Agent.Prompt, "version one") {
		t.Errorf("runs must use the accepted agent and prompt: %q, %q", snap.Agents["dev"].Instructions, snap.Workflows["fix"].Steps[0].Agent.Prompt)
	}
	infos, _ := f.reg.Workflows("backend")
	for _, in := range infos {
		if in.Name == "fix" && len(in.Changes) != 2 {
			t.Errorf("fix should show the agent and prompt changes: %+v", in.Changes)
		}
	}
	if _, err := f.reg.AcceptWorkflow("backend", "fix"); err != nil {
		t.Fatal(err)
	}
	snap = snapshotFix(t, f)
	if snap.Agents["dev"].Instructions != "You write better code." || !strings.Contains(snap.Workflows["fix"].Steps[0].Agent.Prompt, "version two") {
		t.Errorf("after accepting: %q, %q", snap.Agents["dev"].Instructions, snap.Workflows["fix"].Steps[0].Agent.Prompt)
	}
}

func TestDeletedWorkflowKeepsRunningUntilAccepted(t *testing.T) {
	f := accepted(t, runFiles, "fix")
	// The project's own copy of test-loop shadows the shared one only
	// once accepted; a new file changes nothing yet.
	own := "work/a/backend/.minimill/workflows/test-loop/workflow.yaml"
	f.write(t, own, "name: test-loop\nsteps:\n  - { id: mine, shell: make check }\n")
	if got := snapshotFix(t, f).Workflows["test-loop"].Steps[0].ID; got != "test" {
		t.Errorf("an unaccepted file took effect: step %s", got)
	}

	// Deleting an accepted workflow is a change too.
	if err := os.RemoveAll(filepath.Join(f.home, "work/a/backend/.minimill/workflows/fix")); err != nil {
		t.Fatal(err)
	}
	snapshotFix(t, f) // still runs, from the accepted copy
	c := change(t, f, "workflow", "fix")
	if c.State != contract.ChangeDeleted || c.Current != "" {
		t.Fatalf("change: %+v", c)
	}
	if err := f.reg.Accept("backend", "workflow", "fix", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.reg.Snapshot("backend", "fix", map[string]any{"ticket": "x"}, nil); err == nil {
		t.Error("an accepted deletion must remove the workflow")
	}
}

// TestChangeDiff: a change as a unified diff, for a folder unit (a new
// file in it included), a single-file unit, and nothing to diff.
func TestChangeDiff(t *testing.T) {
	files := map[string]string{}
	for k, v := range runFiles {
		files[k] = v
	}
	f := accepted(t, files, "fix")
	f.write(t, fixFile, strings.Replace(runFiles[fixFile], "description: Fix something", "description: Fix it differently", 1))
	f.write(t, "work/a/backend/.minimill/workflows/fix/prompts/extra.md", "More help\n")
	f.write(t, "work/a/backend/.minimill/agents/dev.md", "---\nname: dev\nruntime: claude-code\n---\nYou write better code.\n")

	d, err := f.reg.ChangeDiff("backend", "workflow", "fix")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"diff --git a/workflows/fix/workflow.yaml b/workflows/fix/workflow.yaml",
		"-description: Fix something", "+description: Fix it differently",
		"--- /dev/null", "+++ b/workflows/fix/prompts/extra.md", "+More help",
	} {
		if !strings.Contains(d, want) {
			t.Errorf("workflow diff lacks %q:\n%s", want, d)
		}
	}
	a, err := f.reg.ChangeDiff("backend", "agent", "dev")
	if err != nil || !strings.Contains(a, "a/agents/dev.md") || !strings.Contains(a, "-You write code.") || !strings.Contains(a, "+You write better code.") {
		t.Errorf("agent diff: %v\n%s", err, a)
	}
	if _, err := f.reg.ChangeDiff("backend", "step", "nothing"); !errors.Is(err, contract.ErrNoChange) {
		t.Errorf("no change: %v", err)
	}
	c := change(t, f, "workflow", "fix")
	if err := f.reg.Accept("backend", "workflow", "fix", c.Accepted); !errors.Is(err, contract.ErrChanged) {
		t.Errorf("a stale version: %v", err)
	}
}

// TestDecline: a changed or deleted unit goes back to the accepted version,
// and a new one is deleted.
func TestDecline(t *testing.T) {
	f := accepted(t, runFiles, "fix")
	const agentFile = "work/a/backend/.minimill/agents/dev.md"
	decline := func(kind, name string) {
		t.Helper()
		if err := f.reg.Decline("backend", kind, name, change(t, f, kind, name).Current); err != nil {
			t.Fatal(err)
		}
		cs, err := f.reg.Changes("backend")
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range cs {
			if c.Kind == kind && c.Name == name {
				t.Errorf("%s %s still has a change: %+v", kind, name, c)
			}
		}
	}
	holds := func(file string) {
		t.Helper()
		if b, err := os.ReadFile(filepath.Join(f.home, file)); err != nil || string(b) != runFiles[file] {
			t.Errorf("%s = %q, %v", file, b, err)
		}
	}

	// Changed: one file. A stale hash touches nothing.
	f.write(t, agentFile, "---\nname: dev\n---\nNew.\n")
	stale := change(t, f, "agent", "dev").Accepted
	if err := f.reg.Decline("backend", "agent", "dev", stale); !errors.Is(err, contract.ErrChanged) {
		t.Errorf("a stale version: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(f.home, agentFile)); !strings.Contains(string(b), "New.") {
		t.Errorf("a stale decline changed the file: %q", b)
	}
	decline("agent", "dev")
	holds(agentFile)

	// Changed: a folder, with problems, and with files added to it.
	f.write(t, fixFile, "not a workflow")
	f.write(t, "work/a/backend/.minimill/workflows/fix/prompts/extra.md", "More\n")
	f.write(t, "work/a/backend/.minimill/workflows/fix/.DS_Store", "\x00\x01")
	decline("workflow", "fix")
	holds(fixFile)
	if _, err := os.Stat(filepath.Join(f.home, "work/a/backend/.minimill/workflows/fix/prompts")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an added folder is still there: %v", err)
	}

	// Deleted.
	if err := os.RemoveAll(filepath.Join(f.home, filepath.Dir(fixFile))); err != nil {
		t.Fatal(err)
	}
	decline("workflow", "fix")
	holds(fixFile)

	// New.
	f.write(t, "work/a/backend/.minimill/agents/extra.md", "---\nname: extra\n---\nHi.\n")
	decline("agent", "extra")
	if _, err := os.Stat(filepath.Join(f.home, "work/a/backend/.minimill/agents/extra.md")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a declined new agent is still there: %v", err)
	}
	holds(agentFile)
}
