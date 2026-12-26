package gitlab_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/connectors/builtin/gitlab"
	"github.com/Yud/minimill/internal/connectors/connectortest"
	"github.com/Yud/minimill/internal/connectors/host"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/connector"
)

// suiteFake is a fake GitLab for the shared code host suite. It serves the
// merge request lists the project watches read and the single merge
// request the review watches read, from one set of merge requests, and
// moves its own clock forward on every change.
type suiteFake struct {
	mu       sync.Mutex
	clock    int
	notes    int
	mrs      []*suiteMR
	branches map[string]string
	checks   map[string]suiteChecks
	tags     []map[string]any
	// escaped are the escaped paths the branch endpoint was called with.
	escaped []string
}

type suiteMR struct {
	connectortest.PRSpec
	iid      int
	updated  int
	verdicts map[string]string // reviewer → GitLab's state for them
	notes    []map[string]any
}

type suiteChecks struct {
	id     int
	result string
	failed []string
}

const fakeAccount = "sam-rivera"

var _ connectortest.CodeHostFake = (*suiteFake)(nil)

func (f *suiteFake) tick() int { f.clock++; return f.clock }

func stamp(n int) string {
	return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(n) * time.Second).Format(time.RFC3339)
}

func (f *suiteFake) AddPR(s connectortest.PRSpec) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s.State == "" {
		s.State = "open"
	}
	for _, d := range []struct {
		v   *string
		def string
	}{{&s.Head, "feature"}, {&s.Base, "main"}, {&s.Author, "lee"}, {&s.Title, "A change"}, {&s.SHA, "c0"}} {
		if *d.v == "" {
			*d.v = d.def
		}
	}
	m := &suiteMR{PRSpec: s, iid: len(f.mrs) + 1, updated: f.tick(), verdicts: map[string]string{}}
	f.mrs = append(f.mrs, m)
	return m.iid
}

func (f *suiteFake) UpdatePR(n int, change func(*connectortest.PRSpec)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.mrs[n-1]
	change(&m.PRSpec)
	m.updated = f.tick()
}

// addNote adds a note, by author, to a merge request.
func (f *suiteFake) addNote(m *suiteMR, author, body string) {
	f.notes++
	m.notes = append(m.notes, map[string]any{
		"id": f.notes, "body": body, "author": map[string]any{"username": author}, "created_at": stamp(f.tick()),
	})
	m.updated = f.tick()
}

// AddReview: a verdict sets the reviewer's state; comments with no
// verdict are a note, and change nothing else, as on GitLab.
func (f *suiteFake) AddReview(n int, author, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.mrs[n-1]
	switch state {
	case "approved":
		m.verdicts[author] = "approved"
	case "changes_requested":
		m.verdicts[author] = "requested_changes"
	default:
		f.addNote(m, author, "A comment.")
		return
	}
	m.updated = f.tick()
}

func (f *suiteFake) SetBranch(branch, sha string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.branches[branch] = sha
}

func (f *suiteFake) SetChecks(sha, result string, failed ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := f.checks[sha].id
	if id == 0 {
		id = 900 + len(f.checks)
	}
	f.checks[sha] = suiteChecks{id, result, failed}
}

func (f *suiteFake) AddTag(name, sha string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tags = append([]map[string]any{{"name": name, "commit": map[string]any{"id": sha}}}, f.tags...)
}

// Comments are the bodies the connector posted, without its marker, which
// TestOwnNotesAreSkipped checks.
func (f *suiteFake) Comments(n int) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, note := range f.mrs[n-1].notes {
		if note["author"].(map[string]any)["username"] == fakeAccount {
			body, _ := strings.CutSuffix(note["body"].(string), "\n\n"+gitlab.CommentMarker)
			out = append(out, body)
		}
	}
	return out
}

// rest is a merge request as the API returns it.
func (f *suiteFake) rest(m *suiteMR) map[string]any {
	state := map[string]string{"open": "opened", "merged": "merged", "closed": "closed"}[m.State]
	reviewers := []map[string]any{}
	if m.ReviewRequested {
		reviewers = append(reviewers, map[string]any{"username": fakeAccount})
	}
	return map[string]any{
		"iid": m.iid, "web_url": "https://gitlab.com/" + repo + "/-/merge_requests/" + strconv.Itoa(m.iid), "title": m.Title,
		"state": state, "draft": m.Draft, "updated_at": stamp(m.updated), "sha": m.SHA,
		"author":        map[string]any{"username": m.Author},
		"source_branch": m.Head, "target_branch": m.Base, "reviewers": reviewers,
		"detailed_merge_status": "mergeable",
	}
}

func (f *suiteFake) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	p := "/api/v4/projects/{project}"
	handle := func(pattern string, h func(w http.ResponseWriter, r *http.Request)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, "/projects/") && r.PathValue("project") != repo {
				t.Errorf("project path: %s", r.URL.EscapedPath())
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			h(w, r)
		})
	}
	mr := func(r *http.Request) *suiteMR {
		n, _ := strconv.Atoi(r.PathValue("iid"))
		if n < 1 || n > len(f.mrs) {
			return nil
		}
		return f.mrs[n-1]
	}
	handle("GET /api/v4/user", func(w http.ResponseWriter, r *http.Request) { reply(w, map[string]any{"username": fakeAccount}) })
	handle("GET "+p, func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"default_branch": "main", "web_url": "https://gitlab.com/" + repo})
	})
	handle("GET "+p+"/merge_requests", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		var list []*suiteMR
		for _, m := range f.mrs {
			if q.Get("state") == "all" || (q.Get("state") == "opened") == (m.State == "open") {
				list = append(list, m)
			}
		}
		sort.SliceStable(list, func(i, j int) bool {
			if q.Get("order_by") == "updated_at" {
				return list[i].updated > list[j].updated
			}
			return list[i].iid > list[j].iid
		})
		per, _ := strconv.Atoi(q.Get("per_page"))
		page, _ := strconv.Atoi(q.Get("page"))
		if per <= 0 {
			per = 20
		}
		page = max(page, 1)
		out := []map[string]any{}
		for i := (page - 1) * per; i < min(page*per, len(list)); i++ {
			out = append(out, f.rest(list[i]))
		}
		reply(w, out)
	})
	handle("GET "+p+"/merge_requests/{iid}", func(w http.ResponseWriter, r *http.Request) {
		m := mr(r)
		if m == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		reply(w, f.rest(m))
	})
	handle("GET "+p+"/merge_requests/{iid}/reviewers", func(w http.ResponseWriter, r *http.Request) {
		out := []map[string]any{}
		if m := mr(r); m != nil {
			for name, state := range m.verdicts {
				out = append(out, map[string]any{"user": map[string]any{"username": name}, "state": state})
			}
		}
		reply(w, out)
	})
	handle("GET "+p+"/merge_requests/{iid}/approvals", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"approved_by": []any{}})
	})
	handle("GET "+p+"/merge_requests/{iid}/notes", func(w http.ResponseWriter, r *http.Request) {
		out := []map[string]any{}
		if m := mr(r); m != nil {
			for i := len(m.notes) - 1; i >= 0; i-- {
				out = append(out, m.notes[i])
			}
		}
		reply(w, out)
	})
	handle("POST "+p+"/merge_requests/{iid}/notes", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Body string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		m := mr(r)
		f.addNote(m, fakeAccount, body.Body)
		w.WriteHeader(http.StatusCreated)
		reply(w, map[string]any{"id": f.notes})
	})
	handle("GET "+p+"/repository/branches/{branch}", func(w http.ResponseWriter, r *http.Request) {
		f.escaped = append(f.escaped, r.URL.EscapedPath())
		sha, ok := f.branches[r.PathValue("branch")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"404 Branch Not Found"}`))
			return
		}
		reply(w, map[string]any{"commit": map[string]any{"id": sha, "web_url": "https://gitlab.com/" + repo + "/-/commit/" + sha}})
	})
	handle("GET "+p+"/pipelines", func(w http.ResponseWriter, r *http.Request) {
		c, ok := f.checks[r.URL.Query().Get("sha")]
		status := map[string]string{"pending": "running", "success": "success", "failure": "failed"}[c.result]
		if !ok || status == "" {
			reply(w, []any{})
			return
		}
		reply(w, []map[string]any{{"id": c.id, "sha": r.URL.Query().Get("sha"), "status": status}})
	})
	handle("GET "+p+"/pipelines/{id}/jobs", func(w http.ResponseWriter, r *http.Request) {
		out := []map[string]any{}
		for _, c := range f.checks {
			if strconv.Itoa(c.id) == r.PathValue("id") {
				for i, name := range c.failed {
					out = append(out, map[string]any{"id": i + 1, "name": name})
				}
			}
		}
		reply(w, out)
	})
	handle("GET "+p+"/repository/tags", func(w http.ResponseWriter, r *http.Request) { reply(w, f.tags) })
	handle("GET "+p+"/members/all", func(w http.ResponseWriter, r *http.Request) {
		reply(w, []map[string]any{{"username": r.URL.Query().Get("query"), "access_level": 30}})
	})
	return mux
}

func newSuiteFake() *suiteFake {
	return &suiteFake{branches: map[string]string{}, checks: map[string]suiteChecks{}}
}

// suiteEnv starts a fake and a connector bound to it.
func suiteEnv(t *testing.T, fake *suiteFake) connectortest.CodeHostEnv {
	srv := httptest.NewServer(fake.handler(t))
	t.Cleanup(srv.Close)
	sec := &connectortest.Secrets{}
	sec.Set("acme", "keychain://minimill/acme-gitlab", "glpat-test")
	h := host.New(host.Options{
		Supervisor: &connectortest.Supervisor{Connectors: map[string]func() connectorsdk.Connector{
			"gitlab": func() connectorsdk.Connector { return gitlab.New() },
		}},
		Secrets: sec,
		Bindings: &connectortest.Bindings{ByScope: map[base.Scope]map[string]host.Binding{
			"acme": {"gitlab": {
				Config:     connectortest.MustJSON(gitlab.Config{BaseURL: srv.URL}),
				Credential: &host.CredentialSpec{Kind: connector.CredentialToken, Ref: "keychain://minimill/acme-gitlab"},
			}},
		}},
		CallTimeout: 5 * time.Second,
	})
	t.Cleanup(h.Close)
	return connectortest.CodeHostEnv{
		Fake: fake,
		Poll: func(ws []connector.Watch, c connector.Cursor) (connector.PollResult, error) {
			return h.Poll(context.Background(), "acme", "gitlab", ws, c)
		},
		Act: func(name string, in json.RawMessage) (json.RawMessage, error) {
			return h.Act(context.Background(), "acme", "gitlab", name, in, "run-1/step")
		},
	}
}

// TestCodeHostSuite runs the shared code host suite on GitLab, in a
// project in a subgroup.
func TestCodeHostSuite(t *testing.T) {
	connectortest.CodeHost{
		Manifest: gitlab.New().Manifest(),
		Repo:     repo,
		PRRef:    func(repo string, n int) string { return "gitlab:" + repo + "!" + strconv.Itoa(n) },
		Setup:    func(t *testing.T) connectortest.CodeHostEnv { return suiteEnv(t, newSuiteFake()) },
	}.Run(t)
}

// TestBranchWithSlash: a branch name is one encoded part of the URL.
func TestBranchWithSlash(t *testing.T) {
	fake := newSuiteFake()
	env := suiteEnv(t, fake)
	fake.SetBranch("release/1.0", "a1")
	w := connector.Watch{ID: "b", Query: gitlab.QueryBranch, Events: []string{gitlab.EventBranchUpdated},
		Input: connectortest.MustJSON(map[string]any{"repo": repo, "branch": "release/1.0"})}
	res, err := env.Poll([]connector.Watch{w}, nil)
	if err != nil {
		t.Fatal(err)
	}
	fake.SetBranch("release/1.0", "a2")
	res, err = env.Poll([]connector.Watch{w}, res.Cursor)
	if err != nil || len(res.Events) != 1 {
		t.Fatalf("events = %v, %v", res.Events, err)
	}
	for _, p := range fake.escaped {
		if !strings.HasSuffix(p, "/repository/branches/release%2F1.0") || !strings.Contains(p, encoded) {
			t.Errorf("path = %s", p)
		}
	}
}

// TestBranchDefault: with no branch, the project's default is watched.
func TestBranchDefault(t *testing.T) {
	fake := newSuiteFake()
	env := suiteEnv(t, fake)
	fake.SetBranch("main", "a1")
	w := connector.Watch{ID: "b", Query: gitlab.QueryBranch, Events: []string{gitlab.EventBranchUpdated},
		Input: connectortest.MustJSON(map[string]any{"repo": repo})}
	res, err := env.Poll([]connector.Watch{w}, nil)
	if err != nil {
		t.Fatal(err)
	}
	fake.SetBranch("main", "a2")
	res, err = env.Poll([]connector.Watch{w}, res.Cursor)
	if err != nil || len(res.Events) != 1 || !strings.Contains(string(res.Events[0].Payload), `"branch":"main"`) {
		t.Fatalf("events = %v, %v", res.Events, err)
	}
}

// TestOwnNotesAreSkipped: a comment the connector posted carries a hidden
// marker, and isn't feedback; someone else's note after it is.
func TestOwnNotesAreSkipped(t *testing.T) {
	fake := newSuiteFake()
	env := suiteEnv(t, fake)
	n := fake.AddPR(connectortest.PRSpec{})
	ref := "gitlab:" + repo + "!" + strconv.Itoa(n)
	w := connector.Watch{ID: ref, Resource: ref, Events: []string{gitlab.EventReview}}
	res, err := env.Poll([]connector.Watch{w}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.Act(gitlab.ActComment, connectortest.MustJSON(map[string]any{"repo": repo, "number": n, "body": "Pushed a fix."})); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	if body := fake.mrs[0].notes[0]["body"].(string); !strings.HasSuffix(body, "\n\n"+gitlab.CommentMarker) {
		t.Errorf("body = %q", body)
	}
	fake.mu.Unlock()
	if res, err = env.Poll([]connector.Watch{w}, res.Cursor); err != nil || len(res.Events) != 0 {
		t.Fatalf("own note: %v, %v", res.Events, err)
	}
	fake.AddReview(n, "dana", "commented")
	if res, err = env.Poll([]connector.Watch{w}, res.Cursor); err != nil || len(res.Events) != 1 {
		t.Fatalf("dana's note: %v, %v", res.Events, err)
	}
}
