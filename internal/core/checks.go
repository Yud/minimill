package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	configc "github.com/Yud/minimill/internal/contracts/config"
	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
	"github.com/Yud/minimill/internal/lib/expr"
)

// A trigger's checks on an event. One function makes them, for the router's decision and for
// a dry run alike, so a test can't disagree with what really happens.

// checkMode is how the checks run.
type checkMode struct {
	// dry leaves out the trigger's switch and the start, and never
	// creates a work item: it only says whether it would.
	dry bool
	// chosen is an event you chose to run: older than a week is fine.
	chosen bool
	// all goes on after a failure where a later check doesn't need the
	// failed one, to find every problem with the trigger (saving it).
	all bool
	// eventOnly checks only what the event decides, for checking a
	// trigger on an example: the work item is its key, not looked up, and
	// the repeat policy isn't reached.
	eventOnly bool
}

// verdict is what the checks found.
type verdict struct {
	checks []corec.Check
	// reason is the first failure's, in words; "" if every check passed.
	reason string
	// item is the work item: found, or (dry) the one it would make.
	item store.WorkItem
	// newItem says the work item doesn't exist yet.
	newItem bool
	inputs  map[string]any
	// ran is the run the repeat policy counts, when it blocks.
	ran string
}

func (v *verdict) ok() bool { return v.reason == "" }

// problems are the failures that are errors in the trigger itself.
func (v *verdict) problems() []corec.CheckProblem {
	var out []corec.CheckProblem
	for _, c := range v.checks {
		if c.Status == corec.CheckFailed && c.Field != "" {
			out = append(out, corec.CheckProblem{Field: c.Field, Message: c.Reason})
		}
	}
	return out
}

// json is the checks as a decision stores them.
func (v *verdict) json() json.RawMessage {
	b, err := json.Marshal(v.checks)
	if err != nil {
		return nil
	}
	return b
}

func (v *verdict) add(c corec.Check) {
	if c.Status == corec.CheckFailed && v.reason == "" {
		v.reason = c.Reason
	}
	v.checks = append(v.checks, c)
}

// skipRest marks the checks after a failure as not reached.
func (v *verdict) skipRest(names ...string) {
	for _, n := range names {
		v.checks = append(v.checks, corec.Check{Name: n, Status: corec.CheckNotReached})
	}
}

// checkOrder is every check after the switch, in order.
var checkOrder = []string{corec.CheckConfig, corec.CheckAge, corec.CheckIf, corec.CheckWorkItem, corec.CheckRepeat, corec.CheckWhen, corec.CheckInputs}

// after lists the checks that follow name, then the start for a real one.
func after(name string, m checkMode) []string {
	var out []string
	for i, n := range checkOrder {
		if n == name {
			out = append(out, checkOrder[i+1:]...)
			break
		}
	}
	if name == corec.CheckOn {
		out = append([]string{}, checkOrder...)
	}
	if !m.dry {
		out = append(out, corec.CheckStart)
	}
	return out
}

func passed(name string) corec.Check { return corec.Check{Name: name, Status: corec.CheckPassed} }

func failed(name, reason string) corec.Check {
	return corec.Check{Name: name, Status: corec.CheckFailed, Reason: reason}
}

// runChecks makes a trigger's checks on an event, up to the start, which
// the router adds after starting the run. data is eventData(e).
func (c *Core) runChecks(ctx context.Context, t configc.Trigger, e store.ConnectorEvent, data map[string]any, m checkMode) (verdict, error) {
	var v verdict
	// stop ends the checks at a failure, unless m.all; more is whether
	// later checks can still run without this one.
	stop := func(name string, more bool) bool {
		if m.all && more {
			return false
		}
		v.skipRest(after(name, m)...)
		return true
	}

	if !m.dry {
		if !t.Enabled {
			v.add(failed(corec.CheckOn, "trigger off"))
			v.skipRest(after(corec.CheckOn, m)...)
			return v, nil
		}
		v.add(passed(corec.CheckOn))
	}

	if t.Broken != "" {
		v.add(failed(corec.CheckConfig, t.Broken))
		if stop(corec.CheckConfig, false) {
			return v, nil
		}
	} else {
		v.add(passed(corec.CheckConfig))
	}

	age := corec.Check{Name: corec.CheckAge, Status: corec.CheckPassed}
	if !e.OccurredAt.IsZero() {
		age.Values = map[string]any{"occurred_at": e.OccurredAt.UTC().Format(time.RFC3339)}
	}
	if isStale(e) && !m.chosen {
		age.Status, age.Reason = corec.CheckFailed, "older than a week: choose it to run it"
	}
	v.add(age)
	if age.Status == corec.CheckFailed && stop(corec.CheckAge, true) {
		return v, nil
	}

	cond := corec.Check{Name: corec.CheckIf, Status: corec.CheckPassed, Expr: t.On.If}
	if t.On.If != "" {
		cond.Values = readFields(t.On.If, data)
		ok, err := condition(t.On.If, data)
		switch {
		case err != nil:
			cond.Status, cond.Reason, cond.Field = corec.CheckFailed, "if: "+err.Error(), "on.if"
		case !ok:
			cond.Status, cond.Reason = corec.CheckFailed, "if: didn't match"
		}
	}
	v.add(cond)
	if cond.Status == corec.CheckFailed && stop(corec.CheckIf, true) {
		return v, nil
	}

	wi, err := c.checkWorkItem(ctx, t, e, data, m, &v)
	if err != nil {
		return v, err
	}
	v.add(wi)
	if wi.Status == corec.CheckFailed {
		// Repeat and when need the work item; the inputs don't.
		if !m.all {
			v.skipRest(after(corec.CheckWorkItem, m)...)
			return v, nil
		}
		v.skipRest(corec.CheckRepeat, corec.CheckWhen)
	} else {
		rep := corec.Check{Name: corec.CheckRepeat, Status: corec.CheckPassed, Values: map[string]any{"policy": repeatPolicy(t)}}
		if m.eventOnly {
			rep.Status = corec.CheckNotReached
		} else if !v.newItem {
			run, reason, err := c.repeatRun(ctx, t, v.item.Key)
			if err != nil {
				return v, err
			}
			if reason != "" {
				rep.Status, rep.Reason, rep.Run = corec.CheckFailed, reason, run
				v.ran = run
			}
		}
		v.add(rep)
		if rep.Status == corec.CheckFailed && stop(corec.CheckRepeat, true) {
			return v, nil
		}

		when := corec.Check{Name: corec.CheckWhen, Status: corec.CheckPassed, Expr: t.When}
		if t.When != "" {
			runs := 0
			if !v.newItem {
				// runs: how many runs of this workflow the work item has
				// had, to bound a loop such as fix-ci with repeat: always.
				rs, err := c.o.Store.ReadModel().Runs(ctx, store.RunFilter{Project: t.Project, Workflow: t.Workflow, WorkItem: v.item.Key})
				if err != nil {
					return v, err
				}
				runs = len(rs)
			}
			status := v.item.Status
			if status == "" {
				status = store.WorkItemOpen
			}
			source := v.item.Source
			if source == "" {
				source = e.Type
			}
			wd := with(data, map[string]any{"work_item": map[string]any{"key": v.item.Key, "source": source, "links": linksOf(v.item, data), "status": status, "runs": runs}})
			when.Values = readFields(t.When, wd)
			ok, err := condition(t.When, wd)
			switch {
			case err != nil:
				when.Status, when.Reason, when.Field = corec.CheckFailed, "when: "+err.Error(), "when"
			case !ok:
				when.Status, when.Reason = corec.CheckFailed, "when: didn't hold"
			}
		}
		v.add(when)
		if when.Status == corec.CheckFailed && stop(corec.CheckWhen, true) {
			return v, nil
		}
	}

	inputs, field, err := triggerInputs(t, data)
	v.inputs = inputs
	in := corec.Check{Name: corec.CheckInputs, Status: corec.CheckPassed}
	if len(inputs) > 0 {
		in.Values = inputs
	}
	switch {
	case err != nil:
		in.Status, in.Reason, in.Field = corec.CheckFailed, field+": "+err.Error(), field
	case m.dry && t.Project != "" && t.Workflow != "":
		// What StartRun would check: the inputs against the workflow's.
		if _, err := c.o.Registry.Snapshot(t.Project, c.workflowName(t), inputs, nil); err != nil {
			in.Status, in.Reason, in.Field = corec.CheckFailed, "couldn't start: "+err.Error(), "inputs"
		}
	}
	v.add(in)
	return v, nil
}

// checkWorkItem finds the event's work item: by the key the trigger
// renders, making it if the trigger may (a dry run only says it would),
// or with match: links, the open work item linked to the event.
func (c *Core) checkWorkItem(ctx context.Context, t configc.Trigger, e store.ConnectorEvent, data map[string]any, m checkMode, v *verdict) (corec.Check, error) {
	ch := corec.Check{Name: corec.CheckWorkItem, Status: corec.CheckPassed}
	if t.WorkItem.Match == matchLinks {
		ch.Values = map[string]any{"match": matchLinks}
		if m.eventOnly {
			// Only a real event's link finds it.
			ch.Status, v.newItem = corec.CheckNotReached, true
			return ch, nil
		}
		wi, ok, err := c.linkedWorkItem(ctx, e)
		switch {
		case err != nil:
			return ch, err
		case !ok:
			ch.Status, ch.Reason = corec.CheckFailed, "no open work item is linked to "+orResource(e)
		case wi.Project != "" && wi.Project != t.Project:
			ch.Values["key"] = wi.Key
			ch.Status, ch.Reason = corec.CheckFailed, "the work item linked to it, "+wi.Key+", is in project "+wi.Project
		default:
			ch.Values["key"] = wi.Key
			v.item = wi
		}
		return ch, nil
	}
	tmpl := workItemKeyTemplate(t, data)
	ch.Expr = tmpl
	key, err := renderText(tmpl, data)
	key = strings.TrimSpace(key)
	switch {
	case err != nil:
		ch.Status, ch.Reason, ch.Field = corec.CheckFailed, "work item key: "+err.Error(), "work_item.key"
		return ch, nil
	case key == "":
		ch.Status, ch.Reason, ch.Field = corec.CheckFailed, "work item key is empty", "work_item.key"
		return ch, nil
	}
	ch.Values = map[string]any{"key": key}
	if m.eventOnly {
		v.item, v.newItem = store.WorkItem{Key: key, Project: t.Project, Source: e.Type, Links: e.Links}, true
		return ch, nil
	}
	if m.dry {
		wi, err := c.o.Store.ReadModel().WorkItem(ctx, key)
		switch {
		case err == nil:
			v.item = wi
			ch.Values["status"] = wi.Status
		case !errors.Is(err, store.ErrNotFound):
			return ch, err
		case t.WorkItem.Create:
			v.item, v.newItem = store.WorkItem{Key: key, Project: t.Project, Source: e.Type, Links: e.Links}, true
			ch.Values["new"] = true
		default:
			ch.Status, ch.Reason = corec.CheckFailed, "no work item "+key+", and the trigger doesn't create one"
		}
		return ch, nil
	}
	var wi store.WorkItem
	err = c.o.Store.Tx(ctx, func(q store.Querier) error {
		var err error
		wi, err = c.o.Store.EnsureWorkItem(ctx, q, store.WorkItem{
			Key: key, Project: t.Project, Source: e.Type, Links: e.Links, CreatedAt: time.Now(),
		}, t.WorkItem.Create)
		return err
	})
	switch {
	case errors.Is(err, store.ErrNotFound):
		ch.Status, ch.Reason = corec.CheckFailed, "no work item "+key+", and the trigger doesn't create one"
		return ch, nil
	case err != nil:
		return ch, err
	}
	v.item = wi
	ch.Values["status"] = wi.Status
	return ch, nil
}

// repeatPolicy is the trigger's repeat policy in config's words.
func repeatPolicy(t configc.Trigger) string {
	if t.Repeat == "" {
		return "never"
	}
	return t.Repeat
}

// linksOf is a work item's links, or the event's for one not made yet.
func linksOf(wi store.WorkItem, data map[string]any) any {
	if wi.Links != nil {
		return wi.Links
	}
	if ev, ok := data["event"].(map[string]any); ok {
		return ev["links"]
	}
	return nil
}

// readFields is the value of every field a condition reads, by its path
// ("event.payload.status"); a field the data doesn't have is nil.
func readFields(src string, data map[string]any) map[string]any {
	e, err := expr.ParseExpr(src)
	if err != nil {
		return nil
	}
	out := map[string]any{}
	for _, root := range []string{"event", "work_item"} {
		for _, path := range e.Paths(root) {
			var cur any = data[root]
			for _, p := range path {
				m, ok := cur.(map[string]any)
				if !ok {
					cur = nil
					break
				}
				cur = m[p]
			}
			out[root+"."+strings.Join(path, ".")] = cur
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
