// Package ticketwatch turns two listings of the tickets assigned to you
// into "assigned" and "changed" events, the way the tracker connectors
// watch.
//
// Each poll lists the open tickets assigned to you. The cursor is what the
// last poll saw: each ticket's key, when it was last updated, and a
// fingerprint of its fields. Comparing the two gives the events:
//
//   - assigned: a ticket that wasn't in the last listing;
//   - changed: one whose fields (summary, description, status, labels…)
//     differ, not only its update time, so a comment alone isn't a change.
//     Its payload lists the fields that changed, as changed_fields, so a
//     trigger can react to one ("only when the status changes").
//
// A first poll, with no cursor, only records what's there: tickets already
// assigned when you add a trigger don't start runs. A ticket unassigned
// and later assigned again is "assigned" again, with a new id.
package ticketwatch

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/Yud/minimill/connectorsdk"
	"slices"
	"sort"
	"time"
)

// cursorVersion changes when the cursor's format does; an older cursor is
// treated as none. It changes too when a field is added to a ticket's
// payload: every ticket's fingerprint changes, and the next poll would
// report them all as changed.
const cursorVersion = 3

// ChangedFields is the payload field that lists what changed.
const ChangedFields = "changed_fields"

// Item is a ticket in a listing.
type Item struct {
	Key      string
	Updated  time.Time
	Resource string
	Links    []string
	// Payload is the event's payload: the ticket's fields. Its JSON is
	// what the fingerprint covers.
	Payload any
}

// Spec says how to name events.
type Spec struct {
	// IDPrefix starts every event id, such as "asana" or
	// "jira:acme.atlassian.net".
	IDPrefix string
	// TypePrefix starts every event type, such as "asana.task".
	TypePrefix string
	// NewKind names the event for a ticket new to the listing:
	// "assigned" when it's empty. A search's listing says "matched".
	NewKind string
	// Watch, when set, is the id of the watch that listed the tickets:
	// events name it, so only its triggers get them.
	Watch string
	// Complete is false when the listing was cut short: tickets missing
	// from it are kept in the cursor instead of being forgotten.
	Complete bool
	// Current reports every ticket listed, for a watch that asks what
	// matches now (connectorsdk.Watch.Current), and leaves the cursor alone.
	Current bool
}

type cursor struct {
	V    int             `json:"v"`
	Seen map[string]seen `json:"seen"`
}

type seen struct {
	Updated time.Time `json:"updated"`
	// Fields holds a short hash of each top-level payload field.
	Fields map[string]string `json:"fields"`
}

// Diff compares a listing with the last one (the cursor) and returns the
// events the wanted types ask for, and the new cursor. The same listing
// and cursor always give the same events and ids.
func Diff(spec Spec, items []Item, raw json.RawMessage, wanted map[string]bool) ([]connectorsdk.Event, json.RawMessage, error) {
	if spec.Current {
		evs, err := current(spec, items, wanted)
		return evs, raw, err
	}
	var last cursor
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &last); err != nil {
			return nil, nil, fmt.Errorf("reading the cursor: %w", err)
		}
	}
	baseline := last.V != cursorVersion || last.Seen == nil
	next := cursor{V: cursorVersion, Seen: map[string]seen{}}
	if !spec.Complete && !baseline {
		for k, s := range last.Seen {
			next.Seen[k] = s
		}
	}
	newKind := spec.NewKind
	if newKind == "" {
		newKind = "assigned"
	}
	assigned, changed := spec.TypePrefix+"."+newKind, spec.TypePrefix+".changed"
	var events []connectorsdk.Event
	for _, it := range items {
		payload, fields, err := split(it.Payload)
		if err != nil {
			return nil, nil, err
		}
		now := seen{Updated: it.Updated.UTC(), Fields: map[string]string{}}
		for name, raw := range fields {
			sum := sha256.Sum256(raw)
			now.Fields[name] = hex.EncodeToString(sum[:8])
		}
		next.Seen[it.Key] = now
		if baseline {
			continue
		}
		before, ok := last.Seen[it.Key]
		var typ, kind string
		var changedFields []string
		if !ok {
			typ, kind = assigned, newKind
		} else {
			changedFields = differ(before.Fields, now.Fields)
			if len(changedFields) == 0 {
				continue
			}
			typ, kind = changed, "changed"
		}
		if !wanted[typ] {
			continue
		}
		if kind == "changed" {
			fields[ChangedFields], _ = json.Marshal(changedFields)
			if payload, err = json.Marshal(fields); err != nil {
				return nil, nil, err
			}
		}
		events = append(events, connectorsdk.Event{
			ID:         fmt.Sprintf("%s:%s:%s:%s", spec.IDPrefix, it.Key, kind, now.Updated.Format(time.RFC3339Nano)),
			Type:       typ,
			Resource:   it.Resource,
			OccurredAt: now.Updated,
			Links:      it.Links,
			Payload:    payload,
		})
		if spec.Watch != "" {
			events[len(events)-1].Watches = []string{spec.Watch}
		}
	}
	out, err := json.Marshal(next)
	return events, out, err
}

// Done is a watched ticket's state at a poll.
type Done struct {
	// Completed is true when the ticket is done or canceled.
	Completed bool
	Updated   time.Time
	Links     []string
	// Payload is the event's payload: the ticket's fields.
	Payload any
}

type doneCursor struct {
	Completed bool `json:"completed"`
}

// Completed watches one ticket by its resource. It reports the ticket as
// an event of type typ once it is completed, if the watch asks for it:
// also when it was already completed at the first poll. It returns the
// watch's new cursor. A ticket that is reopened and completed again is
// reported again, with a new id.
func Completed(idPrefix, typ string, w connectorsdk.Watch, d Done, last json.RawMessage) ([]connectorsdk.Event, json.RawMessage, error) {
	var prev doneCursor
	if len(last) > 0 && string(last) != "null" {
		if err := json.Unmarshal(last, &prev); err != nil {
			return nil, nil, fmt.Errorf("reading the cursor: %w", err)
		}
	}
	next, err := json.Marshal(doneCursor{Completed: d.Completed})
	if err != nil {
		return nil, nil, err
	}
	if !d.Completed || prev.Completed || !slices.Contains(w.Events, typ) {
		return nil, next, nil
	}
	payload, err := json.Marshal(d.Payload)
	if err != nil {
		return nil, nil, err
	}
	updated := d.Updated.UTC()
	return []connectorsdk.Event{{
		ID:         fmt.Sprintf("%s:%s:completed:%s", idPrefix, w.Resource, updated.Format(time.RFC3339Nano)),
		Type:       typ,
		Resource:   w.Resource,
		OccurredAt: updated,
		Links:      d.Links,
		Payload:    payload,
	}}, next, nil
}

// split marshals a payload and splits it into its top-level fields.
// current reports each ticket listed as an event of each wanted type: a
// "changed" one with no changed_fields. Ids say "current", so they never
// match an event a poll reported, and a trigger's run id from one stays
// its own.
func current(spec Spec, items []Item, wanted map[string]bool) ([]connectorsdk.Event, error) {
	newKind := spec.NewKind
	if newKind == "" {
		newKind = "assigned"
	}
	var events []connectorsdk.Event
	for _, it := range items {
		payload, fields, err := split(it.Payload)
		if err != nil {
			return nil, err
		}
		for _, kind := range []string{newKind, "changed"} {
			typ := spec.TypePrefix + "." + kind
			if !wanted[typ] {
				continue
			}
			p := payload
			if kind == "changed" {
				fields[ChangedFields] = json.RawMessage("[]")
				if p, err = json.Marshal(fields); err != nil {
					return nil, err
				}
			}
			e := connectorsdk.Event{
				ID:         fmt.Sprintf("%s:%s:current-%s:%s", spec.IDPrefix, it.Key, kind, it.Updated.UTC().Format(time.RFC3339Nano)),
				Type:       typ,
				Resource:   it.Resource,
				OccurredAt: it.Updated.UTC(),
				Links:      it.Links,
				Payload:    p,
			}
			if spec.Watch != "" {
				e.Watches = []string{spec.Watch}
			}
			events = append(events, e)
		}
	}
	return events, nil
}

func split(p any) (json.RawMessage, map[string]json.RawMessage, error) {
	payload, err := json.Marshal(p)
	if err != nil {
		return nil, nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return nil, nil, fmt.Errorf("a payload must be a JSON object: %w", err)
	}
	return payload, fields, nil
}

// differ lists, in order, the fields added, removed or changed.
func differ(before, now map[string]string) []string {
	var out []string
	for name, h := range now {
		if before[name] != h {
			out = append(out, name)
		}
	}
	for name := range before {
		if _, ok := now[name]; !ok {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// Wanted collects the event types the watches on a query ask for.
func Wanted(watches []connectorsdk.Watch, query string) map[string]bool {
	out := map[string]bool{}
	for _, w := range watches {
		if w.Query != query {
			continue
		}
		for _, e := range w.Events {
			out[e] = true
		}
	}
	return out
}

// ChangedSchema adds changed_fields to a ticket payload's schema and
// example, for a "changed" event's manifest entry.
func ChangedSchema(schema, example string, exampleChanged ...string) (json.RawMessage, json.RawMessage) {
	var s map[string]any
	if err := json.Unmarshal([]byte(schema), &s); err != nil {
		panic("ticketwatch: bad schema: " + err.Error())
	}
	props, _ := s["properties"].(map[string]any)
	props[ChangedFields] = map[string]any{
		"type": "array", "items": map[string]any{"type": "string"},
		"description": "the fields that changed since the last poll, such as status or labels",
	}
	req, _ := s["required"].([]any)
	s["required"] = append(req, ChangedFields)
	var e map[string]any
	if err := json.Unmarshal([]byte(example), &e); err != nil {
		panic("ticketwatch: bad example: " + err.Error())
	}
	e[ChangedFields] = exampleChanged
	sj, _ := json.Marshal(s)
	ej, _ := json.Marshal(e)
	return sj, ej
}

// Watches holds one listing's cursor per watch, so a connector with
// several watches keeps them apart in its one cursor.
type Watches map[string]json.RawMessage

// ByWatch reads a connector's cursor. One written before cursors were
// kept per watch belongs to the watch legacy.
func ByWatch(raw json.RawMessage, legacy string) (Watches, error) {
	out := Watches{}
	if len(raw) == 0 || string(raw) == "null" {
		return out, nil
	}
	var c struct {
		Watches Watches `json:"watches"`
		V       int     `json:"v"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("reading the cursor: %w", err)
	}
	if c.V != 0 {
		out[legacy] = raw
		return out, nil
	}
	if c.Watches != nil {
		out = c.Watches
	}
	return out, nil
}

// Cursor writes the cursors of the watches polled; the others are
// dropped, and start again from a baseline if they come back.
func (w Watches) Cursor() (json.RawMessage, error) {
	return json.Marshal(struct {
		Watches Watches `json:"watches"`
	}{w})
}
