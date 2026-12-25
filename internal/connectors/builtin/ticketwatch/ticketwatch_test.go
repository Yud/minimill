package ticketwatch

import (
	"encoding/json"
	"testing"
	"time"
)

type fields struct {
	Key    string   `json:"key"`
	Labels []string `json:"labels"`
}

func item(key string, updated int, labels ...string) Item {
	return Item{Key: key, Updated: time.Date(2026, 12, 3, 10, 0, updated, 0, time.UTC), Resource: "x:" + key,
		Payload: fields{Key: key, Labels: labels}}
}

var both = map[string]bool{"x.task.assigned": true, "x.task.changed": true}

func TestDiff(t *testing.T) {
	spec := Spec{IDPrefix: "x", TypePrefix: "x.task", Complete: true}

	// The first poll only records what's there.
	evs, c1, err := Diff(spec, []Item{item("1", 0), item("2", 0)}, nil, both)
	if err != nil || len(evs) != 0 {
		t.Fatalf("baseline: %v, %v", evs, err)
	}

	// 3 is new; 1 got a label; 2 was only touched (a comment).
	next := []Item{item("1", 5, "agent-ready"), item("2", 6), item("3", 7)}
	evs, c2, err := Diff(spec, next, c1, both)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, e := range evs {
		got[e.Type] = e.ID
	}
	if len(evs) != 2 || got["x.task.changed"] != "x:1:changed:2026-12-03T10:00:05Z" || got["x.task.assigned"] != "x:3:assigned:2026-12-03T10:00:07Z" {
		t.Fatalf("events = %+v", evs)
	}
	// A change says which fields changed; an assignment doesn't.
	for _, e := range evs {
		var p map[string]any
		_ = json.Unmarshal(e.Payload, &p)
		cf, has := p[ChangedFields]
		switch e.Type {
		case "x.task.changed":
			if list, _ := cf.([]any); len(list) != 1 || list[0] != "labels" || p["key"] != "1" {
				t.Errorf("changed payload = %s", e.Payload)
			}
		default:
			if has {
				t.Errorf("assigned payload = %s", e.Payload)
			}
		}
	}

	// The same listing and cursor give the same events: polling is safe
	// to repeat.
	again, _, _ := Diff(spec, next, c1, both)
	if len(again) != 2 || again[0].ID != evs[0].ID || again[1].ID != evs[1].ID {
		t.Fatalf("repeat = %+v", again)
	}

	// Only the wanted types are reported.
	only, _, _ := Diff(spec, next, c1, map[string]bool{"x.task.assigned": true})
	if len(only) != 1 || only[0].Type != "x.task.assigned" {
		t.Fatalf("assigned only = %+v", only)
	}

	// 3 is unassigned, then assigned again: a new event.
	_, c3, _ := Diff(spec, []Item{item("1", 5, "agent-ready"), item("2", 6)}, c2, both)
	evs, _, _ = Diff(spec, []Item{item("1", 5, "agent-ready"), item("2", 6), item("3", 30)}, c3, both)
	if len(evs) != 1 || evs[0].ID != "x:3:assigned:2026-12-03T10:00:30Z" {
		t.Fatalf("reassigned = %+v", evs)
	}
}

func TestDiffIncompleteListingKeepsTheRest(t *testing.T) {
	spec := Spec{IDPrefix: "x", TypePrefix: "x.task", Complete: true}
	_, c1, _ := Diff(spec, []Item{item("1", 0), item("2", 0)}, nil, both)
	// A listing cut short misses 2; it isn't forgotten, so it isn't
	// "assigned" again when the next full listing has it.
	spec.Complete = false
	_, c2, _ := Diff(spec, []Item{item("1", 0)}, c1, both)
	spec.Complete = true
	evs, _, _ := Diff(spec, []Item{item("1", 0), item("2", 0)}, c2, both)
	if len(evs) != 0 {
		t.Fatalf("events = %+v", evs)
	}
}

func TestDiffOldCursorIsABaseline(t *testing.T) {
	evs, _, err := Diff(Spec{IDPrefix: "x", TypePrefix: "x.task", Complete: true}, []Item{item("1", 0)}, json.RawMessage(`{"v":1,"seen":{"1":{"updated":"2026-12-03T10:00:00Z","fp":"abc"}}}`), both)
	if err != nil || len(evs) != 0 {
		t.Fatalf("%v, %v", evs, err)
	}
}

func TestByWatch(t *testing.T) {
	_, v2, _ := Diff(Spec{IDPrefix: "x", TypePrefix: "x.task"}, []Item{item("A", 0)}, nil, both)
	w, err := ByWatch(v2, "mine")
	if err != nil || len(w) != 1 || string(w["mine"]) != string(v2) {
		t.Fatalf("legacy = %v, %v", w, err)
	}
	w["search#1"] = json.RawMessage(`{"v":2}`)
	raw, err := w.Cursor()
	if err != nil {
		t.Fatal(err)
	}
	back, err := ByWatch(raw, "mine")
	if err != nil || len(back) != 2 || string(back["search#1"]) != `{"v":2}` {
		t.Fatalf("round trip = %v, %v", back, err)
	}
	if none, err := ByWatch(nil, "mine"); err != nil || len(none) != 0 {
		t.Fatalf("none = %v, %v", none, err)
	}
}

func TestMatchedAndWatch(t *testing.T) {
	spec := Spec{IDPrefix: "x:s1", TypePrefix: "x.search", NewKind: "matched", Watch: "s1"}
	_, c, _ := Diff(spec, []Item{item("A", 0)}, nil, nil)
	evs, _, err := Diff(spec, []Item{item("A", 0), item("B", 1)}, c, map[string]bool{"x.search.matched": true})
	if err != nil || len(evs) != 1 || evs[0].Type != "x.search.matched" || evs[0].ID != "x:s1:B:matched:2026-12-03T10:00:01Z" ||
		len(evs[0].Watches) != 1 || evs[0].Watches[0] != "s1" {
		t.Fatalf("events = %+v, %v", evs, err)
	}
}

func TestCurrent(t *testing.T) {
	spec := Spec{IDPrefix: "x", TypePrefix: "x.task", Complete: true, Current: true, Watch: "w"}
	evs, cur, err := Diff(spec, []Item{item("1", 0, "a"), item("2", 1)}, json.RawMessage(`"kept"`), map[string]bool{"x.task.assigned": true})
	if err != nil || string(cur) != `"kept"` {
		t.Fatalf("cursor %s, %v", cur, err)
	}
	if len(evs) != 2 || evs[0].ID != "x:1:current-assigned:2026-12-03T10:00:00Z" || evs[1].Type != "x.task.assigned" || evs[0].Watches[0] != "w" {
		t.Fatalf("events = %+v", evs)
	}
	if string(evs[0].Payload) != `{"key":"1","labels":["a"]}` {
		t.Fatalf("payload = %s", evs[0].Payload)
	}
}
