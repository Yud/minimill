package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/store"
)

// The route step: the run waits for events on its
// work item, and timers, and runs a child workflow for each, one at a
// time, until a child ends with an outcome its done_when lists. Events
// arrive as DBOS messages on routeTopic, which queue up while a child runs
// and are read in order. Everything it decides depends on checkpointed
// results (messages, the clock read in steps), so a rerun after a crash
// takes the same path.

// routeTopic is the topic a waiting run's route step reads its messages on.
const routeTopic = "route"

// Kinds of route messages.
const (
	routeEvent    = "event"     // an event on the work item, from the router
	routeMarkDone = "mark_done" // you pressed Mark done
	routeAnswer   = "answer"    // your answer to the route's timeout question
	routeRetry    = "retry"     // you pressed Retry on a failed child's notice
)

// Choices of the timeout question.
const (
	choiceWaitLonger = "wait_longer"
	choiceEnd        = "end"
)

// routeMsg is a message to a waiting route step.
type routeMsg struct {
	Kind string `json:"kind"`
	// For an event: where it's stored, its type, and the interface event
	// the type implements, if any.
	Scope     string `json:"scope,omitempty"`
	Event     string `json:"event,omitempty"`
	Type      string `json:"type,omitempty"`
	Interface string `json:"interface,omitempty"`
	// For an answer: the inbox item and the choice. For a retry: the
	// failed child's notice.
	Item   int64  `json:"item,omitempty"`
	Choice string `json:"choice,omitempty"`
	// For mark done: the wait you saw, by its step and when it started.
	Step  int64     `json:"step,omitempty"`
	Since time.Time `json:"since,omitzero"`
}

// inWait says whether the run is still in the wait a mark done is for. A
// message can stay queued after its wait ended, for example from a double
// click, and must not end the next wait.
func (r *runState) inWait(name string, msg routeMsg) (bool, error) {
	return dbos.RunAsStep(r.ctx, func(cx context.Context) (bool, error) {
		waits, err := r.c.o.Store.ReadModel().RouteWaits(cx)
		return slices.ContainsFunc(waits, func(w store.RouteWait) bool {
			return w.Run == r.run && int64(w.Step) == msg.Step && w.StartedAt.Equal(msg.Since)
		}), err
	}, dbos.WithStepName(name))
}

// retryNote starts the note of a row that runs a failed child again.
const retryNote = "retry: "

// routeKind is the kind of the row each handled event or timer gets under
// the route step; the child's steps go under it.
const routeKind = "route_case"

// routeEnd is how a route step ended: the outcome, and the output of the
// child that ended it.
type routeEnd struct {
	outcome string
	output  json.RawMessage
}

// retryCase is what a failed child's notice can run again: its case and
// the event (empty for a timer).
type retryCase struct {
	i    int
	ev   map[string]any
	note string
}

func (r *runState) route(f *frame, s *configc.Step, ref store.StepRef, name string) (map[string]any, error) {
	an := name + "#1"
	step, _, err := r.begin(ref, an, false)
	if err != nil {
		return nil, err
	}
	timeout, _ := configc.ParseDuration(s.Route.Timeout)
	if timeout <= 0 {
		timeout, _ = configc.ParseDuration(configc.RouteTimeout)
	}
	type setup struct {
		WorkItem string    `json:"work_item"`
		Start    time.Time `json:"start"`
	}
	st, err := dbos.RunAsStep(r.ctx, func(cx context.Context) (setup, error) {
		run, err := r.c.o.Store.ReadModel().Run(cx, r.run)
		if err != nil {
			return setup{}, err
		}
		if run.WorkItem == "" {
			return setup{}, errors.New("a route step waits for events on the run's work item, and this run has none: no step before it opened a PR or started from a ticket")
		}
		return setup{WorkItem: run.WorkItem, Start: wallNow()}, nil
	}, dbos.WithStepName(an+".setup"))
	if err != nil {
		return nil, r.fail(an, step, err.Error())
	}
	var events []string
	next := map[int]time.Time{} // timer case → when it fires next
	for i, c := range s.Route.On {
		if c.Every != "" {
			d, _ := configc.ParseDuration(c.Every)
			next[i] = st.Start.Add(d)
		} else if !slices.Contains(events, c.Event) {
			events = append(events, c.Event)
		}
	}
	deadline := st.Start.Add(timeout)
	var asked int64 // the open timeout question, if any
	round := 0      // rows under the step: one per event or timer handled
	// Failed children's notices you can retry, by inbox item. Built from
	// checkpointed results in the same order on a rerun.
	retries := map[int64]retryCase{}
	for seq := 1; ; seq++ {
		if _, err := r.tx(fmt.Sprintf("%s.wait%d", an, seq), func(cx context.Context, q store.Querier) (int64, error) {
			return 0, r.c.o.Store.WaitForEvents(cx, q, store.RouteWait{Run: r.run, Step: step, Project: r.snap.Project.ID, WorkItem: st.WorkItem, Events: events}, 1, time.Now())
		}); err != nil {
			return nil, err
		}
		now, err := dbos.RunAsStep(r.ctx, func(context.Context) (time.Time, error) { return wallNow(), nil },
			dbos.WithStepName(fmt.Sprintf("%s.now%d", an, seq)))
		if err != nil {
			return nil, err
		}
		until := now.Add(forever)
		for _, t := range next {
			if t.Before(until) {
				until = t
			}
		}
		if asked == 0 && deadline.Before(until) {
			until = deadline
		}
		wait := until.Sub(now)
		if wait < 0 {
			wait = 0
		}
		msg, err := dbos.Recv[routeMsg](r.ctx, routeTopic, wait)
		if errors.Is(err, context.DeadlineExceeded) {
			msg, err = routeMsg{}, nil // the wait ran out: a timer, or the timeout
		}
		if err != nil {
			return nil, err
		}
		var end *routeEnd
		switch msg.Kind {
		case routeEvent:
			round++
			end, err = r.routeEvent(f, s, step, an, round, msg, retries)
		case routeRetry:
			rt, ok := retries[msg.Item]
			if !ok {
				continue // sent again, or for a notice already retried
			}
			delete(retries, msg.Item)
			round++
			end, err = r.routeCase(f, s, step, an, round, rt.i, rt.ev, retryNote+rt.note, retries)
		case routeMarkDone:
			ok, err := r.inWait(fmt.Sprintf("%s.inwait%d", an, seq), msg)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue // for a wait that is over
			}
			end = &routeEnd{outcome: configc.OutcomeMarkedDone}
		case routeAnswer:
			if msg.Item != asked || asked == 0 {
				continue // an answer sent again, or to an old question
			}
			switch msg.Choice {
			case choiceEnd:
				end = &routeEnd{outcome: configc.OutcomeTimedOut}
			case "abort":
				return nil, &aborted{step: step}
			default: // wait longer
				asked, deadline = 0, now.Add(timeout)
			}
		default: // the wait ran out: a timer, or the timeout
			at, err := dbos.RunAsStep(r.ctx, func(context.Context) (time.Time, error) { return wallNow(), nil },
				dbos.WithStepName(fmt.Sprintf("%s.woke%d", an, seq)))
			if err != nil {
				return nil, err
			}
			if asked == 0 && !at.Before(deadline) {
				if asked, err = r.askTimeout(s, step, an, seq, timeout); err != nil {
					return nil, err
				}
				continue
			}
			for i := range s.Route.On {
				t, ok := next[i]
				if !ok || at.Before(t) {
					continue
				}
				d, _ := configc.ParseDuration(s.Route.On[i].Every)
				next[i] = at.Add(d)
				round++
				end, err = r.routeCase(f, s, step, an, round, i, map[string]any{}, fmt.Sprintf("timer: every %s", s.Route.On[i].Every), retries)
				break // one timer at a time; another due fires on the next pass
			}
		}
		if err != nil {
			return nil, err
		}
		if end == nil {
			continue
		}
		return r.endRoute(step, an, asked, end)
	}
}

// endRoute ends a route step with its outcome: it stops waiting, closes a
// timeout question still open, and succeeds with the output of the child
// that ended it. The parent goes on with steps.<id>.outcome.
func (r *runState) endRoute(step store.StepID, an string, asked int64, end *routeEnd) (map[string]any, error) {
	if _, err := r.tx(an+".stop", func(cx context.Context, q store.Querier) (int64, error) {
		now := time.Now()
		if asked != 0 {
			b, _ := json.Marshal(map[string]any{"choice": "", "comment": "the route ended: " + end.outcome})
			if err := r.c.o.Store.AnswerItem(cx, q, store.InboxID(asked), b, now); err != nil && !errors.Is(err, store.ErrAlreadyAnswered) {
				return 0, err
			}
		}
		if err := r.c.o.Store.HandleEvent(cx, q, r.run, step, 1, "ended: "+end.outcome, now); err != nil {
			return 0, err
		}
		return 0, r.c.o.Store.EndRouteWait(cx, q, r.run, now)
	}); err != nil {
		return nil, err
	}
	out := end.output
	if len(out) == 0 {
		out = json.RawMessage("null")
	}
	if err := r.succeed(an, step, 1, out, "", nil); err != nil {
		return nil, err
	}
	res := result(out, store.StepSucceeded)
	res["outcome"] = end.outcome
	return res, nil
}

// askTimeout puts the timeout question in your inbox: wait longer, or end
// the route. The route keeps handling events while it's open.
func (r *runState) askTimeout(s *configc.Step, step store.StepID, an string, seq int, timeout time.Duration) (int64, error) {
	msg := fmt.Sprintf("%s has waited %s for events. Wait another %s, or end it?", s.ID, human(timeout), human(timeout))
	body, _ := json.Marshal(map[string]any{"message": msg, "show": []string{}, "choices": []string{choiceWaitLonger, choiceEnd}, "route": true})
	return r.tx(fmt.Sprintf("%s.ask%d", an, seq), func(cx context.Context, q store.Querier) (int64, error) {
		id, err := r.c.o.Store.Notify(cx, q, r.run, step, 1, store.InboxRequest{Kind: store.InboxDecision, Title: msg, Body: body}, time.Now())
		return int64(id), err
	})
}

// routeEvent handles an event: the first case on its type whose if holds
// runs its child. An event no case takes is recorded as skipped, so the
// run page says why nothing happened.
func (r *runState) routeEvent(f *frame, s *configc.Step, step store.StepID, an string, round int, msg routeMsg, retries map[int64]retryCase) (*routeEnd, error) {
	rn := fmt.Sprintf("%s[%d]", an, round)
	type choice struct {
		Case  int            `json:"case"`
		Event map[string]any `json:"event"`
		Why   string         `json:"why"`
	}
	ch, err := dbos.RunAsStep(r.ctx, func(cx context.Context) (choice, error) {
		e, err := r.c.o.Store.ReadModel().ConnectorEvent(cx, msg.Scope, msg.Event)
		if err != nil {
			return choice{Case: -1, Why: "the event isn't stored: " + err.Error()}, nil
		}
		data, err := eventData(e)
		if err != nil {
			return choice{Case: -1, Why: "the event's payload isn't JSON: " + err.Error()}, nil
		}
		ev := data["event"].(map[string]any)
		why := "no case is on " + e.Type
		for i, c := range s.Route.On {
			if c.Event == "" || (c.Event != e.Type && c.Event != msg.Interface) {
				continue
			}
			if c.If == "" {
				return choice{Case: i, Event: ev}, nil
			}
			ok, err := condition(c.If, with(r.data(f), map[string]any{"event": ev}))
			if err != nil {
				why = fmt.Sprintf("case %d: if: %v", i+1, err)
				continue
			}
			if ok {
				return choice{Case: i, Event: ev}, nil
			}
			why = fmt.Sprintf("case %d: if didn't match", i+1)
		}
		return choice{Case: -1, Event: ev, Why: why}, nil
	}, dbos.WithStepName(rn+".choose"))
	if err != nil {
		return nil, err
	}
	summary := map[string]any{"type": msg.Type, "id": msg.Event}
	if ch.Event != nil {
		summary["resource"] = ch.Event["resource"]
		if p, ok := ch.Event["payload"].(map[string]any); ok {
			for _, k := range []string{"state", "conclusion", "author", "url"} {
				if v, ok := p[k]; ok {
					summary[k] = v
				}
			}
		}
	}
	if ch.Case < 0 {
		ref := store.StepRef{Parent: step, Round: round, Workflow: f.wf.Name, StepID: s.ID + ".skipped", Kind: routeKind}
		cs, _, err := r.begin(ref, rn+"/skip#1", false)
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal(map[string]any{"event": summary})
		_, err = r.tx(rn+"/skip#1.skip", func(cx context.Context, q store.Querier) (int64, error) {
			return 0, r.c.o.Store.SkipStep(cx, q, r.run, cs, 1, b, "Not handled: "+ch.Why, time.Now())
		})
		return nil, err
	}
	return r.routeCase(f, s, step, an, round, ch.Case, ch.Event, eventNote(summary), retries)
}

func eventNote(summary map[string]any) string {
	n := fmt.Sprint(summary["type"])
	if res, ok := summary["resource"].(string); ok && res != "" {
		n += " on " + res
	}
	return n
}

// routeCase runs case i's child for an event (ev, empty for a timer):
// the child is loaded as accepted now, its inputs rendered with `event`,
// and it runs in the run's workspace under a row of its own. A child that
// fails, can't start, or ends in a way the parent didn't expect goes to
// your inbox and the route keeps waiting; one that ends with an outcome
// in done_when ends the route. A child that failed or couldn't start can
// be retried from its notice: retries remembers its case and event.
func (r *runState) routeCase(f *frame, s *configc.Step, step store.StepID, an string, round, i int, ev map[string]any, note string, retries map[int64]retryCase) (*routeEnd, error) {
	c := s.Route.On[i]
	rn := fmt.Sprintf("%s[%d]", an, round)
	if _, err := r.tx(rn+".handle", func(cx context.Context, q store.Querier) (int64, error) {
		return 0, r.c.o.Store.HandleEvent(cx, q, r.run, step, 1, note, time.Now())
	}); err != nil {
		return nil, err
	}
	ref := store.StepRef{Parent: step, Round: round, Workflow: f.wf.Name, StepID: fmt.Sprintf("%s.on%d", s.ID, i+1), Kind: routeKind}
	cs, _, err := r.begin(ref, rn+"/case#1", false)
	if err != nil {
		return nil, err
	}
	summary := map[string]any{"note": note, "workflow": c.Run}
	if strings.HasPrefix(note, retryNote) {
		summary["retry"] = true
	}
	if len(ev) > 0 {
		summary["event"] = map[string]any{"type": ev["type"], "resource": ev["resource"], "id": ev["id"]}
	} else {
		summary["timer"] = c.Every
	}
	type loaded struct {
		Snap json.RawMessage `json:"snap"`
		Err  string          `json:"err"`
	}
	ld, err := dbos.RunAsStep(r.ctx, func(context.Context) (loaded, error) {
		v, err := renderValue(anyMap(c.With), with(r.data(f), map[string]any{"event": ev}))
		if err != nil {
			return loaded{Err: "with: " + err.Error()}, nil
		}
		snap, err := r.c.o.Registry.RouteChild(r.snap.Project.ID, c.RunID, c.Run, v.(map[string]any))
		if err != nil {
			return loaded{Err: fmt.Sprintf("couldn't start %s: %v", c.Run, err)}, nil
		}
		b, err := json.Marshal(snap)
		return loaded{Snap: b}, err
	}, dbos.WithStepName(rn+".child"))
	if err != nil {
		return nil, err
	}
	// title is one short line. more is Markdown and raw an error as it
	// came: the notice shows them when opened.
	notice := func(title, more, raw string, retry bool) error {
		b := map[string]any{"message": title, "body": more, "route": true, "step": int64(cs)}
		if raw != "" {
			b["error"] = raw
		}
		if retry {
			b["retry"] = true
		}
		body, _ := json.Marshal(b)
		id, err := r.tx(rn+".notice", func(cx context.Context, q store.Querier) (int64, error) {
			id, err := r.c.o.Store.Notify(cx, q, r.run, cs, 1, store.InboxRequest{Kind: store.InboxNotice, Title: title, Body: body}, time.Now())
			return int64(id), err
		})
		if err == nil && retry {
			retries[id] = retryCase{i: i, ev: ev, note: note}
		}
		return err
	}
	finish := func(status, msg string) error {
		summary["status"] = status
		b, _ := json.Marshal(summary)
		_, err := r.tx(rn+"/case#1.end", func(cx context.Context, q store.Querier) (int64, error) {
			now := time.Now()
			switch status {
			case store.StepFailed:
				return 0, r.c.o.Store.FailStep(cx, q, r.run, cs, 1, store.Failure{Error: msg}, now)
			case store.StepSkipped:
				return 0, r.c.o.Store.SkipStep(cx, q, r.run, cs, 1, b, msg, now)
			}
			return 0, r.c.o.Store.SucceedStep(cx, q, r.run, cs, 1, b, nil, now)
		})
		return err
	}
	if ld.Err != "" {
		if err := finish(store.StepFailed, ld.Err); err != nil {
			return nil, err
		}
		return nil, notice("Couldn't start "+c.Run, stillWaiting, ld.Err, true)
	}
	var snap configc.RunSnapshot
	if err := json.Unmarshal(ld.Snap, &snap); err != nil {
		return nil, err
	}
	child := snap.Workflows[snap.Workflow]
	cf := &frame{wf: child, parent: cs, path: rn + "/", inputs: snap.Inputs, steps: map[string]any{}, lib: &snap}
	walkErr := r.walk(cf)
	var e *ended
	var sf *stepFailed
	var su *skipUp
	var ab *aborted
	outcome := ""
	switch {
	case walkErr == nil:
	case errors.As(walkErr, &e):
		outcome = e.outcome
	case errors.As(walkErr, &su):
		if err := finish(store.StepSkipped, su.note); err != nil {
			return nil, err
		}
		return nil, nil
	case errors.As(walkErr, &sf):
		if err := finish(store.StepFailed, sf.msg); err != nil {
			return nil, err
		}
		title := c.Run + " failed"
		if sf.why != "" {
			title += ": " + sf.why
		}
		return nil, notice(title, stillWaiting, sf.msg, true)
	case errors.As(walkErr, &ab):
		return nil, walkErr // you chose Abort: the run ends
	default:
		return nil, walkErr
	}
	summary["outcome"] = outcome
	out, err := dbos.RunAsStep(r.ctx, func(context.Context) (json.RawMessage, error) {
		v, err := renderValue(anyMap(child.Output), r.data(cf))
		if err != nil {
			return nil, fmt.Errorf("%s output: %w", child.Name, err)
		}
		return json.Marshal(v)
	}, dbos.WithStepName(rn+".output"))
	if err != nil {
		if err := finish(store.StepFailed, err.Error()); err != nil {
			return nil, err
		}
		return nil, notice(c.Run+" ran, but its output couldn't be read", stillWaiting, err.Error(), true)
	}
	if outcome != "" && slices.Contains(s.Route.DoneWhen, outcome) {
		if err := finish(store.StepSucceeded, ""); err != nil {
			return nil, err
		}
		return &routeEnd{outcome: outcome, output: out}, nil
	}
	if outcome != "" && child.Outcomes[outcome] == "failed" {
		if err := finish(store.StepFailed, fmt.Sprintf("%s ended with %s", c.Run, outcome)); err != nil {
			return nil, err
		}
		return nil, notice(fmt.Sprintf("%s failed: ended with %s", c.Run, outcome), stillWaiting, "", true)
	}
	if err := finish(store.StepSucceeded, ""); err != nil {
		return nil, err
	}
	// The parent was checked against the child it loaded with; a child
	// accepted since can end in ways the parent never saw.
	if frozen := r.snap.Workflows[c.Run]; outcome != "" && frozen != nil {
		if _, ok := frozen.Outcomes[outcome]; !ok {
			return nil, notice(fmt.Sprintf("%s ended with %s, which step %s doesn't expect", c.Run, outcome, s.ID),
				fmt.Sprintf("%s Check `%s`'s outcomes against the `done_when` of step `%s`.", stillWaiting, c.Run, s.ID), "", false)
		}
	}
	return nil, nil
}

// stillWaiting ends a notice about a route step's child.
const stillWaiting = "The run is still waiting for the next event."

// human writes a duration in days or hours.
func human(d time.Duration) string {
	if d >= 48*time.Hour && d%(24*time.Hour) == 0 {
		return fmt.Sprintf("%d days", int(d/(24*time.Hour)))
	}
	return d.String()
}
