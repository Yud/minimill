package connectortest

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/contracts/connector"
)

// A shared test suite for connectors that implement tracker. It works like
// the code host one: a connector's test gives it a fake of the service
// that the suite can change (TrackerFake) and ways to poll and act
// (TrackerEnv), and lists what it doesn't support yet. The suite runs a
// scenario for each event and action the connector does support and
// checks the payloads against the interface's schemas.

// TicketSpec is a ticket on the fake service.
type TicketSpec struct {
	Title, Team, Project string
	// Assignee is who has the ticket. Empty means the account the
	// connector uses.
	Assignee string
	// Status is open, done or canceled. Empty means open.
	Status string
}

// TrackerFake is the fake service. Every change it takes must look like a
// change on the real one: the service's own clock moves forward.
type TrackerFake interface {
	// AddTicket creates a ticket and returns its key.
	AddTicket(TicketSpec) string
	// UpdateTicket changes a ticket.
	UpdateTicket(key string, change func(*TicketSpec))
	// AddComment adds a comment by someone.
	AddComment(key, author, body string)
	// Comments are the bodies of the comments on a ticket, oldest first.
	Comments(key string) []string
	// Status is the ticket's status: open, done or canceled.
	Status(key string) string
	// Lock makes the service refuse every move of the ticket, as a
	// workflow rule or a missing permission would.
	Lock(key string)
}

// TrackerEnv is a connector and its fake, new for each scenario.
type TrackerEnv struct {
	Fake TrackerFake
	Poll func(watches []connector.Watch, cursor connector.Cursor) (connector.PollResult, error)
	Act  func(name string, input json.RawMessage) (json.RawMessage, error)
}

// Tracker is the suite for one connector.
type Tracker struct {
	Manifest connectorsdk.Manifest
	Setup    func(t *testing.T) TrackerEnv
	// Unsupported lists the interface events (ticket.created) and actions
	// (ticket.comment) the connector doesn't have yet. The suite fails
	// when one listed is implemented, and when one that isn't listed is
	// missing.
	Unsupported []string
	// NoTeams is set when the tracker has no teams, so its tickets don't
	// report one.
	NoTeams bool
}

// Run runs the suite.
func (s Tracker) Run(t *testing.T) {
	impl := s.m(t).Implements[connector.Tracker]
	var skipped []string
	check := func(name string, has bool) bool {
		listed := slices.Contains(s.Unsupported, name)
		switch {
		case has && listed:
			t.Errorf("%s is implemented: take it off Unsupported", name)
		case !has && !listed:
			t.Errorf("%s isn't implemented: add it to Unsupported, or implement it", name)
		}
		if !has {
			skipped = append(skipped, name)
		}
		return has
	}
	events := map[string]func(*testing.T, *trackerRun){
		"ticket.created":   scenarioTicketCreated,
		"ticket.commented": scenarioTicketCommented,
	}
	for _, name := range []string{"ticket.created", "ticket.commented"} {
		_, has := impl.Events[name]
		if check(name, has) {
			t.Run(name, func(t *testing.T) { events[name](t, s.start(t)) })
		}
	}
	_, hasComment := impl.Actions["ticket.comment"]
	if check("ticket.comment", hasComment) {
		t.Run("ticket.comment", func(t *testing.T) { scenarioTicketComment(t, s.start(t)) })
	}
	_, hasUpdate := impl.Actions["ticket.update"]
	if check("ticket.update", hasUpdate) {
		t.Run("ticket.update", func(t *testing.T) { scenarioTicketUpdate(t, s.start(t)) })
	}
	if len(skipped) > 0 {
		t.Logf("not supported yet: %s", strings.Join(skipped, ", "))
	}
}

// m is the manifest as Minimill reads it.
func (s Tracker) m(t *testing.T) connector.Manifest {
	t.Helper()
	var m connector.Manifest
	if err := json.Unmarshal(MustJSON(s.Manifest), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func (s Tracker) start(t *testing.T) *trackerRun {
	return &trackerRun{Tracker: s, m: s.m(t), env: s.Setup(t)}
}

// trackerRun is one scenario: the fake and the cursor of its watches.
type trackerRun struct {
	Tracker
	m       connector.Manifest
	env     TrackerEnv
	cursor  connector.Cursor
	watches []connector.Watch
}

// watch adds a watch of an interface event.
func (r *trackerRun) watch(event string) {
	own := r.m.Implements[connector.Tracker].Events[event]
	def := r.m.Events[own]
	w := connector.Watch{ID: event, Events: []string{own}}
	if def.Query != "" {
		w.Query, w.Input = def.Query, MustJSON(map[string]any{})
	}
	r.watches = append(r.watches, w)
}

// poll polls the watches and returns the events, whose payloads must fit
// the interface's schema for their event.
func (r *trackerRun) poll(t *testing.T) []map[string]any {
	t.Helper()
	res, err := r.env.Poll(r.watches, r.cursor)
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	r.cursor = res.Cursor
	var out []map[string]any
	for _, e := range res.Events {
		name := r.m.InterfaceEventOf(e.Type)
		_, ev, _ := connector.SplitInterface(name)
		def, ok := connector.Interfaces[connector.Tracker].Events[ev]
		if !ok {
			t.Fatalf("event %s is no tracker event", e.Type)
		}
		if err := payloads.Validate(ev, def.PayloadSchema, e.Payload); err != nil {
			t.Fatalf("%s payload %s: %v", ev, e.Payload, err)
		}
		var p map[string]any
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			t.Fatal(err)
		}
		p["_event"] = ev
		out = append(out, p)
	}
	return out
}

// expect polls and checks the events are of the given kinds, in order.
func (r *trackerRun) expect(t *testing.T, want ...string) []map[string]any {
	t.Helper()
	evs := r.poll(t)
	var got []string
	for _, e := range evs {
		got = append(got, fmt.Sprint(e["_event"]))
	}
	if !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	return evs
}

// act runs an interface action under the connector's own name.
func (r *trackerRun) act(t *testing.T, name string, input map[string]any) map[string]any {
	t.Helper()
	out, err := r.env.Act(r.m.Implements[connector.Tracker].Actions[name], MustJSON(input))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	schema := connector.Interfaces[connector.Tracker].Actions[name].OutputSchema
	if err := payloads.Validate(name+".output", schema, out); err != nil {
		t.Fatalf("%s output %s: %v", name, out, err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func scenarioTicketCreated(t *testing.T, r *trackerRun) {
	f := r.env.Fake
	f.AddTicket(TicketSpec{Title: "Older"})
	f.AddTicket(TicketSpec{Title: "Finished long ago", Status: "done"})
	r.watch("ticket.created")
	r.expect(t) // turning it on reports what's there: nothing
	r.expect(t)

	// In any team or project, whoever has it.
	key := f.AddTicket(TicketSpec{Title: "Fix rounding", Team: "core", Project: "billing", Assignee: "kim"})
	evs := r.expect(t, "ticket.created")
	e := evs[0]
	if e["key"] != key || e["summary"] != "Fix rounding" || (!r.NoTeams && e["team"] != "core") || e["project"] != "billing" {
		t.Errorf("payload = %v", e)
	}
	r.expect(t) // once

	// Created and completed between two checks: still created.
	quick := f.AddTicket(TicketSpec{Title: "Quick"})
	f.UpdateTicket(quick, func(s *TicketSpec) { s.Status = "done" })
	gone := f.AddTicket(TicketSpec{Title: "Dropped"})
	f.UpdateTicket(gone, func(s *TicketSpec) { s.Status = "canceled" })
	evs = r.expect(t, "ticket.created", "ticket.created")
	if evs[0]["key"] != quick || evs[1]["key"] != gone {
		t.Errorf("keys = %v, %v", evs[0]["key"], evs[1]["key"])
	}
	r.expect(t)

	// A change to an older ticket isn't a creation.
	f.UpdateTicket(key, func(s *TicketSpec) { s.Title = "Renamed" })
	r.expect(t)
}

func scenarioTicketCommented(t *testing.T, r *trackerRun) {
	f := r.env.Fake
	mine := f.AddTicket(TicketSpec{Title: "Mine"})
	other := f.AddTicket(TicketSpec{Title: "Theirs", Assignee: "kim"})
	done := f.AddTicket(TicketSpec{Title: "Finished"})
	f.AddComment(mine, "dana", "Before the trigger.")
	r.watch("ticket.commented")
	r.expect(t) // turning it on reports what's there: nothing

	f.AddComment(mine, "dana", "Can you look?")
	evs := r.expect(t, "ticket.commented")
	cs, _ := evs[0]["new_comments"].([]any)
	if evs[0]["key"] != mine || len(cs) != 1 {
		t.Fatalf("payload = %v", evs[0])
	}
	c, _ := cs[0].(map[string]any)
	if c["author"] != "dana" || c["body"] != "Can you look?" || c["created"] == "" {
		t.Errorf("comment = %v", c)
	}
	r.expect(t) // once

	// One event per ticket per check, with every new comment, in order.
	f.AddComment(mine, "dana", "One.")
	f.AddComment(mine, "lee", "Two.")
	evs = r.expect(t, "ticket.commented")
	cs, _ = evs[0]["new_comments"].([]any)
	if len(cs) != 2 || cs[0].(map[string]any)["body"] != "One." || cs[1].(map[string]any)["body"] != "Two." {
		t.Errorf("new_comments = %v", cs)
	}
	r.expect(t)

	// Not on tickets of others, nor on tickets that are finished.
	f.AddComment(other, "dana", "Not for you.")
	f.UpdateTicket(done, func(s *TicketSpec) { s.Status = "done" })
	f.AddComment(done, "dana", "Too late.")
	r.expect(t)
}

func scenarioTicketComment(t *testing.T, r *trackerRun) {
	key := r.env.Fake.AddTicket(TicketSpec{Title: "Mine"})
	got := r.act(t, "ticket.comment", map[string]any{"key": key, "body": "On it."})
	if got["url"] == "" {
		t.Errorf("output = %v", got)
	}
	if c := r.env.Fake.Comments(key); !slices.Equal(c, []string{"On it."}) {
		t.Errorf("comments = %v", c)
	}
}

func scenarioTicketUpdate(t *testing.T, r *trackerRun) {
	f := r.env.Fake
	key := f.AddTicket(TicketSpec{Title: "Mine"})
	if got := r.act(t, "ticket.update", map[string]any{"key": key, "status": "done"}); got["changed"] != true || f.Status(key) != "done" {
		t.Fatalf("output = %v, status %s", got, f.Status(key))
	}
	if got := r.act(t, "ticket.update", map[string]any{"key": key, "status": "done"}); got["changed"] != false {
		t.Errorf("already done: output = %v", got)
	}

	// A move the service refuses leaves the ticket as it is.
	stuck := f.AddTicket(TicketSpec{Title: "Stuck"})
	f.Lock(stuck)
	got := r.act(t, "ticket.update", map[string]any{"key": stuck, "status": "in_progress"})
	if got["changed"] != false || got["reason"] == nil || got["reason"] == "" {
		t.Errorf("locked: output = %v, want changed false with a reason", got)
	}
	if f.Status(stuck) != "open" {
		t.Errorf("a refused move changed the ticket to %s", f.Status(stuck))
	}
}
