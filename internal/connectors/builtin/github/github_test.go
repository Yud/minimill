package github_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

// fakeGitHub is a minimal stand-in for the pulls API.
type fakeGitHub struct {
	mu      sync.Mutex
	token   string
	pulls   map[string]int // head branch → PR number
	creates int
	// prs are the PRs GraphQL serves, by owner/repo#number, as GraphQL
	// returns them; queries counts its requests.
	prs     map[string]map[string]any
	queries int
	// branches are the newest commits the branch endpoint serves, by branch.
	branches map[string]string
}

func (f *fakeGitHub) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	auth := func(w http.ResponseWriter, r *http.Request) bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+f.token {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
			return false
		}
		return true
	}
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		if auth(w, r) {
			_, _ = w.Write([]byte(`{"login":"sam-rivera"}`))
		}
	})
	mux.HandleFunc("GET /repos/acme/billing", func(w http.ResponseWriter, r *http.Request) {
		if auth(w, r) {
			_, _ = w.Write([]byte(`{"default_branch":"main"}`))
		}
	})
	mux.HandleFunc("GET /repos/acme/billing/branches/{branch}", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		sha, ok := f.branches[r.PathValue("branch")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"Branch not found"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"commit": map[string]any{"sha": sha, "html_url": "https://github.com/acme/billing/commit/" + sha}})
	})
	mux.HandleFunc("GET /repos/acme/billing/pulls", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		head := r.URL.Query().Get("head") // "acme:<branch>"
		if n, ok := f.pulls[head[len("acme:"):]]; ok {
			_ = json.NewEncoder(w).Encode([]map[string]any{{"number": n, "html_url": "https://github.com/acme/billing/pull/" + itoa(n)}})
			return
		}
		_, _ = w.Write([]byte(`[]`))
	})
	mux.HandleFunc("POST /repos/acme/billing/pulls", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["base"] == "nope" {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"message":"Validation Failed","errors":[{"field":"base","code":"invalid"}]}`))
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.creates++
		n := 480 + f.creates
		f.pulls[body["head"].(string)] = n
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"number": n, "html_url": "https://github.com/acme/billing/pull/" + itoa(n)})
	})
	mux.HandleFunc("GET /repos/acme/billing/commits/a1b2c3d4/check-runs", func(w http.ResponseWriter, r *http.Request) {
		if auth(w, r) {
			_, _ = w.Write([]byte(`{"check_runs": [
				{"id": 11, "name": "test (ubuntu)", "conclusion": "failure", "html_url": "https://github.com/c/11", "app": {"slug": "github-actions"}, "output": {"title": "1 failed"}},
				{"id": 12, "name": "lint", "conclusion": "success", "app": {"slug": "github-actions"}},
				{"id": 13, "name": "coverage", "conclusion": "timed_out", "app": {"slug": "codecov"}, "output": {"title": "Coverage", "summary": "Timed out"}},
				{"id": 14, "name": "old", "conclusion": "failure", "app": {"slug": "github-actions"}}
			]}`))
		}
	})
	mux.HandleFunc("GET /repos/acme/billing/actions/jobs/11/logs", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		// GitHub redirects to the log; a redirect on the same host is fine here.
		http.Redirect(w, r, "/logs/11.txt", http.StatusFound)
	})
	mux.HandleFunc("GET /logs/11.txt", func(w http.ResponseWriter, r *http.Request) {
		for i := 1; i <= 400; i++ {
			_, _ = w.Write([]byte("line " + itoa(i) + "\n"))
		}
		_, _ = w.Write([]byte("FAIL: TestRounding\n"))
	})
	mux.HandleFunc("GET /repos/acme/billing/actions/jobs/14/logs", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound) // expired
		_, _ = w.Write([]byte(`{"message":"Not Found"}`))
	})
	mux.HandleFunc("GET /repos/acme/billing/pulls/481/reviews", func(w http.ResponseWriter, r *http.Request) {
		if auth(w, r) {
			_, _ = w.Write([]byte(`[{"state": "CHANGES_REQUESTED", "body": "Please add a test.", "user": {"login": "dana"}}, {"state": "APPROVED", "body": "", "user": {"login": "lee"}}]`))
		}
	})
	mux.HandleFunc("GET /repos/acme/billing/pulls/481/comments", func(w http.ResponseWriter, r *http.Request) {
		if auth(w, r) {
			_, _ = w.Write([]byte(`[{"path": "round.go", "line": 12, "body": "Off by one?", "html_url": "https://github.com/c/1", "user": {"login": "dana"}}, {"path": "old.go", "line": null, "original_line": 3, "body": "Outdated", "user": {"login": "lee"}}]`))
		}
	})
	mux.HandleFunc("GET /repos/acme/billing/issues/481/comments", func(w http.ResponseWriter, r *http.Request) {
		if auth(w, r) {
			_, _ = w.Write([]byte(`[{"body": "Also rename it.", "user": {"login": "dana"}}, {"body": "Pushed.\n\n<!-- minimill:comment -->", "user": {"login": "dana"}}, {"body": "Nice", "user": {"login": "lee"}}]`))
		}
	})
	mux.HandleFunc("GET /repos/acme/billing/collaborators/{login}/permission", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		// dana can push; everyone else can only read.
		perm := "read"
		if r.PathValue("login") == "dana" {
			perm = "write"
		}
		_, _ = w.Write([]byte(`{"permission": "` + perm + `"}`))
	})
	mux.HandleFunc("POST /graphql", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.queries++
		data := map[string]any{}
		var errs []map[string]any
		for i := 0; ; i++ {
			o, ok := req.Variables["o"+itoa(i)]
			if !ok {
				break
			}
			ref := o.(string) + "/" + req.Variables["r"+itoa(i)].(string) + "#" + itoa(int(req.Variables["n"+itoa(i)].(float64)))
			if p, ok := f.prs[ref]; ok {
				data["p"+itoa(i)] = map[string]any{"pullRequest": p}
			} else {
				data["p"+itoa(i)] = map[string]any{"pullRequest": nil}
				errs = append(errs, map[string]any{"type": "NOT_FOUND", "message": "Could not resolve to a PullRequest"})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "errors": errs})
	})
	return mux
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func setup(t *testing.T) (*host.Host, *fakeGitHub) {
	t.Helper()
	gh := &fakeGitHub{token: "ghp_test", pulls: map[string]int{}, prs: map[string]map[string]any{}, branches: map[string]string{}}
	srv := httptest.NewServer(gh.handler(t))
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
	return h, gh
}

func openPR(t *testing.T, h *host.Host, input github.PROpenInput) (github.PROpenOutput, error) {
	t.Helper()
	raw, err := h.Act(context.Background(), "acme", "github", "pr.open", connectortest.MustJSON(input), "run-7/pr")
	if err != nil {
		return github.PROpenOutput{}, err
	}
	var out github.PROpenOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out, nil
}

func TestCheck(t *testing.T) {
	h, gh := setup(t)
	res, err := h.Check(context.Background(), "acme", "github")
	if err != nil {
		t.Fatal(err)
	}
	if res.Account != "sam-rivera" {
		t.Errorf("account = %q", res.Account)
	}
	gh.mu.Lock()
	gh.token = "something-else" // the stored token was revoked
	gh.mu.Unlock()
	_, err = h.Check(context.Background(), "acme", "github")
	if connector.KindOf(err) != connector.ErrUnauthorized {
		t.Fatalf("want unauthorized, got %v", err)
	}
}

func TestPROpenIsIdempotent(t *testing.T) {
	h, gh := setup(t)
	in := github.PROpenInput{Repo: "acme/billing", Head: "minimill/ACME-123", Base: "main", Title: "ACME-123: Fix rounding", Draft: true}

	first, err := openPR(t, h, in)
	if err != nil {
		t.Fatal(err)
	}
	if !first.Created || first.Number != 481 || first.Resource != "github:acme/billing#481" {
		t.Fatalf("unexpected first result: %+v", first)
	}

	// A retry, e.g. after Minimill crashed before recording the PR, returns
	// the same PR instead of opening a second one.
	second, err := openPR(t, h, in)
	if err != nil {
		t.Fatal(err)
	}
	if second.Created || second.Number != first.Number {
		t.Fatalf("want the existing PR, got %+v", second)
	}
	gh.mu.Lock()
	defer gh.mu.Unlock()
	if gh.creates != 1 {
		t.Fatalf("want 1 PR created, got %d", gh.creates)
	}
}

func TestPROpenErrors(t *testing.T) {
	h, _ := setup(t)

	_, err := openPR(t, h, github.PROpenInput{Repo: "acme/billing", Head: "b", Base: "nope", Title: "t"})
	if connector.KindOf(err) != connector.ErrInvalidInput {
		t.Fatalf("want invalid_input from GitHub's 422, got %v", err)
	}

	// Rejected by the input schema before reaching the connector.
	_, err = openPR(t, h, github.PROpenInput{Repo: "not a repo", Head: "b", Base: "main", Title: "t"})
	if connector.KindOf(err) != connector.ErrInvalidInput {
		t.Fatalf("want invalid_input from the schema, got %v", err)
	}

	_, err = openPR(t, h, github.PROpenInput{Repo: "acme/unknown", Head: "b", Base: "main", Title: "t"})
	if connector.KindOf(err) != connector.ErrNotFound {
		t.Fatalf("want not_found, got %v", err)
	}
}
