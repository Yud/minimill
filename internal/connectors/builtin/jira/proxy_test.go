package jira_test

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/connectors/builtin/jira"
	"github.com/Yud/minimill/internal/connectors/connectortest"
	"github.com/Yud/minimill/internal/connectors/host"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/secrets"
)

// TestStrictModeGoesThroughTheProxy runs the connector in strict mode:
// through the credential proxy, to a fake Jira Cloud over TLS. The
// connector's own HTTP client doesn't trust the fake's certificate, so
// only calls through the proxy reach it. Jira Cloud uses Basic auth, so
// the proxy swaps the placeholder inside the base64 value.
func TestStrictModeGoesThroughTheProxy(t *testing.T) {
	var mu sync.Mutex
	var auths []string
	inner := cloudAPI(t)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	sec := &connectortest.Secrets{}
	sec.Set("acme", cloudCred.Ref, "api-token")
	cred := cloudCred
	h := host.New(host.Options{
		Supervisor: &connectortest.Supervisor{Connectors: map[string]func() connectorsdk.Connector{
			"jira": func() connectorsdk.Connector { return jira.New() },
		}},
		Sandbox: connectortest.Sandbox{},
		Secrets: sec,
		Proxies: secrets.Proxies{Resolver: sec, Transport: srv.Client().Transport},
		Bindings: &connectortest.Bindings{ByScope: map[base.Scope]map[string]host.Binding{
			// base_url is the upstream; the proxy allows its host
			// (match.config_url).
			"acme": {"jira": {Config: connectortest.MustJSON(jira.Config{BaseURL: srv.URL}), Credential: &cred, Strict: true}},
		}},
		CallTimeout: 5 * time.Second,
	})
	t.Cleanup(h.Close)
	ctx := context.Background()

	if res, err := h.Check(ctx, "acme", "jira"); err != nil || res.Account != "Sam Rivera (sam@example.com)" {
		t.Fatalf("check: %+v, %v", res, err)
	}
	is, err := getIssue(t, h, "ACME-123")
	if err != nil {
		t.Fatal(err)
	}
	// Links use the site, not the proxy.
	if is.Key != "ACME-123" || is.URL != srv.URL+"/browse/ACME-123" {
		t.Fatalf("issue: %+v", is)
	}

	// The upstream saw the real email and token, never the placeholder.
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte(cloudCred.Username+":api-token"))
	mu.Lock()
	if len(auths) == 0 {
		t.Fatal("no calls reached the upstream")
	}
	for _, a := range auths {
		if a != want {
			t.Fatalf("upstream saw Authorization %q", a)
		}
	}
	mu.Unlock()

}
