package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/goccy/go-yaml"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

// ProjectsFile is the path of the projects list.
func (r *Registry) ProjectsFile() string { return filepath.Join(r.opts.Dir, "projects.yaml") }

// Projects returns every project, including broken ones. A projects file
// with problems yields none; Validate reports why.
func (r *Registry) Projects() []contract.Project {
	ps, problems := r.readProjects()
	if len(problems.Errors()) > 0 {
		return nil
	}
	return ps
}

// Project returns a project by its id or, for files and commands written
// by hand, its name. Names can't look like ids, so the two don't clash.
func (r *Registry) Project(ref string) (contract.Project, error) {
	ps, problems := r.readProjects()
	if len(problems.Errors()) > 0 {
		return contract.Project{}, problems
	}
	if p, ok := findProject(ps, ref); ok {
		return p, nil
	}
	return contract.Project{}, fmt.Errorf("project %q isn't in %s: %w", ref, r.ProjectsFile(), contract.ErrNotFound)
}

// findProject finds a project by id or name.
func findProject(ps []contract.Project, ref string) (contract.Project, bool) {
	for _, p := range ps {
		if p.ID == ref || p.Name == ref {
			return p, true
		}
	}
	return contract.Project{}, false
}

func (r *Registry) readProjects() ([]contract.Project, contract.Problems) {
	yf, problems := readYAML(r.ProjectsFile(), r.projects)
	if len(problems) > 0 || yf == nil || yf.doc == nil {
		return nil, problems
	}
	items, base := listItems(yf.doc, "projects")
	raw, _ := json.Marshal(items)
	var list []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Path string `json:"path"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, contract.Problems{{Position: contract.Position{File: yf.path}, Message: err.Error()}}
	}
	names, paths, ids := map[string]int{}, map[string]int{}, map[string]int{}
	out := make([]contract.Project, 0, len(list))
	for i, p := range list {
		idx := fmt.Sprint(i)
		path, err := r.clean(p.Path)
		if err != nil {
			problems = append(problems, contract.Problem{Position: yf.pos(at(base, idx, "path")), Field: fieldPath(at(base, idx, "path")), Message: err.Error()})
			continue
		}
		name := p.Name
		if name == "" {
			name = filepath.Base(path)
		}
		if prev, ok := names[name]; ok {
			problems = append(problems, contract.Problem{Position: yf.pos(at(base, idx)), Field: fieldPath(at(base, idx, "name")),
				Message: fmt.Sprintf("project name %q is already used by entry %d; give one of them a name", name, prev+1)})
			continue
		}
		if prev, ok := paths[path]; ok {
			problems = append(problems, contract.Problem{Position: yf.pos(at(base, idx, "path")), Field: fieldPath(at(base, idx, "path")),
				Message: fmt.Sprintf("%s is already project entry %d", path, prev+1)})
			continue
		}
		id := p.ID
		switch {
		case id == "":
			id = legacyProjectID(name)
		case !projectID.MatchString(id):
			problems = append(problems, contract.Problem{Position: yf.pos(at(base, idx, "id")), Field: fieldPath(at(base, idx, "id")),
				Message: fmt.Sprintf("%q isn't a project id: Minimill writes them, as prj_ and 16 letters or digits", id)})
			continue
		}
		if prev, ok := ids[id]; ok {
			problems = append(problems, contract.Problem{Position: yf.pos(at(base, idx, "id")), Field: fieldPath(at(base, idx, "id")),
				Message: fmt.Sprintf("id %s is already project entry %d", id, prev+1)})
			continue
		}
		names[name], paths[path], ids[id] = i, i, i
		out = append(out, contract.Project{ID: id, Name: name, Path: contract.RepoPath(path), Broken: r.broken(path), Source: yf.pos(at(base, idx))})
	}
	return out, problems
}

// projectName is what a project may be called.
var projectName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// checkProjectName says why name can't be a project's name: it must be
// plain, and not look like an id, since lookups take either.
func checkProjectName(name string) error {
	bad := func(format string, args ...any) error {
		return contract.Problems{{Field: "name", Message: fmt.Sprintf(format, args...)}}
	}
	switch {
	case !projectName.MatchString(name):
		return bad("%q can't be a project's name: use letters, digits, '.', '_' and '-', starting with a letter or digit", name)
	case strings.HasPrefix(name, "prj_"):
		return bad("%q can't be a project's name: names starting with prj_ look like project ids", name)
	}
	return nil
}

// AddProject adds a checkout as a project, named after its folder unless
// name is given. It must be a git checkout that isn't a project yet, under
// a name that isn't taken (ErrExists). The commands its files suggest,
// such as make test, go in its settings.
func (r *Registry) AddProject(name, path string) (contract.Project, error) {
	p, err := r.addProject(name, path)
	if err == nil {
		r.seedCommands(p)
	}
	return p, err
}

func (r *Registry) addProject(name, path string) (contract.Project, error) {
	r.projectsMu.Lock()
	defer r.projectsMu.Unlock()
	clean, err := r.clean(path)
	if err != nil {
		return contract.Project{}, err
	}
	if name == "" {
		name = filepath.Base(clean)
	}
	bad := func(field, format string, args ...any) error {
		return contract.Problems{{Field: field, Message: fmt.Sprintf(format, args...)}}
	}
	if err := checkProjectName(name); err != nil {
		return contract.Project{}, err
	}
	if _, err := os.Stat(clean); errors.Is(err, os.ErrNotExist) {
		return contract.Project{}, bad("path", "%s doesn't exist", clean)
	}
	if why := r.broken(clean); why != "" {
		return contract.Project{}, bad("path", "%s", why)
	}
	list, err := r.rawProjects()
	if err != nil {
		return contract.Project{}, err
	}
	existing, _ := r.readProjects()
	for _, p := range existing {
		if p.Name == name {
			return contract.Project{}, fmt.Errorf("project %s: %w (at %s)", name, contract.ErrExists, p.Path)
		}
		if string(p.Path) == clean {
			return contract.Project{}, fmt.Errorf("%s: %w as project %s", clean, contract.ErrExists, p.Name)
		}
	}
	written := clean
	if rel, err := filepath.Rel(r.opts.Home, clean); err == nil && within(r.opts.Home, clean) {
		written = filepath.ToSlash(filepath.Join("~", rel))
	}
	list = append(list, yaml.MapSlice{{Key: "id", Value: r.idFor(clean, existing)}, {Key: "name", Value: name}, {Key: "path", Value: written}})
	if err := r.writeProjects(list); err != nil {
		return contract.Project{}, err
	}
	return r.Project(name)
}

// RemoveProject stops Minimill working on a project, by id or name. Its
// checkout and its settings are kept, so adding it again restores its
// settings. A project that triggers use can't be removed until they're
// changed.
func (r *Registry) RemoveProject(ref string) error {
	r.projectsMu.Lock()
	defer r.projectsMu.Unlock()
	p, err := r.Project(ref)
	if err != nil {
		return err
	}
	var users []string
	triggers, _ := r.readTriggers()
	for _, b := range triggers {
		if b.Project == p.ID {
			users = append(users, b.Workflow)
		}
	}
	if len(users) > 0 {
		return fmt.Errorf("project %s: %w: triggers in %s start %s on it", p.Name, contract.ErrInUse, r.TriggersFile(), strings.Join(users, ", "))
	}
	list, err := r.rawProjects()
	if err != nil {
		return err
	}
	ps, _ := r.readProjects()
	out := list[:0]
	for i, q := range ps {
		if q.ID != p.ID {
			out = append(out, list[i])
		}
	}
	return r.writeProjects(out)
}

// RenameProject gives a project, by id or name, another name. Its id
// stays, and so does everything keyed on it: settings, runs, triggers.
func (r *Registry) RenameProject(ref, to string) (contract.Project, error) {
	r.projectsMu.Lock()
	defer r.projectsMu.Unlock()
	p, err := r.Project(ref)
	if err != nil {
		return contract.Project{}, err
	}
	if to == p.Name {
		return p, nil
	}
	if err := checkProjectName(to); err != nil {
		return contract.Project{}, err
	}
	// Triggers written with the project's name name it by id first, while
	// the old name still finds it.
	if err := r.TriggersByProjectID(); err != nil {
		return contract.Project{}, err
	}
	list, err := r.rawProjects()
	if err != nil {
		return contract.Project{}, err
	}
	ps, _ := r.readProjects()
	for i, q := range ps {
		switch {
		case q.Name == to:
			return contract.Project{}, fmt.Errorf("project %s: %w (at %s)", to, contract.ErrExists, q.Path)
		case q.ID == p.ID:
			m, ok := list[i].(map[string]any)
			if !ok {
				return contract.Project{}, fmt.Errorf("%s: entry %d isn't a map", r.ProjectsFile(), i+1)
			}
			m["id"], m["name"] = q.ID, to // an entry without an id keeps the one it had
		}
	}
	if err := r.writeProjects(list); err != nil {
		return contract.Project{}, err
	}
	return r.Project(p.ID)
}

// rawProjects reads the projects file as written, entry by entry. It
// refuses a file with problems: fix it first.
func (r *Registry) rawProjects() ([]any, error) {
	yf, problems := readYAML(r.ProjectsFile(), r.projects)
	if errs := problems.Errors(); errs != nil {
		return nil, errs
	}
	if yf == nil || yf.doc == nil {
		return nil, nil
	}
	items, _ := listItems(yf.doc, "projects")
	list, _ := plainJSON(items).([]any)
	if ps, _ := r.readProjects(); len(ps) != len(list) {
		return nil, fmt.Errorf("%s has entries Minimill can't read; fix them first", r.ProjectsFile())
	}
	return list, nil
}

func (r *Registry) writeProjects(list []any) error {
	if list == nil {
		list = []any{}
	}
	// An entry written before projects had ids gets the one it was read
	// with, so its files stay where they are.
	for _, e := range list {
		m, ok := e.(map[string]any)
		if !ok || m["id"] != nil {
			continue
		}
		name, _ := m["name"].(string)
		if name == "" {
			path, _ := m["path"].(string)
			name = filepath.Base(path)
		}
		m["id"] = legacyProjectID(name)
	}
	b, err := yaml.Marshal(yaml.MapSlice{{Key: "version", Value: formatVersion}, {Key: "projects", Value: list}})
	if err != nil {
		return err
	}
	b = append([]byte("# Written by Minimill.\n"), b...)
	if err := os.MkdirAll(r.opts.Dir, 0o700); err != nil {
		return err
	}
	tmp := r.ProjectsFile() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, r.ProjectsFile())
}
