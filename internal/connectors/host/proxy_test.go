package host_test

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/connectors/connectortest"
	"github.com/Yud/minimill/internal/connectors/host"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/connector"
	"github.com/Yud/minimill/internal/contracts/sandbox"
	"github.com/Yud/minimill/internal/contracts/secrets"
)

// proxied is a connector that can run in proxy mode. Its "auth" read
// returns what initialize gave it.
type proxied struct {
	manifest connector.Manifest

	mu    sync.Mutex
	proxy string
	token string
}

func (p *proxied) Manifest() connectorsdk.Manifest { return toSDK(p.manifest) }

func (p *proxied) UseProxy(baseURL string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.proxy = baseURL
	return nil
}

func (p *proxied) Initialize(_ context.Context, _ json.RawMessage, cred *connectorsdk.Credential) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if cred != nil {
		p.token = cred.Token
	}
	return nil
}

func (p *proxied) UpdateCredential(connectorsdk.Credential) error { return nil }

func (p *proxied) Check(context.Context) (connectorsdk.CheckResult, error) {
	return connectorsdk.CheckResult{}, nil
}

func (p *proxied) Read(context.Context, string, json.RawMessage) (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return map[string]string{"proxy": p.proxy, "token": p.token}, nil
}

func (p *proxied) Act(context.Context, string, json.RawMessage, string) (any, error) {
	return nil, nil
}

// fakeProxies records the proxies it starts.
type fakeProxies struct {
	mu      sync.Mutex
	started []fakeProxy
	closed  int
}

type fakeProxy struct {
	scope base.Scope
	ref   secrets.Ref
	hosts []string
}

func (f *fakeProxies) StartProxy(_ context.Context, scope base.Scope, ref secrets.Ref, hosts []string) (secrets.Proxy, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = append(f.started, fakeProxy{scope, ref, hosts})
	return secrets.Proxy{
		BaseURL:     "http://127.0.0.1:1",
		Placeholder: "mm-secret-test",
		Close: func() error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.closed++
			return nil
		},
	}, nil
}

func proxiedManifest(mode string) connector.Manifest {
	return connector.Manifest{
		Name: "svc", Version: "1.0.0", Protocol: connector.ProtocolVersion,
		Reads:    map[string]connector.Operation{"auth": {}},
		Auth:     []connector.CredentialKind{connector.CredentialToken},
		AuthMode: mode,
		Hosts:    []string{"api.svc.example.com"},
		Match:    connector.Match{ConfigURL: "api_url"},
	}
}

func newProxyHost(t *testing.T, mode string, strict bool, proxies secrets.Proxies) *host.Host {
	t.Helper()
	return newProxyHostWith(t, mode, strict, false, proxies, nil)
}

func newProxyHostWith(t *testing.T, mode string, strict, custom bool, proxies secrets.Proxies, sb sandbox.Sandbox) *host.Host {
	t.Helper()
	sec := &connectortest.Secrets{}
	sec.Set("acme", "ref:svc", "real-token")
	h := host.New(host.Options{
		Supervisor: &connectortest.Supervisor{Connectors: map[string]func() connectorsdk.Connector{
			"svc": func() connectorsdk.Connector { return &proxied{manifest: proxiedManifest(mode)} },
		}},
		Secrets: sec,
		Proxies: proxies,
		Sandbox: sb,
		Bindings: &connectortest.Bindings{ByScope: map[base.Scope]map[string]host.Binding{
			"acme": {"svc": {
				Config:     json.RawMessage(`{"api_url": "https://svc.acme.example.com/api"}`),
				Credential: &host.CredentialSpec{Kind: connector.CredentialToken, Ref: "ref:svc"},
				Strict:     strict,
				Custom:     custom,
			}},
		}},
		CallTimeout: 5 * time.Second,
	})
	t.Cleanup(h.Close)
	return h
}

func readAuth(t *testing.T, h *host.Host) (proxy, token string) {
	t.Helper()
	raw, err := h.Read(context.Background(), "acme", "svc", "auth", nil)
	if err != nil {
		t.Fatal(err)
	}
	var out struct{ Proxy, Token string }
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out.Proxy, out.Token
}

func TestProxyMode(t *testing.T) {
	cases := []struct {
		name   string
		mode   string
		strict bool
		custom bool
		proxy  bool
	}{
		{"direct", "direct", false, false, false},
		{"built-in that doesn't say", "", false, false, false},
		{"proxy in the manifest", "proxy", false, false, true},
		{"strict mode overrides direct", "direct", true, false, true},
		{"custom that doesn't say", "", false, true, true},
		{"custom that says direct", "direct", false, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			px := &fakeProxies{}
			h := newProxyHostWith(t, tc.mode, tc.strict, tc.custom, px, &fakeSandbox{})
			proxy, token := readAuth(t, h)
			if !tc.proxy {
				if proxy != "" || token != "real-token" || len(px.started) != 0 {
					t.Fatalf("direct mode: proxy %q, token %q, %d proxies", proxy, token, len(px.started))
				}
				return
			}
			if proxy != "http://127.0.0.1:1" || token != "mm-secret-test" {
				t.Fatalf("proxy mode: proxy %q, token %q", proxy, token)
			}
			if len(px.started) != 1 {
				t.Fatalf("want 1 proxy, got %d", len(px.started))
			}
			got := px.started[0]
			want := []string{"api.svc.example.com", "svc.acme.example.com"}
			if got.scope != "acme" || got.ref != "ref:svc" || !slices.Equal(got.hosts, want) {
				t.Fatalf("proxy started with %+v, want hosts %v", got, want)
			}
			h.Close()
			if px.closed != 1 {
				t.Fatalf("proxy closed %d times, want 1", px.closed)
			}
		})
	}
}

func TestProxyModeNeedsProxies(t *testing.T) {
	h := newProxyHost(t, "proxy", false, nil)
	_, err := h.Read(context.Background(), "acme", "svc", "auth", nil)
	wantKind(t, err, connector.ErrUnavailable)
}

func TestStrictModeRefusesConnectorWithoutProxySupport(t *testing.T) {
	e := newEnv(t, func() connector.Manifest {
		m := fakeManifest()
		m.Hosts = []string{"api.fake.example.com"}
		return m
	})
	b := e.bindings.ByScope["acme"]["fake"]
	b.Strict = true
	e.bindings.ByScope["strict"] = map[string]host.Binding{"fake": b}
	e.secrets.Set("strict", "ref:acme-fake", "tok-1")
	h := host.New(host.Options{
		Supervisor: e.sup, Secrets: e.secrets, Bindings: e.bindings, Proxies: &fakeProxies{}, Sandbox: &fakeSandbox{},
		CallTimeout: 5 * time.Second,
	})
	t.Cleanup(h.Close)
	_, err := h.Read(context.Background(), "strict", "fake", "config", nil)
	wantKind(t, err, connector.ErrUnsupported)
}

// fakeSandbox records the policies it wraps processes in, and leaves the
// specs as they are.
type fakeSandbox struct {
	mu       sync.Mutex
	policies []sandbox.Policy
	envs     [][]string
}

func (f *fakeSandbox) Wrap(spec base.ProcSpec, p sandbox.Policy) (base.ProcSpec, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.policies = append(f.policies, p)
	f.envs = append(f.envs, spec.Env)
	return spec, nil
}

func (f *fakeSandbox) Explain(string) string { return "" }

func TestStrictModeSandboxesTheConnector(t *testing.T) {
	for _, tc := range []struct {
		name   string
		strict bool
	}{{"strict", true}, {"not strict", false}} {
		t.Run(tc.name, func(t *testing.T) {
			sb := &fakeSandbox{}
			px := &fakeProxies{}
			h := newProxyHostWith(t, "proxy", tc.strict, false, px, sb)
			if proxy, token := readAuth(t, h); proxy != "http://127.0.0.1:1" || token != "mm-secret-test" {
				t.Fatalf("proxy %q, token %q", proxy, token)
			}
			if !tc.strict {
				if len(sb.policies) != 0 {
					t.Fatalf("sandboxed outside strict mode: %+v", sb.policies)
				}
				return
			}
			if len(px.started) != 1 {
				t.Fatalf("want 1 proxy, got %d", len(px.started))
			}
			// The manifest isn't known yet: it's read from a run with no
			// network, then the connector runs with only its proxy's port.
			if len(sb.policies) != 2 {
				t.Fatalf("want 2 sandboxed runs, got %+v", sb.policies)
			}
			describe, run := sb.policies[0], sb.policies[1]
			if !describe.Isolated || len(describe.Ports) != 0 {
				t.Errorf("describe ran with %+v, want no network", describe)
			}
			if !run.Isolated || !slices.Equal(run.Ports, []int{1}) {
				t.Errorf("connector ran with %+v, want only port 1", run)
			}
			if len(run.Write) != 1 || !slices.Contains(sb.envs[1], "TMPDIR="+run.Write[0]) {
				t.Fatalf("connector writes to %v with env %q", run.Write, sb.envs[1])
			}
			tmp := run.Write[0]
			if _, err := os.Stat(tmp); err != nil {
				t.Fatalf("temp folder: %v", err)
			}
			h.Close()
			if _, err := os.Stat(tmp); !os.IsNotExist(err) {
				t.Errorf("temp folder %s left after Close: %v", tmp, err)
			}
			if px.closed != 1 {
				t.Errorf("proxy closed %d times, want 1", px.closed)
			}
		})
	}
}

// A strict project's custom connector describes itself only in the
// sandbox, with no network; with no sandbox, it doesn't run at all.
func TestStrictCustomManifestIsSandboxed(t *testing.T) {
	sb := &fakeSandbox{}
	h := newProxyHostWith(t, "proxy", true, true, &fakeProxies{}, sb)
	if _, err := h.Manifest(context.Background(), "acme", "svc"); err != nil {
		t.Fatal(err)
	}
	if len(sb.policies) != 1 || !sb.policies[0].Isolated || len(sb.policies[0].Ports) != 0 {
		t.Fatalf("want one run with no network, got %+v", sb.policies)
	}

	h = newProxyHostWith(t, "proxy", true, true, &fakeProxies{}, nil)
	_, err := h.Manifest(context.Background(), "acme", "svc")
	wantKind(t, err, connector.ErrUnavailable)
	_, err = h.Read(context.Background(), "acme", "svc", "auth", nil)
	wantKind(t, err, connector.ErrUnavailable)
}

func TestStrictWithoutSandbox(t *testing.T) {
	h := newProxyHost(t, "proxy", true, &fakeProxies{})
	_, err := h.Manifest(t.Context(), "acme", "svc")
	wantKind(t, err, connector.ErrUnavailable)
	_, err = h.Read(t.Context(), "acme", "svc", "auth", nil)
	wantKind(t, err, connector.ErrUnavailable)
}
