package chief

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"

	"github.com/Yud/minimill/internal/contracts/agent"
	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
	corec "github.com/Yud/minimill/internal/contracts/core"
)

// Triggers: in a workflow's conversation,
// the chief reads the connectors' events and proposes triggers that start
// the workflow. A trigger proposal holds the whole trigger, as it would be
// saved, and the trigger as it was when proposed.

// triggerFile is GET /api/triggers.
type triggerFile struct {
	Version  string            `json:"version"`
	Triggers []configc.Trigger `json:"triggers"`
}

func readTriggers(api apiClient) (triggerFile, error) {
	b, err := api.call(http.MethodGet, "/api/triggers", nil)
	if err != nil {
		return triggerFile{}, err
	}
	var f triggerFile
	return f, json.Unmarshal(b, &f)
}

func (f triggerFile) find(id string) *configc.Trigger {
	for i := range f.Triggers {
		if f.Triggers[i].ID == id {
			return &f.Triggers[i]
		}
	}
	return nil
}

// sameTrigger says two triggers would be written the same: what the file
// holds, not where it was read from.
func sameTrigger(a, b configc.Trigger) bool {
	norm := func(t configc.Trigger) string {
		t.Source, t.Broken, t.Repo, t.ProjectName = configc.Position{}, "", "", ""
		// By id when it has one: a draft names it by id in Workflow.
		if t.WorkflowID != "" {
			t.Workflow = t.WorkflowID
		}
		t.WorkflowID = ""
		if t.Repeat == "never" {
			t.Repeat = ""
		}
		if t.WorkItem.Match == "key" {
			t.WorkItem.Match = ""
		}
		if len(t.Inputs) == 0 {
			t.Inputs = nil
		}
		if len(t.On.With) == 0 {
			t.On.With = nil
		}
		b, _ := json.Marshal(t)
		return string(b)
	}
	return norm(a) == norm(b)
}

// triggerText writes a trigger as the file has it, for the diff; the
// workflow by name, which is what the human knows it by.
func triggerText(t *configc.Trigger) string {
	if t == nil {
		return ""
	}
	m := yaml.MapSlice{}
	if t.ID != "" {
		m = append(m, yaml.MapItem{Key: "id", Value: t.ID})
	}
	if !t.Enabled {
		m = append(m, yaml.MapItem{Key: "enabled", Value: false})
	}
	m = append(m, yaml.MapItem{Key: "workflow", Value: t.Workflow}, yaml.MapItem{Key: "project", Value: cmp.Or(t.ProjectName, t.Project)})
	on := yaml.MapSlice{{Key: "event", Value: t.On.Event}}
	if len(t.On.With) > 0 {
		var with yaml.MapSlice
		for _, k := range sorted(t.On.With) {
			with = append(with, yaml.MapItem{Key: k, Value: t.On.With[k]})
		}
		on = append(on, yaml.MapItem{Key: "with", Value: with})
	}
	if t.On.If != "" {
		on = append(on, yaml.MapItem{Key: "if", Value: t.On.If})
	}
	m = append(m, yaml.MapItem{Key: "on", Value: on})
	var wi yaml.MapSlice
	if t.WorkItem.Key != "" {
		wi = append(wi, yaml.MapItem{Key: "key", Value: t.WorkItem.Key})
	}
	if !t.WorkItem.Create && t.WorkItem.Match != "links" {
		wi = append(wi, yaml.MapItem{Key: "create", Value: false})
	}
	if t.WorkItem.Match != "" && t.WorkItem.Match != "key" {
		wi = append(wi, yaml.MapItem{Key: "match", Value: t.WorkItem.Match})
	}
	if len(wi) > 0 {
		m = append(m, yaml.MapItem{Key: "work_item", Value: wi})
	}
	if len(t.Inputs) > 0 {
		var in yaml.MapSlice
		for _, k := range sorted(t.Inputs) {
			in = append(in, yaml.MapItem{Key: k, Value: t.Inputs[k]})
		}
		m = append(m, yaml.MapItem{Key: "inputs", Value: in})
	}
	if t.Repeat != "" && t.Repeat != "never" {
		m = append(m, yaml.MapItem{Key: "repeat", Value: t.Repeat})
	}
	if t.When != "" {
		m = append(m, yaml.MapItem{Key: "when", Value: t.When})
	}
	b, err := yaml.Marshal(m)
	if err != nil {
		return err.Error()
	}
	return string(b)
}

func sorted[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// triggerDiff is the trigger's text before and after.
func triggerDiff(before, after *configc.Trigger) string {
	return fileDiff("triggers.yaml", triggerText(before), triggerText(after), before != nil, after != nil)
}

// draftTrigger reads a trigger from a tool call's arguments, for the
// conversation's project and workflow (by id when it has one).
// eventResource is the kind of resource an event type is about, such as
// "pr", or empty for a query's event. For an interface's event, it's that
// of a connector's event implementing it.
func eventResource(api apiClient, event string) string {
	if _, _, ok := connector.SplitInterface(event); ok {
		b, err := api.call(http.MethodGet, "/api/connector-kinds", nil)
		if err != nil {
			return ""
		}
		var kinds struct {
			Connectors []struct {
				Events map[string]struct{ Resource, Query, Interface string }
			}
		}
		if json.Unmarshal(b, &kinds) != nil {
			return ""
		}
		for _, k := range kinds.Connectors {
			for _, e := range k.Events {
				if e.Interface == event {
					if e.Query != "" {
						// A ticket's event, such as tracker.ticket.changed:
						// found by its key, not by a run's link.
						return ""
					}
					return e.Resource
				}
			}
		}
		return ""
	}
	conn, _, _ := strings.Cut(event, ".")
	b, err := api.call(http.MethodGet, "/api/connectors/"+url.PathEscape(conn), nil)
	if err != nil {
		return ""
	}
	var d struct {
		Connector corec.ConnectorDetail `json:"connector"`
	}
	if json.Unmarshal(b, &d) != nil {
		return ""
	}
	for _, e := range d.Connector.Events {
		if e.Type == event {
			return e.Resource
		}
	}
	return ""
}

// draftTrigger is the trigger the tool's arguments describe. An event on
// a resource, such as a PR, finds its work item by link: the work item
// whose run opened the PR, never by key.
func (c *Chief) draftTrigger(a args, project, workflow, resource string) (configc.Trigger, error) {
	event, err := a.need("event")
	if err != nil {
		return configc.Trigger{}, err
	}
	t := configc.Trigger{
		ID: a.str("id"), Enabled: true, Workflow: workflow, Project: project, ProjectName: c.projectName(project),
		On:     configc.TriggerOn{Event: event, If: a.str("if")},
		Repeat: a.str("repeat"), When: a.str("when"),
		WorkItem: configc.WorkItemRule{Key: a.str("work_item_key"), Create: true},
	}
	if b, ok := a["enabled"].(bool); ok {
		t.Enabled = b
	}
	if b, ok := a["create_work_item"].(bool); ok {
		t.WorkItem.Create = b
	}
	if resource != "" {
		t.WorkItem = configc.WorkItemRule{Match: "links"}
	}
	if raw, ok := a["with"]; ok && raw != nil {
		with, ok := raw.(map[string]any)
		if !ok {
			return t, errors.New("with must be an object: the query's parameters")
		}
		if len(with) > 0 {
			t.On.With = with
		}
	}
	if raw, ok := a["inputs"]; ok && raw != nil {
		in, ok := raw.(map[string]any)
		if !ok {
			return t, errors.New("inputs must be an object of input name to template text")
		}
		t.Inputs = map[string]string{}
		for k, v := range in {
			s, ok := v.(string)
			if !ok {
				return t, fmt.Errorf("inputs.%s must be text, such as \"{{ event.payload.url }}\"", k)
			}
			t.Inputs[k] = s
		}
	}
	switch t.Repeat {
	case "", "never", "after_failure", "always":
	default:
		return t, fmt.Errorf("repeat is never, after_failure or always, not %q", t.Repeat)
	}
	return t, nil
}

// checkDraft checks a trigger against its connector and workflow.
func checkDraft(api apiClient, t configc.Trigger) (corec.TriggerCheck, error) {
	b, err := api.call(http.MethodPost, "/api/triggers/check", map[string]any{"trigger": t})
	if err != nil {
		return corec.TriggerCheck{}, err
	}
	var c corec.TriggerCheck
	return c, json.Unmarshal(b, &c)
}

// describeCheck says what a check found, for the agent: its problems,
// else what the trigger would do on the event it was tried on.
func describeCheck(c corec.TriggerCheck) string {
	if len(c.Problems) > 0 {
		lines := make([]string, len(c.Problems))
		for i, p := range c.Problems {
			lines[i] = p.Message
			if p.Field != "" {
				lines[i] = p.Field + ": " + p.Message
			}
		}
		return "Errors, which must be fixed:\n- " + strings.Join(lines, "\n- ")
	}
	if c.Event == nil {
		return "No problems. There's no event or example of this type to try it on."
	}
	on := "the latest real event"
	if c.Example {
		on = "the connector's example event"
	}
	if !c.Runs {
		return fmt.Sprintf("No problems. On %s it wouldn't start a run: %s.", on, c.Reason)
	}
	if len(c.Inputs) == 0 {
		return fmt.Sprintf("No problems. On %s it would start a run on work item %s, with no inputs.", on, c.WorkItem)
	}
	in, _ := json.Marshal(c.Inputs)
	return fmt.Sprintf("No problems. On %s it would start a run on work item %s, with inputs %s.", on, c.WorkItem, in)
}

// triggerArgs are the properties of check_trigger and propose_trigger.
func triggerArgs() map[string]any {
	return map[string]any{
		"id":    map[string]any{"type": "string", "description": "To change a trigger, its id from list_triggers. Leave out for a new one."},
		"event": map[string]any{"type": "string", "description": "The event, from list_connectors. Prefer an event's interface_event, such as tracker.ticket.assigned: whichever tracker or code host the project uses reports it. Name a connector's own event, such as jira.issue.assigned, only to use query parameters the interface event doesn't have or to react to that connector alone."},
		"with":  map[string]any{"type": "object", "description": "The event's parameters, if it has any (list_connectors shows them: interface_parameters for an interface event, query_parameters for the connector's own), such as {\"jql\": \"project = ACME\"}."},
		"if":    map[string]any{"type": "string", "description": "A condition on the event, such as \"'agent-ready' in event.payload.labels\". Leave out to react to every event of the type."},
		"inputs": map[string]any{
			"type":                 "object",
			"description":          "The workflow's inputs: each a template over the event, such as {\"ticket\": \"{{ event.payload.url }}\"}, or fixed text. Every required input without a default must be given.",
			"additionalProperties": str,
		},
		"repeat":           map[string]any{"type": "string", "description": "never (once per ticket, the default), after_failure (again if the run failed) or always."},
		"work_item_key":    map[string]any{"type": "string", "description": "The work item's key. Leave out for the default: the ticket's key, or for an event about no ticket, such as a branch's update, one work item per event."},
		"create_work_item": map[string]any{"type": "boolean", "description": "Create the work item when none has the key. Default true."},
		"when":             map[string]any{"type": "string", "description": "A condition on the work item, checked before starting. Rarely needed."},
		"enabled":          map[string]any{"type": "boolean", "description": "Whether it's on. Default true."},
	}
}

// triggerTools are a workflow conversation's trigger tools: read the
// connectors, triggers and events, check a draft, and propose one.
func (c *Chief) triggerTools(project string, cv *conv, tool func(string, string, map[string]any, func(apiClient, args) (string, error)) agent.Tool) []agent.Tool {
	// workflow is the conversation's workflow: its id (or name, without
	// one), and its name.
	workflow := func(api apiClient) (ref, name string, err error) {
		id, name, ok := workflowRef(api, c.keyOf(cv).Workflow())
		if !ok {
			return "", "", errors.New("this conversation's workflow isn't saved yet: once the human applies your proposal for it, you can propose its trigger")
		}
		if id != "" {
			return id, name, nil
		}
		return name, name, nil
	}
	mine := func(t configc.Trigger, ref, name string) bool {
		return name != "" && t.Project == project && (t.WorkflowID == ref || t.Workflow == name)
	}

	return []agent.Tool{
		tool("list_connectors", "The connectors this project gets, and the events each reports: description, fields (payload schema), the parameters a trigger gives, an example, whether a trigger can use it, and the interface event it implements (interface_event), which a trigger should name unless it needs the connector's own.", obj(nil),
			func(api apiClient, _ args) (string, error) {
				b, err := api.call(http.MethodGet, "/api/connectors", nil)
				if err != nil {
					return "", err
				}
				var list struct {
					Connectors []corec.ConnectorSummary `json:"connectors"`
				}
				if err := json.Unmarshal(b, &list); err != nil {
					return "", err
				}
				var names []string
				pname := c.projectName(project) // connectors list projects by name
				for _, s := range list.Connectors {
					if slices.Contains(s.Projects, pname) && !slices.Contains(names, s.Name) {
						names = append(names, s.Name)
					}
				}
				if len(names) == 0 {
					return fmt.Sprintf("Project %s gets no connectors: a folder config above it adds them (Settings).", pname), nil
				}
				type event struct {
					Type        string          `json:"type"`
					Interface   string          `json:"interface_event,omitempty"`
					Description string          `json:"description,omitempty"`
					CanTrigger  bool            `json:"can_start_runs"`
					OnLinked    string          `json:"on_linked,omitempty"`
					Parameters  json.RawMessage `json:"query_parameters,omitempty"`
					// What a trigger on the interface event takes.
					InterfaceParameters json.RawMessage `json:"interface_parameters,omitempty"`
					Fields              json.RawMessage `json:"fields,omitempty"`
					Example             json.RawMessage `json:"example,omitempty"`
				}
				type connectorOut struct {
					Name   string  `json:"name"`
					Events []event `json:"events"`
				}
				var out []connectorOut
				for _, n := range names {
					b, err := api.call(http.MethodGet, "/api/connectors/"+url.PathEscape(n), nil)
					if err != nil {
						return "", err
					}
					var d struct {
						Connector corec.ConnectorDetail `json:"connector"`
					}
					if err := json.Unmarshal(b, &d); err != nil {
						return "", err
					}
					cn := connectorOut{Name: n}
					for _, e := range d.Connector.Events {
						ev := event{Type: e.Type, Interface: e.Interface, Description: e.Description, CanTrigger: e.Query != "" || e.Resource != "", InterfaceParameters: e.InterfaceInput, Fields: e.PayloadSchema, Example: e.Example}
						if e.Resource != "" && e.Query == "" {
							ev.OnLinked = "only about a " + e.Resource + " a run opened, never any other: a trigger on it continues that run's work item (no key, repeat usually always)"
						}
						if e.Latest != nil {
							ev.Example = e.Latest.Payload
						}
						if e.Query != "" && hasProperties(e.QueryInput) {
							ev.Parameters = e.QueryInput
						}
						cn.Events = append(cn.Events, ev)
					}
					out = append(out, cn)
				}
				b, err = json.Marshal(out)
				return indent(b), err
			}),
		tool("list_triggers", "The project's triggers: what each reacts to, the workflow it starts, whether it's on, and why it's broken if it is.", obj(nil),
			func(api apiClient, _ args) (string, error) {
				f, err := readTriggers(api)
				if err != nil {
					return "", err
				}
				ref, name, _ := workflow(api)
				type row struct {
					ID           string               `json:"id"`
					Enabled      bool                 `json:"enabled"`
					Workflow     string               `json:"workflow"`
					ThisWorkflow bool                 `json:"this_workflow"`
					On           configc.TriggerOn    `json:"on"`
					WorkItem     configc.WorkItemRule `json:"work_item"`
					Inputs       map[string]string    `json:"inputs,omitempty"`
					Repeat       string               `json:"repeat,omitempty"`
					When         string               `json:"when,omitempty"`
					Broken       string               `json:"broken,omitempty"`
				}
				out := []row{}
				for _, t := range f.Triggers {
					if t.Project != project {
						continue
					}
					out = append(out, row{ID: t.ID, Enabled: t.Enabled, Workflow: t.Workflow, ThisWorkflow: mine(t, ref, name), On: t.On,
						WorkItem: t.WorkItem, Inputs: t.Inputs, Repeat: t.Repeat, When: t.When, Broken: t.Broken})
				}
				if len(out) == 0 {
					return fmt.Sprintf("Project %s has no triggers.", project), nil
				}
				b, err := json.Marshal(out)
				return indent(b), err
			}),
		tool("list_connector_events", "A connector's recent events, newest first, with what each trigger did with them (started a run, or why it skipped).", obj(map[string]any{
			"connector": str, "type": map[string]any{"type": "string", "description": "Only events of this type."}, "limit": integer,
		}, "connector"), func(api apiClient, a args) (string, error) {
			name, err := a.need("connector")
			if err != nil {
				return "", err
			}
			n, ok, err := a.num("limit")
			if err != nil {
				return "", err
			}
			if !ok || n == 0 || n > 100 {
				n = 20
			}
			q := url.Values{"connector": {name}, "limit": {strconv.Itoa(n)}}
			if t := a.str("type"); t != "" {
				q.Set("type", t)
			}
			b, err := api.call(http.MethodGet, "/api/connector-events?"+q.Encode(), nil)
			return indent(b), err
		}),
		tool("check_trigger", "Check a draft trigger for this workflow without saving it: its problems, or what it would do on the latest event of its type (or the connector's example).", obj(triggerArgs(), "event"),
			func(api apiClient, a args) (string, error) {
				ref, _, err := workflow(api)
				if err != nil {
					return "", err
				}
				t, err := c.draftTrigger(a, project, ref, eventResource(api, a.str("event")))
				if err != nil {
					return "", err
				}
				chk, err := checkDraft(api, t)
				if err != nil {
					return "", err
				}
				return describeCheck(chk), nil
			}),
		tool("propose_trigger", "Propose a trigger that starts this workflow: a new one, a change to one (give its id: the whole trigger, not a patch), or deleting one (id and delete). It's checked first; fix any errors and propose again. The human applies it with a button, and can undo it.", obj(func() map[string]any {
			p := triggerArgs()
			p["summary"] = map[string]any{"type": "string", "description": "What it does, in a sentence."}
			p["delete"] = map[string]any{"type": "boolean", "description": "Delete the trigger with this id."}
			return p
		}(), "summary"), func(api apiClient, a args) (string, error) {
			summary, err := a.need("summary")
			if err != nil {
				return "", err
			}
			ref, name, err := workflow(api)
			if err != nil {
				return "", err
			}
			f, err := readTriggers(api)
			if err != nil {
				return "", err
			}
			var before *configc.Trigger
			if id := a.str("id"); id != "" {
				before = f.find(id)
				if before == nil {
					return "", fmt.Errorf("there's no trigger %s: list_triggers shows them", id)
				}
				if !mine(*before, ref, name) {
					return "", fmt.Errorf("trigger %s starts %s on %s, not this workflow: change it from that workflow's editor", id, before.Workflow, cmp.Or(before.ProjectName, before.Project))
				}
			}
			if del, _ := a["delete"].(bool); del {
				if before == nil {
					return "", errors.New("delete needs the id of the trigger to delete")
				}
				c.propose(cv, Proposal{Kind: KindTrigger, Name: name, Summary: summary, TriggerBefore: before, Diff: triggerDiff(before, nil)})
				return "Proposed. The human sees it with an Apply button.", nil
			}
			t, err := c.draftTrigger(a, project, ref, eventResource(api, a.str("event")))
			if err != nil {
				return "", err
			}
			// A change keeps it on or off, unless it says.
			if _, given := a["enabled"]; before != nil && !given {
				t.Enabled = before.Enabled
			}
			chk, err := checkDraft(api, t)
			if err != nil {
				return "", errors.New("Not proposed: " + err.Error())
			}
			desc := describeCheck(chk)
			if len(chk.Problems) > 0 {
				return "", errors.New("Not proposed: " + desc)
			}
			// As the human knows it: the workflow by name.
			shown := t
			shown.Workflow = name
			if before != nil && sameTrigger(t, *before) {
				return "", errSame
			}
			c.propose(cv, Proposal{Kind: KindTrigger, Name: name, Summary: summary, Trigger: &t, TriggerBefore: before, Diff: triggerDiff(before, &shown)})
			return "Proposed. The human sees it with an Apply button. " + desc, nil
		}),
	}
}

// hasProperties says a JSON schema declares any properties: a query with
// none takes no parameters.
func hasProperties(schema json.RawMessage) bool {
	var s struct {
		Properties map[string]any `json:"properties"`
	}
	return json.Unmarshal(schema, &s) == nil && len(s.Properties) > 0
}

// errTriggerChanged: the trigger isn't as the proposal found it.
func errTriggerChanged(id string) error {
	return fmt.Errorf("%w: trigger %s changed since it was proposed; ask again for a fresh proposal", ErrConflict, id)
}

// applyTrigger saves a trigger proposal, if the trigger is still as it was
// when proposed, at the file's current version: other triggers changing
// meanwhile doesn't matter. It returns the trigger saved, nil for a
// delete.
func applyTrigger(api apiClient, p Proposal) (*configc.Trigger, error) {
	f, err := readTriggers(api)
	if err != nil {
		return nil, err
	}
	if b := p.TriggerBefore; b != nil {
		now := f.find(b.ID)
		if now == nil || !sameTrigger(*now, *b) {
			return nil, errTriggerChanged(b.ID)
		}
	}
	switch {
	case p.Trigger == nil && p.TriggerBefore != nil:
		_, err := api.call(http.MethodDelete, "/api/triggers/"+url.PathEscape(p.TriggerBefore.ID)+"?version="+url.QueryEscape(f.Version), nil)
		return nil, err
	case p.Trigger == nil:
		return nil, errors.New("the proposal has no trigger")
	case p.TriggerBefore == nil:
		return saveTrigger(api, http.MethodPost, "/api/triggers", *p.Trigger, f.Version, false)
	}
	return saveTrigger(api, http.MethodPut, "/api/triggers/"+url.PathEscape(p.TriggerBefore.ID), *p.Trigger, f.Version, false)
}

// undoTrigger puts back what applying a trigger proposal changed, if the
// trigger is still as applying left it.
func undoTrigger(api apiClient, p Proposal) error {
	f, err := readTriggers(api)
	if err != nil {
		return err
	}
	if s := p.TriggerSaved; s != nil {
		now := f.find(s.ID)
		if now == nil || !sameTrigger(*now, *s) {
			return fmt.Errorf("%w: trigger %s changed since it was applied", ErrConflict, s.ID)
		}
		if p.TriggerBefore == nil {
			_, err := api.call(http.MethodDelete, "/api/triggers/"+url.PathEscape(s.ID)+"?version="+url.QueryEscape(f.Version), nil)
			return err
		}
		_, err := saveTrigger(api, http.MethodPut, "/api/triggers/"+url.PathEscape(s.ID), *p.TriggerBefore, f.Version, false)
		return err
	}
	// It was deleted: bring it back with its id, so what it decided
	// before still counts.
	b := p.TriggerBefore
	if b == nil {
		return errors.New("nothing to undo")
	}
	if f.find(b.ID) != nil {
		return fmt.Errorf("%w: a trigger %s exists again", ErrConflict, b.ID)
	}
	_, err = saveTrigger(api, http.MethodPost, "/api/triggers", *b, f.Version, true)
	return err
}

func saveTrigger(api apiClient, method, path string, t configc.Trigger, version string, restore bool) (*configc.Trigger, error) {
	body := map[string]any{"trigger": t, "version": version}
	if restore {
		body["restore"] = true
	}
	b, err := api.call(method, path, body)
	if err != nil {
		return nil, err
	}
	var res struct {
		Trigger configc.Trigger `json:"trigger"`
	}
	if err := json.Unmarshal(b, &res); err != nil {
		return nil, err
	}
	return &res.Trigger, nil
}
