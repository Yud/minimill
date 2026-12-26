package ticketwatch_test

import (
	"encoding/json"
	"testing"

	"github.com/Yud/minimill/internal/connectors/builtin/ticketwatch"
)

func TestComments(t *testing.T) {
	item := func(cs ...ticketwatch.Comment) []ticketwatch.Commented {
		return []ticketwatch.Commented{{Key: "a", Payload: map[string]string{"key": "ENG-1"}, Comments: cs}}
	}
	old := ticketwatch.Comment{ID: "1", Created: "2026-01-01T00:00:01Z", Body: "Old."}
	evs, cur, err := ticketwatch.Comments("t", "t.commented", "", true, item(old), nil)
	if err != nil || len(evs) != 0 {
		t.Fatalf("first poll: %v, %v", evs, err)
	}
	// Minimill's own comment isn't new; a person's is, and so is every one
	// of theirs, oldest first.
	own := ticketwatch.Comment{ID: "2", Created: "2026-01-01T00:00:02Z", Body: ticketwatch.WithMarker("On it.")}
	two := ticketwatch.Comment{ID: "4", Created: "2026-01-01T00:00:04Z", Body: "Two."}
	one := ticketwatch.Comment{ID: "3", Created: "2026-01-01T00:00:03Z", Body: "One."}
	evs, cur, err = ticketwatch.Comments("t", "t.commented", "", true, item(two, own, one, old), cur)
	if err != nil || len(evs) != 1 {
		t.Fatalf("events = %v, %v", evs, err)
	}
	var p struct {
		NewComments []struct{ Body string } `json:"new_comments"`
	}
	if err := json.Unmarshal(evs[0].Payload, &p); err != nil || len(p.NewComments) != 2 || p.NewComments[0].Body != "One." || p.NewComments[1].Body != "Two." {
		t.Fatalf("payload = %s, %v", evs[0].Payload, err)
	}
	if evs, _, _ = ticketwatch.Comments("t", "t.commented", "", true, item(two, own, one, old), cur); len(evs) != 0 {
		t.Fatalf("again: %v", evs)
	}
	// Only Minimill's own: no event.
	evs, _, _ = ticketwatch.Comments("t", "t.commented", "", true, item(own, old), nil)
	if len(evs) != 0 {
		t.Fatalf("baseline: %v", evs)
	}
}
