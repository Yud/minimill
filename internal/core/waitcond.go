package core

// The conditions of an agent's wait: each is an event
// from the connectors' manifests, about a resource the agent names by web
// address, key or reference. Core knows no kind of resource or event, so a
// connector's new ones work with no change here.

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/Yud/minimill/internal/contracts/agent"
	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
	"github.com/Yud/minimill/internal/contracts/store"
	"github.com/Yud/minimill/internal/lib/expr"
)

// refField is a {name} or {name...} part of a resource's reference pattern.
var refField = regexp.MustCompile(`\{[a-z_]+(\.\.\.)?\}`)

// acceptConditions checks the conditions the agent gave, and finds each
// one's resource. Anything unknown is refused with what is valid, so a typo
// can't leave the run waiting for 30 days.
func (r *runState) acceptConditions(ctx context.Context, in []agent.WaitCondition, values map[string]any) ([]store.WaitCondition, error) {
	c := r.c
	if c.o.Connectors == nil {
		return nil, fmt.Errorf("no connectors are available")
	}
	s, err := c.o.Registry.Settings(r.snap.Project.Path)
	if err != nil {
		return nil, err
	}
	var out []store.WaitCondition
	for i, cond := range in {
		at := fmt.Sprintf("any[%d]", i)
		ev, on, ifc := strings.TrimSpace(cond.Event), strings.Trim(cond.On, " "), strings.TrimSpace(cond.If)
		if ev == "" || on == "" {
			return nil, fmt.Errorf("%s needs an event and an on: the resource it's about", at)
		}
		var srcs []eventSource
		for _, src := range c.eventSources(ctx, r.snap.Project.Path, ev) {
			if src.def.Resource != "" && src.def.Query == "" {
				srcs = append(srcs, src)
			}
		}
		if len(srcs) == 0 {
			return nil, fmt.Errorf("%s: unknown event %q. The events a run can wait for are: %s", at, ev, strings.Join(c.waitableEvents(ctx, s), ", "))
		}
		refs, err := c.resolveOn(ctx, s, on)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", at, err)
		}
		if ifc != "" {
			if err := checkWaitIf(ev, ifc, srcs, values); err != nil {
				return nil, fmt.Errorf("%s: if: %w", at, err)
			}
		}
		out = append(out, store.WaitCondition{Event: ev, On: refs, If: ifc})
	}
	return out, nil
}

// waitableEvents lists the events of the project's connectors that are
// about a resource, by interface name where there is one, else by type.
func (c *Core) waitableEvents(ctx context.Context, s configc.Settings) []string {
	seen := map[string]bool{}
	for _, name := range sortedKeys(s.Connectors) {
		m, err := c.o.Connectors.Manifest(ctx, s.Connectors[name].Scope, name)
		if err != nil {
			continue
		}
		for typ, def := range m.Events {
			if def.Resource == "" || def.Query != "" {
				continue
			}
			if i := m.InterfaceEventOf(typ); i != "" {
				seen[i] = true
			}
			seen[typ] = true
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

func validWaitRef(res connector.Resource, ref string) bool {
	re := refPattern(res.Ref)
	if re == nil || !re.MatchString(ref) || strings.ContainsFunc(ref, unicode.IsSpace) || strings.ContainsFunc(ref, unicode.IsControl) {
		return false
	}
	if res.RefRegex == "" {
		return true
	}
	ok, err := regexp.MatchString("^(?:"+res.RefRegex+")$", ref)
	return err == nil && ok
}

// resolveOn finds the references of the resource the agent named: the name
// itself if it's a reference of a resource type of a connector of the
// project; else what the connector's read says (its manifest's resolve),
// which takes a web address or a key.
func (c *Core) resolveOn(ctx context.Context, s configc.Settings, on string) ([]string, error) {
	if strings.ContainsFunc(on, unicode.IsControl) {
		return nil, fmt.Errorf("resource contains control characters")
	}
	type found struct {
		name string
		conn configc.Connector
		m    connector.Manifest
	}
	var conns []found
	var types []string
	for _, name := range sortedKeys(s.Connectors) {
		m, err := c.o.Connectors.Manifest(ctx, s.Connectors[name].Scope, name)
		if err != nil {
			continue
		}
		conns = append(conns, found{name, s.Connectors[name], m})
		for _, rt := range sortedKeys(m.Resources) {
			res := m.Resources[rt]
			if validWaitRef(res, on) {
				return []string{on}, nil
			}
			how := "by its reference"
			if res.Resolve != "" {
				how = "by its web address or key, or its reference"
			}
			types = append(types, fmt.Sprintf("%s %s (%s, like %s)", name, rt, how, res.Ref))
		}
	}
	for _, f := range conns {
		for _, rt := range sortedKeys(f.m.Resources) {
			res := f.m.Resources[rt]
			if res.Resolve == "" {
				continue
			}
			input, _ := json.Marshal(map[string]any{"key": on})
			out, err := c.o.Connectors.Read(ctx, f.conn.Scope, f.name, res.Resolve, input)
			if err != nil {
				continue // not this connector's: another may know it
			}
			var t map[string]any
			if json.Unmarshal(out, &t) != nil {
				continue
			}
			ref, missing := fillRef(res.Ref, t)
			if missing != "" || !validWaitRef(res, ref) {
				continue
			}
			refs := []string{ref}
			if u, _ := t["url"].(string); u != "" && !strings.ContainsFunc(u, unicode.IsControl) {
				refs = append(refs, u)
			}
			return refs, nil
		}
	}
	return nil, fmt.Errorf("unknown resource %q: it isn't a reference, and no connector of this project finds it by web address or key. The resources are: %s", on, strings.Join(types, "; "))
}

// fillRef fills a resource's reference pattern, such as linear:{id}, from a
// resource's fields. It also returns the first field the resource lacks.
func fillRef(pattern string, fields map[string]any) (ref, missing string) {
	ref = refField.ReplaceAllStringFunc(pattern, func(f string) string {
		name := strings.Trim(f, "{.}")
		v, _ := fields[name].(string)
		if v == "" && missing == "" {
			missing = name
		}
		return v
	})
	return ref, missing
}

// checkWaitIf checks a condition's if: it parses, and reads only event and
// run, and fields they have. The event's fields are checked against its
// payload schema in any connector that reports it.
func checkWaitIf(event, src string, srcs []eventSource, values map[string]any) error {
	e, err := expr.ParseExpr(src)
	if err != nil {
		return err
	}
	for _, n := range e.Names() {
		if n != "event" && n != "run" {
			return fmt.Errorf("%s isn't available; a condition has event and run", n)
		}
	}
	for _, p := range e.Paths("run") {
		if _, ok := values[p[0]]; !ok {
			return fmt.Errorf("run has no field %s; it has %s", p[0], strings.Join(slices.Sorted(maps.Keys(values)), ", "))
		}
	}
	var problems []string
	for _, s := range srcs {
		ps := expr.EventPathProblems(event, s.def.PayloadSchema, src, true)
		if len(ps) == 0 {
			return nil
		}
		if problems == nil {
			problems = ps
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("%s", strings.Join(problems, "; "))
	}
	return nil
}

// matchesWait says whether an event, reported by a connector with manifest
// m, ends a wait: it's of a condition's type, about its resource or one
// linked to it, and meets its if.
func (c *Core) matchesWait(ctx context.Context, project string, conds []store.WaitCondition, run map[string]any, m connector.Manifest, e store.ConnectorEvent) bool {
	about := append([]string{e.Resource}, e.Links...)
	for _, cond := range conds {
		if !triggerMatches(cond.Event, m, e.Type) {
			continue
		}
		linked := c.linkedTo(ctx, project, cond.On)
		if !slices.ContainsFunc(about, func(l string) bool { return l != "" && slices.Contains(linked, l) }) {
			continue
		}
		if cond.If == "" {
			return true
		}
		data, err := eventData(e)
		if err != nil {
			continue
		}
		data["run"] = run
		if ok, err := condition(cond.If, data); err == nil && ok {
			return true
		}
	}
	return false
}

// linkedTo are the resources named, and those linked to them: the links of
// the work items that link one of them, such as the PRs runs opened for a
// ticket. They change as runs open PRs, so they are read each time.
func (c *Core) linkedTo(ctx context.Context, project string, on []string) []string {
	out := slices.Clone(on)
	for _, l := range on {
		items, err := c.o.Store.ReadModel().WorkItems(ctx, store.WorkItemFilter{Project: project, Link: l})
		if err != nil {
			c.o.Logger.Warn("can't list the work items of a resource a run waits for", "resource", l, "err", err)
			continue
		}
		for _, wi := range items {
			out = append(out, wi.Links...)
		}
	}
	return out
}

// happenedNote is what to tell the agent about the event that ended its wait:
// what happened, and its payload.
func happenedNote(e store.ConnectorEvent) string {
	n := eventWords(e)
	if len(e.Payload) > 0 {
		n += ". Its payload: " + string(e.Payload)
	}
	return n
}
