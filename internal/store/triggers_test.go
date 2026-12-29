package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	contract "github.com/Yud/minimill/internal/contracts/store"
)

func TestEventsAreStoredOnce(t *testing.T) {
	ctx := context.Background()
	s, c := openTest(t), newClock()
	ev := contract.ConnectorEvent{Scope: "jira@/w", ID: "ev1", Type: "jira.issue.assigned", Resource: "jira:ACME-1",
		Links: []string{"https://x/ACME-1"}, Payload: json.RawMessage(`{"key":"ACME-1"}`), OccurredAt: c.next(), ReceivedAt: c.next()}
	for i, want := range []bool{true, false} {
		tx(t, s, func(q contract.Querier) error {
			isNew, err := s.SaveEvent(ctx, q, ev)
			if err == nil && isNew != want {
				t.Errorf("save %d: new = %v, want %v", i, isNew, want)
			}
			return err
		})
	}
	// The same id from another scope is another event.
	tx(t, s, func(q contract.Querier) error {
		other := ev
		other.Scope = "jira@/other"
		isNew, err := s.SaveEvent(ctx, q, other)
		if err == nil && !isNew {
			t.Error("same id, other scope: not new")
		}
		return err
	})
	got, err := s.ReadModel().ConnectorEvent(ctx, "jira@/w", "ev1")
	if err != nil || got.Type != ev.Type || string(got.Payload) != `{"key":"ACME-1"}` || len(got.Links) != 1 || !got.OccurredAt.Equal(ev.OccurredAt) {
		t.Fatalf("event = %+v, %v", got, err)
	}
	all, err := s.ReadModel().ConnectorEvents(ctx, contract.ConnectorEventFilter{Scope: "jira@/w"})
	if err != nil || len(all) != 1 {
		t.Fatalf("events = %+v, %v", all, err)
	}
	if _, err := s.ReadModel().ConnectorEvent(ctx, "jira@/w", "nope"); !errors.Is(err, contract.ErrNotFound) {
		t.Fatalf("missing event: %v", err)
	}
}

func TestCursors(t *testing.T) {
	ctx := context.Background()
	s, c := openTest(t), newClock()
	if got, err := s.ReadModel().Cursor(ctx, "jira@/w", "assigned"); err != nil || got != nil {
		t.Fatalf("no cursor yet = %s, %v", got, err)
	}
	for _, cur := range []string{`{"at":1}`, `{"at":2}`} {
		tx(t, s, func(q contract.Querier) error {
			return s.SaveCursor(ctx, q, "jira@/w", "assigned", json.RawMessage(cur), c.next())
		})
	}
	if got, err := s.ReadModel().Cursor(ctx, "jira@/w", "assigned"); err != nil || string(got) != `{"at":2}` {
		t.Fatalf("cursor = %s, %v", got, err)
	}
}

func TestWorkItemsAndDecisions(t *testing.T) {
	ctx := context.Background()
	s, c := openTest(t), newClock()
	tx(t, s, func(q contract.Querier) error {
		_, err := s.EnsureWorkItem(ctx, q, contract.WorkItem{Key: "jira:ACME-1"}, false)
		if !errors.Is(err, contract.ErrNotFound) {
			t.Errorf("without create: %v", err)
		}
		w, err := s.EnsureWorkItem(ctx, q, contract.WorkItem{Key: "jira:ACME-1", Source: "jira.issue.assigned", CreatedAt: c.next()}, true)
		if err != nil || w.Status != contract.WorkItemOpen {
			t.Errorf("create: %+v, %v", w, err)
		}
		again, err := s.EnsureWorkItem(ctx, q, contract.WorkItem{Key: "jira:ACME-1", Source: "other"}, true)
		if err != nil || again.Source != "jira.issue.assigned" {
			t.Errorf("existing: %+v, %v", again, err)
		}
		return nil
	})

	// A run on the work item is found by it.
	tx(t, s, func(q contract.Querier) error {
		return s.CreateRun(ctx, q, contract.NewRun{ID: "r1", Project: "backend", Workflow: "pick", WorkItem: "jira:ACME-1", Trigger: "trg_a", At: c.next()})
	})
	runs, err := s.ReadModel().Runs(ctx, contract.RunFilter{WorkItem: "jira:ACME-1"})
	if err != nil || len(runs) != 1 || runs[0].Trigger != "trg_a" {
		t.Fatalf("runs on the work item = %+v, %v", runs, err)
	}

	// The first decision stands.
	for _, d := range []contract.Decision{
		{Trigger: "trg_a", Scope: "jira@/w", EventID: "ev1", Outcome: contract.DecisionStarted, Run: "r1", WorkItem: "jira:ACME-1", DecidedAt: c.next()},
		{Trigger: "trg_a", Scope: "jira@/w", EventID: "ev1", Outcome: contract.DecisionSkipped, Reason: "late", DecidedAt: c.next()},
		{Trigger: "trg_b", Scope: "jira@/w", EventID: "ev1", Outcome: contract.DecisionSkipped, Reason: "trigger off", DecidedAt: c.next()},
	} {
		tx(t, s, func(q contract.Querier) error { return s.RecordDecision(ctx, q, d) })
	}
	ds, err := s.ReadModel().Decisions(ctx, "jira@/w", "ev1")
	if err != nil || len(ds) != 2 {
		t.Fatalf("decisions = %+v, %v", ds, err)
	}
	if ds[0].Trigger != "trg_a" || ds[0].Outcome != contract.DecisionStarted || ds[0].Run != "r1" || ds[1].Reason != "trigger off" {
		t.Fatalf("decisions = %+v", ds)
	}

	// The run's own decision, for its page; none for a run started by hand.
	if d, err := s.ReadModel().RunDecision(ctx, "r1"); err != nil || d.EventID != "ev1" || d.Trigger != "trg_a" || d.Scope != "jira@/w" {
		t.Fatalf("run decision = %+v, %v", d, err)
	}
	if _, err := s.ReadModel().RunDecision(ctx, "r2"); !errors.Is(err, contract.ErrNotFound) {
		t.Fatalf("by hand: %v", err)
	}
}

func mustWorkItem(t *testing.T, rm contract.ReadModel, key string) contract.WorkItem {
	t.Helper()
	w, err := rm.WorkItem(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// TestWorkItemLinks: a work item gains links, is found by one while open,
// and closes once.
func TestWorkItemLinks(t *testing.T) {
	ctx := context.Background()
	s, c := openTest(t), newClock()
	const pr = "github:acme/billing#481"
	created, linked := c.next(), c.next()
	tx(t, s, func(q contract.Querier) error {
		if _, err := s.EnsureWorkItem(ctx, q, contract.WorkItem{Key: "ACME-1", Project: "billing", Source: "jira.issue.assigned", Links: []string{"https://jira/ACME-1"}, CreatedAt: created}, true); err != nil {
			return err
		}
		if _, err := s.EnsureWorkItem(ctx, q, contract.WorkItem{Key: "ACME-2", Project: "other", CreatedAt: c.next()}, true); err != nil {
			return err
		}
		if err := s.LinkWorkItem(ctx, q, "ACME-1", []string{pr, pr, "https://jira/ACME-1"}, linked); err != nil {
			return err
		}
		if err := s.LinkWorkItem(ctx, q, "nope", []string{pr}, linked); !errors.Is(err, contract.ErrNotFound) {
			t.Errorf("link unknown: %v", err)
		}
		return s.CreateRun(ctx, q, contract.NewRun{ID: "r1", Project: "billing", Workflow: "ticket-to-pr", At: c.next()})
	})
	rm := s.ReadModel()
	w, err := rm.WorkItem(ctx, "ACME-1")
	if err != nil || w.Project != "billing" || len(w.Links) != 2 || w.Links[1] != pr {
		t.Fatalf("work item = %+v, %v", w, err)
	}
	// Each link keeps when it was added: the first with the work item,
	// the PR when it was linked, not again when linked twice.
	if !w.LinkedAt["https://jira/ACME-1"].Equal(created) || !w.LinkedAt[pr].Equal(linked) {
		t.Fatalf("linked at = %v (created %v, linked %v)", w.LinkedAt, created, linked)
	}
	found, err := rm.WorkItems(ctx, contract.WorkItemFilter{Status: contract.WorkItemOpen, Link: pr})
	if err != nil || len(found) != 1 || found[0].Key != "ACME-1" {
		t.Fatalf("by link = %+v, %v", found, err)
	}
	if mine, _ := rm.WorkItems(ctx, contract.WorkItemFilter{Project: "billing"}); len(mine) != 1 {
		t.Fatalf("by project = %+v", mine)
	}

	tx(t, s, func(q contract.Querier) error { return s.SetWorkItemBranch(ctx, q, "ACME-1", "minimill/r1") })
	if w := mustWorkItem(t, rm, "ACME-1"); w.Branch != "minimill/r1" {
		t.Fatalf("branch = %q", w.Branch)
	}

	// A run started by hand gets the work item; one that has one keeps it.
	tx(t, s, func(q contract.Querier) error {
		if err := s.SetRunWorkItem(ctx, q, "r1", "ACME-1"); err != nil {
			return err
		}
		return s.SetRunWorkItem(ctx, q, "r1", "ACME-2")
	})
	if r, _ := rm.Run(ctx, "r1"); r.WorkItem != "ACME-1" {
		t.Fatalf("run's work item = %q", r.WorkItem)
	}

	closedAt := c.next()
	tx(t, s, func(q contract.Querier) error {
		if err := s.CloseWorkItem(ctx, q, "ACME-1", closedAt); err != nil {
			return err
		}
		return s.CloseWorkItem(ctx, q, "ACME-1", c.next())
	})
	if w, _ := rm.WorkItem(ctx, "ACME-1"); w.Status != contract.WorkItemClosed || !w.ClosedAt.Equal(closedAt) {
		t.Fatalf("closed = %+v", w)
	}
	if open, _ := rm.WorkItems(ctx, contract.WorkItemFilter{Status: contract.WorkItemOpen, Link: pr}); len(open) != 0 {
		t.Fatalf("open by link after close = %+v", open)
	}
}

func TestConnectorEventFilters(t *testing.T) {
	ctx := context.Background()
	s, c := openTest(t), newClock()
	old := c.next()
	for i, sc := range []string{"jira@/w", "jira@/other", "jira_x@/w", "asana@/w"} {
		at := c.next()
		if i == 0 {
			at = old
		}
		tx(t, s, func(q contract.Querier) error {
			_, err := s.SaveEvent(ctx, q, contract.ConnectorEvent{Scope: sc, ID: "ev", Type: "t.x", ReceivedAt: at})
			return err
		})
	}
	// Connector matches every scope of jira, and not jira_x: _ isn't a
	// wildcard.
	got, err := s.ReadModel().ConnectorEvents(ctx, contract.ConnectorEventFilter{Connector: "jira"})
	if err != nil || len(got) != 2 {
		t.Fatalf("by connector = %+v, %v", got, err)
	}
	got, _ = s.ReadModel().ConnectorEvents(ctx, contract.ConnectorEventFilter{Connector: "jira", Since: old.Add(time.Millisecond)})
	if len(got) != 1 || got[0].Scope != "jira@/other" {
		t.Fatalf("since = %+v", got)
	}
}

func TestConnectorEventPage(t *testing.T) {
	ctx := context.Background()
	s, c := openTest(t), newClock()
	for _, ev := range []contract.ConnectorEvent{
		{Scope: "jira@/app", ID: "first", Type: "jira.issue.assigned", ReceivedAt: c.next()},
		{Scope: "jira@/app", ID: "second", Type: "jira.issue.assigned", ReceivedAt: c.next()},
		{Scope: "jira@/other", ID: "other", Type: "jira.issue.assigned", ReceivedAt: c.next()},
	} {
		tx(t, s, func(q contract.Querier) error {
			_, err := s.SaveEvent(ctx, q, ev)
			return err
		})
	}
	rm := s.ReadModel()
	filter := contract.ConnectorEventFilter{Scope: "jira@/app", Limit: 1, Offset: 1}
	if total, err := rm.CountConnectorEvents(ctx, filter); err != nil || total != 2 {
		t.Fatalf("total = %d, %v", total, err)
	}
	if got, err := rm.ConnectorEvents(ctx, filter); err != nil || len(got) != 1 || got[0].ID != "first" {
		t.Fatalf("page = %+v, %v", got, err)
	}
}
