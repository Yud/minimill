package store

import (
	"context"
	"testing"

	contract "github.com/Yud/minimill/internal/contracts/store"
)

// TestResources checks that a resource is recorded once per run,
// by ref or by URL; a later record replaces its title; work items read
// the resources of their runs.
func TestResources(t *testing.T) {
	ctx := context.Background()
	s, c := openTest(t), newClock()
	createRun(t, s, c, "r1")
	createRun(t, s, c, "r2")
	var step contract.StepID
	tx(t, s, func(q contract.Querier) error {
		if err := s.SetRunWorkItem(ctx, q, "r1", "ACME-1"); err != nil {
			return err
		}
		_ = s.StartRun(ctx, q, "r1", c.next())
		var err error
		if step, err = s.StartStep(ctx, q, "r1", contract.StepRef{Workflow: "w", StepID: "pr", Kind: "action"}, 1, c.next()); err != nil {
			return err
		}
		for _, r := range []contract.Resource{
			{Run: "r1", Step: step, Ref: "github:acme/app#7", Title: "PR #7", URL: "https://github.com/acme/app/pull/7"},
			{Run: "r1", Step: step, Ref: "github:acme/app#7", Title: "Fix login", URL: "https://github.com/acme/app/pull/7"},
			{Run: "r1", Step: step, Title: "Report", URL: "https://example.com/report"},
			{Run: "r1", Step: step, Title: "Report, again", URL: "https://example.com/report"},
			{Run: "r2", Step: step, Title: "Other", URL: "https://example.com/other"},
		} {
			if err := s.RecordResource(ctx, q, r, c.next()); err != nil {
				return err
			}
		}
		return nil
	})
	rm := s.ReadModel()
	got, err := rm.Resources(ctx, contract.ResourceFilter{Runs: []contract.RunID{"r1"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Title != "Fix login" || got[0].Ref != "github:acme/app#7" || got[0].Step != step ||
		got[1].Title != "Report, again" || got[1].Ref != "" || got[0].WorkItem != "ACME-1" {
		t.Fatalf("resources = %+v", got)
	}
	byItem, err := rm.Resources(ctx, contract.ResourceFilter{WorkItems: []string{"ACME-1"}})
	if err != nil || len(byItem) != 2 {
		t.Fatalf("by work item = %+v, %v", byItem, err)
	}
	if none, err := rm.Resources(ctx, contract.ResourceFilter{}); err != nil || len(none) != 0 {
		t.Fatalf("empty filter = %+v, %v", none, err)
	}
	if both, _ := rm.Resources(ctx, contract.ResourceFilter{Runs: []contract.RunID{"r1", "r2"}}); len(both) != 3 {
		t.Fatalf("two runs = %+v", both)
	}
}

// TestNoticesOutliveTheirRun: a notice stays open after its run ends, until
// you dismiss it; one offering Retry closes with the run, and so does a
// question.
func TestNoticesOutliveTheirRun(t *testing.T) {
	ctx := context.Background()
	s, c := openTest(t), newClock()
	createRun(t, s, c, "r1")
	tx(t, s, func(q contract.Querier) error {
		_ = s.StartRun(ctx, q, "r1", c.next())
		step, err := s.StartStep(ctx, q, "r1", contract.StepRef{Workflow: "w", StepID: "a", Kind: "shell"}, 1, c.next())
		if err != nil {
			return err
		}
		for _, body := range []string{`{"message":"PR ready"}`, `{"message":"child failed","route":true,"retry":true}`} {
			if _, err := s.Notify(ctx, q, "r1", step, 1, contract.InboxRequest{Kind: contract.InboxNotice, Title: "n", Body: []byte(body)}, c.next()); err != nil {
				return err
			}
		}
		if _, err := s.Notify(ctx, q, "r1", step, 1, contract.InboxRequest{Kind: contract.InboxDecision, Title: "d"}, c.next()); err != nil {
			return err
		}
		return s.EndRun(ctx, q, "r1", contract.RunEnd{Status: contract.RunSucceeded}, c.next())
	})
	items, err := s.ReadModel().Inbox(ctx, contract.InboxFilter{Run: "r1"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, it := range items {
		got = append(got, it.Status)
	}
	if len(got) != 3 || got[0] != contract.InboxOpen || got[1] != contract.InboxDismissed || got[2] != contract.InboxDismissed {
		t.Fatalf("statuses = %v", got)
	}
}
