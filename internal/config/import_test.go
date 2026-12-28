package config_test

import (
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

func TestImportProject(t *testing.T) {
	files := maps.Clone(runFiles)
	files[".minimill/projects.yaml"] += "- { path: ~/work/app }\n"
	files["work/app/.git/"] = ""
	files[".minimill/projects/backend.yaml"] = "workflows: { fix: { vars: { rounds: 8 } } }\nagents: { dev: { model: other } }\n"
	f := accepted(t, files, "fix")
	if err := os.WriteFile(filepath.Join(f.home, "work/a/backend/.minimill/workflows/fix/workflow.yaml"), []byte("unaccepted"), 0o644); err != nil {
		t.Fatal(err)
	}
	req := contract.ImportRequest{Source: "backend", Kind: "workflow", Name: "fix"}
	preview, err := f.reg.Import("app", req, true)
	if err != nil || len(preview.Items) != 3 || !slices.Equal(preview.Vars["fix"], []string{"rounds"}) || !slices.Equal(preview.AgentOverrides, []string{"dev"}) {
		t.Fatalf("%+v %v", preview, err)
	}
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
