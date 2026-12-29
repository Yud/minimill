package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	contract "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/lib/expr"
)

// A Tier is one place workflows, shared steps, agents and shared prompts are
// looked up in: a
// project's .minimill folder, ~/.minimill, or the built-ins. Lookups try
// tiers in order and the first match wins.
type Tier struct {
	Origin contract.Origin
	FS     fs.FS
	// Root is shown in messages and recorded as the source: the folder FS
	// reads from, or a label for built-ins.
	Root string
}

// WorkflowSet is a workflow with every child workflow it uses, directly or
// through its children, keyed by name, and the agents their steps run.
type WorkflowSet struct {
	Root      string                        `json:"root"`
	Workflows map[string]*contract.Workflow `json:"workflows"`
	Agents    map[string]*contract.Agent    `json:"agents,omitempty"`
	// Versions maps each file used to the hash of its content: see
	// contract.RunSnapshot.Versions.
	Versions map[string]string `json:"versions"`
}

// LoadOptions configure LoadWorkflow.
type LoadOptions struct {
	// Actions looks up a connector action: whether it exists, and whether
	// it has effects outside the laptop. Nil leaves connector actions
	// unchecked and treats them as not outward. Minimill's own git
	// actions are always known, and git.push is outward.
	Actions func(name string) (outward, ok bool)
	// Events looks up an event type and its payload schema, for route
	// steps. Nil leaves events unchecked.
	Events func(name string) (payload json.RawMessage, ok bool)
	// AgentTools reports whether a connector tool exists, for agents' and
	// agent steps' tools. Nil leaves tools unchecked.
	AgentTools func(name string) bool
}

// reservedIDs can't be used as step ids: Core adds a step named prepare
// before the first step that needs the workspace.
var reservedIDs = map[string]bool{"prepare": true}

// LoadWorkflow loads a workflow and its child workflows by name from tiers,
// pastes in shared steps, reads prompt and schema files, parses every
// template, and checks the workflow rules. Problems include
// warnings; the set is nil when there are errors.
func LoadWorkflow(tiers []Tier, name string, opts LoadOptions) (*WorkflowSet, contract.Problems) {
	set, problems := loadWorkflow(tiers, name, opts)
	if problems.Errors() != nil {
		return nil, problems
	}
	return set, problems
}

// loadWorkflow keeps the parsed metadata even if validation finds problems.
func loadWorkflow(tiers []Tier, name string, opts LoadOptions) (*WorkflowSet, contract.Problems) {
	l := &wfLoader{tiers: tiers, opts: opts, set: &WorkflowSet{Root: name, Workflows: map[string]*contract.Workflow{}, Versions: map[string]string{}}}
	l.schemas()
	if l.problems.Errors() != nil {
		return nil, l.problems
	}
	l.workflow(name, nil, contract.Position{})
	l.markPreparation()
	l.set.Agents = l.agents(l.set)
	return l.set, l.problems
}

// markPreparation records where each loaded workflow prepares the
// workspace, for the editor to show.
func (l *wfLoader) markPreparation() {
	for _, wf := range l.set.Workflows {
		wf.PreparesAt = contract.PreparesAt(wf, l.set.Workflows)
	}
}

type wfLoader struct {
	tiers    []Tier
	opts     LoadOptions
	set      *WorkflowSet
	problems contract.Problems
	// loading is the chain of workflows being loaded, to catch cycles.
	loading     []string
	wf          *jsonschema.Schema
	shared      *jsonschema.Schema
	agentSchema *jsonschema.Schema
}

func (l *wfLoader) schemas() {
	c := jsonschema.NewCompiler()
	for name, b := range Schemas() {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
		if err == nil {
			err = c.AddResource(schemaURL(name), doc)
		}
		if err != nil {
			l.problems = append(l.problems, contract.Problem{Message: fmt.Sprintf("schema %s: %v", name, err)})
			return
		}
	}
	var err error
	if l.wf, err = c.Compile(schemaURL("workflow.json")); err == nil {
		if l.shared, err = c.Compile(schemaURL("shared_step.json")); err == nil {
			l.agentSchema, err = c.Compile(schemaURL("agent.json"))
		}
	}
	if err != nil {
		l.problems = append(l.problems, contract.Problem{Message: err.Error()})
	}
}

func (l *wfLoader) add(pos contract.Position, field, format string, args ...any) {
	l.problems = append(l.problems, contract.Problem{Position: pos, Field: field, Message: fmt.Sprintf(format, args...)})
}

func (l *wfLoader) warn(pos contract.Position, field, format string, args ...any) {
	l.problems = append(l.problems, contract.Problem{Position: pos, Field: field, Message: fmt.Sprintf(format, args...), Warning: true})
}

// find returns the first tier holding file.
func (l *wfLoader) find(file string) (Tier, []byte, bool) {
	for _, t := range l.tiers {
		b, err := fs.ReadFile(t.FS, file)
		if err == nil {
			return t, b, true
		}
	}
	return Tier{}, nil, false
}

// workflow loads one workflow into the set, once. from is the uses step
// that called it, for messages.
func (l *wfLoader) workflow(name string, from *contract.Position, at contract.Position) *contract.Workflow {
	if wf, ok := l.set.Workflows[name]; ok {
		return wf
	}
	if i := slices.Index(l.loading, name); i >= 0 {
		l.add(at, "uses", "workflow %s uses itself: %s", name, strings.Join(append(l.loading[i:], name), " → "))
		return nil
	}
	file := path.Join("workflows", name, "workflow.yaml")
	tier, data, ok := l.find(file)
	if ok && tier.Origin != contract.OriginBuiltin && reservedDefinition("workflow:"+name) {
		l.add(contract.Position{File: path.Join(tier.Root, file)}, "name", "workflow %s is reserved by Minimill", name)
		return nil
	}
	if !ok {
		if from == nil {
			l.add(contract.Position{}, "", "workflow %s not found in %s. Use Import to add it", name, l.where())
		} else {
			l.add(*from, "uses", "workflow %s not found in %s. Use Import to add it", name, l.where())
		}
		return nil
	}
	l.loading = append(l.loading, name)
	defer func() { l.loading = l.loading[:len(l.loading)-1] }()

	dir := path.Join(tier.Root, "workflows", name)
	if h, err := hashDir(tier.FS, path.Join("workflows", name)); err == nil {
		l.set.Versions["workflow:"+name] = h
	} else {
		l.add(contract.Position{File: dir}, "", "%v", err)
	}
	yf, problems := parseYAML(path.Join(tier.Root, file), data, l.wf)
	if problems != nil {
		l.problems = append(l.problems, problems...)
		return nil
	}
	l.problems = append(l.problems, yf.warnings...)
	doc, _ := yf.doc.(map[string]any)
	wf := &contract.Workflow{
		Name:        str(doc["name"]),
		ID:          str(doc["id"]),
		Description: str(doc["description"]),
		Source:      contract.Source{Origin: tier.Origin, Path: dir},
	}
	if wf.Name != name {
		l.add(yf.pos([]string{"name"}), "name", "is %q, but the folder is %q; they must match", wf.Name, name)
	}
	wf.Inputs = l.inputs(yf, doc["inputs"], []string{"inputs"})
	for _, k := range yf.keys([]string{"vars"}) {
		value := doc["vars"].(map[string]any)[k]
		v := contract.Var{Name: k}
		if m, ok := value.(map[string]any); ok {
			def, declares := m["default"]
			for key := range m {
				declares = declares && (key == "default" || key == "label" || key == "description")
			}
			if declares {
				value, v.Label, v.Description = def, str(m["label"]), str(m["description"])
			}
		}
		v.Default = plainJSON(value)
		wf.Vars = append(wf.Vars, v)
	}
	if ws, ok := doc["workspace"].(map[string]any); ok {
		wf.Workspace = str(ws["source"])
		wf.WorkspaceBase = str(ws["base"])
		l.templates(yf, ws["base"], []string{"workspace", "base"}, "base")
		wf.WorkspaceBranch = str(ws["branch"])
		l.templates(yf, ws["branch"], []string{"workspace", "branch"}, "branch")
	}
	if o, ok := doc["outcomes"].(map[string]any); ok {
		wf.Outcomes = map[string]string{}
		for k, v := range o {
			wf.Outcomes[k] = str(v)
		}
	}
	if o, ok := doc["output"].(map[string]any); ok {
		wf.Output = plainJSON(o).(map[string]any)
		l.templates(yf, wf.Output, []string{"output"}, "output")
	}

	c := &wfCheck{l: l, wf: wf, tier: tier, dir: path.Join("workflows", name), ids: map[string]contract.Position{}}
	for i, raw := range doc["steps"].([]any) {
		loc := []string{"steps", strconv.Itoa(i)}
		if s := c.step(yf, raw.(map[string]any), loc, i); s != nil {
			wf.Steps = append(wf.Steps, *s)
		}
	}
	c.outcomeRefs(yf, doc)
	l.set.Workflows[name] = wf
	return wf
}

func (l *wfLoader) where() string {
	var roots []string
	for _, t := range l.tiers {
		if !slices.Contains(roots, t.Root) { // a project's accepted and live files share a folder
			roots = append(roots, t.Root)
		}
	}
	return strings.Join(roots, ", ")
}

// inputs reads an inputs map in file order and checks defaults.
func (l *wfLoader) inputs(yf *yamlFile, raw any, loc []string) []contract.Input {
	m, _ := raw.(map[string]any)
	var out []contract.Input
	for _, k := range yf.keys(loc) {
		d, _ := m[k].(map[string]any)
		in := contract.Input{Name: k, Type: str(d["type"]), Label: str(d["label"]), Description: str(d["description"])}
		in.Required, _ = d["required"].(bool)
		for _, v := range asSlice(d["values"]) {
			if option, ok := v.(map[string]any); ok {
				value := str(option["value"])
				in.Values = append(in.Values, value)
				if in.Options == nil {
					in.Options = map[string]contract.InputOption{}
				}
				in.Options[value] = contract.InputOption{Label: str(option["label"]), Description: str(option["description"])}
			} else {
				in.Values = append(in.Values, str(v))
			}
		}
		at := append(append([]string{}, loc...), k)
		pos, field := yf.pos(at), fieldPath(at)
		if in.Type == "enum" && len(in.Values) == 0 {
			l.add(pos, field, "an enum input needs values")
		}
		if in.Type != "enum" && len(in.Values) > 0 {
			l.add(pos, field, "values are only for enum inputs")
		}
		if def, ok := d["default"]; ok {
			in.HasDefault, in.Default = true, plainJSON(def)
			if in.Required {
				l.add(pos, field, "a required input can't have a default")
			}
			if err := checkInputValue(in, in.Default); err != nil && in.Default != nil {
				l.add(pos, field+".default", "%v", err)
			}
		}
		out = append(out, in)
	}
	return out
}

// checkInputValue checks a value against an input's type.
func checkInputValue(in contract.Input, v any) error {
	ok := true
	switch in.Type {
	case "string":
		_, ok = v.(string)
	case "number":
		switch v.(type) {
		// int is what a trigger's {{ event.payload.number }} renders to.
		case int, int64, float64, json.Number:
		default:
			ok = false
		}
	case "boolean":
		_, ok = v.(bool)
	case "enum":
		s, isStr := v.(string)
		ok = isStr && slices.Contains(in.Values, s)
		if isStr && !ok {
			return fmt.Errorf("%q isn't one of %s", s, strings.Join(in.Values, ", "))
		}
	case "object":
		_, ok = v.(map[string]any)
	}
	if !ok {
		return fmt.Errorf("must be a %s", in.Type)
	}
	return nil
}

// templates parses every string holding template syntax in v.
func (l *wfLoader) templates(yf *yamlFile, v any, loc []string, field string) {
	switch v := v.(type) {
	case string:
		if expr.HasTemplate(v) {
			if _, err := expr.Parse(v); err != nil {
				l.add(yf.pos(loc), fieldPath(loc), "%v", err)
			}
		}
	case map[string]any:
		for k, x := range v {
			l.templates(yf, x, append(append([]string{}, loc...), k), field)
		}
	case []any:
		for i, x := range v {
			l.templates(yf, x, append(append([]string{}, loc...), strconv.Itoa(i)), field)
		}
	}
}

// wfCheck builds and checks one workflow's steps.
type wfCheck struct {
	l    *wfLoader
	wf   *contract.Workflow
	tier Tier
	dir  string // the workflow's folder inside its tier
	ids  map[string]contract.Position
}

// stepKinds are the keys that give a step its kind, apart from end.
var stepKinds = []string{"agent", "shell", "action", "ask_human", "branch", "uses", "route"}

// kindFields lists which fields go with which kind.
var kindFields = map[string][]string{
	"prompt": {"agent"}, "prompt_file": {"agent"}, "output_schema": {"agent"}, "permissions": {"agent"}, "tools": {"agent"},
	"env": {"shell"}, "allow_failure": {"shell"},
	"with":   {"action", "uses"},
	"repeat": {"uses"},
	"retry":  {"agent", "shell", "action"}, "timeout": {"agent", "shell", "action"},
	"stall_timeout": {"agent"},
}

// step builds one top-level step. Steps pasted from a shared step are read
// from the shared step's file.
func (c *wfCheck) step(yf *yamlFile, raw map[string]any, loc []string, index int) *contract.Step {
	pos := yf.pos(loc)
	id := str(raw["id"])
	if shared := str(raw["step"]); shared != "" {
		return c.pasted(yf, raw, loc, shared)
	}
	s := c.build(yf, raw, loc, "", false)
	if s == nil {
		return nil
	}
	if id == "" {
		if s.Kind != contract.KindEnd {
			c.l.add(pos, fieldPath(loc), "a step needs an id")
			return nil
		}
		id = fmt.Sprintf("_end%d", index+1) // can't clash: ids start with a letter
	}
	s.ID = id
	c.claim(id, pos, fieldPath(loc)+".id")
	c.cases(s)
	return s
}

// claim records a step id, reporting duplicates and reserved ids.
func (c *wfCheck) claim(id string, pos contract.Position, field string) {
	if reservedIDs[id] {
		c.l.add(pos, field, "%q is reserved: Minimill gives that id to the step that prepares the workspace", id)
	}
	if prev, ok := c.ids[id]; ok {
		c.l.add(pos, field, "id %q is already used at line %d", id, prev.Line)
		return
	}
	c.ids[id] = pos
}

// cases gives branch case steps their ids.
func (c *wfCheck) cases(s *contract.Step) {
	for i := range s.Branch {
		if cs := s.Branch[i].Step; cs != nil {
			cs.ID = fmt.Sprintf("%s.case%d", s.ID, i+1)
		}
	}
}

// build reads a step or a branch case: its kind, the kind's fields, and its
// templates. inCase limits the kinds to those a case may run.
func (c *wfCheck) build(yf *yamlFile, raw map[string]any, loc []string, sharedName string, inCase bool) *contract.Step {
	pos, field := yf.pos(loc), fieldPath(loc)
	var kinds []string
	for _, k := range stepKinds {
		if _, ok := raw[k]; ok {
			kinds = append(kinds, k)
		}
	}
	s := &contract.Step{Name: str(raw["name"]), End: str(raw["end"]), Pos: pos}
	switch {
	case len(kinds) > 1:
		c.l.add(pos, field, "a step has one kind, but this one has %s", strings.Join(kinds, " and "))
		return nil
	case len(kinds) == 0 && s.End == "":
		if inCase {
			return s // a case that does nothing is checked by the caller
		}
		c.l.add(pos, field, "a step needs a kind: one of %s, or end", strings.Join(stepKinds, ", "))
		return nil
	case len(kinds) == 0:
		s.Kind = contract.KindEnd
	default:
		s.Kind = kinds[0]
	}
	if inCase && s.Kind == contract.KindBranch {
		c.l.add(pos, field, "a branch case can't hold another branch; use a child workflow")
		return nil
	}
	if s.Kind == contract.KindRoute && (inCase || sharedName != "") {
		c.l.add(pos, field, "a route step waits for events, so it goes at the top level of a workflow, not in a branch case or a shared step")
		return nil
	}
	for f, allowed := range kindFields {
		if _, ok := raw[f]; ok && !slices.Contains(allowed, s.Kind) {
			c.l.add(yf.pos(append(append([]string{}, loc...), f)), field+"."+f, "isn't a field of %s steps", s.Kind)
		}
	}
	if s.End != "" {
		c.outcome(s.End, yf.pos(append(append([]string{}, loc...), "end")), field+".end", sharedName)
	}
	sub := func(k string) []string { return append(append([]string{}, loc...), k) }

	switch s.Kind {
	case contract.KindAgent:
		s.Agent = c.agent(yf, raw, loc)
	case contract.KindShell:
		s.Shell = &contract.ShellStep{Command: str(raw["shell"])}
		s.Shell.AllowFailure, _ = raw["allow_failure"].(bool)
		c.shellCommand(yf, s.Shell.Command, sub("shell"))
		if env, ok := raw["env"].(map[string]any); ok {
			s.Shell.Env = map[string]string{}
			for k, v := range env {
				s.Shell.Env[k] = fmt.Sprint(plainJSON(v))
			}
			c.l.templates(yf, env, sub("env"), "env")
		}
	case contract.KindAction:
		s.Action = &contract.ActionStep{Name: str(raw["action"]), With: withMap(raw["with"])}
		switch {
		case strings.HasPrefix(s.Action.Name, "git."):
			if _, ok := contract.GitActions[s.Action.Name]; !ok {
				c.l.add(yf.pos(sub("action")), field+".action", "unknown git action %q; Minimill has git.merge and git.push", s.Action.Name)
			}
			for k := range s.Action.With {
				switch {
				case s.Action.Name == "git.merge":
					c.l.add(yf.pos(sub("with")), field+".with", "git.merge takes no inputs, not %q", k)
				case k != "message":
					c.l.add(yf.pos(sub("with")), field+".with", "git.push takes only message, not %q", k)
				}
			}
		case c.l.opts.Actions != nil:
			if _, ok := c.l.opts.Actions(s.Action.Name); !ok {
				c.l.add(yf.pos(sub("action")), field+".action", "unknown action %q: no connector provides it", s.Action.Name)
			}
		}
		c.l.templates(yf, s.Action.With, sub("with"), "with")
	case contract.KindAskHuman:
		s.AskHuman = c.askHuman(yf, raw["ask_human"].(map[string]any), sub("ask_human"), sharedName)
	case contract.KindBranch:
		s.Branch = c.branch(yf, raw["branch"].([]any), sub("branch"), sharedName)
	case contract.KindUses:
		s.Uses = c.uses(yf, raw, loc)
	case contract.KindRoute:
		s.Route = c.route(yf, raw["route"].(map[string]any), sub("route"))
	}
	if r, ok := raw["retry"].(map[string]any); ok {
		s.Retry = &contract.Retry{Backoff: str(r["backoff"]), MaxBackoff: str(r["max_backoff"]), Within: str(r["within"])}
		if n, ok := plainJSON(r["attempts"]).(int64); ok {
			s.Retry.Attempts = int(n)
		}
		s.Retry.Factor = toFloat(plainJSON(r["factor"]))
		for _, d := range []string{"backoff", "max_backoff", "within"} {
			c.duration(yf, str(r[d]), append(sub("retry"), d))
		}
	}
	s.Timeout = str(raw["timeout"])
	c.duration(yf, s.Timeout, sub("timeout"))
	s.StallTimeout = str(raw["stall_timeout"])
	c.duration(yf, s.StallTimeout, sub("stall_timeout"))
	c.createsAndNotify(yf, s, raw, loc)
	return s
}

// createsAndNotify reads a step's creates: and notify:.
func (c *wfCheck) createsAndNotify(yf *yamlFile, s *contract.Step, raw map[string]any, loc []string) {
	sub := func(k string) []string { return append(append([]string{}, loc...), k) }
	for _, k := range []string{"creates", "notify"} {
		if _, ok := raw[k]; ok && s.Kind == contract.KindEnd {
			c.l.add(yf.pos(sub(k)), fieldPath(sub(k)), "an end step does nothing, so it can't create resources or notify")
			return
		}
	}
	if list, ok := raw["creates"].(string); ok {
		// One expression that gives the list, checked when the run renders it.
		s.CreatesList = list
		c.l.templates(yf, list, sub("creates"), "creates")
	}
	for i, x := range asSlice(raw["creates"]) {
		m, _ := x.(map[string]any)
		at := append(sub("creates"), strconv.Itoa(i))
		cr := contract.Created{Title: str(m["title"]), URL: str(m["url"]), File: str(m["file"])}
		s.Creates = append(s.Creates, cr)
		c.l.templates(yf, m, at, "creates")
		switch {
		case cr.URL != "" && cr.File != "":
			c.l.add(yf.pos(at), fieldPath(at), "an item has url or file, not both")
		case cr.URL == "" && cr.File == "":
			c.l.add(yf.pos(at), fieldPath(at), "an item needs a url (a link) or a file (a path in the workspace)")
		case cr.File != "":
			c.workspaceFile(yf, cr.File, append(at, "file"))
		}
		c.httpsLink(yf, cr.URL, append(at, "url"))
	}
	if m, ok := raw["notify"].(map[string]any); ok {
		s.Notify = &contract.Notify{Title: str(m["title"]), Body: str(m["body"]), Link: str(m["link"])}
		c.l.templates(yf, m, sub("notify"), "notify")
		c.httpsLink(yf, s.Notify.Link, append(sub("notify"), "link"))
	}
}

// httpsLink checks a link written without templates: it must be https.
// One with templates is checked when the run renders it.
func (c *wfCheck) httpsLink(yf *yamlFile, link string, loc []string) {
	if link != "" && !expr.HasTemplate(link) && !strings.HasPrefix(link, "https://") {
		c.l.add(yf.pos(loc), fieldPath(loc), "%q isn't an https link", link)
	}
}

// workspaceFile checks a file path written without templates: it must be
// relative and stay inside the workspace. The run checks it again, with
// symlinks resolved.
func (c *wfCheck) workspaceFile(yf *yamlFile, file string, loc []string) {
	if expr.HasTemplate(file) {
		return
	}
	if clean := path.Clean(file); path.IsAbs(file) || clean == ".." || strings.HasPrefix(clean, "../") {
		c.l.add(yf.pos(loc), fieldPath(loc), "%q must be a path inside the workspace", file)
	}
}

func (c *wfCheck) duration(yf *yamlFile, d string, loc []string) {
	if d == "" {
		return
	}
	if v, err := time.ParseDuration(d); err != nil || v <= 0 {
		c.l.add(yf.pos(loc), fieldPath(loc), "%q isn't a duration such as 30s, 2m or 1h", d)
	}
}

// outcome checks that an end names one of the workflow's outcomes.
func (c *wfCheck) outcome(o string, pos contract.Position, field, sharedName string) {
	if _, ok := c.wf.Outcomes[o]; ok {
		return
	}
	known := sortedKeys(c.wf.Outcomes)
	where := ""
	if sharedName != "" {
		where = fmt.Sprintf(" (shared step %s ends with it, so the workflow using it must declare it)", sharedName)
	}
	if len(known) == 0 {
		c.l.add(pos, field, "outcome %q isn't in the workflow's outcomes, which has none%s", o, where)
		return
	}
	c.l.add(pos, field, "outcome %q isn't in the workflow's outcomes (%s)%s", o, strings.Join(known, ", "), where)
}

func (c *wfCheck) agent(yf *yamlFile, raw map[string]any, loc []string) *contract.AgentStep {
	sub := func(k string) []string { return append(append([]string{}, loc...), k) }
	a := &contract.AgentStep{Agent: str(raw["agent"]), Prompt: str(raw["prompt"]), PromptFile: str(raw["prompt_file"])}
	switch {
	case a.Prompt != "" && a.PromptFile != "":
		c.l.add(yf.pos(sub("prompt")), fieldPath(sub("prompt")), "use prompt or prompt_file, not both")
	case a.Prompt == "" && a.PromptFile == "":
		c.l.add(yf.pos(loc), fieldPath(loc), "an agent step needs a prompt or a prompt_file")
	case a.PromptFile != "":
		b, ok := c.file(yf, a.PromptFile, sub("prompt_file"), true)
		a.Prompt = string(b)
		if !ok {
			return a
		}
	}
	if _, err := expr.Parse(a.Prompt); err != nil {
		f := sub("prompt")
		if a.PromptFile != "" {
			f = sub("prompt_file")
			err = fmt.Errorf("%s: %w", a.PromptFile, err)
		}
		c.l.add(yf.pos(f), fieldPath(f), "%v", err)
	}
	if file := str(raw["output_schema"]); file != "" {
		a.OutputSchemaFile = file
		if b, ok := c.file(yf, file, sub("output_schema"), false); ok {
			a.OutputSchema = c.outputSchema(yf, b, file, sub("output_schema"))
		}
	}
	if p, ok := raw["permissions"].(map[string]any); ok {
		a.Permissions = plainJSON(p).(map[string]any)
	}
	a.Tools = c.l.tools(yf, raw["tools"], sub("tools"), 0)
	return a
}

// tools reads an agent's or agent step's tools and checks that each names
// a connector tool. line is added to each problem's line, for front matter.
func (l *wfLoader) tools(yf *yamlFile, v any, loc []string, line int) []string {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(list))
	for i, t := range list {
		name := str(t)
		out = append(out, name)
		if l.opts.AgentTools != nil && !l.opts.AgentTools(name) {
			at := append(append([]string{}, loc...), strconv.Itoa(i))
			p := yf.pos(at)
			if p.Line > 0 {
				p.Line += line
			}
			l.add(p, fieldPath(at), "unknown tool %q: no connector offers it to agents", name)
		}
	}
	return out
}

// file reads a file named in a step: relative to the workflow's folder, or
// for prompts, shared/… from the shared prompts folder.
func (c *wfCheck) file(yf *yamlFile, name string, loc []string, prompt bool) ([]byte, bool) {
	clean := path.Clean(name)
	if !fs.ValidPath(clean) || strings.HasPrefix(name, "/") {
		c.l.add(yf.pos(loc), fieldPath(loc), "%q must be a relative path inside the workflow's folder", name)
		return nil, false
	}
	if prompt && strings.HasPrefix(clean, "shared/") {
		file := path.Join("prompts", strings.TrimPrefix(clean, "shared/"))
		if _, b, ok := c.l.find(file); ok {
			c.l.set.Versions["prompt:"+strings.TrimPrefix(clean, "shared/")] = hashBytes(b)
			return b, true
		}
		c.l.add(yf.pos(loc), fieldPath(loc), "shared prompt %s not found in %s. Use Import to add it", file, c.l.where())
		return nil, false
	}
	if c.dir == "" {
		c.l.add(yf.pos(loc), fieldPath(loc), "a shared step has no folder of its own: write the prompt inline, or use a shared prompt (shared/…)")
		return nil, false
	}
	b, err := fs.ReadFile(c.tier.FS, path.Join(c.dir, clean))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			err = errors.New("not found")
			if prompt {
				err = errors.New("not found. Use Import to add the workflow with its prompt")
			}
		}
		c.l.add(yf.pos(loc), fieldPath(loc), "%s: %v", path.Join(c.tier.Root, c.dir, clean), err)
		return nil, false
	}
	return b, true
}

func (c *wfCheck) outputSchema(yf *yamlFile, b []byte, file string, loc []string) map[string]any {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err == nil {
		comp := jsonschema.NewCompiler()
		if err = comp.AddResource("output.json", doc); err == nil {
			_, err = comp.Compile("output.json")
		}
	}
	if err != nil {
		c.l.add(yf.pos(loc), fieldPath(loc), "%s isn't a valid JSON Schema: %v", file, err)
		return nil
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		c.l.add(yf.pos(loc), fieldPath(loc), "%s must be a JSON object", file)
	}
	return m
}

// shellAllowed are the only names a shell command may use: values from your
// config and the start form, never ticket text or step outputs.
var shellAllowed = map[string]bool{"repo": true, "vars": true}

func (c *wfCheck) shellCommand(yf *yamlFile, cmd string, loc []string) {
	if !expr.HasTemplate(cmd) {
		return
	}
	t, err := expr.Parse(cmd)
	if err != nil {
		c.l.add(yf.pos(loc), fieldPath(loc), "%v", err)
		return
	}
	var bad []string
	for _, n := range t.Names() {
		if !shellAllowed[n] {
			bad = append(bad, n)
		}
	}
	if len(bad) > 0 {
		c.l.add(yf.pos(loc), fieldPath(loc), "a shell command may use only repo.* and vars.*, not %s; pass other values through env: and use \"$NAME\"", strings.Join(bad, ", "))
	}
}

func (c *wfCheck) askHuman(yf *yamlFile, raw map[string]any, loc []string, sharedName string) *contract.AskHumanStep {
	sub := func(k string) []string { return append(append([]string{}, loc...), k) }
	a := &contract.AskHumanStep{Message: str(raw["message"])}
	c.l.templates(yf, a.Message, sub("message"), "message")
	for i, v := range asSlice(raw["show"]) {
		a.Show = append(a.Show, str(v))
		c.l.templates(yf, v, append(sub("show"), strconv.Itoa(i)), "show")
	}
	seen := map[string]bool{}
	for i, v := range asSlice(raw["choices"]) {
		at := append(sub("choices"), strconv.Itoa(i))
		var ch contract.Choice
		switch v := v.(type) {
		case string:
			ch.Name = v
		case map[string]any:
			for k, x := range v {
				ch.Name = k
				if m, ok := x.(map[string]any); ok {
					ch.End = str(m["end"])
				}
			}
		}
		if ch.Name == "abort" {
			c.l.add(yf.pos(at), fieldPath(at), "abort is always offered; don't list it")
			continue
		}
		if seen[ch.Name] {
			c.l.add(yf.pos(at), fieldPath(at), "choice %q is listed twice", ch.Name)
		}
		seen[ch.Name] = true
		if ch.End != "" {
			c.outcome(ch.End, yf.pos(at), fieldPath(at)+".end", sharedName)
		}
		a.Choices = append(a.Choices, ch)
	}
	return a
}

func (c *wfCheck) branch(yf *yamlFile, raw []any, loc []string, sharedName string) []contract.Case {
	var out []contract.Case
	for i, r := range raw {
		at := append(append([]string{}, loc...), strconv.Itoa(i))
		m := r.(map[string]any)
		cs := contract.Case{Name: str(m["name"]), When: str(m["when"])}
		cs.Else, _ = m["else"].(bool)
		pos, field := yf.pos(at), fieldPath(at)
		switch {
		case cs.Else && cs.When != "":
			c.l.add(pos, field, "a case has when or else, not both")
		case !cs.Else && cs.When == "":
			c.l.add(pos, field, "a case needs when (a condition) or else: true")
		case cs.Else && i != len(raw)-1:
			c.l.add(pos, field, "the else case must come last")
		case cs.When != "":
			if _, err := expr.ParseExpr(cs.When); err != nil {
				c.l.add(yf.pos(append(at, "when")), field+".when", "%v", err)
			}
		}
		step := c.build(yf, m, at, sharedName, true)
		if step == nil {
			continue
		}
		cs.End = step.End
		if step.Kind == "" || step.Kind == contract.KindEnd {
			if cs.End == "" {
				c.l.add(pos, field, "a case needs something to do: a step, uses, ask_human or end")
			}
		} else {
			step.End = "" // the case's end applies after its step
			cs.Step = step
		}
		out = append(out, cs)
	}
	return out
}

func (c *wfCheck) uses(yf *yamlFile, raw map[string]any, loc []string) *contract.UsesStep {
	sub := func(k string) []string { return append(append([]string{}, loc...), k) }
	u := &contract.UsesStep{Workflow: str(raw["uses"]), With: withMap(raw["with"])}
	c.l.templates(yf, u.With, sub("with"), "with")
	if r, ok := raw["repeat"].(map[string]any); ok {
		u.Repeat = &contract.Repeat{Until: str(r["until"]), Max: plainJSON(r["max"])}
		if _, err := expr.ParseExpr(u.Repeat.Until); err != nil {
			c.l.add(yf.pos(append(sub("repeat"), "until")), fieldPath(sub("repeat"))+".until", "%v", err)
		}
		if m, ok := u.Repeat.Max.(string); ok {
			if !expr.HasTemplate(m) {
				c.l.add(yf.pos(append(sub("repeat"), "max")), fieldPath(sub("repeat"))+".max", "max is a number or a template such as \"{{ vars.rounds }}\"")
			} else {
				c.l.templates(yf, m, append(sub("repeat"), "max"), "max")
			}
		}
	}
	pos := yf.pos(sub("uses"))
	child := c.l.workflow(u.Workflow, &pos, pos)
	if child != nil {
		c.l.checkWith(yf, u.With, child.Inputs, sub("with"), "workflow "+u.Workflow)
		if child.Workspace != "" {
			c.l.warn(pos, fieldPath(sub("uses")), "workflow %s sets workspace: %s, which is ignored here: a child workflow uses its parent's workspace", u.Workflow, child.Workspace)
		}
		c.notRouting(child, pos, fieldPath(sub("uses")))
	}
	return u
}

// notRouting reports a child workflow with a route step: a run waits for
// events in one place, its top-level workflow.
func (c *wfCheck) notRouting(child *contract.Workflow, pos contract.Position, field string) {
	for _, s := range child.Steps {
		if s.Kind == contract.KindRoute {
			c.l.add(pos, field, "workflow %s has a route step (%s), so it can't run as a child: only a run's top-level workflow waits for events", child.Name, s.ID)
			return
		}
	}
}

// longDuration checks a route step's duration, which may have days.
func (c *wfCheck) longDuration(yf *yamlFile, d string, loc []string) {
	if d == "" {
		return
	}
	if v, err := contract.ParseDuration(d); err != nil || v <= 0 {
		c.l.add(yf.pos(loc), fieldPath(loc), "%q isn't a duration such as 30m, 6h or 14d", d)
	}
}

// minEvery is the shortest timer a route case may set.
const minEvery = time.Minute

// route reads a route step and checks its contract with its children:
// every done_when outcome is one a
// child declares, children's inputs, events, and timers.
func (c *wfCheck) route(yf *yamlFile, raw map[string]any, loc []string) *contract.RouteStep {
	sub := func(k ...string) []string { return append(append([]string{}, loc...), k...) }
	rs := &contract.RouteStep{Timeout: str(raw["timeout"])}
	c.longDuration(yf, rs.Timeout, sub("timeout"))
	declared := map[string][]string{} // outcome → children declaring it
	var children []*contract.Workflow
	for i, x := range asSlice(raw["on"]) {
		m := x.(map[string]any)
		at := sub("on", strconv.Itoa(i))
		atf := func(k string) []string { return append(append([]string{}, at...), k) }
		rc := contract.RouteCase{Event: str(m["event"]), If: str(m["if"]), Every: str(m["every"]), Run: str(m["run"]), With: withMap(m["with"])}
		switch {
		case rc.Every != "":
			if rc.If != "" {
				c.l.add(yf.pos(atf("if")), fieldPath(atf("if")), "a timer has no event to test: if: is only for event cases")
			}
			if d, err := contract.ParseDuration(rc.Every); err == nil && d < minEvery {
				c.l.add(yf.pos(atf("every")), fieldPath(atf("every")), "%s is too often: a timer fires at most once a minute", rc.Every)
			} else {
				c.longDuration(yf, rc.Every, atf("every"))
			}
		case c.l.opts.Events != nil:
			payload, ok := c.l.opts.Events(rc.Event)
			if !ok {
				c.l.add(yf.pos(atf("event")), fieldPath(atf("event")), "unknown event %q: no connector or interface reports it", rc.Event)
				break
			}
			// The fields if: and with: read from the event, against its
			// payload schema.
			if rc.If != "" {
				for _, msg := range expr.EventPathProblems(rc.Event, payload, rc.If, true) {
					c.l.add(yf.pos(atf("if")), fieldPath(atf("if")), "%s", msg)
				}
			}
			for _, k := range sortedKeys(rc.With) {
				if s, ok := rc.With[k].(string); ok && expr.HasTemplate(s) {
					at := append(atf("with"), k)
					for _, msg := range expr.EventPathProblems(rc.Event, payload, s, false) {
						c.l.add(yf.pos(at), fieldPath(at), "%s", msg)
					}
				}
			}
		}
		if rc.If != "" {
			if _, err := expr.ParseExpr(rc.If); err != nil {
				c.l.add(yf.pos(atf("if")), fieldPath(atf("if")), "%v", err)
			}
		}
		c.l.templates(yf, rc.With, atf("with"), "with")
		pos := yf.pos(atf("run"))
		if child := c.l.workflow(rc.Run, &pos, pos); child != nil {
			rc.RunID = child.ID
			c.l.checkWith(yf, rc.With, child.Inputs, atf("with"), "workflow "+rc.Run)
			c.notRouting(child, pos, fieldPath(atf("run")))
			for _, o := range []string{contract.OutcomeTimedOut, contract.OutcomeMarkedDone} {
				if _, ok := child.Outcomes[o]; ok {
					c.l.add(pos, fieldPath(atf("run")), "workflow %s declares the outcome %s, which a route step keeps for itself; rename it", rc.Run, o)
				}
			}
			if !slices.Contains(children, child) {
				children = append(children, child)
				for o := range child.Outcomes {
					declared[o] = append(declared[o], child.Name)
				}
			}
		}
		rs.On = append(rs.On, rc)
	}
	for i, x := range asSlice(raw["done_when"]) {
		o := str(x)
		at := sub("done_when", strconv.Itoa(i))
		rs.DoneWhen = append(rs.DoneWhen, o)
		switch {
		case o == contract.OutcomeTimedOut || o == contract.OutcomeMarkedDone:
			c.l.add(yf.pos(at), fieldPath(at), "%s isn't a child's outcome: the route step ends with it on its own (the timeout, or Mark done)", o)
		case len(declared[o]) == 0 && len(children) > 0:
			var has []string
			for _, ch := range children {
				outs := sortedKeys(ch.Outcomes)
				if len(outs) == 0 {
					has = append(has, ch.Name+" has none")
				} else {
					has = append(has, ch.Name+" has "+strings.Join(outs, ", "))
				}
			}
			c.l.add(yf.pos(at), fieldPath(at), "%s isn't an outcome of any child here (%s), so no child can end the route with it", o, strings.Join(has, "; "))
		}
	}
	return rs
}

// checkWith checks a step's with: against the inputs it fills.
func (l *wfLoader) checkWith(yf *yamlFile, with map[string]any, inputs []contract.Input, loc []string, what string) {
	pos, field := yf.pos(loc), fieldPath(loc)
	declared := map[string]contract.Input{}
	for _, in := range inputs {
		declared[in.Name] = in
	}
	for _, k := range sortedKeys(with) {
		in, ok := declared[k]
		at := append(append([]string{}, loc...), k)
		if !ok {
			l.add(yf.pos(at), fieldPath(at), "%s has no input %q", what, k)
			continue
		}
		if s, isStr := with[k].(string); !(isStr && expr.HasTemplate(s)) {
			if err := checkInputValue(in, with[k]); err != nil && with[k] != nil {
				l.add(yf.pos(at), fieldPath(at), "%v", err)
			}
		}
	}
	for _, in := range inputs {
		if _, ok := with[in.Name]; !ok && in.Required {
			l.add(pos, field, "%s needs input %q", what, in.Name)
		}
	}
}

// pasted reads a shared step and pastes it in under the caller's id.
func (c *wfCheck) pasted(yf *yamlFile, raw map[string]any, loc []string, name string) *contract.Step {
	pos, field := yf.pos(loc), fieldPath(loc)
	id := str(raw["id"])
	if id == "" {
		c.l.add(pos, field, "a step needs an id")
		return nil
	}
	c.claim(id, pos, field+".id")
	for k := range raw {
		if k != "id" && k != "step" && k != "with" && k != "name" {
			c.l.add(yf.pos(append(append([]string{}, loc...), k)), field+"."+k, "a step: line takes only id, name and with; the rest is in the shared step")
		}
	}
	file := path.Join("steps", name+".yaml")
	tier, data, ok := c.l.find(file)
	if !ok {
		c.l.add(yf.pos(append(append([]string{}, loc...), "step")), field+".step", "shared step %s not found in %s. Use Import to add it", name, c.l.where())
		return nil
	}
	c.l.set.Versions["step:"+name] = hashBytes(data)
	syf, problems := parseYAML(path.Join(tier.Root, file), data, c.l.shared)
	if problems != nil {
		c.l.problems = append(c.l.problems, problems...)
		return nil
	}
	c.l.problems = append(c.l.problems, syf.warnings...)
	sdoc := syf.doc.(map[string]any)
	inner, _ := sdoc["step"].(map[string]any)
	for _, k := range []string{"id", "step"} {
		if _, ok := inner[k]; ok {
			msg := "a shared step doesn't set its id; the workflow using it does"
			if k == "step" {
				msg = "a shared step can't paste in another shared step"
			}
			c.l.add(syf.pos([]string{"step", k}), "step."+k, "%s", msg)
		}
	}
	inputs := c.l.inputs(syf, sdoc["inputs"], []string{"inputs"})
	with := withMap(raw["with"])
	c.l.templates(yf, with, append(append([]string{}, loc...), "with"), "with")
	c.l.checkWith(yf, with, inputs, append(append([]string{}, loc...), "with"), "shared step "+name)

	// The shared step's own fields are read in its file, without the
	// workflow's folder: shared steps can't read files.
	sc := &wfCheck{l: c.l, wf: c.wf, tier: tier, ids: c.ids}
	s := sc.build(syf, inner, []string{"step"}, name, false)
	if s == nil {
		return nil
	}
	s.ID, s.Name = id, str(raw["name"])
	// Where the workflow pastes it, not where the shared step is written:
	// the editor points at the workflow's line.
	s.Pos = pos
	if s.Name == "" {
		s.Name = str(inner["name"])
	}
	s.Shared = &contract.SharedRef{Name: name, With: with, Inputs: inputs, Source: contract.Source{Origin: tier.Origin, Path: path.Join(tier.Root, file)}}
	c.cases(s)
	return s
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func asSlice(v any) []any {
	s, _ := v.([]any)
	return s
}

func toFloat(v any) float64 {
	switch v := v.(type) {
	case int64:
		return float64(v)
	case float64:
		return v
	}
	return 0
}

func withMap(v any) map[string]any {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	return plainJSON(m).(map[string]any)
}

// plainJSON turns the schema library's values (json.Number) into plain
// ones: int64 for whole numbers, float64 otherwise.
func plainJSON(v any) any {
	switch v := v.(type) {
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i
		}
		f, _ := v.Float64()
		return f
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, x := range v {
			out[k] = plainJSON(x)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = plainJSON(x)
		}
		return out
	}
	return v
}

// hashBytes is the content hash of one file.
func hashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// hashDir is the content hash of a folder: every file's path and content,
// in path order, so renaming a prompt changes it too.
func hashDir(fsys fs.FS, dir string) (string, error) {
	h := sha256.New()
	err := fs.WalkDir(fsys, dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s\x00%d\x00", strings.TrimPrefix(p, dir+"/"), len(b))
		h.Write(b)
		return nil
	})
	if err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// stepOutcomes is what each of a workflow's steps can end with, for
// steps.<id>.outcome: a uses step its child's outcomes, a route step its
// done_when plus the two it ends with on its own. ok is false for a step
// that never has an outcome; a missing child leaves the set unknown (nil).
func (c *wfCheck) stepOutcomes(id string) (outs []string, kind string, ok bool) {
	for _, s := range c.wf.Steps {
		if s.ID != id {
			continue
		}
		switch s.Kind {
		case contract.KindUses:
			if child := c.l.set.Workflows[s.Uses.Workflow]; child != nil {
				return sortedKeys(child.Outcomes), s.Kind, true
			}
			return nil, s.Kind, true
		case contract.KindRoute:
			return append(append([]string{}, s.Route.DoneWhen...), contract.OutcomeTimedOut, contract.OutcomeMarkedDone), s.Kind, true
		}
		return nil, s.Kind, false
	}
	return nil, "", false
}

// bareExpressions are the fields that hold a condition written without
// braces.
var bareExpressions = map[string]bool{"when": true, "if": true, "until": true}

// outcomeRefs checks every comparison of steps.<id>.outcome in the
// workflow's templates against what that step can end with, and warns about a branch on a route step's
// outcome that leaves some outcome unhandled.
func (c *wfCheck) outcomeRefs(yf *yamlFile, doc map[string]any) {
	var visit func(v any, loc []string, key string)
	visit = func(v any, loc []string, key string) {
		switch v := v.(type) {
		case string:
			var comps []expr.Comparison
			switch {
			case bareExpressions[key]:
				e, err := expr.ParseExpr(v)
				if err != nil {
					return // reported where it's parsed
				}
				comps = e.Comparisons("steps", "outcome")
			case expr.HasTemplate(v):
				t, err := expr.Parse(v)
				if err != nil {
					return
				}
				comps = t.Comparisons("steps", "outcome")
			}
			for _, cmp := range comps {
				c.outcomeRef(yf, loc, cmp)
			}
		case map[string]any:
			for k, x := range v {
				visit(x, append(append([]string{}, loc...), k), k)
			}
		case []any:
			for i, x := range v {
				visit(x, append(append([]string{}, loc...), strconv.Itoa(i)), key)
			}
		}
	}
	visit(doc["steps"], []string{"steps"}, "")
	visit(doc["output"], []string{"output"}, "")
	c.branchCoverage()
}

func (c *wfCheck) outcomeRef(yf *yamlFile, loc []string, cmp expr.Comparison) {
	pos, field := yf.pos(loc), fieldPath(loc)
	outs, kind, ok := c.stepOutcomes(cmp.Key)
	switch {
	case kind == "":
		c.l.add(pos, field, "steps.%s.outcome: there's no step %s in this workflow", cmp.Key, cmp.Key)
		return
	case !ok:
		c.l.add(pos, field, "steps.%s.outcome is always empty: %s is a %s step, and only uses and route steps end with an outcome", cmp.Key, cmp.Key, kind)
		return
	case outs == nil && kind == contract.KindUses:
		return // the child didn't load; that's reported on its own
	}
	for _, v := range cmp.Values {
		if slices.Contains(outs, v) {
			continue
		}
		if len(outs) == 0 {
			c.l.add(pos, field, "steps.%s.outcome is never %q: %s's workflow declares no outcomes", cmp.Key, v, cmp.Key)
		} else {
			c.l.add(pos, field, "steps.%s.outcome is never %q: %s can end with %s", cmp.Key, v, cmp.Key, strings.Join(outs, ", "))
		}
	}
}

// branchCoverage warns about a branch without else whose cases all test
// one route step's outcome and leave some outcome out. Doing nothing is
// sometimes what you want, so it's a warning.
func (c *wfCheck) branchCoverage() {
	for _, s := range c.wf.Steps {
		if s.Kind != contract.KindBranch || s.Shared != nil {
			continue
		}
		key := ""
		handled := map[string]bool{}
		simple := true
		for _, cs := range s.Branch {
			if cs.Else {
				simple = false
				break
			}
			e, err := expr.ParseExpr(cs.When)
			if err != nil || strings.Contains(cs.When, "!=") || strings.Contains(cs.When, "not ") {
				simple = false
				break
			}
			comps := e.Comparisons("steps", "outcome")
			if len(comps) != 1 || (key != "" && comps[0].Key != key) {
				simple = false
				break
			}
			key = comps[0].Key
			for _, v := range comps[0].Values {
				handled[v] = true
			}
		}
		if !simple || key == "" {
			continue
		}
		outs, kind, _ := c.stepOutcomes(key)
		if kind != contract.KindRoute {
			continue
		}
		var missing []string
		for _, o := range outs {
			if !handled[o] {
				missing = append(missing, o)
			}
		}
		if len(missing) > 0 {
			c.l.warn(s.Pos, s.ID, "no case handles %s ending with %s, and there's no else: the branch then does nothing", key, strings.Join(missing, ", "))
		}
	}
}
