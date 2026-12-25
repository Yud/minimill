package api

import (
	"context"

	"github.com/Yud/minimill/internal/contracts/store"
)

// waitingJSON is the run a queued run waits for. Runs on one work item go
// one at a time, in the order they started, so a queued run on a work item waits for the one holding it.
type waitingJSON struct {
	Run      string `json:"run"`
	Workflow string `json:"workflow"`
	Status   string `json:"status"`
}

// addWaits sets WaitingFor on the queued runs that wait for another run on
// their work item: the one running (or waiting for you) on it, else the
// earliest queued before them. A queued run with nothing ahead of it is
// about to start, and gets none.
func (s *Server) addWaits(ctx context.Context, runs []runJSON) error {
	byItem := map[string][]store.Run{}
	for i := range runs {
		r := &runs[i]
		if r.Status != store.RunQueued || r.WorkItem == "" {
			continue
		}
		others, ok := byItem[r.WorkItem]
		if !ok {
			var err error
			if others, err = s.o.Read.Runs(ctx, store.RunFilter{WorkItem: r.WorkItem}); err != nil {
				return err
			}
			byItem[r.WorkItem] = others
		}
		r.WaitingFor = blocker(*r, others)
	}
	return nil
}

// blocker is the run r waits for among the runs on its work item, newest
// first as the read model lists them.
func blocker(r runJSON, others []store.Run) *waitingJSON {
	var queued *store.Run
	for i := range others {
		o := &others[i]
		if string(o.ID) == r.ID {
			continue
		}
		switch o.Status {
		case store.RunRunning, store.RunWaiting:
			return &waitingJSON{Run: string(o.ID), Workflow: o.Workflow, Status: o.Status}
		case store.RunQueued:
			if r.CreatedAt != nil && o.CreatedAt.Before(*r.CreatedAt) {
				queued = o // the list is newest first: the last one kept is the earliest
			}
		}
	}
	if queued == nil {
		return nil
	}
	return &waitingJSON{Run: string(queued.ID), Workflow: queued.Workflow, Status: queued.Status}
}
