package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
	"github.com/Yud/minimill/internal/contracts/store"
	"github.com/Yud/minimill/internal/core"
)

// Query parameters: a watch per
// query and parameters, and events only for the triggers on their watch.

const searchSchema = `{"type": "object", "additionalProperties": false, "required": ["jql"], "properties": {"jql": {"type": "string", "minLength": 1}}}`

func newSearchEnv(t *testing.T, triggers string) *env {
	t.Helper()
	return newEnvWith(t, map[string]string{
		"work/app/.minimill/workflows/pick/workflow.yaml": fmt.Sprintf(echoWorkflow, "pick", "true"),
		".minimill/triggers.yaml":                         triggers,
	}, false, func(e *env) {
		e.pollEvery = time.Hour
		e.conns.events = map[string]connector.EventDef{
			"jira.issue.assigned": {Query: "issues.assigned"},
			"jira.search.matched": {Query: "issues.search", Example: json.RawMessage(`{"key":"ACME-9","url":"https://x/ACME-9"}`)},
		}
		e.conns.queries = map[string]connector.Operation{"issues.search": {InputSchema: json.RawMessage(searchSchema)}}
	})
}

const searchTriggers = `
- { id: trg_acme, workflow: pick, project: app, on: { event: jira.search.matched, with: { jql: project = ACME } }, work_item: { key: k }, inputs: { ticket: x } }
- { id: trg_acme2, workflow: pick, project: app, on: { event: jira.search.matched, with: { jql: project = ACME } }, work_item: { key: k }, inputs: { ticket: x }, enabled: false }
- { id: trg_beta, workflow: pick, project: app, on: { event: jira.search.matched, with: { jql: project = BETA } }, work_item: { key: k }, inputs: { ticket: x }, enabled: false }
- { id: trg_mine, workflow: pick, project: app, on: { event: jira.issue.assigned }, work_item: { key: k }, inputs: { ticket: x }, enabled: false }
`

func matched(id, key, watch string) connector.Event {
	p, _ := json.Marshal(map[string]any{"key": key, "url": "https://x/" + key})
	return connector.Event{ID: id, Type: "jira.search.matched", Resource: "jira:" + key, OccurredAt: time.Now(), Payload: p, Watches: []string{watch}}
}

func TestWatchPerParameters(t *testing.T) {
	t.Parallel()
	e := newSearchEnv(t, searchTriggers)
	acme := core.WatchID("issues.search", map[string]any{"jql": "project = ACME"})
	beta := core.WatchID("issues.search", map[string]any{"jql": "project = BETA"})
	if acme == beta || !strings.HasPrefix(acme, "issues.search#") || core.WatchID("issues.assigned", nil) != "issues.assigned" {
		t.Fatalf("watch ids %q %q", acme, beta)
	}

	// Triggers with the same parameters share a watch.
	e.core.PollNow("jira")
	var polled []connector.Watch
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) && polled == nil; time.Sleep(20 * time.Millisecond) {
		e.conns.mu.Lock()
		if len(e.conns.polls) > 0 {
			polled = e.conns.polls[0].Watches
		}
		e.conns.mu.Unlock()
	}
	ids := map[string]connector.Watch{}
	for _, w := range polled {
		ids[w.ID] = w
	}
	if len(polled) != 3 || string(ids[acme].Input) != `{"jql":"project = ACME"}` || ids[acme].Query != "issues.search" || ids["issues.assigned"].Input != nil {
		t.Fatalf("watches = %+v", polled)
	}

	// ACME's event goes to ACME's triggers, not BETA's; an event that
	// names no watch goes to every trigger on its type.
	e.receive(matched("ev1", "ACME-1", acme))
	ds := e.decisions("ev1", 2)
	if _, ok := ds["trg_beta"]; ok {
		t.Fatalf("BETA's trigger saw ACME's event: %+v", ds)
	}
	ev := matched("ev2", "X-1", "")
	ev.Watches = nil
	e.receive(ev)
	if ds := e.decisions("ev2", 3); ds["trg_beta"].Outcome != store.DecisionSkipped {
		t.Fatalf("no watches: %+v", ds)
	}
	stored, err := e.st.ReadModel().ConnectorEvent(context.Background(), core.EventScope(e.scope(), "jira"), "ev1")
	if err != nil || len(stored.Watches) != 1 || stored.Watches[0] != acme {
		t.Fatalf("stored = %+v, %v", stored, err)
	}
}

func TestCheckWith(t *testing.T) {
	t.Parallel()
	e := newSearchEnv(t, "[]\n")
	ctx := context.Background()
	tr := func(event string, with map[string]any) configc.Trigger {
		return configc.Trigger{Workflow: "pick", Project: "app", On: configc.TriggerOn{Event: event, With: with},
			WorkItem: configc.WorkItemRule{Key: "{{ event.payload.key }}"}, Inputs: map[string]string{"ticket": "{{ event.payload.key }}"}}
	}
	c, err := e.core.CheckTrigger(ctx, tr("jira.search.matched", map[string]any{"jql": "project = ACME"}))
	if err != nil || len(c.Problems) != 0 || !c.Runs {
		t.Fatalf("good: %+v, %v", c, err)
	}
	for _, tc := range []struct {
		event string
		with  map[string]any
		want  string
	}{
		{"jira.search.matched", nil, "missing property 'jql'"},
		{"jira.search.matched", map[string]any{"jql": "x", "max": 3}, "additional properties 'max' not allowed"},
		{"jira.issue.assigned", map[string]any{"jql": "x"}, "issues.assigned's parameters: it takes none"},
	} {
		c, _ := e.core.CheckTrigger(ctx, tr(tc.event, tc.with))
		if !strings.Contains(problemsText(c), "on.with: ") || !strings.Contains(problemsText(c), tc.want) {
			t.Errorf("%s %v: %s", tc.event, tc.with, problemsText(c))
		}
	}

	// It's tried on an event from its own watch, not another search's.
	beta := core.WatchID("issues.search", map[string]any{"jql": "project = BETA"})
	e.receive(matched("ev1", "BETA-1", beta))
	c, _ = e.core.CheckTrigger(ctx, tr("jira.search.matched", map[string]any{"jql": "project = ACME"}))
	if !c.Example {
		t.Fatalf("tried on another watch's event: %+v", c.Event)
	}
	c, _ = e.core.CheckTrigger(ctx, tr("jira.search.matched", map[string]any{"jql": "project = BETA"}))
	if c.Example || c.WorkItem != "BETA-1" {
		t.Fatalf("not tried on its own: %+v", c)
	}
}
