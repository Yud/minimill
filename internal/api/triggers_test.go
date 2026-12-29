package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	configc "github.com/Yud/minimill/internal/contracts/config"
	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
)

// triggerFile is the fake config's triggers file: a list and a version
// that moves on every write.
type triggerFile struct {
	list    []configc.Trigger
	version string
	n       int
}

func (f fakeConfig) Triggers() []configc.Trigger { return f.tf.list }
func (f fakeConfig) TriggersVersion() (string, error) {
	return f.tf.version, nil
}
func (f fakeConfig) SaveTrigger(t configc.Trigger, hash string) (configc.Trigger, error) {
	if hash != f.tf.version {
		return t, configc.ErrChanged
	}
	if t.Workflow == "nope" {
		return t, configc.Problems{{Field: "workflow", Message: "project backend has no workflow nope"}}
	}
	f.tf.n++
	f.tf.version = fmt.Sprintf("v%d", f.tf.n+1)
	if t.ID == "" {
		t.ID = fmt.Sprintf("trg_%d", f.tf.n)
		f.tf.list = append(f.tf.list, t)
		return t, nil
	}
	for i := range f.tf.list {
		if f.tf.list[i].ID == t.ID {
			f.tf.list[i] = t
			return t, nil
		}
	}
	return t, configc.ErrNotFound
}
func (f fakeConfig) RestoreTrigger(t configc.Trigger, hash string) (configc.Trigger, error) {
	if hash != f.tf.version {
		return t, configc.ErrChanged
	}
	for _, o := range f.tf.list {
		if o.ID == t.ID {
			return t, configc.ErrChanged
		}
	}
	f.tf.n++
	f.tf.version = fmt.Sprintf("v%d", f.tf.n+1)
	f.tf.list = append(f.tf.list, t)
	return t, nil
}
func (f fakeConfig) TriggerProblems(t configc.Trigger) configc.Problems {
	if t.Workflow == "nope" {
		return configc.Problems{{Field: "workflow", Message: "project backend has no workflow nope"}}
	}
	return nil
}
func (f fakeConfig) DeleteTrigger(id, hash string) error {
	if hash != f.tf.version {
		return configc.ErrChanged
	}
	for i, t := range f.tf.list {
		if t.ID == id {
			f.tf.list = append(f.tf.list[:i], f.tf.list[i+1:]...)
			return nil
		}
	}
	return configc.ErrNotFound
}

// fakeTriggers is Core's side: one connector, and a check that refuses
// events it doesn't know.
type fakeTriggers struct {
	polled  []string
	checked []configc.Trigger
	ran     []string
	changed []string
}

func (f *fakeTriggers) Connectors(context.Context) ([]corec.ConnectorSummary, error) {
	return []corec.ConnectorSummary{{Name: "jira", Scope: "/work", Projects: []string{"backend"}, Triggers: 1}}, nil
}
func (f *fakeTriggers) AgentTools(_ context.Context, project string) ([]corec.AgentToolGroup, error) {
	if project != "backend" {
		return nil, configc.ErrNotFound
	}
	return []corec.AgentToolGroup{{ID: "minimill", Label: "Minimill", Parts: []corec.AgentToolPart{{ID: "pause", Label: "Pause", Tools: []string{"wait_for"}}}}}, nil
}
func (f *fakeTriggers) Connector(_ context.Context, name, _ string) (corec.ConnectorDetail, error) {
	if name != "jira" {
		return corec.ConnectorDetail{}, configc.ErrNotFound
	}
	return corec.ConnectorDetail{Name: "jira", Events: []corec.EventInfo{{Type: "jira.issue.assigned", Query: "issues.assigned"}}}, nil
}
func (f *fakeTriggers) PollNow(name string) { f.polled = append(f.polled, name) }
func (f *fakeTriggers) TestTrigger(_ context.Context, t configc.Trigger, changed []string) (corec.TriggerTest, error) {
	f.changed = changed
	return corec.TriggerTest{
		Sources: []corec.TestSource{{Connector: "jira", Account: "sam-rivera", Query: "issues.assigned", Count: 1}},
		Tickets: []corec.CurrentTicket{{Event: corec.Event{ID: "cur1", Type: t.On.Event, Payload: json.RawMessage(`{"key":"ACME-1"}`)}, Runs: true, WorkItem: "ACME-1",
			Checks: []corec.Check{{Name: corec.CheckIf, Status: corec.CheckPassed}}}},
	}, nil
}
func (f *fakeTriggers) RunCurrent(_ context.Context, t configc.Trigger, ids []string) ([]string, error) {
	if !t.Enabled {
		return nil, fmt.Errorf("%w: trigger %s is off", corec.ErrInvalid, t.ID)
	}
	f.ran = append(f.ran, ids...)
	return []string{"gone"}, nil
}
func (f *fakeTriggers) CheckTrigger(_ context.Context, t configc.Trigger) (corec.TriggerCheck, error) {
	f.checked = append(f.checked, t)
	if t.On.Event != "jira.issue.assigned" {
		return corec.TriggerCheck{Problems: []corec.CheckProblem{{Field: "on.event", Message: "connector jira has no event " + t.On.Event}}}, nil
	}
	return corec.TriggerCheck{Runs: true, WorkItem: "ACME-9", Inputs: map[string]any{"ticket": "https://x/ACME-9"}, Example: true}, nil
}

const newTrigger = `{"trigger": {"enabled": true, "workflow": "ticket-to-pr", "project": "app", "on": {"event": "jira.issue.assigned"}, "work_item": {"key": "{{ event.payload.key }}", "create": true}, "inputs": {"ticket": "{{ event.payload.url }}"}}, "version": "%s"}`

func decodeJSON[T any](t *testing.T, res *http.Response) T {
	t.Helper()
	var v T
	if err := json.NewDecoder(res.Body).Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

type savedTrigger struct {
	Trigger configc.Trigger `json:"trigger"`
	Version string          `json:"version"`
}

func TestTriggersAPI(t *testing.T) {
	e := newEnv(t, nil)

	res := e.do("POST", "/api/triggers", fmt.Sprintf(newTrigger, "v1"))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("create: %d %s", res.StatusCode, readBody(t, res))
	}
	saved := decodeJSON[savedTrigger](t, res)
	if saved.Trigger.ID != "trg_1" || saved.Version != "v2" || len(e.trig.checked) != 1 || e.trig.checked[0].Repo == "" {
		t.Fatalf("saved = %+v, checked %+v", saved, e.trig.checked)
	}

	// The version you read is required.
	if res := e.do("POST", "/api/triggers", fmt.Sprintf(newTrigger, "v1")); res.StatusCode != http.StatusConflict {
		t.Fatalf("stale: %d", res.StatusCode)
	}
	// A connector problem is a 422, and nothing is saved.
	bad := strings.Replace(fmt.Sprintf(newTrigger, "v2"), "jira.issue.assigned", "jira.issue.nope", 1)
	res = e.do("POST", "/api/triggers", bad)
	if body := readBody(t, res); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "no event jira.issue.nope") {
		t.Fatalf("bad event: %d %s", res.StatusCode, body)
	}
	// So is a workflow problem.
	res = e.do("POST", "/api/triggers", strings.Replace(fmt.Sprintf(newTrigger, "v2"), "ticket-to-pr", "nope", 1))
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("bad workflow: %d", res.StatusCode)
	}

	// List, turn off, delete.
	list := decodeJSON[struct {
		Version  string            `json:"version"`
		Triggers []configc.Trigger `json:"triggers"`
	}](t, e.do("GET", "/api/triggers", ""))
	if list.Version != "v2" || len(list.Triggers) != 1 {
		t.Fatalf("list = %+v", list)
	}
	res = e.do("POST", "/api/triggers/trg_1/enable", `{"enabled": false, "version": "v2"}`)
	if off := decodeJSON[savedTrigger](t, res); off.Trigger.Enabled || off.Version != "v3" {
		t.Fatalf("off = %+v", off)
	}
	if res := e.do("POST", "/api/triggers/trg_9/enable", `{"enabled": true, "version": "v3"}`); res.StatusCode != http.StatusNotFound {
		t.Fatalf("enable unknown: %d", res.StatusCode)
	}
	if res := e.do("DELETE", "/api/triggers/trg_1?version=v3", ""); res.StatusCode/100 != 2 {
		t.Fatalf("delete: %d %s", res.StatusCode, readBody(t, res))
	}
	if len(e.tf.list) != 0 {
		t.Fatalf("left: %+v", e.tf.list)
	}

	// Restoring keeps the id; a plain create doesn't.
	withID := strings.Replace(fmt.Sprintf(newTrigger, "v3"), `"trigger": {`, `"trigger": {"id": "trg_1", `, 1)
	res = e.do("POST", "/api/triggers", strings.Replace(withID, `"version"`, `"restore": true, "version"`, 1))
	if back := decodeJSON[savedTrigger](t, res); back.Trigger.ID != "trg_1" {
		t.Fatalf("restored = %+v", back)
	}
	res = e.do("POST", "/api/triggers", strings.Replace(withID, "v3", "v4", 1))
	if again := decodeJSON[savedTrigger](t, res); again.Trigger.ID == "trg_1" {
		t.Fatalf("a create kept the id: %+v", again)
	}
}

func TestTriggerCheckAPI(t *testing.T) {
	e := newEnv(t, nil)
	res := e.do("POST", "/api/triggers/check", `{"trigger": {"workflow": "ticket-to-pr", "project": "backend", "on": {"event": "jira.issue.assigned"}}}`)
	c := decodeJSON[corec.TriggerCheck](t, res)
	if !c.Runs || c.WorkItem != "ACME-9" || !c.Example || len(c.Problems) != 0 {
		t.Fatalf("check = %+v", c)
	}
	// The workflow's checks come with the connector's.
	res = e.do("POST", "/api/triggers/check", `{"trigger": {"workflow": "nope", "project": "backend", "on": {"event": "jira.issue.assigned"}}}`)
	if c := decodeJSON[corec.TriggerCheck](t, res); len(c.Problems) != 1 || c.Problems[0].Field != "workflow" {
		t.Fatalf("check = %+v", c)
	}
}

func TestConnectorsAPI(t *testing.T) {
	e := newEnv(t, nil)
	e.tf.list = []configc.Trigger{{ID: "trg_a", Workflow: "ticket-to-pr", Project: "backend", On: configc.TriggerOn{Event: "jira.issue.assigned"}},
		{ID: "trg_b", Workflow: "x", Project: "backend", On: configc.TriggerOn{Event: "asana.task.assigned"}}}
	if body := readBody(t, e.do("GET", "/api/connectors", "")); !strings.Contains(body, `"name":"jira"`) {
		t.Fatalf("connectors = %s", body)
	}
	d := decodeJSON[struct {
		Connector corec.ConnectorDetail `json:"connector"`
		Triggers  []configc.Trigger     `json:"triggers"`
	}](t, e.do("GET", "/api/connectors/jira", ""))
	if d.Connector.Name != "jira" || len(d.Triggers) != 1 || d.Triggers[0].ID != "trg_a" {
		t.Fatalf("detail = %+v", d)
	}
	if res := e.do("GET", "/api/connectors/nope", ""); res.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown connector: %d", res.StatusCode)
	}
	if res := e.do("POST", "/api/connectors/jira/poll", "{}"); res.StatusCode != http.StatusAccepted || len(e.trig.polled) != 1 {
		t.Fatalf("poll: %d %v", res.StatusCode, e.trig.polled)
	}
}

func TestAgentToolsAPI(t *testing.T) {
	e := newEnv(t, nil)
	got := decodeJSON[[]corec.AgentToolGroup](t, e.do("GET", "/api/projects/backend/agent-tools", ""))
	if len(got) != 1 || got[0].ID != "minimill" || got[0].Parts[0].Tools[0] != "wait_for" {
		t.Fatalf("groups = %+v", got)
	}
	if res := e.do("GET", "/api/projects/nope/agent-tools", ""); res.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown project: %d", res.StatusCode)
	}
}

func TestConnectorEventsAPI(t *testing.T) {
	e := newEnv(t, nil)
	e.read.connectorEvents = []store.ConnectorEvent{{Scope: "jira@/work", ID: "ev1", Type: "jira.issue.assigned", ReceivedAt: time.Now(), Payload: json.RawMessage(`{"key":"ACME-1"}`)}}
	e.read.decisions = []store.Decision{{Trigger: "trg_a", Scope: "jira@/work", EventID: "ev1", Outcome: store.DecisionSkipped, Reason: "if: didn't match"}}
	body := readBody(t, e.do("GET", "/api/connector-events?connector=jira&limit=10", ""))
	if !strings.Contains(body, `"id":"ev1"`) || !strings.Contains(body, `"reason":"if: didn't match"`) {
		t.Fatalf("events = %s", body)
	}
	if res := e.do("GET", "/api/connector-events?limit=0", ""); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad limit: %d", res.StatusCode)
	}
}

func TestConnectorEventsProjectPages(t *testing.T) {
	e := newEnv(t, nil)
	for i := 0; i < 53; i++ {
		e.read.connectorEvents = append(e.read.connectorEvents, store.ConnectorEvent{Scope: "jira@/other", ID: fmt.Sprint(i)})
	}
	for i := 26; i > 0; i-- {
		e.read.connectorEvents = append(e.read.connectorEvents, store.ConnectorEvent{Scope: "jira@/work/app", ID: fmt.Sprint(i)})
	}
	for _, tc := range []struct {
		page, size int
		firstID    string
	}{{1, 25, "26"}, {2, 1, "1"}} {
		var got struct {
			Events []struct{ ID, Scope string }
			Total  int
			Page   int
		}
		body := readBody(t, e.do("GET", fmt.Sprintf("/api/connector-events?connector=jira&project=app&limit=25&page=%d", tc.page), ""))
		if err := json.Unmarshal([]byte(body), &got); err != nil {
			t.Fatal(err)
		}
		if got.Total != 26 || got.Page != tc.page || len(got.Events) != tc.size || got.Events[0].ID != tc.firstID {
			t.Fatalf("page %d: %s", tc.page, body)
		}
		for _, ev := range got.Events {
			if ev.Scope != "jira@/work/app" {
				t.Fatalf("event from another scope: %+v", ev)
			}
		}
	}
}

func TestTriggerDecisionsAPI(t *testing.T) {
	e := newEnv(t, nil)
	e.read.connectorEvents = []store.ConnectorEvent{{Scope: "jira@/work", ID: "ev1", Type: "jira.issue.assigned", ReceivedAt: time.Now(), Payload: json.RawMessage(`{"key":"ACME-1"}`)}}
	e.read.decisions = []store.Decision{
		{Trigger: "trg_a", Scope: "jira@/work", EventID: "ev1", Outcome: store.DecisionSkipped, Reason: "if: didn't match",
			Checks: json.RawMessage(`[{"name":"on","status":"passed"},{"name":"if","status":"failed","reason":"if: didn't match"}]`)},
		{Trigger: "trg_a", Scope: "jira@/work", EventID: "gone", Outcome: store.DecisionDelivered},
		{Trigger: "trg_b", Scope: "jira@/work", EventID: "ev1", Outcome: store.DecisionSkipped},
	}
	body := readBody(t, e.do("GET", "/api/triggers/trg_a/decisions?limit=5", ""))
	want := []string{`"id":"ev1"`, `{"name":"if","status":"failed","reason":"if: didn't match"}`, `"checks":[]`}
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Fatalf("decisions = %s, want %s", body, w)
		}
	}
	if strings.Count(body, `"outcome"`) != 2 {
		t.Fatalf("decisions = %s", body)
	}
	if res := e.do("GET", "/api/triggers/trg_a/decisions?limit=x", ""); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad limit: %d", res.StatusCode)
	}
}

func TestRunCurrentAPI(t *testing.T) {
	e := newEnv(t, nil)
	e.tf.list = []configc.Trigger{{ID: "trg_a", Enabled: true, Workflow: "ticket-to-pr", Project: "backend", On: configc.TriggerOn{Event: "jira.issue.assigned"}},
		{ID: "trg_off", Workflow: "ticket-to-pr", Project: "backend", On: configc.TriggerOn{Event: "jira.issue.assigned"}}}
	body := readBody(t, e.do("GET", "/api/triggers/trg_off/current?changed=status,%20labels,", ""))
	if !strings.Contains(body, `"tickets":[{"event":{`) || !strings.Contains(body, `"work_item":"ACME-1"`) ||
		!strings.Contains(body, `"account":"sam-rivera"`) || !strings.Contains(body, `"checks":[{"name":"if","status":"passed"}]`) {
		t.Fatalf("current = %s", body)
	}
	if !slices.Equal(e.trig.changed, []string{"status", "labels"}) {
		t.Fatalf("changed = %q", e.trig.changed)
	}
	// An unsaved trigger, as the dialog has it.
	res0 := e.do("POST", "/api/triggers/test", `{"trigger": {"workflow": "ticket-to-pr", "project": "backend", "on": {"event": "jira.issue.assigned"}}, "changed": ["status"]}`)
	if body := readBody(t, res0); res0.StatusCode != http.StatusOK || !strings.Contains(body, `"sources":[{"connector":"jira"`) || len(e.trig.changed) != 1 {
		t.Fatalf("test: %d %s", res0.StatusCode, body)
	}
	if res := e.do("GET", "/api/triggers/nope/current", ""); res.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown: %d", res.StatusCode)
	}
	res := e.do("POST", "/api/triggers/trg_a/run-current", `{"events": ["cur1", "gone"]}`)
	if body := readBody(t, res); res.StatusCode != http.StatusAccepted || body != `{"missing":["gone"]}`+"\n" || len(e.trig.ran) != 2 {
		t.Fatalf("run: %d %q %v", res.StatusCode, body, e.trig.ran)
	}
	if res := e.do("POST", "/api/triggers/trg_off/run-current", `{"events": ["cur1"]}`); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("off: %d", res.StatusCode)
	}
}

func TestRunStartedBy(t *testing.T) {
	e := newEnv(t, nil)
	e.read.connectorEvents = []store.ConnectorEvent{{Scope: "jira@/work", ID: "ev1", Type: "jira.issue.assigned", Payload: json.RawMessage(`{"key":"ACME-1"}`)}}
	e.read.decisions = []store.Decision{{Trigger: "trg_a", Scope: "jira@/work", EventID: "ev1", Outcome: store.DecisionStarted, Run: "run2"}}
	body := readBody(t, e.do("GET", "/api/runs/run2", ""))
	if !strings.Contains(body, `"started_by":{"trigger":"trg_a","event":{"scope":"jira@/work","id":"ev1"`) || !strings.Contains(body, `"work_item":"ACME-1"`) {
		t.Fatalf("run = %s", body)
	}
	if body := readBody(t, e.do("GET", "/api/runs/run1", "")); strings.Contains(body, "started_by") {
		t.Fatalf("by hand = %s", body)
	}
}
