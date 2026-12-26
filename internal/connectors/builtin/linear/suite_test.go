package linear_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/connectors/builtin/linear"
	"github.com/Yud/minimill/internal/connectors/builtin/ticketwatch"
	"github.com/Yud/minimill/internal/connectors/connectortest"
	"github.com/Yud/minimill/internal/connectors/host"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/connector"
)

// suiteFake is a fake Linear for the shared tracker suite. Its clock moves
// forward on every change, and it keeps a comment's body as it was posted:
// the hidden note stays in the API's body and isn't shown on the page.
type suiteFake struct {
	mu      sync.Mutex
	clock   int
	next    int
	tickets []*suiteTicket
}

type suiteTicket struct {
	connectortest.TicketSpec
	id, key          string
	created, updated int
	locked           bool
	comments         []suiteComment
	stateType        string
}

type suiteComment struct {
	id, author, body string
	at               int
}

const viewer = "Sam Rivera"

var _ connectortest.TrackerFake = (*suiteFake)(nil)

func (f *suiteFake) tick() int { f.clock++; return f.clock }

func stamp(n int) string {
	return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(n) * time.Second).Format("2006-01-02T15:04:05.000Z")
}

func (f *suiteFake) find(key string) *suiteTicket {
	for _, t := range f.tickets {
		if t.key == key || t.id == key {
			return t
		}
	}
	return nil
}

func (t *suiteTicket) setStatus(status string) {
	if status == "" {
		status = "open"
	}
	t.Status = status
	switch status {
	case "done":
		t.stateType = "completed"
	case "canceled":
		t.stateType = "canceled"
	default:
		t.stateType = "unstarted"
	}
}

func (f *suiteFake) AddTicket(s connectortest.TicketSpec) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	n := f.tick()
	t := &suiteTicket{TicketSpec: s, id: fmt.Sprintf("00000000-0000-4000-8000-%012d", f.next),
		key: "ENG-" + strconv.Itoa(f.next), created: n, updated: n}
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

func (f *suiteFake) AddComment(key, author, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.find(key)
	n := f.tick()
	t.comments = append(t.comments, suiteComment{id: fmt.Sprintf("cm-%d", n), author: author, body: body, at: n})
	t.updated = n
}

// Comments are what a page shows: the hidden note isn't there.
func (f *suiteFake) Comments(key string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.find(key).comments {
		out = append(out, strings.TrimSpace(strings.ReplaceAll(c.body, ticketwatch.CommentMarker, "")))
	}
	return out
}

func (f *suiteFake) Status(key string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.find(key).Status
}

func (f *suiteFake) Lock(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.find(key).locked = true
}

// rawComments are a ticket's comment bodies as the API returns them.
func (f *suiteFake) rawComments(key string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.find(key).comments {
		out = append(out, c.body)
	}
	return out
}

func js(v any) string { b, _ := json.Marshal(v); return string(b) }

func (t *suiteTicket) node(withComments bool) map[string]any {
	assignee := t.Assignee
	if assignee == "" {
		assignee = viewer
	}
	n := map[string]any{
		"id": t.id, "identifier": t.key, "title": t.Title, "description": "",
		"url": "https://linear.app/acme/issue/" + t.key + "/x", "createdAt": stamp(t.created), "updatedAt": stamp(t.updated),
		"state":    map[string]any{"id": "st-" + t.stateType, "name": t.stateName(), "type": t.stateType},
		"labels":   map[string]any{"nodes": []any{}},
		"assignee": map[string]any{"name": assignee},
	}
	if t.Team != "" {
		n["team"] = map[string]any{"name": t.Team}
	}
	if t.Project != "" {
		n["project"] = map[string]any{"name": t.Project}
	}
	if withComments {
		var cs []any
		for i := len(t.comments) - 1; i >= 0; i-- { // newest first
			c := t.comments[i]
			cs = append(cs, map[string]any{"id": c.id, "body": c.body, "createdAt": stamp(c.at), "user": map[string]any{"name": c.author}})
		}
		n["comments"] = map[string]any{"nodes": cs}
	}
	return n
}

func (t *suiteTicket) stateName() string {
	if name, ok := map[string]string{"completed": "Done", "canceled": "Canceled", "started": "In Progress"}[t.stateType]; ok {
		return name
	}
	return "Todo"
}

func (f *suiteFake) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("body: %v", err)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		data := func(v any) { _, _ = w.Write([]byte(js(map[string]any{"data": v}))) }
		fail := func(code, msg string) {
			_, _ = w.Write([]byte(js(map[string]any{"errors": []any{map[string]any{"message": msg, "extensions": map[string]any{"code": code}}}})))
		}
		id, _ := req.Variables["id"].(string)
		switch {
		case strings.Contains(req.Query, "viewer { name email }"):
			data(map[string]any{"viewer": map[string]any{"name": viewer, "email": "sam@example.com"}})
		case strings.Contains(req.Query, "assignedIssues"):
			withComments := strings.Contains(req.Query, "query Commented(")
			nodes := []any{}
			for _, tk := range f.tickets {
				if (tk.Assignee == "" || tk.Assignee == viewer) && tk.stateType != "completed" && tk.stateType != "canceled" {
					nodes = append(nodes, tk.node(withComments))
				}
			}
			data(map[string]any{"viewer": map[string]any{"assignedIssues": map[string]any{
				"nodes": nodes, "pageInfo": map[string]any{"hasNextPage": false}}}})
		case strings.Contains(req.Query, "query Created("):
			since, _ := time.Parse(time.RFC3339Nano, req.Variables["since"].(string))
			first := int(req.Variables["first"].(float64))
			after := 0
			if c, ok := req.Variables["after"].(string); ok {
				after, _ = strconv.Atoi(strings.TrimPrefix(c, "c"))
			}
			var all []any
			for i := len(f.tickets) - 1; i >= 0; i-- { // newest first
				if tk := f.tickets[i]; !time.Date(2026, 1, 1, 0, 0, tk.created, 0, time.UTC).Before(since) {
					all = append(all, tk.node(false))
				}
			}
			end := min(after+first, len(all))
			data(map[string]any{"issues": map[string]any{"nodes": all[min(after, len(all)):end],
				"pageInfo": map[string]any{"hasNextPage": end < len(all), "endCursor": "c" + strconv.Itoa(end)}}})
		case strings.Contains(req.Query, "query Issues("):
			data(map[string]any{"issues": map[string]any{"nodes": []any{}}})
		case strings.Contains(req.Query, "query IssueStates"):
			tk := f.find(strings.ToUpper(id))
			if tk == nil {
				fail("INVALID_INPUT", "Entity not found: Issue")
				return
			}
			states := []any{}
			for _, st := range []struct{ id, name, typ string }{{"st-unstarted", "Todo", "unstarted"}, {"st-started", "In Progress", "started"},
				{"st-completed", "Done", "completed"}, {"st-canceled", "Canceled", "canceled"}} {
				states = append(states, map[string]any{"id": st.id, "name": st.name, "type": st.typ, "position": 1})
			}
			data(map[string]any{"issue": map[string]any{"id": tk.id, "identifier": tk.key, "url": tk.node(false)["url"],
				"state": tk.node(false)["state"], "team": map[string]any{"states": map[string]any{"nodes": states}}}})
		case strings.Contains(req.Query, "mutation IssueUpdate"):
			tk := f.find(id)
			if tk.locked {
				fail("FORBIDDEN", "You can't move this issue")
				return
			}
			tk.stateType = strings.TrimPrefix(req.Variables["stateId"].(string), "st-")
			tk.updated = f.tick()
			switch tk.stateType {
			case "completed":
				tk.Status = "done"
			case "canceled":
				tk.Status = "canceled"
			default:
				tk.Status = "open"
			}
			data(map[string]any{"issueUpdate": map[string]any{"success": true, "issue": map[string]any{
				"identifier": tk.key, "url": tk.node(false)["url"], "state": map[string]any{"name": "x", "type": tk.stateType}}}})
		case strings.Contains(req.Query, "query IssueID"):
			tk := f.find(strings.ToUpper(id))
			if tk == nil {
				fail("INVALID_INPUT", "Entity not found: Issue")
				return
			}
			data(map[string]any{"issue": map[string]any{"id": tk.id, "url": tk.node(false)["url"]}})
		case strings.Contains(req.Query, "mutation CommentCreate"):
			var tk *suiteTicket
			for _, c := range f.tickets {
				if c.id == req.Variables["issueId"] {
					tk = c
				}
			}
			n := f.tick()
			tk.comments = append(tk.comments, suiteComment{id: fmt.Sprintf("cm-%d", n), author: viewer, body: req.Variables["body"].(string), at: n})
			tk.updated = n
			data(map[string]any{"commentCreate": map[string]any{"success": true,
				"comment": map[string]any{"url": tk.node(false)["url"].(string) + "#comment-" + strconv.Itoa(n)}}})
		default:
			t.Errorf("unexpected query %s", req.Query)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
}

func suiteEnv(t *testing.T, fake *suiteFake) connectortest.TrackerEnv {
	srv := httptest.NewServer(fake.handler(t))
	t.Cleanup(srv.Close)
	cred := host.CredentialSpec{Kind: connector.CredentialToken, Ref: "keychain://minimill/linear"}
	sec := &connectortest.Secrets{}
	sec.Set("sandbox", cred.Ref, "lin_api_key")
	h := host.New(host.Options{
		Supervisor: &connectortest.Supervisor{Connectors: map[string]func() connectorsdk.Connector{
			"linear": func() connectorsdk.Connector { return linear.New() },
		}},
		Secrets: sec,
		Bindings: &connectortest.Bindings{ByScope: map[base.Scope]map[string]host.Binding{
			"sandbox": {"linear": {Config: connectortest.MustJSON(linear.Config{APIURL: srv.URL}), Credential: &cred}},
		}},
		CallTimeout: 5 * time.Second,
	})
	t.Cleanup(h.Close)
	return connectortest.TrackerEnv{
		Fake: fake,
		Poll: func(ws []connector.Watch, c connector.Cursor) (connector.PollResult, error) {
			return h.Poll(context.Background(), "sandbox", "linear", ws, c)
		},
		Act: func(name string, in json.RawMessage) (json.RawMessage, error) {
			return h.Act(context.Background(), "sandbox", "linear", name, in, "run-1/step")
		},
	}
}

// TestTrackerSuite runs the shared tracker suite on Linear.
func TestTrackerSuite(t *testing.T) {
	connectortest.Tracker{
		Manifest: linear.New().Manifest(),
		Setup:    func(t *testing.T) connectortest.TrackerEnv { return suiteEnv(t, &suiteFake{}) },
	}.Run(t)
}

// TestCommentKeepsMarker: the comment is posted with the hidden note, and
// the comment watch skips it while it reports a person's.
func TestCommentKeepsMarker(t *testing.T) {
	fake := &suiteFake{}
	env := suiteEnv(t, fake)
	key := fake.AddTicket(connectortest.TicketSpec{Title: "Mine"})
	w := connector.Watch{ID: "c", Query: linear.QueryCommented, Events: []string{linear.EventCommented}, Input: connectortest.MustJSON(map[string]any{})}
	res, err := env.Poll([]connector.Watch{w}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.Act(linear.ActIssueComment, connectortest.MustJSON(map[string]any{"key": key, "body": "On it."})); err != nil {
		t.Fatal(err)
	}
	if raw := fake.rawComments(key); len(raw) != 1 || !strings.HasPrefix(raw[0], "On it.") || !strings.Contains(raw[0], ticketwatch.CommentMarker) {
		t.Fatalf("posted = %q", raw)
	}
	if got := fake.Comments(key); !slices.Equal(got, []string{"On it."}) {
		t.Fatalf("shown = %q", got)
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
