package core

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
)

// Running a trigger on the tickets that already match. A trigger reacts to events from when it's turned on; tickets
// that matched before start nothing unless you choose them. The connector
// lists what matches now (a Current watch), and the ones you choose are
// stored and routed to that trigger only, the way any event is.

// scopedEvent is an event and the scope it's stored under.
type scopedEvent struct {
	key string
	e   connector.Event
}

// sourceResult is what one connector answered for what matches now.
type sourceResult struct {
	src    corec.TestSource
	events []scopedEvent
}

// currentSources asks each connector of the project that reports a
// trigger's event what matches its query now, as events of its type, each
// with the scope it's stored under. A connector's error is its own; the
// others still answer. A trigger on an interface event asks every
// connector of the project implementing it.
func (c *Core) currentSources(ctx context.Context, t configc.Trigger) ([]sourceResult, error) {
	if c.o.Connectors == nil {
		return nil, fmt.Errorf("%w: no connectors are available", corec.ErrInvalid)
	}
	if t.Repo == "" {
		return nil, fmt.Errorf("%w: trigger %s: project %s isn't usable", corec.ErrInvalid, t.ID, cmp.Or(t.ProjectName, t.Project))
	}
	srcs := c.eventSources(ctx, t.Repo, t.On.Event)
	if len(srcs) == 0 {
		return nil, fmt.Errorf("%w: no connector configured for project %s reports %s", corec.ErrInvalid, cmp.Or(t.ProjectName, t.Project), t.On.Event)
	}
	var out []sourceResult
	for _, src := range srcs {
		key := EventScope(src.conn.Scope, src.name)
		query := src.def.Query
		switch {
		case query == "" && src.def.Resource != "":
			// An event about a PR or the like happens later: nothing
			// matches now.
			continue
		case query == "":
			return nil, fmt.Errorf("%w: %s can't start runs", corec.ErrInvalid, src.own)
		}
		with, err := c.watchWith(ctx, t, src.manifest, src.own)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", corec.ErrInvalid, err)
		}
		r := sourceResult{src: corec.TestSource{Connector: src.name, Scope: key, Event: src.own, Query: query, With: with, AskedAt: time.Now()}}
		var input json.RawMessage
		if len(with) > 0 {
			var err error
			if input, err = json.Marshal(with); err != nil {
				return nil, err
			}
		}
		res, err := c.o.Connectors.Poll(ctx, src.conn.Scope, src.name, []connector.Watch{{
			ID: WatchID(query, with), Query: query, Input: input, Events: []string{src.own}, Current: true,
		}}, nil)
		if err != nil {
			r.src.Error = err.Error()
			out = append(out, r)
			continue
		}
		for _, e := range res.Events {
			if e.Type == src.own {
				r.events = append(r.events, scopedEvent{key, e})
			}
		}
		r.src.Count = len(r.events)
		out = append(out, r)
	}
	return out, nil
}

// currentEvents is what matches a trigger's query now, from every
// connector; the first connector's error fails it.
func (c *Core) currentEvents(ctx context.Context, t configc.Trigger) ([]scopedEvent, error) {
	rs, err := c.currentSources(ctx, t)
	if err != nil {
		return nil, err
	}
	var out []scopedEvent
	for _, r := range rs {
		if r.src.Error != "" {
			return nil, fmt.Errorf("%s: %s", r.src.Connector, r.src.Error)
		}
		out = append(out, r.events...)
	}
	return out, nil
}

// TestTrigger is a dry run of a trigger: what each connector fetched, and every check on each item.
// changed pretends those fields changed on a "changed" event. It works for
// a trigger that's off, or not saved yet.
func (c *Core) TestTrigger(ctx context.Context, t configc.Trigger, changed []string) (corec.TriggerTest, error) {
	out := corec.TriggerTest{Sources: []corec.TestSource{}, Tickets: []corec.CurrentTicket{}}
	rs, err := c.currentSources(ctx, t)
	if err != nil {
		return out, err
	}
	var evs []scopedEvent
	for _, r := range rs {
		if r.src.Error == "" {
			if conn, ok := c.sourceConnector(ctx, t, r.src.Connector); ok {
				if res, err := c.o.Connectors.Check(ctx, conn.Scope, r.src.Connector); err == nil {
					r.src.Account = res.Account
				}
			}
		}
		out.Sources = append(out.Sources, r.src)
		evs = append(evs, r.events...)
	}
	out.Tickets, err = c.tryTickets(ctx, t, evs, changed)
	return out, err
}

// sourceConnector is the project's settings for a connector.
func (c *Core) sourceConnector(ctx context.Context, t configc.Trigger, name string) (configc.Connector, bool) {
	for _, src := range c.eventSources(ctx, t.Repo, t.On.Event) {
		if src.name == name {
			return src.conn, true
		}
	}
	return configc.Connector{}, false
}

// tryTickets makes a trigger's checks on each event, as a dry run.
func (c *Core) tryTickets(ctx context.Context, t configc.Trigger, evs []scopedEvent, changed []string) ([]corec.CurrentTicket, error) {
	out := make([]corec.CurrentTicket, 0, len(evs))
	for _, se := range evs {
		e := storedEvent(se.key, se.e, time.Now())
		if len(changed) > 0 {
			e.Payload = pretendChanged(e.Payload, changed)
		}
		ct := corec.CurrentTicket{Event: eventView(e)}
		data, err := eventData(e)
		if err != nil {
			ct.Reason = "the event's payload isn't JSON: " + err.Error()
			ct.Checks = []corec.Check{}
			out = append(out, ct)
			continue
		}
		v, err := c.runChecks(ctx, t, e, data, checkMode{dry: true, chosen: true})
		if err != nil {
			return nil, err
		}
		ct.Runs, ct.Reason, ct.WorkItem, ct.Inputs, ct.Ran, ct.Checks = v.ok(), v.reason, v.item.Key, v.inputs, v.ran, v.checks
		out = append(out, ct)
	}
	return out, nil
}

// pretendChanged sets a "changed" event's changed_fields, so a dry run can
// try a trigger's if: on it. Other payloads are left as they are.
func pretendChanged(payload json.RawMessage, fields []string) json.RawMessage {
	var m map[string]any
	if json.Unmarshal(payload, &m) != nil {
		return payload
	}
	if _, ok := m["changed_fields"]; !ok {
		return payload
	}
	m["changed_fields"] = fields
	b, err := json.Marshal(m)
	if err != nil {
		return payload
	}
	return b
}

// RunCurrent runs an enabled trigger on the tickets you chose from
// TestTrigger, by their event ids: each is stored and routed to the
// trigger alone, so it records a decision like any event, and its run
// id makes choosing it twice start one run. It returns the ids it didn't
// find: the ticket changed or stopped matching since it was listed.
func (c *Core) RunCurrent(ctx context.Context, t configc.Trigger, ids []string) (missing []string, err error) {
	if !t.Enabled {
		return nil, fmt.Errorf("%w: trigger %s is off; turn it on first", corec.ErrInvalid, t.ID)
	}
	evs, err := c.currentEvents(ctx, t)
	if err != nil {
		return nil, err
	}
	byID := map[string]scopedEvent{}
	for _, se := range evs {
		byID[se.e.ID] = se
	}
	now := time.Now()
	tx, err := c.o.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	q := sqlQuerier{tx}
	for _, id := range ids {
		se, ok := byID[id]
		if !ok {
			missing = append(missing, id)
			continue
		}
		key, e := se.key, se.e
		if _, err := c.o.Store.SaveEvent(ctx, q, storedEvent(key, e, now)); err != nil {
			return nil, err
		}
		if _, err := dbos.Enqueue[string](c.dbos, eventsQueue, routeWorkflow, routeInput{Scope: key, Event: e.ID, Trigger: t.ID},
			dbos.WithEnqueueWorkflowID("cur_"+shortHash(key, e.ID, t.ID)),
			dbos.WithEnqueueApplicationVersion(appVersion),
			dbos.WithEnqueueTransaction(tx)); err != nil {
			return nil, fmt.Errorf("core: queueing event %s: %w", e.ID, err)
		}
	}
	return missing, tx.Commit()
}

func storedEvent(scope string, e connector.Event, received time.Time) store.ConnectorEvent {
	return store.ConnectorEvent{Scope: scope, ID: e.ID, Type: e.Type, Resource: e.Resource, OccurredAt: e.OccurredAt,
		Links: e.Links, Payload: e.Payload, ReceivedAt: received, Watches: e.Watches}
}
