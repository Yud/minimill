package core_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Yud/minimill/internal/contracts/store"
)

// Interfaces: a workflow calls tracker.ticket.get and
// code_host.pr.open, and a trigger names code_host.checks.completed; the
// project's connectors that implement them serve them.

const shipByInterface = `name: ship
inputs:
  ticket: { type: string }
workspace: { source: new_branch }
steps:
  - id: ticket
    action: tracker.ticket.get
    with: { key: "{{ inputs.ticket }}" }
  - id: pr
    action: code_host.pr.open
    with: { repo: acme/app, head: feature, base: main, title: "{{ steps.ticket.output.summary }}" }
`

const interfaceTriggers = `
- { id: trg_ship, workflow: ship, project: app, on: { event: jira.issue.assigned }, work_item: { key: "{{ event.payload.key }}" }, inputs: { ticket: "{{ event.payload.key }}" } }
- { id: trg_fix, workflow: fixup, project: app, on: { event: code_host.checks.completed, if: "event.payload.conclusion == 'failure'" }, work_item: { match: links }, inputs: { ticket: "{{ event.payload.url }}" }, repeat: always }
`

func TestInterfaces(t *testing.T) {
	t.Parallel()
	e := newEnv(t, map[string]string{
		"work/.minimill.yaml":                              "connectors:\n  jira:\n    config: { base_url: \"https://example.atlassian.net\" }\n  github: {}\n",
		"work/app/.minimill/workflows/ship/workflow.yaml":  shipByInterface,
		"work/app/.minimill/workflows/fixup/workflow.yaml": strings.Replace(fmt.Sprintf(echoWorkflow, "fixup", "true"), "new_branch", "work_item", 1),
		".minimill/triggers.yaml":                          interfaceTriggers,
	})

	// The ticket is read from jira, the only tracker, and the PR opened
	// on github, the only code host.
	e.receive(assigned("ev1", "ACME-1"))
	d := e.decisions("ev1", 1)["trg_ship"]
	e.wait(string(d.Run), store.RunSucceeded)
	e.conns.mu.Lock()
	reads, prs := e.conns.calls, e.conns.prs
	e.conns.mu.Unlock()
	if reads != 1 || prs != 1 {
		t.Fatalf("reads %d, PRs %d", reads, prs)
	}
	if w := e.workItem("ACME-1"); !slices.Contains(w.Links, "github:acme/app#1") {
		t.Fatalf("work item = %+v", w)
	}
	// Each step records the operation it named and what served it.
	served := map[string]string{}
	ss, _ := e.st.ReadModel().Steps(context.Background(), d.Run)
	for _, s := range ss {
		if s.Action != "" {
			served[s.Action] = s.ServedBy
		}
	}
	if served["tracker.ticket.get"] != "jira.issue.get" || served["code_host.pr.open"] != "github.pr.open" {
		t.Fatalf("served = %v", served)
	}

	// GitHub's own checks event reaches the trigger on the interface's,
	// on a PR whose work item no run owns.
	w := e.personPR(1)
	e.receiveFrom("github", prEvent("checks:a1:failure", "github.checks.completed", 1))
	if d := e.decisionFrom("github", "github:acme/app#1:checks:a1:failure", "trg_fix"); d.Outcome != store.DecisionStarted || d.WorkItem != w.Key {
		t.Fatalf("decision = %+v", d)
	}
}
