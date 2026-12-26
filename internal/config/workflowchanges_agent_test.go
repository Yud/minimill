package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

// TestWorkflowChangesAgent: an agent file that doesn't load (an unknown
// tools field) still lists its other fields; one change set fixes it and
// moves the list to the workflow's step, and undoing puts the file back.
func TestWorkflowChangesAgent(t *testing.T) {
	f := accepted(t, runFiles, "fix")
	const agentFile = "work/a/backend/.minimill/agents/dev.md"
	broken := "---\nname: dev\ndescription: Writes code\nruntime: claude-code\nmodel: m1\ntools: [linear.issue.get]\n---\nYou write project code.\n"
	f.write(t, agentFile, broken)

	dev := agentInfo(t, f, "dev")
	if dev.Description != "Writes code" || dev.Model != "m1" || dev.Runtime != "claude-code" || dev.Instructions != "You write project code." || len(dev.Problems.Errors()) == 0 {
		t.Fatalf("a file that doesn't load: %+v", dev)
	}

	doc, err := f.reg.Workflow("backend", "fix")
	if err != nil {
		t.Fatal(err)
	}
	step := strings.Replace(runFiles[fixFile], "agent: dev", "agent: dev, tools: [linear.issue.get]", 1)
	if step == runFiles[fixFile] {
		t.Fatal("fixture's fix step changed")
	}
	set := []contract.WorkflowChange{
		{Name: "fix", Origin: contract.OriginProject, Files: wfFiles(step), Hash: doc.Hash},
		{Name: "dev", Origin: contract.OriginProject, Hash: dev.Hash, Edit: &contract.AgentEdit{
			Description: dev.Description, Runtime: dev.Runtime, Model: dev.Model, Instructions: dev.Instructions,
		}},
	}
	chk, err := f.reg.CheckWorkflowChanges("backend", "fix", set)
	if err != nil {
		t.Fatal(err)
	}
	if errs := chk.Problems.Errors(); errs != nil {
		t.Fatalf("check: %v", errs)
	}
	applied, err := f.reg.ApplyWorkflowChanges("backend", set)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(f.home, agentFile))
	if got := string(b); strings.Contains(got, "tools:") || !strings.Contains(got, "model: m1") || !strings.Contains(got, "description: Writes code") {
		t.Errorf("agent file:\n%s", got)
	}
	if len(applied) != 2 || !applied[1].Agent || applied[1].Before[0].Content != broken {
		t.Fatalf("applied: %+v", applied)
	}
	if got := agentInfo(t, f, "dev"); len(got.Problems.Errors()) != 0 {
		t.Errorf("still broken: %+v", got.Problems)
	}

	if _, err := f.reg.ApplyWorkflowChanges("backend", contract.Undo(applied)); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(f.home, agentFile)); string(b) != broken {
		t.Errorf("agent file after undo:\n%s", b)
	}
}
