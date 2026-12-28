package gitlab_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/connectors/builtin/gitlab"
	"github.com/Yud/minimill/internal/connectors/connectortest"
	"github.com/Yud/minimill/internal/connectors/host"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/connector"
	"github.com/Yud/minimill/internal/secrets"
)

// TestStrictModeGoesThroughTheProxy runs the connector in strict mode:
// through the credential proxy, to a fake GitLab over TLS. The
// connector's own HTTP client doesn't trust the fake's certificate, so
// only calls through the proxy reach it.
func TestStrictModeGoesThroughTheProxy(t *testing.T) {
	gl := newFake()
	var mu sync.Mutex
	var auths []string
	inner := gl.handler(t)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	sec := &connectortest.Secrets{}
	sec.Set("acme", "keychain://minimill/acme-gitlab", "glpat-test")
	h := host.New(host.Options{
		Supervisor: &connectortest.Supervisor{Connectors: map[string]func() connectorsdk.Connector{
			"gitlab": func() connectorsdk.Connector { return gitlab.New() },
		}},
		Sandbox: connectortest.Sandbox{},
		Secrets: sec,
		Proxies: secrets.Proxies{Resolver: sec, Transport: srv.Client().Transport},
		Bindings: &connectortest.Bindings{ByScope: map[base.Scope]map[string]host.Binding{
			"acme": {"gitlab": {
				// base_url is the upstream; the proxy allows its host
				// (match.config_url), as for a self-managed GitLab.
				Config:     connectortest.MustJSON(gitlab.Config{BaseURL: srv.URL}),
				Credential: &host.CredentialSpec{Kind: connector.CredentialToken, Ref: "keychain://minimill/acme-gitlab"},
				Strict:     true,
			}},
		}},
		CallTimeout: 5 * time.Second,
	})
	t.Cleanup(h.Close)
	ctx := context.Background()

	if res, err := h.Check(ctx, "acme", "gitlab"); err != nil || res.Account != "sam-rivera" {
		t.Fatalf("check: %+v, %v", res, err)
	}
	// An action, with the project's path encoded in the URL.
	out, err := openMR(t, h, gitlab.MROpenInput{Repo: repo, Head: "minimill/x", Base: "main", Title: "Add a button"})
	if err != nil || !out.Created || out.Number != 41 {
		t.Fatalf("mr.open: %+v, %v", out, err)
	}

	// The upstream saw the real token, never the placeholder.
	mu.Lock()
	for _, a := range auths {
		if a != "Bearer glpat-test" {
			t.Fatalf("upstream saw Authorization %q", a)
		}
	}
	mu.Unlock()

	// A revoked token: the proxy retries once, then the connector
	// reports unauthorized.
	gl.mu.Lock()
	gl.token = "other"
	gl.mu.Unlock()
	if _, err := h.Check(ctx, "acme", "gitlab"); connector.KindOf(err) != connector.ErrUnauthorized {
		t.Fatalf("want unauthorized, got %v", err)
	}
}
