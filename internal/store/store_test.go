package store

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	contract "github.com/Yud/minimill/internal/contracts/store"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(context.Background(), Options{Path: filepath.Join(dir, "minimill.db"), RunsDir: filepath.Join(dir, "runs")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// clock hands out increasing times, one second apart.
type clock struct{ t time.Time }

func (c *clock) next() time.Time { c.t = c.t.Add(time.Second); return c.t }

func newClock() *clock { return &clock{t: time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)} }

// tx runs fn in a Store transaction and fails the test on error.
func tx(t *testing.T, s *Store, fn func(q contract.Querier) error) {
	t.Helper()
	if err := s.Tx(context.Background(), fn); err != nil {
		t.Fatal(err)
	}
}

func createRun(t *testing.T, s *Store, c *clock, id contract.RunID) {
	t.Helper()
	tx(t, s, func(q contract.Querier) error {
		return s.CreateRun(context.Background(), q, contract.NewRun{
			ID: id, Project: "backend", Workflow: "ticket-to-pr",
			Inputs:     json.RawMessage(`{"ticket":"ACME-1"}`),
			Definition: json.RawMessage(`{"name":"ticket-to-pr","steps":[]}`),
			Versions:   map[string]string{"workflow:ticket-to-pr": "abc123"},
			At:         c.next(),
		})
	})
}

// TestRunLifecycle walks a run through retries, a child workflow with
// repeat rounds, a question, and success, then checks every read-model
// table against what happened.
func TestRunLifecycle(t *testing.T) {
	ctx := context.Background()
	s, c := openTest(t), newClock()
	const run = contract.RunID("r1")
	createRun(t, s, c, run)

	var ticket, tests, fix2, implement contract.StepID
	var item contract.InboxID
	tx(t, s, func(q contract.Querier) error {
		var err error
		if err = s.StartRun(ctx, q, run, c.next()); err != nil {
			return err
		}
		// ticket: fails once, then succeeds.
		if ticket, err = s.StartStep(ctx, q, run, contract.StepRef{Workflow: "ticket-to-pr", StepID: "ticket", Kind: "action"}, 1, c.next()); err != nil {
			return err
		}
		if err = s.FailAttempt(ctx, q, run, ticket, 1, contract.Failure{Error: "jira unavailable"}, c.t.Add(10*time.Second), c.next()); err != nil {
			return err
		}
		again, err := s.StartStep(ctx, q, run, contract.StepRef{Workflow: "ticket-to-pr", StepID: "ticket", Kind: "action"}, 2, c.next())
		if err != nil {
			return err
		}
		if again != ticket {
			t.Errorf("second attempt got step %d, want %d", again, ticket)
		}
		if err = s.SucceedStep(ctx, q, run, ticket, 2, json.RawMessage(`{"key":"ACME-1"}`), nil, c.next()); err != nil {
			return err
		}
		// implement: asks a question, gets an answer, succeeds.
		if implement, err = s.StartStep(ctx, q, run, contract.StepRef{Workflow: "ticket-to-pr", StepID: "implement", Kind: "agent"}, 1, c.next()); err != nil {
			return err
		}
		if item, err = s.WaitStep(ctx, q, run, implement, 1, contract.InboxRequest{Kind: contract.InboxQuestion, Title: "Which API version?", Body: json.RawMessage(`{"choices":["v1","v2"]}`)}, c.next()); err != nil {
			return err
		}
		return nil
	})

	// While waiting: run, step and inbox reflect it.
	r, err := s.ReadModel().Run(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != contract.RunWaiting {
		t.Errorf("run status while waiting = %s", r.Status)
	}
	open, _ := s.ReadModel().Inbox(ctx, contract.InboxFilter{Status: contract.InboxOpen})
	if len(open) != 1 || open[0].ID != item || open[0].Kind != contract.InboxQuestion {
		t.Fatalf("open inbox = %+v", open)
	}

	tx(t, s, func(q contract.Querier) error {
		var err error
		if err = s.ResumeStep(ctx, q, run, implement, 1, item, json.RawMessage(`{"choice":"v2"}`), c.next()); err != nil {
			return err
		}
		if err = s.SucceedStep(ctx, q, run, implement, 1, json.RawMessage(`{"changed":true,"summary":"done"}`), json.RawMessage(`{"tokens":1200}`), c.next()); err != nil {
			return err
		}
		// tests: a repeated child workflow, two rounds of fix + test.
		if tests, err = s.StartStep(ctx, q, run, contract.StepRef{Workflow: "ticket-to-pr", StepID: "tests", Kind: "uses"}, 1, c.next()); err != nil {
			return err
		}
		for round := 1; round <= 2; round++ {
			fix, err := s.StartStep(ctx, q, run, contract.StepRef{Parent: tests, Round: round, Workflow: "test-and-fix", StepID: "fix", Kind: "branch"}, 1, c.next())
			if err != nil {
				return err
			}
			if round == 2 {
				fix2 = fix
			}
			if err = s.SucceedStep(ctx, q, run, fix, 1, nil, nil, c.next()); err != nil {
				return err
			}
			test, err := s.StartStep(ctx, q, run, contract.StepRef{Parent: tests, Round: round, Workflow: "test-and-fix", StepID: "test", Kind: "shell"}, 1, c.next())
			if err != nil {
				return err
			}
			if err = s.SucceedStep(ctx, q, run, test, 1, json.RawMessage(`{"exit_code":0}`), nil, c.next()); err != nil {
				return err
			}
		}
		if err = s.SucceedStep(ctx, q, run, tests, 1, json.RawMessage(`{"passed":true}`), nil, c.next()); err != nil {
			return err
		}
		return s.EndRun(ctx, q, run, contract.RunEnd{Status: contract.RunSucceeded, Outcome: "pr_opened"}, c.next())
	})

	rm := s.ReadModel()
	r, _ = rm.Run(ctx, run)
	if r.Status != contract.RunSucceeded || r.Outcome != "pr_opened" || r.EndedAt.IsZero() || r.StartedAt.IsZero() {
		t.Errorf("run = %+v", r)
	}

	steps, err := rm.Steps(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	// ticket, implement, tests, then (fix, test) for each of two rounds.
	if len(steps) != 7 {
		t.Fatalf("got %d steps, want 7: %+v", len(steps), steps)
	}
	byID := map[contract.StepID]contract.Step{}
	for _, st := range steps {
		byID[st.ID] = st
		if st.Status != contract.StepSucceeded {
			t.Errorf("step %s status %s", st.StepID, st.Status)
		}
	}
	if st := byID[ticket]; st.Attempts != 2 {
		t.Errorf("ticket attempts = %d, want 2", st.Attempts)
	}
	if st := byID[fix2]; st.Parent != tests || st.Round != 2 || st.Workflow != "test-and-fix" {
		t.Errorf("round-2 fix = %+v", st)
	}

	attempts, _ := rm.Attempts(ctx, ticket)
	if len(attempts) != 2 || attempts[0].Status != contract.StepFailed || attempts[0].Error != "jira unavailable" || attempts[1].Status != contract.StepSucceeded {
		t.Errorf("ticket attempts = %+v", attempts)
	}
	ia, _ := rm.Attempts(ctx, implement)
	if len(ia) != 1 || string(ia[0].Usage) != `{"tokens":1200}` {
		t.Errorf("implement attempts = %+v", ia)
	}

	// The timeline: queued, then each step's segments, all closed, none overlapping.
	spans, _ := rm.Spans(ctx, run)
	var kinds []string
	for i, sp := range spans {
		if sp.EndedAt.IsZero() {
			t.Errorf("span %d (%s) still open after the run ended", i, sp.Kind)
		}
		if i > 0 && sp.StartedAt.Before(spans[i-1].EndedAt) && sp.Step == spans[i-1].Step {
			t.Errorf("spans %d and %d of one step overlap", i-1, i)
		}
		if sp.Step == ticket || sp.Step == implement || sp.Step == 0 {
			kinds = append(kinds, sp.Kind)
		}
	}
	want := "queued running retry_wait running running waiting_for_you running"
	if got := strings.Join(kinds, " "); got != want {
		t.Errorf("timeline kinds = %q, want %q", got, want)
	}

	events, _ := rm.Events(ctx, run)
	for i, e := range events {
		if e.Seq != i+1 {
			t.Errorf("event %d has seq %d", i, e.Seq)
		}
	}
	if events[0].Type != evRunCreated || events[len(events)-1].Type != evRunEnded {
		t.Errorf("first/last events = %s/%s", events[0].Type, events[len(events)-1].Type)
	}
	se, _ := rm.StepEvents(ctx, implement)
	var types []string
	for _, e := range se {
		types = append(types, e.Type)
	}
	if got := strings.Join(types, " "); got != "step.started step.waiting inbox.answered step.resumed step.succeeded" {
		t.Errorf("implement events = %q", got)
	}

	all, _ := rm.Inbox(ctx, contract.InboxFilter{Run: run})
	if len(all) != 1 || all[0].Status != contract.InboxAnswered || string(all[0].Answer) != `{"choice":"v2"}` {
		t.Errorf("inbox = %+v", all)
	}

	def, err := rm.Definition(ctx, run)
	if err != nil || def.Versions["workflow:ticket-to-pr"] != "abc123" {
		t.Errorf("definition = %+v, %v", def, err)
	}
}

func TestFailedRunOpensInboxItem(t *testing.T) {
	ctx := context.Background()
	s, c := openTest(t), newClock()
	createRun(t, s, c, "r1")
	tx(t, s, func(q contract.Querier) error {
		_ = s.StartRun(ctx, q, "r1", c.next())
		st, err := s.StartStep(ctx, q, "r1", contract.StepRef{Workflow: "w", StepID: "ticket", Kind: "action"}, 1, c.next())
		if err != nil {
			return err
		}
		if err := s.FailStep(ctx, q, "r1", st, 1, contract.Failure{Error: "not found: ACME-1"}, c.next()); err != nil {
			return err
		}
		return s.EndRun(ctx, q, "r1", contract.RunEnd{Status: contract.RunFailed, FailedStep: st, Error: "not found: ACME-1"}, c.next())
	})
	items, _ := s.ReadModel().Inbox(ctx, contract.InboxFilter{Status: contract.InboxOpen})
	if len(items) != 1 || items[0].Kind != contract.InboxFailed || items[0].Title != "Run failed at step ticket" || !strings.Contains(string(items[0].Body), "not found: ACME-1") {
		t.Fatalf("inbox = %+v", items)
	}
	r, _ := s.ReadModel().Run(ctx, "r1")
	if r.Status != contract.RunFailed || r.FailedStep != items[0].Step {
		t.Errorf("run = %+v", r)
	}

	// Once seen, it's dismissed; dismissing again does nothing.
	for range 2 {
		tx(t, s, func(q contract.Querier) error { return s.DismissItem(ctx, q, items[0].ID, c.next()) })
	}
	if open, _ := s.ReadModel().Inbox(ctx, contract.InboxFilter{Status: contract.InboxOpen}); len(open) != 0 {
		t.Errorf("still open: %+v", open)
	}
	events, _ := s.ReadModel().Events(ctx, "r1")
	if n := len(events); events[n-1].Type != "inbox.dismissed" || events[n-2].Type != "run.ended" {
		t.Errorf("last events: %s, %s", events[n-2].Type, events[n-1].Type)
	}
	if err := s.Tx(ctx, func(q contract.Querier) error { return s.DismissItem(ctx, q, 999, c.next()) }); !errors.Is(err, contract.ErrNotFound) {
		t.Errorf("unknown item: %v", err)
	}
}

// TestDismissNeedsNoAnswer: an item that waits for an answer can't be
// dismissed.
func TestDismissNeedsNoAnswer(t *testing.T) {
	ctx := context.Background()
	s, c := openTest(t), newClock()
	createRun(t, s, c, "r1")
	var item contract.InboxID
	tx(t, s, func(q contract.Querier) error {
		_ = s.StartRun(ctx, q, "r1", c.next())
		st, err := s.StartStep(ctx, q, "r1", contract.StepRef{Workflow: "w", StepID: "ask", Kind: "ask_human"}, 1, c.next())
		if err != nil {
			return err
		}
		item, err = s.WaitStep(ctx, q, "r1", st, 1, contract.InboxRequest{Kind: contract.InboxDecision, Title: "Push?", Body: json.RawMessage(`{"choices":["yes"]}`)}, c.next())
		return err
	})
	err := s.Tx(ctx, func(q contract.Querier) error { return s.DismissItem(ctx, q, item, c.next()) })
	if !errors.Is(err, contract.ErrNotAllowed) {
		t.Errorf("dismissing a question: %v", err)
	}
}

// TestInterruptedStep: a marker left behind is found on startup and turned
// into an interrupted attempt with an inbox item.
func TestInterruptedStep(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	opts := Options{Path: filepath.Join(dir, "minimill.db"), RunsDir: filepath.Join(dir, "runs")}
	s, err := Open(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	c := newClock()
	createRun(t, s, c, "r1")
	var st contract.StepID
	tx(t, s, func(q contract.Querier) error {
		_ = s.StartRun(ctx, q, "r1", c.next())
		st, err = s.StartStep(ctx, q, "r1", contract.StepRef{Workflow: "w", StepID: "implement", Kind: "agent"}, 1, c.next())
		if err != nil {
			return err
		}
		return s.MarkStarted(ctx, q, st, 1, c.next())
	})
	s.Close() // "crash": the marker stays

	s, err = Open(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	markers, err := s.ReadModel().Markers(ctx)
	if err != nil || len(markers) != 1 || markers[0].Run != "r1" || markers[0].Step != st || markers[0].Attempt != 1 {
		t.Fatalf("markers = %+v, %v", markers, err)
	}
	tx(t, s, func(q contract.Querier) error {
		_, err := s.InterruptStep(ctx, q, "r1", st, 1, c.next())
		return err
	})
	if m, _ := s.ReadModel().Markers(ctx); len(m) != 0 {
		t.Errorf("markers after interrupt = %+v", m)
	}
	items, _ := s.ReadModel().Inbox(ctx, contract.InboxFilter{Status: contract.InboxOpen})
	if len(items) != 1 || items[0].Kind != contract.InboxInterrupted {
		t.Errorf("inbox = %+v", items)
	}
	a, _ := s.ReadModel().Attempts(ctx, st)
	if len(a) != 1 || a[0].Status != contract.AttemptInterrupted {
		t.Errorf("attempts = %+v", a)
	}
	r, _ := s.ReadModel().Run(ctx, "r1")
	if r.Status != contract.RunWaiting {
		t.Errorf("run status = %s", r.Status)
	}
}

// TestCrashBetweenWrites: a transaction that fails part-way leaves nothing
// behind, neither the event nor its read-model rows.
func TestCrashBetweenWrites(t *testing.T) {
	ctx := context.Background()
	s, c := openTest(t), newClock()
	createRun(t, s, c, "r1")
	boom := errors.New("boom")
	err := s.Tx(ctx, func(q contract.Querier) error {
		if err := s.StartRun(ctx, q, "r1", c.next()); err != nil {
			return err
		}
		if _, err := s.StartStep(ctx, q, "r1", contract.StepRef{Workflow: "w", StepID: "a", Kind: "shell"}, 1, c.next()); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	rm := s.ReadModel()
	r, _ := rm.Run(ctx, "r1")
	if r.Status != contract.RunQueued {
		t.Errorf("run status = %s, want queued", r.Status)
	}
	if steps, _ := rm.Steps(ctx, "r1"); len(steps) != 0 {
		t.Errorf("steps = %+v", steps)
	}
	if ev, _ := rm.Events(ctx, "r1"); len(ev) != 1 {
		t.Errorf("events = %d, want only run.created", len(ev))
	}
}

func TestSinceIsGlobalOrder(t *testing.T) {
	ctx := context.Background()
	s, c := openTest(t), newClock()
	createRun(t, s, c, "r1")
	createRun(t, s, c, "r2")
	tx(t, s, func(q contract.Querier) error { return s.StartRun(ctx, q, "r1", c.next()) })
	tx(t, s, func(q contract.Querier) error { return s.StartRun(ctx, q, "r2", c.next()) })

	all, err := s.ReadModel().Since(ctx, 0, 0)
	if err != nil || len(all) != 4 {
		t.Fatalf("since 0 = %d events, %v", len(all), err)
	}
	wantRuns := []contract.RunID{"r1", "r2", "r1", "r2"}
	for i, e := range all {
		if e.Run != wantRuns[i] {
			t.Errorf("event %d run = %s, want %s", i, e.Run, wantRuns[i])
		}
	}
	rest, _ := s.ReadModel().Since(ctx, all[1].ID, 10)
	if len(rest) != 2 || rest[0].ID != all[2].ID {
		t.Errorf("since %d = %+v", all[1].ID, rest)
	}
	if last, err := s.ReadModel().LastEventID(ctx); err != nil || last != all[3].ID {
		t.Errorf("LastEventID = %d, %v; want %d", last, err, all[3].ID)
	}
}

func TestLastEventIDEmpty(t *testing.T) {
	if last, err := openTest(t).ReadModel().LastEventID(context.Background()); err != nil || last != 0 {
		t.Errorf("LastEventID = %d, %v; want 0", last, err)
	}
}

func TestConstraints(t *testing.T) {
	ctx := context.Background()
	s, c := openTest(t), newClock()
	// A step in a run that doesn't exist: foreign keys are on.
	err := s.Tx(ctx, func(q contract.Querier) error {
		_, err := s.StartStep(ctx, q, "nope", contract.StepRef{Workflow: "w", StepID: "a", Kind: "shell"}, 1, c.next())
		return err
	})
	if err == nil {
		t.Error("starting a step of a missing run succeeded")
	}
	// The same attempt twice.
	createRun(t, s, c, "r1")
	err = s.Tx(ctx, func(q contract.Querier) error {
		ref := contract.StepRef{Workflow: "w", StepID: "a", Kind: "shell"}
		if _, err := s.StartStep(ctx, q, "r1", ref, 1, c.next()); err != nil {
			return err
		}
		_, err := s.StartStep(ctx, q, "r1", ref, 1, c.next())
		return err
	})
	if err == nil {
		t.Error("starting the same attempt twice succeeded")
	}
	// Answering an item that isn't open.
	err = s.Tx(ctx, func(q contract.Querier) error {
		return s.ResumeStep(ctx, q, "r1", 1, 1, 999, nil, c.next())
	})
	if !errors.Is(err, contract.ErrNotFound) {
		t.Errorf("answering a missing item: %v", err)
	}
	// Ending a run twice.
	tx(t, s, func(q contract.Querier) error {
		return s.EndRun(ctx, q, "r1", contract.RunEnd{Status: contract.RunAborted}, c.next())
	})
	err = s.Tx(ctx, func(q contract.Querier) error {
		return s.EndRun(ctx, q, "r1", contract.RunEnd{Status: contract.RunSucceeded}, c.next())
	})
	if !errors.Is(err, contract.ErrRunEnded) {
		t.Errorf("ending a run twice: %v", err)
	}
	if _, err := s.ReadModel().Run(ctx, "missing"); !errors.Is(err, contract.ErrNotFound) {
		t.Errorf("missing run: %v", err)
	}
}

func TestReopenKeepsDataAndSkipsApplied(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	opts := Options{Path: filepath.Join(dir, "minimill.db"), RunsDir: filepath.Join(dir, "runs")}
	s, err := Open(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	createRun(t, s, newClock(), "r1")
	s.Close()
	s, err = Open(ctx, opts)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s.Close()
	if _, err := s.ReadModel().Run(ctx, "r1"); err != nil {
		t.Error(err)
	}
}

func TestArtifacts(t *testing.T) {
	s := openTest(t)
	a := s.Artifacts()
	w, err := a.Append("r1", 3, 1, "transcript.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(w, `{"a":1}`+"\n")
	w.Close()
	w, _ = a.Append("r1", 3, 1, "transcript.jsonl")
	io.WriteString(w, `{"b":2}`+"\n")
	w.Close()
	r, err := a.Open("r1", 3, 1, "transcript.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r)
	r.Close()
	if string(b) != "{\"a\":1}\n{\"b\":2}\n" {
		t.Errorf("transcript = %q", b)
	}
	p, _ := a.Path("r1", 3, 1, "transcript.jsonl")
	if !strings.HasSuffix(p, filepath.Join("r1", "steps", "3", "1", "transcript.jsonl")) {
		t.Errorf("path = %s", p)
	}
	for _, bad := range []string{"../x", "a/b", "", ".."} {
		if _, err := a.Path("r1", 3, 1, bad); err == nil {
			t.Errorf("name %q accepted", bad)
		}
	}
	if _, err := a.Path("../r", 3, 1, "x"); err == nil {
		t.Error("run id ../r accepted")
	}
	if err := a.RemoveRun("r1"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Open("r1", 3, 1, "transcript.jsonl"); err == nil {
		t.Error("file still there after RemoveRun")
	}
}

// TestQueueStep: an attempt waiting for a slot is queued, with no marker,
// so a restart doesn't make it interrupted; then it goes on.
func TestQueueStep(t *testing.T) {
	ctx := context.Background()
	s, c := openTest(t), newClock()
	createRun(t, s, c, "r1")
	var st contract.StepID
	tx(t, s, func(q contract.Querier) error {
		_ = s.StartRun(ctx, q, "r1", c.next())
		var err error
		if st, err = s.StartStep(ctx, q, "r1", contract.StepRef{Workflow: "w", StepID: "implement", Kind: "agent"}, 1, c.next()); err != nil {
			return err
		}
		if err := s.MarkStarted(ctx, q, st, 1, c.next()); err != nil {
			return err
		}
		return s.QueueStep(ctx, q, "r1", st, 1, "waiting for an agent slot", c.next())
	})
	rm := s.ReadModel()
	steps, _ := rm.Steps(ctx, "r1")
	if steps[0].Status != contract.StepQueued {
		t.Errorf("queued step: %s", steps[0].Status)
	}
	if m, _ := rm.Markers(ctx); len(m) != 0 {
		t.Errorf("a queued step has no marker: %+v", m)
	}
	spans, _ := rm.Spans(ctx, "r1")
	if last := spans[len(spans)-1]; last.Kind != contract.SpanQueued || !last.EndedAt.IsZero() {
		t.Errorf("last span: %+v", last)
	}
	tx(t, s, func(q contract.Querier) error { return s.UnqueueStep(ctx, q, "r1", st, 1, c.next()) })
	steps, _ = rm.Steps(ctx, "r1")
	if steps[0].Status != contract.StepRunning {
		t.Errorf("unqueued step: %s", steps[0].Status)
	}
	if m, _ := rm.Markers(ctx); len(m) != 1 {
		t.Errorf("a running step has its marker: %+v", m)
	}
	events, _ := rm.Events(ctx, "r1")
	if n := len(events); events[n-2].Type != "step.queued" || events[n-1].Type != "step.unqueued" || !strings.Contains(string(events[n-2].Data), "agent slot") {
		t.Errorf("events: %s %s", events[n-2].Type, events[n-1].Type)
	}
}

func TestWorkflowRunCounts(t *testing.T) {
	ctx := context.Background()
	s, c := openTest(t), newClock()
	// Simulate retained history from before the counts table was added.
	tx(t, s, func(q contract.Querier) error {
		return s.CreateRun(ctx, q, contract.NewRun{
			ID: "old", Project: "prj_app", Workflow: "before-rename", At: c.next(),
			Definition: json.RawMessage(`{"workflows":{"before-rename":{"id":"wf_fix"}}}`),
		})
	})
	tx(t, s, func(q contract.Querier) error {
		if _, err := q.Exec(ctx, "DROP TABLE workflow_run_counts"); err != nil {
			return err
		}
		_, err := q.Exec(ctx, "DELETE FROM minimill_migrations WHERE version = 19")
		return err
	})
	if err := migrate(ctx, s.read.db); err != nil {
		t.Fatal(err)
	}
	tx(t, s, func(q contract.Querier) error {
		return s.CreateRun(ctx, q, contract.NewRun{
			ID: "new", Project: "prj_app", Workflow: "after-rename", WorkflowID: "wf_fix", At: c.next(),
		})
	})
	tx(t, s, func(q contract.Querier) error {
		if err := s.EndRun(ctx, q, "old", contract.RunEnd{Status: contract.RunSucceeded}, c.next()); err != nil {
			return err
		}
		return s.DeleteRun(ctx, q, "old")
	})
	counts, err := s.ReadModel().WorkflowRunCounts(ctx, "prj_app")
	if err != nil || counts["wf_fix"] != 2 {
		t.Fatalf("run counts after deletion: %v, %v", counts, err)
	}
}
