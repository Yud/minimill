package github_test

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
	"github.com/Yud/minimill/internal/connectors/builtin/github"
	"github.com/Yud/minimill/internal/connectors/connectortest"
	"github.com/Yud/minimill/internal/connectors/host"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/connector"
)

// suiteFake is a fake GitHub for the shared code host suite. It serves the
// REST lists the repo watches read and GraphQL for the PR watches, from
// one set of PRs, and moves its own clock forward on every change.
type suiteFake struct {
	mu       sync.Mutex
	clock    int
	prs      []*suitePR
	branches map[string]string
	checks   map[string]suiteChecks
	tags     []map[string]any
	comments map[int][]string
}

type suitePR struct {
	connectortest.PRSpec
	number  int
	updated int
	reviews []map[string]any
}

type suiteChecks struct {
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
	p := &suitePR{PRSpec: s, number: len(f.prs) + 1, updated: f.tick()}
	f.prs = append(f.prs, p)
	return p.number
}

func (f *suiteFake) UpdatePR(n int, change func(*connectortest.PRSpec)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.prs[n-1]
	change(&p.PRSpec)
	p.updated = f.tick()
}

func (f *suiteFake) AddReview(n int, author, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.prs[n-1]
	id := 0
	for _, q := range f.prs {
		id += len(q.reviews)
	}
	p.reviews = append(p.reviews, map[string]any{
		"databaseId": id + 1, "state": map[string]string{"approved": "APPROVED", "changes_requested": "CHANGES_REQUESTED", "commented": "COMMENTED"}[state],
		"body": "", "url": "https://github.com/r", "author": map[string]any{"login": author}, "submittedAt": stamp(f.tick()),
	})
	p.updated = f.tick()
}

func (f *suiteFake) SetBranch(branch, sha string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.branches[branch] = sha
}

func (f *suiteFake) SetChecks(sha, result string, failed ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checks[sha] = suiteChecks{result, failed}
}

func (f *suiteFake) AddTag(name, sha string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// GitHub lists tags in no order worth relying on.
	f.tags = append([]map[string]any{{"name": name, "commit": map[string]any{"sha": sha}}}, f.tags...)
}

func (f *suiteFake) Comments(n int) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.comments[n] {
		// The marker is checked in TestOwnCommentsAreSkipped.
		body, _ := strings.CutSuffix(c, "\n\n"+github.CommentMarker)
		out = append(out, body)
	}
	return out
}

// rest is a PR as the REST list returns it.
func (f *suiteFake) rest(p *suitePR) map[string]any {
	state, merged := p.State, any(nil)
	if state == "merged" {
		state, merged = "closed", stamp(p.updated)
	}
	var requested []map[string]any
	if p.ReviewRequested {
		requested = append(requested, map[string]any{"login": fakeAccount})
	}
	return map[string]any{
		"number": p.number, "html_url": "https://github.com/acme/billing/pull/" + strconv.Itoa(p.number), "title": p.Title,
		"state": state, "draft": p.Draft, "merged_at": merged, "updated_at": stamp(p.updated),
		"user": map[string]any{"login": p.Author},
		"head": map[string]any{"ref": p.Head, "sha": p.SHA}, "base": map[string]any{"ref": p.Base},
		"requested_reviewers": requested,
	}
}

func (f *suiteFake) handler() http.Handler {
	mux := http.NewServeMux()
	json200 := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) { json200(w, map[string]any{"login": fakeAccount}) })
	mux.HandleFunc("GET /repos/acme/billing", func(w http.ResponseWriter, r *http.Request) {
		json200(w, map[string]any{"default_branch": "main"})
	})
	mux.HandleFunc("GET /repos/acme/billing/pulls", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		q := r.URL.Query()
		var list []*suitePR
		for _, p := range f.prs {
			if q.Get("state") == "all" || (q.Get("state") == "open") == (p.State == "open") {
				list = append(list, p)
			}
		}
		sort.SliceStable(list, func(i, j int) bool {
			if q.Get("sort") == "updated" {
				return list[i].updated > list[j].updated
			}
			return list[i].number > list[j].number
		})
		per, _ := strconv.Atoi(q.Get("per_page"))
		page, _ := strconv.Atoi(q.Get("page"))
		if per <= 0 {
			per = 30
		}
		page = max(page, 1)
		out := []map[string]any{}
		for i := (page - 1) * per; i < min(page*per, len(list)); i++ {
			out = append(out, f.rest(list[i]))
		}
		json200(w, out)
	})
	mux.HandleFunc("GET /repos/acme/billing/branches/{branch}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		sha, ok := f.branches[r.PathValue("branch")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"Branch not found"}`))
			return
		}
		json200(w, map[string]any{"commit": map[string]any{"sha": sha, "html_url": "https://github.com/acme/billing/commit/" + sha}})
	})
	mux.HandleFunc("GET /repos/acme/billing/commits/{sha}/check-runs", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		c, runs := f.checks[r.PathValue("sha")], []map[string]any{}
		switch c.result {
		case "pending":
			runs = append(runs, map[string]any{"name": "test", "status": "in_progress"})
		case "success", "failure":
			runs = append(runs, map[string]any{"name": "lint", "status": "completed", "conclusion": "success"})
			for _, name := range c.failed {
				runs = append(runs, map[string]any{"name": name, "status": "completed", "conclusion": "failure"})
			}
		}
		json200(w, map[string]any{"total_count": len(runs), "check_runs": runs})
	})
	mux.HandleFunc("GET /repos/acme/billing/commits/{sha}/status", func(w http.ResponseWriter, r *http.Request) {
		json200(w, map[string]any{"state": "pending", "total_count": 0, "statuses": []any{}})
	})
	mux.HandleFunc("GET /repos/acme/billing/tags", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		json200(w, f.tags)
	})
	mux.HandleFunc("POST /repos/acme/billing/issues/{n}/comments", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Body string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		n, _ := strconv.Atoi(r.PathValue("n"))
		f.mu.Lock()
		defer f.mu.Unlock()
		f.comments[n] = append(f.comments[n], body.Body)
		w.WriteHeader(http.StatusCreated)
		json200(w, map[string]any{"html_url": "https://github.com/acme/billing/pull/" + r.PathValue("n") + "#issuecomment-1"})
	})
	mux.HandleFunc("GET /repos/acme/billing/collaborators/{login}/permission", func(w http.ResponseWriter, r *http.Request) {
		json200(w, map[string]any{"permission": "write"})
	})
	mux.HandleFunc("POST /graphql", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		defer f.mu.Unlock()
		data := map[string]any{}
		for i := 0; ; i++ {
			n, ok := req.Variables["n"+strconv.Itoa(i)].(float64)
			if !ok {
				break
			}
			p := f.prs[int(n)-1]
			state := map[string]string{"open": "OPEN", "merged": "MERGED", "closed": "CLOSED"}[p.State]
			reviews := p.reviews
			if reviews == nil {
				reviews = []map[string]any{}
			}
			data["p"+strconv.Itoa(i)] = map[string]any{"pullRequest": map[string]any{
				"number": p.number, "url": "https://github.com/acme/billing/pull/" + strconv.Itoa(p.number), "title": p.Title, "state": state,
				"author": map[string]any{"login": p.Author}, "headRefName": p.Head, "baseRefName": p.Base, "headRefOid": p.SHA,
				"reviews": map[string]any{"nodes": reviews},
				"commits": map[string]any{"nodes": []map[string]any{{"commit": map[string]any{"oid": p.SHA, "statusCheckRollup": nil}}}},
			}}
		}
		json200(w, map[string]any{"data": data})
	})
	return mux
}

// TestCodeHostSuite runs the shared code host suite on GitHub.
func TestCodeHostSuite(t *testing.T) {
	connectortest.CodeHost{
		Manifest: github.New().Manifest(),
		Repo:     "acme/billing",
		PRRef:    func(repo string, n int) string { return "github:" + repo + "#" + strconv.Itoa(n) },
		Setup: func(t *testing.T) connectortest.CodeHostEnv {
			fake := &suiteFake{branches: map[string]string{}, checks: map[string]suiteChecks{}, comments: map[int][]string{}}
			srv := httptest.NewServer(fake.handler())
			t.Cleanup(srv.Close)
			sec := &connectortest.Secrets{}
			sec.Set("acme", "keychain://minimill/acme-github", "ghp_test")
			h := host.New(host.Options{
				Supervisor: &connectortest.Supervisor{Connectors: map[string]func() connectorsdk.Connector{
					"github": func() connectorsdk.Connector { return github.New() },
				}},
				Secrets: sec,
				Bindings: &connectortest.Bindings{ByScope: map[base.Scope]map[string]host.Binding{
					"acme": {"github": {
						Config:     connectortest.MustJSON(github.Config{APIURL: srv.URL}),
						Credential: &host.CredentialSpec{Kind: connector.CredentialToken, Ref: "keychain://minimill/acme-github"},
					}},
				}},
				CallTimeout: 5 * time.Second,
			})
			t.Cleanup(h.Close)
			return connectortest.CodeHostEnv{
				Fake: fake,
				Poll: func(ws []connector.Watch, c connector.Cursor) (connector.PollResult, error) {
					return h.Poll(context.Background(), "acme", "github", ws, c)
				},
				Act: func(name string, in json.RawMessage) (json.RawMessage, error) {
					return h.Act(context.Background(), "acme", "github", name, in, "run-1/step")
				},
			}
		},
	}.Run(t)
}
