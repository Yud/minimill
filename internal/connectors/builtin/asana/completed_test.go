package asana_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Yud/minimill/internal/connectors/builtin/asana"
	"github.com/Yud/minimill/internal/contracts/connector"
)

// watchedTask is a task a resource watch asks for, assigned to someone
// else.
func watchedTask(gid, modified string, completed bool) string {
	done := "false"
	if completed {
		done = "true"
	}
	return `{"gid":"` + gid + `","name":"Task ` + gid + `","notes":"","completed":` + done + `,"modified_at":"` + modified + `",` +
		`"permalink_url":"https://app.asana.com/0/222/` + gid + `","assignee":{"name":"Someone Else"},"tags":[],` +
		`"memberships":[{"project":{"name":"Sandbox"},"section":{"name":"To do"}}]}`
}

func TestPollCompleted(t *testing.T) {
	h := setup(t, token)
	m, err := h.Manifest(context.Background(), "", "asana")
	if err != nil {
		t.Fatal(err)
	}
	if got := m.InterfaceEventOf(asana.EventCompleted); got != "tracker.ticket.completed" {
		t.Fatalf("interface event = %q", got)
	}
	watches := []connector.Watch{}
	for _, gid := range []string{"1001", "1002", "1003"} {
		watches = append(watches, connector.Watch{ID: "asana:" + gid, Resource: "asana:" + gid, Events: []string{asana.EventCompleted}})
	}
	pollAll := func(cursor connector.Cursor) connector.PollResult {
		t.Helper()
		res, err := h.Poll(context.Background(), "sandbox", "asana", watches, cursor)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	// 1001 is open now and completed later. 1002 is completed already.
	// 1003 is gone. All are assigned to someone else.
	watchedTasks["1001"] = watchedTask("1001", "2026-12-01T10:00:00.000Z", false)
	watchedTasks["1002"] = watchedTask("1002", "2026-12-01T10:00:00.000Z", true)
	first := pollAll(nil)
	if len(first.Events) != 1 || first.Events[0].Resource != "asana:1002" || first.Events[0].Type != asana.EventCompleted {
		t.Fatalf("first poll = %+v", first.Events)
	}
	var p asana.Ticket
	if err := json.Unmarshal(first.Events[0].Payload, &p); err != nil || p.Key != "1002" || p.Assignee != "Someone Else" {
		t.Fatalf("payload = %s, %v", first.Events[0].Payload, err)
	}
	if batches != 1 {
		t.Errorf("%d batch requests for three tasks", batches)
	}
	if again := pollAll(first.Cursor); len(again.Events) != 0 {
		t.Fatalf("again = %+v", again.Events)
	}

	watchedTasks["1001"] = watchedTask("1001", "2026-12-03T10:00:00.000Z", true)
	second := pollAll(first.Cursor)
	if len(second.Events) != 1 || second.Events[0].ID != "asana:asana:1001:completed:2026-12-03T10:00:00Z" {
		t.Fatalf("second poll = %+v", second.Events)
	}
	if third := pollAll(second.Cursor); len(third.Events) != 0 {
		t.Fatalf("third = %+v", third.Events)
	}
}
