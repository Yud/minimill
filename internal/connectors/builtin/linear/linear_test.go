package linear_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/connectors/builtin/linear"
	"github.com/Yud/minimill/internal/connectors/connectortest"
	"github.com/Yud/minimill/internal/connectors/host"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/connector"
)

const issueID = "9c2f7a52-3b1e-4d0a-8f67-2a1b3c4d5e6f"

// A trimmed issue as Linear's GraphQL API returns it. Comments come
// newest first.
const issue = `{"data": {"issue": {
  "id": "` + issueID + `",
  "identifier": "ENG-123",
  "title": "Add a --json flag to the CLI",
  "description": "Print results as JSON when --json is given.\n\nKeep the text output as it is.",
  "url": "https://linear.app/acme/issue/ENG-123/add-a-json-flag-to-the-cli",
  "updatedAt": "2026-12-01T11:00:00.000Z",
  "state": {"name": "Todo", "type": "unstarted"},
  "labels": {"nodes": [{"name": "agent-ready"}]},
  "assignee": {"name": "Sam Rivera"},
  "team": {"name": "Engineering"},
  "project": {"name": "Sandbox"},
  "inverseRelations": {"nodes": RELATIONS},
  "comments": {"nodes": [
    {"body": "Also cover stderr.", "createdAt": "2026-12-01T12:00:00.000Z", "user": null},
    {"body": "Use encoding/json, no new dependency.", "createdAt": "2026-12-01T11:00:00.000Z", "user": {"name": "Dana"}}
  ]}
}}}`

const notFound = `{"data": null, "errors": [{"message": "Entity not found: Issue", "extensions": {"code": "INVALID_INPUT", "type": "invalid input", "userPresentableMessage": "Could not find referenced Issue."}}]}`

const unauthenticated = `{"errors": [{"message": "Authentication required, not authenticated", "extensions": {"code": "AUTHENTICATION_ERROR", "type": "authentication error", "userPresentableMessage": "You need to authenticate to access this operation."}}]}`

const apiKey = "lin_api_secret"

// assignedIssues is what viewer.assignedIssues lists, as pages; tests
// change it between polls.
var assignedIssues = [][]string{}

// The issue's team's workflow states, by id; "Done" comes before
// "Deployed", and "Started" before "In Review". issueState is the
// issue's state now, and updates lists the state ids issueUpdate set.
var (
	teamStates = []struct {
		ID, Name, Type string
		Position       float64
	}{
		{"st-backlog", "Backlog", "backlog", 0},
		{"st-todo", "Todo", "unstarted", 1},
		{"st-review", "In Review", "started", 3},
		{"st-progress", "In Progress", "started", 2},
		{"st-deployed", "Deployed", "completed", 5},
		{"st-done", "Done", "completed", 4},
		{"st-canceled", "Canceled", "canceled", 6},
	}
	issueState string
	relations  = "[]"
	updates    []string
	// watched is the issues a watch can ask for, by id.
	watched        = map[string]string{}
	watchedQueries int
)

func stateJSON(id string) string {
	for _, st := range teamStates {
		if st.ID == id {
			b, _ := json.Marshal(map[string]any{"id": st.ID, "name": st.Name, "type": st.Type, "position": st.Position})
			return string(b)
		}
	}
	panic(id)
}

func api(t *testing.T) http.Handler {
	t.Helper()
	assignedIssues = nil
	issueState, updates = "st-todo", nil
	watched, watchedQueries = map[string]string{}, 0
	relations = "[]"
	mux := http.NewServeMux()
	mux.HandleFunc("POST /graphql", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != apiKey {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(unauthenticated))
			return
		}
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("body: %v", err)
		}
		switch {
		case strings.Contains(req.Query, "viewer { name email }"):
			_, _ = w.Write([]byte(`{"data":{"viewer":{"name":"Sam Rivera","email":"sam@example.com"}}}`))
		case strings.Contains(req.Query, "assignedIssues"):
			if !strings.Contains(req.Query, `nin: ["completed", "canceled"]`) || !strings.Contains(req.Query, "updatedAt") {
				t.Errorf("assigned query = %s", req.Query)
			}
			page := 0
			if req.Variables["after"] == "c2" {
				page = 1
			}
			nodes, next, more := "", `null`, false
			if page < len(assignedIssues) {
				nodes = strings.Join(assignedIssues[page], ",")
				if page+1 < len(assignedIssues) {
					next, more = `"c2"`, true
				}
			}
			moreJSON := "false"
			if more {
				moreJSON = "true"
			}
			_, _ = w.Write([]byte(`{"data":{"viewer":{"assignedIssues":{"nodes":[` + nodes + `],"pageInfo":{"hasNextPage":` + moreJSON + `,"endCursor":` + next + `}}}}}`))
		case strings.Contains(req.Query, "query Issues("):
			watchedQueries++
			var nodes []string
			ids, _ := req.Variables["ids"].([]any)
			for _, id := range ids {
				if is, ok := watched[id.(string)]; ok {
					nodes = append(nodes, is)
				}
			}
			_, _ = w.Write([]byte(`{"data":{"issues":{"nodes":[` + strings.Join(nodes, ",") + `]}}}`))
		case strings.Contains(req.Query, "query IssueStates"):
			if id := req.Variables["id"]; id != "ENG-123" && id != issueID {
				_, _ = w.Write([]byte(notFound))
				return
			}
			nodes := make([]string, 0, len(teamStates))
			for _, st := range teamStates {
				nodes = append(nodes, stateJSON(st.ID))
			}
			_, _ = w.Write([]byte(`{"data":{"issue":{"id":"` + issueID + `","identifier":"ENG-123","url":"https://linear.app/acme/issue/ENG-123/x",` +
				`"state":` + stateJSON(issueState) + `,"team":{"states":{"nodes":[` + strings.Join(nodes, ",") + `]}}}}}`))
		case strings.Contains(req.Query, "mutation IssueUpdate"):
			if req.Variables["id"] != issueID {
				t.Errorf("issueUpdate id = %v", req.Variables["id"])
			}
			issueState, _ = req.Variables["stateId"].(string)
			updates = append(updates, issueState)
			_, _ = w.Write([]byte(`{"data":{"issueUpdate":{"success":true,"issue":{"identifier":"ENG-123","url":"https://linear.app/acme/issue/ENG-123/x","state":` + stateJSON(issueState) + `}}}}`))
		case strings.Contains(req.Query, "issue(id: $id)"):
			if id := req.Variables["id"]; id != "ENG-123" && id != issueID {
				_, _ = w.Write([]byte(notFound))
				return
			}
			_, _ = w.Write([]byte(strings.Replace(issue, "RELATIONS", relations, 1)))
		default:
			t.Errorf("unexpected query %s", req.Query)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	return mux
}

func setup(t *testing.T, secret string) *host.Host {
	t.Helper()
	srv := httptest.NewServer(api(t))
	t.Cleanup(srv.Close)
	cred := host.CredentialSpec{Kind: connector.CredentialToken, Ref: "keychain://minimill/linear"}
	sec := &connectortest.Secrets{}
	sec.Set("sandbox", cred.Ref, secret)
	h := host.New(host.Options{
		Supervisor: &connectortest.Supervisor{Connectors: map[string]func() connectorsdk.Connector{
			"linear": func() connectorsdk.Connector { return linear.New() },
		}},
		Secrets: sec,
		Bindings: &connectortest.Bindings{ByScope: map[base.Scope]map[string]host.Binding{
			"sandbox": {"linear": {Config: connectortest.MustJSON(linear.Config{APIURL: srv.URL + "/graphql"}), Credential: &cred}},
		}},
		CallTimeout: 5 * time.Second,
	})
	t.Cleanup(h.Close)
	return h
}

func getIssue(t *testing.T, h *host.Host, key string) (linear.Issue, error) {
	t.Helper()
	raw, err := h.Read(context.Background(), "sandbox", "linear", "issue.get", connectortest.MustJSON(map[string]string{"key": key}))
	if err != nil {
		return linear.Issue{}, err
	}
	var out linear.Issue
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out, nil
}

func TestIssueGet(t *testing.T) {
	h := setup(t, apiKey)
	if res, err := h.Check(context.Background(), "sandbox", "linear"); err != nil {
		t.Fatal(err)
	} else if res.Account != "Sam Rivera (sam@example.com)" {
		t.Errorf("account = %q", res.Account)
	}
	for _, key := range []string{
		"ENG-123",
		"eng-123",
		issueID,
		"https://linear.app/acme/issue/ENG-123/add-a-json-flag-to-the-cli",
		"https://linear.app/acme/issue/ENG-123",
	} {
		got, err := getIssue(t, h, key)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		if got.Key != "ENG-123" || got.ID != issueID || got.Summary != "Add a --json flag to the CLI" || got.Status != "Todo" ||
			got.Team != "Engineering" || got.Project != "Sandbox" || got.Assignee != "Sam Rivera" || got.Completed ||
			len(got.Labels) != 1 || got.Labels[0] != "agent-ready" || !strings.HasPrefix(got.URL, "https://linear.app/") ||
			!strings.Contains(got.Description, "Keep the text output") {
			t.Fatalf("%s: unexpected issue: %+v", key, got)
		}
		// Oldest first; a comment without a user has no author.
		if len(got.Comments) != 2 || got.Comments[0].Author != "Dana" || got.Comments[0].Body != "Use encoding/json, no new dependency." ||
			got.Comments[1].Author != "" {
			t.Fatalf("comments: %+v", got.Comments)
		}
	}
}

func TestIssueGetErrors(t *testing.T) {
	h := setup(t, apiKey)
	_, err := getIssue(t, h, "ENG-999")
	if connector.KindOf(err) != connector.ErrNotFound || !strings.Contains(err.Error(), "Entity not found") {
		t.Fatalf("missing issue: %v", err)
	}
	if _, err := getIssue(t, h, "not an issue"); connector.KindOf(err) != connector.ErrInvalidInput {
		t.Fatalf("not an issue: %v", err)
	}

	wrong := setup(t, "wrong-key")
	if _, err := wrong.Check(context.Background(), "sandbox", "linear"); connector.KindOf(err) != connector.ErrUnauthorized {
		t.Fatalf("wrong key: %v", err)
	}
}

func updateIssue(t *testing.T, h *host.Host, key, status string) (linear.IssueUpdate, error) {
	t.Helper()
	raw, err := h.Act(context.Background(), "sandbox", "linear", linear.ActIssueUpdate,
		connectortest.MustJSON(map[string]string{"key": key, "status": status}), "run-1/step-"+status)
	if err != nil {
		return linear.IssueUpdate{}, err
	}
	var out linear.IssueUpdate
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out, nil
}

func TestIssueUpdate(t *testing.T) {
	h := setup(t, apiKey)
	// The team's first completed state by position, not by list order.
	got, err := updateIssue(t, h, "https://linear.app/acme/issue/ENG-123/x", "done")
	if err != nil {
		t.Fatal(err)
	}
	if got != (linear.IssueUpdate{Key: "ENG-123", URL: "https://linear.app/acme/issue/ENG-123/x", Status: "Done", Completed: true, Changed: true}) {
		t.Fatalf("done: %+v", got)
	}
	// Already done: nothing to change, so a retry is safe.
	if got, err := updateIssue(t, h, "ENG-123", "done"); err != nil || got.Changed || got.Status != "Done" {
		t.Fatalf("done again: %+v, %v", got, err)
	}
	if got, err := updateIssue(t, h, "eng-123", "in_progress"); err != nil || got.Status != "In Progress" || got.Completed {
		t.Fatalf("in_progress: %+v, %v", got, err)
	}
	if strings.Join(updates, ",") != "st-done,st-progress" {
		t.Fatalf("updates = %v", updates)
	}
}

func TestIssueUpdateErrors(t *testing.T) {
	h := setup(t, apiKey)
	if _, err := updateIssue(t, h, "ENG-999", "done"); connector.KindOf(err) != connector.ErrNotFound {
		t.Fatalf("missing issue: %v", err)
	}
	if _, err := updateIssue(t, h, "ENG-123", "shipped"); connector.KindOf(err) != connector.ErrInvalidInput {
		t.Fatalf("unknown status: %v", err)
	}
	if _, err := updateIssue(t, h, "not an issue", "done"); connector.KindOf(err) != connector.ErrInvalidInput {
		t.Fatalf("not an issue: %v", err)
	}
	if len(updates) != 0 {
		t.Fatalf("updates = %v", updates)
	}
}

func TestParseIssue(t *testing.T) {
	for in, want := range map[string]string{
		" ENG-123 ":                            "ENG-123",
		"eng-7":                                "ENG-7",
		"9C2F7A52-3B1E-4D0A-8F67-2A1B3C4D5E6F": issueID,
		"https://linear.app/acme/issue/ENG-123/some-title":         "ENG-123",
		"https://linear.app/acme/issue/OPS2-45":                    "OPS2-45",
		"https://linear.app/acme/issue/ENG-123/some-title#comment": "ENG-123",
	} {
		if got, ok := linear.ParseIssue(in); !ok || got != want {
			t.Errorf("ParseIssue(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "123", "ENG", "ENG-", "https://linear.app/acme/project/website", "https://example.com/issue"} {
		if got, ok := linear.ParseIssue(bad); ok {
			t.Errorf("ParseIssue(%q) = %q, want no issue", bad, got)
		}
	}
}

// listed is an issue as assignedIssues lists it.
func listed(n, updated, state string, labels ...string) string {
	var ls []string
	for _, l := range labels {
		ls = append(ls, `{"name":"`+l+`"}`)
	}
	return `{"id":"id-` + n + `","identifier":"ENG-` + n + `","title":"Issue ` + n + `","description":null,"updatedAt":"` + updated + `",` +
		`"url":"https://linear.app/acme/issue/ENG-` + n + `","state":{"name":"Todo","type":"` + state + `"},` +
		`"labels":{"nodes":[` + strings.Join(ls, ",") + `]},"assignee":{"name":"Sam Rivera"},"team":{"name":"Engineering"},"project":null}`
}

func poll(t *testing.T, h *host.Host, cursor connector.Cursor) connector.PollResult {
	t.Helper()
	res, err := h.Poll(context.Background(), "sandbox", "linear", []connector.Watch{{
		ID: linear.QueryAssigned, Query: linear.QueryAssigned, Events: []string{linear.EventAssigned, linear.EventChanged},
	}}, cursor)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestPollAssignedAndChanged(t *testing.T) {
	h := setup(t, apiKey)
	m, err := h.Manifest(context.Background(), "", "linear")
	if err != nil {
		t.Fatal(err)
	}
	if ev := m.Events[linear.EventChanged]; !strings.Contains(string(ev.PayloadSchema), "changed_fields") || !strings.Contains(string(ev.Example), "changed_fields") {
		t.Fatalf("changed event = %+v", ev)
	}
	if got := m.InterfaceEventOf(linear.EventAssigned); got != "tracker.ticket.assigned" {
		t.Fatalf("interface event = %q", got)
	}

	// The first poll only records the issues already assigned, over two pages.
	assignedIssues = [][]string{{listed("101", "2026-12-01T10:00:00.000Z", "unstarted")}, {listed("102", "2026-12-01T10:00:00.000Z", "started")}}
	first := poll(t, h, nil)
	if len(first.Events) != 0 || len(first.Cursor) == 0 {
		t.Fatalf("first poll = %+v", first)
	}

	// 103 is newly assigned; 101 got a label; 102 was only commented on.
	assignedIssues = [][]string{{
		listed("101", "2026-12-03T09:00:00.000Z", "unstarted", "agent-ready"),
		listed("102", "2026-12-03T09:30:00.000Z", "started"),
		listed("103", "2026-12-03T10:00:00.000Z", "backlog"),
	}}
	second := poll(t, h, first.Cursor)
	byType := map[string]connector.Event{}
	for _, e := range second.Events {
		byType[e.Type] = e
	}
	if len(second.Events) != 2 {
		t.Fatalf("events = %+v", second.Events)
	}
	a := byType[linear.EventAssigned]
	if a.ID != "linear:id-103:assigned:2026-12-03T10:00:00Z" || a.Resource != "linear:id-103" || !a.OccurredAt.Equal(time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("assigned = %+v", a)
	}
	var p linear.Ticket
	if err := json.Unmarshal(a.Payload, &p); err != nil || p.Key != "ENG-103" || p.ID != "id-103" || p.Status != "Todo" ||
		p.Team != "Engineering" || p.Description != "" || p.URL != "https://linear.app/acme/issue/ENG-103" {
		t.Fatalf("payload = %s, %v", a.Payload, err)
	}
	c := byType[linear.EventChanged]
	if c.ID != "linear:id-101:changed:2026-12-03T09:00:00Z" || !strings.Contains(string(c.Payload), `"labels":["agent-ready"]`) ||
		!strings.Contains(string(c.Payload), `"changed_fields":["labels"]`) {
		t.Fatalf("changed = %+v", c)
	}

	// No change, no events.
	if third := poll(t, h, second.Cursor); len(third.Events) != 0 {
		t.Fatalf("third poll = %+v", third.Events)
	}
}
