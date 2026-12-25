package core_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/contracts/connector"
	"github.com/Yud/minimill/internal/contracts/store"
)

// An agent waiting for a blocking ticket with conditions: the blocker is ACME-1 on a fake Jira. A PR a run opened for it is
// a link of its work item. The run wakes when that PR is merged into its
// base branch, or the ticket is completed.

const ticketConfig = "connectors:\n  jira:\n    config: { base_url: \"https://example.atlassian.net\" }\n  github: {}\n"

const blockerURL = "https://example.atlassian.net/browse/ACME-1"

func withTicketEvents(e *env) {
	e.conns.events = map[string]connector.EventDef{"jira.issue.completed": {Resource: "issue"}, "jira.issue.assigned": {Query: "issues.assigned"}}
}

// waitTicket waits for the blocker, as the shipped prompt asks, then goes on.
func waitTicket(base, ticket string) string {
	return `
name: ship
workspace: { source: new_branch` + base + ` }
steps:
  - id: implement
    agent: implementer
    prompt: |
      first: call wait_for {"any":[{"event":"tracker.ticket.completed","on":"` + ticket + `"},{"event":"code_host.pr.merged","on":"` + ticket + `","if":"event.payload.base == run.base"}],"reason":"Waiting for the blocking ticket"}
      then: write used.txt yes
      then: call set_output {"summary":"went on"}
`
}

func newTicketEnv(t *testing.T, workflows map[string]string) *env {
	t.Helper()
	return newWaitEnvWith(t, ticketConfig, workflows, withTicketEvents)
}

// blocker makes the work item of the blocker's run, with the PRs it opened.
func (e *env) blocker(prs ...int) {
	e.t.Helper()
	ctx := context.Background()
	if err := e.st.Tx(ctx, func(q store.Querier) error {
		_, err := e.st.EnsureWorkItem(ctx, q, store.WorkItem{Key: "ACME-1", Project: e.projectID("app"), Source: "jira.issue.assigned", Links: []string{blockerURL}, CreatedAt: time.Now()}, true)
		return err
	}); err != nil {
		e.t.Fatal(err)
	}
	for _, n := range prs {
		e.openPR(n)
	}
}

// openPR links a PR to the blocker's work item, as a run opening it does.
func (e *env) openPR(n int) {
	e.t.Helper()
	ctx := context.Background()
	if err := e.st.Tx(ctx, func(q store.Querier) error {
		return e.st.LinkWorkItem(ctx, q, "ACME-1", []string{prRefOf(n)}, time.Now())
	}); err != nil {
		e.t.Fatal(err)
	}
}

func prRefOf(n int) string { return "github:acme/app#" + string(rune('0'+n)) }

// mergedInto is a PR's merged event, into a branch.
func mergedInto(n int, branch string) connector.Event {
	ev := prEvent("merged-into-"+branch, "github.pr.merged", n)
	ev.Payload, _ = json.Marshal(map[string]any{"key": prRefOf(n), "number": n, "base": branch})
	return ev
}

func completedEvent() connector.Event {
	p, _ := json.Marshal(map[string]any{"key": "ACME-1", "url": blockerURL})
	return connector.Event{ID: "jira:ACME-1:completed", Type: "jira.issue.completed", Resource: "jira:ACME-1", Links: []string{blockerURL}, OccurredAt: time.Now(), Payload: p}
}

// promptAfterWait is the prompt of the session that started after the wait.
func (e *env) promptAfterWait(run string) string {
	e.t.Helper()
	for _, l := range e.transcript(run, e.step(run, "implement").ID, 1) {
		if strings.HasPrefix(l, "2:prompt:") {
			return l
		}
	}
	e.t.Fatalf("no second session: %s", e.dump(run))
	return ""
}

func (e *env) stillWaiting(run string) {
	e.t.Helper()
	time.Sleep(300 * time.Millisecond)
	if r, _ := e.st.ReadModel().Run(context.Background(), store.RunID(run)); r.Status != store.RunWaiting {
		e.t.Fatalf("the run woke: %+v", r)
	}
}

// TestWaitTicketMergeFirst: the blocker's PR is merged into the run's base
// branch before the ticket is done. The agent is told which PR merged, and
// to treat the blocker as completed.
func TestWaitTicketMergeFirst(t *testing.T) {
	t.Parallel()
	e := newTicketEnv(t, map[string]string{"ship": waitTicket("", blockerURL)})
	e.blocker(7)
	run := e.startRun("ship", nil)
	w := e.agentWait(run)
	if w.Reason != "Waiting for the blocking ticket" || len(w.Conditions) != 2 || w.Conditions[0].On[0] != "jira:ACME-1" || w.Conditions[0].On[1] != blockerURL || w.RunValues["base"] != "main" {
		t.Fatalf("wait = %+v", w)
	}
	// Both are watched: the ticket, and the PR a run opened for it.
	e.waitFor("a watch on the ticket and on its PR", run, func() bool {
		var ticket, pr bool
		for _, p := range e.conns.pollsSoFar() {
			b, _ := json.Marshal(p.Watches)
			ticket = ticket || strings.Contains(string(b), `"resource":"jira:ACME-1"`)
			pr = pr || strings.Contains(string(b), `"resource":"github:acme/app#7"`)
		}
		return ticket && pr
	})
	e.receiveFrom("github", mergedInto(7, "main"))
	e.wait(run, store.RunSucceeded)
	p := e.promptAfterWait(run)
	if !strings.Contains(p, "github.pr.merged on github:acme/app#7") || !strings.Contains(p, `"base":"main"`) {
		t.Fatalf("prompt: %s", p)
	}
}

// TestWaitTicketCompletedFirst: the ticket is done, and no PR is merged.
// The key works as well as the address.
func TestWaitTicketCompletedFirst(t *testing.T) {
	t.Parallel()
	e := newTicketEnv(t, map[string]string{"ship": waitTicket("", "ACME-1")})
	e.blocker(7)
	run := e.startRun("ship", nil)
	e.agentWait(run)
	e.receiveFrom("jira", completedEvent())
	e.wait(run, store.RunSucceeded)
	if p := e.promptAfterWait(run); !strings.Contains(p, "jira.issue.completed on jira:ACME-1") {
		t.Fatalf("prompt: %s", p)
	}
}

// TestWaitTicketAlreadyHappened: either happened before the wait began, so
// the run goes on at once.
func TestWaitTicketAlreadyHappened(t *testing.T) {
	t.Parallel()
	t.Run("merged", func(t *testing.T) {
		t.Parallel()
		e := newTicketEnv(t, map[string]string{"ship": waitTicket("", "ACME-1")})
		e.blocker(7)
		e.receiveFrom("github", mergedInto(7, "main"))
		run := e.startRun("ship", nil)
		e.wait(run, store.RunSucceeded)
		if p := e.promptAfterWait(run); !strings.Contains(p, "It had already happened: github.pr.merged") {
			t.Fatalf("prompt: %s", p)
		}
	})
	t.Run("completed", func(t *testing.T) {
		t.Parallel()
		e := newTicketEnv(t, map[string]string{"ship": waitTicket("", "ACME-1")})
		e.receiveFrom("jira", completedEvent())
		run := e.startRun("ship", nil)
		e.wait(run, store.RunSucceeded)
		if p := e.promptAfterWait(run); !strings.Contains(p, "It had already happened: jira.issue.completed") {
			t.Fatalf("prompt: %s", p)
		}
	})
}

// TestWaitTicketPROpenedLater: a PR opened after the wait started counts.
// A merge of a PR that no run of the ticket opened doesn't wake the run, nor
// does a merge into another branch.
func TestWaitTicketPROpenedLater(t *testing.T) {
	t.Parallel()
	e := newTicketEnv(t, map[string]string{"ship": waitTicket("", "ACME-1")})
	e.blocker()
	run := e.startRun("ship", nil)
	e.agentWait(run)

	// Someone's PR, not one Minimill opened for the ticket.
	e.receiveFrom("github", mergedInto(9, "main"))
	e.stillWaiting(run)

	e.openPR(7)
	e.waitFor("a watch on the new PR", run, func() bool {
		for _, p := range e.conns.pollsSoFar() {
			if b, _ := json.Marshal(p.Watches); strings.Contains(string(b), `"resource":"github:acme/app#7"`) {
				return true
			}
		}
		return false
	})
	// Into another branch.
	e.receiveFrom("github", mergedInto(7, "release"))
	e.stillWaiting(run)

	e.receiveFrom("github", mergedInto(7, "main"))
	e.wait(run, store.RunSucceeded)
}

// TestWaitTicketBase: the PR must be merged into this run's base branch.
func TestWaitTicketBase(t *testing.T) {
	t.Parallel()
	e := newTicketEnv(t, map[string]string{"ship": waitTicket(", base: release", "ACME-1")})
	e.git(e.home+"/seed", "push", "--quiet", "origin", "origin/main:refs/heads/release")
	e.blocker(7)
	run := e.startRun("ship", nil)
	if w := e.agentWait(run); w.RunValues["base"] != "release" {
		t.Fatalf("wait = %+v", w)
	}
	e.receiveFrom("github", mergedInto(7, "main"))
	e.stillWaiting(run)
	e.receiveFrom("github", mergedInto(7, "release"))
	e.wait(run, store.RunSucceeded)
}

// TestWaitUnknown: an unknown resource, event or field in if is refused
// with what is valid, and the run isn't paused.
func TestWaitUnknown(t *testing.T) {
	t.Parallel()
	e := newTicketEnv(t, map[string]string{"ship": `
name: ship
workspace: { source: new_branch }
steps:
  - id: implement
    agent: implementer
    prompt: |
      call wait_for {"any":[{"event":"tracker.ticket.completed","on":"GONE-1"}],"reason":"a"}
      call wait_for {"any":[{"event":"tracker.ticket.completd","on":"ACME-1"}],"reason":"b"}
      call wait_for {"any":[{"event":"code_host.pr.merged","on":"ACME-1","if":"event.payload.bse == run.base"}],"reason":"c"}
      call wait_for {"any":[{"event":"code_host.pr.merged","on":"ACME-1","if":"event.payload.base == run.bse"}],"reason":"d"}
      call wait_for {"any":[{"event":"code_host.pr.merged","on":"ACME-1"}],"after":"1h","reason":"e"}
      call set_output {"summary":"refused"}
`})
	run := e.startRun("ship", nil)
	e.wait(run, store.RunSucceeded)
	var said string
	for _, l := range e.transcript(run, e.step(run, "implement").ID, 1) {
		said += l + "\n"
	}
	for _, want := range []string{
		`unknown resource "GONE-1"`, `jira issue (by its web address or key, or its reference, like jira:{key})`,
		`unknown event "tracker.ticket.completd"`, `code_host.pr.merged`,
		`event.payload has no field bse in code_host.pr.merged's payload; it has base, number, url`,
		`run has no field bse; it has base, id, workflow`,
		`not both`,
	} {
		if !strings.Contains(said, want) {
			t.Errorf("transcript lacks %s:\n%s", want, said)
		}
	}
	if ws, _ := e.st.ReadModel().RouteWaits(context.Background()); len(ws) != 0 {
		t.Fatalf("a refused wait started: %+v", ws)
	}
}

// TestWaitNewResourceType: a connector with a resource type and an event no
// other has can be waited on with no change to core. The event is about a
// widget the agent names by its reference.
func TestWaitNewResourceType(t *testing.T) {
	t.Parallel()
	e := newWaitEnvWith(t, "connectors:\n  widgets: {}\n", map[string]string{"ship": `
name: ship
workspace: { source: new_branch }
steps:
  - id: implement
    agent: implementer
    prompt: |
      first: call wait_for {"any":[{"event":"widgets.widget.done","on":"widget:w1","if":"event.payload.color == 'red'"}],"reason":"Waiting for the widget"}
      then: call set_output {"summary":"went on"}
`})
	run := e.startRun("ship", nil)
	e.agentWait(run)
	done := func(id, color string) connector.Event {
		p, _ := json.Marshal(map[string]any{"id": "w1", "color": color})
		return connector.Event{ID: "widgets:" + id, Type: "widgets.widget.done", Resource: "widget:w1", OccurredAt: time.Now(), Payload: p}
	}
	e.receiveFrom("widgets", done("blue", "blue"))
	e.stillWaiting(run)
	e.receiveFrom("widgets", done("red", "red"))
	e.wait(run, store.RunSucceeded)
	if p := e.promptAfterWait(run); !strings.Contains(p, "widgets.widget.done on widget:w1") || !strings.Contains(p, `"color":"red"`) {
		t.Fatalf("prompt: %s", p)
	}
}

// Two tickets, with the call the ticket-to-pr prompt asks for: ACME-2 is
// blocked by ACME-1. Its run waits, ACME-1's run opens a PR, and the merge
// of that PR wakes it, though ACME-1 isn't done.
func TestWaitTicketFlow(t *testing.T) {
	t.Parallel()
	const blocked = `
name: blocked
inputs:
  ticket: { type: string }
workspace: { source: new_branch }
steps:
  - id: implement
    agent: implementer
    prompt: |
      first: call wait_for {"any":[{"event":"tracker.ticket.completed","on":"` + blockerURL + `"},{"event":"code_host.pr.merged","on":"` + blockerURL + `","if":"event.payload.base == run.base"}],"reason":"Waiting for the blocking ticket"}
      then: call set_output {"summary":"went on"}
`
	e := newWaitEnvFiles(t, ticketConfig, map[string]string{"blocked": blocked, "ship": shipWorkflow}, map[string]string{
		".minimill/triggers.yaml": `
- { id: trg_ship, workflow: ship, project: app, on: { event: jira.issue.assigned, if: "event.payload.key == 'ACME-1'" }, work_item: { key: "{{ event.payload.key }}" }, inputs: { ticket: "{{ event.payload.key }}" } }
- { id: trg_work, workflow: blocked, project: app, on: { event: jira.issue.assigned, if: "event.payload.key == 'ACME-2'" }, work_item: { key: "{{ event.payload.key }}" }, inputs: { ticket: "{{ event.payload.key }}" } }
`}, withTicketEvents)
	assign := func(id, key string) connector.Event {
		ev := assigned(id, key)
		ev.Links = []string{"https://example.atlassian.net/browse/" + key}
		return ev
	}
	e.receive(assign("ev2", "ACME-2"))
	ds := e.decisions("ev2", 2)
	d := ds["trg_work"]
	second := string(d.Run)
	e.agentWait(second)

	e.receive(assign("ev1", "ACME-1"))
	first := string(e.decisions("ev1", 2)["trg_ship"].Run)
	e.wait(first, store.RunSucceeded)
	e.stillWaiting(second)

	e.receiveFrom("github", mergedInto(1, "main"))
	e.wait(second, store.RunSucceeded)
	if p := e.promptAfterWait(second); !strings.Contains(p, "github.pr.merged on github:acme/app#1") {
		t.Fatalf("prompt: %s", p)
	}
}
