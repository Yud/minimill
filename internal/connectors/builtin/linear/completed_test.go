package linear_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Yud/minimill/internal/connectors/builtin/linear"
	"github.com/Yud/minimill/internal/connectors/host"
	"github.com/Yud/minimill/internal/contracts/connector"
)

const (
	watchedA = "11111111-1111-4111-8111-111111111111"
	watchedB = "22222222-2222-4222-8222-222222222222"
	watchedC = "33333333-3333-4333-8333-333333333333"
)

// watchedIssue is an issue a resource watch asks for, assigned to someone
// else.
func watchedIssue(id, updated, state string) string {
	return `{"id":"` + id + `","identifier":"ENG-9","title":"Blocker","description":null,"updatedAt":"` + updated + `",` +
		`"url":"https://linear.app/acme/issue/ENG-9","state":{"name":"` + state + `","type":"` + state + `"},` +
		`"labels":{"nodes":[]},"assignee":{"name":"Someone Else"},"team":{"name":"Engineering"},"project":null}`
}

func pollWatched(t *testing.T, h *host.Host, cursor connector.Cursor, ids ...string) connector.PollResult {
	t.Helper()
	var ws []connector.Watch
	for _, id := range ids {
		ws = append(ws, connector.Watch{ID: "linear:" + id, Resource: "linear:" + id, Events: []string{linear.EventCompleted}})
	}
	res, err := h.Poll(context.Background(), "sandbox", "linear", ws, cursor)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestPollCompleted(t *testing.T) {
	h := setup(t, apiKey)
	m, err := h.Manifest(context.Background(), "", "linear")
	if err != nil {
		t.Fatal(err)
	}
	if got := m.InterfaceEventOf(linear.EventCompleted); got != "tracker.ticket.completed" {
		t.Fatalf("interface event = %q", got)
	}

	// A is open now and done later. B is done already. C is canceled
	// later. All are assigned to someone else.
	watched[watchedA] = watchedIssue(watchedA, "2026-12-01T10:00:00.000Z", "started")
	watched[watchedB] = watchedIssue(watchedB, "2026-12-01T10:00:00.000Z", "completed")
	watched[watchedC] = watchedIssue(watchedC, "2026-12-01T10:00:00.000Z", "unstarted")
	first := pollWatched(t, h, nil, watchedA, watchedB, watchedC)
	if len(first.Events) != 1 || first.Events[0].Resource != "linear:"+watchedB || first.Events[0].Type != linear.EventCompleted {
		t.Fatalf("first poll = %+v", first.Events)
	}
	var p linear.Ticket
	if err := json.Unmarshal(first.Events[0].Payload, &p); err != nil || p.ID != watchedB || p.Assignee != "Someone Else" {
		t.Fatalf("payload = %s, %v", first.Events[0].Payload, err)
	}
	if watchedQueries != 1 {
		t.Errorf("%d requests for three issues", watchedQueries)
	}

	// Nothing changed: no events.
	if again := pollWatched(t, h, first.Cursor, watchedA, watchedB, watchedC); len(again.Events) != 0 {
		t.Fatalf("again = %+v", again.Events)
	}

	// A is done and C is canceled; B isn't reported twice.
	watched[watchedA] = watchedIssue(watchedA, "2026-12-03T10:00:00.000Z", "completed")
	watched[watchedC] = watchedIssue(watchedC, "2026-12-03T11:00:00.000Z", "canceled")
	second := pollWatched(t, h, first.Cursor, watchedA, watchedB, watchedC)
	got := map[string]string{}
	for _, e := range second.Events {
		got[e.Resource] = e.ID
	}
	if len(second.Events) != 2 || got["linear:"+watchedA] != "linear:linear:"+watchedA+":completed:2026-12-03T10:00:00Z" || got["linear:"+watchedC] == "" {
		t.Fatalf("second poll = %+v", second.Events)
	}
	if third := pollWatched(t, h, second.Cursor, watchedA, watchedB, watchedC); len(third.Events) != 0 {
		t.Fatalf("third = %+v", third.Events)
	}
}
