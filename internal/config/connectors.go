package config

// Custom connectors: a
// connector's Go source in <project>/.minimill/connectors/<name>/, for that
// project, or in ~/.minimill/connectors/<name>/, for every project. Each
// folder is accepted as a whole, like a workflow's, and only an accepted
// version runs. Building and running them is the composition root's job.

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

// Dir is Minimill's own folder, ~/.minimill.
func (r *Registry) Dir() string { return r.opts.Dir }

// connectorTiers are where custom connectors are found, in order: a
// project's own folder (when p isn't nil), then the global one.
func (r *Registry) connectorTiers(p *contract.Project) []Tier {
	var ts []Tier
	if p != nil {
		own := filepath.Join(string(p.Path), ".minimill")
		ts = append(ts, Tier{Origin: contract.OriginProject, FS: os.DirFS(own), Root: own})
	}
	return append(ts, Tier{Origin: contract.OriginShared, FS: os.DirFS(r.opts.Dir), Root: r.opts.Dir})
}

// connectorIn describes a tier's connector. ok is false if the tier has
// neither a folder nor an accepted version of it.
func (r *Registry) connectorIn(t Tier, name string, idx map[string]acceptedEntry) (contract.CustomConnector, bool, error) {
	u, err := unitFor("connector", name)
	if err != nil {
		return contract.CustomConnector{}, false, err
	}
	cur, err := unitHash(t.FS, u)
	if err != nil {
		return contract.CustomConnector{}, false, err
	}
	e, accepted := idx[key(t.Root, u)]
	if cur == "" && !accepted {
		return contract.CustomConnector{}, false, nil
	}
	c := contract.CustomConnector{
		Name: name, Origin: t.Origin, Path: filepath.Join(t.Root, "connectors", name),
		Current: cur, Accepted: e.Hash,
	}
	if accepted {
		if _, err := os.Stat(r.accepted.copyDir(e.Hash)); err == nil {
			c.AcceptedPath = r.accepted.copyDir(e.Hash)
		}
	}
	switch {
	case !accepted:
		c.State = contract.ChangeNew
	case cur == "":
		c.State = contract.ChangeDeleted
	case cur != e.Hash:
		c.State = contract.ChangeModified
	}
	if cur != "" {
		c.Problems = r.connectorProblems(t, name)
	}
	return c, true, nil
}

// connectorProblems checks a connector's folder as it is now.
func (r *Registry) connectorProblems(t Tier, name string) contract.Problems {
	pos := contract.Position{File: filepath.Join(t.Root, "connectors", name)}
	if !agentName.MatchString(name) {
		return contract.Problems{{Position: pos, Message: fmt.Sprintf("connector %q: use lowercase letters, digits, - and _, starting with a letter", name)}}
	}
	if r.opts.BuiltinConnector != nil && r.opts.BuiltinConnector(name) {
		return contract.Problems{{Position: pos, Message: fmt.Sprintf("a built-in connector is called %s; give this one another name", name)}}
	}
	if _, err := fs.Stat(t.FS, "connectors/"+name+"/go.mod"); err != nil {
		return contract.Problems{{Position: pos, Message: fmt.Sprintf("connector %s has no go.mod: a connector is a Go module, built with go build", name)}}
	}
	return nil
}

// connectorNames lists the connectors a tier has a folder or an accepted
// version of.
func connectorNames(t Tier, idx map[string]acceptedEntry) []string {
	seen := map[string]bool{}
	entries, _ := fs.ReadDir(t.FS, "connectors")
	for _, e := range entries {
		if e.IsDir() {
			seen[e.Name()] = true
		}
	}
	prefix := "connector:" + filepath.Join(t.Root, "connectors") + string(filepath.Separator)
	for k := range idx {
		if n, ok := strings.CutPrefix(k, prefix); ok && !strings.ContainsRune(n, filepath.Separator) {
			seen[n] = true
		}
	}
	names := make([]string, 0, len(seen))
	for n := range seen {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// CustomConnectors lists the custom connectors a project can see: its own,
// then the global ones it has none of. A project's connector that the
// global folder has too says so (AlsoGlobal).
func (r *Registry) CustomConnectors(project string) ([]contract.CustomConnector, error) {
	p, err := r.usableProject(project)
	if err != nil {
		return nil, err
	}
	idx, err := r.accepted.read()
	if err != nil {
		return nil, err
	}
	ts := r.connectorTiers(&p)
	listed := map[string]int{}
	var out []contract.CustomConnector
	for _, t := range ts {
		for _, name := range connectorNames(t, idx) {
			c, ok, err := r.connectorIn(t, name, idx)
			if err != nil || !ok {
				continue
			}
			if i, dup := listed[name]; dup {
				out[i].AlsoGlobal = true
				continue
			}
			listed[name] = len(out)
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// CustomConnector returns the custom connector a scope runs: the project's
// own if scope is a project's folder and it has an accepted version, else
// the global one's. With no accepted version anywhere, it returns the one
// waiting to be accepted, with an empty AcceptedPath. ok is false if no
// folder has the connector. An empty scope looks only in the global folder.
func (r *Registry) CustomConnector(scope contract.RepoPath, name string) (contract.CustomConnector, bool, error) {
	idx, err := r.accepted.read()
	if err != nil {
		return contract.CustomConnector{}, false, err
	}
	var p *contract.Project
	if scope != "" {
		for _, pr := range r.Projects() {
			if pr.Path == scope && pr.Broken == "" {
				p = &pr
				break
			}
		}
	}
	var first *contract.CustomConnector
	for _, t := range r.connectorTiers(p) {
		c, ok, err := r.connectorIn(t, name, idx)
		if err != nil {
			return contract.CustomConnector{}, false, err
		}
		if !ok {
			continue
		}
		if c.AcceptedPath != "" {
			return c, true, nil
		}
		if first == nil {
			first = &c
		}
	}
	if first == nil {
		return contract.CustomConnector{}, false, nil
	}
	return *first, true, nil
}

// projectConnector returns the tier and connector a project shows for a
// name: its own if it has one, else the global one.
func (r *Registry) projectConnector(p contract.Project, name string) (Tier, contract.CustomConnector, error) {
	idx, err := r.accepted.read()
	if err != nil {
		return Tier{}, contract.CustomConnector{}, err
	}
	for _, t := range r.connectorTiers(&p) {
		c, ok, err := r.connectorIn(t, name, idx)
		if err != nil {
			return Tier{}, contract.CustomConnector{}, err
		}
		if ok {
			return t, c, nil
		}
	}
	return Tier{}, contract.CustomConnector{}, fmt.Errorf("project %s has no connector %q in %s or %s: %w",
		p.Name, name, filepath.Join(string(p.Path), ".minimill", "connectors"), filepath.Join(r.opts.Dir, "connectors"), contract.ErrNotFound)
}

// AcceptConnector accepts a custom connector's folder as it is now: the
// project's own if it has one, else the global one. A version with errors
// can't be accepted. It returns the change it accepted.
func (r *Registry) AcceptConnector(project, name string) (contract.Change, error) {
	p, err := r.usableProject(project)
	if err != nil {
		return contract.Change{}, err
	}
	t, c, err := r.projectConnector(p, name)
	if err != nil {
		return contract.Change{}, err
	}
	if c.State == "" {
		return contract.Change{}, fmt.Errorf("connector %s in %s is accepted as it is: %w", name, c.Path, contract.ErrNoChange)
	}
	if errs := c.Problems.Errors(); errs != nil {
		return contract.Change{}, fmt.Errorf("connector %s has problems and can't be accepted:\n%w", name, errs)
	}
	u, _ := unitFor("connector", name)
	if err := r.accepted.accept(t, u, c.Current); err != nil {
		return contract.Change{}, err
	}
	return contract.Change{Kind: "connector", Name: name, Origin: c.Origin, Path: c.Path, State: c.State,
		Current: c.Current, Accepted: c.Accepted, AcceptedPath: c.AcceptedPath, Problems: c.Problems}, nil
}

// ShareConnector copies a project's connector to the global folder, where
// every project can use it, and accepts the copy: sharing is your own
// action. The project keeps
// its copy. The project's connector must be accepted as it is now; a
// global one with the same name is replaced.
func (r *Registry) ShareConnector(project, name string) (contract.CustomConnector, error) {
	p, err := r.usableProject(project)
	if err != nil {
		return contract.CustomConnector{}, err
	}
	idx, err := r.accepted.read()
	if err != nil {
		return contract.CustomConnector{}, err
	}
	own := r.connectorTiers(&p)[0]
	c, ok, err := r.connectorIn(own, name, idx)
	switch {
	case err != nil:
		return contract.CustomConnector{}, err
	case !ok || c.Current == "":
		return contract.CustomConnector{}, fmt.Errorf("project %s has no connector %q of its own to share: %w", p.Name, name, contract.ErrNotFound)
	case c.State != "" || c.AcceptedPath == "":
		return contract.CustomConnector{}, fmt.Errorf("connector %s has changes waiting to be accepted; accept them first (minimill connector accept %s %s): %w", name, p.Name, name, contract.ErrChanged)
	}

	global := r.connectorTiers(nil)[0]
	dst := filepath.Join(global.Root, "connectors", name)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return contract.CustomConnector{}, err
	}
	// Copy the accepted version next to the folder, then swap it in.
	tmp, err := os.MkdirTemp(filepath.Dir(dst), ".share-"+name+"-")
	if err != nil {
		return contract.CustomConnector{}, err
	}
	defer os.RemoveAll(tmp)
	if err := copyTree(c.AcceptedPath, tmp); err != nil {
		return contract.CustomConnector{}, err
	}
	if err := os.RemoveAll(dst); err != nil {
		return contract.CustomConnector{}, err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return contract.CustomConnector{}, err
	}
	u, _ := unitFor("connector", name)
	if err := r.accepted.accept(global, u, c.Accepted); err != nil {
		return contract.CustomConnector{}, err
	}
	if idx, err = r.accepted.read(); err != nil {
		return contract.CustomConnector{}, err
	}
	shared, _, err := r.connectorIn(global, name, idx)
	return shared, err
}

// DeleteConnector deletes the custom connector a project shows for a name:
// its own folder if it has
// one, else the global one, which every project loses. Its accepted entry
// goes too. A global copy of a project's connector stays, and then applies
// to the project. Settings that configure it, and saved tokens, are kept.
// It returns the connector it deleted.
func (r *Registry) DeleteConnector(project, name string) (contract.CustomConnector, error) {
	p, err := r.usableProject(project)
	if err != nil {
		return contract.CustomConnector{}, err
	}
	t, c, err := r.projectConnector(p, name)
	if err != nil {
		return contract.CustomConnector{}, err
	}
	if err := os.RemoveAll(c.Path); err != nil {
		return contract.CustomConnector{}, err
	}
	u, _ := unitFor("connector", name)
	if err := r.accepted.forget(t, u); err != nil {
		return contract.CustomConnector{}, err
	}
	if t.Origin == contract.OriginProject {
		idx, err := r.accepted.read()
		if err != nil {
			return contract.CustomConnector{}, err
		}
		_, c.AlsoGlobal, err = r.connectorIn(r.connectorTiers(nil)[0], name, idx)
		if err != nil {
			return contract.CustomConnector{}, err
		}
	}
	return c, nil
}

// copyTree copies the regular files under src into dst.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
}
