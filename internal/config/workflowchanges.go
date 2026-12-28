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
	"testing/fstest"
	"unicode/utf8"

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
	if strings.HasPrefix(name, "agents/") {
		return h.hidden[name]
	}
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

// changeUnit is the file or folder a change writes.
func changeUnit(c contract.WorkflowChange) unit {
	kind := "workflow"
	if c.Agent {
		kind = "agent"
	}
	u, _ := unitFor(kind, c.Name)
	return u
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
	return r.prepareWithTiers(p, changes, r.liveTiers(p))
}

func (r *Registry) prepareWithTiers(p contract.Project, changes []contract.WorkflowChange, live []Tier) (*changeSet, error) {
	if len(changes) == 0 {
		return nil, errors.New("the change set is empty")
	}
	if len(changes) > maxChanges {
		return nil, fmt.Errorf("a change set touches at most %d workflows", maxChanges)
	}
	// Every workflow Minimill writes has an id.
	changes = slices.Clone(changes)
	for i, c := range changes {
		if c.Edit != nil && !c.Delete {
			t, err := r.writableTier(p, c.Origin)
			if err != nil {
				return nil, err
			}
			old, _ := os.ReadFile(filepath.Join(t.Root, "agents", c.Name+".md"))
			e := *c.Edit
			e.Name = c.Name
			content, err := renderAgent(e, agentPermissions(old))
			if err != nil {
				return nil, err
			}
			changes[i].Agent, changes[i].Edit = true, nil
			changes[i].Files = []contract.WorkflowFile{{Path: "agents/" + c.Name + ".md", Content: string(content)}}
			c = changes[i]
		}
		if !c.Delete && !c.Agent {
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
		key := string(c.Origin) + "/" + changeUnit(c).rel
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
		if c.Agent {
			hidden[t.Origin][changeUnit(c).rel] = true
		} else {
			hidden[t.Origin][c.Name] = true
		}
		switch {
		case c.Delete && len(c.Files) > 0:
			return nil, fmt.Errorf("%s %s: a deletion has no files", changeUnit(c).kind, c.Name)
		case c.Delete:
		case c.Agent:
			if len(c.Files) != 1 {
				return nil, fmt.Errorf("agent %s: a change holds its one file", c.Name)
			}
			if !utf8.ValidString(c.Files[0].Content) || strings.ContainsRune(c.Files[0].Content, 0) {
				return nil, fmt.Errorf("agent %s isn't text", c.Name)
			}
			drafts[t.Origin] = append(drafts[t.Origin], Tier{
				Origin: t.Origin, Root: t.Root,
				FS: fstest.MapFS{changeUnit(c).rel: {Data: []byte(c.Files[0].Content), Mode: 0o644}},
			})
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
	agentUsers := r.agentUsers(contract.Project{}, cs.tiers)
	var out contract.WorkflowCheck
	seen := map[string]bool{}
	add := func(ps contract.Problems) {
		for _, p := range ps {
			if k := p.String(); !seen[k] {
				seen[k] = true
				out.Problems = append(out.Problems, p)
			}
		}
	}
	for _, c := range cs.changes {
		if c.Agent {
			// The agent as it will load, and the workflows that use it.
			if !c.Delete {
				l := newLoader(cs.tiers, r.loadOptions())
				l.agent(c.Name, contract.Position{})
				add(l.problems)
			}
			for _, u := range agentUsers[c.Name] {
				names[u] = true
			}
			if c.Delete && !hasAgent(cs.tiers, c.Name) && len(agentUsers[c.Name]) > 0 {
				return contract.WorkflowCheck{}, &contract.InUseError{Kind: "agent", Name: c.Name, Workflows: agentUsers[c.Name]}
			}
			continue
		}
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
		add(chk.Problems)
	}
	written := map[string][]contract.WorkflowFile{}
	gone := map[string]bool{}
	for _, c := range cs.changes {
		if c.Agent {
			continue
		}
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
		u := changeUnit(c)
		cur, err := unitHash(t.FS, u)
		if err != nil {
			return nil, err
		}
		switch {
		case c.Delete && cur == "":
			return nil, fmt.Errorf("%s %s isn't in %s any more; nothing was changed: %w", u.kind, c.Name, t.Root, contract.ErrChanged)
		case !c.Delete && c.Hash == "" && cur != "":
			return nil, fmt.Errorf("%s %s in %s: %w", u.kind, c.Name, t.Root, contract.ErrExists)
		case c.Hash != cur && (c.Hash != "" || c.Delete):
			return nil, fmt.Errorf("%s %s was changed on disk since; nothing was changed: %w", u.kind, c.Name, contract.ErrChanged)
		}
		applied[i] = contract.AppliedChange{Name: c.Name, Agent: c.Agent, Origin: t.Origin, Existed: cur != ""}
		if cur != "" && c.Agent {
			b, err := fs.ReadFile(t.FS, u.rel)
			if err != nil {
				return nil, err
			}
			applied[i].Before = []contract.WorkflowFile{{Path: u.rel, Content: string(b)}}
		} else if cur != "" {
			if applied[i].Before, _, err = readFolder(t.FS, path.Join("workflows", c.Name)); err != nil {
				return nil, err
			}
		}
	}
	chk, err := r.check(cs, "")
	if err != nil {
		return nil, err
	}
	// Undoing puts back what was there, even a file that didn't load.
	undo := !slices.ContainsFunc(changes, func(c contract.WorkflowChange) bool { return !c.Restore })
	if errs := chk.Problems.Errors(); errs != nil && !undo {
		return nil, errs
	}

	// Write it all; if a write fails, put back what was written.
	for i, c := range changes {
		if err := writeChange(cs.where[i], c, c.Delete, c.Files); err != nil {
			for j := i; j >= 0; j-- {
				a := applied[j]
				if rerr := writeChange(cs.where[j], changes[j], !a.Existed, a.Before); rerr != nil {
					err = fmt.Errorf("%w; and putting back %s failed: %v", err, a.Name, rerr)
				}
			}
			return nil, fmt.Errorf("writing workflow %s: %w", c.Name, err)
		}
	}
	// Written from the GUI: accepted, since you made the change.
	for i, c := range changes {
		t := cs.where[i]
		u := changeUnit(c)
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
func writeChange(t Tier, c contract.WorkflowChange, remove bool, files []contract.WorkflowFile) error {
	if c.Agent {
		file := filepath.Join(t.Root, filepath.FromSlash(changeUnit(c).rel))
		if remove {
			return os.Remove(file)
		}
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return err
		}
		tmp := file + ".tmp"
		if err := os.WriteFile(tmp, []byte(files[0].Content), 0o644); err != nil {
			return err
		}
		return os.Rename(tmp, file)
	}
	dir := filepath.Join(t.Root, "workflows", c.Name)
	if remove {
		return os.RemoveAll(dir)
	}
	return writeFolder(dir, files)
}

// hasAgent says some tier has the agent's file.
func hasAgent(tiers []Tier, name string) bool {
	for _, t := range tiers {
		if _, err := fs.Stat(t.FS, path.Join("agents", name+".md")); err == nil {
			return true
		}
	}
	return false
}
