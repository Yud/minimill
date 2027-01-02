package config_test

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

func sourceHashes(preview contract.ImportPreview) map[string]string {
	hashes := make(map[string]string, len(preview.Items))
	for _, item := range preview.Items {
		hashes[item.Kind+":"+item.Name] = item.SourceHash
	}
	return hashes
}

func TestImportProject(t *testing.T) {
	files := maps.Clone(runFiles)
	files[".minimill/projects.yaml"] += "- { path: ~/work/app }\n"
	files["work/app/.git/"] = ""
	files[".minimill/projects/backend.yaml"] = "workflows: { fix: { vars: { rounds: 8 } } }\nagents: { dev: { model: other } }\n"
	f := accepted(t, files, "fix")
	if err := os.WriteFile(filepath.Join(f.home, "work/a/backend/.minimill/workflows/fix/workflow.yaml"), []byte("unaccepted"), 0o644); err != nil {
		t.Fatal(err)
	}
	catalog, err := f.reg.Import("app", contract.ImportRequest{Source: "backend", Kind: "agent"}, true)
	if err != nil || !slices.Contains(catalog.Names, "dev") {
		t.Fatalf("accepted agent catalog: %+v %v", catalog, err)
	}
	req := contract.ImportRequest{Source: "backend", Kind: "workflow"}
	catalog, err = f.reg.Import("app", req, true)
	if err != nil || len(catalog.Workflows) != 2 || catalog.Workflows[0].Name != "fix" ||
		!catalog.Workflows[0].Startable || catalog.Workflows[1].Name != "test-loop" || catalog.Workflows[1].Startable {
		t.Fatalf("accepted workflow catalog: %+v %v", catalog.Workflows, err)
	}
	req.Name = "fix"
	preview, err := f.reg.Import("app", req, true)
	if err != nil || len(preview.Items) != 3 || !slices.Equal(preview.Vars["fix"], []string{"rounds"}) || !slices.Equal(preview.AgentOverrides, []string{"dev"}) {
		t.Fatalf("%+v %v", preview, err)
	}
	req.SourceHashes = sourceHashes(preview)
	if _, err := f.reg.Import("app", req, false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.reg.Snapshot("app", "fix", map[string]any{"ticket": "1"}, nil); err != nil {
		t.Fatal(err)
	}
	again, err := f.reg.Import("app", req, true)
	if err != nil || slices.ContainsFunc(again.Items, func(i contract.ImportItem) bool { return !i.Reuse }) {
		t.Fatalf("%+v %v", again, err)
	}
}

func TestImportPreviewOmitsVariableValues(t *testing.T) {
	const override = "private-test-override"
	files := maps.Clone(runFiles)
	files[".minimill/projects.yaml"] += "- { path: ~/work/app }\n"
	files["work/app/.git/"] = ""
	files[".minimill/projects/backend.yaml"] = "workflows: { fix: { vars: { rounds: " + override + " } } }\n"
	f := accepted(t, files, "fix")

	for _, name := range []string{"", "fix"} {
		preview, err := f.reg.Import("app", contract.ImportRequest{Source: "backend", Kind: "workflow", Name: name}, true)
		if err != nil {
			t.Fatal(err)
		}
		body, err := json.Marshal(preview)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(body), override) {
			t.Errorf("preview for name %q contains the source override", name)
		}
		if !strings.Contains(string(body), "a folder config sets var rounds to type string, expected number") {
			t.Errorf("preview for name %q lacks the type mismatch diagnostic", name)
		}
	}
}

func TestImportRequiresMatchingSourcePreview(t *testing.T) {
	files := maps.Clone(runFiles)
	files[".minimill/projects.yaml"] += "- { path: ~/work/app }\n"
	files["work/app/.git/"] = ""
	const agentPath = "work/a/backend/.minimill/agents/dev.md"
	f := accepted(t, files, "fix")
	req := contract.ImportRequest{Source: "backend", Kind: "workflow", Name: "fix"}
	preview, err := f.reg.Import("app", req, true)
	if err != nil {
		t.Fatal(err)
	}
	hashes := sourceHashes(preview)
	missing := maps.Clone(hashes)
	delete(missing, "agent:dev")
	extra := maps.Clone(hashes)
	extra["agent:old"] = hashes["agent:dev"]
	reject := func(hashes map[string]string) {
		t.Helper()
		req.SourceHashes = hashes
		if _, err := f.reg.Import("app", req, false); !errors.Is(err, contract.ErrChanged) {
			t.Fatalf("expected ErrChanged, got %v", err)
		}
		if _, err := os.Stat(filepath.Join(f.home, "work/app/.minimill")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("rejected import touched the destination: %v", err)
		}
	}
	reject(nil)
	reject(missing)
	reject(extra)

	agent := filepath.Join(f.home, agentPath)
	if err := os.WriteFile(agent, []byte(files[agentPath]+"New instructions.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.reg.AcceptWorkflow("backend", "fix"); err != nil {
		t.Fatal(err)
	}
	reject(hashes)
	preview, err = f.reg.Import("app", req, true)
	if err != nil {
		t.Fatal(err)
	}
	req.SourceHashes = sourceHashes(preview)
	if _, err := f.reg.Import("app", req, false); err != nil {
		t.Fatal(err)
	}
}

func TestImportBuiltin(t *testing.T) {
	const dir = "work/app/.minimill/"
	files := map[string]string{
		".minimill/projects.yaml": "- { path: ~/work/app }\n", "work/app/.git/": "",
		dir + "agents/dev.md":                "---\nname: dev\n---\nOther\n",
		dir + "prompts/help.md":              "old",
		dir + "workflows/user/workflow.yaml": "name: user\nsteps: [{ id: work, agent: dev, prompt: hi }]\n",
		dir + "workflows/fix/workflow.yaml":  "name: fix\nid: wf_aaaaaaaaaaaaaaaa\nsteps: [{ id: work, shell: test }]\n",
	}
	builtin := fstest.MapFS{
		"workflows/fix/assets/data":   {Data: []byte{0, 255}},
		"workflows/fix/workflow.yaml": {Data: []byte("name: fix\nid: wf_bbbbbbbbbbbbbbbb\nsteps: [{ id: work, step: help }]\n")},
		"steps/help.yaml":             {Data: []byte("step:\n  branch:\n    - { else: true, agent: dev, prompt_file: shared/help.md }\n")},
		"agents/dev.md":               {Data: []byte("---\nname: dev\n---\nNew\n")},
		"prompts/help.md":             {Data: []byte("new")},
	}
	f := newFixtureWith(t, files, builtin)
	req := contract.ImportRequest{Source: "builtin", Kind: "workflow", Name: "fix"}
	preview, err := f.reg.Import("app", req, true)
	if err != nil || len(preview.Items) != 4 {
		t.Fatalf("%+v %v", preview, err)
	}
	root := filepath.Join(f.home, dir)
	if _, err := os.Stat(filepath.Join(root, "steps/help.yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preview wrote files")
	}
	for _, i := range preview.Items {
		if i.Kind == "agent" && !slices.Contains(i.Users, "user") {
			t.Fatalf("users: %+v", i)
		}
	}
	req.SourceHashes = sourceHashes(preview)
	if _, err := f.reg.Import("app", req, false); err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if data := read("workflows/fix-builtin/assets/data"); data != "\x00\xff" {
		t.Fatalf("asset: %q", data)
	}
	// The imported step points to the renamed agent and prompt.
	if step := read("steps/help.yaml"); !strings.Contains(step, "dev-builtin") || !strings.Contains(step, "shared/help-builtin.md") {
		t.Fatal(step)
	}
	if wf := read("workflows/fix-builtin/workflow.yaml"); !strings.Contains(wf, "id: wf_") || strings.Contains(wf, "wf_bbbbbbbbbbbbbbbb") {
		t.Fatal(wf)
	}
	if m := read("imports.json"); !strings.Contains(m, "source_hash") || !strings.Contains(m, "imported_hash") || !strings.Contains(m, "agent:dev") {
		t.Fatal(m)
	}
	req.Overwrite = map[string]string{"workflow:fix": "stale"}
	if _, err := f.reg.Import("app", req, false); !errors.Is(err, contract.ErrChanged) {
		t.Fatal(err)
	}
	req.Overwrite["workflow:fix"] = preview.Items[3].ClashHash
	if _, err := f.reg.Import("app", req, false); err != nil {
		t.Fatal(err)
	}
	if wf := read("workflows/fix/workflow.yaml"); !strings.Contains(wf, "wf_aaaaaaaaaaaaaaaa") || !strings.Contains(wf, "step: help") {
		t.Fatal(wf)
	}
}

func TestImportRollback(t *testing.T) {
	f := newFixtureWith(t, map[string]string{
		".minimill/projects.yaml": "- { path: ~/work/app }\n", "work/app/.git/": "",
		".minimill/accepted.json.tmp/":     "",
		"work/app/.minimill/agents/dev.md": "---\nname: dev\n---\nOld\n",
	}, fstest.MapFS{"agents/dev.md": {Data: []byte("---\nname: dev\n---\nNew\n")}})
	req := contract.ImportRequest{Source: "builtin", Kind: "agent", Name: "dev"}
	preview, err := f.reg.Import("app", req, true)
	if err != nil {
		t.Fatal(err)
	}
	req.SourceHashes = sourceHashes(preview)
	req.Overwrite = map[string]string{"agent:dev": preview.Items[0].ClashHash}
	if _, err := f.reg.Import("app", req, false); err == nil || !strings.Contains(err.Error(), "accepted.json.tmp") {
		t.Fatalf("expected acceptance failure, got %v", err)
	}
	dir := filepath.Join(f.home, "work/app/.minimill")
	if b, err := os.ReadFile(filepath.Join(dir, "agents/dev.md")); err != nil || !strings.Contains(string(b), "Old") {
		t.Fatalf("rollback: %s %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "imports.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("manifest left behind")
	}
}

func TestImportStep(t *testing.T) {
	files := maps.Clone(runFiles)
	files[".minimill/projects.yaml"] += "- { path: ~/work/app }\n"
	files["work/app/.git/"] = ""
	files["work/a/backend/.minimill/workflows/fix/workflow.yaml"] = "name: fix\nsteps: [{ id: work, step: help }]\n"
	files["work/a/backend/.minimill/steps/help.yaml"] = "step: { agent: dev, prompt_file: shared/help.md }\n"
	files["work/a/backend/.minimill/prompts/help.md"] = "accepted"
	files["work/app/.minimill/prompts/help.md"] = "local"
	f := accepted(t, files, "fix")
	req := contract.ImportRequest{Source: "backend", Kind: "step", Name: "help"}
	preview, err := f.reg.Import("app", req, true)
	if err != nil {
		t.Fatal(err)
	}
	req.SourceHashes = sourceHashes(preview)
	result, err := f.reg.Import("app", req, false)
	if err != nil || len(result.Items) != 3 {
		t.Fatalf("%+v %v", result, err)
	}
	// The accepted snapshot must still resolve under the renamed prompt
	// after someone edits the live copy.
	if err := os.WriteFile(filepath.Join(f.home, "work/app/.minimill/prompts/help-backend.md"), []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	req.Source = "app"
	if _, err := f.reg.Import("backend", req, true); err != nil {
		t.Fatal(err)
	}
}

func TestImportAcceptedClash(t *testing.T) {
	const dir = "work/app/.minimill/"
	const step = "steps/help.yaml"
	incoming := []byte("step: { shell: new }\n")
	f := newFixtureWith(t, map[string]string{
		".minimill/projects.yaml": "- { path: ~/work/app }\n", "work/app/.git/": "",
		dir + step:                           "step: { shell: old }\n",
		dir + "workflows/user/workflow.yaml": "name: user\nsteps: [{ id: work, step: help }]\n",
	}, fstest.MapFS{step: {Data: incoming}})
	if _, err := f.reg.AcceptWorkflow("app", "user"); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(f.home, dir, step)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	req := contract.ImportRequest{Source: "builtin", Kind: "step", Name: "help"}
	clash := func() string {
		t.Helper()
		preview, err := f.reg.Import("app", req, true)
		if err != nil || len(preview.Items) != 1 {
			t.Fatalf("%+v %v", preview, err)
		}
		item := preview.Items[0]
		if item.ClashHash == "" || item.Target != "help-builtin" || !slices.Equal(item.Users, []string{"user"}) {
			t.Fatalf("%+v", item)
		}
		req.SourceHashes = sourceHashes(preview)
		return item.ClashHash
	}
	if err := os.Remove(filepath.Join(f.home, dir, "workflows/user/workflow.yaml")); err != nil {
		t.Fatal(err)
	}
	deleted := clash()
	if err := os.WriteFile(file, incoming, 0o644); err != nil {
		t.Fatal(err)
	}
	edited := clash()
	req.Overwrite = map[string]string{"step:help": deleted}
	if _, err := f.reg.Import("app", req, false); !errors.Is(err, contract.ErrChanged) {
		t.Fatal(err)
	}
	req.Overwrite["step:help"] = edited
	if _, err := f.reg.Import("app", req, false); err != nil {
		t.Fatal(err)
	}
}

func TestImportUnsafeDestination(t *testing.T) {
	for _, rel := range []string{"", "steps/help.yaml", "workflows/fix/assets/data", "workflows/fix/fifo"} {
		t.Run(rel, func(t *testing.T) {
			f := newFixtureWith(t, map[string]string{
				".minimill/projects.yaml": "- { path: ~/work/app }\n", "work/app/.git/": "",
			}, fstest.MapFS{
				"workflows/fix/workflow.yaml": {Data: []byte("name: fix\nsteps: [{ id: work, step: help }]\n")},
				"steps/help.yaml":             {Data: []byte("step: { shell: test }\n")},
			})
			file := filepath.Join(f.home, "work/app/.minimill", rel)
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
			if rel == "" {
				if err := os.Symlink(t.TempDir(), file); err != nil {
					t.Fatal(err)
				}
			} else if filepath.Base(rel) == "fifo" {
				if err := syscall.Mkfifo(file, 0o600); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Symlink(filepath.Join(f.home, ".minimill/projects.yaml"), file); err != nil {
				t.Fatal(err)
			}
			req := contract.ImportRequest{Source: "builtin", Kind: "workflow", Name: "fix"}
			if _, err := f.reg.Import("app", req, true); err == nil {
				t.Fatal("unsafe destination passed preview")
			}
		})
	}
}

func TestImportAgentClash(t *testing.T) {
	agent := func(text string) string {
		return "---\nname: dev\ndescription: Developer\nmodel: example-model\n---\n" + text + "\n"
	}
	files := map[string]string{
		".minimill/projects.yaml": "- { path: ~/work/app }\n- { path: ~/work/other }\n",
		"work/app/.git/":          "", "work/other/.git/": "",
		"work/app/.minimill/workflows/user/workflow.yaml":    "name: user\nsteps: [{ id: work, agent: dev, prompt: hi }]\n",
		"work/other/.minimill/agents/dev.md":                 agent("Other"),
		"work/other/.minimill/workflows/other/workflow.yaml": "name: other\nsteps: [{ id: work, agent: dev, prompt: hi }]\n",
	}
	files["work/app/.minimill/agents/dev.md"] = agent("Trusted")
	f := newFixtureWith(t, files, fstest.MapFS{
		"agents/dev.md":            {Data: []byte(agent("Built-in"))},
		"agents/broken.md":         {Data: []byte("Missing front matter")},
		"agents/chief-of-staff.md": {Data: []byte("Reserved")},
	})
	for project, workflow := range map[string]string{"app": "user", "other": "other"} {
		if _, err := f.reg.AcceptWorkflow(project, workflow); err != nil {
			t.Fatal(err)
		}
	}
	for _, source := range []string{"builtin", "other"} {
		list, err := f.reg.Import("app", contract.ImportRequest{Source: source, Kind: "agent"}, true)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"dev"}
		if source == "builtin" {
			want = []string{"broken", "dev"}
			if len(list.Agents) != 2 || len(list.Agents[0].Problems) == 0 {
				t.Fatalf("expected problems for the broken agent: %+v", list.Agents)
			}
		}
		if !slices.Equal(list.Names, want) || len(list.Agents) != len(want) {
			t.Fatalf("%s catalog: %+v", source, list)
		}
		if info := list.Agents[len(want)-1]; info.Name != "dev" || info.Description != "Developer" || info.Model != "example-model" {
			t.Fatalf("%s metadata: %+v", source, info)
		}
	}
	dev := func() string {
		t.Helper()
		agents, err := f.reg.Agents("app")
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(agents, func(a contract.AgentInfo) bool { return a.Name == "dev" })
		if i < 0 {
			t.Fatal("no agent dev")
		}
		return agents[i].Instructions
	}
	req := contract.ImportRequest{Source: "other", Kind: "agent", Name: "dev"}
	preview, err := f.reg.Import("app", req, true)
	if err != nil {
		t.Fatal(err)
	}
	req.SourceHashes = sourceHashes(preview)
	result, err := f.reg.Import("app", req, false)
	if err != nil || len(result.Items) != 1 {
		t.Fatalf("%+v %v", result, err)
	}
	item := result.Items[0]
	if item.Target != "dev-other" || item.ClashHash == "" || !slices.Contains(item.Users, "user") {
		t.Fatalf("%+v", item)
	}
	if got := dev(); !strings.Contains(got, "Trusted") {
		t.Fatalf("the import replaced dev: %q", got)
	}
	req.Targets = map[string]string{"agent:dev": "dev"}
	preview, err = f.reg.Import("app", req, true)
	if err != nil || len(preview.Items) != 1 {
		t.Fatalf("%+v %v", preview, err)
	}
	item = preview.Items[0]
	if item.Target != "dev" || item.ClashHash == "" || !slices.Equal(item.Users, []string{"user"}) {
		t.Fatalf("explicit clash: %+v", item)
	}
	if _, err := f.reg.Import("app", req, false); !errors.Is(err, contract.ErrChanged) {
		t.Fatalf("expected overwrite to require confirmation, got %v", err)
	}
	req.SourceHashes = sourceHashes(preview)
	req.Overwrite = map[string]string{"agent:dev": item.ClashHash}
	if _, err := f.reg.Import("app", req, false); err != nil {
		t.Fatal(err)
	}
	if got := dev(); !strings.Contains(got, "Other") {
		t.Fatalf("the approved overwrite wasn't used: %q", got)
	}
}

func TestImportInheritedSame(t *testing.T) {
	f := newFixtureWith(t, map[string]string{
		".minimill/projects.yaml": "- { path: ~/work/app }\n", "work/app/.git/": "",
	}, fstest.MapFS{
		"workflows/fix/workflow.yaml": {Data: []byte("name: fix\nid: wf_bbbbbbbbbbbbbbbb\nsteps: [{ id: work, step: help }]\n")},
		"steps/help.yaml":             {Data: []byte("step: { shell: test }\n")},
	})
	req := contract.ImportRequest{Source: "builtin", Kind: "workflow", Name: "fix"}
	preview, err := f.reg.Import("app", req, true)
	if err != nil {
		t.Fatal(err)
	}
	req.SourceHashes = sourceHashes(preview)
	result, err := f.reg.Import("app", req, false)
	if err != nil || len(result.Items) != 2 {
		t.Fatalf("%+v %v", result, err)
	}
	for _, i := range result.Items {
		if i.Target != i.Name || i.ClashHash != "" {
			t.Fatalf("%+v", i)
		}
	}
}

// With prompts pointing to agents, a prompt and an agent of one name are the
// same file: nothing is written.
func TestImportSymlinkedFolder(t *testing.T) {
	f := newFixtureWith(t, map[string]string{
		".minimill/projects.yaml": "- { path: ~/work/app }\n", "work/app/.git/": "",
		"work/app/.minimill/agents/": "",
	}, fstest.MapFS{
		"workflows/fix/workflow.yaml": {Data: []byte("name: fix\nsteps: [{ id: work, agent: dev, prompt_file: shared/dev.md }]\n")},
		"agents/dev.md":               {Data: []byte("---\nname: dev\n---\nAgent\n")},
		"prompts/dev.md":              {Data: []byte("Prompt")},
	})
	dir := filepath.Join(f.home, "work/app/.minimill")
	req := contract.ImportRequest{Source: "builtin", Kind: "workflow", Name: "fix"}
	preview, err := f.reg.Import("app", req, true)
	if err != nil {
		t.Fatal(err)
	}
	req.SourceHashes = sourceHashes(preview)
	if err := os.Symlink("agents", filepath.Join(dir, "prompts")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.reg.Import("app", req, false); err == nil || !strings.Contains(err.Error(), "isn't a real folder") {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "agents/dev.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the import wrote through the symlink")
	}
}

// An import may not break a workflow that worked, even with an approved
// overwrite.
func TestImportBreaksUser(t *testing.T) {
	const dir = "work/app/.minimill/workflows/"
	f := newFixtureWith(t, map[string]string{
		".minimill/projects.yaml": "- { path: ~/work/app }\n", "work/app/.git/": "",
		dir + "child/workflow.yaml": "name: child\ninputs: { ticket: { type: string } }\nsteps: [{ id: work, shell: test }]\n",
		dir + "user/workflow.yaml":  "name: user\nsteps: [{ id: work, uses: child, with: { ticket: a } }]\n",
	}, fstest.MapFS{"workflows/child/workflow.yaml": {Data: []byte("name: child\nsteps: [{ id: work, shell: other }]\n")}})
	if _, err := f.reg.AcceptWorkflow("app", "user"); err != nil {
		t.Fatal(err)
	}
	req := contract.ImportRequest{Source: "builtin", Kind: "workflow", Name: "child"}
	preview, err := f.reg.Import("app", req, true)
	if err != nil || preview.Items[0].ClashHash == "" {
		t.Fatalf("%+v %v", preview, err)
	}
	req.SourceHashes = sourceHashes(preview)
	req.Overwrite = map[string]string{"workflow:child": preview.Items[0].ClashHash}
	if _, err := f.reg.Import("app", req, false); err == nil || !strings.Contains(err.Error(), "ticket") {
		t.Fatalf("the import broke user: %v", err)
	}
}

func TestImportEditedTargets(t *testing.T) {
	const dir = "work/app/.minimill/"
	files := map[string]string{
		".minimill/projects.yaml": "- { path: ~/work/app }\n", "work/app/.git/": "",
		dir + "agents/reviewer.md":           "---\nname: reviewer\n---\nOld\n",
		dir + "workflows/user/workflow.yaml": "name: user\nsteps: [{ id: work, agent: reviewer, prompt: hi }]\n",
	}
	builtin := fstest.MapFS{
		"workflows/fix/workflow.yaml":             {Data: []byte("name: fix\ndescription: Fix a ticket\nsteps: [{ id: work, agent: dev, prompt: hi }]\n")},
		"workflows/broken/workflow.yaml":          {Data: []byte("name: broken\ndescription: Uses a missing agent\nworkspace: { source: new_branch }\nsteps: [{ id: work, agent: missing, prompt: hi }]\n")},
		"workflows/build-connector/workflow.yaml": {Data: []byte("name: build-connector\n")},
		"agents/dev.md":                           {Data: []byte("---\nname: dev\n---\nNew\n")},
	}
	f := newFixtureWith(t, files, builtin)
	req := contract.ImportRequest{Source: "builtin", Kind: "workflow"}
	catalog, err := f.reg.Import("app", req, true)
	if err != nil || !slices.Equal(catalog.Names, []string{"broken", "fix"}) || len(catalog.Workflows) != 2 ||
		catalog.Workflows[0].Description != "Uses a missing agent" || !catalog.Workflows[0].Startable || len(catalog.Workflows[0].Problems) == 0 ||
		catalog.Workflows[1].Description != "Fix a ticket" || catalog.Workflows[1].Startable {
		t.Fatalf("catalog: %+v %v", catalog, err)
	}
	req.Name = "fix"
	req.Targets = map[string]string{"workflow:fix": "fix-copy", "agent:dev": "reviewer"}
	preview, err := f.reg.Import("app", req, true)
	if err != nil || len(preview.Items) != 2 || len(preview.Files) != 1 || !strings.Contains(preview.Files[0].Content, "agent: dev") {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	agent := preview.Items[0]
	if agent.Target != "reviewer" || agent.ClashHash == "" || !slices.Equal(agent.Users, []string{"user"}) {
		t.Fatalf("agent clash: %+v", agent)
	}
	req.SourceHashes = sourceHashes(preview)
	if _, err := f.reg.Import("app", req, false); !errors.Is(err, contract.ErrChanged) {
		t.Fatalf("import without approval: %v", err)
	}
	req.Overwrite = map[string]string{"agent:dev": agent.ClashHash}
	if _, err := f.reg.Import("app", req, false); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"agents/reviewer.md":               "name: reviewer\n---\nNew",
		"workflows/fix-copy/workflow.yaml": "agent: reviewer",
	} {
		got, err := os.ReadFile(filepath.Join(f.home, dir, path))
		if err != nil || !strings.Contains(string(got), want) {
			t.Fatalf("%s: %s %v", path, got, err)
		}
	}
}

func importHashes(p contract.ImportPreview) map[string]string {
	out := map[string]string{}
	for _, i := range p.Items {
		out[i.Kind+":"+i.Name] = i.SourceHash
	}
	return out
}

// A prompt's new name stays one value, whatever punctuation it holds.
func TestImportPromptPunctuation(t *testing.T) {
	for _, target := range []string{"x.md, timeout: 1s", "x.md #c", `it's "x".md`} {
		t.Run(target, func(t *testing.T) {
			f := newFixtureWith(t, map[string]string{
				".minimill/projects.yaml": "- { path: ~/work/app }\n", "work/app/.git/": "",
				"work/app/.minimill/prompts/x.md": "existing",
			}, fstest.MapFS{
				"workflows/fix/workflow.yaml": {Data: []byte("name: fix\nsteps:\n  - { id: work, agent: dev, prompt_file: shared/p.md }\n")},
				"agents/dev.md":               {Data: []byte("---\nname: dev\n---\nAgent\n")},
				"prompts/p.md":                {Data: []byte("Imported")},
			})
			req := contract.ImportRequest{Source: "builtin", Kind: "workflow", Name: "fix", Targets: map[string]string{"prompt:p.md": target}}
			preview, err := f.reg.Import("app", req, true)
			if err != nil {
				t.Fatal(err)
			}
			req.SourceHashes = importHashes(preview)
			result, err := f.reg.Import("app", req, false)
			if err != nil {
				t.Fatal(err)
			}
			name := result.Items[len(result.Items)-1].Target
			doc, err := f.reg.Workflow("app", name)
			if err != nil {
				t.Fatal(err)
			}
			step := doc.Workflows[name].Steps[0]
			if step.Agent.Prompt != "Imported" || step.Timeout != "" {
				t.Fatalf("%+v", step)
			}
		})
	}
}

// Saving a step or prompt over another name checks the workflows that use
// that name, also one that only its accepted version uses.
func TestImportRenamedOverwriteBreaksUser(t *testing.T) {
	const dir = "work/app/.minimill/"
	for _, acceptedOnly := range []bool{false, true} {
		f := newFixtureWith(t, map[string]string{
			".minimill/projects.yaml": "- { path: ~/work/app }\n", "work/app/.git/": "",
			dir + "steps/old.yaml":               "inputs: { a: { type: string } }\nstep: { shell: echo }\n",
			dir + "workflows/user/workflow.yaml": "name: user\nsteps: [{ id: work, step: old, with: { a: hi } }]\n",
		}, fstest.MapFS{"steps/help.yaml": {Data: []byte("step: { shell: new }\n")}})
		if _, err := f.reg.AcceptWorkflow("app", "user"); err != nil {
			t.Fatal(err)
		}
		if acceptedOnly {
			if err := os.Remove(filepath.Join(f.home, dir, "workflows/user/workflow.yaml")); err != nil {
				t.Fatal(err)
			}
		}
		req := contract.ImportRequest{Source: "builtin", Kind: "step", Name: "help", Targets: map[string]string{"step:help": "old"}}
		preview, err := f.reg.Import("app", req, true)
		if err != nil || !slices.Equal(preview.Items[0].Users, []string{"user"}) {
			t.Fatalf("%+v %v", preview, err)
		}
		req.SourceHashes = importHashes(preview)
		req.Overwrite = map[string]string{"step:help": preview.Items[0].ClashHash}
		if _, err := f.reg.Import("app", req, false); err == nil || !strings.Contains(err.Error(), `no input "a"`) {
			t.Fatalf("accepted only: %v: the overwrite broke user: %v", acceptedOnly, err)
		}
	}
}

func TestImportProjectNames(t *testing.T) {
	const citadel = "work/citadel/.minimill/"
	files := map[string]string{
		".minimill/projects.yaml": "- { path: ~/work/citadel, name: My.Citadel }\n- { path: ~/work/acme }\n",
		"work/citadel/.git/":      "", "work/acme/.git/": "",
		"work/acme/.minimill/agents/dev-acme.md":          "---\nname: dev-acme\n---\nAcme\n",
		"work/acme/.minimill/workflows/own/workflow.yaml": "name: own\nsteps: [{ id: work, agent: dev-acme, prompt: hi }]\n",
	}
	f := newFixtureWith(t, files, fstest.MapFS{
		"workflows/fix/workflow.yaml": {Data: []byte("name: fix\nsteps: [{ id: work, agent: dev, prompt_file: shared/help.md }]\n")},
		"agents/dev.md":               {Data: []byte("---\nname: dev\n---\nHi\n")},
		"prompts/help.md":             {Data: []byte("help")},
	})
	if _, err := f.reg.AcceptWorkflow("acme", "own"); err != nil {
		t.Fatal(err)
	}
	project := f.reg.Projects()[0].ID
	targets := func(req contract.ImportRequest, apply bool) string {
		t.Helper()
		req.ProjectNames = true
		preview, err := f.reg.Import(project, req, true)
		if err != nil {
			t.Fatal(err)
		}
		if apply {
			req.SourceHashes = sourceHashes(preview)
			if _, err := f.reg.Import(project, req, false); err != nil {
				t.Fatal(err)
			}
		}
		var out []string
		for _, i := range preview.Items {
			out = append(out, i.Target)
		}
		return strings.Join(out, " ")
	}
	fix := contract.ImportRequest{Source: "builtin", Kind: "workflow", Name: "fix"}
	dev := contract.ImportRequest{Source: "builtin", Kind: "agent", Name: "dev"}
	if got := targets(fix, true); got != "dev-my-citadel help-my-citadel.md fix-my-citadel" {
		t.Errorf("new: %s", got)
	}
	b, err := os.ReadFile(filepath.Join(f.home, citadel, "workflows/fix-my-citadel/workflow.yaml"))
	if err != nil || !strings.Contains(string(b), "name: fix-my-citadel") || !strings.Contains(string(b), "agent: dev-my-citadel") || !strings.Contains(string(b), "shared/help-my-citadel.md") {
		t.Errorf("references: %s %v", b, err)
	}
	// A changed copy is never replaced without asking.
	f.write(t, citadel+"agents/dev-my-citadel.md", "---\nname: dev-my-citadel\n---\nMine\n")
	if got := targets(dev, false); got != "dev-my-citadel-2" {
		t.Errorf("a taken name: %s", got)
	}
	// The source project's suffix makes way for this one's.
	if got := targets(contract.ImportRequest{Source: "acme", Kind: "agent", Name: "dev-acme"}, false); got != "dev-my-citadel-2" {
		t.Errorf("from another project: %s", got)
	}
	// A dependency that's there under its own name is used, not copied.
	plain := dev
	plain.Targets = map[string]string{"agent:dev": "dev"}
	if got := targets(plain, true); got != "dev" {
		t.Errorf("a name you chose: %s", got)
	}
	if got := targets(fix, false); !strings.HasPrefix(got, "dev help-my-citadel.md ") {
		t.Errorf("a dependency already there: %s", got)
	}
	if got := targets(dev, false); got != "dev-my-citadel-2" {
		t.Errorf("the one you import always gets the project's name: %s", got)
	}
}

func TestImportInvalidNames(t *testing.T) {
	f := newFixtureWith(t, map[string]string{
		".minimill/projects.yaml": "- { path: ~/work/app }\n", "work/app/.git/": "",
	}, fstest.MapFS{
		"workflows/fix/workflow.yaml": {Data: []byte("name: fix\nsteps: [{ id: a, agent: dev, prompt_file: shared/help.md }, { id: b, agent: qa, prompt: hi }]\n")},
		"agents/dev.md":               {Data: []byte("---\nname: dev\n---\nHi\n")},
		"agents/qa.md":                {Data: []byte("---\nname: qa\n---\nHi\n")},
		"prompts/help.md":             {Data: []byte("help")},
	})
	const chars = "Use lowercase letters, digits, - and _, starting with a letter"
	for _, c := range []struct {
		targets, want map[string]string
	}{
		{map[string]string{"workflow:fix": "My Fix", "agent:dev": ""}, map[string]string{"workflow:fix": chars, "agent:dev": chars}},
		{map[string]string{"workflow:fix": "1fix", "agent:dev": "../dev"}, map[string]string{"workflow:fix": chars, "agent:dev": chars}},
		{map[string]string{"prompt:help.md": "../help.md"}, map[string]string{"prompt:help.md": "Use a file name, such as help.md"}},
		{map[string]string{"agent:dev": "chief-of-staff"}, map[string]string{"agent:dev": "Minimill uses this name. Choose another."}},
		{map[string]string{"agent:dev": strings.Repeat("a", 101)}, map[string]string{"agent:dev": "Use at most 100 characters"}},
		{map[string]string{"agent:dev": "same", "agent:qa": "same"}, map[string]string{"agent:qa": "Another agent in this import has this name. Choose another."}},
		{map[string]string{"agent:dev": strings.Repeat("a", 100), "prompt:help.md": "My help.md"}, map[string]string{}},
	} {
		_, err := f.reg.Import("app", contract.ImportRequest{Source: "builtin", Kind: "workflow", Name: "fix", Targets: c.targets}, true)
		got := map[string]string{}
		var problems contract.Problems
		if errors.As(err, &problems) {
			for _, p := range problems {
				got[p.Field] = p.Message
			}
		} else if err != nil {
			t.Errorf("%v: %v", c.targets, err)
		}
		if !maps.Equal(got, c.want) {
			t.Errorf("%v: %v", c.targets, got)
		}
	}
}
