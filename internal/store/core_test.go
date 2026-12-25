package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	contract "github.com/Yud/minimill/internal/contracts/store"
)

// TestCancelMidStep: cancelling ends the run as cancelled, closes the
// running attempt, its span and its marker, and refuses what the step
// tries to record afterwards.
func TestCancelMidStep(t *testing.T) {
	ctx := context.Background()
	s, c := openTest(t), newClock()
	createRun(t, s, c, "r1")
	var st contract.StepID
	tx(t, s, func(q contract.Querier) error {
		var err error
		_ = s.StartRun(ctx, q, "r1", c.next())
		if st, err = s.StartStep(ctx, q, "r1", contract.StepRef{Workflow: "w", StepID: "test", Kind: "shell"}, 1, c.next()); err != nil {
			return err
		}
		return s.MarkStarted(ctx, q, st, 1, c.next())
	})
	tx(t, s, func(q contract.Querier) error {
		return s.EndRun(ctx, q, "r1", contract.RunEnd{Status: contract.RunCancelled, Error: "cancelled by you: wrong ticket"}, c.next())
	})

	// The step finishes after the cancel: refused, and nothing changes.
	err := s.Tx(ctx, func(q contract.Querier) error {
		return s.FailAttempt(ctx, q, "r1", st, 1, contract.Failure{Error: "killed"}, c.next(), c.next())
	})
	if !errors.Is(err, contract.ErrRunEnded) {
		t.Errorf("a write after the cancel: %v", err)
	}

	rm := s.ReadModel()
	run, _ := rm.Run(ctx, "r1")
	steps, _ := rm.Steps(ctx, "r1")
	attempts, _ := rm.Attempts(ctx, st)
	spans, _ := rm.Spans(ctx, "r1")
	markers, _ := rm.Markers(ctx)
	if run.Status != contract.RunCancelled || run.Error != "cancelled by you: wrong ticket" {
		t.Errorf("run: %+v", run)
	}
	if steps[0].Status != contract.RunCancelled || attempts[0].Status != contract.RunCancelled || attempts[0].EndedAt.IsZero() {
		t.Errorf("step %+v, attempt %+v", steps[0], attempts[0])
	}
	for _, sp := range spans {
		if sp.EndedAt.IsZero() {
			t.Errorf("open span: %+v", sp)
		}
	}
	if len(markers) != 0 {
		t.Errorf("markers: %+v", markers)
	}
}

// TestFirstAnswerWins: the GUI and the CLI can't both answer.
func TestFirstAnswerWins(t *testing.T) {
	ctx := context.Background()
	s, c := openTest(t), newClock()
	createRun(t, s, c, "r1")
	var st contract.StepID
	var item contract.InboxID
	tx(t, s, func(q contract.Querier) error {
		var err error
		_ = s.StartRun(ctx, q, "r1", c.next())
		if st, err = s.StartStep(ctx, q, "r1", contract.StepRef{Workflow: "w", StepID: "approve", Kind: "ask_human"}, 1, c.next()); err != nil {
			return err
		}
		item, err = s.WaitStep(ctx, q, "r1", st, 1, contract.InboxRequest{Kind: contract.InboxDecision, Title: "Push?"}, c.next())
		return err
	})
	tx(t, s, func(q contract.Querier) error {
		return s.AnswerItem(ctx, q, item, json.RawMessage(`{"choice":"approve"}`), c.next())
	})
	err := s.Tx(ctx, func(q contract.Querier) error {
		return s.AnswerItem(ctx, q, item, json.RawMessage(`{"choice":"reject"}`), c.next())
	})
	if !errors.Is(err, contract.ErrAlreadyAnswered) {
		t.Errorf("second answer: %v", err)
	}
	// The run takes the answer later; the item keeps the first answer.
	tx(t, s, func(q contract.Querier) error {
		return s.ResumeStep(ctx, q, "r1", st, 1, item, json.RawMessage(`{"choice":"approve"}`), c.next())
	})
	items, _ := s.ReadModel().Inbox(ctx, contract.InboxFilter{Run: "r1"})
	if len(items) != 1 || items[0].Status != contract.InboxAnswered || !strings.Contains(string(items[0].Answer), "approve") {
		t.Errorf("inbox: %+v", items)
	}
	steps, _ := s.ReadModel().Steps(ctx, "r1")
	if steps[0].Status != contract.StepRunning {
		t.Errorf("step after resume: %+v", steps[0])
	}
}

// TestRetryFrom: retrying from a step inside a child workflow supersedes
// it and everything after it, reopens the steps around it, and lets the
// rerun create fresh rows with the same ids.
func TestRetryFrom(t *testing.T) {
	ctx := context.Background()
	s, c := openTest(t), newClock()
	createRun(t, s, c, "r1")
	var implement, tests, fix, test, pr contract.StepID
	tx(t, s, func(q contract.Querier) error {
		var err error
		_ = s.StartRun(ctx, q, "r1", c.next())
		ok := func(st contract.StepID) error { return s.SucceedStep(ctx, q, "r1", st, 1, nil, nil, c.next()) }
		if implement, err = s.StartStep(ctx, q, "r1", contract.StepRef{Workflow: "w", StepID: "implement", Kind: "agent"}, 1, c.next()); err != nil {
			return err
		}
		if err := ok(implement); err != nil {
			return err
		}
		if tests, err = s.StartStep(ctx, q, "r1", contract.StepRef{Workflow: "w", StepID: "tests", Kind: "uses"}, 1, c.next()); err != nil {
			return err
		}
		if fix, err = s.StartStep(ctx, q, "r1", contract.StepRef{Parent: tests, Round: 1, Workflow: "t", StepID: "fix", Kind: "branch"}, 1, c.next()); err != nil {
			return err
		}
		if err := ok(fix); err != nil {
			return err
		}
		if test, err = s.StartStep(ctx, q, "r1", contract.StepRef{Parent: tests, Round: 1, Workflow: "t", StepID: "test", Kind: "shell"}, 1, c.next()); err != nil {
			return err
		}
		if err := ok(test); err != nil {
			return err
		}
		if err := ok(tests); err != nil {
			return err
		}
		if pr, err = s.StartStep(ctx, q, "r1", contract.StepRef{Workflow: "w", StepID: "pr", Kind: "action"}, 1, c.next()); err != nil {
			return err
		}
		if err := s.FailStep(ctx, q, "r1", pr, 1, contract.Failure{Error: "github down"}, c.next()); err != nil {
			return err
		}
		return s.EndRun(ctx, q, "r1", contract.RunEnd{Status: contract.RunFailed, FailedStep: pr, Error: "github down"}, c.next())
	})

	// A running run can't be retried; a succeeded one neither.
	if err := s.Tx(ctx, func(q contract.Querier) error { return s.RetryFrom(ctx, q, "r1", 9999, c.next()) }); !errors.Is(err, contract.ErrNotFound) {
		t.Errorf("unknown step: %v", err)
	}

	tx(t, s, func(q contract.Querier) error { return s.RetryFrom(ctx, q, "r1", test, c.next()) })
	rm := s.ReadModel()
	byID := map[contract.StepID]contract.Step{}
	steps, _ := rm.Steps(ctx, "r1")
	for _, st := range steps {
		byID[st.ID] = st
	}
	want := map[contract.StepID]string{implement: "succeeded", tests: "running", fix: "succeeded", test: "superseded", pr: "superseded"}
	for id, status := range want {
		if byID[id].Status != status {
			t.Errorf("step %s: %s, want %s", byID[id].StepID, byID[id].Status, status)
		}
	}
	run, _ := rm.Run(ctx, "r1")
	if run.Status != contract.RunQueued || !run.EndedAt.IsZero() || run.Error != "" || run.FailedStep != 0 {
		t.Errorf("run: %+v", run)
	}
	if items, _ := rm.Inbox(ctx, contract.InboxFilter{Run: "r1", Status: contract.InboxOpen}); len(items) != 0 {
		t.Errorf("the failure's inbox item should be closed: %+v", items)
	}

	// The rerun creates fresh rows for the same step ids and finishes.
	tx(t, s, func(q contract.Querier) error {
		_ = s.StartRun(ctx, q, "r1", c.next())
		test2, err := s.StartStep(ctx, q, "r1", contract.StepRef{Parent: tests, Round: 1, Workflow: "t", StepID: "test", Kind: "shell"}, 1, c.next())
		if err != nil {
			return err
		}
		if test2 == test {
			t.Error("the rerun reused the superseded row")
		}
		if err := s.SucceedStep(ctx, q, "r1", test2, 1, nil, nil, c.next()); err != nil {
			return err
		}
		if err := s.SucceedStep(ctx, q, "r1", tests, 1, nil, nil, c.next()); err != nil {
			return err
		}
		return s.EndRun(ctx, q, "r1", contract.RunEnd{Status: contract.RunSucceeded}, c.next())
	})
	run, _ = rm.Run(ctx, "r1")
	if run.Status != contract.RunSucceeded {
		t.Errorf("after the rerun: %+v", run)
	}
	err := s.Tx(ctx, func(q contract.Querier) error { return s.RetryFrom(ctx, q, "r1", implement, c.next()) })
	if err == nil || !strings.Contains(err.Error(), "start a new run") {
		t.Errorf("retrying a succeeded run: %v", err)
	}
	events, _ := rm.Events(ctx, "r1")
	found := false
	for _, e := range events {
		found = found || e.Type == evRunRetried
	}
	if !found {
		t.Error("no run.retried event")
	}
}

// TestCommits: a step keeps the commit it started from, each attempt the
// commit it ended at.
func TestCommits(t *testing.T) {
	ctx := context.Background()
	s, c := openTest(t), newClock()
	createRun(t, s, c, "r1")
	var st contract.StepID
	tx(t, s, func(q contract.Querier) error {
		var err error
		_ = s.StartRun(ctx, q, "r1", c.next())
		ref := contract.StepRef{Workflow: "w", StepID: "build", Kind: "shell", Head: "aaaaaaa"}
		if st, err = s.StartStep(ctx, q, "r1", ref, 1, c.next()); err != nil {
			return err
		}
		if err := s.RecordCommit(ctx, q, "r1", st, 1, "bbbbbbb", c.next()); err != nil {
			return err
		}
		if err := s.FailAttempt(ctx, q, "r1", st, 1, contract.Failure{Error: "exit 1"}, c.next(), c.next()); err != nil {
			return err
		}
		ref.Head = "ignored on later attempts"
		if _, err := s.StartStep(ctx, q, "r1", ref, 2, c.next()); err != nil {
			return err
		}
		if err := s.RecordCommit(ctx, q, "r1", st, 2, "ccccccc", c.next()); err != nil {
			return err
		}
		return s.SucceedStep(ctx, q, "r1", st, 2, nil, nil, c.next())
	})
	rm := s.ReadModel()
	steps, _ := rm.Steps(ctx, "r1")
	attempts, _ := rm.Attempts(ctx, st)
	if steps[0].Head != "aaaaaaa" {
		t.Errorf("step head = %q", steps[0].Head)
	}
	if len(attempts) != 2 || attempts[0].Commit != "bbbbbbb" || attempts[1].Commit != "ccccccc" {
		t.Errorf("attempts: %+v", attempts)
	}
	events, _ := rm.StepEvents(ctx, st)
	n := 0
	for _, e := range events {
		if e.Type == "step.committed" {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d step.committed events", n)
	}
}
