package api

import (
	"context"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/contracts/store"
)

// waitRead is a run on a route step, with a child step under it.
type waitRead struct {
	store.ReadModel
	route, child string
	items        []store.InboxItem
}

func (f waitRead) RouteWaits(context.Context) ([]store.RouteWait, error) {
	return []store.RouteWait{{Run: "r1", Step: 5, WorkItem: "ACME-1", Events: []string{"code_host.pr.merged"}, StartedAt: time.Unix(9, 0)}}, nil
}

func (f waitRead) Steps(context.Context, store.RunID) ([]store.Step, error) {
	return []store.Step{{ID: 5, StepID: "follow", Status: f.route}, {ID: 6, Parent: 5, StepID: "fix", Status: f.child}}, nil
}

func (f waitRead) Inbox(context.Context, store.InboxFilter) ([]store.InboxItem, error) {
	return f.items, nil
}

func TestRouteWaitOnlyWhileWaitingForEvents(t *testing.T) {
	ask := func(kind string) []store.InboxItem {
		return []store.InboxItem{{Run: "r1", Kind: kind, Status: store.InboxOpen}}
	}
	for _, c := range []struct {
		name, run string
		read      waitRead
		want      bool
	}{
		{"waits for events", store.RunWaiting, waitRead{route: store.StepWaiting, child: store.StepSucceeded}, true},
		{"a notice asks nothing", store.RunWaiting, waitRead{route: store.StepWaiting, items: ask(store.InboxNotice)}, true},
		{"the timeout question is open", store.RunWaiting, waitRead{route: store.StepWaiting, items: ask(store.InboxDecision)}, false},
		{"a child just got its answer", store.RunWaiting, waitRead{route: store.StepRunning, child: store.StepWaiting}, false},
		{"a child runs", store.RunRunning, waitRead{route: store.StepRunning, child: store.StepRunning}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := &Server{o: Options{Read: c.read}}
			runs := []runJSON{{ID: "r1", Status: c.run}}
			if err := s.addRouteWaits(context.Background(), runs); err != nil {
				t.Fatal(err)
			}
			got := runs[0].RouteWait
			if (got != nil) != c.want {
				t.Fatalf("route wait = %+v, want one: %v", got, c.want)
			}
			if got != nil && (got.Step != 5 || got.Events[0] != "code_host.pr.merged") {
				t.Errorf("route wait = %+v", got)
			}
		})
	}
}
