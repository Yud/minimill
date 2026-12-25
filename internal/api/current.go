package api

import (
	"context"

	"github.com/Yud/minimill/internal/contracts/store"
)

// addCurrentSteps sets CurrentStep on the runs still going: running, or
// waiting for you. Home shows it, and loads again on each step event.
func (s *Server) addCurrentSteps(ctx context.Context, runs []runJSON) error {
	for i := range runs {
		r := &runs[i]
		if r.Status != store.RunRunning && r.Status != store.RunWaiting {
			continue
		}
		steps, err := s.o.Read.Steps(ctx, store.RunID(r.ID))
		if err != nil {
			return err
		}
		r.CurrentStep = currentStep(steps)
	}
	return nil
}

// currentStep is the step a run is on: of its open steps, the one that
// started last. A child workflow's step starts after its parent, so this
// is the innermost one.
func currentStep(steps []store.Step) string {
	var cur *store.Step
	for i := range steps {
		st := &steps[i]
		switch st.Status {
		case store.StepRunning, store.StepQueued, store.StepRetrying, store.StepWaiting:
		default:
			continue
		}
		if cur == nil || !st.StartedAt.Before(cur.StartedAt) {
			cur = st
		}
	}
	if cur == nil {
		return ""
	}
	return cur.StepID
}
