package config_test

import (
	"maps"
	"strings"
	"testing"
)

const (
	fixID  = "wf_aaaaaaaaaaaaaaaa"
	loopID = "wf_bbbbbbbbbbbbbbbb"
)

// strictFiles are runFiles with ids in the workflows.
func strictFiles() map[string]string {
	files := maps.Clone(runFiles)
	for k, id := range map[string]string{
		"work/a/backend/.minimill/workflows/fix/workflow.yaml":       fixID,
		"work/a/backend/.minimill/workflows/test-loop/workflow.yaml": loopID,
	} {
		files[k] = strings.Replace(files[k], "name:", "id: "+id+"\nname:", 1)
	}
	return files
}

func strictRun(t *testing.T, f fixture, workflow string) bool {
	t.Helper()
	snap, err := f.reg.Snapshot("backend", workflow, map[string]any{"ticket": "x"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return snap.Settings.Strict
}

func TestStrictOffPerWorkflow(t *testing.T) {
	files := strictFiles()
	files[".minimill/projects/backend.yaml"] = "strict: true\n"
	f := accepted(t, files, "fix")
	if !strictRun(t, f, "fix") {
		t.Error("a workflow is strict by default")
	}

	save := func(doc map[string]any) {
		t.Helper()
		ps, err := f.reg.ProjectSettings("backend")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.reg.SaveProjectSettings("backend", doc, ps.Hash); err != nil {
			t.Fatal(err)
		}
	}

	// Off for one workflow.
	save(map[string]any{"strict": true, "strict_off": []any{fixID}})
	if strictRun(t, f, "fix") {
		t.Error("fix is off but its run is strict")
	}

	// A workflow it calls doesn't decide.
	save(map[string]any{"strict": true, "strict_off": []any{loopID}})
	if !strictRun(t, f, "fix") {
		t.Error("the called workflow's switch changed the run's mode")
	}
	save(map[string]any{"strict": true, "strict_off": []any{fixID}})

	// Strict mode off and on again keeps the choice.
	save(map[string]any{"strict_off": []any{fixID}})
	if strictRun(t, f, "fix") {
		t.Error("project strict is off but the run is strict")
	}
	save(map[string]any{"strict": true, "strict_off": []any{fixID}})
	if strictRun(t, f, "fix") {
		t.Error("the choice was lost")
	}

	// A renamed workflow keeps it: the setting is by id.
	f.write(t, strings.Replace(fixFile, "/fix/", "/fix2/", 1), strings.Replace(files[fixFile], "name: fix", "name: fix2", 1))
	if _, err := f.reg.AcceptWorkflow("backend", "fix2"); err != nil {
		t.Fatal(err)
	}
	if strictRun(t, f, "fix2") {
		t.Error("a rename lost the choice")
	}
}

func TestStrictOffIsAProjectSetting(t *testing.T) {
	files := strictFiles()
	files["work/a/.minimill.yaml"] = "strict_off: [" + fixID + "]\n"
	f := newFixture(t, files)
	if ps := f.reg.Validate(); len(ps) == 0 || !strings.Contains(ps[0].Message, "strict_off is a project's setting") {
		t.Fatalf("want a problem with a folder config's strict_off, got %v", ps)
	}
}
