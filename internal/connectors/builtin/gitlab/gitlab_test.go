package gitlab_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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

// The project the tests use: in a nested group, so its path has two
// slashes, encoded in API URLs.
const (
	repo    = "acme/platform/billing"
	encoded = "acme%2Fplatform%2Fbilling"
)

// fakeGitLab is a minimal stand-in for the API.
type fakeGitLab struct {
	mu    sync.Mutex
	token string
	// open is the open merge request by source branch; creates counts
	// POSTs and lastTitle is the newest one's title.
	open      map[string]int
	creates   int
	lastTitle string
	// mrs, reviewers and approvers are what the watch reads, by iid.
	mrs       map[int]map[string]any
	reviewers map[int][]map[string]any
	approvers map[int][]string
	// jobs are a pipeline's failed jobs, notes a merge request's.
	jobs           map[int64][]map[string]any
	notesForbidden bool
	notes          map[int][]map[string]any
	// discussions and traces serve the reads.
	discussions []map[string]any
	traces      map[int64]string
	pipelines   map[string]int64 // sha → newest pipeline
}

func newFake() *fakeGitLab {
	return &fakeGitLab{token: "glpat-test", open: map[string]int{}, mrs: map[int]map[string]any{}, reviewers: map[int][]map[string]any{},
		approvers: map[int][]string{}, jobs: map[int64][]map[string]any{}, notes: map[int][]map[string]any{}, traces: map[int64]string{},
		pipelines: map[string]int64{}}
}

func (f *fakeGitLab) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	handle := func(pattern string, h func(w http.ResponseWriter, r *http.Request)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+f.token {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"message":"401 Unauthorized"}`))
				return
			}
			// The project's path is one part of the URL, encoded, as
			// GitLab requires.
			if strings.Contains(r.URL.Path, "/projects/") && (r.PathValue("project") != repo || !strings.Contains(r.URL.EscapedPath(), encoded)) {
				t.Errorf("project path: %s", r.URL.EscapedPath())
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			h(w, r)
		})
	}
	reply := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	iid := func(r *http.Request) int {
		var n int
		_, _ = fmt.Sscan(r.PathValue("iid"), &n)
		return n
	}
	p := "/api/v4/projects/{project}"
	handle("GET /api/v4/user", func(w http.ResponseWriter, r *http.Request) { reply(w, map[string]any{"username": "sam-rivera"}) })
	handle("GET "+p+"/merge_requests", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("state") != "opened" || q.Get("target_branch") == "" {
			t.Errorf("query = %v", q)
		}
		if n, ok := f.open[q.Get("source_branch")]; ok {
			reply(w, []map[string]any{{"iid": n, "web_url": fmt.Sprintf("https://gitlab.com/%s/-/merge_requests/%d", repo, n)}})
			return
		}
		reply(w, []any{})
	})
	handle("POST "+p+"/merge_requests", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["target_branch"] == "nope" {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"message":["Target branch does not exist"]}`))
			return
		}
		f.creates++
		f.lastTitle = body["title"].(string)
		n := 40 + f.creates
		f.open[body["source_branch"].(string)] = n
		w.WriteHeader(http.StatusCreated)
		reply(w, map[string]any{"iid": n, "web_url": fmt.Sprintf("https://gitlab.com/%s/-/merge_requests/%d", repo, n)})
	})
	handle("GET "+p+"/merge_requests/{iid}", func(w http.ResponseWriter, r *http.Request) {
		m, ok := f.mrs[iid(r)]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"404 Not found"}`))
			return
		}
		reply(w, m)
	})
	handle("GET "+p+"/merge_requests/{iid}/reviewers", func(w http.ResponseWriter, r *http.Request) {
		out := f.reviewers[iid(r)]
		if out == nil {
			out = []map[string]any{}
		}
		reply(w, out)
	})
	handle("GET "+p+"/merge_requests/{iid}/approvals", func(w http.ResponseWriter, r *http.Request) {
		by := []map[string]any{}
		for _, u := range f.approvers[iid(r)] {
			by = append(by, map[string]any{"user": map[string]any{"username": u}})
		}
		reply(w, map[string]any{"approved_by": by})
	})
	handle("GET "+p+"/merge_requests/{iid}/notes", func(w http.ResponseWriter, r *http.Request) {
		if f.notesForbidden {
			w.WriteHeader(http.StatusForbidden)
			reply(w, map[string]string{"message": "requires Work Item: Read"})
			return
		}
		reply(w, f.notes[iid(r)])
	})
	// dana and ada are developers; lee is a guest.
	handle("GET "+p+"/members/all", func(w http.ResponseWriter, r *http.Request) {
		levels := map[string]int{"dana": 30, "ada": 40, "lee": 10}
		q := r.URL.Query().Get("query")
		if lvl, ok := levels[q]; ok {
			reply(w, []map[string]any{{"username": q, "access_level": lvl}})
			return
		}
		reply(w, []any{})
	})
	handle("GET "+p+"/merge_requests/{iid}/discussions", func(w http.ResponseWriter, r *http.Request) { reply(w, f.discussions) })
	handle("GET "+p+"/pipelines", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := f.pipelines[r.URL.Query().Get("sha")]; ok {
			reply(w, []map[string]any{{"id": id}})
			return
		}
		reply(w, []any{})
	})
	handle("GET "+p+"/pipelines/{id}/jobs", func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query()["scope[]"]; len(got) != 2 {
			t.Errorf("scope = %v", got)
		}
		var id int64
		_, _ = fmt.Sscan(r.PathValue("id"), &id)
		reply(w, f.jobs[id])
	})
	handle("GET "+p+"/jobs/{id}/trace", func(w http.ResponseWriter, r *http.Request) {
		var id int64
		_, _ = fmt.Sscan(r.PathValue("id"), &id)
		log, ok := f.traces[id]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(log))
	})
	return mux
}

func setup(t *testing.T) (*host.Host, *fakeGitLab) {
	t.Helper()
	gl := newFake()
	srv := httptest.NewServer(gl.handler(t))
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
	return h, gl
}

func TestCheck(t *testing.T) {
	h, gl := setup(t)
	res, err := h.Check(context.Background(), "acme", "gitlab")
	if err != nil {
		t.Fatal(err)
	}
	if res.Account != "sam-rivera" {
		t.Errorf("account = %q", res.Account)
	}
	gl.mu.Lock()
	gl.token = "other"
	gl.mu.Unlock()
	if _, err := h.Check(context.Background(), "acme", "gitlab"); connector.KindOf(err) != connector.ErrUnauthorized {
		t.Fatalf("err = %v", err)
	}
}

func openMR(t *testing.T, h *host.Host, in gitlab.MROpenInput) (gitlab.MROpenOutput, error) {
	t.Helper()
	raw, err := h.Act(context.Background(), "acme", "gitlab", gitlab.ActOpenMR, connectortest.MustJSON(in), "run-7/pr")
	if err != nil {
		return gitlab.MROpenOutput{}, err
	}
	var out gitlab.MROpenOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out, nil
}

// TestMROpenIsIdempotent: the second call returns the merge request the
// first opened; a draft is marked by its title.
func TestMROpenIsIdempotent(t *testing.T) {
	h, gl := setup(t)
	in := gitlab.MROpenInput{Repo: repo, Head: "minimill/x", Base: "main", Title: "Add a button", Draft: true}
	first, err := openMR(t, h, in)
	if err != nil {
		t.Fatal(err)
	}
	if !first.Created || first.Number != 41 || first.Resource != "gitlab:"+repo+"!41" ||
		first.URL != "https://gitlab.com/"+repo+"/-/merge_requests/41" {
		t.Fatalf("first = %+v", first)
	}
	again, err := openMR(t, h, in)
	if err != nil {
		t.Fatal(err)
	}
	if again.Created || again.Number != 41 {
		t.Fatalf("again = %+v", again)
	}
	gl.mu.Lock()
	defer gl.mu.Unlock()
	if gl.creates != 1 || gl.lastTitle != "Draft: Add a button" {
		t.Fatalf("creates %d, title %q", gl.creates, gl.lastTitle)
	}
}

func TestMROpenErrors(t *testing.T) {
	h, _ := setup(t)
	// The host holds the input to the schemas: a path with no namespace.
	if _, err := openMR(t, h, gitlab.MROpenInput{Repo: "billing", Head: "x", Base: "main", Title: "t"}); connector.KindOf(err) != connector.ErrInvalidInput {
		t.Fatalf("bad repo: %v", err)
	}
	if _, err := openMR(t, h, gitlab.MROpenInput{Repo: repo, Head: "x", Base: "nope", Title: "t"}); err == nil || !strings.Contains(err.Error(), "Target branch does not exist") {
		t.Fatalf("bad base: %v", err)
	}
}
