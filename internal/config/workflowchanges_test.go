package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

const (
	lintLoopDir = "work/a/backend/.minimill/workflows/lint-loop"
	testLoopDir = "work/a/backend/.minimill/workflows/test-loop"
)

func wfFiles(yaml string) []contract.WorkflowFile {
	return []contract.WorkflowFile{{Path: "workflow.yaml", Content: yaml}}
}

// fixUsing is fix with its loop step using another child workflow.
func fixUsing(child string) string {
	return "name: fix\nworkspace: { source: new_branch }\nsteps:\n  - { id: work, agent: dev, prompt: hi }\n  - { id: loop, uses: " + child + " }\n"
}

const lintLoop = "name: lint-loop\nsteps:\n  - { id: lint, shell: make lint }\n"

// TestWorkflowChanges: a parent and a new child are checked together and
// written together; undoing puts both back.
func TestWorkflowChanges(t *testing.T) {
	f := accepted(t, runFiles, "fix")
	doc, err := f.reg.Workflow("backend", "fix")
	if err != nil {
		t.Fatal(err)
	}
	parent := contract.WorkflowChange{Name: "fix", Origin: contract.OriginProject, Files: wfFiles(fixUsing("lint-loop")), Hash: doc.Hash}
	child := contract.WorkflowChange{Name: "lint-loop", Origin: contract.OriginProject, Files: wfFiles(lintLoop)}

	// The parent alone doesn't check: its child doesn't exist yet.
	alone, err := f.reg.CheckWorkflowChanges("backend", "fix", []contract.WorkflowChange{parent})
	if err != nil {
		t.Fatal(err)
	}
	if alone.Problems.Errors() == nil {
		t.Fatal("the parent alone checked clean")
	}
	set := []contract.WorkflowChange{parent, child}
	chk, err := f.reg.CheckWorkflowChanges("backend", "fix", set)
	if err != nil {
		t.Fatal(err)
	}
	if errs := chk.Problems.Errors(); errs != nil || chk.Workflows["fix"] == nil || chk.Workflows["lint-loop"] == nil {
		t.Fatalf("check: %v %v", errs, chk.Workflows)
	}
	if _, err := os.Stat(filepath.Join(f.home, lintLoopDir)); err == nil {
		t.Fatal("checking wrote the child")
	}

	applied, err := f.reg.ApplyWorkflowChanges("backend", set)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) != 2 || !applied[0].Existed || applied[0].Before[0].Content != doc.Files[0].Content || applied[1].Existed || applied[1].Hash == "" {
		t.Fatalf("applied: %+v", applied)
	}
	appliedYAML, _ := os.ReadFile(filepath.Join(f.home, fixFile))
	if !strings.Contains(string(appliedYAML), "uses: lint-loop") {
		t.Errorf("fix: %s", appliedYAML)
	}
	id := regexp.MustCompile(`(?m)^id: (wf_[a-z0-9]+)$`).FindStringSubmatch(string(appliedYAML))
	if id == nil {
		t.Fatalf("applied without an id:\n%s", appliedYAML)
	}
	// Accepted, since you applied it.
	if ch, _ := f.reg.Changes("backend"); len(ch) != 0 {
		t.Errorf("changes waiting: %+v", ch)
	}

	// Undo: fix is back, the new child gone.
	if _, err := f.reg.ApplyWorkflowChanges("backend", contract.Undo(applied)); err != nil {
		t.Fatal(err)
	}
	// What it held, keeping the id it got when it was applied.
	if b, _ := os.ReadFile(filepath.Join(f.home, fixFile)); withoutID(string(b)) != doc.Files[0].Content || !strings.Contains(string(b), id[0]) {
		t.Errorf("fix after undo: %s", b)
	}
	if _, err := os.Stat(filepath.Join(f.home, lintLoopDir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("lint-loop after undo: %v", err)
	}
	// Undoing again starts from versions that are gone: refused.
	if _, err := f.reg.ApplyWorkflowChanges("backend", contract.Undo(applied)); !errors.Is(err, contract.ErrChanged) {
		t.Errorf("undo twice: %v", err)
	}
}

// withoutID is a workflow.yaml without its id line.
func withoutID(yaml string) string {
	return regexp.MustCompile(`(?m)^(id|version): .*\n`).ReplaceAllString(yaml, "")
}

// TestWorkflowChangesDelete: a child is deleted only when nothing is left
// using it.
func TestWorkflowChangesDelete(t *testing.T) {
	f := accepted(t, runFiles, "fix", "test-loop")
	loop, err := f.reg.Workflow("backend", "test-loop")
	if err != nil {
		t.Fatal(err)
	}
	del := contract.WorkflowChange{Name: "test-loop", Origin: contract.OriginProject, Delete: true, Hash: loop.Hash}

	var inUse *contract.InUseError
	if _, err := f.reg.ApplyWorkflowChanges("backend", []contract.WorkflowChange{del}); !errors.As(err, &inUse) || inUse.Workflows[0] != "fix" {
		t.Fatalf("deleting a used child: %v", err)
	}

	// With fix moved to a new child in the same set, it can go.
	doc, _ := f.reg.Workflow("backend", "fix")
	set := []contract.WorkflowChange{
		{Name: "fix", Origin: contract.OriginProject, Files: wfFiles(fixUsing("lint-loop")), Hash: doc.Hash},
		{Name: "lint-loop", Origin: contract.OriginProject, Files: wfFiles(lintLoop)},
		del,
	}
	applied, err := f.reg.ApplyWorkflowChanges("backend", set)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.home, testLoopDir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("test-loop: %v", err)
	}
	// Undo brings it back.
	if _, err := f.reg.ApplyWorkflowChanges("backend", contract.Undo(applied)); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(f.home, testLoopDir, "workflow.yaml")); !strings.Contains(string(b), "name: test-loop") {
		t.Errorf("test-loop after undo: %q", b)
	}
}

// TestWorkflowChangesAllOrNothing: a stale folder or an error anywhere
// writes nothing.
func TestWorkflowChangesAllOrNothing(t *testing.T) {
	f := accepted(t, runFiles, "fix")
	doc, _ := f.reg.Workflow("backend", "fix")
	child := contract.WorkflowChange{Name: "lint-loop", Origin: contract.OriginProject, Files: wfFiles(lintLoop)}
	before, _ := os.ReadFile(filepath.Join(f.home, fixFile))

	for name, c := range map[string]struct {
		set  []contract.WorkflowChange
		want func(error) bool
	}{
		"stale": {
			set:  []contract.WorkflowChange{child, {Name: "fix", Origin: contract.OriginProject, Files: wfFiles(fixUsing("lint-loop")), Hash: "sha256:old"}},
			want: func(err error) bool { return errors.Is(err, contract.ErrChanged) },
		},
		"exists": {
			set:  []contract.WorkflowChange{child, {Name: "fix", Origin: contract.OriginProject, Files: wfFiles(fixUsing("lint-loop"))}},
			want: func(err error) bool { return errors.Is(err, contract.ErrExists) },
		},
		"errors": {
			set: []contract.WorkflowChange{child, {Name: "fix", Origin: contract.OriginProject, Files: wfFiles(fixUsing("nope")), Hash: doc.Hash}},
			want: func(err error) bool {
				var ps contract.Problems
				return errors.As(err, &ps) && strings.Contains(ps.Error(), "nope")
			},
		},
		"twice": {
			set:  []contract.WorkflowChange{child, child},
			want: func(err error) bool { return err != nil && strings.Contains(err.Error(), "twice") },
		},
		"builtin": {
			set:  []contract.WorkflowChange{{Name: "x", Origin: contract.OriginBuiltin, Files: wfFiles("name: x\nsteps: []\n")}},
			want: func(err error) bool { return err != nil },
		},
	} {
		if _, err := f.reg.ApplyWorkflowChanges("backend", c.set); !c.want(err) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(f.home, lintLoopDir)); err == nil {
			t.Fatalf("%s: wrote the child", name)
		}
		if b, _ := os.ReadFile(filepath.Join(f.home, fixFile)); string(b) != string(before) {
			t.Fatalf("%s: changed fix", name)
		}
	}
}
