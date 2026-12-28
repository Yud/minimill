package linear_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/connectors/builtin/linear"
	"github.com/Yud/minimill/internal/connectors/connectortest"
	"github.com/Yud/minimill/internal/connectors/host"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/connector"
	"github.com/Yud/minimill/internal/secrets"
)

// TestStrictModeGoesThroughTheProxy runs the connector in strict mode:
// through the credential proxy, to a fake Linear over TLS. The
// connector's own HTTP client doesn't trust the fake's certificate, so
// only calls through the proxy reach it.
func TestStrictModeGoesThroughTheProxy(t *testing.T) {
	var mu sync.Mutex
	var auths []string
	inner := api(t)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	cred := host.CredentialSpec{Kind: connector.CredentialToken, Ref: "keychain://minimill/linear"}
	sec := &connectortest.Secrets{}
	sec.Set("sandbox", cred.Ref, apiKey)
	h := host.New(host.Options{
		Supervisor: &connectortest.Supervisor{Connectors: map[string]func() connectorsdk.Connector{
			"linear": func() connectorsdk.Connector { return linear.New() },
		}},
		Sandbox: connectortest.Sandbox{},
		Secrets: sec,
		Proxies: secrets.Proxies{Resolver: sec, Transport: srv.Client().Transport},
		Bindings: &connectortest.Bindings{ByScope: map[base.Scope]map[string]host.Binding{
			// api_url is the upstream; the proxy allows its host
			// (match.config_url).
			"sandbox": {"linear": {Config: connectortest.MustJSON(linear.Config{APIURL: srv.URL + "/graphql"}), Credential: &cred, Strict: true}},
		}},
		CallTimeout: 5 * time.Second,
	})
	t.Cleanup(h.Close)
	ctx := context.Background()

	if res, err := h.Check(ctx, "sandbox", "linear"); err != nil || res.Account != "Sam Rivera (sam@example.com)" {
		t.Fatalf("check: %+v, %v", res, err)
	}
	got, err := getIssue(t, h, "ENG-123")
	if err != nil || got.Key != "ENG-123" {
		t.Fatalf("issue.get: %+v, %v", got, err)
	}
	// An action.
	if up, err := updateIssue(t, h, "ENG-123", "in_progress"); err != nil {
		t.Fatalf("issue.update: %+v, %v", up, err)
	}

	// The upstream saw the real key, bare (a personal key has no scheme), never the placeholder.
	mu.Lock()
	defer mu.Unlock()
	if len(auths) == 0 {
		t.Fatal("no calls reached the upstream")
	}
	for _, a := range auths {
		if a != apiKey {
			t.Fatalf("upstream saw Authorization %q", a)
		}
	}
}
