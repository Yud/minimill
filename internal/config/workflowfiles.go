package config

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing/fstest"
	"unicode/utf8"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

// Workflow editing: a workflow's folder is read,
// checked as a draft, and saved as a whole, the way agents are.

const (
	maxWorkflowFiles = 200
	workflowFile     = "workflow.yaml"
)

// Workflow implements contracts/config.Registry.
func (r *Registry) Workflow(project, name string) (contract.WorkflowDoc, error) {
	p, err := r.usableProject(project)
	if err != nil {
		return contract.WorkflowDoc{}, err
	}
	tiers := r.liveTiers(p)
	in := tiersWith(tiers, name)
	if len(in) == 0 || !agentName.MatchString(name) {
		return contract.WorkflowDoc{}, fmt.Errorf("workflow %s: %w", name, contract.ErrNotFound)
	}
	return r.workflowDoc(tiers, in, name)
}

// tiersWith returns the tiers that have a workflow, in lookup order.
func tiersWith(tiers []Tier, name string) []Tier {
	var in []Tier
	for _, t := range tiers {
		if _, err := fs.Stat(t.FS, path.Join("workflows", name, workflowFile)); err == nil {
			in = append(in, t)
		}
	}
	return in
}

// workflowDoc reads the workflow in in[0], checked with tiers as they are.
func (r *Registry) workflowDoc(tiers, in []Tier, name string) (contract.WorkflowDoc, error) {
	t := in[0]
	dir := path.Join("workflows", name)
	files, other, err := readFolder(t.FS, dir)
	if err != nil {
		return contract.WorkflowDoc{}, err
	}
	hash, err := hashDir(t.FS, dir)
	if err != nil {
		return contract.WorkflowDoc{}, err
	}
	doc := contract.WorkflowDoc{
		Name:   name,
		ID:     filesID(files),
		Source: contract.Source{Origin: t.Origin, Path: folderPath(t, name)},
		Hash:   hash,
		Files:  files,
		Other:  other,
		UsedBy: r.workflowUsers(tiers)[name],
	}
	if doc.UsedBy == nil {
		doc.UsedBy = []string{}
	}
	if len(in) > 1 {
		doc.Overrides = &contract.Source{Origin: in[1].Origin, Path: folderPath(in[1], name)}
	}
	// Checked from its own tier first, so a copy hidden by another (yours
	// under the project's) is checked as itself.
	doc.WorkflowCheck = checkLoad(append([]Tier{t}, tiers...), name, r.loadOptions())
	return doc, nil
}

func folderPath(t Tier, name string) string {
	if t.Origin == contract.OriginBuiltin {
		return path.Join(t.Root, "workflows", name)
	}
	return filepath.Join(t.Root, "workflows", name)
}

// readFolder reads a workflow's folder: its text files, workflow.yaml
// first then by path, and the paths of the others.
func readFolder(fsys fs.FS, dir string) ([]contract.WorkflowFile, []string, error) {
	var files []contract.WorkflowFile
	var other []string
	err := fs.WalkDir(fsys, dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel := strings.TrimPrefix(p, dir+"/")
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		if isText(b) {
			files = append(files, contract.WorkflowFile{Path: rel, Content: string(b)})
		} else {
			other = append(other, rel)
		}
		return nil
	})
	sort.SliceStable(files, func(i, j int) bool {
		if (files[i].Path == workflowFile) != (files[j].Path == workflowFile) {
			return files[i].Path == workflowFile
		}
		return files[i].Path < files[j].Path
	})
	return files, other, err
}

func isText(b []byte) bool { return utf8.Valid(b) && !bytes.ContainsRune(b, 0) }

// checkLoad loads a workflow and its children, keeping what parses even
// when there are errors.
func checkLoad(tiers []Tier, name string, opts LoadOptions) contract.WorkflowCheck {
	l := newLoader(tiers, opts)
	l.set.Root = name
	if l.problems.Errors() == nil {
		l.workflow(name, nil, contract.Position{})
		l.markPreparation()
		l.agents(l.set) // reports agents that are missing or have problems
	}
	return contract.WorkflowCheck{Workflows: l.set.Workflows, Problems: l.problems}
}

// draftTier holds a draft of a workflow's folder, looked up before every
// other tier, with the root of the folder it would be saved in.
func draftTier(name string, origin contract.Origin, root string, files []contract.WorkflowFile) (Tier, error) {
	if !agentName.MatchString(name) {
		return Tier{}, contract.Problems{{Field: "name", Message: "use lowercase letters, digits, - and _, starting with a letter"}}
	}
	if len(files) > maxWorkflowFiles {
		return Tier{}, contract.Problems{{Field: "files", Message: fmt.Sprintf("a workflow's folder holds at most %d files", maxWorkflowFiles)}}
	}
	m := fstest.MapFS{}
	var ps contract.Problems
	seen := map[string]bool{}
	for _, f := range files {
		switch {
		case !fs.ValidPath(f.Path) || f.Path == "." || path.Clean(f.Path) != f.Path:
			ps = append(ps, contract.Problem{Field: "files", Message: fmt.Sprintf("%q isn't a relative path inside the workflow's folder", f.Path)})
		case seen[f.Path]:
			ps = append(ps, contract.Problem{Field: "files", Message: fmt.Sprintf("%s is listed twice", f.Path)})
		case slices.ContainsFunc(files, func(o contract.WorkflowFile) bool { return strings.HasPrefix(o.Path, f.Path+"/") }):
			ps = append(ps, contract.Problem{Field: "files", Message: fmt.Sprintf("%s is both a file and a folder", f.Path)})
		case !utf8.ValidString(f.Content) || strings.ContainsRune(f.Content, 0):
			ps = append(ps, contract.Problem{Field: "files", Message: fmt.Sprintf("%s isn't text", f.Path)})
		}
		seen[f.Path] = true
		m[path.Join("workflows", name, f.Path)] = &fstest.MapFile{Data: []byte(f.Content), Mode: 0o644}
	}
	if !seen[workflowFile] {
		ps = append(ps, contract.Problem{Field: "files", Message: "a workflow's folder needs a workflow.yaml"})
	}
	if ps != nil {
		return Tier{}, ps
	}
	return Tier{Origin: origin, FS: m, Root: root}, nil
}

// CheckWorkflow implements contracts/config.Registry.
func (r *Registry) CheckWorkflow(project, name string, e contract.WorkflowEdit) (contract.WorkflowCheck, error) {
	p, err := r.usableProject(project)
	if err != nil {
		return contract.WorkflowCheck{}, err
	}
	tiers := r.liveTiers(p)
	t := tiers[0] // the project's folder, for a new workflow
	switch {
	case e.Origin != "":
		i := slices.IndexFunc(tiers, func(t Tier) bool { return t.Origin == e.Origin })
		if i < 0 {
			return contract.WorkflowCheck{}, fmt.Errorf("no place %q: project, shared or builtin", e.Origin)
		}
		t = tiers[i]
	default:
		if in := tiersWith(tiers, name); len(in) > 0 {
			t = in[0]
		}
	}
	draft, err := draftTier(name, t.Origin, t.Root, e.Files)
	if err != nil {
		return contract.WorkflowCheck{}, err
	}
	return checkLoad(append([]Tier{draft}, tiers...), name, r.loadOptions()), nil
}

// SaveWorkflow implements contracts/config.Registry.
func (r *Registry) SaveWorkflow(project, name string, e contract.WorkflowEdit) (contract.WorkflowDoc, error) {
	p, err := r.usableProject(project)
	if err != nil {
		return contract.WorkflowDoc{}, err
	}
	t, err := r.writableTier(p, e.Origin)
	if err != nil {
		return contract.WorkflowDoc{}, err
	}
	tiers := r.liveTiers(p)
	// Every workflow Minimill writes has an id.
	e.Files = assignID(tiers, name, e.Files)
	draft, err := draftTier(name, t.Origin, t.Root, e.Files)
	if err != nil {
		return contract.WorkflowDoc{}, err
	}
	u, _ := unitFor("workflow", name)
	cur, err := unitHash(t.FS, u)
	if err != nil {
		return contract.WorkflowDoc{}, err
	}
	switch {
	case e.Hash == "" && cur != "":
		return contract.WorkflowDoc{}, fmt.Errorf("workflow %s in %s: %w", name, t.Root, contract.ErrExists)
	case e.Hash != "" && cur != e.Hash:
		return contract.WorkflowDoc{}, fmt.Errorf("workflow %s was changed on disk since you opened it; nothing was saved: %w", name, contract.ErrChanged)
	}
	drafted := append([]Tier{draft}, tiers...)
	chk := checkLoad(drafted, name, r.loadOptions())
	chk.Problems = append(chk.Problems, idClashes(tiers, map[string][]contract.WorkflowFile{name: e.Files}, nil)...)
	chk.Problems = append(chk.Problems, r.parentProblems(drafted, name)...)
	if errs := chk.Problems.Errors(); errs != nil {
		return contract.WorkflowDoc{}, errs
	}
	dir := filepath.Join(t.Root, "workflows", name)
	if err := writeFolder(dir, e.Files); err != nil {
		return contract.WorkflowDoc{}, err
	}
	// Saved from the GUI: accepted, since you made the edit.
	hash, err := unitHash(t.FS, u)
	if err != nil {
		return contract.WorkflowDoc{}, err
	}
	if err := r.accepted.accept(t, u, hash); err != nil {
		return contract.WorkflowDoc{}, err
	}
	in := tiersWith(tiers, name)
	i := slices.IndexFunc(in, func(x Tier) bool { return x.Root == t.Root })
	if i < 0 {
		return contract.WorkflowDoc{}, fmt.Errorf("workflow %s was saved in %s but isn't found there", name, dir)
	}
	return r.workflowDoc(tiers, in[i:], name)
}

// parentProblems checks every workflow that uses name, with name as tiers
// have it: a change to a child that breaks a parent (an outcome its route
// step ends on, an input it fills) is refused when the child is saved.
// Each error says which
// parent it breaks.
func (r *Registry) parentProblems(tiers []Tier, name string) contract.Problems {
	var out contract.Problems
	for _, u := range r.workflowUsers(tiers)[name] {
		if u == name {
			continue
		}
		for _, p := range checkLoad(tiers, u, r.loadOptions()).Problems.Errors() {
			if p.Position.File != "" && !strings.Contains(p.Position.File, "/workflows/"+u+"/") {
				continue // a problem in another file: the child's own, reported above
			}
			p.Message = fmt.Sprintf("this change breaks workflow %s, which uses %s: %s", u, name, p.Message)
			out = append(out, p)
		}
	}
	return out
}

// writeFolder makes dir hold files: each written through a temporary file,
// then text files that aren't listed removed, and folders left empty.
// Files that aren't text are kept.
func writeFolder(dir string, files []contract.WorkflowFile) error {
	keep := map[string]bool{}
	for _, f := range files {
		keep[f.Path] = true
		target := filepath.Join(dir, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if old, err := os.ReadFile(target); err == nil && string(old) == f.Content {
			continue
		}
		tmp := target + ".tmp"
		if err := os.WriteFile(tmp, []byte(f.Content), 0o644); err != nil {
			return err
		}
		if err := os.Rename(tmp, target); err != nil {
			return err
		}
	}
	var dirs []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel != "." {
				dirs = append(dirs, p)
			}
			return nil
		}
		if keep[rel] {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if isText(b) {
			return os.Remove(p)
		}
		return nil
	})
	if err != nil {
		return err
	}
	// Deepest first; a folder that still holds files stays.
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Remove(dirs[i])
	}
	return nil
}

// DeleteWorkflow implements contracts/config.Registry.
func (r *Registry) DeleteWorkflow(project string, origin contract.Origin, name, hash string) error {
	p, err := r.usableProject(project)
	if err != nil {
		return err
	}
	t, err := r.writableTier(p, origin)
	if err != nil {
		return err
	}
	if !agentName.MatchString(name) {
		return fmt.Errorf("workflow %q: not a workflow name", name)
	}
	u, _ := unitFor("workflow", name)
	cur, err := unitHash(t.FS, u)
	if err != nil {
		return err
	}
	switch {
	case cur == "":
		return fmt.Errorf("workflow %s isn't in %s: %w", name, t.Root, contract.ErrChanged)
	case cur != hash:
		return fmt.Errorf("workflow %s was changed on disk since you looked at it; nothing was deleted: %w", name, contract.ErrChanged)
	}
	tiers := r.liveTiers(p)
	// Workflows lose it only if no other copy is left (a copy of a
	// built-in can go: the built-in takes over).
	if len(tiersWith(tiers, name)) < 2 {
		users := slices.DeleteFunc(r.workflowUsers(tiers)[name], func(w string) bool { return w == name })
		if len(users) > 0 {
			return &contract.InUseError{Kind: "workflow", Name: name, Workflows: users}
		}
	}
	if err := os.RemoveAll(filepath.Join(t.Root, "workflows", name)); err != nil {
		return err
	}
	return r.accepted.accept(t, u, "")
}

// workflowUsers maps each workflow to the workflows whose steps use it (a
// uses step, or a route step's case), as the files are now.
func (r *Registry) workflowUsers(tiers []Tier) map[string][]string {
	return r.stepUsers(tiers, childWorkflows)
}

// childWorkflows names the workflows a step runs as children.
func childWorkflows(s *contract.Step) []string {
	switch {
	case s.Uses != nil:
		return []string{s.Uses.Workflow}
	case s.Route != nil:
		var out []string
		for _, c := range s.Route.On {
			out = append(out, c.Run)
		}
		return out
	}
	return nil
}

// stepUsers maps what each step names (by of) to the workflows with such a
// step among their own, as the files are now.
func (r *Registry) stepUsers(tiers []Tier, of func(*contract.Step) []string) map[string][]string {
	seen := map[string]bool{}
	var workflows []string
	for _, t := range tiers {
		entries, err := fs.ReadDir(t.FS, "workflows")
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() && !seen[e.Name()] {
				seen[e.Name()] = true
				workflows = append(workflows, e.Name())
			}
		}
	}
	sort.Strings(workflows)
	used := map[string][]string{}
	for _, wf := range workflows {
		l := newLoader(tiers, r.loadOptions())
		l.workflow(wf, nil, contract.Position{})
		// Only this workflow's own steps: a child workflow lists its own.
		w := l.set.Workflows[wf]
		if w == nil {
			continue
		}
		names := map[string]bool{}
		visit := func(s *contract.Step) {
			if s == nil {
				return
			}
			for _, n := range of(s) {
				if n != "" {
					names[n] = true
				}
			}
		}
		for i := range w.Steps {
			visit(&w.Steps[i])
			for j := range w.Steps[i].Branch {
				visit(w.Steps[i].Branch[j].Step)
			}
		}
		for n := range names {
			used[n] = append(used[n], wf)
		}
	}
	return used
}
