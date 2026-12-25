package api

import (
	"testing"
	"time"

	"github.com/Yud/minimill/internal/contracts/store"
)

func TestCurrentStepIsTheLastOpenStep(t *testing.T) {
	at := func(s int) time.Time { return time.Unix(int64(s), 0) }
	steps := []store.Step{
		{ID: 1, StepID: "fetch", Status: store.StepSucceeded, StartedAt: at(1)},
		{ID: 2, StepID: "children", Status: store.StepRunning, StartedAt: at(2)},
		{ID: 3, Parent: 2, StepID: "implement", Status: store.StepRunning, StartedAt: at(3)},
		{ID: 4, StepID: "old", Status: store.StepSuperseded, StartedAt: at(4)},
	}
	if got := currentStep(steps); got != "implement" {
		t.Errorf("current = %q, want implement", got)
	}
	if got := currentStep(steps[:1]); got != "" {
		t.Errorf("current = %q, want none", got)
	}
}
