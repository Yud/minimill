package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	contract "github.com/Yud/minimill/internal/contracts/store"
)

// SaveEvent implements contract.TriggerWriter.
func (s *Store) SaveEvent(ctx context.Context, q contract.Querier, e contract.ConnectorEvent) (bool, error) {
	if e.Scope == "" || e.ID == "" || e.Type == "" {
		return false, errors.New("store: SaveEvent needs Scope, ID and Type")
	}
	links, err := json.Marshal(orEmptyList(e.Links))
	if err != nil {
		return false, err
	}
	watches, err := json.Marshal(orEmptyList(e.Watches))
	if err != nil {
		return false, err
	}
	n, err := q.Exec(ctx, `INSERT INTO connector_events (scope, id, type, resource, occurred_at, links, payload, received_at, watches)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (scope, id) DO NOTHING`,
		e.Scope, e.ID, e.Type, e.Resource, nullTS(e.OccurredAt), string(links), string(orEmptyObject(e.Payload)), ts(e.ReceivedAt), string(watches))
	if err != nil {
		return false, fmt.Errorf("store: save event %s: %w", e.ID, err)
	}
	return n > 0, nil
}

// SaveCursor implements contract.TriggerWriter.
func (s *Store) SaveCursor(ctx context.Context, q contract.Querier, scope, watch string, cursor json.RawMessage, at time.Time) error {
	if len(cursor) == 0 {
		cursor = json.RawMessage("null")
	}
	_, err := q.Exec(ctx, `INSERT INTO cursors (scope, watch, cursor, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (scope, watch) DO UPDATE SET cursor = excluded.cursor, updated_at = excluded.updated_at`,
		scope, watch, string(cursor), ts(at))
	return err
}

// EnsureWorkItem implements contract.TriggerWriter.
func (s *Store) EnsureWorkItem(ctx context.Context, q contract.Querier, w contract.WorkItem, create bool) (contract.WorkItem, error) {
	if w.Key == "" {
		return w, errors.New("store: a work item needs a key")
	}
	got, err := scanWorkItem(q.QueryRow(ctx, `SELECT `+workItemColumns+` FROM work_items WHERE key = ?`, w.Key))
	switch {
	case err == nil:
		return got, nil
	case !isNoRows(err):
		return got, err
	case !create:
		return got, fmt.Errorf("work item %s: %w", w.Key, contract.ErrNotFound)
	}
	if w.Status == "" {
		w.Status = contract.WorkItemOpen
	}
	links, err := json.Marshal(orEmptyList(w.Links))
	if err != nil {
		return w, err
	}
	// Its first links are linked when it's made.
	if w.LinkedAt == nil {
		w.LinkedAt = map[string]time.Time{}
	}
	for _, l := range w.Links {
		if _, ok := w.LinkedAt[l]; !ok {
			w.LinkedAt[l] = w.CreatedAt
		}
	}
	linkedAt, err := marshalLinkedAt(w.LinkedAt)
	if err != nil {
		return w, err
	}
	if _, err := q.Exec(ctx, `INSERT INTO work_items (key, project, source, links, linked_at, status, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		w.Key, w.Project, w.Source, string(links), linkedAt, w.Status, ts(w.CreatedAt)); err != nil {
		return w, fmt.Errorf("store: create work item %s: %w", w.Key, err)
	}
	return w, nil
}

// LinkWorkItem implements contract.TriggerWriter.
func (s *Store) LinkWorkItem(ctx context.Context, q contract.Querier, key string, links []string, at time.Time) error {
	w, err := scanWorkItem(q.QueryRow(ctx, `SELECT `+workItemColumns+` FROM work_items WHERE key = ?`, key))
	if isNoRows(err) {
		return fmt.Errorf("work item %s: %w", key, contract.ErrNotFound)
	}
	if err != nil {
		return err
	}
	all := w.Links
	if w.LinkedAt == nil {
		w.LinkedAt = map[string]time.Time{}
	}
	for _, l := range links {
		if l != "" && !slices.Contains(all, l) {
			all = append(all, l)
			w.LinkedAt[l] = at
		}
	}
	if len(all) == len(w.Links) {
		return nil
	}
	b, err := json.Marshal(all)
	if err != nil {
		return err
	}
	linkedAt, err := marshalLinkedAt(w.LinkedAt)
	if err != nil {
		return err
	}
	_, err = q.Exec(ctx, `UPDATE work_items SET links = ?, linked_at = ? WHERE key = ?`, string(b), linkedAt, key)
	return err
}

// marshalLinkedAt writes when links were added, as linked_at keeps it.
func marshalLinkedAt(m map[string]time.Time) (string, error) {
	out := make(map[string]string, len(m))
	for l, t := range m {
		out[l] = ts(t)
	}
	b, err := json.Marshal(out)
	return string(b), err
}

// CloseWorkItem implements contract.TriggerWriter.
func (s *Store) CloseWorkItem(ctx context.Context, q contract.Querier, key string, at time.Time) error {
	_, err := q.Exec(ctx, `UPDATE work_items SET status = ?, closed_at = ? WHERE key = ? AND status = ?`,
		contract.WorkItemClosed, ts(at), key, contract.WorkItemOpen)
	return err
}

// SetWorkItemBranch implements contract.TriggerWriter.
func (s *Store) SetWorkItemBranch(ctx context.Context, q contract.Querier, key, branch string) error {
	_, err := q.Exec(ctx, `UPDATE work_items SET branch = ? WHERE key = ?`, branch, key)
	return err
}

// SetRunWorkItem implements contract.TriggerWriter.
func (s *Store) SetRunWorkItem(ctx context.Context, q contract.Querier, run contract.RunID, key string) error {
	_, err := q.Exec(ctx, `UPDATE runs SET work_item = ? WHERE id = ? AND coalesce(work_item, '') = ''`, key, string(run))
	return err
}

// SetWorkItemOwner implements contract.TriggerWriter.
func (s *Store) SetWorkItemOwner(ctx context.Context, q contract.Querier, key string, run contract.RunID) error {
	_, err := q.Exec(ctx, `UPDATE work_items SET owner_run = ? WHERE key = ? AND owner_run = ''`, string(run), key)
	return err
}

// RecordDecision implements contract.TriggerWriter.
func (s *Store) RecordDecision(ctx context.Context, q contract.Querier, d contract.Decision) error {
	if d.Trigger == "" || d.Scope == "" || d.EventID == "" {
		return errors.New("store: a decision needs Trigger, Scope and EventID")
	}
	if d.Outcome != contract.DecisionStarted && d.Outcome != contract.DecisionSkipped && d.Outcome != contract.DecisionDelivered {
		return fmt.Errorf("store: unknown decision outcome %q", d.Outcome)
	}
	checks := string(d.Checks)
	if checks == "" || checks == "null" {
		checks = "[]"
	} else if !json.Valid(d.Checks) {
		return errors.New("store: a decision's checks aren't JSON")
	}
	_, err := q.Exec(ctx, `INSERT INTO trigger_decisions (trigger_id, scope, event_id, outcome, reason, run_id, work_item, decided_at, checks)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (trigger_id, scope, event_id) DO NOTHING`,
		d.Trigger, d.Scope, d.EventID, d.Outcome, d.Reason, nullStr(string(d.Run)), nullStr(d.WorkItem), ts(d.DecidedAt), checks)
	return err
}

// Cursor implements contract.ReadModel.
func (m *readModel) Cursor(ctx context.Context, scope, watch string) (json.RawMessage, error) {
	var c string
	err := m.db.QueryRowContext(ctx, `SELECT cursor FROM cursors WHERE scope = ? AND watch = ?`, scope, watch).Scan(&c)
	if isNoRows(err) || c == "null" {
		return nil, nil
	}
	return json.RawMessage(c), err
}

const connectorEventColumns = `scope, id, type, resource, occurred_at, links, payload, received_at, watches`

func scanConnectorEvent(r interface{ Scan(...any) error }) (contract.ConnectorEvent, error) {
	var e contract.ConnectorEvent
	var links, payload, watches string
	var occurred, received sql.NullString
	if err := r.Scan(&e.Scope, &e.ID, &e.Type, &e.Resource, &occurred, &links, &payload, &received, &watches); err != nil {
		return e, err
	}
	e.OccurredAt, e.ReceivedAt, e.Payload = parseTS(occurred), parseTS(received), json.RawMessage(payload)
	if err := json.Unmarshal([]byte(watches), &e.Watches); err != nil {
		return e, err
	}
	return e, json.Unmarshal([]byte(links), &e.Links)
}

// ConnectorEvent implements contract.ReadModel.
func (m *readModel) ConnectorEvent(ctx context.Context, scope, id string) (contract.ConnectorEvent, error) {
	e, err := scanConnectorEvent(m.db.QueryRowContext(ctx, `SELECT `+connectorEventColumns+` FROM connector_events WHERE scope = ? AND id = ?`, scope, id))
	if isNoRows(err) {
		return e, fmt.Errorf("event %s: %w", id, contract.ErrNotFound)
	}
	return e, err
}

func connectorEventWhere(f contract.ConnectorEventFilter) (string, []any) {
	var where []string
	var args []any
	for _, c := range []struct{ col, val string }{{"scope", f.Scope}, {"type", f.Type}} {
		if c.val != "" {
			where = append(where, c.col+" = ?")
			args = append(args, c.val)
		}
	}
	if f.Connector != "" {
		where = append(where, "scope LIKE ? ESCAPE '\\'")
		args = append(args, likeEscape(f.Connector)+"@%")
	}
	if !f.Since.IsZero() {
		where = append(where, "received_at >= ?")
		args = append(args, ts(f.Since))
	}
	if len(where) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(where, " AND "), args
}

// ConnectorEvents implements contract.ReadModel.
func (m *readModel) ConnectorEvents(ctx context.Context, f contract.ConnectorEventFilter) ([]contract.ConnectorEvent, error) {
	where, args := connectorEventWhere(f)
	query := `SELECT ` + connectorEventColumns + ` FROM connector_events` + where + ` ORDER BY received_at DESC, id, scope`
	if f.Limit > 0 {
		query += ` LIMIT ? OFFSET ?`
		args = append(args, f.Limit, f.Offset)
	}
	return queryAll(ctx, m.db, query, args, scanConnectorEvent)
}

// CountConnectorEvents counts matching events before paging.
func (m *readModel) CountConnectorEvents(ctx context.Context, f contract.ConnectorEventFilter) (int, error) {
	where, args := connectorEventWhere(f)
	var total int
	err := m.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM connector_events`+where, args...).Scan(&total)
	return total, err
}

const decisionColumns = `trigger_id, scope, event_id, outcome, reason, coalesce(run_id, ''), coalesce(work_item, ''), decided_at, checks`

func scanDecision(r interface{ Scan(...any) error }) (contract.Decision, error) {
	var d contract.Decision
	var run, checks string
	var at sql.NullString
	err := r.Scan(&d.Trigger, &d.Scope, &d.EventID, &d.Outcome, &d.Reason, &run, &d.WorkItem, &at, &checks)
	d.Run, d.DecidedAt = contract.RunID(run), parseTS(at)
	if checks != "" && checks != "[]" {
		d.Checks = json.RawMessage(checks)
	}
	return d, err
}

// Decisions implements contract.ReadModel.
func (m *readModel) Decisions(ctx context.Context, scope, eventID string) ([]contract.Decision, error) {
	return queryAll(ctx, m.db, `SELECT `+decisionColumns+`
		FROM trigger_decisions WHERE scope = ? AND event_id = ? ORDER BY decided_at, trigger_id`, []any{scope, eventID}, scanDecision)
}

// TriggerDecisions implements contract.ReadModel.
func (m *readModel) TriggerDecisions(ctx context.Context, trigger string, limit int) ([]contract.Decision, error) {
	if limit <= 0 {
		limit = 20
	}
	return queryAll(ctx, m.db, `SELECT `+decisionColumns+`
		FROM trigger_decisions WHERE trigger_id = ? ORDER BY decided_at DESC, event_id LIMIT ?`, []any{trigger, limit}, scanDecision)
}

// RunDecision implements contract.ReadModel.
func (m *readModel) RunDecision(ctx context.Context, run contract.RunID) (contract.Decision, error) {
	ds, err := queryAll(ctx, m.db, `SELECT `+decisionColumns+`
		FROM trigger_decisions WHERE run_id = ? AND outcome = ? ORDER BY decided_at LIMIT 1`, []any{string(run), contract.DecisionStarted}, scanDecision)
	if err != nil {
		return contract.Decision{}, err
	}
	if len(ds) == 0 {
		return contract.Decision{}, fmt.Errorf("no trigger started run %s: %w", run, contract.ErrNotFound)
	}
	return ds[0], nil
}

const workItemColumns = `key, project, source, links, linked_at, branch, owner_run, status, created_at, closed_at`

func scanWorkItem(r interface{ Scan(...any) error }) (contract.WorkItem, error) {
	var w contract.WorkItem
	var links, linkedAt, owner string
	var created, closed sql.NullString
	if err := r.Scan(&w.Key, &w.Project, &w.Source, &links, &linkedAt, &w.Branch, &owner, &w.Status, &created, &closed); err != nil {
		return w, err
	}
	w.CreatedAt, w.ClosedAt, w.OwnerRun = parseTS(created), parseTS(closed), contract.RunID(owner)
	if err := json.Unmarshal([]byte(links), &w.Links); err != nil {
		return w, err
	}
	var at map[string]string
	if err := json.Unmarshal([]byte(linkedAt), &at); err != nil {
		return w, err
	}
	w.LinkedAt = make(map[string]time.Time, len(at))
	for l, t := range at {
		w.LinkedAt[l] = parseTS(sql.NullString{String: t, Valid: true})
	}
	return w, nil
}

// WorkItems implements contract.ReadModel.
func (m *readModel) WorkItems(ctx context.Context, f contract.WorkItemFilter) ([]contract.WorkItem, error) {
	q := `SELECT ` + workItemColumns + ` FROM work_items WHERE 1 = 1`
	var args []any
	if f.Project != "" {
		q += ` AND project = ?`
		args = append(args, f.Project)
	}
	if f.Status != "" {
		q += ` AND status = ?`
		args = append(args, f.Status)
	}
	if f.Link != "" {
		q += ` AND EXISTS (SELECT 1 FROM json_each(work_items.links) WHERE json_each.value = ?)`
		args = append(args, f.Link)
	}
	return queryAll(ctx, m.db, q+` ORDER BY created_at, key`, args, scanWorkItem)
}

// RouteWaits implements contract.ReadModel.
func (m *readModel) RouteWaits(ctx context.Context) ([]contract.RouteWait, error) {
	return queryAll(ctx, m.db, `SELECT run_id, step_id, project, work_item, events, started_at, agent, links, reason, conditions, run_values FROM route_waits
		WHERE ended_at IS NULL ORDER BY started_at, run_id`, nil, func(r interface{ Scan(...any) error }) (contract.RouteWait, error) {
		var w contract.RouteWait
		var run, events, links, conds, values string
		var step int64
		var started sql.NullString
		if err := r.Scan(&run, &step, &w.Project, &w.WorkItem, &events, &started, &w.Agent, &links, &w.Reason, &conds, &values); err != nil {
			return w, err
		}
		w.Run, w.Step, w.StartedAt = contract.RunID(run), contract.StepID(step), parseTS(started)
		if err := json.Unmarshal([]byte(links), &w.Links); err != nil {
			return w, err
		}
		if err := json.Unmarshal([]byte(conds), &w.Conditions); err != nil {
			return w, err
		}
		if err := json.Unmarshal([]byte(values), &w.RunValues); err != nil {
			return w, err
		}
		return w, json.Unmarshal([]byte(events), &w.Events)
	})
}

// WorkItem implements contract.ReadModel.
func (m *readModel) WorkItem(ctx context.Context, key string) (contract.WorkItem, error) {
	w, err := scanWorkItem(m.db.QueryRowContext(ctx, `SELECT `+workItemColumns+` FROM work_items WHERE key = ?`, key))
	if isNoRows(err) {
		return w, fmt.Errorf("work item %s: %w", key, contract.ErrNotFound)
	}
	return w, err
}

func orEmptyList(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

// likeEscape escapes LIKE's wildcards, with \ as the escape.
func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// SaveWorkflowHealth implements contract.Store.
func (s *Store) SaveWorkflowHealth(ctx context.Context, q contract.Querier, h contract.WorkflowHealth, at time.Time) error {
	if h.Project == "" || h.ID == "" {
		return errors.New("store: workflow health needs a project and a workflow id")
	}
	var noticeAt any
	if h.Notice != "" {
		if h.NoticeAt.IsZero() {
			h.NoticeAt = at
		}
		noticeAt = ts(h.NoticeAt)
	}
	_, err := q.Exec(ctx, `INSERT INTO workflow_health (project, workflow, name, hash, loaded, notice, notice_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (project, workflow) DO UPDATE SET name = excluded.name, hash = excluded.hash,
			loaded = excluded.loaded, notice = excluded.notice, notice_at = excluded.notice_at`,
		h.Project, h.ID, h.Name, h.Hash, h.Loaded, h.Notice, noticeAt)
	return err
}

// WorkflowHealth implements contract.ReadModel.
func (m *readModel) WorkflowHealth(ctx context.Context) ([]contract.WorkflowHealth, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT project, workflow, name, hash, loaded, notice, notice_at FROM workflow_health ORDER BY project, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []contract.WorkflowHealth
	for rows.Next() {
		var h contract.WorkflowHealth
		var at sql.NullString
		if err := rows.Scan(&h.Project, &h.ID, &h.Name, &h.Hash, &h.Loaded, &h.Notice, &at); err != nil {
			return nil, err
		}
		h.NoticeAt = parseTS(at)
		out = append(out, h)
	}
	return out, rows.Err()
}
