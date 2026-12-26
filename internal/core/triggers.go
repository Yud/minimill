package core

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Yud/minimill/internal/contracts/base"
	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

// What the Connectors page and the triggers API read: the connectors your projects get, their events, how polling
// goes, and a trigger tried on an event before it's saved.

// Connectors lists each connector a project gets from a config, per scope.
func (c *Core) Connectors(ctx context.Context) ([]corec.ConnectorSummary, error) {
	byKey := map[string]*corec.ConnectorSummary{}
	for _, p := range c.o.Registry.Projects() {
		if p.Broken != "" {
			continue
		}
		s, err := c.o.Registry.Settings(p.Path)
		if err != nil {
			continue // its config's problems show in Settings and validate
		}
		for name, conn := range s.Connectors {
			key := EventScope(conn.Scope, name)
			sum := byKey[key]
			if sum == nil {
				sum = &corec.ConnectorSummary{Name: name, Scope: conn.Scope}
				byKey[key] = sum
			}
			sum.Projects = append(sum.Projects, p.Name)
		}
	}
	for _, t := range c.o.Registry.Triggers() {
		for _, src := range c.eventSources(ctx, t.Repo, t.On.Event) {
			if sum := byKey[EventScope(src.conn.Scope, src.name)]; sum != nil {
				sum.Triggers++
			}
		}
	}
	polls := map[string]corec.PollStatus{}
	for _, st := range c.PollStatuses() {
		polls[EventScope(st.Scope, st.Connector)] = st
	}
	since := time.Now().Add(-24 * time.Hour)
	out := make([]corec.ConnectorSummary, 0, len(byKey))
	for _, key := range sortedKeys(byKey) {
		sum := byKey[key]
		sort.Strings(sum.Projects)
		if st, ok := polls[key]; ok {
			sum.Poll = &st
		}
		evs, err := c.o.Store.ReadModel().ConnectorEvents(ctx, store.ConnectorEventFilter{Scope: key, Since: since})
		if err != nil {
			return nil, err
		}
		sum.EventsLastDay = len(evs)
		out = append(out, *sum)
	}
	return out, nil
}

// operations lists a connector's actions or reads, by name.
func operations(ops map[string]connector.Operation) []corec.OperationInfo {
	out := []corec.OperationInfo{}
	for _, name := range sortedKeys(ops) {
		op := ops[name]
		out = append(out, corec.OperationInfo{Name: name, Description: op.Description, InputSchema: op.InputSchema, OutputSchema: op.OutputSchema})
	}
	return out
}

// Connector describes one connector: its events, actions, reads and scopes.
// project, an id or name, may be empty: given, its own connector, else the
// global one, is described even when nothing configures it yet.
func (c *Core) Connector(ctx context.Context, name, project string) (corec.ConnectorDetail, error) {
	if c.o.Connectors == nil {
		return corec.ConnectorDetail{}, fmt.Errorf("%w: no connectors are available", corec.ErrInvalid)
	}
	all, err := c.Connectors(ctx)
	if err != nil {
		return corec.ConnectorDetail{}, err
	}
	// The project's own connector, else a built-in or global one; else, for
	// a project's own connector, that of the first scope that configures it.
	m, err := c.projectManifest(ctx, name, project)
	for _, s := range all {
		if err == nil {
			break
		}
		if s.Name == name {
			m, err = c.o.Connectors.Manifest(ctx, s.Scope, name)
		}
	}
	if err != nil {
		return corec.ConnectorDetail{}, err
	}
	d := corec.ConnectorDetail{Name: m.Name, Version: m.Version, Events: []corec.EventInfo{}, Scopes: []corec.ConnectorSummary{},
		Actions: operations(m.Actions), Reads: operations(m.Reads)}
	for _, typ := range sortedKeys(m.Events) {
		ev := m.Events[typ]
		info := corec.EventInfo{Type: typ, Description: ev.Description, Query: ev.Query, PayloadSchema: ev.PayloadSchema, Example: ev.Example, Interface: m.InterfaceEventOf(typ)}
		if iface, name, ok := connector.SplitInterface(info.Interface); ok {
			info.InterfaceInput = connector.Interfaces[iface].Events[name].InputSchema
			if aboutProjectRepo(m, typ) {
				info.InterfaceInput = withoutRepo(info.InterfaceInput)
			}
		}
		if ev.Query != "" {
			info.QueryInput = m.Queries[ev.Query].InputSchema
			if aboutProjectRepo(m, typ) {
				info.QueryInput = withoutRepo(info.QueryInput)
			}
		} else {
			// Only an event no query reports is matched by link. A
			// ticket's event names a resource too (asana's "task"), but
			// its trigger gives the work item's key.
			info.Resource = ev.Resource
		}
		latest, err := c.o.Store.ReadModel().ConnectorEvents(ctx, store.ConnectorEventFilter{Connector: name, Type: typ, Limit: 1})
		if err != nil {
			return d, err
		}
		if len(latest) > 0 {
			e := eventView(latest[0])
			info.Latest = &e
		}
		d.Events = append(d.Events, info)
	}
	for _, s := range all {
		if s.Name == name {
			d.Scopes = append(d.Scopes, s)
		}
	}
	return d, nil
}

// projectManifest is the manifest of the connector a project runs by that
// name: its own, else the global or built-in one. With no project, or one
// that isn't known, it's the global or built-in one. If neither is found,
// the project's error says why.
func (c *Core) projectManifest(ctx context.Context, name, project string) (connector.Manifest, error) {
	var projectErr error
	if project != "" {
		for _, p := range c.o.Registry.Projects() {
			if p.ID != project && p.Name != project {
				continue
			}
			m, err := c.o.Connectors.Manifest(ctx, base.Scope(p.Path), name)
			if err == nil {
				return m, nil
			}
			projectErr = err
			break
		}
	}
	m, err := c.o.Connectors.Manifest(ctx, "", name)
	if err != nil && projectErr != nil {
		return m, projectErr
	}
	return m, err
}

// CheckTrigger checks a trigger against its connector's manifest (or, on
// an interface event, those of the project's connectors implementing it)
// and tries it on the latest real event of its type, or an example.
func (c *Core) CheckTrigger(ctx context.Context, t configc.Trigger) (corec.TriggerCheck, error) {
	var out corec.TriggerCheck
	problem := func(field, msg string) {
		out.Problems = append(out.Problems, corec.CheckProblem{Field: field, Message: msg})
	}
	if c.o.Connectors == nil {
		problem("on.event", "no connectors are available")
		return out, nil
	}
	var srcs []eventSource
	if iface, ev, ok := connector.SplitInterface(t.On.Event); ok {
		// An interface event: whichever connector of the project
		// implements it reports it.
		evs := connector.Interfaces[iface].Events
		def, ok := evs[ev]
		if !ok {
			problem("on.event", fmt.Sprintf("interface %s has no event %s; it has %s", iface, ev, orNone(sortedKeys(evs))))
			return out, nil
		}
		if len(def.InputSchema) > 0 {
			takes := def.InputSchema
			if def.ProjectRepo {
				takes = withoutRepo(takes)
			}
			if msg := checkWith(takes, t.On.With); msg != "" {
				problem("on.with", fmt.Sprintf("%s's parameters: %s", t.On.Event, msg))
			}
		} else if len(t.On.With) > 0 {
			problem("on.with", fmt.Sprintf("%s takes no parameters: to use a connector's own query's, name the connector's event", t.On.Event))
		}
		if t.Repo != "" {
			if srcs = c.eventSources(ctx, t.Repo, t.On.Event); len(srcs) == 0 {
				problem("project", fmt.Sprintf("no connector configured for project %s implements %s", cmp.Or(t.ProjectName, t.Project), t.On.Event))
			}
		}
	} else {
		name, _, ok := strings.Cut(t.On.Event, ".")
		if !ok || name == "" {
			problem("on.event", fmt.Sprintf("%q isn't an event type such as tracker.ticket.assigned or jira.issue.assigned", t.On.Event))
			return out, nil
		}
		m, err := c.manifestIn(ctx, t.Repo, name)
		if err != nil {
			problem("on.event", fmt.Sprintf("connector %s: %v", name, err))
			return out, nil
		}
		def, ok := m.Events[t.On.Event]
		if !ok {
			problem("on.event", fmt.Sprintf("connector %s has no event %s; it has %s", name, t.On.Event, orNone(sortedKeys(m.Events))))
			return out, nil
		}
		if t.Repo != "" {
			if _, ok := c.connectorScope(t.Repo, name); !ok {
				problem("project", fmt.Sprintf("no folder config above project %s configures connector %s", cmp.Or(t.ProjectName, t.Project), name))
			}
		}
		srcs = []eventSource{{name: name, manifest: m, own: t.On.Event, def: def}}
	}
	seen := map[string]bool{}
	once := func(field, msg string) {
		if !seen[field+msg] {
			seen[field+msg] = true
			problem(field, msg)
		}
	}
	for _, src := range srcs {
		def := src.def
		switch {
		case def.Query == "" && def.Resource == "":
			once("on.event", fmt.Sprintf("%s can't start runs yet: only waits inside a run can use it", src.own))
		case def.Query == "" && t.WorkItem.Match != matchLinks:
			// A resource event finds its
			// work item by the link to its resource, such as a PR a run
			// opened.
			noun := src.manifest.Resources[def.Resource].Noun
			if noun == "" {
				noun = def.Resource
			}
			once("work_item.match", fmt.Sprintf("%s is about a %s, not a ticket: its work item is found by link (match: links)", t.On.Event, noun))
		case def.Query != "" && t.WorkItem.Match == matchLinks:
			// A ticket's event: no run linked the ticket, so match: links
			// would skip every event.
			once("work_item.match", fmt.Sprintf("%s is about a ticket: its work item is found by the ticket's key, not by link (remove match: links)", t.On.Event))
		}
		if def.Query != "" && src.own == t.On.Event {
			takes := src.manifest.Queries[def.Query].InputSchema
			if aboutProjectRepo(src.manifest, src.own) {
				takes = withoutRepo(takes)
			}
			if msg := checkWith(takes, t.On.With); msg != "" {
				once("on.with", fmt.Sprintf("%s's parameters: %s", def.Query, msg))
			}
		}
	}

	// Try it on the latest real event from its watch, from any of its
	// connectors, else a connector's example.
	var latest []store.ConnectorEvent
	for _, src := range srcs {
		with := t.On.With
		if t.Repo != "" {
			w, err := c.watchWith(ctx, t, src.manifest, src.own)
			if err != nil {
				once("project", err.Error())
				continue
			}
			with = w
		}
		recent, err := c.o.Store.ReadModel().ConnectorEvents(ctx, store.ConnectorEventFilter{Connector: src.name, Type: src.own, Limit: 50})
		if err != nil {
			return out, err
		}
		watch := WatchID(src.def.Query, with)
		latest = append(latest, slices.DeleteFunc(recent, func(e store.ConnectorEvent) bool {
			return len(e.Watches) > 0 && !slices.Contains(e.Watches, watch)
		})...)
	}
	slices.SortStableFunc(latest, func(a, b store.ConnectorEvent) int { return b.ReceivedAt.Compare(a.ReceivedAt) })
	var e store.ConnectorEvent
	if len(latest) > 0 {
		e = latest[0]
	} else {
		for _, src := range srcs {
			if len(src.def.Example) > 0 {
				e = store.ConnectorEvent{ID: "example", Type: src.own, Payload: src.def.Example}
				out.Example = true
				break
			}
		}
		if !out.Example {
			return out, nil
		}
	}
	ev := eventView(e)
	out.Event = &ev
	data, err := eventData(e)
	if err != nil {
		out.Problems = append(out.Problems, corec.CheckProblem{Field: "on.event", Message: "the event's payload isn't JSON: " + err.Error()})
		return out, nil
	}
	v, err := c.runChecks(ctx, t, e, data, checkMode{dry: true, chosen: true, all: true, eventOnly: true})
	if err != nil {
		return out, err
	}
	out.Problems = append(out.Problems, v.problems()...)
	out.Runs, out.Reason, out.WorkItem, out.Inputs = v.ok(), v.reason, v.item.Key, v.inputs
	return out, nil
}

// triggerInputs renders a trigger's inputs for an event, as routing hands
// them to StartRun. On an error it names the input's field.
func triggerInputs(t configc.Trigger, data map[string]any) (map[string]any, string, error) {
	inputs := map[string]any{}
	for _, name := range sortedKeys(t.Inputs) {
		v, err := renderValue(t.Inputs[name], data)
		if err != nil {
			return inputs, "inputs." + name, err
		}
		inputs[name] = v
	}
	return inputs, "", nil
}

func eventView(e store.ConnectorEvent) corec.Event {
	return corec.Event{Scope: e.Scope, ID: e.ID, Type: e.Type, Resource: e.Resource, OccurredAt: e.OccurredAt,
		ReceivedAt: e.ReceivedAt, Links: e.Links, Payload: e.Payload, Watches: e.Watches}
}

// checkWith checks a query's parameters against its input schema, and
// returns what's wrong, or "".
func checkWith(schema json.RawMessage, with map[string]any) string {
	if len(schema) == 0 {
		if len(with) > 0 {
			return "it takes none"
		}
		return ""
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schema))
	if err != nil {
		return "its schema isn't JSON: " + err.Error()
	}
	comp := jsonschema.NewCompiler()
	if err := comp.AddResource("https://minimill.invalid/query.json", doc); err != nil {
		return err.Error()
	}
	s, err := comp.Compile("https://minimill.invalid/query.json")
	if err != nil {
		return "its schema doesn't compile: " + err.Error()
	}
	in := map[string]any{}
	for k, v := range with {
		in[k] = v
	}
	// Round-trip through JSON, so numbers are what the validator expects.
	b, err := json.Marshal(in)
	if err != nil {
		return err.Error()
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return err.Error()
	}
	if err := s.Validate(inst); err != nil {
		var ve *jsonschema.ValidationError
		if errors.As(err, &ve) {
			return strings.Join(leafErrors(ve), "; ")
		}
		return err.Error()
	}
	return ""
}

// leafErrors lists a validation error's innermost messages, with where
// they are.
func leafErrors(ve *jsonschema.ValidationError) []string {
	if len(ve.Causes) == 0 {
		msg := ve.ErrorKind.LocalizedString(message.NewPrinter(language.English))
		if loc := strings.Join(ve.InstanceLocation, "."); loc != "" {
			msg = loc + ": " + msg
		}
		return []string{msg}
	}
	var out []string
	for _, c := range ve.Causes {
		out = append(out, leafErrors(c)...)
	}
	return out
}

func orNone(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// workflowName is the name of the trigger's workflow, which Snapshot
// takes. A trigger read from the file has it; one from the GUI or the
// chief, not yet saved, may name its workflow by id.
func (c *Core) workflowName(t configc.Trigger) string {
	if !strings.HasPrefix(t.Workflow, "wf_") {
		return t.Workflow
	}
	infos, err := c.o.Registry.Workflows(t.Project)
	if err != nil {
		return t.Workflow
	}
	for _, in := range infos {
		if in.ID == t.Workflow {
			return in.Name
		}
	}
	return t.Workflow
}
