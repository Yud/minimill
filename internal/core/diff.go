package core

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
)

// Diff implements contracts/core.Core. A step's changes run from the
// commit it started at (its Head) to the Head of the next step that isn't
// inside it; for the last one, to the workspace as it is now.
func (c *Core) Diff(ctx context.Context, run string, step int64) (corec.Diff, error) {
	rows, err := c.o.Store.ReadModel().Steps(ctx, store.RunID(run))
	if err != nil {
		return corec.Diff{}, err
	}
	ws, ok, err := workspaceOf(rows)
	if err != nil {
		return corec.Diff{}, err
	}
	if !ok {
		return corec.Diff{}, fmt.Errorf("run %s has no workspace: %w", run, store.ErrNotFound)
	}
	if _, err := os.Stat(ws.Path); errors.Is(err, fs.ErrNotExist) {
		return corec.Diff{}, fmt.Errorf("run %s: its workspace was deleted: %w", run, store.ErrNotFound)
	}
	if step == 0 {
		d := corec.Diff{From: ws.Head}
		if d.Patch, err = c.o.Workspaces.Diff(ctx, ws, ws.Head, ""); err != nil {
			return corec.Diff{}, fmt.Errorf("core: diff of run %s: %w", run, err)
		}
		return d, nil
	}
	at := -1
	for i, s := range rows {
		if int64(s.ID) == step {
			at = i
		}
	}
	if at < 0 {
		return corec.Diff{}, fmt.Errorf("step %d of run %s: %w", step, run, store.ErrNotFound)
	}
	s := rows[at]
	if s.Head == "" {
		return corec.Diff{}, fmt.Errorf("%w: step %s started before the workspace existed", corec.ErrInvalid, s.StepID)
	}
	// Rows are in the order steps started, so a step's children follow it.
	inside := map[store.StepID]bool{s.ID: true}
	to := ""
	for _, r := range rows[at+1:] {
		if inside[r.Parent] {
			inside[r.ID] = true
			continue
		}
		// A replaced step's diff ends where the step after it started on
		// that same, earlier path; a current one's skips replaced rows.
		if r.Head == "" || (r.Status == store.StepSuperseded) != (s.Status == store.StepSuperseded) {
			continue
		}
		to = r.Head
		break
	}
	d := corec.Diff{From: s.Head, To: to}
	if to == s.Head {
		return d, nil
	}
	if d.Patch, err = c.o.Workspaces.Diff(ctx, ws, s.Head, to); err != nil {
		return corec.Diff{}, fmt.Errorf("core: diff of step %s: %w", s.StepID, err)
	}
	return d, nil
}
