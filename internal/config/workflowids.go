package config

// Workflow ids and renames. A workflow's id is
// its identity: Minimill's own records (the chief of staff's
// conversations) key on it, so renaming a workflow changes nothing but its
// name. uses: steps refer to names, for people reading the files; a rename
// rewrites them.

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

var (
	idLine      = regexp.MustCompile(`(?m)^id:[ \t]*["']?([^"'\s#]*)["']?[ \t]*(#.*)?$`)
	nameLine    = regexp.MustCompile(`(?m)^name:.*$`)
	versionLine = regexp.MustCompile(`(?m)^version:`)
)

const idAlphabet = "abcdefghijklmnopqrstuvwxyz234567"

// newWorkflowID returns a fresh id: wf_ and 16 random characters.
func newWorkflowID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = idAlphabet[int(b[i])%len(idAlphabet)]
	}
	return "wf_" + string(b)
}

// fileID is the id in a workflow.yaml's text, or "".
func fileID(yaml string) string {
	if m := idLine.FindStringSubmatch(yaml); m != nil {
		return m[1]
	}
	return ""
}

// filesID is the id in a folder's workflow.yaml, or "".
func filesID(files []contract.WorkflowFile) string {
	for _, f := range files {
		if f.Path == "workflow.yaml" {
			return fileID(f.Content)
		}
	}
	return ""
}

// withID returns files with id in workflow.yaml, after its name: line,
// unless it has one.
func withID(files []contract.WorkflowFile, id string) []contract.WorkflowFile {
	out := make([]contract.WorkflowFile, len(files))
	copy(out, files)
	for i, f := range out {
		if f.Path != "workflow.yaml" || fileID(f.Content) != "" {
			continue
		}
		if loc := nameLine.FindStringIndex(f.Content); loc != nil {
			out[i].Content = f.Content[:loc[1]] + "\nid: " + id + f.Content[loc[1]:]
		} else {
			out[i].Content = "id: " + id + "\n" + f.Content
		}
	}
	return out
}

// currentID is the id of the workflow called name as the project sees it
// (the first tier holding it), or "".
func currentID(tiers []Tier, name string) string {
	for _, t := range tiersWith(tiers, name) {
		if b, err := fs.ReadFile(t.FS, path.Join("workflows", name, "workflow.yaml")); err == nil {
			return fileID(string(b))
		}
	}
	return ""
}

// assignID gives a folder about to be written an id, unless it has one:
// the one the workflow of that name has now (a customized built-in keeps
// the built-in's), or a new one.
func assignID(tiers []Tier, name string, files []contract.WorkflowFile) []contract.WorkflowFile {
	if filesID(files) == "" {
		id := currentID(tiers, name)
		if id == "" {
			id = newWorkflowID()
		}
		files = withID(files, id)
	}
	return withVersion(files)
}

// withVersion returns files with the format version in workflow.yaml,
// unless it has one.
func withVersion(files []contract.WorkflowFile) []contract.WorkflowFile {
	out := slices.Clone(files)
	for i, f := range out {
		if f.Path == "workflow.yaml" && !versionLine.MatchString(f.Content) {
			out[i].Content = fmt.Sprintf("version: %d\n", formatVersion) + f.Content
		}
	}
	return out
}

// idClashes says which workflows would share an id if written were
// written and gone deleted: ids are unique across a project's workflows.
func idClashes(tiers []Tier, written map[string][]contract.WorkflowFile, gone map[string]bool) contract.Problems {
	owner := map[string][]string{}
	seen := map[string]bool{}
	for name, files := range written {
		seen[name] = true
		if id := filesID(files); id != "" {
			owner[id] = append(owner[id], name)
		}
	}
	for _, t := range tiers {
		entries, _ := fs.ReadDir(t.FS, "workflows")
		for _, e := range entries {
			name := e.Name()
			if !e.IsDir() || seen[name] || gone[name] {
				continue
			}
			seen[name] = true // the first tier holding it is the one used
			if id := currentID([]Tier{t}, name); id != "" {
				owner[id] = append(owner[id], name)
			}
		}
	}
	var ps contract.Problems
	for id, names := range owner {
		if len(names) < 2 {
			continue
		}
		sort.Strings(names)
		for _, n := range names {
			if _, mine := written[n]; mine {
				others := strings.Join(slices.DeleteFunc(slices.Clone(names), func(x string) bool { return x == n }), ", ")
				ps = append(ps, contract.Problem{Field: "id", Message: fmt.Sprintf("workflow %s: id %s is also the id of %s; leave id out of a new or copied workflow, and Minimill gives it its own", n, id, others)})
			}
		}
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].Message < ps[j].Message })
	return ps
}

// usesName matches a uses: step, or a route case's run:, naming a
// workflow: group 1 is what comes before the name, group 2 after.
func usesName(name string) *regexp.Regexp {
	q := regexp.QuoteMeta(name)
	return regexp.MustCompile(`(\b(?:uses|run):[ \t]*["']?)` + q + `(["']?[ \t]*(?:[,}#\n]|$))`)
}

// RenameWorkflow implements contracts/config.Registry.
func (r *Registry) RenameWorkflow(project, name, to, hash string) (contract.WorkflowDoc, error) {
	p, err := r.usableProject(project)
	if err != nil {
		return contract.WorkflowDoc{}, err
	}
	if to == name {
		return contract.WorkflowDoc{}, errors.New("that's its name already")
	}
	tiers := r.liveTiers(p)
	in := tiersWith(tiers, name)
	if len(in) == 0 {
		return contract.WorkflowDoc{}, fmt.Errorf("workflow %s: %w", name, contract.ErrNotFound)
	}
	t := in[0]
	if t.Origin == contract.OriginBuiltin {
		return contract.WorkflowDoc{}, fmt.Errorf("workflow %s is built in, so it can't be renamed; duplicate it instead", name)
	}
	if len(tiersWith(tiers, to)) > 0 {
		return contract.WorkflowDoc{}, fmt.Errorf("workflow %s: %w", to, contract.ErrExists)
	}
	dir := path.Join("workflows", name)
	files, other, err := readFolder(t.FS, dir)
	if err != nil {
		return contract.WorkflowDoc{}, err
	}
	if len(other) > 0 {
		return contract.WorkflowDoc{}, fmt.Errorf("its folder has files that aren't text (%s), which Minimill doesn't move: rename the folder yourself", strings.Join(other, ", "))
	}
	// It keeps its id; one without gets one now.
	files = assignID(tiers, name, files)
	for i, f := range files {
		if f.Path == "workflow.yaml" {
			files[i].Content = nameLine.ReplaceAllLiteralString(f.Content, "name: "+to)
		}
	}
	changes := []contract.WorkflowChange{
		{Name: to, Origin: t.Origin, Files: files},
		{Name: name, Origin: t.Origin, Delete: true, Hash: hash},
	}
	// Workflows that use it now use the new name, unless another copy of
	// it (a built-in it overrides) keeps the old name: they use that one.
	if len(in) == 1 {
		re := usesName(name)
		for _, u := range r.workflowUsers(tiers)[name] {
			if u == name {
				continue
			}
			ut := tiersWith(tiers, u)[0]
			if ut.Origin == contract.OriginBuiltin {
				return contract.WorkflowDoc{}, fmt.Errorf("the built-in workflow %s uses %s, and can't be changed to use another name", u, name)
			}
			uf, uother, err := readFolder(ut.FS, path.Join("workflows", u))
			if err != nil {
				return contract.WorkflowDoc{}, err
			}
			_ = uother // kept: writing a folder keeps files that aren't text
			uu, _ := unitFor("workflow", u)
			uh, err := unitHash(ut.FS, uu)
			if err != nil {
				return contract.WorkflowDoc{}, err
			}
			for i, f := range uf {
				if f.Path == "workflow.yaml" {
					uf[i].Content = re.ReplaceAllString(f.Content, "${1}"+to+"${2}")
				}
			}
			changes = append(changes, contract.WorkflowChange{Name: u, Origin: ut.Origin, Files: uf, Hash: uh})
		}
	}
	if _, err := r.ApplyWorkflowChanges(project, changes); err != nil {
		return contract.WorkflowDoc{}, err
	}
	return r.Workflow(project, to)
}
