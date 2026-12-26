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
	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
	corec "github.com/Yud/minimill/internal/contracts/core"
)

func newCheckEnv(t *testing.T) *env {
	t.Helper()
	return newEnvWith(t, map[string]string{
		"work/app/.minimill/workflows/pick/workflow.yaml":   fmt.Sprintf(echoWorkflow, "pick", "true"),
		"work/app/.minimill/workflows/withid/workflow.yaml": "id: wf_aaaaaaaaaaaaaaaa\n" + fmt.Sprintf(echoWorkflow, "withid", "true"),
		".minimill/triggers.yaml":                           "- { id: trg_pick, workflow: pick, project: app, on: { event: jira.issue.assigned }, work_item: { key: k }, inputs: { ticket: x } }\n",
	}, false, func(e *env) {
		e.pollEvery = time.Hour
		e.conns.events = map[string]connector.EventDef{
			// As in the real manifest: a query's event names its resource too.
			"jira.issue.assigned": {Query: "issues.assigned", Resource: "issue", Description: "assigned to you",
				Example: json.RawMessage(`{"key":"ACME-9","url":"https://x/ACME-9","labels":["agent-ready"]}`)},
			"jira.issue.closed": {},
			// Reported only by a resource's watch: matched by link.
			"jira.issue.linked": {Resource: "issue"},
		}
	})
}

func trigger(event, cond string, inputs map[string]string) configc.Trigger {
	return configc.Trigger{ID: "trg_new", Enabled: true, Workflow: "pick", Project: "app", On: configc.TriggerOn{Event: event, If: cond},
		WorkItem: configc.WorkItemRule{Key: "jira:{{ event.payload.key }}", Create: true}, Inputs: inputs}
}

func problemsText(c corec.TriggerCheck) string {
	var b strings.Builder
	for _, p := range c.Problems {
		fmt.Fprintf(&b, "%s: %s\n", p.Field, p.Message)
	}
	return b.String()
}

func TestCheckTrigger(t *testing.T) {
	t.Parallel()
	e := newCheckEnv(t)
	ctx := context.Background()

	// Tried on the connector's example before any real event.
	c, err := e.core.CheckTrigger(ctx, trigger("jira.issue.assigned", "'agent-ready' in event.payload.labels", map[string]string{"ticket": "{{ event.payload.url }}"}))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Problems) != 0 || !c.Example || !c.Runs || c.WorkItem != "jira:ACME-9" || c.Inputs["ticket"] != "https://x/ACME-9" {
		t.Fatalf("check = %+v\n%s", c, problemsText(c))
	}

	// The GUI and the chief name the workflow by id until it's saved.
	byID := trigger("jira.issue.assigned", "", map[string]string{"ticket": "{{ event.payload.url }}"})
	byID.Workflow = "wf_aaaaaaaaaaaaaaaa"
	if c, _ = e.core.CheckTrigger(ctx, byID); len(c.Problems) != 0 || !c.Runs {
		t.Errorf("by id: %+v\n%s", c, problemsText(c))
	}

	// Against the manifest: an event it doesn't have, one triggers can't
	// use, and a field the payload doesn't have.
	c, _ = e.core.CheckTrigger(ctx, trigger("jira.issue.nope", "", nil))
	if !strings.Contains(problemsText(c), "on.event: connector jira has no event jira.issue.nope; it has jira.issue.assigned, jira.issue.closed") {
		t.Errorf("unknown event:\n%s", problemsText(c))
	}
	c, _ = e.core.CheckTrigger(ctx, trigger("jira.issue.closed", "", nil))
	if !strings.Contains(problemsText(c), "can't start runs yet") {
		t.Errorf("no query:\n%s", problemsText(c))
	}
	c, _ = e.core.CheckTrigger(ctx, trigger("jira.issue.assigned", "event.payload.priority == 'high'", nil))
	if !strings.Contains(problemsText(c), "on.if: ") || c.Runs {
		t.Errorf("missing field:\n%s", problemsText(c))
	}

	// Once a real event arrived, it's tried on that.
	e.receive(assigned("ev1", "ACME-1"))
	c, _ = e.core.CheckTrigger(ctx, trigger("jira.issue.assigned", "'agent-ready' in event.payload.labels", map[string]string{"ticket": "{{ event.payload.url }}"}))
	if c.Example || c.Event == nil || c.Event.ID != "ev1" || c.Runs || c.Reason != "if: didn't match" {
		t.Fatalf("real event: %+v\n%s", c, problemsText(c))
	}
}

func TestConnectors(t *testing.T) {
	t.Parallel()
	e := newCheckEnv(t)
	ctx := context.Background()
	e.receive(assigned("ev1", "ACME-1"))
	sums, err := e.core.Connectors(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(sums) != 1 || sums[0].Name != "jira" || sums[0].Scope != e.scope() || sums[0].Triggers != 1 || sums[0].EventsLastDay != 1 ||
		len(sums[0].Projects) != 1 || sums[0].Projects[0] != "app" {
		t.Fatalf("summaries = %+v", sums)
	}
	d, err := e.core.Connector(ctx, "jira", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Events) != 3 || d.Events[0].Type != "jira.issue.assigned" || d.Events[0].Latest == nil || d.Events[0].Latest.ID != "ev1" ||
		d.Events[1].Latest != nil || len(d.Scopes) != 1 {
		t.Fatalf("detail = %+v", d)
	}
	// Resource tells the GUI and the chief to match by link: only for an
	// event no query reports. A ticket's trigger gives a key.
	if d.Events[0].Resource != "" || d.Events[2].Type != "jira.issue.linked" || d.Events[2].Resource != "issue" {
		t.Errorf("resources: %q, %s %q", d.Events[0].Resource, d.Events[2].Type, d.Events[2].Resource)
	}
}

// TestCheckInterfaceTrigger checks a trigger on an interface event: the project's connectors implementing it decide.
func TestCheckInterfaceTrigger(t *testing.T) {
	t.Parallel()
	e := newCheckEnv(t)
	ctx := context.Background()
	repo := e.reg.Projects()[0].Path
	trigger := func(event, cond string, inputs map[string]string) configc.Trigger {
		t := trigger(event, cond, inputs)
		t.Repo = repo
		return t
	}

	c, err := e.core.CheckTrigger(ctx, trigger("tracker.ticket.assigned", "", map[string]string{"ticket": "{{ event.payload.url }}"}))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Problems) != 0 || !c.Example || !c.Runs || c.Event.Type != "jira.issue.assigned" {
		t.Fatalf("check = %+v\n%s", c, problemsText(c))
	}

	c, _ = e.core.CheckTrigger(ctx, trigger("tracker.ticket.nope", "", nil))
	if !strings.Contains(problemsText(c), "on.event: interface tracker has no event ticket.nope; it has ticket.assigned, ticket.changed, ticket.commented, ticket.completed, ticket.created") {
		t.Errorf("unknown event:\n%s", problemsText(c))
	}

	withParams := trigger("tracker.ticket.assigned", "", nil)
	withParams.On.With = map[string]any{"jql": "project = ACME"}
	c, _ = e.core.CheckTrigger(ctx, withParams)
	if !strings.Contains(problemsText(c), "on.with: tracker.ticket.assigned takes no parameters") {
		t.Errorf("with:\n%s", problemsText(c))
	}

	c, _ = e.core.CheckTrigger(ctx, trigger("code_host.checks.completed", "", nil))
	if !strings.Contains(problemsText(c), "project: no connector configured for project app implements code_host.checks.completed") {
		t.Errorf("no code host:\n%s", problemsText(c))
	}
}

// TestConnectorOfProject: a project's own connector that nothing
// configures yet is described when the project is given, by id or name.
func TestConnectorOfProject(t *testing.T) {
	t.Parallel()
	e := newCheckEnv(t)
	ctx := context.Background()
	e.conns.onlyIn = map[string]base.Scope{"placeholder": base.Scope(filepath.Join(e.home, "work", "app"))}
	if _, err := e.core.Connector(ctx, "placeholder", ""); err == nil {
		t.Error("no project: found the project's own connector")
	}
	if _, err := e.core.Connector(ctx, "placeholder", "nope"); err == nil {
		t.Error("unknown project: found the project's own connector")
	}
	d, err := e.core.Connector(ctx, "placeholder", "app")
	if err != nil || d.Name != "placeholder" {
		t.Errorf("project app: %+v %v", d, err)
	}
	if d, err := e.core.Connector(ctx, "jira", "app"); err != nil || d.Name != "jira" {
		t.Errorf("jira with project app: %+v %v", d, err)
	}
}

// TestProjectRepoTrigger: an event about the project's repo takes the
// repo from the project, and the branch too unless the trigger gives one.
func TestProjectRepoTrigger(t *testing.T) {
	t.Parallel()
	start := func(t *testing.T, remote, settings, with string) *env {
		return newEnvWith(t, map[string]string{
			"work/.minimill.yaml":                             "connectors:\n  github: {}\n",
			"work/app/.minimill.yaml":                         settings,
			"work/app/.minimill/workflows/pick/workflow.yaml": fmt.Sprintf(echoWorkflow, "pick", "true"),
			".minimill/triggers.yaml":                         "- { id: trg_pull, workflow: pick, project: app, on: { event: code_host.branch.updated" + with + " }, work_item: { key: \"{{ event.id }}\" }, inputs: { ticket: x } }\n",
		}, false, func(e *env) { e.pollEvery, e.ws.remote = 50*time.Millisecond, remote })
	}
	const remote = "git@github.com:acme/app.git"

	for _, tc := range []struct{ name, settings, with, want string }{
		{"the repo's default branch", "", "", `{"repo":"acme/app"}`},
		{"the settings' base branch", "base: dev\n", "", `{"branch":"dev","repo":"acme/app"}`},
		{"the trigger's branch", "base: dev\n", ", with: { branch: v2 }", `{"branch":"v2","repo":"acme/app"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := start(t, remote, tc.settings, tc.with)
			var got string
			for deadline := time.Now().Add(5 * time.Second); got == "" && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
				e.conns.mu.Lock()
				for _, p := range e.conns.polls {
					for _, w := range p.Watches {
						got = string(w.Input)
					}
				}
				e.conns.mu.Unlock()
			}
			if got != tc.want {
				t.Errorf("watched %s, want %s", got, tc.want)
			}
		})
	}

	ctx := context.Background()
	check := func(e *env, event string, with map[string]any) string {
		t.Helper()
		tr := trigger(event, "", map[string]string{"ticket": "{{ event.payload.sha }}"})
		tr.WorkItem = configc.WorkItemRule{Create: true} // no key: each event is its own
		tr.Repo = e.reg.Projects()[0].Path
		tr.On.With = with
		c, err := e.core.CheckTrigger(ctx, tr)
		if err != nil {
			t.Fatal(err)
		}
		return problemsText(c)
	}
	e := start(t, remote, "", "")
	for _, event := range []string{"code_host.branch.updated", "github.branch.updated"} {
		for _, with := range []map[string]any{nil, {"branch": "main"}} {
			if got := check(e, event, with); got != "" {
				t.Errorf("%s %v: %s", event, with, got)
			}
		}
		if got := check(e, event, map[string]any{"repo": "acme/other"}); !strings.Contains(got, "additional properties 'repo' not allowed") {
			t.Errorf("%s with a repo: %q", event, got)
		}
	}
	if got := check(start(t, "/a/folder", "", ""), "code_host.branch.updated", nil); !strings.Contains(got, "project: project app: its origin remote isn't a repo on a code host") {
		t.Errorf("no remote: %q", got)
	}

	// The GUI and the chief learn the parameters from the event.
	d, err := e.core.Connector(ctx, "github", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range d.Events {
		in := string(ev.InterfaceInput)
		if strings.Contains(in, `"branch"`) != (ev.Type == "github.branch.updated") || strings.Contains(in, `"repo"`) {
			t.Errorf("%s: interface input %s", ev.Type, in)
		}
	}
}
