package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/connector"
	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
	"github.com/Yud/minimill/internal/core"
)

// Router tests: a fake connector's scripted events
// go through Receive, as the poller's will.

const echoWorkflow = "name: %s\ninputs:\n  ticket: { type: string, required: true }\nworkspace: { source: new_branch }\nsteps:\n  - { id: s, shell: '%s' }\n"

func newRouterEnv(t *testing.T, triggers string) *env {
	t.Helper()
	return newEnv(t, map[string]string{
		"work/app/.minimill/workflows/pick/workflow.yaml": fmt.Sprintf(echoWorkflow, "pick", "true"),
		"work/app/.minimill/workflows/note/workflow.yaml": fmt.Sprintf(echoWorkflow, "note", "true"),
		"work/app/.minimill/workflows/fail/workflow.yaml": fmt.Sprintf(echoWorkflow, "fail", "false"),
		".minimill/triggers.yaml":                         triggers,
	})
}

// assigned is a jira.issue.assigned event for a ticket.
func assigned(id, key string, labels ...string) connector.Event {
	if labels == nil {
		labels = []string{}
	}
	p, _ := json.Marshal(map[string]any{"key": key, "url": "https://example.atlassian.net/browse/" + key, "labels": labels})
	return connector.Event{ID: id, Type: "jira.issue.assigned", Resource: "jira:" + key, OccurredAt: time.Now(), Payload: p}
}

func (e *env) scope() base.Scope { return base.Scope(filepath.Join(e.home, "work")) }

// receive delivers events as one poll.
func (e *env) receive(events ...connector.Event) int {
	e.t.Helper()
	n, err := e.core.Receive(context.Background(), e.scope(), "jira", connector.PollResult{Events: events, Cursor: connector.Cursor(`{"at":1}`)})
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

// decisions waits until n triggers have decided on the event.
func (e *env) decisions(eventID string, n int) map[string]store.Decision {
	e.t.Helper()
	key := core.EventScope(e.scope(), "jira")
	var ds []store.Decision
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var err error
		if ds, err = e.st.ReadModel().Decisions(context.Background(), key, eventID); err != nil {
			e.t.Fatal(err)
		}
		if len(ds) >= n {
			break
		}
	}
	if len(ds) != n {
		e.t.Fatalf("event %s: %d decision(s), want %d: %+v", eventID, len(ds), n, ds)
	}
	out := map[string]store.Decision{}
	for _, d := range ds {
		out[d.Trigger] = d
	}
	return out
}

func (e *env) runs() []store.Run {
	e.t.Helper()
	rs, err := e.st.ReadModel().Runs(context.Background(), store.RunFilter{})
	if err != nil {
		e.t.Fatal(err)
	}
	return rs
}

func TestRouterStartsARunOncePerEvent(t *testing.T) {
	t.Parallel()
	e := newRouterEnv(t, `
- id: trg_pick
  workflow: pick
  project: app
  on: { event: jira.issue.assigned, if: "'agent-ready' in event.payload.labels" }
  work_item: { key: "jira:{{ event.payload.key }}", create: true }
  inputs: { ticket: "{{ event.payload.url }}" }
`)
	if n := e.receive(assigned("ev1", "ACME-1", "agent-ready")); n != 1 {
		t.Fatalf("first delivery: %d new, want 1", n)
	}
	// The same event again, as a second poll or a catch-up would bring it.
	if n := e.receive(assigned("ev1", "ACME-1", "agent-ready")); n != 0 {
		t.Fatalf("second delivery: %d new, want 0", n)
	}
	d := e.decisions("ev1", 1)["trg_pick"]
	if d.Outcome != store.DecisionStarted || d.Run != store.RunID(core.TriggerRunID("trg_pick", "ev1")) || d.WorkItem != "jira:ACME-1" {
		t.Fatalf("decision = %+v", d)
	}
	r := e.wait(string(d.Run), store.RunSucceeded)
	if r.WorkItem != "jira:ACME-1" || r.Trigger != "trg_pick" || !strings.Contains(string(r.Inputs), "browse/ACME-1") {
		t.Fatalf("run = %+v", r)
	}
	if rs := e.runs(); len(rs) != 1 {
		t.Fatalf("%d runs, want 1", len(rs))
	}
	c, err := e.st.ReadModel().Cursor(context.Background(), core.EventScope(e.scope(), "jira"), "poll")
	if err != nil || string(c) != `{"at":1}` {
		t.Fatalf("cursor = %s, %v", c, err)
	}

	// A filter that doesn't match is recorded with its reason.
	e.receive(assigned("ev2", "ACME-2"))
	if d := e.decisions("ev2", 1)["trg_pick"]; d.Outcome != store.DecisionSkipped || d.Reason != "if: didn't match" {
		t.Fatalf("decision = %+v", d)
	}
}

func TestRouterRepeatPolicies(t *testing.T) {
	t.Parallel()
	e := newRouterEnv(t, `
- { id: trg_never, workflow: pick, project: app, on: { event: jira.issue.assigned }, work_item: { key: "{{ event.payload.key }}", create: true }, inputs: { ticket: x } }
- { id: trg_again, workflow: fail, project: app, on: { event: jira.issue.assigned }, work_item: { key: "{{ event.payload.key }}", create: true }, inputs: { ticket: x }, repeat: after_failure }
- { id: trg_always, workflow: note, project: app, on: { event: jira.issue.assigned }, work_item: { key: "{{ event.payload.key }}", create: true }, inputs: { ticket: x }, repeat: always }
`)
	e.receive(assigned("ev1", "ACME-1"))
	first := e.decisions("ev1", 3)
	for id, d := range first {
		if d.Outcome != store.DecisionStarted {
			t.Fatalf("%s: %+v", id, d)
		}
		e.wait(string(d.Run), store.RunSucceeded, store.RunFailed)
	}
	// The ticket is unassigned and assigned again: a new event, the same
	// work item.
	e.receive(assigned("ev2", "ACME-1"))
	second := e.decisions("ev2", 3)
	if d := second["trg_never"]; d.Outcome != store.DecisionSkipped || !strings.HasPrefix(d.Reason, "already ran") {
		t.Errorf("never: %+v", d)
	}
	if d := second["trg_again"]; d.Outcome != store.DecisionStarted {
		t.Errorf("after_failure after a failed run: %+v", d)
	}
	if d := second["trg_always"]; d.Outcome != store.DecisionStarted {
		t.Errorf("always: %+v", d)
	}
}

func TestRouterSkips(t *testing.T) {
	t.Parallel()
	e := newRouterEnv(t, `
- { id: trg_off, enabled: false, workflow: pick, project: app, on: { event: jira.issue.assigned }, inputs: { ticket: x } }
- { id: trg_gone, workflow: pick, project: nowhere, on: { event: jira.issue.assigned }, inputs: { ticket: x } }
- { id: trg_nocreate, workflow: pick, project: app, on: { event: jira.issue.assigned }, work_item: { key: "{{ event.payload.key }}", create: false }, inputs: { ticket: x } }
- { id: trg_other, workflow: pick, project: app, on: { event: jira.issue.changed }, inputs: { ticket: x } }
`)
	e.receive(assigned("ev1", "ACME-1"))
	ds := e.decisions("ev1", 3)
	if d := ds["trg_off"]; d.Reason != "trigger off" {
		t.Errorf("off: %+v", d)
	}
	if d := ds["trg_gone"]; !strings.Contains(d.Reason, `project "nowhere"`) {
		t.Errorf("unknown project: %+v", d)
	}
	if d := ds["trg_nocreate"]; !strings.Contains(d.Reason, "doesn't create one") {
		t.Errorf("no create: %+v", d)
	}

	// An event from more than a week ago is recorded, not run.
	old := assigned("ev2", "ACME-2")
	old.OccurredAt = time.Now().Add(-8 * 24 * time.Hour)
	e.receive(old)
	if d := e.decisions("ev2", 3)["trg_nocreate"]; !strings.HasPrefix(d.Reason, "older than a week") {
		t.Errorf("stale: %+v", d)
	}
	if rs := e.runs(); len(rs) != 0 {
		t.Fatalf("%d runs, want none", len(rs))
	}
}

// A crash after the run started but before the decision was recorded:
// routing again finds the run and records it, never starting a second.
func TestRouterFindsARunStartedBeforeACrash(t *testing.T) {
	t.Parallel()
	e := newRouterEnv(t, `
- { id: trg_pick, workflow: pick, project: app, on: { event: jira.issue.assigned }, work_item: { key: "{{ event.payload.key }}", create: true }, inputs: { ticket: x } }
`)
	runID := core.TriggerRunID("trg_pick", "ev1")
	if _, err := e.core.StartRun(context.Background(), corec.StartRun{
		Project: "app", Workflow: "pick", Inputs: map[string]any{"ticket": "x"}, RunID: runID, WorkItem: "ACME-1", Trigger: "trg_pick",
	}); err != nil {
		t.Fatal(err)
	}
	e.receive(assigned("ev1", "ACME-1"))
	if d := e.decisions("ev1", 1)["trg_pick"]; d.Outcome != store.DecisionStarted || string(d.Run) != runID {
		t.Fatalf("decision = %+v", d)
	}
	if rs := e.runs(); len(rs) != 1 {
		t.Fatalf("%d runs, want 1", len(rs))
	}
}

// Events received just before a shutdown are routed after the restart.
func TestRouterResumesAfterRestart(t *testing.T) {
	t.Parallel()
	e := newRouterEnv(t, `
- { id: trg_pick, workflow: pick, project: app, on: { event: jira.issue.assigned }, work_item: { key: "{{ event.payload.key }}", create: true }, inputs: { ticket: x } }
`)
	e.core.Shutdown(time.Second)
	e.start()
	e.receive(assigned("ev1", "ACME-1"), assigned("ev2", "ACME-2"))
	e.core.Shutdown(0)
	e.start()
	for _, id := range []string{"ev1", "ev2"} {
		if d := e.decisions(id, 1)["trg_pick"]; d.Outcome != store.DecisionStarted {
			t.Fatalf("%s: %+v", id, d)
		}
	}
	if rs := e.runs(); len(rs) != 2 {
		t.Fatalf("%d runs, want 2", len(rs))
	}
}
