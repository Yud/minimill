package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

const loopYAML = "name: test-loop\nvars: { verbose: false }\nsteps:\n  - { id: test, shell: \"{{ repo.commands.test }}\" }\n"

// TestWorkflowOpenAndCheck: a workflow's folder opens with its files,
// where it's used and what it overrides; a draft is checked without being
// written, and keeps what parses even with errors.
func TestWorkflowOpenAndCheck(t *testing.T) {
	f := accepted(t, runFiles, "fix")
	f.write(t, "work/a/backend/.minimill/workflows/fix/prompts/fix.md", "Fix it.\n")

	doc, err := f.reg.Workflow("backend", "fix")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Source.Origin != contract.OriginProject || doc.Hash == "" || len(doc.Files) != 2 ||
		doc.Files[0].Path != "workflow.yaml" || doc.Files[1].Path != "prompts/fix.md" || len(doc.UsedBy) != 0 {
		t.Fatalf("fix: %+v", doc)
	}
	if wf := doc.Workflows["fix"]; wf == nil || len(wf.Steps) != 2 || doc.Workflows["test-loop"] == nil {
		t.Fatalf("parsed: %+v", doc.Workflows)
	}
	loop, err := f.reg.Workflow("backend", "test-loop")
	if err != nil {
		t.Fatal(err)
	}
	if loop.Source.Origin != contract.OriginShared || len(loop.UsedBy) != 1 || loop.UsedBy[0] != "fix" {
		t.Fatalf("test-loop: %+v", loop)
	}
	if _, err := f.reg.Workflow("backend", "nope"); !errors.Is(err, contract.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}

	// A draft with a broken step and an unknown outcome: problems with
	// lines in workflow.yaml, and the other steps still parsed.
	draft := "name: fix\nworkspace: { source: new_branch }\nsteps:\n  - { id: work, agent: dev, prompt: hi }\n  - { id: bad }\n  - { id: done, end: shipped }\n"
	chk, err := f.reg.CheckWorkflow("backend", "fix", contract.WorkflowEdit{Files: []contract.WorkflowFile{{Path: "workflow.yaml", Content: draft}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(chk.Problems.Errors()) != 2 {
		t.Fatalf("problems: %v", chk.Problems)
	}
	for _, p := range chk.Problems {
		if !strings.HasSuffix(p.File, filepath.Join("backend/.minimill/workflows/fix/workflow.yaml")) || p.Line == 0 {
			t.Errorf("position: %+v", p)
		}
	}
	if wf := chk.Workflows["fix"]; wf == nil || len(wf.Steps) != 2 || wf.Steps[0].ID != "work" {
		t.Fatalf("parsed draft: %+v", chk.Workflows)
	}
	if b, _ := os.ReadFile(filepath.Join(f.home, fixFile)); strings.Contains(string(b), "bad") {
		t.Error("checking wrote the draft")
	}

	// A prompt file the draft drops is missing in the draft.
	withPrompt := "name: fix\nworkspace: { source: new_branch }\nsteps:\n  - { id: work, agent: dev, prompt_file: prompts/fix.md }\n"
	chk, _ = f.reg.CheckWorkflow("backend", "fix", contract.WorkflowEdit{Files: []contract.WorkflowFile{{Path: "workflow.yaml", Content: withPrompt}}})
	if len(chk.Problems.Errors()) != 1 || !strings.Contains(chk.Problems.Error(), "not found") {
		t.Errorf("dropped prompt: %v", chk.Problems)
	}

	// Bad folders.
	for _, files := range [][]contract.WorkflowFile{
		{{Path: "prompts/x.md", Content: "x"}},
		{{Path: "workflow.yaml", Content: draft}, {Path: "../x", Content: "x"}},
		{{Path: "workflow.yaml", Content: draft}, {Path: "workflow.yaml", Content: draft}},
	} {
		var ps contract.Problems
		if _, err := f.reg.CheckWorkflow("backend", "fix", contract.WorkflowEdit{Files: files}); !errors.As(err, &ps) {
			t.Errorf("%v: %v", files, err)
		}
	}
}

// TestWorkflowSave: created, edited (a dropped prompt removed, a file
// that isn't text kept) and deleted from the GUI, which accepts its own
// edits; a stale, clashing or invalid save changes nothing; a copy in the
// project overrides yours; a workflow others use can't be deleted unless
// another copy is left.
func TestWorkflowSave(t *testing.T) {
	f := accepted(t, runFiles, "fix")
	newYAML := "name: hello\nworkspace: { source: new_branch }\nsteps:\n  - { id: say, agent: dev, prompt_file: prompts/say.md }\n"
	files := []contract.WorkflowFile{{Path: "workflow.yaml", Content: newYAML}, {Path: "prompts/say.md", Content: "Say hello.\n"}}

	made, err := f.reg.SaveWorkflow("backend", "hello", contract.WorkflowEdit{Origin: contract.OriginProject, Files: files})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.home, "work/a/backend/.minimill/workflows/hello")
	if b, _ := os.ReadFile(filepath.Join(dir, "prompts/say.md")); string(b) != "Say hello.\n" {
		t.Errorf("prompt: %q", b)
	}
	if made.Source.Origin != contract.OriginProject || made.Hash == "" || len(made.Files) != 2 {
		t.Errorf("made: %+v", made)
	}
	if cs, _ := f.reg.Changes("backend"); len(cs) != 0 {
		t.Errorf("a GUI edit is accepted: %+v", cs)
	}
	if _, err := f.reg.SaveWorkflow("backend", "hello", contract.WorkflowEdit{Origin: contract.OriginProject, Files: files}); !errors.Is(err, contract.ErrExists) {
		t.Errorf("creating twice: %v", err)
	}

	// Edit: the prompt goes inline, so its file goes; a picture stays.
	if err := os.WriteFile(filepath.Join(dir, "logo.png"), []byte{0x89, 'P', 'N', 'G', 0}, 0o644); err != nil {
		t.Fatal(err)
	}
	cur, _ := f.reg.Workflow("backend", "hello")
	if _, err := f.reg.SaveWorkflow("backend", "hello", contract.WorkflowEdit{Origin: contract.OriginProject, Files: files, Hash: made.Hash}); !errors.Is(err, contract.ErrChanged) {
		t.Errorf("a stale edit: %v", err)
	}
	inline := strings.Replace(newYAML, "prompt_file: prompts/say.md", "prompt: Say hi", 1)
	edited, err := f.reg.SaveWorkflow("backend", "hello", contract.WorkflowEdit{Origin: contract.OriginProject, Files: []contract.WorkflowFile{{Path: "workflow.yaml", Content: inline}}, Hash: cur.Hash})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "prompts")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the dropped prompt's folder is still there: %v", err)
	}
	if len(edited.Files) != 1 || len(edited.Other) != 1 || edited.Other[0] != "logo.png" {
		t.Errorf("edited: files %+v, other %v", edited.Files, edited.Other)
	}

	// Invalid: nothing written.
	var ps contract.Problems
	broken := strings.Replace(inline, "agent: dev", "agent: nobody", 1)
	if _, err := f.reg.SaveWorkflow("backend", "hello", contract.WorkflowEdit{Origin: contract.OriginProject, Files: []contract.WorkflowFile{{Path: "workflow.yaml", Content: broken}}, Hash: edited.Hash}); !errors.As(err, &ps) {
		t.Errorf("an unknown agent: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "workflow.yaml")); string(b) != edited.Files[0].Content {
		t.Errorf("an invalid save wrote:\n%s", b)
	}
	if _, err := f.reg.SaveWorkflow("backend", "hello", contract.WorkflowEdit{Origin: contract.OriginBuiltin, Files: files}); err == nil {
		t.Error("saved into the built-ins")
	}

	// A copy of yours in the project overrides it.
	loop, _ := f.reg.Workflow("backend", "test-loop")
	copied, err := f.reg.SaveWorkflow("backend", "test-loop", contract.WorkflowEdit{Origin: contract.OriginProject, Files: loop.Files})
	if err != nil {
		t.Fatal(err)
	}
	if copied.Source.Origin != contract.OriginProject || copied.Overrides == nil || copied.Overrides.Origin != contract.OriginShared {
		t.Errorf("copy: %+v", copied)
	}

	// Delete: yours can't go while fix uses it, unless the copy is left.
	if err := f.reg.DeleteWorkflow("backend", contract.OriginProject, "test-loop", "sha256:old"); !errors.Is(err, contract.ErrChanged) {
		t.Errorf("a stale delete: %v", err)
	}
	if err := f.reg.DeleteWorkflow("backend", contract.OriginProject, "test-loop", copied.Hash); err != nil {
		t.Fatalf("deleting the copy: %v", err)
	}
	var inUse *contract.InUseError
	if err := f.reg.DeleteWorkflow("backend", contract.OriginShared, "test-loop", loop.Hash); !errors.As(err, &inUse) || inUse.Workflows[0] != "fix" {
		t.Errorf("deleting one in use: %v", err)
	}
	if err := f.reg.DeleteWorkflow("backend", contract.OriginProject, "hello", edited.Hash); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("hello is still there: %v", err)
	}
	if cs, _ := f.reg.Changes("backend"); len(cs) != 0 {
		t.Errorf("GUI deletes are accepted: %+v", cs)
	}
}
