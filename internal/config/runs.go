package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	contract "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
	"github.com/Yud/minimill/internal/lib/expr"
)

// tiers read the project's accepted workflow files.
func (r *Registry) tiers(p contract.Project) ([]Tier, error) {
	return r.acceptedTiers(r.liveTiers(p))
}

func (r *Registry) acceptedTiers(live []Tier) ([]Tier, error) {
	for i, t := range live {
		if t.Origin == contract.OriginBuiltin {
			continue
		}
		v, err := r.accepted.view(t.FS, t.Root)
		if err != nil {
			return nil, err
		}
		live[i].FS = v
	}
	return live, nil
}

// liveTiers are the tiers as the files are now, to validate changes.
func (r *Registry) liveTiers(p contract.Project) []Tier {
	own := filepath.Join(string(p.Path), ".minimill")
	return []Tier{{Origin: contract.OriginProject, FS: os.DirFS(own), Root: own}}
}

func (r *Registry) builtinTiers() []Tier {
	if r.opts.Builtin == nil {
		return nil
	}
	return []Tier{{Origin: contract.OriginBuiltin, FS: r.opts.Builtin, Root: "built-in"}}
}

func (r *Registry) loadOptions() LoadOptions {
	return LoadOptions{Actions: r.opts.Actions, Events: r.opts.Events, AgentTools: r.opts.AgentTools}
}

// usableProject returns a project that isn't broken.
func (r *Registry) usableProject(name string) (contract.Project, error) {
	p, err := r.Project(name)
	if err != nil {
		return p, err
	}
	if p.Broken != "" {
		return p, fmt.Errorf("project %s: %s", p.Name, p.Broken)
	}
	return p, nil
}

// Workflows implements contracts/config.Registry.
func (r *Registry) Workflows(project string) ([]contract.WorkflowInfo, error) {
	p, err := r.usableProject(project)
	if err != nil {
		return nil, err
	}
	settings, err := r.Settings(p.Path)
	if err != nil {
		return nil, err
	}
	tiers, err := r.tiers(p)
	if err != nil {
		return nil, err
	}
	changes, err := r.Changes(project)
	if err != nil {
		return nil, err
	}
	users := r.workflowUsers(tiers)
	seen := map[string]bool{}
	var out []contract.WorkflowInfo
	for _, t := range tiers {
		entries, err := fs.ReadDir(t.FS, "workflows")
		if err != nil {
			continue // no workflows folder in this tier
		}
		for _, e := range entries {
			if !e.IsDir() || seen[e.Name()] || reservedDefinition("workflow:"+e.Name()) {
				continue
			}
			if _, err := fs.Stat(t.FS, filepath.ToSlash(filepath.Join("workflows", e.Name(), "workflow.yaml"))); err != nil {
				continue
			}
			seen[e.Name()] = true
			info := r.info(tiers, e.Name(), settings)
			info.Source = contract.Source{Origin: t.Origin, Path: folderPath(t, e.Name())}
			info.Changes = r.changesFor(p, e.Name(), changes)
			info.UsedBy = users[info.Name]
			out = append(out, info)
		}
	}
	// New workflows, never accepted, are listed with their change so you
	// can review and accept them, but can't be started yet.
	for _, c := range changes {
		if c.Kind == "workflow" && c.State == contract.ChangeNew && !seen[c.Name] && !reservedDefinition("workflow:"+c.Name) {
			seen[c.Name] = true
			// Its id, which the chief finds its conversation by.
			id := ""
			if b, err := os.ReadFile(filepath.Join(c.Path, "workflow.yaml")); err == nil {
				id = fileID(string(b))
			}
			out = append(out, contract.WorkflowInfo{Name: c.Name, ID: id, Source: contract.Source{Origin: c.Origin, Path: c.Path}, Problems: c.Problems, Changes: []contract.Change{c}, UsedBy: users[c.Name]})
		}
	}
	// The New connector form uses the binary's workflow.
	if builtin := r.builtinTiers(); len(tiersWith(builtin, "build-connector")) > 0 {
		info := r.info(builtin, "build-connector", settings)
		info.Source = contract.Source{Origin: contract.OriginBuiltin, Path: folderPath(builtin[0], info.Name)}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (r *Registry) info(tiers []Tier, name string, settings contract.Settings) contract.WorkflowInfo {
	set, problems := LoadWorkflow(tiers, name, r.loadOptions())
	info := contract.WorkflowInfo{Name: name, ID: currentID(tiers, name), Problems: problems}
	if set == nil {
		return info
	}
	wf := set.Workflows[name]
	info.Description, info.Inputs = wf.Description, wf.Inputs
	info.Startable = wf.Workspace != ""
	info.ContinuesWorkItem = wf.Workspace == contract.WorkspaceWorkItem
	vars, vp := resolveVars(wf, settings, nil)
	info.Problems = append(info.Problems, vp...)
	for _, v := range wf.Vars {
		v.Default = vars[v.Name]
		info.Vars = append(info.Vars, v)
	}
	return info
}

// Snapshot implements contracts/config.Registry.
func (r *Registry) Snapshot(project, workflow string, inputs, vars map[string]any) (contract.RunSnapshot, error) {
	return r.snapshot(project, workflow, inputs, vars, false)
}

// RouteChild implements contracts/config.Registry.
func (r *Registry) RouteChild(project, id, name string, inputs map[string]any) (contract.RunSnapshot, error) {
	if id != "" {
		if infos, err := r.Workflows(project); err == nil {
			for _, in := range infos {
				if in.ID == id {
					name = in.Name
					break
				}
			}
		}
	}
	return r.snapshot(project, name, inputs, nil, true)
}

// snapshot loads a workflow and what it calls; a child needs no workspace
// of its own.
func (r *Registry) snapshot(project, workflow string, inputs, vars map[string]any, child bool) (contract.RunSnapshot, error) {
	var snap contract.RunSnapshot
	p, err := r.usableProject(project)
	if err != nil {
		return snap, err
	}
	settings, err := r.Settings(p.Path)
	if err != nil {
		return snap, err
	}
	tiers, err := r.tiers(p)
	if err != nil {
		return snap, err
	}
	if workflow == "build-connector" && !child {
		tiers = r.builtinTiers()
	}
	set, problems := LoadWorkflow(tiers, workflow, r.loadOptions())
	if errs := problems.Errors(); errs != nil {
		if _, found := r.liveUnit(p, unit{kind: "workflow", name: workflow, rel: "workflows/" + workflow, dir: true}); found && !reservedDefinition("workflow:"+workflow) && set == nil && r.neverAccepted(p, workflow) {
			return snap, fmt.Errorf("workflow %s is new and hasn't been accepted yet: review it, then run `minimill workflow accept %s %s`", workflow, p.Name, workflow)
		}
		return snap, errs
	}
	root := set.Workflows[workflow]
	if root.Workspace == "" && !child {
		return snap, fmt.Errorf("%s has no workspace: it runs as part of another workflow, not on its own", workflow)
	}
	// The workflow that starts the run decides its mode, for the workflows
	// it calls too.
	if root.ID != "" && slices.Contains(settings.StrictOff, root.ID) {
		settings.Strict = false
	}
	snap = contract.RunSnapshot{
		Project:   p,
		Workflow:  workflow,
		Workflows: set.Workflows,
		Agents:    set.Agents,
		Settings:  settings,
		Versions:  set.Versions,
		Vars:      map[string]map[string]any{},
	}
	var bad contract.Problems
	snap.Inputs, bad = checkInputs(root.Inputs, inputs)
	for _, name := range sortedKeys(set.Workflows) {
		var form map[string]any
		if name == workflow {
			form = vars
		}
		v, vp := resolveVars(set.Workflows[name], settings, form)
		snap.Vars[name] = v
		bad = append(bad, vp...)
	}
	if bad != nil {
		return contract.RunSnapshot{}, bad
	}
	for name, a := range snap.Agents {
		if a.Runtime == "" {
			c := *a
			c.Runtime = settings.Runtime
			a = &c
			snap.Agents[name] = a
		}
		if o, ok := settings.Agents[name]; ok {
			c := *a
			if o.Runtime != "" {
				c.Runtime = o.Runtime
			}
			if o.Model != "" {
				c.Model = o.Model
			}
			if o.Permissions != nil {
				c.Permissions = o.Permissions
			}
			snap.Agents[name] = &c
		}
	}
	return snap, nil
}

// checkInputs checks a run's inputs against the workflow's, filling in
// defaults.
func checkInputs(declared []contract.Input, given map[string]any) (map[string]any, contract.Problems) {
	var problems contract.Problems
	bad := func(name, format string, args ...any) {
		problems = append(problems, contract.Problem{Field: "inputs." + name, Message: fmt.Sprintf(format, args...)})
	}
	known := map[string]bool{}
	out := map[string]any{}
	for _, in := range declared {
		known[in.Name] = true
		v, ok := given[in.Name]
		v = plainJSON(v)
		if s, isStr := v.(string); ok && isStr && s == "" && in.Type != "string" {
			ok = false // an empty form field
		}
		switch {
		case !ok || v == nil:
			if in.Required {
				bad(in.Name, "is required")
				continue
			}
			if in.HasDefault {
				out[in.Name] = in.Default
			} else {
				out[in.Name] = nil
			}
		default:
			if err := checkInputValue(in, v); err != nil {
				bad(in.Name, "%v", err)
				continue
			}
			if s, isStr := v.(string); in.Required && isStr && s == "" {
				bad(in.Name, "is required")
				continue
			}
			out[in.Name] = v
		}
	}
	for _, k := range sortedKeys(given) {
		if !known[k] {
			bad(k, "isn't an input of this workflow")
		}
	}
	return out, problems
}

// resolveVars applies the layers of a workflow's vars: its defaults, then your settings and folder configs (already
// layered in settings), then the start form.
func resolveVars(wf *contract.Workflow, settings contract.Settings, form map[string]any) (map[string]any, contract.Problems) {
	var problems contract.Problems
	defaults := map[string]any{}
	out := map[string]any{}
	for _, v := range wf.Vars {
		defaults[v.Name], out[v.Name] = v.Default, v.Default
	}
	apply := func(from string, vals map[string]any) {
		for _, k := range sortedKeys(vals) {
			v := plainJSON(vals[k])
			def, ok := defaults[k]
			switch {
			case !ok && from == "a folder config" && connector.IsInterface(k):
				// ticket-to-pr's old tracker var: skipped, with a warning
				// to use interfaces: instead (interfaceVarProblems).
			case !ok:
				problems = append(problems, contract.Problem{Field: "vars." + k, Message: fmt.Sprintf("%s sets var %s, but %s has no such var", from, k, wf.Name)})
			case !sameKind(def, v):
				problems = append(problems, contract.Problem{Field: "vars." + k, Message: fmt.Sprintf("%s sets var %s to type %s, expected %s", from, k, kindOf(v), kindOf(def))})
			default:
				out[k] = v
			}
		}
	}
	if ws, ok := settings.Workflows[wf.Name]; ok {
		apply("a folder config", ws.Vars)
	}
	apply("the start form", form)
	return out, problems
}

// sameKind reports whether v can replace a var whose default is def. A
// null default takes anything.
func sameKind(def, v any) bool { return def == nil || kindOf(def) == kindOf(v) }

func kindOf(v any) string {
	switch v.(type) {
	case int64, float64, int:
		return "number"
	case string:
		return "string"
	case bool:
		return "boolean"
	case []any:
		return "list"
	case map[string]any:
		return "object"
	case nil:
		return "null"
	}
	return fmt.Sprintf("%T", v)
}

// workflowProblems checks every workflow each project can see, and that each
// trigger names a workflow its project can start.
func (r *Registry) workflowProblems(projects []contract.Project, triggers []contract.Trigger) contract.Problems {
	var out contract.Problems
	startable := map[string]map[string]bool{}                // project → workflow → startable
	infosOf := map[string]map[string]contract.WorkflowInfo{} // project → workflow → info
	for _, p := range projects {
		if p.Broken != "" {
			continue
		}
		infos, err := r.Workflows(p.Name)
		if err != nil {
			out = append(out, contract.Problem{Position: p.Source, Message: err.Error()})
			continue
		}
		startable[p.ID] = map[string]bool{}
		infosOf[p.ID] = map[string]contract.WorkflowInfo{}
		for _, in := range infos {
			startable[p.ID][in.Name] = in.Startable && in.Problems.Errors() == nil
			infosOf[p.ID][in.Name] = in
			if len(in.Changes) == 1 && in.Changes[0].State == contract.ChangeNew && in.Changes[0].Kind == "workflow" {
				continue // reported below with the other changes
			}
			out = append(out, in.Problems...)
		}
		out = append(out, interfaceVarProblems(r, p)...)
		out = append(out, missingConnectorProblems(r, p)...)
		changes, err := r.Changes(p.Name)
		if err != nil {
			out = append(out, contract.Problem{Position: p.Source, Message: err.Error()})
			continue
		}
		for _, c := range changes {
			out = append(out, c.Problems...)
			msg := fmt.Sprintf("%s %s is %s since you accepted it; runs use the accepted version until you accept it", c.Kind, c.Name, c.State)
			if c.State == contract.ChangeNew {
				msg = fmt.Sprintf("%s %s is new and not accepted yet; runs can't use it until you accept it", c.Kind, c.Name)
			}
			out = append(out, contract.Problem{Position: contract.Position{File: c.Path}, Message: msg, Warning: true})
		}
	}
	for _, b := range triggers {
		ws, ok := startable[b.Project]
		if b.Broken != "" || !ok {
			continue
		}
		can, found := ws[b.Workflow]
		switch {
		case !found:
			out = append(out, contract.Problem{Position: b.Source, Field: "workflow", Message: fmt.Sprintf("project %s has no workflow %s. Use Import to add it", b.ProjectName, b.Workflow)})
		case !can:
			out = append(out, contract.Problem{Position: b.Source, Field: "workflow", Message: fmt.Sprintf("workflow %s can't be started for project %s; see its problems", b.Workflow, b.ProjectName)})
		default:
			out = append(out, triggerProblems(b, infosOf[b.Project][b.Workflow], r.opts.Events)...)
		}
	}
	return out
}

// TriggerProblems checks a draft trigger against its project and
// workflow, as saving it would: the project exists, the workflow exists
// and can be started, and the inputs and templates suit it. The check
// against the connector is the core's.
func (r *Registry) TriggerProblems(t contract.Trigger) contract.Problems {
	var p *contract.Project
	if pr, ok := findProject(r.Projects(), t.Project); ok {
		p, t.Project, t.ProjectName = &pr, pr.ID, pr.Name
	}
	add := func(field, msg string) contract.Problems {
		return contract.Problems{{Field: field, Message: msg}}
	}
	// The file's schema first, as saving would apply it: the trigger as
	// the file would hold it.
	if problems := r.triggerSchemaProblems(t); problems != nil {
		return problems
	}
	switch {
	case p == nil:
		return add("project", fmt.Sprintf("there's no project %s", t.Project))
	case p.Broken != "":
		return add("project", fmt.Sprintf("project %s can't be used: %s", p.Name, p.Broken))
	}
	infos, err := r.Workflows(t.Project)
	if err != nil {
		return add("project", err.Error())
	}
	if msg := resolveWorkflow(&t, infos); msg != "" {
		return add("workflow", msg)
	}
	for _, in := range infos {
		if in.Name != t.Workflow {
			continue
		}
		if !in.Startable || in.Problems.Errors() != nil {
			return add("workflow", fmt.Sprintf("workflow %s can't be started for project %s; see its problems", t.Workflow, p.Name))
		}
		return triggerProblems(t, in, r.opts.Events)
	}
	return add("workflow", fmt.Sprintf("project %s has no workflow %s. Use Import to add it", p.Name, t.Workflow))
}

// triggerSchemaProblems checks a trigger against triggers.json, written
// as renderTriggers would write it. Fields are the trigger's own (on.if,
// not [0].on.if).
func (r *Registry) triggerSchemaProblems(t contract.Trigger) contract.Problems {
	if t.ID == "" {
		t.ID = "trg_check" // saving gives it one
	}
	data, err := renderTriggers([]contract.Trigger{t})
	if err != nil {
		return contract.Problems{{Message: err.Error()}}
	}
	_, problems := parseYAML(r.TriggersFile(), data, r.triggers)
	for i := range problems {
		problems[i].Field = strings.TrimPrefix(problems[i].Field, "[0].")
		problems[i].Position = contract.Position{}
	}
	return problems
}

// triggerProblems checks what a trigger hands its workflow: inputs the
// workflow has, every required one given, and templates that parse and
// use only the names a trigger has: event, and in when: also work_item.
// With events, the fields they read from the event are checked against
// its payload schema. Whether the connector is configured for the
// project is the core's check.
func triggerProblems(t contract.Trigger, wf contract.WorkflowInfo, events func(string) (json.RawMessage, bool)) contract.Problems {
	var out contract.Problems
	add := func(field, msg string) {
		out = append(out, contract.Problem{Position: t.Source, Field: field, Message: msg})
	}
	declared := map[string]contract.Input{}
	for _, in := range wf.Inputs {
		declared[in.Name] = in
	}
	for _, name := range sortedKeys(t.Inputs) {
		if _, ok := declared[name]; !ok {
			add("inputs."+name, fmt.Sprintf("workflow %s has no input %s", t.Workflow, name))
		}
	}
	for _, in := range wf.Inputs {
		if _, given := t.Inputs[in.Name]; in.Required && !in.HasDefault && !given {
			add("inputs", fmt.Sprintf("workflow %s needs input %s; map it from the event, such as {{ event.payload.url }}", t.Workflow, in.Name))
		}
	}
	check := func(field, src string, isCondition bool, allowed ...string) {
		if src == "" {
			return
		}
		var names []string
		if isCondition {
			e, err := expr.ParseExpr(src)
			if err != nil {
				add(field, err.Error())
				return
			}
			names = e.Names()
		} else {
			tm, err := expr.Parse(src)
			if err != nil {
				add(field, err.Error())
				return
			}
			names = tm.Names()
		}
		for _, n := range names {
			if !slices.Contains(allowed, n) {
				add(field, fmt.Sprintf("%s isn't available here; a trigger has %s", n, strings.Join(allowed, " and ")))
			}
		}
		if events != nil {
			if payload, ok := events(t.On.Event); ok {
				for _, msg := range expr.EventPathProblems(t.On.Event, payload, src, isCondition) {
					add(field, msg)
				}
			}
		}
	}
	check("on.if", t.On.If, true, "event")
	check("when", t.When, true, "event", "work_item")
	check("work_item.key", t.WorkItem.Key, false, "event")
	for _, name := range sortedKeys(t.Inputs) {
		check("inputs."+name, t.Inputs[name], false, "event")
	}
	return out
}

// Changes implements contracts/config.Registry.
func (r *Registry) Changes(project string) ([]contract.Change, error) {
	p, err := r.usableProject(project)
	if err != nil {
		return nil, err
	}
	live := r.liveTiers(p)
	var out []contract.Change
	for _, t := range append(live, r.connectorTiers(nil)...) {
		cs, err := r.accepted.changes(t)
		if err != nil {
			return nil, err
		}
		for _, c := range cs {
			if c.State != contract.ChangeDeleted {
				c.Problems = r.validateUnit(live, t, c)
			}
			out = append(out, c)
		}
	}
	return out, nil
}

// validateUnit checks the current version of a changed unit.
func (r *Registry) validateUnit(live []Tier, t Tier, c contract.Change) contract.Problems {
	switch c.Kind {
	case "workflow":
		// Its own tier first, so the workflow checked is this file even if
		// an earlier tier has one with the same name.
		ts := append([]Tier{t}, live...)
		_, problems := LoadWorkflow(ts, c.Name, r.loadOptions())
		return problems
	case "agent":
		l := &wfLoader{tiers: []Tier{t}, set: &WorkflowSet{Versions: map[string]string{}}}
		l.schemas()
		l.agent(c.Name, contract.Position{File: c.Path})
		return l.problems
	case "step":
		l := &wfLoader{tiers: []Tier{t}}
		l.schemas()
		b, err := fs.ReadFile(t.FS, "steps/"+c.Name+".yaml")
		if err != nil {
			return contract.Problems{{Position: contract.Position{File: c.Path}, Message: err.Error()}}
		}
		_, problems := parseYAML(c.Path, b, l.shared)
		return problems
	case "connector":
		return r.connectorProblems(t, c.Name)
	case "prompt":
		b, err := fs.ReadFile(t.FS, "prompts/"+c.Name)
		if err == nil {
			_, err = expr.Parse(string(b))
		}
		if err != nil {
			return contract.Problems{{Position: contract.Position{File: c.Path}, Message: err.Error()}}
		}
	}
	return nil
}

// Accept implements contracts/config.Registry.
func (r *Registry) Accept(project, kind, name, hash string) error {
	p, err := r.usableProject(project)
	if err != nil {
		return err
	}
	u, err := unitFor(kind, name)
	if err != nil {
		return err
	}
	changes, err := r.Changes(project)
	if err != nil {
		return err
	}
	for _, c := range changes {
		if c.Kind != kind || c.Name != name || c.Current != hash {
			continue
		}
		if errs := c.Problems.Errors(); errs != nil {
			return fmt.Errorf("%s %s has problems and can't be accepted:\n%w", kind, name, errs)
		}
		tiers := r.liveTiers(p)
		if kind == "connector" {
			tiers = r.connectorTiers(&p)
		}
		for _, t := range tiers {
			if filepath.Join(t.Root, filepath.FromSlash(u.rel)) == c.Path {
				return r.accepted.accept(t, u, hash)
			}
		}
	}
	return fmt.Errorf("%s %s has no change with version %s to accept; it may have changed since you looked: %w", kind, name, hash, contract.ErrChanged)
}

// Decline implements contracts/config.Registry.
func (r *Registry) Decline(project, kind, name, hash string) error {
	p, err := r.usableProject(project)
	if err != nil {
		return err
	}
	u, err := unitFor(kind, name)
	if err != nil {
		return err
	}
	changes, err := r.Changes(project)
	if err != nil {
		return err
	}
	for _, c := range changes {
		if c.Kind != kind || c.Name != name || c.Current != hash {
			continue
		}
		tiers := r.liveTiers(p)
		if kind == "connector" {
			tiers = r.connectorTiers(&p)
		}
		for _, t := range tiers {
			if filepath.Join(t.Root, filepath.FromSlash(u.rel)) == c.Path {
				return r.accepted.restore(t, u, hash)
			}
		}
	}
	return fmt.Errorf("%s %s has no change with version %s to decline; it may have changed since you looked: %w", kind, name, hash, contract.ErrChanged)
}

// AcceptWorkflow accepts a workflow and every changed file it uses: child
// workflows, shared steps, agents and shared prompts, as they are now. It
// returns what it accepted. Nothing is accepted if any of it has errors.
func (r *Registry) AcceptWorkflow(project, name string) ([]contract.Change, error) {
	p, err := r.usableProject(project)
	if err != nil {
		return nil, err
	}
	set, problems := LoadWorkflow(r.liveTiers(p), name, r.loadOptions())
	if errs := problems.Errors(); errs != nil {
		return nil, fmt.Errorf("workflow %s has problems and can't be accepted:\n%w", name, errs)
	}
	changes, err := r.Changes(project)
	if err != nil {
		return nil, err
	}
	used := usedPaths(set, r.liveTiers(p))
	var accepted []contract.Change
	for _, c := range changes {
		if !used[c.Path] || c.State == contract.ChangeDeleted {
			continue
		}
		if err := r.Accept(project, c.Kind, c.Name, c.Current); err != nil {
			return accepted, err
		}
		accepted = append(accepted, c)
	}
	return accepted, nil
}

// changesFor returns the changes that affect a workflow as the files are
// now: to itself and to anything it uses.
func (r *Registry) changesFor(p contract.Project, name string, changes []contract.Change) []contract.Change {
	if len(changes) == 0 {
		return nil
	}
	live := r.liveTiers(p)
	set, _ := LoadWorkflow(live, name, r.loadOptions())
	var used map[string]bool
	if set != nil {
		used = usedPaths(set, live)
	}
	var out []contract.Change
	for _, c := range changes {
		if used[c.Path] || (c.Kind == "workflow" && c.Name == name) {
			out = append(out, c)
		}
	}
	return out
}

// usedPaths lists the files a loaded set uses, by path.
func usedPaths(set *WorkflowSet, tiers []Tier) map[string]bool {
	used := map[string]bool{}
	for _, wf := range set.Workflows {
		used[wf.Source.Path] = true
		for _, s := range wf.Steps {
			if s.Shared != nil {
				used[s.Shared.Source.Path] = true
			}
		}
	}
	for _, a := range set.Agents {
		used[a.Source.Path] = true
	}
	for k := range set.Versions {
		if name, ok := strings.CutPrefix(k, "prompt:"); ok {
			for _, t := range tiers {
				if _, err := fs.Stat(t.FS, "prompts/"+name); err == nil {
					used[filepath.Join(t.Root, "prompts", filepath.FromSlash(name))] = true
					break
				}
			}
		}
	}
	return used
}

// liveUnit reports whether a unit exists on disk in one of a project's
// tiers.
func (r *Registry) liveUnit(p contract.Project, u unit) (Tier, bool) {
	for _, t := range r.liveTiers(p) {
		if h, err := unitHash(t.FS, u); err == nil && h != "" {
			return t, true
		}
	}
	return Tier{}, false
}

// neverAccepted reports whether no version of a workflow is accepted in
// any of a project's tiers.
func (r *Registry) neverAccepted(p contract.Project, name string) bool {
	tiers, err := r.tiers(p)
	if err != nil {
		return false
	}
	for _, t := range tiers {
		if _, err := fs.Stat(t.FS, "workflows/"+name+"/workflow.yaml"); err == nil {
			return false
		}
	}
	return true
}

// interfaceVarProblems warns about a folder config that picks a connector
// with a workflow var named like an interface (ticket-to-pr's old tracker
// var): interfaces: in a folder config does that now, for every workflow.
// The var is skipped: it no longer picks anything.
// missingConnectorProblems reports connectors a project's settings
// configure that are neither built in nor a custom connector it can see,
// such as one that was deleted. The settings stay as they are. It needs
// Options.BuiltinConnector to tell built-in ones apart.
func missingConnectorProblems(r *Registry, p contract.Project) contract.Problems {
	if r.opts.BuiltinConnector == nil {
		return nil
	}
	s, err := r.Settings(p.Path)
	if err != nil {
		return nil
	}
	var out contract.Problems
	for _, name := range sortedKeys(s.Connectors) {
		if r.opts.BuiltinConnector(name) {
			continue
		}
		if _, _, err := r.projectConnector(p, name); !errors.Is(err, contract.ErrNotFound) {
			continue
		}
		pos := contract.Position{}
		if len(s.Sources) > 0 {
			pos.File = s.Sources[len(s.Sources)-1]
		}
		out = append(out, contract.Problem{Position: pos, Field: "connectors." + name,
			Message: fmt.Sprintf("project %s: connector %s isn't found", p.Name, name)})
	}
	return out
}

func interfaceVarProblems(r *Registry, p contract.Project) contract.Problems {
	s, err := r.Settings(p.Path)
	if err != nil {
		return nil
	}
	var out contract.Problems
	for _, wf := range sortedKeys(s.Workflows) {
		for _, k := range sortedKeys(s.Workflows[wf].Vars) {
			if !connector.IsInterface(k) {
				continue
			}
			pos := contract.Position{}
			if len(s.Sources) > 0 {
				pos.File = s.Sources[len(s.Sources)-1]
			}
			out = append(out, contract.Problem{Position: pos, Field: "workflows." + wf + ".vars." + k, Warning: true,
				Message: fmt.Sprintf("project %s: var %s of %s no longer picks a connector and is skipped; remove it, and use interfaces: { %s: %v } if you need to choose", p.Name, k, wf, k, s.Workflows[wf].Vars[k])})
		}
	}
	return out
}
