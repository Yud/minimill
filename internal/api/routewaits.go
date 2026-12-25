package api

import (
	"context"

	"github.com/Yud/minimill/internal/contracts/store"
)

// addRouteWaits sets RouteWait on the runs that wait for events and ask
// nothing of you. A run's status is "waiting" both then and when it waits
// for your answer; this tells the two apart.
func (s *Server) addRouteWaits(ctx context.Context, runs []runJSON) error {
	var waits map[string]store.RouteWait
	var asks map[string]bool
	for i := range runs {
		r := &runs[i]
		if r.Status != store.RunWaiting {
			continue
		}
		if waits == nil {
			ws, err := s.o.Read.RouteWaits(ctx)
			if err != nil {
				return err
			}
			items, err := s.o.Read.Inbox(ctx, store.InboxFilter{Status: store.InboxOpen})
			if err != nil {
				return err
			}
			waits, asks = map[string]store.RouteWait{}, map[string]bool{}
			for _, w := range ws {
				waits[string(w.Run)] = w
			}
			for _, it := range items {
				switch it.Kind {
				case store.InboxQuestion, store.InboxDecision, store.InboxInterrupted:
					asks[string(it.Run)] = true
				}
			}
		}
		w, ok := waits[r.ID]
		if !ok || asks[r.ID] {
			continue
		}
		steps, err := s.o.Read.Steps(ctx, store.RunID(r.ID))
		if err != nil {
			return err
		}
		if waitsForEvents(steps, w.Step) {
			r.RouteWait = &routeWaitJSON{Step: int64(w.Step), WorkItem: w.WorkItem, Links: w.Links, Events: w.Events, Reason: w.Reason, Conditions: waitConditions(w.Conditions), Since: when(w.StartedAt)}
		}
	}
	return nil
}

// waitsForEvents says the route step itself is waiting. While a child it
// started runs, or waits for you, the route step is running.
func waitsForEvents(steps []store.Step, route store.StepID) bool {
	for _, st := range steps {
		if st.ID == route {
			return st.Status == store.StepWaiting
		}
	}
	return false
}
