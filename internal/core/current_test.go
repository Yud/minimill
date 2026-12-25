package core_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/contracts/base"
	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
)

// Running a trigger on the tickets that already match.

func TestRunCurrent(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, map[string]string{
		"work/app/.minimill/workflows/pick/workflow.yaml": fmt.Sprintf(echoWorkflow, "pick", "true"),
		"work/app/.minimill/workflows/note/workflow.yaml": fmt.Sprintf(echoWorkflow, "note", "true"),
		".minimill/triggers.yaml": `
- { id: trg_pick, workflow: pick, project: app, on: { event: jira.issue.assigned, if: "'agent-ready' in event.payload.labels" }, inputs: { ticket: "{{ event.payload.url }}" } }
- { id: trg_note, workflow: note, project: app, on: { event: jira.issue.assigned }, inputs: { ticket: x } }
- { id: trg_off, workflow: note, project: app, enabled: false, on: { event: jira.issue.assigned }, inputs: { ticket: x } }
`,
	}, false, func(e *env) {
		e.pollEvery = time.Hour
		e.conns.events = map[string]connector.EventDef{"jira.issue.assigned": {Query: "issues.assigned"}}
	})
	// What matches now: ACME-1, assigned a month ago and tagged, and
	// ACME-2, without the tag. Polls for changes get nothing.
	old := assigned("cur1", "ACME-1", "agent-ready")
	old.OccurredAt = time.Now().Add(-30 * 24 * time.Hour)
	e.conns.mu.Lock()
	e.conns.pollFn = func(_ base.Scope, ws []connector.Watch, _ connector.Cursor) (connector.PollResult, error) {
		if len(ws) == 1 && ws[0].Current {
			return connector.PollResult{Events: []connector.Event{old, assigned("cur2", "ACME-2")}}, nil
		}
		return connector.PollResult{}, nil
	}
	e.conns.mu.Unlock()
	ctx := context.Background()
	byID := func(id string) configc.Trigger {
		i := slices.IndexFunc(e.reg.Triggers(), func(t configc.Trigger) bool { return t.ID == id })
		return e.reg.Triggers()[i]
	}

	res, err := e.core.TestTrigger(ctx, byID("trg_pick"), nil)
	if err != nil {
		t.Fatal(err)
	}
	list := res.Tickets
	if len(list) != 2 || !list[0].Runs || list[0].WorkItem != "ACME-1" || list[0].Inputs["ticket"] != "https://example.atlassian.net/browse/ACME-1" ||
		list[1].Runs || list[1].Reason != "if: didn't match" {
		t.Fatalf("current = %+v", list)
	}
	// The poller's own first poll can come before or after this one.
	polls := slices.DeleteFunc(e.conns.pollsSoFar(), func(p fakePoll) bool {
		return !slices.ContainsFunc(p.Watches, func(w connector.Watch) bool { return w.Current })
	})
	if len(polls) != 1 {
		t.Fatalf("%d polls for what matches now", len(polls))
	}
	if w := polls[0].Watches; len(w) != 1 || !w[0].Current || w[0].ID != "issues.assigned" || w[0].Events[0] != "jira.issue.assigned" {
		t.Fatalf("watch = %+v", w)
	}

	// An off trigger can be listed, not run.
	if _, err := e.core.TestTrigger(ctx, byID("trg_off"), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.RunCurrent(ctx, byID("trg_off"), []string{"cur1"}); !errors.Is(err, corec.ErrInvalid) {
		t.Fatalf("off: %v", err)
	}

	// Running ACME-1 starts a run, though it's a month old, and only
	// trg_pick decides on it.
	missing, err := e.core.RunCurrent(ctx, byID("trg_pick"), []string{"cur1", "gone"})
	if err != nil || len(missing) != 1 || missing[0] != "gone" {
		t.Fatalf("missing %v, %v", missing, err)
	}
	ds := e.decisions("cur1", 1)
	d := ds["trg_pick"]
	if d.Outcome != store.DecisionStarted {
		t.Fatalf("decision = %+v", ds)
	}
	e.wait(string(d.Run), store.RunSucceeded)

	// Choosing it again starts nothing more; listing again says it ran.
	if _, err := e.core.RunCurrent(ctx, byID("trg_pick"), []string{"cur1"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if n := len(e.runs()); n != 1 {
		t.Fatalf("%d runs", n)
	}
	if ds := e.decisions("cur1", 1); len(ds) != 1 {
		t.Fatalf("decisions = %+v", ds)
	}
	res, _ = e.core.TestTrigger(ctx, byID("trg_pick"), nil)
	list = res.Tickets
	if list[0].Runs || list[0].Ran != string(d.Run) || !strings.HasPrefix(list[0].Reason, "already ran") {
		t.Fatalf("after = %+v", list[0])
	}
}
