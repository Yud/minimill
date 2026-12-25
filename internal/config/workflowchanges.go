package config

// Change sets: a workflow with the child
// workflows it creates, changes or deletes, checked as if applied and
// written all or nothing, so the chief of staff can propose a change that
// spans folders and undo it.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

// maxChanges caps the folders one change set touches.
const maxChanges = 20

// hideFS is a tier's files with some workflows' folders gone.
type hideFS struct {
	fs.FS
	hidden map[string]bool
}

func (h hideFS) gone(name string) bool {
	rest, ok := strings.CutPrefix(name, "workflows/")
	if !ok {
		return false
	}
	wf, _, _ := strings.Cut(rest, "/")
	return h.hidden[wf]
}

func (h hideFS) Open(name string) (fs.File, error) {
	if h.gone(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return h.FS.Open(name)
}

func (h hideFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if h.gone(name) {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	}
	entries, err := fs.ReadDir(h.FS, name)
	if err != nil || name != "workflows" {
		return entries, err
	}
	return slices.DeleteFunc(entries, func(e fs.DirEntry) bool { return h.hidden[e.Name()] }), nil
}

func (h hideFS) Stat(name string) (fs.FileInfo, error) {
	if h.gone(name) {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
	}
	return fs.Stat(h.FS, name)
}

func (h hideFS) ReadFile(name string) ([]byte, error) {
	if h.gone(name) {
		return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrNotExist}
	}
	return fs.ReadFile(h.FS, name)
}

// changeSet is a change set ready to check or write.
type changeSet struct {
	changes []contract.WorkflowChange
	// live are the project's tiers as they are now.
	live []Tier
	// where each change is saved: its tier, as on disk.
	where []Tier
	// tiers are the project's as if the set were applied.
	tiers []Tier
}

// prepare validates a change set and lays out the tiers as if it were
// applied: each draft just before its own tier, whose copy it hides, as a
// deletion does.
func (r *Registry) prepare(p contract.Project, changes []contract.WorkflowChange) (*changeSet, error) {
	if len(changes) == 0 {
		return nil, errors.New("the change set is empty")
	}
	if len(changes) > maxChanges {
		return nil, fmt.Errorf("a change set touches at most %d workflows", maxChanges)
	}
	live := r.liveTiers(p)
	// Every workflow Minimill writes has an id.
	changes = slices.Clone(changes)
	for i, c := range changes {
		if !c.Delete {
			changes[i].Files = assignID(live, c.Name, c.Files)
		}
	}
	cs := &changeSet{changes: changes, live: live}
	drafts := map[contract.Origin][]Tier{}
	hidden := map[contract.Origin]map[string]bool{}
	seen := map[string]bool{}
	for _, c := range changes {
		if !agentName.MatchString(c.Name) {
			return nil, fmt.Errorf("workflow %q: use lowercase letters, digits, - and _, starting with a letter", c.Name)
		}
		key := string(c.Origin) + "/" + c.Name
		if seen[key] {
			return nil, fmt.Errorf("workflow %s is in the change set twice", c.Name)
		}
		seen[key] = true
		t, err := r.writableTier(p, c.Origin)
		if err != nil {
			return nil, err
		}
		cs.where = append(cs.where, t)
		if hidden[t.Origin] == nil {
			hidden[t.Origin] = map[string]bool{}
		}
		hidden[t.Origin][c.Name] = true
		switch {
		case c.Delete && len(c.Files) > 0:
			return nil, fmt.Errorf("workflow %s: a deletion has no files", c.Name)
		case c.Delete:
		default:
			d, err := draftTier(c.Name, t.Origin, t.Root, c.Files)
			if err != nil {
				return nil, fmt.Errorf("workflow %s: %w", c.Name, err)
			}
			drafts[t.Origin] = append(drafts[t.Origin], d)
		}
	}
	for _, t := range live {
		cs.tiers = append(cs.tiers, drafts[t.Origin]...)
		if h := hidden[t.Origin]; h != nil {
			t.FS = hideFS{FS: t.FS, hidden: h}
		}
		cs.tiers = append(cs.tiers, t)
	}
	return cs, nil
}

// check checks what the set writes and every workflow that uses what it
// writes or deletes, and that nothing still uses a workflow it deletes.
func (r *Registry) check(cs *changeSet, root string) (contract.WorkflowCheck, error) {
	users := r.workflowUsers(cs.tiers)
	names := map[string]bool{}
	for _, c := range cs.changes {
		if !c.Delete {
			names[c.Name] = true
		}
		for _, u := range users[c.Name] {
			names[u] = true
		}
		if c.Delete && len(tiersWith(cs.tiers, c.Name)) == 0 {
			if u := users[c.Name]; len(u) > 0 {
				return contract.WorkflowCheck{}, &contract.InUseError{Kind: "workflow", Name: c.Name, Workflows: u}
			}
		}
	}
	if root != "" && len(tiersWith(cs.tiers, root)) > 0 {
		names[root] = true
	}
	var out contract.WorkflowCheck
	seen := map[string]bool{}
	sorted := make([]string, 0, len(names))
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)
	for _, n := range sorted {
		chk := checkLoad(cs.tiers, n, r.loadOptions())
		if n == root {
			out.Workflows = chk.Workflows
		}
		for _, p := range chk.Problems {
			if k := p.String(); !seen[k] {
				seen[k] = true
				out.Problems = append(out.Problems, p)
			}
		}
	}
	written := map[string][]contract.WorkflowFile{}
	gone := map[string]bool{}
	for _, c := range cs.changes {
		if c.Delete {
			gone[c.Name] = true
		} else {
			written[c.Name] = c.Files
		}
	}
	out.Problems = append(out.Problems, idClashes(cs.live, written, gone)...)
	if out.Workflows == nil {
		out.Workflows = map[string]*contract.Workflow{}
	}
	return out, nil
}

// CheckWorkflowChanges implements contracts/config.Registry.
func (r *Registry) CheckWorkflowChanges(project, root string, changes []contract.WorkflowChange) (contract.WorkflowCheck, error) {
	p, err := r.usableProject(project)
	if err != nil {
		return contract.WorkflowCheck{}, err
	}
	cs, err := r.prepare(p, changes)
	if err != nil {
		return contract.WorkflowCheck{}, err
	}
	return r.check(cs, root)
}

// ApplyWorkflowChanges implements contracts/config.Registry.
func (r *Registry) ApplyWorkflowChanges(project string, changes []contract.WorkflowChange) ([]contract.AppliedChange, error) {
	p, err := r.usableProject(project)
	if err != nil {
		return nil, err
	}
	cs, err := r.prepare(p, changes)
	if err != nil {
		return nil, err
	}
	changes = cs.changes
	// Every folder is where its change started from.
	applied := make([]contract.AppliedChange, len(changes))
	for i, c := range changes {
		t := cs.where[i]
		u, _ := unitFor("workflow", c.Name)
		cur, err := unitHash(t.FS, u)
		if err != nil {
			return nil, err
		}
		switch {
		case c.Delete && cur == "":
			return nil, fmt.Errorf("workflow %s isn't in %s any more; nothing was changed: %w", c.Name, t.Root, contract.ErrChanged)
		case !c.Delete && c.Hash == "" && cur != "":
			return nil, fmt.Errorf("workflow %s in %s: %w", c.Name, t.Root, contract.ErrExists)
		case c.Hash != cur && (c.Hash != "" || c.Delete):
			return nil, fmt.Errorf("workflow %s was changed on disk since; nothing was changed: %w", c.Name, contract.ErrChanged)
		}
		applied[i] = contract.AppliedChange{Name: c.Name, Origin: t.Origin, Existed: cur != ""}
		if cur != "" {
			if applied[i].Before, _, err = readFolder(t.FS, path.Join("workflows", c.Name)); err != nil {
				return nil, err
			}
		}
	}
	chk, err := r.check(cs, "")
	if err != nil {
		return nil, err
	}
	if errs := chk.Problems.Errors(); errs != nil {
		return nil, errs
	}

	// Write it all; if a write fails, put back what was written.
	for i, c := range changes {
		if err := writeChange(cs.where[i], c.Name, c.Delete, c.Files); err != nil {
			for j := i; j >= 0; j-- {
				a := applied[j]
				if rerr := writeChange(cs.where[j], a.Name, !a.Existed, a.Before); rerr != nil {
					err = fmt.Errorf("%w; and putting back %s failed: %v", err, a.Name, rerr)
				}
			}
			return nil, fmt.Errorf("writing workflow %s: %w", c.Name, err)
		}
	}
	// Written from the GUI: accepted, since you made the change.
	for i, c := range changes {
		t := cs.where[i]
		u, _ := unitFor("workflow", c.Name)
		hash, err := unitHash(t.FS, u)
		if err != nil {
			return nil, err
		}
		if err := r.accepted.accept(t, u, hash); err != nil {
			return nil, err
		}
		applied[i].Hash = hash
	}
	return applied, nil
}

// writeChange makes a workflow's folder hold files, or removes it.
func writeChange(t Tier, name string, remove bool, files []contract.WorkflowFile) error {
	dir := filepath.Join(t.Root, "workflows", name)
	if remove {
		return os.RemoveAll(dir)
	}
	return writeFolder(dir, files)
}
