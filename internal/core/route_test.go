package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/contracts/connector"
	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
	"github.com/Yud/minimill/internal/core"
)

// The route step: ship opens a PR and waits for
// events on it; each runs a child, one at a time, until a child ends the
// route with an outcome in done_when, and ship goes on.

const followWorkflow = `name: follow
inputs:
  ticket: { type: string }
workspace: { source: new_branch }
outcomes: { shipped: succeeded, dropped: failed }
steps:
  - id: pr
    action: github.pr.open
    with: { repo: acme/app, head: feature, base: main, title: "{{ inputs.ticket }}" }
  - id: follow
    route:
      on:
        - event: code_host.checks.completed
          if: "event.payload.conclusion == 'failure'"
          run: fix
          with: { number: "{{ event.payload.number }}" }
        - event: github.pr.merged
          run: merged
      done_when: [merged]
      timeout: %s
  - id: wrap
    branch:
      - when: steps.follow.outcome == 'merged'
        end: shipped
      - else: true
        end: dropped
`

const fixChild = `name: fix
inputs:
  number: { type: number, required: true }
outcomes: { fixed: succeeded, not_needed: succeeded }
steps:
  - { id: work, shell: "%s" }
  - end: fixed
`

const mergedChild = "name: merged\noutcomes: { merged: succeeded }\nsteps:\n  - end: merged\n"

func newRouteEnv(t *testing.T, timeout, fixCommand string) *env {
	t.Helper()
	return newEnvWith(t, map[string]string{
		"work/.minimill.yaml":                               "connectors:\n  github: {}\n",
		"work/app/.minimill/workflows/follow/workflow.yaml": fmt.Sprintf(followWorkflow, timeout),
		"work/app/.minimill/workflows/fix/workflow.yaml":    fmt.Sprintf(fixChild, fixCommand),
		"work/app/.minimill/workflows/merged/workflow.yaml": mergedChild,
		"work/app/.minimill/workflows/pick/workflow.yaml":   fmt.Sprintf(echoWorkflow, "pick", "true"),
		// A trigger on the same events: a waiting run gets them first.
		".minimill/triggers.yaml": "- { id: trg_fix, workflow: pick, project: app, on: { event: github.checks.completed }, work_item: { match: links }, inputs: { ticket: x }, repeat: always }\n",
	}, false, func(e *env) { e.pollEvery = 100 * time.Millisecond })
}

// waitFor polls until cond holds.
func (e *env) waitFor(what string, run string, cond func() bool) {
	e.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !cond(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			e.t.Fatalf("%s didn't happen\n%s", what, e.dump(run))
		}
	}
}

// waiting waits for the run's route step to wait for events.
func (e *env) waiting(run string) {
	e.t.Helper()
	e.waitFor("waiting for events", run, func() bool {
		ws, _ := e.st.ReadModel().RouteWaits(context.Background())
		for _, w := range ws {
			if string(w.Run) == run {
				r, _ := e.st.ReadModel().Run(context.Background(), w.Run)
				return r.Status == store.RunWaiting
			}
		}
		return false
	})
}

// cases returns the route's rows: "id[round]:status", in order.
func (e *env) cases(run string) []string {
	ss, _ := e.st.ReadModel().Steps(context.Background(), store.RunID(run))
	var out []string
	for _, s := range ss {
		if s.Kind == "route_case" {
			out = append(out, fmt.Sprintf("%s[%d]:%s", s.StepID, s.Round, s.Status))
		}
	}
	return out
}

func TestRouteStep(t *testing.T) {
	t.Parallel()
	e := newRouteEnv(t, "14d", "true")
	run := e.startRun("follow", map[string]any{"ticket": "ACME-1"})
	e.waiting(run)
	wi := e.workItem("github:acme/app#1")
	if wi.OwnerRun != store.RunID(run) || wi.Status != store.WorkItemOpen {
		t.Fatalf("work item = %+v", wi)
	}

	// The poller watches the waiting run's PR for the events its cases
	// name, with no trigger on them.
	e.waitFor("a watch on the PR", run, func() bool {
		for _, p := range e.conns.pollsSoFar() {
			b, _ := json.Marshal(p.Watches)
			if strings.Contains(string(b), `"resource":"github:acme/app#1"`) && strings.Contains(string(b), "github.pr.merged") {
				return true
			}
		}
		return false
	})

	// CI fails: delivered to the run, not to the trigger; fix runs.
	fail := prEvent("checks:a1:failure", "github.checks.completed", 1)
	e.receiveFrom("github", fail)
	d := e.decisionFrom("github", fail.ID, "run:"+run)
	if d.Outcome != store.DecisionDelivered || string(d.Run) != run {
		t.Fatalf("decision = %+v", d)
	}
	e.waitFor("fix to run", run, func() bool { return len(e.cases(run)) == 1 && strings.HasSuffix(e.cases(run)[0], ":succeeded") })
	e.waiting(run)
	ds, _ := e.st.ReadModel().Decisions(context.Background(), core.EventScope(e.scope(), "github"), fail.ID)
	if len(ds) != 1 {
		t.Fatalf("the trigger saw a delivered event: %+v", ds)
	}

	// CI passes: no case takes it, which the run page says.
	pass := prEvent("checks:a2:success", "github.checks.completed", 1)
	pass.Payload = json.RawMessage(`{"number": 1, "conclusion": "success"}`)
	e.receiveFrom("github", pass)
	// The row is begun (running), then skipped in a second write: wait for both.
	e.waitFor("a skipped row", run, func() bool {
		c := e.cases(run)
		return len(c) == 2 && strings.HasSuffix(c[1], ":skipped")
	})
	if got := e.cases(run); got[0] != "follow.on1[1]:succeeded" || got[1] != "follow.skipped[2]:skipped" {
		t.Fatalf("cases = %v", got)
	}
	e.waiting(run)

	// Merged: the merged child ends the route; the parent branches on the
	// outcome and ends; its end closes the work item.
	e.receiveFrom("github", prEvent("merged", "github.pr.merged", 1))
	r := e.wait(run, store.RunSucceeded)
	if r.Outcome != "shipped" {
		t.Fatalf("run = %+v\n%s", r, e.dump(run))
	}
	if s := e.step(run, "follow"); s.Status != store.StepSucceeded {
		t.Fatalf("follow = %+v", s)
	}
	if w := e.workItem(wi.Key); w.Status != store.WorkItemClosed {
		t.Fatalf("work item = %+v", w)
	}
	if ws, _ := e.st.ReadModel().RouteWaits(context.Background()); len(ws) != 0 {
		t.Fatalf("still waiting: %+v", ws)
	}
}

// TestBranchEventReachesItsTriggerWhileARunWaits: a run waits on its PR,
// and a branch update, which no wait names, still starts its trigger.
func TestBranchEventReachesItsTriggerWhileARunWaits(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, map[string]string{
		"work/.minimill.yaml":                               "connectors:\n  github: {}\n",
		"work/app/.minimill/workflows/follow/workflow.yaml": fmt.Sprintf(followWorkflow, "14d"),
		"work/app/.minimill/workflows/fix/workflow.yaml":    fmt.Sprintf(fixChild, "true"),
		"work/app/.minimill/workflows/merged/workflow.yaml": mergedChild,
		"work/app/.minimill/workflows/pick/workflow.yaml":   fmt.Sprintf(echoWorkflow, "pick", "true"),
		".minimill/triggers.yaml":                           "- { id: trg_pull, workflow: pick, project: app, on: { event: code_host.branch.updated, with: { branch: main } }, inputs: { ticket: \"{{ event.payload.sha }}\" } }\n",
	}, false, func(e *env) { e.pollEvery, e.ws.remote = 100*time.Millisecond, "git@github.com:acme/app.git" })
	run := e.startRun("follow", map[string]any{"ticket": "ACME-1"})
	e.waiting(run)

	watch := core.WatchID("branch.head", map[string]any{"repo": "acme/app", "branch": "main"})
	ev := connector.Event{
		ID: "acme/app:main:b2", Type: "github.branch.updated", OccurredAt: time.Now(), Watches: []string{watch},
		Payload: json.RawMessage(`{"repo": "acme/app", "branch": "main", "sha": "b2", "previous_sha": "b1", "url": "https://github.com/acme/app/commit/b2"}`),
	}
	e.receiveFrom("github", ev)
	d := e.decisionFrom("github", ev.ID, "trg_pull")
	if d.Outcome != store.DecisionStarted || d.Run == "" {
		t.Fatalf("decision = %+v", d)
	}
	e.wait(string(d.Run), store.RunSucceeded)
}

// TestRouteChildFails: a child that fails goes to your inbox, and the
// route keeps waiting; Mark done ends it.
func TestRouteChildFails(t *testing.T) {
	t.Parallel()
	e := newRouteEnv(t, "14d", "exit 3")
	run := e.startRun("follow", map[string]any{"ticket": "ACME-1"})
	e.waiting(run)
	e.receiveFrom("github", prEvent("checks:a1:failure", "github.checks.completed", 1))
	item := e.openItem(run)
	if item.Kind != store.InboxNotice || item.Title != "fix failed" || !strings.Contains(string(item.Body), `"error":"exited with 3`) {
		t.Fatalf("inbox item = %+v", item)
	}
	e.waiting(run)
	if got := e.cases(run); len(got) != 1 || got[0] != "follow.on1[1]:failed" {
		t.Fatalf("cases = %v", got)
	}
	if err := e.core.Dismiss(context.Background(), int64(item.ID)); err != nil {
		t.Fatal(err)
	}

	// Mark done ends the route with marked_done: the parent's else case.
	w := e.routeWait(run)
	if err := e.markDone(w); err != nil {
		t.Fatal(err)
	}
	r := e.wait(run, store.RunFailed)
	if r.Outcome != "dropped" {
		t.Fatalf("run = %+v", r)
	}
	if err := e.markDone(w); err == nil {
		t.Fatal("mark done on an ended run")
	}
}

// TestRouteRetryChild: Retry on a failed child's notice runs the same
// case again for the same event, once, and the notice closes.
func TestRouteRetryChild(t *testing.T) {
	t.Parallel()
	mark := t.TempDir() + "/failed-once"
	// Fails the first time, passes after.
	e := newRouteEnv(t, "14d", fmt.Sprintf("test -f %s || { touch %s; exit 3; }", mark, mark))
	run := e.startRun("follow", map[string]any{"ticket": "ACME-1"})
	e.waiting(run)
	e.receiveFrom("github", prEvent("checks:a1:failure", "github.checks.completed", 1))
	item := e.openItem(run)
	if item.Kind != store.InboxNotice || !strings.Contains(string(item.Body), `"retry":true`) {
		t.Fatalf("inbox item = %+v", item)
	}
	e.waiting(run)

	ctx := context.Background()
	if err := e.core.RetryChild(ctx, int64(item.ID)); err != nil {
		t.Fatal(err)
	}
	e.waitFor("the retry to run", run, func() bool {
		got := e.cases(run)
		return len(got) == 2 && got[1] == "follow.on1[2]:succeeded"
	})
	e.waiting(run)
	if got := e.cases(run); got[0] != "follow.on1[1]:failed" {
		t.Fatalf("cases = %v", got)
	}
	// The notice closed; Retry again is refused.
	if err := e.core.RetryChild(ctx, int64(item.ID)); err == nil {
		t.Fatal("retried a closed notice")
	}
	if err := e.markDone(e.routeWait(run)); err != nil {
		t.Fatal(err)
	}
	e.wait(run, store.RunFailed)
	if got := e.cases(run); len(got) != 2 {
		t.Fatalf("the child ran again: %v", got)
	}
}

// TestRouteTimeout: when the timeout runs out, your inbox asks: wait
// longer, or end the route with timed_out.
func TestRouteTimeout(t *testing.T) {
	t.Parallel()
	e := newRouteEnv(t, "1s", "true")
	run := e.startRun("follow", map[string]any{"ticket": "ACME-1"})
	item := e.openItem(run)
	if item.Kind != store.InboxDecision || !strings.Contains(string(item.Body), "wait_longer") {
		t.Fatalf("inbox item = %+v", item)
	}
	// Wait longer: asked again a second later.
	if err := e.core.Answer(context.Background(), int64(item.ID), corec.Answer{Choice: "wait_longer"}); err != nil {
		t.Fatal(err)
	}
	var again store.InboxItem
	e.waitFor("a second question", run, func() bool {
		items, _ := e.st.ReadModel().Inbox(context.Background(), store.InboxFilter{Run: store.RunID(run), Status: store.InboxOpen})
		if len(items) == 1 && items[0].ID != item.ID {
			again = items[0]
			return true
		}
		return false
	})
	if err := e.core.Answer(context.Background(), int64(again.ID), corec.Answer{Choice: "end"}); err != nil {
		t.Fatal(err)
	}
	r := e.wait(run, store.RunFailed)
	if r.Outcome != "dropped" {
		t.Fatalf("run = %+v", r)
	}
	s := e.step(run, "follow")
	if s.Status != store.StepSucceeded {
		t.Fatalf("follow = %+v", s)
	}
}

// TestRouteNeedsAWorkItem: a route step with nothing to wait on fails.
func TestRouteNeedsAWorkItem(t *testing.T) {
	t.Parallel()
	e := newEnv(t, map[string]string{
		"work/app/.minimill/workflows/merged/workflow.yaml": mergedChild,
		"work/app/.minimill/workflows/lonely/workflow.yaml": "name: lonely\nworkspace: { source: new_branch }\nsteps:\n  - id: r\n    route: { on: [{ event: github.pr.merged, run: merged }], done_when: [merged] }\n",
	})
	run := e.startRun("lonely", nil)
	r := e.wait(run, store.RunFailed)
	if !strings.Contains(r.Error, "this run has none") {
		t.Fatalf("run = %+v", r)
	}
}

// TestRouteAfterRestart: Minimill stops with Ctrl-C while a run waits in
// its route step, which cancels the daemon's context before Core shuts
// down; an event after the restart still reaches the run.
func TestRouteAfterRestart(t *testing.T) {
	t.Parallel()
	e := newRouteEnv(t, "14d", "true")
	run := e.startRun("follow", map[string]any{"ticket": "ACME-1"})
	e.waiting(run)
	e.stop()
	time.Sleep(100 * time.Millisecond) // a run cancelled with it would be marked so by now
	e.core.Shutdown(time.Second)
	e.start()
	e.waiting(run)
	e.receiveFrom("github", prEvent("merged", "github.pr.merged", 1))
	r := e.wait(run, store.RunSucceeded, store.RunFailed)
	if r.Outcome != "shipped" {
		t.Fatalf("run = %+v\n%s", r, e.dump(run))
	}
}

// restart stops Minimill as Ctrl-C does, and starts it again.
func (e *env) restart(between func()) {
	e.t.Helper()
	e.stop()
	e.core.Shutdown(time.Second)
	between()
	e.start()
}

// The timeout's wait ran out before the restart: its saved error must
// still read as a timeout.
func TestRouteAfterRestartTimedOut(t *testing.T) {
	t.Parallel()
	e := newRouteEnv(t, "1s", "true")
	run := e.startRun("follow", map[string]any{"ticket": "ACME-1"})
	e.openItem(run)
	e.restart(func() {})
	e.receiveFrom("github", prEvent("merged", "github.pr.merged", 1))
	if r := e.wait(run, store.RunSucceeded, store.RunFailed); r.Outcome != "shipped" {
		t.Fatalf("run = %+v\n%s", r, e.dump(run))
	}
}

// A run the engine can't replay ends as failed instead of looking as if
// it's still waiting, and goes on when retried from its route step.
func TestRouteReplayMismatch(t *testing.T) {
	t.Parallel()
	for _, cancelled := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancelled=%v", cancelled), func(t *testing.T) {
			t.Parallel()
			e := newRouteEnv(t, "14d", "true")
			run := e.startRun("follow", map[string]any{"ticket": "ACME-1"})
			e.waiting(run)
			e.restart(func() {
				if _, err := e.st.DB().Exec(`UPDATE operation_outputs SET function_name = 'other' WHERE workflow_uuid = ? AND function_name LIKE '%.wait1'`, run); err != nil {
					t.Fatal(err)
				}
			})
			r := e.wait(run, store.RunFailed)
			if !strings.Contains(r.Error, "other was recorded") || r.FailedStep == 0 {
				t.Fatalf("run = %+v", r)
			}
			step := int64(r.FailedStep)
			if cancelled {
				// As a run left waiting by an older Minimill: ended by hand.
				if _, err := e.st.DB().Exec(`UPDATE runs SET status = 'waiting', ended_at = NULL WHERE id = ?`, run); err != nil {
					t.Fatal(err)
				}
				if err := e.core.CancelRun(context.Background(), run, ""); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.core.RetryFrom(context.Background(), run, step); err != nil {
				t.Fatal(err)
			}
			e.waiting(run)
			e.receiveFrom("github", prEvent("merged", "github.pr.merged", 1))
			if r := e.wait(run, store.RunSucceeded, store.RunFailed); r.Outcome != "shipped" {
				t.Fatalf("run = %+v\n%s", r, e.dump(run))
			}
		})
	}
}

// routeWait is the run's open wait.
func (e *env) routeWait(run string) store.RouteWait {
	e.t.Helper()
	ws, _ := e.st.ReadModel().RouteWaits(context.Background())
	for _, w := range ws {
		if string(w.Run) == run {
			return w
		}
	}
	e.t.Fatalf("run %s doesn't wait", run)
	return store.RouteWait{}
}
