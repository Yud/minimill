// Package config loads Minimill's configuration: your
// settings (~/.minimill/config.yaml), folder configs (.minimill.yaml),
// project settings (~/.minimill/projects/<project>.yaml) and triggers
// (~/.minimill/triggers.yaml). It implements
// contracts/config.Registry.
//
// Files are read on every call, so an edit takes effect at once. They are
// small; watching comes with the daemon.
package config

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"embed"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/Yud/minimill/internal/contracts/base"
	contract "github.com/Yud/minimill/internal/contracts/config"
)

// FolderConfigName is the name of a folder config file.
const FolderConfigName = ".minimill.yaml"

//go:embed schemas/*.json
var schemaFS embed.FS

// Schemas returns the published JSON Schemas, keyed by file name.
func Schemas() map[string][]byte {
	out := map[string][]byte{}
	entries, _ := schemaFS.ReadDir("schemas")
	for _, e := range entries {
		b, _ := schemaFS.ReadFile("schemas/" + e.Name())
		out[e.Name()] = b
	}
	return out
}

// Options configure a Registry.
type Options struct {
	// Version is the Minimill release recorded on imported files.
	Version string
	// Home is your home folder. Default: os.UserHomeDir.
	Home string
	// Dir is Minimill's own folder. Default: Home/.minimill.
	Dir string
	// CanonicalRef checks a credential reference and returns its canonical
	// spelling, so the same secret can't be declared in two unrelated
	// folders under two spellings. The composition root passes
	// secrets.Canonical. Default: references are compared as written.
	CanonicalRef func(ref string) (string, error)
	// IsRepo reports whether a folder is a git checkout. Default: it has a
	// .git entry.
	IsRepo func(path string) bool
	// Builtin holds the workflows, shared steps, agents and prompts shipped
	// with the binary, laid out like ~/.minimill. Default: none.
	Builtin fs.FS
	// Actions looks up a connector action by name: whether it has effects
	// outside the laptop, and whether it exists. The composition root
	// passes one built from the connector manifests. Default: connector
	// actions aren't checked.
	Actions func(name string) (outward, ok bool)
	// Events looks up an event type: a connector's own or an interface's,
	// and its payload schema, for route steps and triggers. Default:
	// events aren't checked.
	Events func(name string) (payload json.RawMessage, ok bool)
	// AgentTools reports whether a connector tool an agent or agent step
	// names exists: <connector>.<read> or <interface>.<read>. Default:
	// tools aren't checked.
	AgentTools func(name string) bool
	// TicketSchema gives a connector's tracker.ticket.get output schema,
	// by connector name; ok is false if it isn't a tracker. Saving a
	// project's base_from_ticket checks its field against it. Default:
	// the field isn't checked.
	TicketSchema func(connector string) (schema json.RawMessage, ok bool)
	// BuiltinConnector reports whether a built-in connector has a name; a
	// custom connector can't take it. Default: no name is taken.
	BuiltinConnector func(name string) bool
	// Changelog is the format changelog (YAML): the breaking changes to
	// each kind of file, quoted when an old file doesn't load. Default:
	// none.
	Changelog []byte
}

// Registry implements contracts/config.Registry.
type Registry struct {
	importsMu sync.Mutex
	// StrictUnavailable is set at startup when the daemon has no sandbox.
	StrictUnavailable string
	opts              Options
	folder            *jsonschema.Schema
	triggers          *jsonschema.Schema
	projects          *jsonschema.Schema
	accepted          *acceptedStore
	// projectsMu serializes changes to the projects file.
	projectsMu sync.Mutex
	// triggersMu serializes changes to the triggers file.
	triggersMu sync.Mutex
}

var _ contract.Registry = (*Registry)(nil)

// New returns a Registry.
func New(opts Options) (*Registry, error) {
	if opts.Home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("finding your home folder: %w", err)
		}
		opts.Home = h
	}
	opts.Home = filepath.Clean(opts.Home)
	if opts.Dir == "" {
		opts.Dir = filepath.Join(opts.Home, ".minimill")
	}
	changes, cerr := parseChangelog(opts.Changelog)
	if cerr != nil {
		return nil, cerr
	}
	changelog.Store(&changes)
	if opts.CanonicalRef == nil {
		opts.CanonicalRef = func(ref string) (string, error) { return ref, nil }
	}
	if opts.IsRepo == nil {
		opts.IsRepo = func(path string) bool {
			_, err := os.Stat(filepath.Join(path, ".git"))
			return err == nil
		}
	}
	c := jsonschema.NewCompiler()
	for name, b := range Schemas() {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
		if err != nil {
			return nil, fmt.Errorf("schema %s: %w", name, err)
		}
		if err := c.AddResource(schemaURL(name), doc); err != nil {
			return nil, fmt.Errorf("schema %s: %w", name, err)
		}
	}
	r := &Registry{opts: opts, accepted: &acceptedStore{dir: opts.Dir}}
	var err error
	if r.folder, err = c.Compile(schemaURL("folder_config.json")); err != nil {
		return nil, err
	}
	if r.triggers, err = c.Compile(schemaURL("triggers.json")); err != nil {
		return nil, err
	}
	if r.projects, err = c.Compile(schemaURL("projects.json")); err != nil {
		return nil, err
	}
	if err := r.moveBindings(); err != nil {
		return nil, err
	}
	return r, nil
}

// moveBindings renames the triggers file of older versions, bindings.yaml,
// to triggers.yaml, once. If both exist, triggers.yaml wins and
// bindings.yaml is left for you to look at.
func (r *Registry) moveBindings() error {
	old := filepath.Join(r.opts.Dir, "bindings.yaml")
	if _, err := os.Stat(old); err != nil {
		return nil
	}
	if _, err := os.Stat(r.TriggersFile()); err == nil {
		return nil
	}
	if err := os.Rename(old, r.TriggersFile()); err != nil {
		return fmt.Errorf("moving %s to %s: %w", old, r.TriggersFile(), err)
	}
	return nil
}

func schemaURL(name string) string { return "https://github.com/Yud/minimill/schemas/" + name }

// SettingsFile is the path of your settings.
func (r *Registry) SettingsFile() string { return filepath.Join(r.opts.Dir, "config.yaml") }

// TriggersFile is the path of the triggers.
func (r *Registry) TriggersFile() string { return filepath.Join(r.opts.Dir, "triggers.yaml") }

// configFile is one loaded config file and the scope it declares things for.
type configFile struct {
	*yamlFile
	scope base.Scope
	// project marks a project's settings file.
	project bool
}

// chain lists the config files that apply to path, outermost first: your
// settings, then a .minimill.yaml in each folder from your home folder down
// to path. A path outside your home folder gets only its own folder's file,
// so a shared folder such as /tmp can't configure it. base.Everywhere gets
// only your settings.
func (r *Registry) chain(path string) []string {
	files := []string{r.SettingsFile()}
	if path == string(base.Everywhere) {
		return files
	}
	var folders []string
	for p := path; ; p = filepath.Dir(p) {
		folders = append(folders, p)
		if p == r.opts.Home || !within(r.opts.Home, p) || p == filepath.Dir(p) {
			break
		}
	}
	if !within(r.opts.Home, path) {
		folders = folders[:1]
	}
	slices.Reverse(folders)
	for _, f := range folders {
		files = append(files, filepath.Join(f, FolderConfigName))
	}
	return files
}

func within(outer, inner string) bool {
	return inner == outer || strings.HasPrefix(inner, outer+string(filepath.Separator))
}

// load reads the config files that apply to path. It returns every problem
// found, not only the first.
func (r *Registry) load(path string) ([]configFile, contract.Problems) {
	var out []configFile
	var problems contract.Problems
	for i, name := range r.chain(path) {
		yf, ps := readYAML(name, r.folder)
		problems = append(problems, ps...)
		if yf == nil {
			continue
		}
		scope := base.Scope(filepath.Dir(name))
		if i == 0 {
			scope = base.Everywhere
		}
		cf := configFile{yamlFile: yf, scope: scope}
		problems = append(problems, yf.warnings...)
		problems = append(problems, r.checkRefs(cf)...)
		for _, key := range []string{"base_from_ticket", "strict", "strict_off", "keep_run_data"} {
			if doc, _ := yf.doc.(map[string]any); doc[key] != nil {
				problems = append(problems, contract.Problem{Position: yf.pos([]string{key}), Field: key,
					Message: key + " is a project's setting: set it in the project's settings"})
			}
		}
		out = append(out, cf)
	}
	if path == string(base.Everywhere) {
		return out, problems
	}
	// The project's own settings, innermost: yours, outside the repo.
	projects, _ := r.readProjects()
	for _, p := range projects {
		if string(p.Path) != path {
			continue
		}
		yf, ps := readYAML(r.ProjectSettingsFile(p), r.folder)
		problems = append(problems, ps...)
		if yf == nil {
			break
		}
		if doc, _ := yf.doc.(map[string]any); doc["repos"] != nil {
			problems = append(problems, contract.Problem{Position: yf.pos([]string{"repos"}), Field: "repos",
				Message: "a project's settings are already about one repo: put its settings at the top level"})
			break
		}
		cf := configFile{yamlFile: yf, scope: base.Scope(path), project: true}
		problems = append(problems, r.checkRefs(cf)...)
		problems = append(problems, checkBaseRegex(yf)...)
		out = append(out, cf)
		break
	}
	return out, problems
}

// clean makes a path absolute and clean, expanding a leading ~.
func (r *Registry) clean(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		path = filepath.Join(r.opts.Home, strings.TrimPrefix(path, "~"))
	}
	if !filepath.IsAbs(path) {
		abs, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		path = abs
	}
	return filepath.Clean(path), nil
}

// Settings implements contracts/config.Registry.
func (r *Registry) Settings(path contract.RepoPath) (contract.Settings, error) {
	p, err := r.clean(string(path))
	if err != nil {
		return contract.Settings{}, err
	}
	files, problems := r.load(p)
	if len(problems) > 0 {
		return contract.Settings{}, problems
	}
	return layer(contract.RepoPath(p), files)
}

// Declared implements contracts/config.Registry.
func (r *Registry) Declared(extra ...contract.RepoPath) (map[base.Scope][]string, error) {
	files, problems := r.allFiles(extra)
	if len(problems) > 0 {
		return nil, problems
	}
	out := map[base.Scope][]string{}
	for _, f := range files {
		for _, d := range declaredRefs(f) {
			out[f.scope] = append(out[f.scope], d.ref)
		}
	}
	return out, nil
}

// Validate implements contracts/config.Registry.
func (r *Registry) Validate(extra ...contract.RepoPath) []contract.Problem {
	_, problems := r.allFiles(extra)
	projects, pp := r.readProjects()
	triggers, bp := r.readTriggers()
	problems = append(append(problems, pp...), bp...)
	problems = append(problems, r.workflowProblems(projects, triggers)...)
	slices.SortStableFunc(problems, func(a, b contract.Problem) int {
		if c := strings.Compare(a.File, b.File); c != 0 {
			return c
		}
		return a.Line - b.Line
	})
	return slices.CompactFunc(problems, func(a, b contract.Problem) bool { return a == b })
}

// allFiles loads every config file that applies to a project or to one
// of extra, each once, and checks that no secret is declared in two
// unrelated folders.
func (r *Registry) allFiles(extra []contract.RepoPath) ([]configFile, contract.Problems) {
	paths := slices.Clone(extra)
	projects, _ := r.readProjects()
	for _, p := range projects {
		if p.Broken == "" {
			paths = append(paths, p.Path)
		}
	}
	seen := map[string]bool{}
	var files []configFile
	var problems contract.Problems
	for _, p := range paths {
		clean, err := r.clean(string(p))
		if err != nil {
			problems = append(problems, contract.Problem{Position: contract.Position{File: string(p)}, Message: err.Error()})
			continue
		}
		fs, ps := r.load(clean)
		problems = append(problems, ps...)
		for _, f := range fs {
			if !seen[f.path] {
				seen[f.path] = true
				files = append(files, f)
			}
		}
	}
	return files, append(problems, r.conflicts(files)...)
}

// declaredRef is a credential reference and where it's declared.
type declaredRef struct {
	ref string
	loc []string
}

func declaredRefs(f configFile) []declaredRef {
	doc, _ := f.doc.(map[string]any)
	conns, _ := doc["connectors"].(map[string]any)
	var out []declaredRef
	for _, name := range sortedKeys(conns) {
		c, _ := conns[name].(map[string]any)
		cred, _ := c["credential"].(map[string]any)
		if ref, ok := cred["ref"].(string); ok {
			out = append(out, declaredRef{ref: ref, loc: []string{"connectors", name, "credential", "ref"}})
		}
	}
	rts, _ := doc["runtimes"].(map[string]any)
	for _, name := range sortedKeys(rts) {
		rt, _ := rts[name].(map[string]any)
		login, _ := rt["login"].(map[string]any)
		if ref, ok := login["ref"].(string); ok {
			out = append(out, declaredRef{ref: ref, loc: []string{"runtimes", name, "login", "ref"}})
		}
	}
	return out
}

// checkRefs reports references the secrets module can't parse.
func (r *Registry) checkRefs(f configFile) contract.Problems {
	var out contract.Problems
	for _, d := range declaredRefs(f) {
		if _, err := r.opts.CanonicalRef(d.ref); err != nil {
			out = append(out, contract.Problem{Position: f.pos(d.loc), Field: fieldPath(d.loc), Message: err.Error()})
		}
	}
	return out
}

// conflicts reports secrets declared in two folders where neither is inside
// the other: each secret belongs to one place. Project settings
// are exempt from each other: each one is your explicit choice, written
// outside the repos.
func (r *Registry) conflicts(files []configFile) contract.Problems {
	type where struct {
		scope   base.Scope
		pos     contract.Position
		project bool
	}
	seen := map[string][]where{}
	var out contract.Problems
	for _, f := range files {
		for _, d := range declaredRefs(f) {
			c, err := r.opts.CanonicalRef(d.ref)
			if err != nil {
				continue // reported by checkRefs
			}
			pos := f.pos(d.loc)
			for _, w := range seen[c] {
				if !w.scope.Contains(f.scope) && !f.scope.Contains(w.scope) && !(w.project && f.project) {
					out = append(out, contract.Problem{Position: pos, Field: fieldPath(d.loc),
						Message: fmt.Sprintf("this secret is also declared in %s; each secret belongs to one place, so declare it once in a folder above both", w.pos)})
				}
			}
			seen[c] = append(seen[c], where{f.scope, pos, f.project})
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// Triggers implements contracts/config.Registry. A triggers file with
// problems yields no triggers; Validate reports why.
func (r *Registry) Triggers() []contract.Trigger {
	bs, problems := r.readTriggers()
	if len(problems) > 0 {
		return nil
	}
	return bs
}

type triggerYAML struct {
	ID       string `json:"id"`
	Enabled  *bool  `json:"enabled"`
	Workflow string `json:"workflow"`
	Project  string `json:"project"`
	On       struct {
		Event string         `json:"event"`
		With  map[string]any `json:"with"`
		If    string         `json:"if"`
	} `json:"on"`
	WorkItem struct {
		Key string `json:"key"`
		// Create is true when left out, unless the trigger matches by
		// links.
		Create *bool  `json:"create"`
		Match  string `json:"match"`
	} `json:"work_item"`
	Inputs map[string]any `json:"inputs"`
	Repeat string         `json:"repeat"`
	When   string         `json:"when"`
}

// createWorkItem is work_item.create, with its default: true, except for
// a trigger that finds its work item by links.
func createWorkItem(create *bool, match string) bool {
	if create == nil {
		return match != "links"
	}
	return *create
}

func (r *Registry) readTriggers() ([]contract.Trigger, contract.Problems) {
	yf, problems := readYAML(r.TriggersFile(), r.triggers)
	if len(problems) > 0 || yf == nil || yf.doc == nil {
		return nil, problems
	}
	items, base := listItems(yf.doc, "triggers")
	raw, err := json.Marshal(items)
	if err != nil {
		return nil, contract.Problems{{Position: contract.Position{File: yf.path}, Message: err.Error()}}
	}
	var list []triggerYAML
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, contract.Problems{{Position: contract.Position{File: yf.path}, Message: err.Error()}}
	}
	ps, _ := r.readProjects()
	out := make([]contract.Trigger, 0, len(list))
	ids := map[string]bool{}
	workflows := map[string][]contract.WorkflowInfo{} // by project, read once
	for i, b := range list {
		idx := fmt.Sprint(i)
		cb := contract.Trigger{
			ID:       b.ID,
			Enabled:  b.Enabled == nil || *b.Enabled,
			Workflow: b.Workflow,
			Project:  b.Project,
			On:       contract.TriggerOn{Event: b.On.Event, With: b.On.With, If: b.On.If},
			WorkItem: contract.WorkItemRule{Key: b.WorkItem.Key, Create: createWorkItem(b.WorkItem.Create, b.WorkItem.Match), Match: b.WorkItem.Match},
			Repeat:   b.Repeat,
			When:     b.When,
			Source:   yf.pos(at(base, idx)),
		}
		if cb.ID == "" {
			cb.ID = derivedTriggerID(b.Project, b.Workflow, b.On.Event, ids)
		}
		if ids[cb.ID] {
			problems = append(problems, contract.Problem{Position: yf.pos(at(base, idx, "id")), Field: fieldPath(at(base, idx, "id")),
				Message: fmt.Sprintf("id %s is used by another trigger", cb.ID)})
		}
		ids[cb.ID] = true
		if cb.Repeat == "" {
			cb.Repeat = "never"
		}
		if cb.WorkItem.Match == "" {
			cb.WorkItem.Match = "key"
		}
		if len(b.Inputs) > 0 {
			cb.Inputs = map[string]string{}
			for k, v := range b.Inputs {
				cb.Inputs[k] = fmt.Sprint(v)
			}
		}
		// The file names the project by id, or by name if written by hand.
		p, ok := findProject(ps, b.Project)
		if ok {
			cb.Project, cb.ProjectName = p.ID, p.Name
		}
		switch {
		case !ok:
			cb.Broken = fmt.Sprintf("project %q isn't in %s", b.Project, r.ProjectsFile())
		case p.Broken != "":
			cb.Repo, cb.Broken = p.Path, "project "+p.Name+": "+p.Broken
		default:
			cb.Repo = p.Path
			infos, seen := workflows[p.ID]
			if !seen {
				infos, _ = r.Workflows(p.ID)
				workflows[p.ID] = infos
			}
			cb.Broken = resolveWorkflow(&cb, infos)
		}
		out = append(out, cb)
	}
	return out, problems
}

// resolveWorkflow fills in the trigger's workflow name and id from what
// the file says, which may be either, and says why it can't be found.
func resolveWorkflow(t *contract.Trigger, infos []contract.WorkflowInfo) string {
	ref := t.Workflow
	for _, in := range infos {
		if (strings.HasPrefix(ref, "wf_") && in.ID == ref) || in.Name == ref {
			t.Workflow, t.WorkflowID = in.Name, in.ID
			return ""
		}
	}
	if strings.HasPrefix(ref, "wf_") {
		return fmt.Sprintf("project %s has no workflow with id %s. Use Import to add a workflow, then select it in the trigger.", cmp.Or(t.ProjectName, t.Project), ref)
	}
	return "" // an unknown name is reported by Validate
}

// derivedTriggerID gives a trigger without an id a stable one, from what
// it starts on which event. Two such triggers that share all three get a
// number after it: 2, 3 and so on, in file order.
func derivedTriggerID(project, workflow, event string, taken map[string]bool) string {
	sum := sha256.Sum256([]byte(project + "\x00" + workflow + "\x00" + event))
	base := "trg_" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:]))[:12]
	id := base
	for n := 2; taken[id]; n++ {
		id = fmt.Sprintf("%s%d", base, n)
	}
	return id
}

// broken says why a trigger's repo can't be used, or returns "". A moved
// checkout is flagged, never dropped silently.
func (r *Registry) broken(repo string) string {
	info, err := os.Stat(repo)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return fmt.Sprintf("%s doesn't exist; if you moved the checkout, point the project at its new path", repo)
	case err != nil:
		return err.Error()
	case !info.IsDir():
		return fmt.Sprintf("%s isn't a folder", repo)
	case !r.opts.IsRepo(repo):
		return fmt.Sprintf("%s isn't a git repo: it has no .git folder", repo)
	}
	return ""
}
