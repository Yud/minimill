package asana_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/connectors/builtin/asana"
	"github.com/Yud/minimill/internal/connectors/connectortest"
	"github.com/Yud/minimill/internal/connectors/host"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/connector"
)

// Trimmed responses from Asana's API.
const task = `{"data": {
  "gid": "1209876543210123",
  "name": "Add a --json flag to the CLI",
  "notes": "Print results as JSON when --json is given.\n\nKeep the text output as it is.",
  "completed": false,
  "permalink_url": "https://app.asana.com/1/111/project/222/task/1209876543210123",
  "assignee": {"gid": "9", "name": "Ada Park"},
  "tags": [{"gid": "5", "name": "agent-ready"}],
  "memberships": [{"project": {"gid": "222", "name": "Sandbox"}, "section": {"gid": "3", "name": "To do"}}]
}}`

const stories = `{"data": [
  {"gid": "1", "type": "system", "text": "added to Sandbox", "created_at": "2026-12-01T10:00:00.000Z", "created_by": {"name": "Ada Park"}},
  {"gid": "2", "type": "comment", "text": "Use encoding/json, no new dependency.", "created_at": "2026-12-01T11:00:00.000Z", "created_by": {"name": "Dana"}}
]}`

const token = "1/123:pat-secret"

// assignedTasks is what GET /tasks lists, as pages; tests change it
// between polls.
var assignedTasks = [][]string{}

// watchedTasks is the tasks a resource watch can ask for, by gid, and
// batches counts the batch requests.
var (
	watchedTasks = map[string]string{}
	batches      int
)

// What the dependencies endpoint answers; tests change it.
var dependencies = struct {
	status int
	body   string
}{body: `{"data": []}`}

func api(t *testing.T) http.Handler {
	t.Helper()
	dependencies.status, dependencies.body = 0, `{"data": []}`
	assignedTasks, watchedTasks, batches = nil, map[string]string{}, 0
	mux := http.NewServeMux()
	authed := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"errors":[{"message":"Not Authorized"}]}`))
			return false
		}
		return true
	}
	mux.HandleFunc("GET /api/1.0/users/me", func(w http.ResponseWriter, r *http.Request) {
		if authed(w, r) {
			_, _ = w.Write([]byte(`{"data":{"gid":"9","name":"Sam Rivera","email":"sam@example.com","workspaces":[{"gid":"111"}]}}`))
		}
	})
	mux.HandleFunc("GET /api/1.0/tasks", func(w http.ResponseWriter, r *http.Request) {
		if !authed(w, r) {
			return
		}
		q := r.URL.Query()
		if q.Get("assignee") != "me" || q.Get("workspace") != "111" || q.Get("completed_since") != "now" || !strings.Contains(q.Get("opt_fields"), "modified_at") {
			t.Errorf("tasks query = %s", r.URL.RawQuery)
		}
		page := 0
		if q.Get("offset") == "p2" {
			page = 1
		}
		if page >= len(assignedTasks) {
			_, _ = w.Write([]byte(`{"data":[],"next_page":null}`))
			return
		}
		next := `null`
		if page+1 < len(assignedTasks) {
			next = `{"offset":"p2"}`
		}
		_, _ = w.Write([]byte(`{"data":[` + strings.Join(assignedTasks[page], ",") + `],"next_page":` + next + `}`))
	})
	mux.HandleFunc("POST /api/1.0/batch", func(w http.ResponseWriter, r *http.Request) {
		if !authed(w, r) {
			return
		}
		var req struct {
			Data struct {
				Actions []struct {
					Method       string `json:"method"`
					RelativePath string `json:"relative_path"`
				} `json:"actions"`
			} `json:"data"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("batch body: %v", err)
		}
		batches++
		var out []string
		for _, a := range req.Data.Actions {
			if task, ok := watchedTasks[strings.TrimPrefix(a.RelativePath, "/tasks/")]; ok && a.Method == "get" {
				out = append(out, `{"status_code":200,"body":{"data":`+task+`}}`)
			} else {
				out = append(out, `{"status_code":404,"body":{"errors":[{"message":"Unknown object"}]}}`)
			}
		}
		_, _ = w.Write([]byte(`{"data":[` + strings.Join(out, ",") + `]}`))
	})
	mux.HandleFunc("GET /api/1.0/tasks/{gid}", func(w http.ResponseWriter, r *http.Request) {
		if !authed(w, r) {
			return
		}
		if r.PathValue("gid") != "1209876543210123" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"errors":[{"message":"task: Unknown object: 42424242"}]}`))
			return
		}
		if !strings.Contains(r.URL.Query().Get("opt_fields"), "memberships.section.name") {
			t.Errorf("opt_fields = %q", r.URL.Query().Get("opt_fields"))
		}
		_, _ = w.Write([]byte(task))
	})
	mux.HandleFunc("GET /api/1.0/tasks/{gid}/stories", func(w http.ResponseWriter, r *http.Request) {
		if authed(w, r) {
			_, _ = w.Write([]byte(stories))
		}
	})
	mux.HandleFunc("GET /api/1.0/tasks/{gid}/dependencies", func(w http.ResponseWriter, r *http.Request) {
		if authed(w, r) {
			if dependencies.status != 0 {
				w.WriteHeader(dependencies.status)
			}
			_, _ = w.Write([]byte(dependencies.body))
		}
	})
	return mux
}

func setup(t *testing.T, secret string) *host.Host {
	t.Helper()
	srv := httptest.NewServer(api(t))
	t.Cleanup(srv.Close)
	cred := host.CredentialSpec{Kind: connector.CredentialToken, Ref: "keychain://minimill/asana"}
	sec := &connectortest.Secrets{}
	sec.Set("sandbox", cred.Ref, secret)
	h := host.New(host.Options{
		Supervisor: &connectortest.Supervisor{Connectors: map[string]func() connectorsdk.Connector{
			"asana": func() connectorsdk.Connector { return asana.New() },
		}},
		Secrets: sec,
		Bindings: &connectortest.Bindings{ByScope: map[base.Scope]map[string]host.Binding{
			"sandbox": {"asana": {Config: connectortest.MustJSON(asana.Config{BaseURL: srv.URL}), Credential: &cred}},
		}},
		CallTimeout: 5 * time.Second,
	})
	t.Cleanup(h.Close)
	return h
}

func getTask(t *testing.T, h *host.Host, key string) (asana.Task, error) {
	t.Helper()
	raw, err := h.Read(context.Background(), "sandbox", "asana", "task.get", connectortest.MustJSON(map[string]string{"key": key}))
	if err != nil {
		return asana.Task{}, err
	}
	var out asana.Task
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out, nil
}

func TestTaskGet(t *testing.T) {
	h := setup(t, token)
	if res, err := h.Check(context.Background(), "sandbox", "asana"); err != nil {
		t.Fatal(err)
	} else if res.Account != "Sam Rivera (sam@example.com)" {
		t.Errorf("account = %q", res.Account)
	}
	for _, key := range []string{
		"1209876543210123",
		"https://app.asana.com/0/222/1209876543210123",
		"https://app.asana.com/0/222/1209876543210123/f",
		"https://app.asana.com/1/111/project/222/task/1209876543210123?focus=true",
	} {
		got, err := getTask(t, h, key)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		if got.Key != "1209876543210123" || got.Summary != "Add a --json flag to the CLI" || got.Status != "To do" ||
			got.Project != "Sandbox" || got.Assignee != "Ada Park" || got.Completed ||
			len(got.Labels) != 1 || got.Labels[0] != "agent-ready" || !strings.HasPrefix(got.URL, "https://app.asana.com/") ||
			!strings.Contains(got.Description, "Keep the text output") {
			t.Fatalf("%s: unexpected task: %+v", key, got)
		}
		// Only comments, not system stories.
		if len(got.Comments) != 1 || got.Comments[0].Author != "Dana" || got.Comments[0].Body != "Use encoding/json, no new dependency." {
			t.Fatalf("comments: %+v", got.Comments)
		}
	}
}

func TestTaskGetErrors(t *testing.T) {
	h := setup(t, token)
	_, err := getTask(t, h, "42424242")
	if connector.KindOf(err) != connector.ErrNotFound || !strings.Contains(err.Error(), "Unknown object") {
		t.Fatalf("missing task: %v", err)
	}
	if _, err := getTask(t, h, "not a task"); connector.KindOf(err) != connector.ErrInvalidInput {
		t.Fatalf("not a task: %v", err)
	}

	wrong := setup(t, "wrong-token")
	if _, err := wrong.Check(context.Background(), "sandbox", "asana"); connector.KindOf(err) != connector.ErrUnauthorized {
		t.Fatalf("wrong token: %v", err)
	}
}

func TestParseTask(t *testing.T) {
	for in, want := range map[string]string{
		" 1209876543210123 ":                                                  "1209876543210123",
		"https://app.asana.com/0/222/333444":                                  "333444",
		"https://app.asana.com/0/0/333444/f":                                  "333444",
		"https://app.asana.com/1/111/project/222/task/333444?focus=true":      "333444",
		"https://app.asana.com/1/111/inbox/555/item/666/story/777/task/88888": "88888",
	} {
		if got, ok := asana.ParseTask(in); !ok || got != want {
			t.Errorf("ParseTask(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "12", "ACME-123", "https://app.asana.com/1/111/project/222/list", "https://example.com/0/1"} {
		if got, ok := asana.ParseTask(bad); ok {
			t.Errorf("ParseTask(%q) = %q, want no task", bad, got)
		}
	}
}

// listed is a task as GET /tasks lists it.
func listed(gid, modified string, tags ...string) string {
	var ts []string
	for _, tag := range tags {
		ts = append(ts, `{"name":"`+tag+`"}`)
	}
	return `{"gid":"` + gid + `","name":"Task ` + gid + `","notes":"","completed":false,"modified_at":"` + modified + `",` +
		`"permalink_url":"https://app.asana.com/0/222/` + gid + `","assignee":{"name":"Ada Park"},"tags":[` + strings.Join(ts, ",") + `],` +
		`"memberships":[{"project":{"name":"Sandbox"},"section":{"name":"To do"}}]}`
}

func poll(t *testing.T, h *host.Host, cursor connector.Cursor) connector.PollResult {
	t.Helper()
	res, err := h.Poll(context.Background(), "sandbox", "asana", []connector.Watch{{
		ID: asana.QueryAssigned, Query: asana.QueryAssigned, Events: []string{asana.EventAssigned, asana.EventChanged},
	}}, cursor)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestPollAssignedAndChanged(t *testing.T) {
	h := setup(t, token)
	m, err := h.Manifest(context.Background(), "", "asana")
	if err != nil {
		t.Fatal(err)
	}
	if ev := m.Events[asana.EventChanged]; !strings.Contains(string(ev.PayloadSchema), "changed_fields") || !strings.Contains(string(ev.Example), "changed_fields") {
		t.Fatalf("changed event = %+v", ev)
	}
	if ev := m.Events[asana.EventAssigned]; ev.Query != asana.QueryAssigned || len(ev.Example) == 0 || len(ev.PayloadSchema) == 0 {
		t.Fatalf("manifest event = %+v", ev)
	}

	// The first poll only records the tasks already assigned, over two pages.
	assignedTasks = [][]string{{listed("101", "2026-12-01T10:00:00.000Z")}, {listed("102", "2026-12-01T10:00:00.000Z")}}
	first := poll(t, h, nil)
	if len(first.Events) != 0 || len(first.Cursor) == 0 {
		t.Fatalf("first poll = %+v", first)
	}

	// 103 is newly assigned; 101 got a tag; 102 was only commented on.
	assignedTasks = [][]string{{
		listed("101", "2026-12-03T09:00:00.000Z", "agent-ready"),
		listed("102", "2026-12-03T09:30:00.000Z"),
		listed("103", "2026-12-03T10:00:00.000Z"),
	}}
	second := poll(t, h, first.Cursor)
	byType := map[string]connector.Event{}
	for _, e := range second.Events {
		byType[e.Type] = e
	}
	if len(second.Events) != 2 {
		t.Fatalf("events = %+v", second.Events)
	}
	a := byType[asana.EventAssigned]
	if a.ID != "asana:103:assigned:2026-12-03T10:00:00Z" || a.Resource != "asana:103" || !a.OccurredAt.Equal(time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("assigned = %+v", a)
	}
	var p asana.Ticket
	if err := json.Unmarshal(a.Payload, &p); err != nil || p.Key != "103" || p.Status != "To do" || p.Project != "Sandbox" || p.URL != "https://app.asana.com/0/222/103" {
		t.Fatalf("payload = %s, %v", a.Payload, err)
	}
	c := byType[asana.EventChanged]
	if c.ID != "asana:101:changed:2026-12-03T09:00:00Z" || !strings.Contains(string(c.Payload), `"labels":["agent-ready"]`) ||
		!strings.Contains(string(c.Payload), `"changed_fields":["labels"]`) {
		t.Fatalf("changed = %+v", c)
	}

	// No change, no events.
	if third := poll(t, h, second.Cursor); len(third.Events) != 0 {
		t.Fatalf("third poll = %+v", third.Events)
	}
}
