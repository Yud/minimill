package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

var anID = regexp.MustCompile(`^wf_[a-z0-9]{16,20}$`)

// TestWorkflowIDs: every workflow Minimill writes has an id, kept across
// saves; a customized built-in keeps the built-in's; two workflows can't
// share one.
func TestWorkflowIDs(t *testing.T) {
	f := newFixtureWith(t, runFiles, fstest.MapFS{
		"workflows/ticket-to-pr/workflow.yaml": {Data: []byte("name: ticket-to-pr\nid: wf_builtin0000000001\nworkspace: { source: new_branch }\nsteps:\n  - { id: say, shell: echo hi }\n")},
	})
	hello := "name: hello\nworkspace: { source: new_branch }\nsteps:\n  - { id: say, shell: echo hi }\n"
	doc, err := f.reg.SaveWorkflow("backend", "hello", contract.WorkflowEdit{Origin: contract.OriginProject, Files: wfFiles(hello)})
	if err != nil {
		t.Fatal(err)
	}
	if !anID.MatchString(doc.ID) || !strings.HasPrefix(doc.Files[0].Content, "version: 1\nname: hello\nid: "+doc.ID+"\n") {
		t.Fatalf("created: id %q\n%s", doc.ID, doc.Files[0].Content)
	}
	// Saved again without the id line: it keeps the one it has.
	again, err := f.reg.SaveWorkflow("backend", "hello", contract.WorkflowEdit{Origin: contract.OriginProject, Files: wfFiles(hello + "# again\n"), Hash: doc.Hash})
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != doc.ID {
		t.Errorf("id changed: %s → %s", doc.ID, again.ID)
	}

	// A copy carrying hello's id is refused.
	var ps contract.Problems
	copied := strings.Replace(again.Files[0].Content, "name: hello", "name: hello-copy", 1)
	if _, err := f.reg.SaveWorkflow("backend", "hello-copy", contract.WorkflowEdit{Origin: contract.OriginProject, Files: wfFiles(copied)}); !errors.As(err, &ps) || !strings.Contains(ps.Error(), "is also the id of hello") {
		t.Errorf("a shared id: %v", err)
	}
	chk, err := f.reg.CheckWorkflowChanges("backend", "hello-copy", []contract.WorkflowChange{{Name: "hello-copy", Origin: contract.OriginProject, Files: wfFiles(copied)}})
	if err != nil || !strings.Contains(chk.Problems.Error(), "is also the id of hello") {
		t.Errorf("a shared id, checked: %v %v", err, chk.Problems)
	}

	// A customized built-in keeps the built-in's id.
	builtin, err := f.reg.Workflow("backend", "ticket-to-pr")
	if err != nil {
		t.Fatal(err)
	}
	if !anID.MatchString(builtin.ID) {
		t.Fatalf("built-in id: %q", builtin.ID)
	}
	custom := withoutID(builtin.Files[0].Content)
	files := append([]contract.WorkflowFile{{Path: "workflow.yaml", Content: custom}}, builtin.Files[1:]...)
	mine, err := f.reg.SaveWorkflow("backend", "ticket-to-pr", contract.WorkflowEdit{Origin: contract.OriginProject, Files: files})
	if err != nil {
		t.Fatal(err)
	}
	if mine.ID != builtin.ID {
		t.Errorf("customized: %s, built-in %s", mine.ID, builtin.ID)
	}
}

// TestRenameWorkflow: the folder moves, the id stays, and what uses it
// uses the new name.
func TestRenameWorkflow(t *testing.T) {
	f := accepted(t, runFiles, "fix", "test-loop")
	loop, err := f.reg.Workflow("backend", "test-loop")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.reg.RenameWorkflow("backend", "test-loop", "check-loop", "sha256:old"); !errors.Is(err, contract.ErrChanged) {
		t.Errorf("stale: %v", err)
	}
	if _, err := f.reg.RenameWorkflow("backend", "test-loop", "fix", loop.Hash); !errors.Is(err, contract.ErrExists) {
		t.Errorf("onto another: %v", err)
	}
	doc, err := f.reg.RenameWorkflow("backend", "test-loop", "check-loop", loop.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Name != "check-loop" || !anID.MatchString(doc.ID) || !strings.Contains(doc.Files[0].Content, "name: check-loop\nid: "+doc.ID+"\n") {
		t.Errorf("renamed: %s %q\n%s", doc.Name, doc.ID, doc.Files[0].Content)
	}
	if _, err := os.Stat(filepath.Join(f.home, testLoopDir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("old folder: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(f.home, fixFile)); !strings.Contains(string(b), "{ id: loop, uses: check-loop }") {
		t.Errorf("fix still uses the old name:\n%s", b)
	}
	if fix, err := f.reg.Workflow("backend", "fix"); err != nil || fix.Problems.Errors() != nil {
		t.Errorf("fix after the rename: %v %v", err, fix.Problems)
	}
	// Accepted, since you made the change.
	if ch, _ := f.reg.Changes("backend"); len(ch) != 0 {
		t.Errorf("changes waiting: %+v", ch)
	}

	// Renamed again, the id stays.
	again, err := f.reg.RenameWorkflow("backend", "check-loop", "test-loop", doc.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != doc.ID {
		t.Errorf("id changed: %s → %s", doc.ID, again.ID)
	}
	if _, err := f.reg.RenameWorkflow("backend", "nope", "pr", ""); !errors.Is(err, contract.ErrNotFound) {
		t.Errorf("a missing one: %v", err)
	}
}
