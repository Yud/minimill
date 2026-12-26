package core

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/Yud/minimill/internal/contracts/base"
	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
)

// The router: events a
// connector reported are stored once each, and each new one is routed by a
// durable workflow of its own that decides, for every trigger on its type,
// whether to start a run, and records why.

const (
	// eventsQueue runs one routing workflow at a time, so two events about
	// the same work item can't both pass its repeat check.
	eventsQueue   = "events"
	routeWorkflow = "minimill.route"
	// staleAfter is how old an event may be and still start a run; older
	// ones, such as those caught up on after a long stop, are recorded
	// and skipped, for you to choose from.
	staleAfter = 7 * 24 * time.Hour
)

// Repeat policies.
const (
	repeatNever        = "never"
	repeatAfterFailure = "after_failure"
	repeatAlways       = "always"
)

// EventScope is the key events and cursors are stored under: a connector
// and the folder whose config configures it, such as
// "asana@/Users/me/work".
func EventScope(scope base.Scope, connectorName string) string {
	return connectorName + "@" + string(scope)
}

// parseEventScope splits an EventScope.
func parseEventScope(s string) (connectorName string, scope base.Scope) {
	name, folder, _ := strings.Cut(s, "@")
	return name, base.Scope(folder)
}

// pollCursor is the name the cursor of a scope's poll is stored under: a
// connector gets one cursor for all its watches.
const pollCursor = "poll"

// Receive stores what a poll returned: the events not stored before, and
// the scope's new cursor, in one transaction, together with a routing
// workflow for each new event. So the cursor never moves past an
// event that wasn't stored, and a stored event is routed exactly once. It
// returns how many events were new.
func (c *Core) Receive(ctx context.Context, scope base.Scope, connectorName string, res connector.PollResult) (int, error) {
	key := EventScope(scope, connectorName)
	now := time.Now()
	tx, err := c.o.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	q := sqlQuerier{tx}
	fresh := 0
	for _, e := range res.Events {
		if e.ID == "" || e.Type == "" {
			return 0, fmt.Errorf("core: connector %s reported an event without an id or type", connectorName)
		}
		isNew, err := c.o.Store.SaveEvent(ctx, q, store.ConnectorEvent{
			Scope: key, ID: e.ID, Type: e.Type, Resource: e.Resource, OccurredAt: e.OccurredAt,
			Links: e.Links, Payload: e.Payload, ReceivedAt: now, Watches: e.Watches,
		})
		if err != nil {
			return 0, err
		}
		if !isNew {
			continue
		}
		fresh++
		id := "evt_" + shortHash(key, e.ID)
		if _, err := dbos.Enqueue[string](c.dbos, eventsQueue, routeWorkflow, routeInput{Scope: key, Event: e.ID},
			dbos.WithEnqueueWorkflowID(id),
			dbos.WithEnqueueApplicationVersion(appVersion),
			dbos.WithEnqueueTransaction(tx)); err != nil {
			return 0, fmt.Errorf("core: queueing event %s: %w", e.ID, err)
		}
	}
	if err := c.o.Store.SaveCursor(ctx, q, key, pollCursor, json.RawMessage(res.Cursor), now); err != nil {
		return 0, err
	}
	return fresh, tx.Commit()
}

// routeInput names the stored event a routing workflow decides on.
type routeInput struct {
	Scope string
	Event string
	// Trigger, when set, routes the event to that trigger only: a ticket
	// you chose to run when turning it on (RunCurrent). Chosen events
	// start runs however old they are.
	Trigger string
}

// routeWorkflowFn decides, for each trigger on the event's type, whether
// to start a run. Every decision is one DBOS step that first looks for a
// decision or run already made, so a rerun after a crash makes the same
// ones and never starts a second run.
func (c *Core) routeWorkflowFn(ctx dbos.Context, in routeInput) (string, error) {
	// Runs waiting for events on the event's resource get it first, and
	// no trigger sees it. However old
	// the event is: a wait outlasts a stop, and the event it waited for is
	// the same news a week later.
	if in.Trigger == "" {
		ds, err := dbos.RunAsStep(ctx, func(cx context.Context) ([]delivery, error) {
			return c.waitingRuns(cx, in)
		}, dbos.WithStepName("waiting"))
		if err != nil {
			return "", err
		}
		for _, d := range ds {
			if err := dbos.Send(ctx, d.Run, d.Msg, routeTopic); err != nil {
				return "", err
			}
			if _, err := dbos.RunAsStep(ctx, func(cx context.Context) (bool, error) {
				return true, c.record(cx, store.Decision{
					Trigger: "run:" + d.Run, Scope: in.Scope, EventID: in.Event,
					Outcome: store.DecisionDelivered, Run: store.RunID(d.Run), WorkItem: d.WorkItem,
					Reason: "delivered to run " + d.Run + ", which waits for it",
				})
			}, dbos.WithStepName("delivered:"+d.Run)); err != nil {
				return "", err
			}
		}
		if len(ds) > 0 {
			return fmt.Sprintf("delivered to %d run(s)", len(ds)), nil
		}
	}
	// The triggers are read once and checkpointed, so a rerun walks the
	// same list even if the file changed meanwhile.
	triggers, err := dbos.RunAsStep(ctx, func(cx context.Context) ([]configc.Trigger, error) {
		e, err := c.o.Store.ReadModel().ConnectorEvent(cx, in.Scope, in.Event)
		if err != nil {
			return nil, err
		}
		ts, err := c.triggersFor(cx, in.Scope, e)
		if in.Trigger != "" {
			ts = slices.DeleteFunc(ts, func(t configc.Trigger) bool { return t.ID != in.Trigger })
		}
		return ts, err
	}, dbos.WithStepName("triggers"))
	if err != nil {
		return "", err
	}
	started := 0
	for _, t := range triggers {
		d, err := dbos.RunAsStep(ctx, func(cx context.Context) (store.Decision, error) {
			return c.decide(cx, in, t)
		}, dbos.WithStepName("trigger:"+t.ID))
		if err != nil {
			return "", err
		}
		if d.Outcome == store.DecisionStarted {
			started++
		}
	}
	return fmt.Sprintf("%d trigger(s), %d run(s) started", len(triggers), started), nil
}

// delivery is the waiting run an event goes to, if any.
type delivery struct {
	Run      string   `json:"run"`
	WorkItem string   `json:"work_item"`
	Msg      routeMsg `json:"msg"`
}

// waitingRuns finds the runs waiting for an event. A route step waits when
// its work item links the event's resource (or one of its links) and one of
// its cases is on the event's type or the interface event it implements:
// the oldest such wait wins. Every agent's wait_for on one of the event's
// links, for its type, gets it too: two runs blocked by one ticket both wake.
func (c *Core) waitingRuns(ctx context.Context, in routeInput) ([]delivery, error) {
	if c.o.Connectors == nil {
		return nil, nil
	}
	rm := c.o.Store.ReadModel()
	waits, err := rm.RouteWaits(ctx)
	if err != nil || len(waits) == 0 {
		return nil, err
	}
	e, err := rm.ConnectorEvent(ctx, in.Scope, in.Event)
	if err != nil {
		return nil, err
	}
	name, folder := parseEventScope(in.Scope)
	if !strings.HasPrefix(e.Type, name+".") {
		return nil, nil
	}
	m, err := c.o.Connectors.Manifest(ctx, folder, name)
	if err != nil {
		return nil, err
	}
	links := append([]string{e.Resource}, e.Links...)
	var out []delivery
	routed := false
	for _, w := range waits {
		if !slices.ContainsFunc(w.Events, func(ev string) bool { return triggerMatches(ev, m, e.Type) }) {
			continue
		}
		if w.Agent {
			if !c.matchesWait(ctx, w.Project, w.Conditions, w.RunValues, m, e) {
				continue
			}
		} else {
			if routed {
				continue
			}
			wi, err := rm.WorkItem(ctx, w.WorkItem)
			if err != nil {
				continue
			}
			if !slices.ContainsFunc(links, func(l string) bool { return l != "" && slices.Contains(wi.Links, l) }) {
				continue
			}
			routed = true
		}
		out = append(out, delivery{Run: string(w.Run), WorkItem: w.WorkItem, Msg: routeMsg{
			Kind: routeEvent, Scope: in.Scope, Event: in.Event, Type: e.Type, Interface: m.InterfaceEventOf(e.Type),
		}})
	}
	return out, nil
}

// triggersFor returns the triggers on an event's type, or the interface
// event it implements, whose project gets
// the connector from the event's scope: the nearest folder config above it
// that configures the connector. So nested configs don't both react. An
// event that says which watches reported it goes only to the triggers on
// those watches: one with parameters {jql: project = ACME} doesn't see
// project BETA's events.
func (c *Core) triggersFor(ctx context.Context, scope string, e store.ConnectorEvent) ([]configc.Trigger, error) {
	name, folder := parseEventScope(scope)
	if !strings.HasPrefix(e.Type, name+".") {
		return nil, nil
	}
	m, err := c.o.Connectors.Manifest(ctx, folder, name)
	if err != nil {
		return nil, err
	}
	query := ""
	if len(e.Watches) > 0 {
		query = m.Events[e.Type].Query
	}
	var out []configc.Trigger
	for _, b := range c.o.Registry.Triggers() {
		// The event's own type, or the interface event it implements.
		if !triggerMatches(b.On.Event, m, e.Type) {
			continue
		}
		if len(e.Watches) > 0 {
			with, err := c.watchWith(ctx, b, m, e.Type)
			if err != nil {
				c.o.Logger.Warn("can't match a trigger to an event", "trigger", b.ID, "event", e.Type, "err", err)
				continue
			}
			if !slices.Contains(e.Watches, WatchID(query, with)) {
				continue
			}
		}
		// A trigger whose project is unknown has no repo; it's kept, to
		// record why it didn't run.
		if b.Repo != "" {
			s, ok := c.connectorScope(b.Repo, name)
			if !ok || s != folder {
				continue
			}
		}
		out = append(out, b)
	}
	return out, nil
}

// connectorScope returns the folder whose config gives a repo the
// connector.
func (c *Core) connectorScope(repo configc.RepoPath, name string) (base.Scope, bool) {
	conn, ok := c.connectorSettings(repo, name)
	return conn.Scope, ok
}

// connectorSettings returns a repo's settings for a connector.
func (c *Core) connectorSettings(repo configc.RepoPath, name string) (configc.Connector, bool) {
	s, err := c.o.Registry.Settings(repo)
	if err != nil {
		return configc.Connector{}, false
	}
	conn, ok := s.Connectors[name]
	return conn, ok
}

// TriggerRunID is the id of the run a trigger starts for an event: the
// same every time, so starting it twice finds the first.
func TriggerRunID(trigger, eventID string) string {
	return "trg_" + shortHash(trigger, eventID)
}

// decide makes and records one trigger's decision on an event.
func (c *Core) decide(ctx context.Context, in routeInput, t configc.Trigger) (store.Decision, error) {
	rm := c.o.Store.ReadModel()
	ds, err := rm.Decisions(ctx, in.Scope, in.Event)
	if err != nil {
		return store.Decision{}, err
	}
	for _, d := range ds {
		if d.Trigger == t.ID {
			return d, nil // decided before a crash
		}
	}
	runID := TriggerRunID(t.ID, in.Event)
	d := store.Decision{Trigger: t.ID, Scope: in.Scope, EventID: in.Event}
	if r, err := rm.Run(ctx, store.RunID(runID)); err == nil {
		// Started before a crash, not yet recorded.
		d.Outcome, d.Run, d.WorkItem = store.DecisionStarted, r.ID, r.WorkItem
		return d, c.record(ctx, d)
	} else if !errors.Is(err, store.ErrNotFound) {
		return d, err
	}
	e, err := rm.ConnectorEvent(ctx, in.Scope, in.Event)
	if err != nil {
		return d, err
	}
	data, err := eventData(e)
	if err != nil {
		d.Outcome, d.Reason = store.DecisionSkipped, "the event's payload isn't JSON: "+err.Error()
		return d, c.record(ctx, d)
	}
	v, err := c.runChecks(ctx, t, e, data, checkMode{chosen: in.Trigger != ""})
	if err != nil {
		return d, err
	}
	d.WorkItem = v.item.Key
	if !v.ok() {
		d.Outcome, d.Reason, d.Checks = store.DecisionSkipped, v.reason, v.json()
		return d, c.record(ctx, d)
	}
	id, err := c.StartRun(ctx, corec.StartRun{
		Project: t.Project, Workflow: t.Workflow, Inputs: v.inputs,
		RunID: runID, WorkItem: v.item.Key, Trigger: t.ID,
	})
	if err != nil {
		c.o.Logger.Warn("trigger couldn't start its run", "trigger", t.ID, "event", in.Event, "err", err)
		v.add(failed(corec.CheckStart, "couldn't start: "+err.Error()))
		d.Outcome, d.Reason, d.Checks = store.DecisionSkipped, v.reason, v.json()
		return d, c.record(ctx, d)
	}
	start := passed(corec.CheckStart)
	start.Run = id
	v.add(start)
	d.Outcome, d.Run, d.Checks = store.DecisionStarted, store.RunID(id), v.json()
	return d, c.record(ctx, d)
}

// matchLinks is a trigger's work_item.match that finds the work item by
// the event's links.
const matchLinks = "links"

func orResource(e store.ConnectorEvent) string {
	if e.Resource != "" {
		return e.Resource
	}
	return "the event"
}

func (c *Core) record(ctx context.Context, d store.Decision) error {
	d.DecidedAt = time.Now()
	return c.o.Store.Tx(ctx, func(q store.Querier) error { return c.o.Store.RecordDecision(ctx, q, d) })
}

// repeatRun says why the trigger's repeat policy doesn't allow another
// run of its workflow on the work item in its project, and which run
// stops it, or returns "".
func (c *Core) repeatRun(ctx context.Context, t configc.Trigger, key string) (run, reason string, err error) {
	if t.Repeat == repeatAlways {
		return "", "", nil
	}
	runs, err := c.o.Store.ReadModel().Runs(ctx, store.RunFilter{Project: t.Project, Workflow: t.Workflow, WorkItem: key})
	if err != nil || len(runs) == 0 {
		return "", "", err
	}
	if t.Repeat == repeatAfterFailure {
		for _, r := range runs {
			switch r.Status {
			case store.RunFailed, store.RunAborted, store.RunCancelled:
			case store.RunSucceeded:
				return string(r.ID), fmt.Sprintf("already ran (%s succeeded; again only after a failure)", r.ID), nil
			default:
				return string(r.ID), fmt.Sprintf("already running (%s)", r.ID), nil
			}
		}
		return "", "", nil
	}
	return string(runs[0].ID), fmt.Sprintf("already ran (%s; once per work item)", runs[0].ID), nil
}

// isStale reports whether an event happened more than a week before it
// was received.
func isStale(e store.ConnectorEvent) bool {
	return !e.OccurredAt.IsZero() && e.ReceivedAt.Sub(e.OccurredAt) > staleAfter
}

// eventData is what a trigger's templates and conditions see.
func eventData(e store.ConnectorEvent) (map[string]any, error) {
	var payload any = map[string]any{}
	if len(e.Payload) > 0 {
		if err := json.Unmarshal(e.Payload, &payload); err != nil {
			return nil, err
		}
	}
	links := make([]any, len(e.Links))
	for i, l := range e.Links {
		links[i] = l
	}
	ev := map[string]any{"id": e.ID, "type": e.Type, "resource": e.Resource, "links": links, "payload": payload}
	if !e.OccurredAt.IsZero() {
		ev["occurred_at"] = e.OccurredAt.UTC().Format(time.RFC3339)
	}
	return map[string]any{"event": ev}, nil
}

// workItemKeyTemplate is the template of a trigger's work item key: its
// own, else the ticket's key. An event about no ticket, such as a branch's
// update, has no key: each event is its own work item.
func workItemKeyTemplate(t configc.Trigger, data map[string]any) string {
	if t.WorkItem.Key != "" {
		return t.WorkItem.Key
	}
	if ev, ok := data["event"].(map[string]any); ok {
		if p, ok := ev["payload"].(map[string]any); ok {
			if _, ok := p["key"]; !ok {
				return "{{ event.id }}"
			}
		}
	}
	return "{{ event.payload.key }}"
}

// WatchID names the watch on a query with parameters: the query's name,
// plus a short hash of the parameters when there are any. Triggers with
// the same parameters share it.
func WatchID(query string, with map[string]any) string {
	if len(with) == 0 {
		return query
	}
	b, _ := json.Marshal(with) // map keys are sorted, so it's stable
	return query + "#" + shortHash(string(b))[:8]
}

// shortHash is a short, stable, lower-case id from its parts.
func shortHash(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:]))[:20]
}
