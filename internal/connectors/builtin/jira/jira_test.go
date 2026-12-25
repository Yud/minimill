package jira_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/connectors/builtin/jira"
	"github.com/Yud/minimill/internal/connectors/connectortest"
	"github.com/Yud/minimill/internal/connectors/host"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/connector"
)

// A trimmed response from Jira Cloud's GET /rest/api/3/issue/{key}.
const acme123 = `{
  "key": "ACME-123",
  "fields": {
    "summary": "Invoice totals are off by one cent",
    "status": {"name": "To Do"},
    "issuetype": {"name": "Bug"},
    "labels": ["agent-ready", "billing"],
    "assignee": {"displayName": "Ada Park"},
    "description": {
      "type": "doc", "version": 1,
      "content": [
        {"type": "paragraph", "content": [
          {"type": "text", "text": "Totals use "},
          {"type": "text", "text": "float64", "marks": [{"type": "code"}]},
          {"type": "text", "text": ". See "},
          {"type": "text", "text": "the spec", "marks": [{"type": "link", "attrs": {"href": "https://wiki.acme.test/rounding"}}]},
          {"type": "text", "text": "."}
        ]},
        {"type": "heading", "attrs": {"level": 3}, "content": [{"type": "text", "text": "Steps"}]},
        {"type": "orderedList", "content": [
          {"type": "listItem", "content": [{"type": "paragraph", "content": [{"type": "text", "text": "Create an invoice"}]}]},
          {"type": "listItem", "content": [
            {"type": "paragraph", "content": [{"type": "text", "text": "Add items", "marks": [{"type": "strong"}]}]},
            {"type": "bulletList", "content": [
              {"type": "listItem", "content": [{"type": "paragraph", "content": [{"type": "text", "text": "0.10 × 3"}]}]}
            ]}
          ]}
        ]},
        {"type": "codeBlock", "attrs": {"language": "go"}, "content": [{"type": "text", "text": "total := a + b"}]}
      ]
    },
    "comment": {"comments": [
      {"author": {"displayName": "Dana"}, "created": "2026-11-20T10:00:00.000+0000",
       "body": {"type": "doc", "version": 1, "content": [{"type": "paragraph", "content": [
         {"type": "mention", "attrs": {"text": "@Ada"}}, {"type": "text", "text": " can you take this?"}]}]}}
    ]}
  }
}`

const wantDescription = "Totals use `float64`. See [the spec](https://wiki.acme.test/rounding).\n\n" +
	"### Steps\n\n" +
	"1. Create an invoice\n" +
	"2. **Add items**\n" +
	"   - 0.10 × 3\n\n" +
	"```go\ntotal := a + b\n```"

func setup(t *testing.T, cfg jira.Config, cred host.CredentialSpec, secret string, handler http.Handler) *host.Host {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	cfg.BaseURL = srv.URL
	sec := &connectortest.Secrets{}
	sec.Set("acme", cred.Ref, secret)
	h := host.New(host.Options{
		Supervisor: &connectortest.Supervisor{Connectors: map[string]func() connectorsdk.Connector{
			"jira": func() connectorsdk.Connector { return jira.New() },
		}},
		Secrets: sec,
		Bindings: &connectortest.Bindings{ByScope: map[base.Scope]map[string]host.Binding{
			"acme": {"jira": {Config: connectortest.MustJSON(cfg), Credential: &cred}},
		}},
		CallTimeout: 5 * time.Second,
	})
	t.Cleanup(h.Close)
	return h
}

func cloudAPI(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	authed := func(r *http.Request) bool {
		u, p, ok := r.BasicAuth()
		return ok && u == "ada@acme.test" && p == "api-token"
	}
	mux.HandleFunc("GET /rest/api/3/myself", func(w http.ResponseWriter, r *http.Request) {
		if !authed(r) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"accountId":"1","displayName":"Sam Rivera","emailAddress":"sam@example.com"}`))
	})
	mux.HandleFunc("GET /rest/api/3/issue/{key}", func(w http.ResponseWriter, r *http.Request) {
		if !authed(r) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.PathValue("key") != "ACME-123" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"errorMessages":["Issue does not exist or you do not have permission to see it."],"errors":{}}`))
			return
		}
		_, _ = w.Write([]byte(acme123))
	})
	return mux
}

var cloudCred = host.CredentialSpec{Kind: connector.CredentialBasic, Username: "ada@acme.test", Ref: "op://Acme/jira/token"}

func getIssue(t *testing.T, h *host.Host, key string) (jira.Issue, error) {
	t.Helper()
	raw, err := h.Read(context.Background(), "acme", "jira", "issue.get", connectortest.MustJSON(map[string]string{"key": key}))
	if err != nil {
		return jira.Issue{}, err
	}
	var is jira.Issue
	if err := json.Unmarshal(raw, &is); err != nil {
		t.Fatal(err)
	}
	return is, nil
}

func TestIssueGetCloud(t *testing.T) {
	h := setup(t, jira.Config{}, cloudCred, "api-token", cloudAPI(t))
	if res, err := h.Check(context.Background(), "acme", "jira"); err != nil {
		t.Fatal(err)
	} else if res.Account != "Sam Rivera (sam@example.com)" {
		t.Errorf("account = %q", res.Account)
	}

	for _, key := range []string{"ACME-123", "acme-123", "https://acme.atlassian.net/browse/ACME-123?focusedCommentId=5"} {
		is, err := getIssue(t, h, key)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		if is.Key != "ACME-123" || is.Summary != "Invoice totals are off by one cent" || is.Status != "To Do" ||
			is.IssueType != "Bug" || is.Assignee != "Ada Park" || len(is.Labels) != 2 {
			t.Fatalf("%s: unexpected issue: %+v", key, is)
		}
		if is.Description != wantDescription {
			t.Fatalf("description:\n%s\n\nwant:\n%s", is.Description, wantDescription)
		}
		if len(is.Comments) != 1 || is.Comments[0].Body != "@Ada can you take this?" || is.Comments[0].Author != "Dana" {
			t.Fatalf("unexpected comments: %+v", is.Comments)
		}
	}
}

func TestIssueGetErrors(t *testing.T) {
	h := setup(t, jira.Config{}, cloudCred, "api-token", cloudAPI(t))

	_, err := getIssue(t, h, "ACME-999")
	if connector.KindOf(err) != connector.ErrNotFound {
		t.Fatalf("want not_found, got %v", err)
	}
	// the tracker's message reaches the run page.
	if want := "Issue does not exist"; err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("want the error to include %q, got %v", want, err)
	}

	_, err = getIssue(t, h, "no key here")
	if connector.KindOf(err) != connector.ErrInvalidInput {
		t.Fatalf("want invalid_input, got %v", err)
	}
}

func TestDataCenterWithPAT(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /rest/api/2/issue/{key}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer pat-123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"key":"OPS-7","fields":{"summary":"s","description":"plain *wiki* text","status":{"name":"Open"},"labels":[],"comment":{"comments":[]}}}`))
	})
	cred := host.CredentialSpec{Kind: connector.CredentialToken, Ref: "keychain://minimill/acme-jira"}
	h := setup(t, jira.Config{APIVersion: 2}, cred, "pat-123", mux)

	is, err := getIssue(t, h, "OPS-7")
	if err != nil {
		t.Fatal(err)
	}
	if is.Description != "plain *wiki* text" || is.Assignee != "" || len(is.Comments) != 0 {
		t.Fatalf("unexpected issue: %+v", is)
	}
}

func TestParseKey(t *testing.T) {
	cases := map[string]string{
		"ACME-123":                               "ACME-123",
		" acme-9 ":                               "ACME-9",
		"https://jira-2.acme.test/browse/OPS-12": "OPS-12",
		"https://acme.atlassian.net/jira/software/projects/ACME/boards/1?selectedIssue=ACME-77": "ACME-77",
	}
	for in, want := range cases {
		got, ok := jira.ParseKey(in)
		if !ok || got != want {
			t.Errorf("ParseKey(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	if _, ok := jira.ParseKey("not a key"); ok {
		t.Error("ParseKey accepted a string without a key")
	}
}

// searched is an issue as a search lists it.
func searched(key, updated string, labels ...string) string {
	l, _ := json.Marshal(append([]string{}, labels...))
	return `{"key":"` + key + `","fields":{"summary":"Issue ` + key + `","status":{"name":"To Do"},"issuetype":{"name":"Task"},` +
		`"labels":` + string(l) + `,"assignee":{"displayName":"Ada"},"updated":"` + updated + `"}}`
}

// searchAPI serves Cloud's search/jql (pages by token) and Data Center's
// search (pages by offset) from the same issue list, two to a page.
func searchAPI(t *testing.T, issues *[]string) http.Handler {
	mux := http.NewServeMux()
	page := func(r *http.Request, from int) ([]string, int) {
		q := r.URL.Query()
		if !strings.Contains(q.Get("jql"), "assignee = currentUser()") || !strings.Contains(q.Get("fields"), "updated") {
			t.Errorf("search query = %s", r.URL.RawQuery)
		}
		all := *issues
		to := min(from+2, len(all))
		return all[from:to], to
	}
	mux.HandleFunc("GET /rest/api/3/search/jql", func(w http.ResponseWriter, r *http.Request) {
		from := 0
		if tok := r.URL.Query().Get("nextPageToken"); tok != "" {
			fmt.Sscanf(tok, "from-%d", &from)
		}
		got, to := page(r, from)
		last := to >= len(*issues)
		next := ""
		if !last {
			next = fmt.Sprintf(`,"nextPageToken":"from-%d"`, to)
		}
		fmt.Fprintf(w, `{"issues":[%s],"isLast":%v%s}`, strings.Join(got, ","), last, next)
	})
	mux.HandleFunc("GET /rest/api/2/search", func(w http.ResponseWriter, r *http.Request) {
		from := 0
		fmt.Sscanf(r.URL.Query().Get("startAt"), "%d", &from)
		got, _ := page(r, from)
		fmt.Fprintf(w, `{"issues":[%s],"startAt":%d,"total":%d}`, strings.Join(got, ","), from, len(*issues))
	})
	return mux
}

func TestPollAssignedAndChanged(t *testing.T) {
	for _, version := range []int{3, 2} {
		t.Run(fmt.Sprintf("api v%d", version), func(t *testing.T) {
			issues := []string{
				searched("ACME-1", "2026-12-01T10:00:00.000+0000"),
				searched("ACME-2", "2026-12-01T10:00:00.000+0000"),
				searched("ACME-3", "2026-12-01T10:00:00.000+0000"),
			}
			h := setup(t, jira.Config{APIVersion: version}, cloudCred, "api-token", searchAPI(t, &issues))
			poll := func(cursor connector.Cursor) connector.PollResult {
				t.Helper()
				res, err := h.Poll(context.Background(), "acme", "jira", []connector.Watch{{
					ID: jira.QueryAssigned, Query: jira.QueryAssigned, Events: []string{jira.EventAssigned, jira.EventChanged},
				}}, cursor)
				if err != nil {
					t.Fatal(err)
				}
				return res
			}
			first := poll(nil)
			if len(first.Events) != 0 {
				t.Fatalf("first poll = %+v", first.Events)
			}
			// ACME-4 is newly assigned (on the second page); ACME-2 got a
			// label; ACME-3 was only touched.
			issues = []string{
				searched("ACME-1", "2026-12-01T10:00:00.000+0000"),
				searched("ACME-2", "2026-12-03T09:00:00.000+0100", "agent-ready"),
				searched("ACME-3", "2026-12-03T09:30:00.000+0000"),
				searched("ACME-4", "2026-12-03T10:00:00.000+0000"),
			}
			second := poll(first.Cursor)
			if len(second.Events) != 2 {
				t.Fatalf("events = %+v", second.Events)
			}
			byType := map[string]connector.Event{}
			for _, e := range second.Events {
				byType[e.Type] = e
			}
			site := strings.TrimPrefix(strings.TrimPrefix(byType[jira.EventAssigned].Links[0], "http://"), "https://")
			site = site[:strings.Index(site, "/")]
			a := byType[jira.EventAssigned]
			if a.ID != "jira:"+site+":ACME-4:assigned:2026-12-03T10:00:00Z" || a.Resource != "jira:ACME-4" {
				t.Fatalf("assigned = %+v", a)
			}
			var p jira.Ticket
			if err := json.Unmarshal(a.Payload, &p); err != nil || p.Key != "ACME-4" || p.Status != "To Do" || p.IssueType != "Task" || !strings.HasSuffix(p.URL, "/browse/ACME-4") {
				t.Fatalf("payload = %s, %v", a.Payload, err)
			}
			// Jira's +0100 is read as such: 09:00 there is 08:00 UTC.
			if c := byType[jira.EventChanged]; c.ID != "jira:"+site+":ACME-2:changed:2026-12-03T08:00:00Z" || !strings.Contains(string(c.Payload), `"changed_fields":["labels"]`) {
				t.Fatalf("changed = %+v", c)
			}
			if third := poll(second.Cursor); len(third.Events) != 0 {
				t.Fatalf("third poll = %+v", third.Events)
			}
		})
	}
}

// TestPollSearches checks searches with parameters: each watch keeps its
// own listing in the cursor, and its events name it, with ids of their own.
func TestPollSearches(t *testing.T) {
	byJQL := map[string][]string{
		"project = ACME": {searched("ACME-1", "2026-12-01T10:00:00.000+0000")},
		"project = BETA": {searched("BETA-1", "2026-12-01T10:00:00.000+0000")},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /rest/api/3/search/jql", func(w http.ResponseWriter, r *http.Request) {
		jql := r.URL.Query().Get("jql")
		if strings.Contains(jql, "assignee = currentUser()") {
			jql = "project = ACME"
		}
		fmt.Fprintf(w, `{"issues":[%s],"isLast":true}`, strings.Join(byJQL[jql], ","))
	})
	h := setup(t, jira.Config{APIVersion: 3}, cloudCred, "api-token", mux)
	watches := []connector.Watch{
		{ID: jira.QueryAssigned, Query: jira.QueryAssigned, Events: []string{jira.EventAssigned}},
		{ID: "issues.search#acme", Query: jira.QuerySearch, Input: json.RawMessage(`{"jql":"project = ACME"}`), Events: []string{jira.EventMatched, jira.EventSearchChanged}},
		{ID: "issues.search#beta", Query: jira.QuerySearch, Input: json.RawMessage(`{"jql":"project = BETA"}`), Events: []string{jira.EventMatched}},
	}
	poll := func(cursor connector.Cursor) connector.PollResult {
		t.Helper()
		res, err := h.Poll(context.Background(), "acme", "jira", watches, cursor)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	first := poll(nil)
	if len(first.Events) != 0 || !strings.Contains(string(first.Cursor), `"issues.search#beta"`) {
		t.Fatalf("first poll = %+v, cursor %s", first.Events, first.Cursor)
	}
	// ACME-2 is new: assigned to you (it's in your listing too) and
	// matched by the ACME search. BETA-1 changed, but that watch doesn't
	// want changes.
	byJQL["project = ACME"] = append(byJQL["project = ACME"], searched("ACME-2", "2026-12-03T10:00:00.000+0000"))
	byJQL["project = BETA"] = []string{searched("BETA-1", "2026-12-03T10:00:00.000+0000", "agent-ready")}
	second := poll(first.Cursor)
	got := map[string]connector.Event{}
	for _, e := range second.Events {
		got[e.Type] = e
	}
	if len(second.Events) != 2 {
		t.Fatalf("events = %+v", second.Events)
	}
	a, m := got[jira.EventAssigned], got[jira.EventMatched]
	if len(a.Watches) != 1 || a.Watches[0] != jira.QueryAssigned || strings.Contains(a.ID, "search") {
		t.Fatalf("assigned = %+v", a)
	}
	if len(m.Watches) != 1 || m.Watches[0] != "issues.search#acme" || !strings.Contains(m.ID, ":issues.search#acme:ACME-2:matched:") {
		t.Fatalf("matched = %+v", m)
	}

	// A search without a jql is the caller's mistake.
	_, err := h.Poll(context.Background(), "acme", "jira", []connector.Watch{{ID: "s", Query: jira.QuerySearch, Events: []string{jira.EventMatched}}}, nil)
	if err == nil || !strings.Contains(err.Error(), "needs a jql") {
		t.Fatalf("no jql: %v", err)
	}
}

// TestPollOldCursor checks that a cursor from before watches had their
// own is kept as the assigned watch's: no baseline again.
func TestPollOldCursor(t *testing.T) {
	issues := []string{searched("ACME-1", "2026-12-01T10:00:00.000+0000")}
	h := setup(t, jira.Config{APIVersion: 3}, cloudCred, "api-token", searchAPI(t, &issues))
	w := []connector.Watch{{ID: jira.QueryAssigned, Query: jira.QueryAssigned, Events: []string{jira.EventAssigned}}}
	first, err := h.Poll(context.Background(), "acme", "jira", w, nil)
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Watches map[string]json.RawMessage `json:"watches"`
	}
	if err := json.Unmarshal(first.Cursor, &c); err != nil {
		t.Fatal(err)
	}
	old := c.Watches[jira.QueryAssigned]
	issues = append(issues, searched("ACME-2", "2026-12-03T10:00:00.000+0000"))
	second, err := h.Poll(context.Background(), "acme", "jira", w, connector.Cursor(old))
	if err != nil || len(second.Events) != 1 {
		t.Fatalf("after an old cursor: %+v, %v", second.Events, err)
	}
}

// TestPollCurrent checks listing what matches now: every issue, as the
// type asked for, with ids of its own, and the cursor left as it was.
func TestPollCurrent(t *testing.T) {
	issues := []string{
		searched("ACME-1", "2026-12-01T10:00:00.000+0000", "agent-ready"),
		searched("ACME-2", "2026-12-02T10:00:00.000+0000"),
	}
	h := setup(t, jira.Config{}, cloudCred, "api-token", searchAPI(t, &issues))
	res, err := h.Poll(context.Background(), "acme", "jira", []connector.Watch{{
		ID: jira.QueryAssigned, Query: jira.QueryAssigned, Events: []string{jira.EventChanged}, Current: true,
	}}, connector.Cursor(`{"watches":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(res.Cursor) != `{"watches":{}}` {
		t.Fatalf("cursor = %s", res.Cursor)
	}
	if len(res.Events) != 2 {
		t.Fatalf("events = %+v", res.Events)
	}
	e := res.Events[0]
	if e.Type != jira.EventChanged || !strings.Contains(e.ID, ":ACME-1:current-changed:2026-12-01T10:00:00Z") ||
		!strings.Contains(string(e.Payload), `"changed_fields":[]`) || len(e.Watches) != 1 || e.Watches[0] != jira.QueryAssigned {
		t.Fatalf("event = %+v", e)
	}
}
