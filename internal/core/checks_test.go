package core_test

import (
	"context"
	"encoding/json"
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

// Testing a trigger.

const changedTriggers = `
- { id: trg_todo, workflow: pick, project: app, on: { event: jira.issue.changed, if: "'status' in event.payload.changed_fields and event.payload.status == 'Todo'" }, inputs: { ticket: "{{ event.payload.url }}" } }
`

// changedTicket is a "changed" event, as what matches now reports it:
// changed_fields empty.
func changedTicket(id, key, status string, changed ...string) connector.Event {
	if changed == nil {
		changed = []string{}
	}
	p, _ := json.Marshal(map[string]any{"key": key, "url": "https://example.atlassian.net/browse/" + key, "status": status, "changed_fields": changed})
	return connector.Event{ID: id, Type: "jira.issue.changed", Resource: "jira:" + key, OccurredAt: time.Now(), Payload: p}
}

func newChangedEnv(t *testing.T, poll func() (connector.PollResult, error)) (*env, configc.Trigger) {
	e := newEnvWith(t, map[string]string{
		"work/app/.minimill/workflows/pick/workflow.yaml": fmt.Sprintf(echoWorkflow, "pick", "true"),
		".minimill/triggers.yaml":                         changedTriggers,
	}, false, func(e *env) {
		e.pollEvery = time.Hour
		e.conns.events = map[string]connector.EventDef{"jira.issue.changed": {Query: "issues.assigned"}}
	})
	e.conns.mu.Lock()
	e.conns.pollFn = func(_ base.Scope, ws []connector.Watch, _ connector.Cursor) (connector.PollResult, error) {
		if len(ws) == 1 && ws[0].Current {
			return poll()
		}
		return connector.PollResult{}, nil
	}
	e.conns.mu.Unlock()
	return e, e.reg.Triggers()[0]
}

func names(cs []corec.Check) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Name + ":" + c.Status
	}
	return out
}

func TestTriggerTest(t *testing.T) {
	t.Parallel()
	e, tr := newChangedEnv(t, func() (connector.PollResult, error) {
		return connector.PollResult{Events: []connector.Event{changedTicket("c1", "ACME-1", "Todo"), changedTicket("c2", "ACME-2", "Backlog")}}, nil
	})
	ctx := context.Background()

	res, err := e.core.TestTrigger(ctx, tr, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Sources) != 1 {
		t.Fatalf("sources = %+v", res.Sources)
	}
	src := res.Sources[0]
	if src.Connector != "jira" || src.Account != "sam-rivera" || src.Count != 2 || src.Query != "issues.assigned" || src.Error != "" || src.AskedAt.IsZero() {
		t.Fatalf("source = %+v", src)
	}
	// As what matches now reports them, nothing changed: if: fails, and
	// the rest isn't reached.
	if len(res.Tickets) != 2 || res.Tickets[0].Runs || res.Tickets[0].Reason != "if: didn't match" {
		t.Fatalf("tickets = %+v", res.Tickets)
	}
	want := []string{"config:passed", "age:passed", "if:failed", "work_item:not_reached", "repeat:not_reached", "when:not_reached", "inputs:not_reached"}
	if got := names(res.Tickets[0].Checks); !slices.Equal(got, want) {
		t.Fatalf("checks = %v", got)
	}
	cond := res.Tickets[0].Checks[2]
	if cond.Expr != tr.On.If || cond.Values["event.payload.status"] != "Todo" || fmt.Sprint(cond.Values["event.payload.changed_fields"]) != "[]" {
		t.Fatalf("if check = %+v", cond)
	}

	// Pretending status changed: ACME-1 would run, ACME-2 wouldn't.
	res, err = e.core.TestTrigger(ctx, tr, []string{"status"})
	if err != nil {
		t.Fatal(err)
	}
	one, two := res.Tickets[0], res.Tickets[1]
	want = []string{"config:passed", "age:passed", "if:passed", "work_item:passed", "repeat:passed", "when:passed", "inputs:passed"}
	if !one.Runs || one.WorkItem != "ACME-1" || !slices.Equal(names(one.Checks), want) {
		t.Fatalf("ACME-1 = %+v", one)
	}
	if wi := one.Checks[3]; wi.Values["key"] != "ACME-1" || wi.Values["new"] != true {
		t.Fatalf("work item check = %+v", wi)
	}
	if in := one.Checks[6]; in.Values["ticket"] != "https://example.atlassian.net/browse/ACME-1" {
		t.Fatalf("inputs check = %+v", in)
	}
	if two.Runs || two.Reason != "if: didn't match" {
		t.Fatalf("ACME-2 = %+v", two)
	}
	// A dry run makes no work item.
	if _, err := e.st.ReadModel().WorkItem(ctx, "ACME-1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("work item made by a dry run: %v", err)
	}
}

func TestTriggerTestSourceError(t *testing.T) {
	t.Parallel()
	e, tr := newChangedEnv(t, func() (connector.PollResult, error) {
		return connector.PollResult{}, errors.New("jira says 401")
	})
	res, err := e.core.TestTrigger(context.Background(), tr, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Sources) != 1 || res.Sources[0].Error != "jira says 401" || res.Sources[0].Account != "" || len(res.Tickets) != 0 {
		t.Fatalf("test = %+v", res)
	}
	// Running what matches now fails as a whole.
	if _, err := e.core.RunCurrent(context.Background(), tr, []string{"c1"}); err == nil {
		t.Fatal("run current: no error")
	}
}

// TestDecisionChecks: a real decision keeps every check, the same ones a
// dry run of the event makes, plus the switch and the start.
func TestDecisionChecks(t *testing.T) {
	t.Parallel()
	e, tr := newChangedEnv(t, func() (connector.PollResult, error) {
		return connector.PollResult{Events: []connector.Event{changedTicket("c1", "ACME-1", "Todo", "status")}}, nil
	})
	ctx := context.Background()
	dry, err := e.core.TestTrigger(ctx, tr, nil)
	if err != nil || len(dry.Tickets) != 1 || !dry.Tickets[0].Runs {
		t.Fatalf("dry run = %+v, %v", dry, err)
	}

	e.receive(changedTicket("ev1", "ACME-1", "Todo", "status"), changedTicket("ev2", "ACME-2", "Backlog", "status"))
	started := e.decisions("ev1", 1)["trg_todo"]
	skipped := e.decisions("ev2", 1)["trg_todo"]
	if started.Outcome != store.DecisionStarted || skipped.Outcome != store.DecisionSkipped {
		t.Fatalf("decisions: %+v %+v", started, skipped)
	}
	var cs []corec.Check
	if err := json.Unmarshal(started.Checks, &cs); err != nil {
		t.Fatalf("checks %s: %v", started.Checks, err)
	}
	want := append([]string{"on:passed"}, names(dry.Tickets[0].Checks)...)
	want = append(want, "start:passed")
	if got := names(cs); !slices.Equal(got, want) {
		t.Fatalf("real checks = %v, want %v", got, want)
	}
	if last := cs[len(cs)-1]; last.Run != string(started.Run) {
		t.Fatalf("start check = %+v, run %s", last, started.Run)
	}
	if err := json.Unmarshal(skipped.Checks, &cs); err != nil {
		t.Fatal(err)
	}
	want = []string{"on:passed", "config:passed", "age:passed", "if:failed", "work_item:not_reached", "repeat:not_reached", "when:not_reached", "inputs:not_reached", "start:not_reached"}
	if got := names(cs); !slices.Equal(got, want) || skipped.Reason != "if: didn't match" {
		t.Fatalf("skipped checks = %v (%s)", got, skipped.Reason)
	}

	// The trigger's latest decisions, newest first.
	ds, err := e.st.ReadModel().TriggerDecisions(ctx, "trg_todo", 20)
	if err != nil || len(ds) != 2 || ds[0].Checks == nil {
		t.Fatalf("trigger decisions = %+v, %v", ds, err)
	}
	e.wait(string(started.Run), store.RunSucceeded)
}

// TestTicketTriggerByLink: a ticket's event with match: links (as an older
// chief drafted it) skips every event: saving says so, and a test shows
// the work item check failing.
func TestTicketTriggerByLink(t *testing.T) {
	t.Parallel()
	e, tr := newChangedEnv(t, func() (connector.PollResult, error) {
		return connector.PollResult{Events: []connector.Event{changedTicket("c1", "ACME-1", "Todo", "status")}}, nil
	})
	tr.WorkItem = configc.WorkItemRule{Match: "links"}
	ctx := context.Background()
	c, err := e.core.CheckTrigger(ctx, tr)
	if err != nil || len(c.Problems) != 1 || c.Problems[0].Field != "work_item.match" || !strings.Contains(c.Problems[0].Message, "remove match: links") {
		t.Fatalf("check: %+v, %v", c, err)
	}
	res, err := e.core.TestTrigger(ctx, tr, nil)
	if err != nil || len(res.Tickets) != 1 {
		t.Fatalf("test: %+v, %v", res, err)
	}
	if got := res.Tickets[0].Reason; got != "no open work item is linked to jira:ACME-1" {
		t.Fatalf("reason = %q", got)
	}
}
