package store

import (
	"context"
	"testing"

	contract "github.com/Yud/minimill/internal/contracts/store"
)

// TestWorkItemsCloseWithTheirRun checks that a
// work item closes when the run that owns it ends, reopens when that run
// is retried, and one no run owns stays open; the route step's wait ends
// with the run.
func TestWorkItemsCloseWithTheirRun(t *testing.T) {
	ctx := context.Background()
	s, c := openTest(t), newClock()
	createRun(t, s, c, "r1")
	var route contract.StepID
	tx(t, s, func(q contract.Querier) error {
		for _, key := range []string{"github:acme/app#1", "github:acme/app#2"} {
			if _, err := s.EnsureWorkItem(ctx, q, contract.WorkItem{Key: key, Project: "backend", CreatedAt: c.next()}, true); err != nil {
				return err
			}
		}
		if err := s.SetWorkItemOwner(ctx, q, "github:acme/app#1", "r1"); err != nil {
			return err
		}
		// A second owner doesn't take it over.
		if err := s.SetWorkItemOwner(ctx, q, "github:acme/app#1", "r2"); err != nil {
			return err
		}
		_ = s.StartRun(ctx, q, "r1", c.next())
		var err error
		if route, err = s.StartStep(ctx, q, "r1", contract.StepRef{Workflow: "w", StepID: "follow", Kind: "route"}, 1, c.next()); err != nil {
			return err
		}
		return s.WaitForEvents(ctx, q, contract.RouteWait{Run: "r1", Step: route, Project: "backend", WorkItem: "github:acme/app#1", Events: []string{"code_host.pr.merged"}, StartedAt: c.next()}, 1, c.next())
	})
	rm := s.ReadModel()
	if ws, err := rm.RouteWaits(ctx); err != nil || len(ws) != 1 || ws[0].Step != route || ws[0].Events[0] != "code_host.pr.merged" {
		t.Fatalf("waits = %+v, %v", ws, err)
	}
	status := func(key string) string {
		t.Helper()
		w, err := rm.WorkItem(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		return w.Status
	}
	if w, _ := rm.WorkItem(ctx, "github:acme/app#1"); w.OwnerRun != "r1" {
		t.Fatalf("owner = %q", w.OwnerRun)
	}

	tx(t, s, func(q contract.Querier) error {
		if err := s.FailStep(ctx, q, "r1", route, 1, contract.Failure{Error: "boom"}, c.next()); err != nil {
			return err
		}
		return s.EndRun(ctx, q, "r1", contract.RunEnd{Status: contract.RunFailed, FailedStep: route, Error: "boom"}, c.next())
	})
	if ws, _ := rm.RouteWaits(ctx); len(ws) != 0 {
		t.Fatalf("still waiting after the run ended: %+v", ws)
	}
	if got := status("github:acme/app#1"); got != contract.WorkItemClosed {
		t.Fatalf("owned item = %s", got)
	}
	if got := status("github:acme/app#2"); got != contract.WorkItemOpen {
		t.Fatalf("unowned item = %s", got)
	}

	tx(t, s, func(q contract.Querier) error { return s.RetryFrom(ctx, q, "r1", route, c.next()) })
	if got := status("github:acme/app#1"); got != contract.WorkItemOpen {
		t.Fatalf("after retry, owned item = %s", got)
	}
}
