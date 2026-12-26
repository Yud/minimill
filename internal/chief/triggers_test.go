package chief_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/chief"
	configc "github.com/Yud/minimill/internal/contracts/config"
	corec "github.com/Yud/minimill/internal/contracts/core"
)

// triggerRoutes answers the triggers and connectors API, as the daemon
// would: one connector, jira, and a version for the whole triggers file.
func (a *fakeAPI) triggerRoutes(r *http.Request, body []byte, reply func(int, any)) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	version := func() string { return fmt.Sprintf("t%d", a.tver) }
	find := func(id string) int {
		for i, t := range a.triggers {
			if t.ID == id {
				return i
			}
		}
		return -1
	}
	// resolve names the workflow by name, with its id, as read back.
	resolve := func(t configc.Trigger) configc.Trigger {
		for name, wf := range a.wfs {
			if wf.id != "" && (t.Workflow == wf.id || t.Workflow == name) {
				t.Workflow, t.WorkflowID = name, wf.id
			}
		}
		t.Source = configc.Position{File: "triggers.yaml", Line: 1}
		return t
	}
	var edit struct {
		Trigger configc.Trigger `json:"trigger"`
		Version string          `json:"version"`
		Restore bool            `json:"restore"`
	}
	_ = json.Unmarshal(body, &edit)
	stale := func(v string) bool {
		if v != version() {
			reply(409, map[string]any{"error": "triggers.yaml changed since you read it"})
			return true
		}
		return false
	}
	id, byID := strings.CutPrefix(r.URL.Path, "/api/triggers/")
	switch {
	case r.Method == "GET" && r.URL.Path == "/api/triggers":
		reply(200, map[string]any{"version": version(), "triggers": a.triggers})
	case r.Method == "POST" && r.URL.Path == "/api/triggers/check":
		var c corec.TriggerCheck
		switch t := edit.Trigger; {
		case (strings.HasPrefix(t.On.Event, "github.") || strings.HasPrefix(t.On.Event, "code_host.")) && (t.WorkItem.Match != "links" || t.WorkItem.Key != ""):
			c.Problems = append(c.Problems, corec.CheckProblem{Field: "work_item.match", Message: "a PR event finds its work item by link"})
		case !strings.HasPrefix(t.On.Event, "jira.issue.") && !strings.HasPrefix(t.On.Event, "github.") && !strings.HasPrefix(t.On.Event, "code_host.") && !strings.HasPrefix(t.On.Event, "tracker."):
			c.Problems = append(c.Problems, corec.CheckProblem{Field: "on.event", Message: "connector jira has no event " + t.On.Event})
		case t.Inputs["ticket"] == "":
			c.Problems = append(c.Problems, corec.CheckProblem{Field: "inputs", Message: "workflow fix needs input ticket"})
		default:
			c = corec.TriggerCheck{Event: &corec.Event{ID: "example"}, Example: true, Runs: true, WorkItem: "ACME-9", Inputs: map[string]any{"ticket": "https://jira/ACME-9"}}
		}
		reply(200, c)
	case r.Method == "POST" && r.URL.Path == "/api/triggers":
		if stale(edit.Version) {
			return true
		}
		t := resolve(edit.Trigger)
		if !edit.Restore {
			t.ID = fmt.Sprintf("trg_new%d", a.tver)
		} else if find(t.ID) >= 0 {
			reply(409, map[string]any{"error": "exists"})
			return true
		}
		a.triggers = append(a.triggers, t)
		a.tver++
		reply(200, map[string]any{"trigger": t, "version": version()})
	case r.Method == "PUT" && byID:
		if stale(edit.Version) {
			return true
		}
		i := find(id)
		if i < 0 {
			reply(404, map[string]any{"error": "no trigger " + id})
			return true
		}
		t := resolve(edit.Trigger)
		t.ID = id
		a.triggers[i] = t
		a.tver++
		reply(200, map[string]any{"trigger": t, "version": version()})
	case r.Method == "DELETE" && byID:
		if stale(r.URL.Query().Get("version")) {
			return true
		}
		i := find(id)
		if i < 0 {
			reply(404, map[string]any{"error": "no trigger " + id})
			return true
		}
		a.triggers = append(a.triggers[:i], a.triggers[i+1:]...)
		a.tver++
		reply(200, map[string]any{})
	case r.Method == "GET" && r.URL.Path == "/api/connectors":
		reply(200, map[string]any{"connectors": []corec.ConnectorSummary{
			{Name: "jira", Projects: []string{"shop"}}, {Name: "asana", Projects: []string{"elsewhere"}},
		}})
	case r.Method == "GET" && r.URL.Path == "/api/connectors/jira":
		reply(200, map[string]any{"connector": corec.ConnectorDetail{Name: "jira", Events: []corec.EventInfo{
			{Type: "jira.issue.assigned", Description: "An issue newly assigned to you.", Query: "issues.assigned",
				QueryInput: json.RawMessage(`{"type":"object"}`), PayloadSchema: json.RawMessage(`{"properties":{"key":{},"url":{}}}`), Example: json.RawMessage(`{"key":"ACME-9"}`)},
			{Type: "jira.search.matched", Query: "issues.search", QueryInput: json.RawMessage(`{"properties":{"jql":{"type":"string"}}}`)},
		}}})
	case r.Method == "GET" && r.URL.Path == "/api/connectors/github":
		reply(200, map[string]any{"connector": corec.ConnectorDetail{Name: "github", Events: []corec.EventInfo{
			{Type: "github.checks.completed", Description: "CI finished on a PR.", Resource: "pr", PayloadSchema: json.RawMessage(`{"properties":{"url":{}}}`)},
		}}})
	case r.Method == "GET" && r.URL.Path == "/api/connector-kinds":
		reply(200, map[string]any{"connectors": []map[string]any{
			{"name": "github", "events": map[string]any{"github.checks.completed": map[string]any{"resource": "pr", "interface": "code_host.checks.completed"}}},
			{"name": "linear", "events": map[string]any{"linear.issue.changed": map[string]any{"resource": "issue", "query": "issues.assigned", "interface": "tracker.ticket.changed"}}},
		}})
	case r.Method == "GET" && r.URL.Path == "/api/connector-events":
		reply(200, map[string]any{"events": []map[string]any{{"id": "e1", "type": r.URL.Query().Get("type"), "limit": r.URL.Query().Get("limit")}}})
	default:
		return false
	}
	return true
}

var fixTopic = chief.Key{Project: "shop", Topic: "workflow:wf_fix"}

// sendTo sends a message to a conversation and waits for the answer.
func (s *setup) sendTo(t *testing.T, k chief.Key, text string) chief.Conversation {
	t.Helper()
	if err := s.c.Send(k, text, chief.Page{}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		conv, err := s.c.Conversation(k)
		if err != nil {
			t.Fatal(err)
		}
		if !conv.Busy {
			return conv
		}
	}
	t.Fatal("the answer didn't end")
	return chief.Conversation{}
}

// lastProposal is the id of the conversation's newest proposal.
func lastProposal(t *testing.T, conv chief.Conversation) string {
	t.Helper()
	for i := len(conv.Messages) - 1; i >= 0; i-- {
		if conv.Messages[i].Proposal != nil {
			return conv.Messages[i].ID
		}
	}
	t.Fatalf("no proposal:\n%s", said(conv))
	return ""
}

const proposeNew = `call propose_trigger {"summary":"Run fix on issues assigned to me.","event":"jira.issue.assigned","if":"'agent-ready' in event.payload.labels","inputs":{"ticket":"{{ event.payload.url }}"}}`

// TestTriggerTools: a workflow's conversation reads the connectors and
// triggers, checks a draft, and proposes a trigger for its workflow; the
// project's conversation has no trigger tools.
func TestTriggerTools(t *testing.T) {
	s := newChief(t, "claude-code")
	s.api.triggers = []configc.Trigger{{ID: "trg_ship", Enabled: true, Workflow: "ship", Project: shopID, ProjectName: "shop", On: configc.TriggerOn{Event: "jira.issue.changed"}}}

	conv := s.sendTo(t, fixTopic, strings.Join([]string{
		`call list_connectors {}`,
		`call list_triggers {}`,
		`call list_connector_events {"connector":"jira","type":"jira.issue.assigned"}`,
		`call check_trigger {"event":"asana.task.assigned","inputs":{"ticket":"x"}}`,
		`call check_trigger {"event":"jira.issue.assigned"}`,
		`call check_trigger {"event":"jira.issue.assigned","inputs":{"ticket":"{{ event.payload.url }}"}}`,
		`call propose_trigger {"summary":"x","event":"jira.issue.assigned"}`,
		`call propose_trigger {"summary":"x","id":"trg_ship","event":"jira.issue.assigned","inputs":{"ticket":"x"}}`,
		proposeNew,
	}, "\n"))
	text := said(conv)
	for _, want := range []string{
		`"type": "jira.issue.assigned"`, `"can_start_runs": true`, `"jql"`,
		`"id": "trg_ship"`, `"this_workflow": false`,
		`"limit": "20"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("lacks %q:\n%s", want, text)
		}
	}
	// A check that finds problems answers; it doesn't fail.
	if strings.Contains(text, "[check_trigger error]") {
		t.Errorf("a check failed:\n%s", text)
	}
	for _, want := range []string{
		"on.event: connector jira has no event asana.task.assigned",
		"inputs: workflow fix needs input ticket",
		"No problems. On the connector's example event it would start a run on work item ACME-9",
		"[propose_trigger error] Not proposed: Errors, which must be fixed:\n- inputs: workflow fix needs input ticket",
		"[propose_trigger error] trigger trg_ship starts ship on shop, not this workflow",
		"[propose_trigger] Proposed.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, `"name": "asana"`) {
		t.Errorf("listed a connector the project doesn't get:\n%s", text)
	}

	// The proposal: the trigger by the workflow's id, on, and a diff that
	// names the workflow as you know it.
	p := proposal(conv, lastProposal(t, conv))
	if p.Kind != chief.KindTrigger || p.Trigger == nil || p.TriggerBefore != nil || p.Trigger.Workflow != "wf_fix" || !p.Trigger.Enabled ||
		p.Trigger.WorkItem.Key != "" || !p.Trigger.WorkItem.Create || p.Name != "fix" {
		t.Fatalf("proposal: %+v", p)
	}
	if !strings.Contains(p.Diff, "+workflow: fix") || !strings.Contains(p.Diff, "new file mode") {
		t.Errorf("diff:\n%s", p.Diff)
	}

	// The project's conversation can't propose triggers.
	conv = s.sendTo(t, shop, "call propose_trigger {}")
	if !strings.Contains(said(conv), "[no tool propose_trigger]") {
		t.Errorf("project conversation:\n%s", said(conv))
	}
}

// TestPRTrigger: a trigger on a PR event finds its work item by the PR's
// link, without the chief having to know to say so.
func TestPRTrigger(t *testing.T) {
	s := newChief(t, "claude-code")
	conv := s.sendTo(t, fixTopic, `call propose_trigger {"summary":"Fix CI.","event":"github.checks.completed","if":"event.payload.conclusion == 'failure'","repeat":"always","work_item_key":"{{ event.payload.key }}","inputs":{"ticket":"{{ event.payload.url }}"}}`)
	if !strings.Contains(said(conv), "[propose_trigger] Proposed.") {
		t.Fatalf("not proposed:\n%s", said(conv))
	}
	p := proposal(conv, lastProposal(t, conv))
	if p.Trigger == nil || p.Trigger.WorkItem.Match != "links" || p.Trigger.WorkItem.Key != "" || p.Trigger.Repeat != "always" {
		t.Fatalf("proposal: %+v", p.Trigger)
	}
	if !strings.Contains(p.Diff, "match: links") {
		t.Errorf("diff:\n%s", p.Diff)
	}
}

// TestInterfaceTrigger: a trigger on an interface's event, which any code
// host reports, finds its work item by link as its connector's event does.
func TestInterfaceTrigger(t *testing.T) {
	s := newChief(t, "claude-code")
	conv := s.sendTo(t, fixTopic, `call propose_trigger {"summary":"Fix CI.","event":"code_host.checks.completed","if":"event.payload.conclusion == 'failure'","repeat":"always","inputs":{"ticket":"{{ event.payload.url }}"}}`)
	if !strings.Contains(said(conv), "[propose_trigger] Proposed.") {
		t.Fatalf("not proposed:\n%s", said(conv))
	}
	p := proposal(conv, lastProposal(t, conv))
	if p.Trigger == nil || p.Trigger.On.Event != "code_host.checks.completed" || p.Trigger.WorkItem.Match != "links" {
		t.Fatalf("proposal: %+v", p.Trigger)
	}
}

// TestInterfaceTicketTrigger: a trigger on a tracker's ticket event finds
// its work item by the ticket's key, not by link, though the ticket is a
// resource too: its event comes from a query.
func TestInterfaceTicketTrigger(t *testing.T) {
	s := newChief(t, "claude-code")
	conv := s.sendTo(t, fixTopic, `call propose_trigger {"summary":"Start on Todo.","event":"tracker.ticket.changed","if":"'status' in event.payload.changed_fields","inputs":{"ticket":"{{ event.payload.url }}"}}`)
	if !strings.Contains(said(conv), "[propose_trigger] Proposed.") {
		t.Fatalf("not proposed:\n%s", said(conv))
	}
	p := proposal(conv, lastProposal(t, conv))
	if p.Trigger == nil || p.Trigger.WorkItem.Match != "" || p.Trigger.WorkItem.Key != "" || !p.Trigger.WorkItem.Create {
		t.Fatalf("proposal: %+v", p.Trigger)
	}
}

// TestApplyAndUndoTrigger: applying saves at the file's current version,
// even when another trigger changed since; undo deletes what it created,
// and a deleted trigger comes back with its id.
func TestApplyAndUndoTrigger(t *testing.T) {
	s := newChief(t, "claude-code")
	ctx := context.Background()
	s.api.triggers = []configc.Trigger{
		{ID: "trg_fix", Enabled: false, Workflow: "fix", WorkflowID: "wf_fix", Project: shopID, On: configc.TriggerOn{Event: "jira.issue.changed"},
			WorkItem: configc.WorkItemRule{Create: true}, Inputs: map[string]string{"ticket": "{{ event.payload.url }}"}},
		{ID: "trg_ship", Enabled: true, Workflow: "ship", Project: shopID, ProjectName: "shop", On: configc.TriggerOn{Event: "jira.issue.changed"}},
	}

	// A new one.
	id := lastProposal(t, s.sendTo(t, fixTopic, proposeNew))
	s.api.tver = 5 // trg_ship was edited meanwhile: it doesn't matter
	if _, err := s.c.Apply(ctx, fixTopic, id); err != nil {
		t.Fatal(err)
	}
	conv, _ := s.c.Conversation(fixTopic)
	p := proposal(conv, id)
	if p.Status != chief.StatusApplied || p.TriggerSaved == nil || len(s.api.triggers) != 3 || s.api.triggers[2].WorkflowID != "wf_fix" {
		t.Fatalf("applied: %+v, triggers %+v", p, s.api.triggers)
	}
	if err := s.c.Undo(ctx, fixTopic, id); err != nil {
		t.Fatal(err)
	}
	if len(s.api.triggers) != 2 {
		t.Fatalf("after undo: %+v", s.api.triggers)
	}

	// A change keeps it off unless it says, and leaves the same alone.
	conv = s.sendTo(t, fixTopic, strings.Join([]string{
		`call propose_trigger {"summary":"same","id":"trg_fix","event":"jira.issue.changed","inputs":{"ticket":"{{ event.payload.url }}"}}`,
		`call propose_trigger {"summary":"Only status changes.","id":"trg_fix","event":"jira.issue.changed","if":"'status' in event.payload.changed_fields","inputs":{"ticket":"{{ event.payload.url }}"}}`,
	}, "\n"))
	if !strings.Contains(said(conv), "it's the same as what's there now") {
		t.Errorf("same:\n%s", said(conv))
	}
	id = lastProposal(t, conv)
	p = proposal(conv, id)
	if p.Trigger.Enabled || p.TriggerBefore == nil || !strings.Contains(p.Diff, "+  if: ") || strings.Contains(p.Diff, "new file mode") {
		t.Fatalf("change: %+v\n%s", p, p.Diff)
	}
	// Changed elsewhere before applying: refused, nothing written.
	s.api.triggers[0].Repeat = "always"
	if _, err := s.c.Apply(ctx, fixTopic, id); !errors.Is(err, chief.ErrConflict) {
		t.Fatalf("stale apply: %v", err)
	}
	if s.api.triggers[0].On.If != "" {
		t.Fatal("a stale apply wrote the trigger")
	}
	s.api.triggers[0].Repeat = ""

	// Deleting, then undoing, brings it back with its id.
	id = lastProposal(t, s.sendTo(t, fixTopic, `call propose_trigger {"summary":"Stop it.","id":"trg_fix","delete":true}`))
	if _, err := s.c.Apply(ctx, fixTopic, id); err != nil {
		t.Fatal(err)
	}
	if len(s.api.triggers) != 1 {
		t.Fatalf("after delete: %+v", s.api.triggers)
	}
	if err := s.c.Undo(ctx, fixTopic, id); err != nil {
		t.Fatal(err)
	}
	if len(s.api.triggers) != 2 || s.api.triggers[1].ID != "trg_fix" || s.api.triggers[1].Enabled {
		t.Fatalf("restored: %+v", s.api.triggers)
	}
	conv, _ = s.c.Conversation(fixTopic)
	if proposal(conv, id).Status != chief.StatusUndone {
		t.Errorf("status: %+v", proposal(conv, id))
	}
}

// TestTriggerToolSchemas: the workflow conversation's tools, with the
// trigger tools, have no null in their schemas.
func TestTriggerToolSchemas(t *testing.T) {
	s := newChief(t, "claude-code")
	s.sendTo(t, fixTopic, "say hi")
	s.rt.mu.Lock()
	tools := s.rt.specs[len(s.rt.specs)-1].Tools
	s.rt.mu.Unlock()
	names := map[string]bool{}
	for _, tl := range tools {
		names[tl.Name] = true
		b, _ := json.Marshal(tl.InputSchema)
		if strings.Contains(string(b), "null") {
			t.Errorf("%s: %s", tl.Name, b)
		}
	}
	for _, n := range []string{"list_connectors", "list_triggers", "list_connector_events", "check_trigger", "propose_trigger"} {
		if !names[n] {
			t.Errorf("no tool %s", n)
		}
	}
}

// TestTriggerForANewWorkflow: a conversation creating a workflow has the
// trigger tools from the start. They refuse until the workflow is saved,
// then work in the same session.
func TestTriggerForANewWorkflow(t *testing.T) {
	s := newChief(t, "claude-code")
	s.api.triggers = []configc.Trigger{{ID: "trg_old", Enabled: true, Workflow: "gone", Project: shopID, On: configc.TriggerOn{Event: "jira.issue.changed"}}}
	k := chief.Key{Project: "shop", Topic: "new:ab12"}

	conv := s.sendTo(t, k, "call list_triggers {}\n"+proposeNew+"\n"+
		`call propose_workflow {"name":"triage","summary":"A new one.","files":[{"path":"workflow.yaml","content":"name: triage\n"}]}`)
	text := said(conv)
	if !strings.Contains(text, "[propose_trigger error] this conversation's workflow isn't saved yet") {
		t.Errorf("before it's saved:\n%s", text)
	}
	if !strings.Contains(text, `"this_workflow": false`) {
		t.Errorf("another workflow's trigger is shown as this one's:\n%s", text)
	}

	moved, err := s.c.Apply(context.Background(), k, lastProposal(t, conv))
	if err != nil {
		t.Fatal(err)
	}
	conv = s.sendTo(t, moved, proposeNew)
	if p := proposal(conv, lastProposal(t, conv)); p.Kind != chief.KindTrigger || p.Trigger == nil || p.Trigger.Workflow != "wf_triage" || p.Name != "triage" {
		t.Fatalf("proposal: %+v\n%s", p, said(conv))
	}
	s.rt.mu.Lock()
	defer s.rt.mu.Unlock()
	if len(s.rt.specs) != 1 {
		t.Errorf("%d sessions, want 1", len(s.rt.specs))
	}
}
