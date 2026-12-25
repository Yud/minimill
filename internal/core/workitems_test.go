package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/contracts/connector"
	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
	"github.com/Yud/minimill/internal/core"
)

// Work items and links: a run that opens a PR
// links it to its work item, and GitHub's events about the PR find the
// work item by that link.

const shipWorkflow = `name: ship
inputs:
  ticket: { type: string }
workspace: { source: new_branch }
steps:
  - id: pr
    action: github.pr.open
    with: { repo: acme/app, head: "{{ repo.branch }}", base: main, title: "{{ inputs.ticket }}" }
`

func newLinkEnv(t *testing.T, triggers string) *env {
	t.Helper()
	return newEnv(t, map[string]string{
		"work/.minimill.yaml":                              "connectors:\n  jira:\n    config: { base_url: \"https://example.atlassian.net\" }\n  github: {}\n",
		"work/app/.minimill/workflows/ship/workflow.yaml":  shipWorkflow,
		"work/app/.minimill/workflows/pick/workflow.yaml":  fmt.Sprintf(echoWorkflow, "pick", "true"),
		"work/app/.minimill/workflows/fixup/workflow.yaml": strings.Replace(fmt.Sprintf(echoWorkflow, "fixup", "true"), "new_branch", "work_item", 1),
		".minimill/triggers.yaml":                          triggers,
	})
}

// receiveFrom delivers events from a connector, as one poll.
func (e *env) receiveFrom(name string, events ...connector.Event) {
	e.t.Helper()
	if _, err := e.core.Receive(context.Background(), e.scope(), name, connector.PollResult{Events: events, Cursor: connector.Cursor(`{}`)}); err != nil {
		e.t.Fatal(err)
	}
}

// decisionsFrom waits for a trigger's decision on a connector's event.
func (e *env) decisionFrom(name, eventID, trigger string) store.Decision {
	e.t.Helper()
	key := core.EventScope(e.scope(), name)
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		ds, err := e.st.ReadModel().Decisions(context.Background(), key, eventID)
		if err != nil {
			e.t.Fatal(err)
		}
		for _, d := range ds {
			if d.Trigger == trigger {
				return d
			}
		}
	}
	e.t.Fatalf("no decision by %s on %s", trigger, eventID)
	return store.Decision{}
}

func (e *env) workItem(key string) store.WorkItem {
	e.t.Helper()
	w, err := e.st.ReadModel().WorkItem(context.Background(), key)
	if err != nil {
		e.t.Fatal(err)
	}
	return w
}

// personPR makes the work item of a PR a person opened: keyed by the PR,
// linking it, on its branch, and owned by no run, so it stays open until
// closed by hand.
func (e *env) personPR(n int) store.WorkItem {
	e.t.Helper()
	ref := fmt.Sprintf("github:acme/app#%d", n)
	ctx := context.Background()
	if err := e.st.Tx(ctx, func(q store.Querier) error {
		if _, err := e.st.EnsureWorkItem(ctx, q, store.WorkItem{Key: ref, Project: e.projectID("app"), Source: "github.pr", Links: []string{ref}, CreatedAt: time.Now()}, true); err != nil {
			return err
		}
		return e.st.SetWorkItemBranch(ctx, q, ref, fmt.Sprintf("feature-%d", n))
	}); err != nil {
		e.t.Fatal(err)
	}
	return e.workItem(ref)
}

func prEvent(id, typ string, n int) connector.Event {
	ref := fmt.Sprintf("github:acme/app#%d", n)
	p, _ := json.Marshal(map[string]any{"number": n, "url": fmt.Sprintf("https://github.com/acme/app/pull/%d", n), "conclusion": "failure"})
	return connector.Event{ID: ref + ":" + id, Type: typ, Resource: ref, Links: []string{ref}, OccurredAt: time.Now(), Payload: p}
}

const linkTriggers = `
- { id: trg_ship, workflow: ship, project: app, on: { event: jira.issue.assigned }, work_item: { key: "{{ event.payload.key }}" }, inputs: { ticket: "{{ event.payload.key }}" } }
- { id: trg_fix, workflow: fixup, project: app, on: { event: github.checks.completed, if: "event.payload.conclusion == 'failure'" }, work_item: { match: links }, inputs: { ticket: "{{ event.payload.url }}" }, repeat: always, when: "work_item.runs < 1" }
`

func TestPRLinksFindTheWorkItem(t *testing.T) {
	t.Parallel()
	e := newLinkEnv(t, linkTriggers)

	// A ticket starts ship, which opens PR #1: the PR becomes a link of
	// the ticket's work item, which has the trigger's project.
	e.receive(assigned("ev1", "ACME-1"))
	d := e.decisions("ev1", 1)["trg_ship"]
	e.wait(string(d.Run), store.RunSucceeded)
	w := e.workItem("ACME-1")
	if w.Project != e.projectID("app") || !slices.Contains(w.Links, "github:acme/app#1") || w.Branch != "minimill/"+string(d.Run) {
		t.Fatalf("work item = %+v", w)
	}
	// The PR keeps when it was linked, which its watch's Since is.
	if at := w.LinkedAt["github:acme/app#1"]; at.IsZero() || at.Before(w.CreatedAt) {
		t.Fatalf("PR linked at %v, work item created %v", at, w.CreatedAt)
	}
	// ship owned ACME-1, and its end closed it: the workflow decides when
	// the work is done, here when ship ends.
	if w.OwnerRun != d.Run || w.Status != store.WorkItemClosed {
		t.Fatalf("owner %q, status %s", w.OwnerRun, w.Status)
	}

	// A PR a person opened has a work item no run owns. CI fails on it:
	// fix runs on that work item, found by the link.
	w = e.personPR(1)
	e.receiveFrom("github", prEvent("checks:a1:failure", "github.checks.completed", 1))
	d = e.decisionFrom("github", "github:acme/app#1:checks:a1:failure", "trg_fix")
	if d.Outcome != store.DecisionStarted || d.WorkItem != w.Key {
		t.Fatalf("decision = %+v", d)
	}
	if r := e.wait(string(d.Run), store.RunSucceeded); r.WorkItem != w.Key || !strings.Contains(string(r.Inputs), "pull/1") {
		t.Fatalf("run = %+v", r)
	}
	// fixup continues the PR's branch, and doesn't own the work item.
	if got := e.workItem(w.Key); got.Status != store.WorkItemOpen || got.OwnerRun != "" {
		t.Fatalf("after fixup: %+v", got)
	}
	e.ws.mu.Lock()
	branches := slices.Clone(e.ws.branches)
	e.ws.mu.Unlock()
	if !slices.Equal(branches, []string{"", w.Branch}) {
		t.Fatalf("workspaces asked for branches %q", branches)
	}
	// By hand it needs the work item: it has no PR to continue otherwise.
	if _, err := e.core.StartRun(context.Background(), corec.StartRun{Project: "app", Workflow: "fixup", Inputs: map[string]any{"ticket": "x"}}); err == nil ||
		!strings.Contains(err.Error(), "needs the work item") {
		t.Fatalf("by hand: %v", err)
	}

	// when: bounds the loop: fixup has run once on the work item.
	e.receiveFrom("github", prEvent("checks:a2:failure", "github.checks.completed", 1))
	if d := e.decisionFrom("github", "github:acme/app#1:checks:a2:failure", "trg_fix"); d.Outcome != store.DecisionSkipped || d.Reason != "when: didn't hold" {
		t.Fatalf("second failure = %+v", d)
	}

	// A PR no work item links to starts nothing, and says why.
	e.receiveFrom("github", prEvent("checks:b1:failure", "github.checks.completed", 9))
	if d := e.decisionFrom("github", "github:acme/app#9:checks:b1:failure", "trg_fix"); d.Outcome != store.DecisionSkipped ||
		d.Reason != "no open work item is linked to github:acme/app#9" {
		t.Fatalf("unlinked = %+v", d)
	}

	// No event closes a work item: you close it by hand, and later events
	// find nothing.
	if err := e.core.CloseWorkItem(context.Background(), w.Key); err != nil {
		t.Fatal(err)
	}
	e.receiveFrom("github", prEvent("checks:c1:failure", "github.checks.completed", 1))
	if d := e.decisionFrom("github", "github:acme/app#1:checks:c1:failure", "trg_fix"); d.Outcome != store.DecisionSkipped {
		t.Fatalf("after merge = %+v", d)
	}
}

// TestPRFromARunByHand: a run started by hand gets a work item when it
// opens a PR, keyed by the PR, which it owns and closes when it ends.
func TestPRFromARunByHand(t *testing.T) {
	t.Parallel()
	e := newLinkEnv(t, linkTriggers)
	id, err := e.core.StartRun(context.Background(), corec.StartRun{Project: "app", Workflow: "ship", Inputs: map[string]any{"ticket": "x"}})
	if err != nil {
		t.Fatal(err)
	}
	r := e.wait(id, store.RunSucceeded)
	if r.WorkItem != "github:acme/app#1" {
		t.Fatalf("run's work item = %q", r.WorkItem)
	}
	w := e.workItem("github:acme/app#1")
	if w.Project != e.projectID("app") || w.Source != "run" || !slices.Equal(w.Links, []string{"github:acme/app#1"}) ||
		w.OwnerRun != store.RunID(id) || w.Status != store.WorkItemClosed {
		t.Fatalf("work item = %+v", w)
	}

	// fixup, started by hand on the work item you pick, continues its PR;
	// not on a closed one.
	ctx := context.Background()
	for item, want := range map[string]string{"": "needs the work item", "nope": "there's no work item nope", w.Key: "is closed"} {
		if _, err := e.core.StartRun(ctx, corec.StartRun{Project: "app", Workflow: "fixup", Inputs: map[string]any{"ticket": "x"}, WorkItem: item}); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("work item %q: %v, want %q", item, err, want)
		}
	}
	w = e.personPR(2)
	id, err = e.core.StartRun(ctx, corec.StartRun{Project: "app", Workflow: "fixup", Inputs: map[string]any{"ticket": "x"}, WorkItem: w.Key})
	if err != nil {
		t.Fatal(err)
	}
	if r := e.wait(id, store.RunSucceeded); r.WorkItem != w.Key {
		t.Fatalf("fixup's work item = %q", r.WorkItem)
	}
	e.ws.mu.Lock()
	branches := slices.Clone(e.ws.branches)
	e.ws.mu.Unlock()
	if !slices.Equal(branches, []string{"", w.Branch}) {
		t.Fatalf("workspaces asked for branches %q", branches)
	}
}

// TestResourceTriggerCheck: a trigger on a resource event must find its
// work item by link.
func TestResourceTriggerCheck(t *testing.T) {
	t.Parallel()
	e := newLinkEnv(t, linkTriggers)
	ctx := context.Background()
	fix, byKey := e.reg.Triggers()[1], e.reg.Triggers()[1]
	byKey.WorkItem.Match, byKey.WorkItem.Key = "", "{{ event.payload.url }}"
	c, err := e.core.CheckTrigger(ctx, byKey)
	if err != nil || len(c.Problems) != 1 || c.Problems[0].Field != "work_item.match" {
		t.Fatalf("by key: %+v, %v", c, err)
	}
	c, err = e.core.CheckTrigger(ctx, fix)
	if err != nil || len(c.Problems) != 0 || !c.Runs || !c.Example || c.WorkItem != "" {
		t.Fatalf("by links: %+v, %v", c, err)
	}
}

// TestPollerWatchesLinkedPRs: a trigger on a resource event watches the
// PRs linked to its project's open work items, one watch each.
func TestPollerWatchesLinkedPRs(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, map[string]string{
		"work/.minimill.yaml":                             "connectors:\n  github: {}\n",
		"work/app/.minimill/workflows/pick/workflow.yaml": fmt.Sprintf(echoWorkflow, "pick", "true"),
		".minimill/triggers.yaml":                         "- { id: trg_fix, enabled: false, workflow: pick, project: app, on: { event: github.checks.completed }, work_item: { match: links }, inputs: { ticket: x } }\n",
	}, false, func(e *env) {
		e.pollEvery = time.Hour
		ctx := context.Background()
		if err := e.st.Tx(ctx, func(q store.Querier) error {
			for _, w := range []store.WorkItem{
				{Key: "ACME-1", Project: e.projectID("app"), Links: []string{"https://jira/ACME-1", "github:acme/app#4"}},
				{Key: "ACME-2", Project: "other", Links: []string{"github:acme/app#5"}},
				{Key: "ACME-3", Project: e.projectID("app"), Links: []string{"github:acme/app#6"}, Status: store.WorkItemClosed},
			} {
				w.CreatedAt = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
				if _, err := e.st.EnsureWorkItem(ctx, q, w, true); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
	watches, _ := json.Marshal(e.waitPolls(1)[0].Watches)
	// Since is when the PR was linked: here, with the work item.
	if string(watches) != `[{"id":"github:acme/app#4","resource":"github:acme/app#4","since":"2026-12-04T10:00:00Z","events":["github.checks.completed"]}]` {
		t.Fatalf("watches = %s", watches)
	}
}

// TestPREventNumberReachesTheRun: a number from a PR event's payload,
// rendered by a trigger, is a number to the workflow's number input, in
// routing and in the check, which tries the trigger the way routing
// would. The check says when routing couldn't start the run.
func TestPREventNumberReachesTheRun(t *testing.T) {
	t.Parallel()
	const respond = "name: respond\ninputs:\n  number: { type: number, required: true }\nworkspace: { source: work_item }\nsteps:\n  - { id: s, shell: 'true' }\n"
	e := newEnv(t, map[string]string{
		"work/.minimill.yaml":                                "connectors:\n  github: {}\n",
		"work/app/.minimill/workflows/ship/workflow.yaml":    shipWorkflow,
		"work/app/.minimill/workflows/respond/workflow.yaml": respond,
		".minimill/triggers.yaml": "- { id: trg_respond, workflow: respond, project: app, on: { event: github.checks.completed }, work_item: { match: links }, inputs: { number: \"{{ event.payload.number }}\" }, repeat: always }\n" +
			"- { id: trg_wrong, workflow: respond, project: app, on: { event: github.checks.completed }, work_item: { match: links }, inputs: { number: \"{{ event.payload.url }}\" }, repeat: always }\n",
	})
	ctx := context.Background()
	e.personPR(1)

	e.receiveFrom("github", prEvent("checks:a1:failure", "github.checks.completed", 1))
	d := e.decisionFrom("github", "github:acme/app#1:checks:a1:failure", "trg_respond")
	if d.Outcome != store.DecisionStarted {
		t.Fatalf("decision = %+v", d)
	}
	if r := e.wait(string(d.Run), store.RunSucceeded); string(r.Inputs) != `{"number":1}` {
		t.Fatalf("inputs = %s", r.Inputs)
	}
	d = e.decisionFrom("github", "github:acme/app#1:checks:a1:failure", "trg_wrong")
	if d.Outcome != store.DecisionSkipped || !strings.Contains(d.Reason, "inputs.number: must be a number") {
		t.Fatalf("wrong decision = %+v", d)
	}

	// The check tries both on that event, and agrees with routing.
	ts := e.reg.Triggers()
	c, err := e.core.CheckTrigger(ctx, ts[0])
	if err != nil || c.Example || len(c.Problems) != 0 || !c.Runs {
		t.Fatalf("check respond: %+v, %v", c, err)
	}
	c, err = e.core.CheckTrigger(ctx, ts[1])
	if err != nil || c.Runs || len(c.Problems) != 1 || !strings.Contains(c.Problems[0].Message, "inputs.number: must be a number") {
		t.Fatalf("check wrong: %+v, %v", c, err)
	}
}

// TestRunsOnAWorkItemGoOneAtATime: two events about the same PR start two
// runs on its work item; the second starts only once the first has ended,
// so they don't race to push. A run on another work item doesn't wait.
func TestRunsOnAWorkItemGoOneAtATime(t *testing.T) {
	t.Parallel()
	const slow = "name: slow\ninputs:\n  ticket: { type: string, required: true }\nworkspace: { source: work_item }\nsteps:\n  - { id: s, shell: 'sleep 1' }\n"
	e := newEnv(t, map[string]string{
		"work/.minimill.yaml":                             "connectors:\n  github: {}\n",
		"work/app/.minimill/workflows/ship/workflow.yaml": shipWorkflow,
		"work/app/.minimill/workflows/slow/workflow.yaml": slow,
		".minimill/triggers.yaml":                         "- { id: trg_slow, workflow: slow, project: app, on: { event: github.checks.completed }, work_item: { match: links }, inputs: { ticket: \"{{ event.payload.url }}\" }, repeat: always }\n",
	})
	e.personPR(1) // PRs #1 and #2, on work items of their own
	e.personPR(2)

	e.receiveFrom("github",
		prEvent("checks:a1:failure", "github.checks.completed", 1),
		prEvent("checks:a2:failure", "github.checks.completed", 1),
		prEvent("checks:b1:failure", "github.checks.completed", 2))
	var runs []store.Run
	for _, ev := range []string{"github:acme/app#1:checks:a1:failure", "github:acme/app#1:checks:a2:failure", "github:acme/app#2:checks:b1:failure"} {
		d := e.decisionFrom("github", ev, "trg_slow")
		if d.Outcome != store.DecisionStarted {
			t.Fatalf("%s: %+v", ev, d)
		}
		runs = append(runs, e.wait(string(d.Run), store.RunSucceeded))
	}
	first, second, other := runs[0], runs[1], runs[2]
	if first.StartedAt.After(second.StartedAt) {
		first, second = second, first
	}
	if second.StartedAt.Before(first.EndedAt) {
		t.Errorf("runs on one work item overlapped: the second started %v, the first ended %v", second.StartedAt, first.EndedAt)
	}
	// #2's run didn't queue behind #1's: it started before both of those ended.
	if !other.StartedAt.Before(second.EndedAt) {
		t.Errorf("a run on another work item waited: started %v, #1's second ended %v", other.StartedAt, second.EndedAt)
	}
}
