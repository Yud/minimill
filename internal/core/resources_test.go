package core_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
)

// Resources a run created, and notices from any step.

const reportWorkflow = `name: report
inputs:
  ticket: { type: string }
workspace: { source: new_branch }
steps:
  - id: write
    shell: 'true'
    creates:
      - title: "Report for {{ inputs.ticket }}"
        url: "https://example.com/{{ inputs.ticket }}?exit={{ steps.write.output.exit_code }}"
    notify:
      title: "Report for {{ inputs.ticket }} is ready"
      body: "**Done**"
      link: "https://example.com/{{ inputs.ticket }}"
`

const badLinkWorkflow = `name: badlink
inputs:
  ticket: { type: string }
workspace: { source: new_branch }
steps:
  - id: write
    shell: 'true'
    creates: [{ title: r, url: "http://example.com/{{ inputs.ticket }}" }]
  - id: never
    shell: 'true'
`

const labelledPRWorkflow = `name: labelled
inputs:
  ticket: { type: string }
workspace: { source: new_branch }
steps:
  - id: pr
    action: github.pr.open
    with: { repo: acme/app, head: feature, base: main, title: x }
    creates: [{ title: "Fix for {{ inputs.ticket }}", url: "{{ steps.pr.output.url }}" }]
`

func newResourcesEnv(t *testing.T) *env {
	t.Helper()
	return newEnv(t, map[string]string{
		"work/.minimill.yaml":                                 "connectors:\n  github: {}\n",
		"work/app/.minimill/workflows/ship/workflow.yaml":     shipWorkflow,
		"work/app/.minimill/workflows/report/workflow.yaml":   reportWorkflow,
		"work/app/.minimill/workflows/badlink/workflow.yaml":  badLinkWorkflow,
		"work/app/.minimill/workflows/labelled/workflow.yaml": labelledPRWorkflow,
	})
}

func (e *env) startOn(workflow string) string {
	e.t.Helper()
	id, err := e.core.StartRun(context.Background(), corec.StartRun{Project: "app", Workflow: workflow, Inputs: map[string]any{"ticket": "ACME-1"}})
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *env) resources(run string) []store.Resource {
	e.t.Helper()
	rs, err := e.st.ReadModel().Resources(context.Background(), store.ResourceFilter{Runs: []store.RunID{store.RunID(run)}})
	if err != nil {
		e.t.Fatal(err)
	}
	return rs
}

func TestResourcesCreated(t *testing.T) {
	t.Parallel()
	e := newResourcesEnv(t)

	// From the action's manifest: pr.open creates a pr, titled "PR #{number}".
	id := e.startOn("ship")
	e.wait(id, store.RunSucceeded)
	if rs := e.resources(id); len(rs) != 1 || rs[0].Ref != "github:acme/app#1" || rs[0].Title != "PR #1" ||
		rs[0].URL != "https://github.com/acme/app/pull/1" || rs[0].Step == 0 {
		t.Fatalf("ship's resources = %+v", rs)
	}

	// A step's own creates: on an action replaces the manifest's title,
	// and keeps its ref, since the URL is the action's.
	id = e.startOn("labelled")
	e.wait(id, store.RunSucceeded)
	if rs := e.resources(id); len(rs) != 1 || rs[0].Ref != "github:acme/app#2" || rs[0].Title != "Fix for ACME-1" {
		t.Fatalf("labelled's resources = %+v", rs)
	}

	// creates: and notify: on a shell step, reading its own output.
	id = e.startOn("report")
	e.wait(id, store.RunSucceeded)
	if rs := e.resources(id); len(rs) != 1 || rs[0].Ref != "" || rs[0].Title != "Report for ACME-1" || rs[0].URL != "https://example.com/ACME-1?exit=0" {
		t.Fatalf("report's resources = %+v", rs)
	}
	items, err := e.st.ReadModel().Inbox(context.Background(), store.InboxFilter{Run: store.RunID(id)})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Kind != store.InboxNotice || items[0].Title != "Report for ACME-1 is ready" || items[0].Status != store.InboxOpen {
		t.Fatalf("inbox = %+v", items)
	}
	var body struct {
		Message, Body, Link string
		Step                int64
	}
	if err := json.Unmarshal(items[0].Body, &body); err != nil || body.Link != "https://example.com/ACME-1" || body.Body != "**Done**" || body.Step != int64(items[0].Step) {
		t.Fatalf("notice body = %s (%v)", items[0].Body, err)
	}

	// A link that isn't https fails the step, and the run stops there.
	id = e.startOn("badlink")
	r := e.wait(id, store.RunFailed)
	if !strings.Contains(r.Error, "isn't an https link") {
		t.Fatalf("error = %q", r.Error)
	}
	steps, err := e.st.ReadModel().Steps(context.Background(), store.RunID(id))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range steps {
		if s.StepID == "write" && (s.Status != store.StepFailed || s.ID != r.FailedStep) {
			t.Fatalf("write = %+v, failed step %d", s, r.FailedStep)
		}
		if s.StepID == "never" {
			t.Fatalf("a step after the failure ran: %+v", s)
		}
	}
	if rs := e.resources(id); len(rs) != 0 {
		t.Fatalf("badlink's resources = %+v", rs)
	}
}
