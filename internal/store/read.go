package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	contract "github.com/Yud/minimill/internal/contracts/store"
	"github.com/Yud/minimill/internal/lib/usage"
)

// readModel implements contract.ReadModel with plain queries.
type readModel struct{ db *sql.DB }

const runColumns = `id, project, workflow, status, coalesce(outcome, ''), coalesce(failed_step, 0), coalesce(error, ''), inputs, coalesce(work_item, ''), coalesce(trigger_id, ''), created_at, started_at, ended_at`

func scanRun(r interface{ Scan(...any) error }) (contract.Run, error) {
	var run contract.Run
	var id, inputs string
	var failed int64
	var created, started, ended sql.NullString
	if err := r.Scan(&id, &run.Project, &run.Workflow, &run.Status, &run.Outcome, &failed, &run.Error, &inputs, &run.WorkItem, &run.Trigger, &created, &started, &ended); err != nil {
		return run, err
	}
	run.ID, run.FailedStep, run.Inputs = contract.RunID(id), contract.StepID(failed), json.RawMessage(inputs)
	run.CreatedAt, run.StartedAt, run.EndedAt = parseTS(created), parseTS(started), parseTS(ended)
	return run, nil
}

func (m *readModel) Run(ctx context.Context, id contract.RunID) (contract.Run, error) {
	run, err := scanRun(m.db.QueryRowContext(ctx, `SELECT `+runColumns+` FROM runs WHERE id = ?`, string(id)))
	if isNoRows(err) {
		return run, fmt.Errorf("run %s: %w", id, contract.ErrNotFound)
	}
	return run, err
}

func (m *readModel) WorkflowRunCounts(ctx context.Context, project string) (map[string]int, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT workflow, runs FROM workflow_run_counts WHERE project = ?`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var workflow string
		var count int
		if err := rows.Scan(&workflow, &count); err != nil {
			return nil, err
		}
		counts[workflow] = count
	}
	return counts, rows.Err()
}

func (m *readModel) Runs(ctx context.Context, f contract.RunFilter) ([]contract.Run, error) {
	var where []string
	var args []any
	for _, c := range []struct{ col, val string }{{"project", f.Project}, {"workflow", f.Workflow}, {"status", f.Status}, {"work_item", f.WorkItem}} {
		if c.val != "" {
			where = append(where, c.col+" = ?")
			args = append(args, c.val)
		}
	}
	query := `SELECT ` + runColumns + ` FROM runs`
	if len(where) > 0 {
		query += ` WHERE ` + strings.Join(where, " AND ")
	}
	query += ` ORDER BY created_at DESC, id`
	if f.Limit > 0 {
		query += ` LIMIT ?`
		args = append(args, f.Limit)
	}
	return queryAll(ctx, m.db, query, args, scanRun)
}

func (m *readModel) Definition(ctx context.Context, id contract.RunID) (contract.Definition, error) {
	var def, versions string
	err := m.db.QueryRowContext(ctx, `SELECT definition, versions FROM run_definitions WHERE run_id = ?`, string(id)).Scan(&def, &versions)
	if isNoRows(err) {
		return contract.Definition{}, fmt.Errorf("run %s: %w", id, contract.ErrNotFound)
	}
	if err != nil {
		return contract.Definition{}, err
	}
	d := contract.Definition{Definition: json.RawMessage(def)}
	if err := json.Unmarshal([]byte(versions), &d.Versions); err != nil {
		return d, err
	}
	return d, nil
}

func (m *readModel) SkippedWaits(ctx context.Context, id contract.RunID) ([]contract.SkippedWait, error) {
	return queryAll(ctx, m.db, `SELECT step, data FROM run_events WHERE run_id = ? AND type = 'wait.skipped' ORDER BY seq`, []any{string(id)}, func(r interface{ Scan(...any) error }) (contract.SkippedWait, error) {
		var w contract.SkippedWait
		var data string
		if err := r.Scan(&w.Step, &data); err != nil {
			return w, err
		}
		err := json.Unmarshal([]byte(data), &w)
		return w, err
	})
}

func (m *readModel) Steps(ctx context.Context, id contract.RunID) ([]contract.Step, error) {
	skipped, err := m.SkippedWaits(ctx, id)
	if err != nil {
		return nil, err
	}
	return queryAll(ctx, m.db, `SELECT id, coalesce(parent_id, 0), coalesce(round, 0), workflow, step_id, kind, status, attempts,
		next_try_at, coalesce(output, ''), coalesce(error, ''), started_at, ended_at, coalesce(head, ''),
		coalesce(action, ''), coalesce(served_by, '')
		FROM run_steps WHERE run_id = ? ORDER BY id`, []any{string(id)},
		func(r interface{ Scan(...any) error }) (contract.Step, error) {
			var s contract.Step
			var id, parent int64
			var output string
			var next, started, ended sql.NullString
			err := r.Scan(&id, &parent, &s.Round, &s.Workflow, &s.StepID, &s.Kind, &s.Status, &s.Attempts, &next, &output, &s.Error, &started, &ended, &s.Head,
				&s.Action, &s.ServedBy)
			s.ID, s.Parent, s.Output = contract.StepID(id), contract.StepID(parent), rawOrEmpty(output)
			s.NextTryAt, s.StartedAt, s.EndedAt = parseTS(next), parseTS(started), parseTS(ended)
			for _, w := range skipped {
				if w.Step == s.ID {
					s.SkippedWaits = append(s.SkippedWaits, w.Reason)
				}
			}
			return s, err
		})
}

func (m *readModel) Attempts(ctx context.Context, step contract.StepID) ([]contract.Attempt, error) {
	return queryAll(ctx, m.db, `SELECT step, attempt, status, coalesce(error, ''), coalesce(usage, ''), started_at, ended_at, coalesce(head, '')
		FROM step_attempts WHERE step = ? ORDER BY attempt`, []any{int64(step)},
		func(r interface{ Scan(...any) error }) (contract.Attempt, error) {
			var a contract.Attempt
			var step int64
			var usage string
			var started, ended sql.NullString
			err := r.Scan(&step, &a.Attempt, &a.Status, &a.Error, &usage, &started, &ended, &a.Commit)
			a.Step, a.Usage, a.StartedAt, a.EndedAt = contract.StepID(step), rawOrEmpty(usage), parseTS(started), parseTS(ended)
			return a, err
		})
}

func (m *readModel) Usage(ctx context.Context, id contract.RunID) (json.RawMessage, error) {
	all, err := queryAll(ctx, m.db, `SELECT a.usage FROM step_attempts a JOIN run_steps s ON s.id = a.step
		WHERE s.run_id = ? AND a.usage IS NOT NULL ORDER BY a.step, a.attempt`, []any{string(id)},
		func(r interface{ Scan(...any) error }) (string, error) {
			var u string
			return u, r.Scan(&u)
		})
	var sum json.RawMessage
	for _, u := range all {
		sum = usage.Add(sum, json.RawMessage(u))
	}
	return sum, err
}

func (m *readModel) Spans(ctx context.Context, id contract.RunID) ([]contract.Span, error) {
	return queryAll(ctx, m.db, `SELECT coalesce(step, 0), coalesce(attempt, 0), kind, started_at, ended_at
		FROM step_spans WHERE run_id = ? ORDER BY started_at, id`, []any{string(id)},
		func(r interface{ Scan(...any) error }) (contract.Span, error) {
			var s contract.Span
			var step int64
			var started, ended sql.NullString
			err := r.Scan(&step, &s.Attempt, &s.Kind, &started, &ended)
			s.Step, s.StartedAt, s.EndedAt = contract.StepID(step), parseTS(started), parseTS(ended)
			return s, err
		})
}

const eventColumns = `id, run_id, seq, at, type, coalesce(step, 0), coalesce(attempt, 0), data`

func scanEvent(r interface{ Scan(...any) error }) (contract.Event, error) {
	var e contract.Event
	var run, data string
	var step int64
	var at sql.NullString
	err := r.Scan(&e.ID, &run, &e.Seq, &at, &e.Type, &step, &e.Attempt, &data)
	e.Run, e.Step, e.At, e.Data = contract.RunID(run), contract.StepID(step), parseTS(at), json.RawMessage(data)
	return e, err
}

func (m *readModel) Events(ctx context.Context, id contract.RunID) ([]contract.Event, error) {
	return queryAll(ctx, m.db, `SELECT `+eventColumns+` FROM run_events WHERE run_id = ? ORDER BY seq`, []any{string(id)}, scanEvent)
}

func (m *readModel) StepEvents(ctx context.Context, step contract.StepID) ([]contract.Event, error) {
	return queryAll(ctx, m.db, `SELECT `+eventColumns+` FROM run_events WHERE step = ? ORDER BY seq`, []any{int64(step)}, scanEvent)
}

func (m *readModel) Since(ctx context.Context, afterID int64, limit int) ([]contract.Event, error) {
	if limit <= 0 {
		limit = 1000
	}
	return queryAll(ctx, m.db, `SELECT `+eventColumns+` FROM run_events WHERE id > ? ORDER BY id LIMIT ?`, []any{afterID, limit}, scanEvent)
}

func (m *readModel) LastEventID(ctx context.Context) (int64, error) {
	var id int64
	err := m.db.QueryRowContext(ctx, `SELECT coalesce(max(id), 0) FROM run_events`).Scan(&id)
	return id, err
}

func (m *readModel) Inbox(ctx context.Context, f contract.InboxFilter) ([]contract.InboxItem, error) {
	var where []string
	var args []any
	if f.Run != "" {
		where, args = append(where, "run_id = ?"), append(args, string(f.Run))
	}
	if f.Status != "" {
		where, args = append(where, "status = ?"), append(args, f.Status)
	}
	query := `SELECT id, run_id, coalesce(step, 0), coalesce(attempt, 0), kind, title, body, status, coalesce(answer, ''), created_at, answered_at FROM inbox_items`
	if len(where) > 0 {
		query += ` WHERE ` + strings.Join(where, " AND ")
	}
	query += ` ORDER BY created_at, id`
	return queryAll(ctx, m.db, query, args, func(r interface{ Scan(...any) error }) (contract.InboxItem, error) {
		var it contract.InboxItem
		var id, step int64
		var run, body, answer string
		var created, answered sql.NullString
		err := r.Scan(&id, &run, &step, &it.Attempt, &it.Kind, &it.Title, &body, &it.Status, &answer, &created, &answered)
		it.ID, it.Run, it.Step, it.Body, it.Answer = contract.InboxID(id), contract.RunID(run), contract.StepID(step), json.RawMessage(body), rawOrEmpty(answer)
		it.CreatedAt, it.AnsweredAt = parseTS(created), parseTS(answered)
		return it, err
	})
}

func (m *readModel) Markers(ctx context.Context) ([]contract.Marker, error) {
	return queryAll(ctx, m.db, `SELECT s.run_id, m.step, m.attempt, m.started_at, m.stopped
		FROM step_markers m JOIN run_steps s ON s.id = m.step ORDER BY m.started_at`, nil,
		func(r interface{ Scan(...any) error }) (contract.Marker, error) {
			var mk contract.Marker
			var run string
			var step int64
			var started sql.NullString
			err := r.Scan(&run, &step, &mk.Attempt, &started, &mk.Stopped)
			mk.Run, mk.Step, mk.StartedAt = contract.RunID(run), contract.StepID(step), parseTS(started)
			return mk, err
		})
}

func queryAll[T any](ctx context.Context, db *sql.DB, query string, args []any, scan func(interface{ Scan(...any) error }) (T, error)) ([]T, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func rawOrEmpty(s string) json.RawMessage {
	if s == "" {
		return nil
	}
	return json.RawMessage(s)
}
