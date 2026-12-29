package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	contract "github.com/Yud/minimill/internal/contracts/store"
)

// Event types.
const (
	evRunCreated      = "run.created"
	evRunStarted      = "run.started"
	evStepStarted     = "step.started"
	evStepWaiting     = "step.waiting"
	evStepResumed     = "step.resumed"
	evAttemptFailed   = "step.attempt_failed"
	evStepInterrupted = "step.interrupted"
	evStepSucceeded   = "step.succeeded"
	evStepFailed      = "step.failed"
	evStepSkipped     = "step.skipped"
	evRunEnded        = "run.ended"
	evRunRetried      = "run.retried"
	evInboxAnswered   = "inbox.answered"
	evInboxDismissed  = "inbox.dismissed"
	evStepCommitted   = "step.committed"
	evStepQueued      = "step.queued"
	evInboxOpened     = "inbox.opened"
	evStepUnqueued    = "step.unqueued"
)

// CreateRun records a new, queued run with its frozen definition.
func (s *Store) CreateRun(ctx context.Context, q contract.Querier, r contract.NewRun) error {
	if r.ID == "" || r.Project == "" || r.Workflow == "" {
		return errors.New("store: CreateRun needs ID, Project and Workflow")
	}
	inputs := orEmptyObject(r.Inputs)
	versions, err := json.Marshal(orEmptyMap(r.Versions))
	if err != nil {
		return err
	}
	if _, err := q.Exec(ctx, `INSERT INTO runs (id, project, workflow, status, inputs, work_item, trigger_id, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		string(r.ID), r.Project, r.Workflow, contract.RunQueued, string(inputs), nullStr(r.WorkItem), nullStr(r.Trigger), ts(r.At)); err != nil {
		return fmt.Errorf("store: create run %s: %w", r.ID, err)
	}
	if _, err := q.Exec(ctx, `INSERT INTO run_definitions (run_id, definition, versions) VALUES (?, ?, ?)`,
		string(r.ID), string(orEmptyObject(r.Definition)), string(versions)); err != nil {
		return err
	}
	if r.WorkflowID != "" {
		if _, err := q.Exec(ctx, `INSERT INTO workflow_run_counts (project, workflow, runs)
			VALUES (?, ?, 1) ON CONFLICT (project, workflow) DO UPDATE SET runs = runs + 1`,
			r.Project, r.WorkflowID); err != nil {
			return err
		}
	}
	if err := openSpan(ctx, q, r.ID, 0, 0, contract.SpanQueued, r.At); err != nil {
		return err
	}
	data := map[string]any{"project": r.Project, "workflow": r.Workflow, "inputs": inputs, "versions": r.Versions}
	if r.WorkItem != "" {
		data["work_item"] = r.WorkItem
	}
	if r.Trigger != "" {
		data["trigger"] = r.Trigger
	}
	return appendEvent(ctx, q, r.ID, evRunCreated, 0, 0, data, r.At)
}

// StartRun records that a queued run got its slot and started.
func (s *Store) StartRun(ctx context.Context, q contract.Querier, run contract.RunID, at time.Time) error {
	if err := live(ctx, q, run); err != nil {
		return err
	}
	if err := mustAffect(q.Exec(ctx, `UPDATE runs SET status = ?, started_at = ? WHERE id = ? AND ended_at IS NULL`,
		contract.RunRunning, ts(at), string(run))); err != nil {
		return fmt.Errorf("store: start run %s: %w", run, err)
	}
	if _, err := q.Exec(ctx, `UPDATE step_spans SET ended_at = ? WHERE run_id = ? AND step IS NULL AND ended_at IS NULL`, ts(at), string(run)); err != nil {
		return err
	}
	return appendEvent(ctx, q, run, evRunStarted, 0, 0, nil, at)
}

// StartStep starts an attempt of a step, creating the step's row on its
// first attempt.
func (s *Store) StartStep(ctx context.Context, q contract.Querier, run contract.RunID, ref contract.StepRef, attempt int, at time.Time) (contract.StepID, error) {
	if ref.Workflow == "" || ref.StepID == "" || ref.Kind == "" || attempt < 1 {
		return 0, errors.New("store: StartStep needs Workflow, StepID, Kind and an attempt from 1")
	}
	if err := live(ctx, q, run); err != nil {
		return 0, err
	}
	var id int64
	err := q.QueryRow(ctx, `SELECT id FROM run_steps
		WHERE run_id = ? AND coalesce(parent_id, 0) = ? AND coalesce(round, 0) = ? AND step_id = ? AND status <> ?`,
		string(run), int64(ref.Parent), ref.Round, ref.StepID, contract.StepSuperseded).Scan(&id)
	switch {
	case isNoRows(err):
		if _, err := q.Exec(ctx, `INSERT INTO run_steps (run_id, parent_id, round, workflow, step_id, kind, status, attempts, started_at, head)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			string(run), nullInt(int64(ref.Parent)), nullInt(int64(ref.Round)), ref.Workflow, ref.StepID, ref.Kind,
			contract.StepRunning, attempt, ts(at), nullStr(ref.Head)); err != nil {
			return 0, fmt.Errorf("store: start step %s: %w", ref.StepID, err)
		}
		if err := q.QueryRow(ctx, `SELECT last_insert_rowid()`).Scan(&id); err != nil {
			return 0, err
		}
	case err != nil:
		return 0, err
	default:
		if _, err := q.Exec(ctx, `UPDATE run_steps SET status = ?, attempts = ?, next_try_at = NULL WHERE id = ?`,
			contract.StepRunning, attempt, id); err != nil {
			return 0, err
		}
	}
	step := contract.StepID(id)
	if _, err := q.Exec(ctx, `INSERT INTO step_attempts (step, attempt, status, started_at) VALUES (?, ?, ?, ?)`,
		id, attempt, contract.StepRunning, ts(at)); err != nil {
		return 0, fmt.Errorf("store: start step %s attempt %d: %w", ref.StepID, attempt, err)
	}
	if err := switchSpan(ctx, q, run, step, attempt, contract.SpanRunning, at); err != nil {
		return 0, err
	}
	// A retried run goes back to the queue and continues without being
	// started again: its queued time ends when a step starts.
	if _, err := q.Exec(ctx, `UPDATE step_spans SET ended_at = ? WHERE run_id = ? AND step IS NULL AND ended_at IS NULL`, ts(at), string(run)); err != nil {
		return 0, err
	}
	if err := setRunStatus(ctx, q, run, contract.RunRunning); err != nil {
		return 0, err
	}
	return step, appendEvent(ctx, q, run, evStepStarted, step, attempt, map[string]any{
		"parent": int64(ref.Parent), "round": ref.Round, "workflow": ref.Workflow, "step_id": ref.StepID, "kind": ref.Kind, "head": ref.Head,
	}, at)
}

// SetStepAction records what an action step called and what served it.
func (s *Store) SetStepAction(ctx context.Context, q contract.Querier, step contract.StepID, action, servedBy string) error {
	return mustAffect(q.Exec(ctx, `UPDATE run_steps SET action = ?, served_by = ? WHERE id = ?`, nullStr(action), nullStr(servedBy), int64(step)))
}

// WaitStep opens an inbox item and marks the step and run waiting.
func (s *Store) WaitStep(ctx context.Context, q contract.Querier, run contract.RunID, step contract.StepID, attempt int, req contract.InboxRequest, at time.Time) (contract.InboxID, error) {
	if req.Kind != contract.InboxQuestion && req.Kind != contract.InboxDecision {
		return 0, fmt.Errorf("store: WaitStep: kind must be %q or %q", contract.InboxQuestion, contract.InboxDecision)
	}
	if err := live(ctx, q, run); err != nil {
		return 0, err
	}
	item, err := openInboxItem(ctx, q, run, step, attempt, req.Kind, req.Title, req.Body, at)
	if err != nil {
		return 0, err
	}
	if err := setStepStatus(ctx, q, step, contract.StepWaiting); err != nil {
		return 0, err
	}
	if err := switchSpan(ctx, q, run, step, attempt, contract.SpanWaitingForYou, at); err != nil {
		return 0, err
	}
	if err := setRunStatus(ctx, q, run, contract.RunWaiting); err != nil {
		return 0, err
	}
	return item, appendEvent(ctx, q, run, evStepWaiting, step, attempt, map[string]any{
		"inbox": int64(item), "kind": req.Kind, "title": req.Title,
	}, at)
}

// Notify opens an inbox item without changing statuses.
func (s *Store) Notify(ctx context.Context, q contract.Querier, run contract.RunID, step contract.StepID, attempt int, req contract.InboxRequest, at time.Time) (contract.InboxID, error) {
	if req.Kind != contract.InboxNotice && req.Kind != contract.InboxDecision {
		return 0, fmt.Errorf("store: Notify: kind must be %q or %q", contract.InboxNotice, contract.InboxDecision)
	}
	if err := live(ctx, q, run); err != nil {
		return 0, err
	}
	item, err := openInboxItem(ctx, q, run, step, attempt, req.Kind, req.Title, req.Body, at)
	if err != nil {
		return 0, err
	}
	return item, appendEvent(ctx, q, run, evInboxOpened, step, attempt, map[string]any{"inbox": int64(item), "kind": req.Kind, "title": req.Title}, at)
}

// RequestCleanup opens a cleanup item on an ended run.
func (s *Store) RequestCleanup(ctx context.Context, q contract.Querier, run contract.RunID, req contract.InboxRequest, at time.Time) (contract.InboxID, error) {
	var ended sql.NullString
	err := q.QueryRow(ctx, `SELECT ended_at FROM runs WHERE id = ?`, string(run)).Scan(&ended)
	switch {
	case isNoRows(err):
		return 0, fmt.Errorf("store: run %s: %w", run, contract.ErrNotFound)
	case err != nil:
		return 0, err
	case !ended.Valid:
		return 0, fmt.Errorf("store: run %s is active: %w", run, contract.ErrNotAllowed)
	}
	item, err := openInboxItem(ctx, q, run, 0, 0, contract.InboxCleanup, req.Title, req.Body, at)
	if err != nil {
		return 0, err
	}
	return item, appendEvent(ctx, q, run, evInboxOpened, 0, 0, map[string]any{"inbox": int64(item), "kind": contract.InboxCleanup, "title": req.Title}, at)
}

// DeleteRun deletes a run's rows. What points at the run from outside
// its own tables stays, without the pointer: a trigger decision is the
// record that an event was handled, so it must outlive the run.
func (s *Store) DeleteRun(ctx context.Context, q contract.Querier, run contract.RunID) error {
	if err := live(ctx, q, run); err == nil {
		return fmt.Errorf("store: run %s is active: %w", run, contract.ErrNotAllowed)
	} else if !errors.Is(err, contract.ErrRunEnded) {
		return err
	}
	for _, stmt := range []string{
		`UPDATE trigger_decisions SET run_id = NULL WHERE run_id = ?`,
		`UPDATE work_items SET owner_run = '' WHERE owner_run = ?`,
		`DELETE FROM route_waits WHERE run_id = ?`,
		// The rest cascades. run_events and inbox_items point at steps
		// without a cascade, so they go first.
		`DELETE FROM run_events WHERE run_id = ?`,
		`DELETE FROM inbox_items WHERE run_id = ?`,
		`DELETE FROM runs WHERE id = ?`,
	} {
		if _, err := q.Exec(ctx, stmt, string(run)); err != nil {
			return fmt.Errorf("store: deleting run %s: %w", run, err)
		}
	}
	return nil
}

// WaitForEvents marks a route step waiting for events.
func (s *Store) WaitForEvents(ctx context.Context, q contract.Querier, w contract.RouteWait, attempt int, at time.Time) error {
	if err := live(ctx, q, w.Run); err != nil {
		return err
	}
	events, err := json.Marshal(orEmptyList(w.Events))
	if err != nil {
		return err
	}
	links, err := json.Marshal(orEmptyList(w.Links))
	if err != nil {
		return err
	}
	conds, err := json.Marshal(w.Conditions)
	if err != nil {
		return err
	}
	if w.Conditions == nil {
		conds = []byte("[]")
	}
	values, err := json.Marshal(w.RunValues)
	if err != nil {
		return err
	}
	if w.RunValues == nil {
		values = []byte("{}")
	}
	// A wait that goes on keeps the time it started; one that starts after
	// another ended starts again.
	if _, err := q.Exec(ctx, `INSERT INTO route_waits (run_id, step_id, project, work_item, events, started_at, agent, links, reason, conditions, run_values) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (run_id) DO UPDATE SET step_id = excluded.step_id, project = excluded.project, work_item = excluded.work_item,
		events = excluded.events, agent = excluded.agent, links = excluded.links, reason = excluded.reason, conditions = excluded.conditions, run_values = excluded.run_values,
		started_at = CASE WHEN route_waits.ended_at IS NULL THEN route_waits.started_at ELSE excluded.started_at END, ended_at = NULL`,
		string(w.Run), int64(w.Step), w.Project, w.WorkItem, string(events), ts(at), w.Agent, string(links), w.Reason, string(conds), string(values)); err != nil {
		return err
	}
	if err := setStepStatus(ctx, q, w.Step, contract.StepWaiting); err != nil {
		return err
	}
	if err := switchSpan(ctx, q, w.Run, w.Step, attempt, contract.SpanWaitingForEvents, at); err != nil {
		return err
	}
	if err := setRunStatus(ctx, q, w.Run, contract.RunWaiting); err != nil {
		return err
	}
	return appendEvent(ctx, q, w.Run, evStepWaiting, w.Step, attempt, map[string]any{"events": w.Events, "work_item": w.WorkItem}, at)
}

// SkipWait keeps the decision even when a retry replaces the step.
func (s *Store) SkipWait(ctx context.Context, q contract.Querier, run contract.RunID, step contract.StepID, attempt int, skip contract.SkippedWait, at time.Time) error {
	return appendEvent(ctx, q, run, "wait.skipped", step, attempt, skip, at)
}

// HandleEvent marks a waiting route step running while a child runs.
func (s *Store) HandleEvent(ctx context.Context, q contract.Querier, run contract.RunID, step contract.StepID, attempt int, note string, at time.Time) error {
	if err := live(ctx, q, run); err != nil {
		return err
	}
	if err := setStepStatus(ctx, q, step, contract.StepRunning); err != nil {
		return err
	}
	if err := switchSpan(ctx, q, run, step, attempt, contract.SpanRunning, at); err != nil {
		return err
	}
	if err := setRunStatus(ctx, q, run, contract.RunRunning); err != nil {
		return err
	}
	return appendEvent(ctx, q, run, evStepResumed, step, attempt, map[string]any{"handling": note}, at)
}

// EndRouteWait records that a run's route step stopped waiting.
func (s *Store) EndRouteWait(ctx context.Context, q contract.Querier, run contract.RunID, at time.Time) error {
	_, err := q.Exec(ctx, `UPDATE route_waits SET ended_at = ? WHERE run_id = ? AND ended_at IS NULL`, ts(at), string(run))
	return err
}

// AnswerItem records your answer to an open inbox item. Core does this
// when you answer, before it tells the waiting run; ResumeStep follows when the run takes the answer.
func (s *Store) AnswerItem(ctx context.Context, q contract.Querier, item contract.InboxID, answer json.RawMessage, at time.Time) error {
	var run, kind, status string
	var step, attempt sql.NullInt64
	err := q.QueryRow(ctx, `SELECT run_id, kind, status, step, attempt FROM inbox_items WHERE id = ?`, int64(item)).Scan(&run, &kind, &status, &step, &attempt)
	if isNoRows(err) {
		return fmt.Errorf("store: inbox item %d: %w", item, contract.ErrNotFound)
	}
	if err != nil {
		return err
	}
	if status != contract.InboxOpen {
		return fmt.Errorf("store: inbox item %d: %w", item, contract.ErrAlreadyAnswered)
	}
	// A cleanup item is about an ended run.
	if kind != contract.InboxCleanup {
		if err := live(ctx, q, contract.RunID(run)); err != nil {
			return err
		}
	}
	answer = orEmptyObject(answer)
	if err := mustAffect(q.Exec(ctx, `UPDATE inbox_items SET status = ?, answer = ?, answered_at = ? WHERE id = ? AND status = ?`,
		contract.InboxAnswered, string(answer), ts(at), int64(item), contract.InboxOpen)); err != nil {
		return fmt.Errorf("store: inbox item %d: %w", item, contract.ErrAlreadyAnswered)
	}
	return appendEvent(ctx, q, contract.RunID(run), evInboxAnswered, contract.StepID(step.Int64), int(attempt.Int64), map[string]any{"inbox": int64(item), "answer": answer}, at)
}

// DismissItem closes a failed run's open inbox item once you've seen it.
// The run has ended, so this is the one write an ended run takes.
func (s *Store) DismissItem(ctx context.Context, q contract.Querier, item contract.InboxID, at time.Time) error {
	var run, kind, status string
	var step, attempt sql.NullInt64
	err := q.QueryRow(ctx, `SELECT run_id, kind, status, step, attempt FROM inbox_items WHERE id = ?`, int64(item)).Scan(&run, &kind, &status, &step, &attempt)
	if isNoRows(err) {
		return fmt.Errorf("store: inbox item %d: %w", item, contract.ErrNotFound)
	}
	if err != nil {
		return err
	}
	if kind != contract.InboxFailed && kind != contract.InboxNotice {
		return fmt.Errorf("store: inbox item %d is a %s: answer it instead: %w", item, kind, contract.ErrNotAllowed)
	}
	if status != contract.InboxOpen {
		return nil // already closed: dismissing twice is fine
	}
	if _, err := q.Exec(ctx, `UPDATE inbox_items SET status = ?, answered_at = ? WHERE id = ? AND status = ?`,
		contract.InboxDismissed, ts(at), int64(item), contract.InboxOpen); err != nil {
		return err
	}
	return appendEvent(ctx, q, contract.RunID(run), evInboxDismissed, contract.StepID(step.Int64), int(attempt.Int64), map[string]any{"inbox": int64(item)}, at)
}

// QueueStep implements contract.Writer.
func (s *Store) QueueStep(ctx context.Context, q contract.Querier, run contract.RunID, step contract.StepID, attempt int, reason string, at time.Time) error {
	if err := live(ctx, q, run); err != nil {
		return err
	}
	if _, err := q.Exec(ctx, `UPDATE run_steps SET status = ? WHERE id = ?`, contract.StepQueued, int64(step)); err != nil {
		return err
	}
	if err := switchSpan(ctx, q, run, step, attempt, contract.SpanQueued, at); err != nil {
		return err
	}
	if err := s.ClearMarker(ctx, q, step, attempt); err != nil {
		return err
	}
	return appendEvent(ctx, q, run, evStepQueued, step, attempt, map[string]any{"reason": reason}, at)
}

// UnqueueStep implements contract.Writer.
func (s *Store) UnqueueStep(ctx context.Context, q contract.Querier, run contract.RunID, step contract.StepID, attempt int, at time.Time) error {
	if err := live(ctx, q, run); err != nil {
		return err
	}
	if _, err := q.Exec(ctx, `UPDATE run_steps SET status = ? WHERE id = ?`, contract.StepRunning, int64(step)); err != nil {
		return err
	}
	if err := switchSpan(ctx, q, run, step, attempt, contract.SpanRunning, at); err != nil {
		return err
	}
	if err := s.MarkStarted(ctx, q, step, attempt, at); err != nil {
		return err
	}
	return appendEvent(ctx, q, run, evStepUnqueued, step, attempt, nil, at)
}

// ResumeStep resumes a waiting step once its inbox item is answered,
// answering it first if it's still open.
func (s *Store) ResumeStep(ctx context.Context, q contract.Querier, run contract.RunID, step contract.StepID, attempt int, item contract.InboxID, answer json.RawMessage, at time.Time) error {
	if err := live(ctx, q, run); err != nil {
		return err
	}
	answer = orEmptyObject(answer)
	var status string
	err := q.QueryRow(ctx, `SELECT status FROM inbox_items WHERE id = ? AND run_id = ?`, int64(item), string(run)).Scan(&status)
	switch {
	case isNoRows(err):
		return fmt.Errorf("store: inbox item %d: %w", item, contract.ErrNotFound)
	case err != nil:
		return err
	case status == contract.InboxOpen:
		if err := s.AnswerItem(ctx, q, item, answer, at); err != nil {
			return err
		}
	}
	if err := setStepStatus(ctx, q, step, contract.StepRunning); err != nil {
		return err
	}
	if err := switchSpan(ctx, q, run, step, attempt, contract.SpanRunning, at); err != nil {
		return err
	}
	if err := setRunStatus(ctx, q, run, contract.RunRunning); err != nil {
		return err
	}
	return appendEvent(ctx, q, run, evStepResumed, step, attempt, map[string]any{"inbox": int64(item), "answer": answer}, at)
}

// FailAttempt records a failed attempt that will be retried at retryAt.
func (s *Store) FailAttempt(ctx context.Context, q contract.Querier, run contract.RunID, step contract.StepID, attempt int, f contract.Failure, retryAt time.Time, at time.Time) error {
	if err := live(ctx, q, run); err != nil {
		return err
	}
	if err := endAttempt(ctx, q, step, attempt, contract.StepFailed, f.Error, f.Usage, at); err != nil {
		return err
	}
	if _, err := q.Exec(ctx, `UPDATE run_steps SET status = ?, next_try_at = ?, error = ? WHERE id = ?`,
		contract.StepRetrying, nullTS(retryAt), f.Error, int64(step)); err != nil {
		return err
	}
	if err := switchSpan(ctx, q, run, step, attempt, contract.SpanRetryWait, at); err != nil {
		return err
	}
	return appendEvent(ctx, q, run, evAttemptFailed, step, attempt, map[string]any{
		"error": f.Error, "retry_at": nullTS(retryAt), "usage": f.Usage,
	}, at)
}

// InterruptStep records an attempt cut off by a crash or shutdown, clears
// its marker, and opens an inbox item.
func (s *Store) InterruptStep(ctx context.Context, q contract.Querier, run contract.RunID, step contract.StepID, attempt int, at time.Time) (contract.InboxID, error) {
	if err := live(ctx, q, run); err != nil {
		return 0, err
	}
	const msg = "Minimill stopped while this step was running"
	if err := endAttempt(ctx, q, step, attempt, contract.AttemptInterrupted, msg, nil, at); err != nil {
		return 0, err
	}
	if _, err := q.Exec(ctx, `UPDATE run_steps SET status = ?, error = ? WHERE id = ?`, contract.StepWaiting, msg, int64(step)); err != nil {
		return 0, err
	}
	if err := s.ClearMarker(ctx, q, step, attempt); err != nil {
		return 0, err
	}
	body, _ := json.Marshal(map[string]any{"message": msg, "choices": []string{"retry", "skip", "abort"}})
	item, err := openInboxItem(ctx, q, run, step, attempt, contract.InboxInterrupted, msg, body, at)
	if err != nil {
		return 0, err
	}
	if err := switchSpan(ctx, q, run, step, attempt, contract.SpanWaitingForYou, at); err != nil {
		return 0, err
	}
	if err := setRunStatus(ctx, q, run, contract.RunWaiting); err != nil {
		return 0, err
	}
	return item, appendEvent(ctx, q, run, evStepInterrupted, step, attempt, map[string]any{"inbox": int64(item)}, at)
}

// RecordCommit records the workspace commit an attempt ended at.
func (s *Store) RecordCommit(ctx context.Context, q contract.Querier, run contract.RunID, step contract.StepID, attempt int, commit string, at time.Time) error {
	if commit == "" {
		return errors.New("store: RecordCommit needs a commit")
	}
	if err := live(ctx, q, run); err != nil {
		return err
	}
	if err := mustAffect(q.Exec(ctx, `UPDATE step_attempts SET head = ? WHERE step = ? AND attempt = ?`, commit, int64(step), attempt)); err != nil {
		return fmt.Errorf("store: record commit of step %d attempt %d: %w", step, attempt, err)
	}
	return appendEvent(ctx, q, run, evStepCommitted, step, attempt, map[string]any{"commit": commit}, at)
}

// SucceedStep records a successful attempt and its output.
func (s *Store) SucceedStep(ctx context.Context, q contract.Querier, run contract.RunID, step contract.StepID, attempt int, output, usage json.RawMessage, at time.Time) error {
	if err := live(ctx, q, run); err != nil {
		return err
	}
	if err := endAttempt(ctx, q, step, attempt, contract.StepSucceeded, "", usage, at); err != nil {
		return err
	}
	if err := endStep(ctx, q, step, contract.StepSucceeded, output, "", at); err != nil {
		return err
	}
	if err := closeSpans(ctx, q, run, step, at); err != nil {
		return err
	}
	return appendEvent(ctx, q, run, evStepSucceeded, step, attempt, map[string]any{"output": rawOrNil(output), "usage": rawOrNil(usage)}, at)
}

// FailStep records a step that failed for good.
func (s *Store) FailStep(ctx context.Context, q contract.Querier, run contract.RunID, step contract.StepID, attempt int, f contract.Failure, at time.Time) error {
	if err := live(ctx, q, run); err != nil {
		return err
	}
	if err := endAttempt(ctx, q, step, attempt, contract.StepFailed, f.Error, f.Usage, at); err != nil {
		return err
	}
	if err := endStep(ctx, q, step, contract.StepFailed, nil, f.Error, at); err != nil {
		return err
	}
	if err := closeSpans(ctx, q, run, step, at); err != nil {
		return err
	}
	return appendEvent(ctx, q, run, evStepFailed, step, attempt, map[string]any{"error": f.Error, "usage": rawOrNil(f.Usage)}, at)
}

// SkipStep records a skipped step: by you, or because there was nothing to
// run. attempt is 0 when no attempt is open; output is what later steps
// and the run page see of it, or nil.
func (s *Store) SkipStep(ctx context.Context, q contract.Querier, run contract.RunID, step contract.StepID, attempt int, output json.RawMessage, reason string, at time.Time) error {
	if err := live(ctx, q, run); err != nil {
		return err
	}
	if attempt > 0 {
		if _, err := q.Exec(ctx, `UPDATE step_attempts SET status = ?, ended_at = ? WHERE step = ? AND attempt = ? AND ended_at IS NULL`,
			contract.StepSkipped, ts(at), int64(step), attempt); err != nil {
			return err
		}
	}
	if err := endStep(ctx, q, step, contract.StepSkipped, output, reason, at); err != nil {
		return err
	}
	if err := closeSpans(ctx, q, run, step, at); err != nil {
		return err
	}
	return appendEvent(ctx, q, run, evStepSkipped, step, attempt, map[string]any{"reason": reason}, at)
}

// EndRun records how a run ended.
func (s *Store) EndRun(ctx context.Context, q contract.Querier, run contract.RunID, end contract.RunEnd, at time.Time) error {
	switch end.Status {
	case contract.RunSucceeded, contract.RunFailed, contract.RunAborted, contract.RunCancelled:
	default:
		return fmt.Errorf("store: EndRun: status must be succeeded, failed, aborted or cancelled, not %q", end.Status)
	}
	if err := live(ctx, q, run); err != nil {
		return err
	}
	if err := mustAffect(q.Exec(ctx, `UPDATE runs SET status = ?, outcome = ?, failed_step = ?, error = ?, ended_at = ? WHERE id = ? AND ended_at IS NULL`,
		end.Status, nullStr(end.Outcome), nullInt(int64(end.FailedStep)), nullStr(end.Error), ts(at), string(run))); err != nil {
		return fmt.Errorf("store: end run %s: %w", run, err)
	}
	// Steps and attempts still open end with the run: a cancelled step's
	// attempt, or the uses steps around the step that ended the run.
	if _, err := q.Exec(ctx, `UPDATE step_attempts SET status = ?, ended_at = ? WHERE ended_at IS NULL
		AND step IN (SELECT id FROM run_steps WHERE run_id = ?)`, end.Status, ts(at), string(run)); err != nil {
		return err
	}
	if _, err := q.Exec(ctx, `UPDATE run_steps SET status = ?, next_try_at = NULL, ended_at = ? WHERE run_id = ? AND ended_at IS NULL AND status <> ?`,
		end.Status, ts(at), string(run), contract.StepSuperseded); err != nil {
		return err
	}
	if _, err := q.Exec(ctx, `DELETE FROM step_markers WHERE step IN (SELECT id FROM run_steps WHERE run_id = ?)`, string(run)); err != nil {
		return err
	}
	if _, err := q.Exec(ctx, `UPDATE step_spans SET ended_at = ? WHERE run_id = ? AND ended_at IS NULL`, ts(at), string(run)); err != nil {
		return err
	}
	// Open items close with the run, but notices stay until you dismiss
	// them: they need no answer. A notice offering
	// Retry closes, since a retry needs the run.
	if _, err := q.Exec(ctx, `UPDATE inbox_items SET status = ? WHERE run_id = ? AND status = ?
		AND (kind <> ? OR coalesce(json_extract(body, '$.retry'), 0) = 1)`,
		contract.InboxDismissed, string(run), contract.InboxOpen, contract.InboxNotice); err != nil {
		return err
	}
	if err := s.EndRouteWait(ctx, q, run, at); err != nil {
		return err
	}
	// The work items it owns end with it.
	if _, err := q.Exec(ctx, `UPDATE work_items SET status = ?, closed_at = ? WHERE owner_run = ? AND status = ?`,
		contract.WorkItemClosed, ts(at), string(run), contract.WorkItemOpen); err != nil {
		return err
	}
	if end.Status == contract.RunFailed {
		// The title is one short line; the raw error is in the body.
		title := "Run failed"
		if end.FailedStep != 0 {
			var id string
			if err := q.QueryRow(ctx, `SELECT step_id FROM run_steps WHERE id = ?`, int64(end.FailedStep)).Scan(&id); err != nil {
				return err
			}
			title += " at step " + id
		}
		if end.Why != "" {
			title += ": " + end.Why
		}
		body, _ := json.Marshal(map[string]any{"error": end.Error, "failed_step": int64(end.FailedStep)})
		if _, err := openInboxItem(ctx, q, run, end.FailedStep, 0, contract.InboxFailed, title, body, at); err != nil {
			return err
		}
	}
	return appendEvent(ctx, q, run, evRunEnded, 0, 0, map[string]any{
		"status": end.Status, "outcome": end.Outcome, "failed_step": int64(end.FailedStep), "error": end.Error,
	}, at)
}

// RetryFrom reopens an ended run to run again from step.
func (s *Store) RetryFrom(ctx context.Context, q contract.Querier, run contract.RunID, step contract.StepID, at time.Time) error {
	var status string
	var ended sql.NullString
	err := q.QueryRow(ctx, `SELECT status, ended_at FROM runs WHERE id = ?`, string(run)).Scan(&status, &ended)
	if isNoRows(err) {
		return fmt.Errorf("store: run %s: %w", run, contract.ErrNotFound)
	}
	if err != nil {
		return err
	}
	switch {
	case !ended.Valid:
		return fmt.Errorf("store: run %s is still %s; retry it once it has ended: %w", run, status, contract.ErrNotAllowed)
	case status == contract.RunSucceeded:
		return fmt.Errorf("store: run %s succeeded; start a new run instead of retrying it: %w", run, contract.ErrNotAllowed)
	}
	var parent sql.NullInt64
	var stepStatus string
	err = q.QueryRow(ctx, `SELECT parent_id, status FROM run_steps WHERE id = ? AND run_id = ?`, int64(step), string(run)).Scan(&parent, &stepStatus)
	if isNoRows(err) {
		return fmt.Errorf("store: step %d of run %s: %w", step, run, contract.ErrNotFound)
	}
	if err != nil {
		return err
	}
	if stepStatus == contract.StepSuperseded {
		return fmt.Errorf("store: step %d was replaced by a later retry; retry from its current row: %w", step, contract.ErrNotAllowed)
	}
	// The step and every step after it are replaced; ids grow in the
	// order steps ran, so "after" is a higher id.
	if _, err := q.Exec(ctx, `UPDATE run_steps SET status = ? WHERE run_id = ? AND id >= ? AND status <> ?`,
		contract.StepSuperseded, string(run), int64(step), contract.StepSuperseded); err != nil {
		return err
	}
	// The uses and branch steps around it run again.
	for p := parent; p.Valid; {
		if _, err := q.Exec(ctx, `UPDATE run_steps SET status = ?, output = NULL, error = NULL, ended_at = NULL WHERE id = ?`,
			contract.StepRunning, p.Int64); err != nil {
			return err
		}
		if err := q.QueryRow(ctx, `SELECT parent_id FROM run_steps WHERE id = ?`, p.Int64).Scan(&p); err != nil {
			return err
		}
	}
	if _, err := q.Exec(ctx, `UPDATE runs SET status = ?, outcome = NULL, failed_step = NULL, error = NULL, ended_at = NULL WHERE id = ?`,
		contract.RunQueued, string(run)); err != nil {
		return err
	}
	// Notices still open stay until you dismiss them.
	if _, err := q.Exec(ctx, `UPDATE inbox_items SET status = ? WHERE run_id = ? AND status = ? AND kind <> ?`,
		contract.InboxDismissed, string(run), contract.InboxOpen, contract.InboxNotice); err != nil {
		return err
	}
	if err := openSpan(ctx, q, run, 0, 0, contract.SpanQueued, at); err != nil {
		return err
	}
	if _, err := q.Exec(ctx, `UPDATE work_items SET status = ?, closed_at = NULL WHERE owner_run = ? AND status = ?`,
		contract.WorkItemOpen, string(run), contract.WorkItemClosed); err != nil {
		return err
	}
	return appendEvent(ctx, q, run, evRunRetried, step, 0, map[string]any{"from": int64(step), "previous_status": status}, at)
}

// MarkStarted records that an attempt's execution started.
func (s *Store) MarkStarted(ctx context.Context, q contract.Querier, step contract.StepID, attempt int, at time.Time) error {
	_, err := q.Exec(ctx, `INSERT OR REPLACE INTO step_markers (step, attempt, started_at) VALUES (?, ?, ?)`, int64(step), attempt, ts(at))
	return err
}

// ClearMarker records that an attempt's execution ended.
func (s *Store) ClearMarker(ctx context.Context, q contract.Querier, step contract.StepID, attempt int) error {
	_, err := q.Exec(ctx, `DELETE FROM step_markers WHERE step = ? AND attempt = ?`, int64(step), attempt)
	return err
}

// StopMarkers records that the markers left were cut off by a planned stop.
func (s *Store) StopMarkers(ctx context.Context, q contract.Querier) error {
	_, err := q.Exec(ctx, `UPDATE step_markers SET stopped = 1`)
	return err
}

// --- helpers -------------------------------------------------------------

// live checks that a run exists and hasn't ended, so nothing is recorded
// for a run after it ended, such as a step finishing after a cancel.
func live(ctx context.Context, q contract.Querier, run contract.RunID) error {
	var ended sql.NullString
	err := q.QueryRow(ctx, `SELECT ended_at FROM runs WHERE id = ?`, string(run)).Scan(&ended)
	switch {
	case isNoRows(err):
		return fmt.Errorf("store: run %s: %w", run, contract.ErrNotFound)
	case err != nil:
		return err
	case ended.Valid:
		return fmt.Errorf("store: run %s: %w", run, contract.ErrRunEnded)
	}
	return nil
}

func appendEvent(ctx context.Context, q contract.Querier, run contract.RunID, typ string, step contract.StepID, attempt int, data any, at time.Time) error {
	payload := []byte("{}")
	if data != nil {
		b, err := json.Marshal(data)
		if err != nil {
			return fmt.Errorf("store: event %s: %w", typ, err)
		}
		payload = b
	}
	_, err := q.Exec(ctx, `INSERT INTO run_events (run_id, seq, at, type, step, attempt, data)
		VALUES (?, (SELECT coalesce(max(seq), 0) + 1 FROM run_events WHERE run_id = ?), ?, ?, ?, ?, ?)`,
		string(run), string(run), ts(at), typ, nullInt(int64(step)), nullInt(int64(attempt)), string(payload))
	if err != nil {
		return fmt.Errorf("store: event %s: %w", typ, err)
	}
	return nil
}

func openSpan(ctx context.Context, q contract.Querier, run contract.RunID, step contract.StepID, attempt int, kind string, at time.Time) error {
	_, err := q.Exec(ctx, `INSERT INTO step_spans (run_id, step, attempt, kind, started_at) VALUES (?, ?, ?, ?, ?)`,
		string(run), nullInt(int64(step)), nullInt(int64(attempt)), kind, ts(at))
	return err
}

// closeSpans ends a step's open span, if any.
func closeSpans(ctx context.Context, q contract.Querier, run contract.RunID, step contract.StepID, at time.Time) error {
	_, err := q.Exec(ctx, `UPDATE step_spans SET ended_at = ? WHERE run_id = ? AND step = ? AND ended_at IS NULL`, ts(at), string(run), int64(step))
	return err
}

// switchSpan ends a step's open span and opens one of the given kind.
func switchSpan(ctx context.Context, q contract.Querier, run contract.RunID, step contract.StepID, attempt int, kind string, at time.Time) error {
	if err := closeSpans(ctx, q, run, step, at); err != nil {
		return err
	}
	return openSpan(ctx, q, run, step, attempt, kind, at)
}

func setStepStatus(ctx context.Context, q contract.Querier, step contract.StepID, status string) error {
	return mustAffect(q.Exec(ctx, `UPDATE run_steps SET status = ? WHERE id = ?`, status, int64(step)))
}

func setRunStatus(ctx context.Context, q contract.Querier, run contract.RunID, status string) error {
	_, err := q.Exec(ctx, `UPDATE runs SET status = ? WHERE id = ? AND ended_at IS NULL`, status, string(run))
	return err
}

func endAttempt(ctx context.Context, q contract.Querier, step contract.StepID, attempt int, status, errMsg string, usage json.RawMessage, at time.Time) error {
	if err := mustAffect(q.Exec(ctx, `UPDATE step_attempts SET status = ?, error = ?, usage = ?, ended_at = ? WHERE step = ? AND attempt = ?`,
		status, nullStr(errMsg), nullRaw(usage), ts(at), int64(step), attempt)); err != nil {
		return fmt.Errorf("store: step %d attempt %d: %w", step, attempt, err)
	}
	return nil
}

func endStep(ctx context.Context, q contract.Querier, step contract.StepID, status string, output json.RawMessage, errMsg string, at time.Time) error {
	return mustAffect(q.Exec(ctx, `UPDATE run_steps SET status = ?, output = ?, error = ?, next_try_at = NULL, ended_at = ? WHERE id = ?`,
		status, nullRaw(output), nullStr(errMsg), ts(at), int64(step)))
}

func openInboxItem(ctx context.Context, q contract.Querier, run contract.RunID, step contract.StepID, attempt int, kind, title string, body json.RawMessage, at time.Time) (contract.InboxID, error) {
	if _, err := q.Exec(ctx, `INSERT INTO inbox_items (run_id, step, attempt, kind, title, body, status, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		string(run), nullInt(int64(step)), nullInt(int64(attempt)), kind, title, string(orEmptyObject(body)), contract.InboxOpen, ts(at)); err != nil {
		return 0, fmt.Errorf("store: inbox item: %w", err)
	}
	var id int64
	if err := q.QueryRow(ctx, `SELECT last_insert_rowid()`).Scan(&id); err != nil {
		return 0, err
	}
	return contract.InboxID(id), nil
}

// mustAffect turns "no row changed" into contract.ErrNotFound.
func mustAffect(n int64, err error) error {
	if err != nil {
		return err
	}
	if n == 0 {
		return contract.ErrNotFound
	}
	return nil
}

// isNoRows recognizes "no row" from database/sql and from adapters, such as
// DBOS's, that report it with their own error carrying the same message.
func isNoRows(err error) bool {
	return err != nil && (errors.Is(err, sql.ErrNoRows) || err.Error() == sql.ErrNoRows.Error() || err.Error() == "no rows in result set")
}

func nullInt(v int64) any {
	if v == 0 {
		return nil
	}
	return v
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullRaw(r json.RawMessage) any {
	if len(r) == 0 {
		return nil
	}
	return string(r)
}

func rawOrNil(r json.RawMessage) any {
	if len(r) == 0 {
		return nil
	}
	return r
}

func orEmptyObject(r json.RawMessage) json.RawMessage {
	if len(r) == 0 {
		return json.RawMessage("{}")
	}
	return r
}

func orEmptyMap(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}
