package asana_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/connectors/builtin/asana"
	"github.com/Yud/minimill/internal/connectors/connectortest"
	"github.com/Yud/minimill/internal/connectors/host"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/connector"
)

// suiteFake is a fake Asana for the shared tracker suite. Its clock moves
// forward on every change.
type suiteFake struct {
	mu      sync.Mutex
	clock   int
	next    int
	tickets []*suiteTicket
}

type suiteTicket struct {
	connectortest.TicketSpec
	gid     string
	updated int
	locked  bool
	stories []suiteStory
}

type suiteStory struct {
	gid, kind, authorGID, author, text string
	at                                 int
}

const (
	viewer    = "Sam Rivera"
	viewerGID = "9"
)

var _ connectortest.TrackerFake = (*suiteFake)(nil)

func (f *suiteFake) tick() int { f.clock++; return f.clock }

func stamp(n int) string {
	return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(n) * time.Second).Format("2006-01-02T15:04:05.000Z")
}

func (f *suiteFake) find(gid string) *suiteTicket {
	for _, t := range f.tickets {
		if t.gid == gid {
			return t
		}
	}
	return nil
}

func (f *suiteFake) AddTicket(s connectortest.TicketSpec) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	t := &suiteTicket{TicketSpec: s, gid: strconv.Itoa(1000000 + f.next), updated: f.tick()}
	f.tickets = append(f.tickets, t)
	return t.gid
}

func (f *suiteFake) UpdateTicket(key string, change func(*connectortest.TicketSpec)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.find(key)
	change(&t.TicketSpec)
	t.updated = f.tick()
}

func (f *suiteFake) addStory(t *suiteTicket, kind, authorGID, author, text string) {
	n := f.tick()
	t.stories = append(t.stories, suiteStory{gid: "s" + strconv.Itoa(n), kind: kind, authorGID: authorGID, author: author, text: text, at: n})
	t.updated = n
}

func (f *suiteFake) AddComment(key, author, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	gid := "88"
	if author == viewer {
		gid = viewerGID
	}
	f.addStory(f.find(key), "comment", gid, author, body)
}

func (f *suiteFake) Comments(key string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, s := range f.find(key).stories {
		if s.kind == "comment" {
			out = append(out, s.text)
		}
	}
	return out
}

func (f *suiteFake) Status(key string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.find(key).done() {
		return "done"
	}
	return "open"
}

func (f *suiteFake) Lock(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.find(key).locked = true
}

// done: Asana has no canceled state, so a canceled ticket is completed.
func (t *suiteTicket) done() bool { return t.Status == "done" || t.Status == "canceled" }

func (t *suiteTicket) mine() bool { return t.Assignee == "" || t.Assignee == viewer }

func (t *suiteTicket) node() map[string]any {
	assignee := t.Assignee
	if assignee == "" {
		assignee = viewer
	}
	n := map[string]any{
		"gid": t.gid, "name": t.Title, "notes": "", "completed": t.done(), "modified_at": stamp(t.updated),
		"permalink_url": "https://app.asana.com/0/222/" + t.gid,
		"assignee":      map[string]any{"name": assignee}, "tags": []any{},
	}
	m := map[string]any{"section": map[string]any{"name": "To do"}}
	if t.Project != "" {
		m["project"] = map[string]any{"name": t.Project}
	}
	n["memberships"] = []any{m}
	return n
}

func (t *suiteTicket) storyNodes() []any {
	out := []any{}
	for _, s := range t.stories {
		out = append(out, map[string]any{"gid": s.gid, "type": s.kind, "text": s.text, "created_at": stamp(s.at),
			"created_by": map[string]any{"gid": s.authorGID, "name": s.author}})
	}
	return out
}

func js(v any) []byte { b, _ := json.Marshal(v); return b }

func (f *suiteFake) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	data := func(w http.ResponseWriter, v any) { _, _ = w.Write(js(map[string]any{"data": v})) }
	notFound := func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"errors":[{"message":"Unknown object"}]}`))
	}
	mux.HandleFunc("GET /api/1.0/users/me", func(w http.ResponseWriter, r *http.Request) {
		data(w, map[string]any{"gid": viewerGID, "name": viewer, "email": "sam@example.com", "workspaces": []any{map[string]any{"gid": "111"}}})
	})
	mux.HandleFunc("GET /api/1.0/tasks", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		nodes := []any{}
		for _, tk := range f.tickets {
			if tk.mine() && !tk.done() {
				nodes = append(nodes, tk.node())
			}
		}
		data(w, nodes)
	})
	mux.HandleFunc("GET /api/1.0/tasks/{gid}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		tk := f.find(r.PathValue("gid"))
		if tk == nil {
			notFound(w)
			return
		}
		data(w, tk.node())
	})
	mux.HandleFunc("PUT /api/1.0/tasks/{gid}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		tk := f.find(r.PathValue("gid"))
		if tk == nil {
			notFound(w)
			return
		}
		if tk.locked {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"errors":[{"message":"You can't change this task"}]}`))
			return
		}
		var req struct {
			Data struct {
				Completed bool `json:"completed"`
			} `json:"data"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("body: %v", err)
		}
		tk.Status = "open"
		if req.Data.Completed {
			tk.Status = "done"
		}
		tk.updated = f.tick()
		data(w, tk.node())
	})
	mux.HandleFunc("POST /api/1.0/tasks/{gid}/stories", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		tk := f.find(r.PathValue("gid"))
		if tk == nil {
			notFound(w)
			return
		}
		var req struct {
			Data struct {
				Text string `json:"text"`
			} `json:"data"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("body: %v", err)
		}
		f.addStory(tk, "comment", viewerGID, viewer, req.Data.Text)
		w.WriteHeader(http.StatusCreated)
		data(w, map[string]any{"gid": "new"})
	})
	mux.HandleFunc("POST /api/1.0/batch", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var req struct {
			Data struct {
				Actions []struct {
					RelativePath string `json:"relative_path"`
				} `json:"actions"`
			} `json:"data"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("batch body: %v", err)
		}
		out := []any{}
		for _, a := range req.Data.Actions {
			path := strings.Split(strings.Trim(a.RelativePath, "/"), "/") // tasks/<gid>[/stories]
			tk := f.find(path[1])
			switch {
			case tk == nil:
				out = append(out, map[string]any{"status_code": 404, "body": map[string]any{"errors": []any{}}})
			case len(path) == 3 && path[2] == "stories":
				out = append(out, map[string]any{"status_code": 200, "body": map[string]any{"data": tk.storyNodes()}})
			default:
				out = append(out, map[string]any{"status_code": 200, "body": map[string]any{"data": tk.node()}})
			}
		}
		data(w, out)
	})
	return mux
}

func suiteEnv(t *testing.T, fake *suiteFake) connectortest.TrackerEnv {
	srv := httptest.NewServer(fake.handler(t))
	t.Cleanup(srv.Close)
	cred := host.CredentialSpec{Kind: connector.CredentialToken, Ref: "keychain://minimill/asana"}
	sec := &connectortest.Secrets{}
	sec.Set("sandbox", cred.Ref, token)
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
	return connectortest.TrackerEnv{
		Fake: fake,
		Poll: func(ws []connector.Watch, c connector.Cursor) (connector.PollResult, error) {
			return h.Poll(context.Background(), "sandbox", "asana", ws, c)
		},
		Act: func(name string, in json.RawMessage) (json.RawMessage, error) {
			return h.Act(context.Background(), "sandbox", "asana", name, in, "run-1/step")
		},
	}
}

// TestTrackerSuite runs the shared tracker suite on Asana.
func TestTrackerSuite(t *testing.T) {
	connectortest.Tracker{
		Manifest:    asana.New().Manifest(),
		Setup:       func(t *testing.T) connectortest.TrackerEnv { return suiteEnv(t, &suiteFake{}) },
		Unsupported: []string{"ticket.created"},
	}.Run(t)
}

// TestOwnCommentsAreSkipped: a comment posted through the connector isn't
// reported, and a person's is.
func TestOwnCommentsAreSkipped(t *testing.T) {
	fake := &suiteFake{}
	env := suiteEnv(t, fake)
	key := fake.AddTicket(connectortest.TicketSpec{Title: "Mine"})
	w := connector.Watch{ID: "c", Query: asana.QueryCommented, Events: []string{asana.EventCommented}, Input: connectortest.MustJSON(map[string]any{})}
	res, err := env.Poll([]connector.Watch{w}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.Act(asana.ActTaskComment, connectortest.MustJSON(map[string]any{"key": key, "body": "On it."})); err != nil {
		t.Fatal(err)
	}
	if got := fake.Comments(key); !slices.Equal(got, []string{"On it."}) {
		t.Fatalf("posted = %q", got)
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

// TestUpdateWithoutSuchState: in_progress and canceled change nothing and
// say why; todo reopens a completed task.
func TestUpdateWithoutSuchState(t *testing.T) {
	fake := &suiteFake{}
	env := suiteEnv(t, fake)
	key := fake.AddTicket(connectortest.TicketSpec{Title: "Mine"})
	for _, status := range []string{"in_progress", "canceled"} {
		out, err := env.Act(asana.ActTaskUpdate, connectortest.MustJSON(map[string]any{"key": key, "status": status}))
		if err != nil {
			t.Fatal(err)
		}
		var got asana.TaskUpdate
		if err := json.Unmarshal(out, &got); err != nil || got.Changed || got.Reason == "" {
			t.Fatalf("%s: %s, %v", status, out, err)
		}
	}
	if fake.Status(key) != "open" {
		t.Fatalf("status = %s", fake.Status(key))
	}
	fake.UpdateTicket(key, func(s *connectortest.TicketSpec) { s.Status = "done" })
	out, err := env.Act(asana.ActTaskUpdate, connectortest.MustJSON(map[string]any{"key": key, "status": "todo"}))
	if err != nil || fake.Status(key) != "open" || !strings.Contains(string(out), `"changed":true`) {
		t.Fatalf("reopen: %s, %v, status %s", out, err, fake.Status(key))
	}
}
