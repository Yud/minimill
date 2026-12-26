package jira_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/connectors/builtin/jira"
	"github.com/Yud/minimill/internal/connectors/connectortest"
	"github.com/Yud/minimill/internal/connectors/host"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/connector"
)

// suiteFake is a fake Jira Cloud for the shared tracker suite. Its clock
// moves forward on every change. It keeps a comment's body as it was
// posted, a document of paragraphs.
type suiteFake struct {
	mu      sync.Mutex
	clock   int
	tickets []*suiteTicket
}

type suiteTicket struct {
	connectortest.TicketSpec
	id, key          string
	created, updated int
	locked           bool
	// category is the status category: new, indeterminate or done.
	category string
	comments []suiteComment
}

type suiteComment struct {
	id, author string
	body       map[string]any
	at         int
}

const viewer = "Sam Rivera"

var _ connectortest.TrackerFake = (*suiteFake)(nil)

func (f *suiteFake) tick() int { f.clock++; return f.clock }

func stamp(n int) string {
	return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(n) * time.Second).Format("2006-01-02T15:04:05.000-0700")
}

func (f *suiteFake) find(key string) *suiteTicket {
	for _, t := range f.tickets {
		if t.key == key {
			return t
		}
	}
	return nil
}

func (t *suiteTicket) setStatus(status string) {
	t.Status = status
	t.category = "new"
	if status == "done" || status == "canceled" {
		t.category = "done" // Jira can't tell them apart
	}
}

func (f *suiteFake) AddTicket(s connectortest.TicketSpec) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := f.tick()
	t := &suiteTicket{TicketSpec: s, id: fmt.Sprint(10000 + n), key: fmt.Sprintf("ACME-%d", n), created: n, updated: n}
	t.setStatus(s.Status)
	f.tickets = append(f.tickets, t)
	return t.key
}

func (f *suiteFake) UpdateTicket(key string, change func(*connectortest.TicketSpec)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.find(key)
	change(&t.TicketSpec)
	t.setStatus(t.Status)
	t.updated = f.tick()
}

func doc(paragraphs ...string) map[string]any {
	var content []any
	for _, p := range paragraphs {
		content = append(content, map[string]any{"type": "paragraph", "content": []any{map[string]any{"type": "text", "text": p}}})
	}
	return map[string]any{"type": "doc", "version": 1, "content": content}
}

func (f *suiteFake) AddComment(key, author, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.find(key)
	n := f.tick()
	t.comments = append(t.comments, suiteComment{id: fmt.Sprint(n), author: author, body: doc(body), at: n})
	t.updated = n
}

// text is a paragraph's text.
func text(p any) string {
	var b strings.Builder
	for _, n := range p.(map[string]any)["content"].([]any) {
		n := n.(map[string]any)
		if n["type"] == "hardBreak" {
			b.WriteString("\n")
		}
		if s, ok := n["text"].(string); ok {
			b.WriteString(s)
		}
	}
	return b.String()
}

// Comments are what a page shows: Minimill's closing line is left out.
func (f *suiteFake) Comments(key string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.find(key).comments {
		var ps []string
		for _, p := range c.body["content"].([]any) {
			ps = append(ps, text(p))
		}
		if len(ps) > 1 && ps[len(ps)-1] == "Posted by Minimill" {
			ps = ps[:len(ps)-1]
		}
		out = append(out, strings.Join(ps, "\n\n"))
	}
	return out
}

// lastParagraph is the closing paragraph of the ticket's newest comment, as
// the API holds it.
func (f *suiteFake) lastParagraph(key string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	cs := f.find(key).comments
	ps := cs[len(cs)-1].body["content"].([]any)
	return ps[len(ps)-1].(map[string]any)
}

func (f *suiteFake) Status(key string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.find(key).category == "done" {
		return "done"
	}
	return "open"
}

func (f *suiteFake) Lock(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.find(key).locked = true
}

func js(v any) string { b, _ := json.Marshal(v); return string(b) }

var statusNames = map[string]string{"new": "To Do", "indeterminate": "In Progress", "done": "Done"}

func (t *suiteTicket) node(withComments bool) map[string]any {
	assignee := t.Assignee
	if assignee == "" {
		assignee = viewer
	}
	f := map[string]any{
		"summary": t.Title, "description": nil, "labels": []any{},
		"status":    map[string]any{"name": statusNames[t.category], "statusCategory": map[string]any{"key": t.category}},
		"issuetype": map[string]any{"name": "Task"}, "assignee": map[string]any{"displayName": assignee},
		"created": stamp(t.created), "updated": stamp(t.updated),
	}
	if t.Project != "" {
		f["project"] = map[string]any{"name": t.Project}
	}
	if withComments {
		cs := []any{}
		for _, c := range t.comments {
			cs = append(cs, map[string]any{"id": c.id, "body": c.body, "created": stamp(c.at), "author": map[string]any{"displayName": c.author}})
		}
		f["comment"] = map[string]any{"comments": cs}
	}
	return map[string]any{"id": t.id, "key": t.key, "fields": f}
}

func (f *suiteFake) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	fail := func(w http.ResponseWriter, code int, msg string) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(js(map[string]any{"errorMessages": []string{msg}, "errors": map[string]any{}})))
	}
	mux.HandleFunc("GET /rest/api/3/myself", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"displayName":"` + viewer + `","emailAddress":"sam@example.com"}`))
	})
	mux.HandleFunc("GET /rest/api/3/search/jql", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		q := r.URL.Query()
		jql := q.Get("jql")
		var found []*suiteTicket
		switch {
		case strings.Contains(jql, "assignee = currentUser()"):
			for _, tk := range f.tickets {
				if (tk.Assignee == "" || tk.Assignee == viewer) && tk.category != "done" {
					found = append(found, tk)
				}
			}
		case strings.HasPrefix(jql, "created is not EMPTY ORDER BY created DESC"):
			found = slices.Clone(f.tickets)
		case strings.HasPrefix(jql, `created >= "`):
			// Minutes in the account's time zone, which is UTC here.
			since, err := time.Parse("2006-01-02 15:04", strings.Split(jql, `"`)[1])
			if err != nil {
				t.Errorf("jql %s: %v", jql, err)
			}
			for _, tk := range f.tickets {
				if at := time.Date(2026, 1, 1, 0, 0, tk.created, 0, time.UTC); !at.Before(since) {
					found = append(found, tk)
				}
			}
		default:
			t.Errorf("unexpected jql %s", jql)
		}
		if strings.HasSuffix(jql, "ORDER BY created DESC") {
			slices.Reverse(found) // newest first
		}
		withComments := strings.Contains(q.Get("fields"), "comment")
		max := 100
		fmt.Sscan(q.Get("maxResults"), &max)
		more := len(found) > max
		if more {
			found = found[:max]
		}
		nodes := []any{}
		for _, tk := range found {
			nodes = append(nodes, tk.node(withComments))
		}
		out := map[string]any{"issues": nodes, "isLast": !more}
		if more {
			out["nextPageToken"] = "more"
		}
		_, _ = w.Write([]byte(js(out)))
	})
	mux.HandleFunc("GET /rest/api/3/issue/{key}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		tk := f.find(r.PathValue("key"))
		if tk == nil {
			fail(w, http.StatusNotFound, "Issue does not exist")
			return
		}
		_, _ = w.Write([]byte(js(tk.node(false))))
	})
	mux.HandleFunc("GET /rest/api/3/issue/{key}/transitions", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.find(r.PathValue("key")) == nil {
			fail(w, http.StatusNotFound, "Issue does not exist")
			return
		}
		var ts []any
		for _, c := range []struct{ id, cat string }{{"11", "new"}, {"21", "indeterminate"}, {"31", "done"}} {
			ts = append(ts, map[string]any{"id": c.id, "name": statusNames[c.cat],
				"to": map[string]any{"name": statusNames[c.cat], "statusCategory": map[string]any{"key": c.cat}}})
		}
		_, _ = w.Write([]byte(js(map[string]any{"transitions": ts})))
	})
	mux.HandleFunc("POST /rest/api/3/issue/{key}/transitions", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		tk := f.find(r.PathValue("key"))
		var in struct {
			Transition struct {
				ID string `json:"id"`
			} `json:"transition"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if tk.locked {
			fail(w, http.StatusBadRequest, "The workflow doesn't allow this move")
			return
		}
		tk.category = map[string]string{"11": "new", "21": "indeterminate", "31": "done"}[in.Transition.ID]
		tk.Status = map[string]string{"new": "open", "indeterminate": "open", "done": "done"}[tk.category]
		tk.updated = f.tick()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /rest/api/3/issue/{key}/comment", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		tk := f.find(r.PathValue("key"))
		var in struct {
			Body map[string]any `json:"body"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Body == nil {
			t.Errorf("comment body: %v", err)
		}
		n := f.tick()
		tk.comments = append(tk.comments, suiteComment{id: fmt.Sprint(n), author: viewer, body: in.Body, at: n})
		tk.updated = n
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(js(map[string]any{"id": fmt.Sprint(n)})))
	})
	return mux
}

func suiteEnv(t *testing.T, fake *suiteFake) connectortest.TrackerEnv {
	srv := httptest.NewServer(fake.handler(t))
	t.Cleanup(srv.Close)
	cred := host.CredentialSpec{Kind: connector.CredentialBasic, Username: "sam@example.com", Ref: "keychain://minimill/jira"}
	sec := &connectortest.Secrets{}
	sec.Set("sandbox", cred.Ref, "api-token")
	h := host.New(host.Options{
		Supervisor: &connectortest.Supervisor{Connectors: map[string]func() connectorsdk.Connector{
			"jira": func() connectorsdk.Connector { return jira.New() },
		}},
		Secrets: sec,
		Bindings: &connectortest.Bindings{ByScope: map[base.Scope]map[string]host.Binding{
			"sandbox": {"jira": {Config: connectortest.MustJSON(jira.Config{BaseURL: srv.URL}), Credential: &cred}},
		}},
		CallTimeout: 5 * time.Second,
	})
	t.Cleanup(h.Close)
	return connectortest.TrackerEnv{
		Fake: fake,
		Poll: func(ws []connector.Watch, c connector.Cursor) (connector.PollResult, error) {
			return h.Poll(context.Background(), "sandbox", "jira", ws, c)
		},
		Act: func(name string, in json.RawMessage) (json.RawMessage, error) {
			return h.Act(context.Background(), "sandbox", "jira", name, in, "run-1/step")
		},
	}
}

// TestTrackerSuite runs the shared tracker suite on Jira.
func TestTrackerSuite(t *testing.T) {
	connectortest.Tracker{
		Manifest: jira.New().Manifest(),
		Setup:    func(t *testing.T) connectortest.TrackerEnv { return suiteEnv(t, &suiteFake{}) },
		NoTeams:  true,
	}.Run(t)
}

// TestOwnCommentsAreSkipped: a comment posted through the connector ends
// with the footer and isn't reported, and a person's is.
func TestOwnCommentsAreSkipped(t *testing.T) {
	fake := &suiteFake{}
	env := suiteEnv(t, fake)
	key := fake.AddTicket(connectortest.TicketSpec{Title: "Mine"})
	w := connector.Watch{ID: "c", Query: jira.QueryCommented, Events: []string{jira.EventCommented}, Input: connectortest.MustJSON(map[string]any{})}
	res, err := env.Poll([]connector.Watch{w}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.Act(jira.ActIssueComment, connectortest.MustJSON(map[string]any{"key": key, "body": "On it.\n\nSecond\nline."})); err != nil {
		t.Fatal(err)
	}
	if got := fake.Comments(key); !slices.Equal(got, []string{"On it.\n\nSecond\nline."}) {
		t.Fatalf("shown = %q", got)
	}
	if p := js(fake.lastParagraph(key)); !strings.Contains(p, `"Posted by Minimill"`) || !strings.Contains(p, `"em"`) {
		t.Fatalf("closing paragraph = %s", p)
	}
	res, err = env.Poll([]connector.Watch{w}, res.Cursor)
	if err != nil || len(res.Events) != 0 {
		t.Fatalf("own comment: events = %v, %v", res.Events, err)
	}
	fake.AddComment(key, "dana", "Thanks.")
	res, err = env.Poll([]connector.Watch{w}, res.Cursor)
	if err != nil || len(res.Events) != 1 {
		t.Fatalf("a person's comment: events = %v, %v", res.Events, err)
	}
}

// TestUpdateWithoutSuchTransition: canceled changes nothing and says why;
// so does a status the issue has no transition to, and an issue already in
// the category changes nothing.
func TestUpdateWithoutSuchTransition(t *testing.T) {
	fake := &suiteFake{}
	env := suiteEnv(t, fake)
	key := fake.AddTicket(connectortest.TicketSpec{Title: "Mine"})
	out, err := env.Act(jira.ActIssueUpdate, connectortest.MustJSON(map[string]any{"key": key, "status": "canceled"}))
	var got jira.IssueUpdate
	if err != nil || json.Unmarshal(out, &got) != nil || got.Changed || got.Reason == "" || got.Status != "To Do" {
		t.Fatalf("canceled: %s, %v", out, err)
	}
	out, err = env.Act(jira.ActIssueUpdate, connectortest.MustJSON(map[string]any{"key": key, "status": "todo"}))
	if err != nil || !strings.Contains(string(out), `"changed":false`) || strings.Contains(string(out), "reason") {
		t.Fatalf("already todo: %s, %v", out, err)
	}
	out, err = env.Act(jira.ActIssueUpdate, connectortest.MustJSON(map[string]any{"key": key, "status": "in_progress"}))
	if err != nil || !strings.Contains(string(out), `"status":"In Progress"`) || !strings.Contains(string(out), `"changed":true`) {
		t.Fatalf("in progress: %s, %v", out, err)
	}
}

// TestUpdateNeedsFields: a transition that asks for fields isn't taken.
func TestUpdateNeedsFields(t *testing.T) {
	var posted bool
	mux := http.NewServeMux()
	mux.HandleFunc("GET /rest/api/3/issue/{key}", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"key":"ACME-1","fields":{"status":{"name":"To Do","statusCategory":{"key":"new"}}}}`))
	})
	mux.HandleFunc("GET /rest/api/3/issue/{key}/transitions", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"transitions":[{"id":"31","name":"Done","to":{"name":"Done","statusCategory":{"key":"done"}},` +
			`"fields":{"resolution":{"required":true,"hasDefaultValue":false,"name":"Resolution"},"labels":{"required":false,"name":"Labels"}}}]}`))
	})
	mux.HandleFunc("POST /rest/api/3/issue/{key}/transitions", func(w http.ResponseWriter, r *http.Request) { posted = true })
	h := setup(t, jira.Config{}, cloudCred, "api-token", mux)
	raw, err := h.Act(context.Background(), "acme", "jira", jira.ActIssueUpdate, connectortest.MustJSON(map[string]any{"key": "ACME-1", "status": "done"}), "run-1/step")
	if err != nil || !strings.Contains(string(raw), `"changed":false`) || !strings.Contains(string(raw), "needs fields: Resolution") || posted {
		t.Fatalf("output = %s, %v, posted %v", raw, err, posted)
	}
}

// TestCommentOnDataCenter: v2 takes the comment as text, ending with the
// footer, and reads it back as Markdown.
func TestCommentOnDataCenter(t *testing.T) {
	var body string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /rest/api/2/issue/ACME-1/comment", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Body string `json:"body"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		body = in.Body
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"7"}`))
	})
	h := setup(t, jira.Config{APIVersion: 2}, host.CredentialSpec{Kind: connector.CredentialToken, Ref: "op://Acme/jira/token"}, "pat", mux)
	raw, err := h.Act(context.Background(), "acme", "jira", jira.ActIssueComment, connectortest.MustJSON(map[string]any{"key": "ACME-1", "body": "On it."}), "run-1/step")
	if err != nil || body != "On it.\n\n_Posted by Minimill_" || !strings.Contains(string(raw), "/browse/ACME-1?focusedCommentId=7") {
		t.Fatalf("body = %q, output = %s, %v", body, raw, err)
	}
}

// TestCreatedKeepsItsPlace: a poll with the cursor of the last asks for the
// issues made since, and the same issue isn't reported twice even when the
// search returns it again.
func TestCreatedKeepsItsPlace(t *testing.T) {
	fake := &suiteFake{}
	env := suiteEnv(t, fake)
	w := connector.Watch{ID: "n", Query: jira.QueryCreated, Events: []string{jira.EventCreated}, Input: connectortest.MustJSON(map[string]any{})}
	res, err := env.Poll([]connector.Watch{w}, nil) // nothing yet
	if err != nil || len(res.Events) != 0 {
		t.Fatalf("first: %v, %v", res.Events, err)
	}
	var keys []string
	for i := 0; i < 3; i++ {
		keys = append(keys, fake.AddTicket(connectortest.TicketSpec{Title: "New"}))
	}
	res, err = env.Poll([]connector.Watch{w}, res.Cursor)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range res.Events {
		got = append(got, strings.TrimPrefix(e.Resource, "jira:"))
	}
	sort.Strings(got)
	if !slices.Equal(got, keys) {
		t.Fatalf("created = %v, want %v", got, keys)
	}
	if res, err = env.Poll([]connector.Watch{w}, res.Cursor); err != nil || len(res.Events) != 0 {
		t.Fatalf("again: %v, %v", res.Events, err)
	}
}
