package github_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	"github.com/Yud/minimill/internal/secrets"
)

// setupStrict runs the connector in strict mode: through the credential
// proxy, to a fake GitHub over TLS. The connector's own HTTP client doesn't
// trust the fake's certificate, so only calls through the proxy reach it.
func setupStrict(t *testing.T) (*host.Host, *fakeGitHub, *[]string) {
	t.Helper()
	gh := &fakeGitHub{token: "ghp_test", pulls: map[string]int{}, prs: map[string]map[string]any{}}
	var mu sync.Mutex
	var auths []string
	inner := gh.handler(t)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	sec := &connectortest.Secrets{}
	sec.Set("acme", "keychain://minimill/acme-github", "ghp_test")
	h := host.New(host.Options{
		Supervisor: &connectortest.Supervisor{Connectors: map[string]func() connectorsdk.Connector{
			"github": func() connectorsdk.Connector { return github.New() },
		}},
		Sandbox: connectortest.Sandbox{},
		Secrets: sec,
		Proxies: secrets.Proxies{Resolver: sec, Transport: srv.Client().Transport},
		Bindings: &connectortest.Bindings{ByScope: map[base.Scope]map[string]host.Binding{
			"acme": {"github": {
				// The upstream: its host is allowed through api_url
				// (match.config_url), as for GitHub Enterprise.
				Config:     connectortest.MustJSON(github.Config{APIURL: srv.URL}),
				Credential: &host.CredentialSpec{Kind: connector.CredentialToken, Ref: "keychain://minimill/acme-github"},
				Strict:     true,
			}},
		}},
		CallTimeout: 5 * time.Second,
	})
	t.Cleanup(h.Close)
	return h, gh, &auths
}

func TestStrictModeGoesThroughTheProxy(t *testing.T) {
	h, gh, auths := setupStrict(t)
	ctx := context.Background()

	res, err := h.Check(ctx, "acme", "github")
	if err != nil || res.Account != "sam-rivera" {
		t.Fatalf("check: %+v, %v", res, err)
	}

	// An action.
	out, err := openPR(t, h, github.PROpenInput{Repo: "acme/billing", Head: "minimill/ACME-123", Base: "main", Title: "Fix rounding"})
	if err != nil || !out.Created || out.Number != 481 {
		t.Fatalf("pr.open: %+v, %v", out, err)
	}

	// Reads, including a log behind a redirect on the same host.
	raw, err := h.Read(ctx, "acme", "github", github.ReadChecksLogs, json.RawMessage(`{"repo": "acme/billing", "sha": "a1b2c3d4"}`))
	if err != nil {
		t.Fatal(err)
	}
	var logs struct{ Failed []github.FailedCheck }
	_ = json.Unmarshal(raw, &logs)
	if len(logs.Failed) == 0 || !strings.HasSuffix(logs.Failed[0].Log, "FAIL: TestRounding") {
		t.Fatalf("checks.logs: %s", raw)
	}
	if _, err := h.Read(ctx, "acme", "github", github.ReadReviewComments, json.RawMessage(`{"repo": "acme/billing", "number": 481}`)); err != nil {
		t.Fatal(err)
	}

	// A poll, through GraphQL.
	gh.mu.Lock()
	gh.prs["acme/billing#481"] = ghPR(481, "MERGED", "a1", "SUCCESS", nil)
	gh.mu.Unlock()
	const ref = "github:acme/billing#481"
	w := watchPR(ref, allPREvents...)
	w.Since = time.Now().Add(-time.Hour)
	if _, err := h.Poll(ctx, "acme", "github", []connector.Watch{w}, nil); err != nil {
		t.Fatal(err)
	}
	gh.mu.Lock()
	queries := gh.queries
	gh.mu.Unlock()
	if queries != 1 {
		t.Fatalf("GraphQL queries: %d", queries)
	}

	// The upstream saw the real token, never the placeholder.
	for _, a := range *auths {
		if a != "" && a != "Bearer ghp_test" {
			t.Fatalf("upstream saw Authorization %q", a)
		}
	}

	// A revoked token: the proxy retries once with a fresh one, then the
	// connector reports unauthorized.
	gh.mu.Lock()
	gh.token = "something-else"
	gh.mu.Unlock()
	if _, err := h.Check(ctx, "acme", "github"); connector.KindOf(err) != connector.ErrUnauthorized {
		t.Fatalf("want unauthorized, got %v", err)
	}
}
