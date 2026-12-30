package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
	"github.com/Yud/minimill/internal/contracts/workspace"
)

// RetryFrom implements contracts/core.Core: the Store supersedes the step and everything after it, then DBOS
// rewinds the run's workflow to that step's first DBOS step, under the same
// id, so the rerun belongs to the same run.
func (c *Core) RetryFrom(ctx context.Context, run string, step int64) error {
	rm := c.o.Store.ReadModel()
	r, err := rm.Run(ctx, store.RunID(run))
	if err != nil {
		return err
	}
	rows, err := rm.Steps(ctx, store.RunID(run))
	if err != nil {
		return err
	}
	name, err := dbosName(rows, store.StepID(step))
	if err != nil {
		return err
	}
	steps, err := dbos.GetWorkflowSteps(c.dbos, run)
	if err != nil {
		return fmt.Errorf("core: run %s: %w", run, err)
	}
	at := -1
	for _, s := range steps {
		if s.StepName == name+"#1.begin" && (at < 0 || s.StepID < at) {
			at = s.StepID
		}
	}
	if at < 0 {
		return fmt.Errorf("core: run %s: no record of step %d in the engine", run, step)
	}
	if err := c.awaitSettled(ctx, run); err != nil {
		return err
	}
	if err := c.o.Store.Tx(ctx, func(q store.Querier) error {
		return c.o.Store.RetryFrom(ctx, q, store.RunID(run), store.StepID(step), time.Now())
	}); err != nil {
		return err
	}
	// The Store reopened the run; if it can't go on, close it again so it
	// isn't left queued with nothing to run it.
	reclose := func(err error) {
		_ = c.o.Store.Tx(ctx, func(q store.Querier) error {
			return c.o.Store.EndRun(ctx, q, store.RunID(run), store.RunEnd{Status: r.Status, FailedStep: r.FailedStep, Error: "retrying failed: " + err.Error()}, time.Now())
		})
	}
	// The run is reopened but not running yet: the workspace goes back to
	// the commit the step started from.
	if err := c.resetFor(ctx, rows, store.StepID(step)); err != nil {
		reclose(err)
		return fmt.Errorf("core: run %s: %w", run, err)
	}
	if _, err := dbos.RewindWorkflow[string](c.dbos, run,
		dbos.WithRewindStartStep(uint(at)),
		dbos.WithRewindQueue(queueName),
		dbos.WithRewindQueuePartitionKey(partitionKey(r.Project, r.WorkItem, run)),
		dbos.WithRewindApplicationVersion(appVersion)); err != nil {
		reclose(err)
		return fmt.Errorf("core: rewinding run %s: %w", run, err)
	}
	return nil
}

// awaitSettled waits until the engine has finished the run's workflow. The
// Store marks a run ended from inside the workflow, a moment before the
// engine records the workflow itself as ended, and the engine only rewinds
// an ended workflow. A cancelled workflow is marked ended at once, so this
// waits for its execution too: it could still change the workspace, or
// record its own end on the reopened run.
func (c *Core) awaitSettled(ctx context.Context, run string) error {
	c.mu.Lock()
	x := c.executing[run]
	c.mu.Unlock()
	if x != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-x.done:
		case <-time.After(10 * time.Second):
			return fmt.Errorf("%w: run %s is still stopping: try again in a moment", corec.ErrInvalid, run)
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		ws, err := dbos.ListWorkflows(c.dbos, dbos.WithFilterWorkflowIDs(run))
		if err != nil {
			return fmt.Errorf("core: run %s: %w", run, err)
		}
		if len(ws) == 0 || (ws[0].Status != dbos.WorkflowStatusPending && ws[0].Status != dbos.WorkflowStatusEnqueued) || time.Now().After(deadline) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// resetFor resets a run's workspace to the commit a step started from: the
// base for a step recorded before there was a workspace (prepare itself).
func (c *Core) resetFor(ctx context.Context, rows []store.Step, step store.StepID) error {
	ws, ok, err := workspaceOf(rows)
	if err != nil || !ok {
		return err // no workspace yet: nothing to reset
	}
	head := ws.Head
	for _, s := range rows {
		if s.ID == step && s.Head != "" {
			head = s.Head
		}
	}
	if err := c.o.Workspaces.Reset(ctx, ws, head); err != nil {
		return fmt.Errorf("resetting the workspace: %w", err)
	}
	return nil
}

// workspaceOf is the workspace a run's prepare step made, if it made one.
func workspaceOf(rows []store.Step) (workspace.Workspace, bool, error) {
	var ws workspace.Workspace
	for _, s := range rows {
		if s.Kind == "prepare" && s.Status == store.StepSucceeded && len(s.Output) > 0 {
			if err := json.Unmarshal(s.Output, &ws); err != nil {
				return ws, false, fmt.Errorf("the run's workspace record: %w", err)
			}
			return ws, ws.Path != "", nil
		}
	}
	return ws, false, nil
}

// DeleteWorkspace implements contracts/core.Core: deletes an ended run's
// workspace.
func (c *Core) DeleteWorkspace(ctx context.Context, run string) error {
	rm := c.o.Store.ReadModel()
	r, err := rm.Run(ctx, store.RunID(run))
	if err != nil {
		return err
	}
	if r.EndedAt.IsZero() {
		return fmt.Errorf("%w: run %s is %s: its workspace can't be deleted while it's active", corec.ErrInvalid, run, r.Status)
	}
	rows, err := rm.Steps(ctx, store.RunID(run))
	if err != nil {
		return err
	}
	ws, ok, err := workspaceOf(rows)
	if err != nil || !ok {
		return err
	}
	return c.o.Workspaces.Release(ctx, ws)
}

// dbosName is the name the engine gave a step's DBOS steps (without the
// "#<attempt>.<part>" suffix), rebuilt from the step tree: a case's step is
// named under its branch ("changed/changed.case1"), a child workflow's
// under its uses step and round ("tests[2]/fix").
func dbosName(rows []store.Step, id store.StepID) (string, error) {
	byID := map[store.StepID]store.Step{}
	for _, s := range rows {
		if s.Status != store.StepSuperseded {
			byID[s.ID] = s
		}
	}
	s, ok := byID[id]
	if !ok {
		return "", fmt.Errorf("step %d: %w (or replaced by a later retry)", id, store.ErrNotFound)
	}
	name := s.StepID
	if s.Kind == routeKind {
		return "", fmt.Errorf("%w: step %d is an event a route step handled; retry from the route step itself, which waits for events again", corec.ErrInvalid, id)
	}
	for s.Parent != 0 {
		p, ok := byID[s.Parent]
		if !ok {
			return "", errors.New("step tree is broken")
		}
		switch p.Kind {
		case routeKind, "route":
			// A route's children ran once per event, and the events were
			// read: the rerun couldn't see them again.
			return "", fmt.Errorf("%w: step %d ran in a child of route step %s; retry from the route step itself, which waits for events again", corec.ErrInvalid, id, routeStepOf(byID, p))
		case "agent":
			// An agent called it as a tool, inside its session.
			return "", fmt.Errorf("%w: step %d is an action agent step %s called; retry from the agent step", corec.ErrInvalid, id, p.StepID)
		case "uses":
			round := s.Round
			if round == 0 {
				round = 1
			}
			name = fmt.Sprintf("%s[%d]/%s", p.StepID, round, name)
		default: // branch
			name = p.StepID + "/" + name
		}
		s = p
	}
	return name, nil
}

// routeStepOf names the route step above a route's row.
func routeStepOf(byID map[store.StepID]store.Step, s store.Step) string {
	for s.Kind != "route" && s.Parent != 0 {
		s = byID[s.Parent]
	}
	return s.StepID
}
