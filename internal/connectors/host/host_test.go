package host_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/connectors/connectortest"
	"github.com/Yud/minimill/internal/connectors/host"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/connector"
)

// fake is a scriptable connector. It accepts only tokens in valid.
type fake struct {
	manifest connector.Manifest
	valid    *sync.Map // token → true

	mu     sync.Mutex
	token  string
	config json.RawMessage
}

func (f *fake) Manifest() connectorsdk.Manifest { return toSDK(f.manifest) }

// toSDK converts a manifest to the SDK's type, as describe sends it.
func toSDK(m connector.Manifest) connectorsdk.Manifest {
	var out connectorsdk.Manifest
	if err := json.Unmarshal(connectortest.MustJSON(m), &out); err != nil {
		panic(err)
	}
	return out
}

func (f *fake) Initialize(_ context.Context, cfg json.RawMessage, cred *connectorsdk.Credential) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.config = cfg
	if cred != nil {
		f.token = cred.Token
	}
	return nil
}

func (f *fake) UpdateCredential(cred connectorsdk.Credential) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.token = cred.Token
	return nil
}

func (f *fake) authorized() error {
	f.mu.Lock()
	tok := f.token
	f.mu.Unlock()
	if _, ok := f.valid.Load(tok); !ok {
		return connectorsdk.Errorf(connectorsdk.ErrUnauthorized, "bad token")
	}
	return nil
}

func (f *fake) Check(context.Context) (connectorsdk.CheckResult, error) {
	return connectorsdk.CheckResult{Account: "sam-rivera"}, f.authorized()
}

func (f *fake) Read(_ context.Context, name string, input json.RawMessage) (any, error) {
	if err := f.authorized(); err != nil {
		return nil, err
	}
	switch name {
	case "echo":
		return input, nil
	case "config":
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.config, nil
	case "bad_output":
		return map[string]any{"text": 42}, nil
	case "rate_limited":
		return nil, &connectorsdk.Error{Kind: connectorsdk.ErrRateLimited, Message: "slow down", RetryAfter: 90 * time.Second}
	}
	return nil, connectorsdk.Errorf(connectorsdk.ErrUnsupported, "no read %s", name)
}

func (f *fake) Act(_ context.Context, name string, _ json.RawMessage, key string) (any, error) {
	if err := f.authorized(); err != nil {
		return nil, err
	}
	return map[string]any{"key": key}, nil
}

const textSchema = `{"type":"object","required":["text"],"properties":{"text":{"type":"string"}}}`

func fakeManifest() connector.Manifest {
	return connector.Manifest{
		Name: "fake", Version: "1.0.0", Protocol: connector.ProtocolVersion,
		Reads: map[string]connector.Operation{
			"echo":         {InputSchema: json.RawMessage(textSchema), OutputSchema: json.RawMessage(textSchema)},
			"config":       {},
			"bad_output":   {OutputSchema: json.RawMessage(textSchema)},
			"rate_limited": {},
		},
		Actions: map[string]connector.Operation{"do": {Outward: true}},
		Auth:    []connector.CredentialKind{connector.CredentialToken},
	}
}

type env struct {
	host     *host.Host
	sup      *connectortest.Supervisor
	secrets  *connectortest.Secrets
	valid    *sync.Map
	bindings *connectortest.Bindings
}

func newEnv(t *testing.T, manifest func() connector.Manifest) *env {
	t.Helper()
	valid := &sync.Map{}
	valid.Store("tok-1", true)
	sup := &connectortest.Supervisor{Connectors: map[string]func() connectorsdk.Connector{
		"fake": func() connectorsdk.Connector { return &fake{manifest: manifest(), valid: valid} },
	}}
	sec := &connectortest.Secrets{}
	sec.Set("acme", "ref:acme-fake", "tok-1")
	sec.Set("globex", "ref:globex-fake", "tok-globex")
	valid.Store("tok-globex", true)
	bindings := &connectortest.Bindings{ByScope: map[base.Scope]map[string]host.Binding{
		"acme": {"fake": {
			Config:     json.RawMessage(`{"site":"acme"}`),
			Credential: &host.CredentialSpec{Kind: connector.CredentialToken, Ref: "ref:acme-fake"},
		}},
		"globex": {"fake": {
			Config:     json.RawMessage(`{"site":"globex"}`),
			Credential: &host.CredentialSpec{Kind: connector.CredentialToken, Ref: "ref:globex-fake"},
		}},
		"nocred": {"fake": {}},
		"wrongkind": {"fake": {
			Credential: &host.CredentialSpec{Kind: connector.CredentialBasic, Username: "u", Ref: "ref:acme-fake"},
		}},
	}}
	h := host.New(host.Options{
		Supervisor: sup, Secrets: sec, Bindings: bindings,
		CallTimeout: 5 * time.Second, MaxBackoff: 10 * time.Millisecond,
	})
	t.Cleanup(h.Close)
	return &env{host: h, sup: sup, secrets: sec, valid: valid, bindings: bindings}
}

func wantKind(t *testing.T, err error, kind connector.ErrorKind) {
	t.Helper()
	if err == nil {
		t.Fatalf("want %s error, got nil", kind)
	}
	if got := connector.KindOf(err); got != kind {
		t.Fatalf("want %s error, got %s: %v", kind, got, err)
	}
}

func TestReadValidatesAndRoundTrips(t *testing.T) {
	e := newEnv(t, fakeManifest)
	ctx := context.Background()

	out, err := e.host.Read(ctx, "acme", "fake", "echo", json.RawMessage(`{"text":"hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"text":"hi"}` {
		t.Fatalf("got %s", out)
	}

	_, err = e.host.Read(ctx, "acme", "fake", "echo", json.RawMessage(`{"text":1}`))
	wantKind(t, err, connector.ErrInvalidInput)

	_, err = e.host.Read(ctx, "acme", "fake", "bad_output", nil)
	wantKind(t, err, connector.ErrProtocol)

	_, err = e.host.Read(ctx, "acme", "fake", "nope", nil)
	wantKind(t, err, connector.ErrUnsupported)
}

func TestOneProcessPerScope(t *testing.T) {
	e := newEnv(t, fakeManifest)
	ctx := context.Background()
	for _, scope := range []base.Scope{"acme", "globex", "acme"} {
		out, err := e.host.Read(ctx, scope, "fake", "config", nil)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(out), string(scope)) {
			t.Fatalf("scope %s got config %s", scope, out)
		}
	}
	if n := e.sup.Started("fake"); n != 2 {
		t.Fatalf("want 2 processes (one per scope), got %d", n)
	}
}

func TestCredentialProblems(t *testing.T) {
	e := newEnv(t, fakeManifest)
	ctx := context.Background()

	wantKind(t, check(ctx, e.host, "nocred", "fake"), connector.ErrUnauthorized)
	wantKind(t, check(ctx, e.host, "wrongkind", "fake"), connector.ErrInvalidInput)
	if err := check(ctx, e.host, "unknown-scope", "fake"); err == nil {
		t.Fatal("want an error for a scope without a binding")
	}
}

// check is Check without the account.
func check(ctx context.Context, h *host.Host, scope base.Scope, name string) error {
	_, err := h.Check(ctx, scope, name)
	return err
}

func TestCheckReportsTheAccount(t *testing.T) {
	e := newEnv(t, fakeManifest)
	res, err := e.host.Check(context.Background(), "acme", "fake")
	if err != nil {
		t.Fatal(err)
	}
	if res.Account != "sam-rivera" {
		t.Errorf("account = %q", res.Account)
	}
}

func TestReauthOnUnauthorized(t *testing.T) {
	e := newEnv(t, fakeManifest)
	ctx := context.Background()
	if err := check(ctx, e.host, "acme", "fake"); err != nil {
		t.Fatal(err)
	}

	// The token is rotated: the old one stops working and the store has a
	// new one. The host should re-resolve, send auth.update, and retry.
	e.valid.Delete("tok-1")
	e.valid.Store("tok-2", true)
	e.secrets.Set("acme", "ref:acme-fake", "tok-2")
	if err := check(ctx, e.host, "acme", "fake"); err != nil {
		t.Fatalf("want success after re-auth, got %v", err)
	}

	// Revoked with no replacement: one retry, then unauthorized.
	e.valid.Delete("tok-2")
	wantKind(t, check(ctx, e.host, "acme", "fake"), connector.ErrUnauthorized)
	if n := e.sup.Started("fake"); n != 1 {
		t.Fatalf("re-auth shouldn't restart the process; started %d times", n)
	}
}

func TestRestartAfterCrash(t *testing.T) {
	e := newEnv(t, fakeManifest)
	ctx := context.Background()
	if err := check(ctx, e.host, "acme", "fake"); err != nil {
		t.Fatal(err)
	}
	e.sup.Crash("fake")
	time.Sleep(20 * time.Millisecond) // let the host notice the exit

	out, err := e.host.Read(ctx, "acme", "fake", "echo", json.RawMessage(`{"text":"again"}`))
	if err != nil {
		t.Fatalf("want the read to succeed on a restarted process, got %v", err)
	}
	if !strings.Contains(string(out), "again") {
		t.Fatalf("got %s", out)
	}
	if n := e.sup.Started("fake"); n != 2 {
		t.Fatalf("want 2 starts, got %d", n)
	}
}

func TestRestartWhenSettingsChange(t *testing.T) {
	e := newEnv(t, fakeManifest)
	ctx := context.Background()
	if _, err := e.host.Read(ctx, "acme", "fake", "config", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.host.Read(ctx, "acme", "fake", "config", nil); err != nil {
		t.Fatal(err)
	}
	if n := e.sup.Started("fake"); n != 1 {
		t.Fatalf("unchanged settings shouldn't restart it; started %d times", n)
	}
	b := e.bindings.ByScope["acme"]["fake"]
	b.Config = json.RawMessage(`{"site":"acme-new"}`)
	e.bindings.ByScope["acme"]["fake"] = b
	out, err := e.host.Read(ctx, "acme", "fake", "config", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "acme-new") {
		t.Fatalf("want the new config, got %s", out)
	}
	if n := e.sup.Started("fake"); n != 2 {
		t.Fatalf("want a restart with the new settings; started %d times", n)
	}
}

func TestActNeedsKey(t *testing.T) {
	e := newEnv(t, fakeManifest)
	ctx := context.Background()
	_, err := e.host.Act(ctx, "acme", "fake", "do", nil, "")
	wantKind(t, err, connector.ErrInvalidInput)

	out, err := e.host.Act(ctx, "acme", "fake", "do", nil, "run-1/step-pr")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "run-1/step-pr") {
		t.Fatalf("the key didn't reach the connector: %s", out)
	}
}

func TestRateLimitCarriesRetryAfter(t *testing.T) {
	e := newEnv(t, fakeManifest)
	_, err := e.host.Read(context.Background(), "acme", "fake", "rate_limited", nil)
	wantKind(t, err, connector.ErrRateLimited)
	var cerr *connector.Error
	if !asError(err, &cerr) || cerr.RetryAfter != 90*time.Second {
		t.Fatalf("want RetryAfter 90s, got %+v", err)
	}
}

func TestPollNeedsCapability(t *testing.T) {
	e := newEnv(t, fakeManifest)
	_, err := e.host.Poll(context.Background(), "acme", "fake", nil, nil)
	wantKind(t, err, connector.ErrUnsupported)
}

func TestInvalidManifestsAreRejected(t *testing.T) {
	cases := map[string]func(m *connector.Manifest){
		"name mismatch": func(m *connector.Manifest) { m.Name = "other" },
		"old protocol":  func(m *connector.Manifest) { m.Protocol = 0 },
		"no version":    func(m *connector.Manifest) { m.Version = "" },
		"outward read":  func(m *connector.Manifest) { m.Reads["echo"] = connector.Operation{Outward: true} },
		"bad schema": func(m *connector.Manifest) {
			m.Reads["echo"] = connector.Operation{InputSchema: json.RawMessage(`{"type": 5}`)}
		},
		"unknown auth mode": func(m *connector.Manifest) { m.AuthMode = "magic" },
		"unknown cred":      func(m *connector.Manifest) { m.Auth = []connector.CredentialKind{"oauth"} },
		"event's query undeclared": func(m *connector.Manifest) {
			m.Events = map[string]connector.EventDef{"fake.thing.assigned": {Query: "things.mine"}}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, func() connector.Manifest {
				m := fakeManifest()
				mutate(&m)
				return m
			})
			_, err := e.host.Manifest(context.Background(), "", "fake")
			wantKind(t, err, connector.ErrProtocol)
		})
	}
}

func asError(err error, target **connector.Error) bool {
	e, ok := err.(*connector.Error)
	if ok {
		*target = e
	}
	return ok
}

// TestManifestWhereNothingSetsItUp: a scope whose config doesn't set the
// connector up, such as a project before you set up its own connector,
// still gets the manifest, from Launch. A custom one runs only in the
// sandbox there, so with none it's refused.
func TestManifestWhereNothingSetsItUp(t *testing.T) {
	e := newEnv(t, fakeManifest)
	ctx := context.Background()
	e.bindings.Unset = map[base.Scope]bool{"newproject": true}
	if _, err := e.host.Read(ctx, "newproject", "fake", "echo", json.RawMessage(`{"text":"hi"}`)); err == nil {
		t.Error("read where nothing sets the connector up: no error")
	}
	m, err := e.host.Manifest(ctx, "newproject", "fake")
	if err != nil || m.Name != "fake" {
		t.Fatalf("manifest: %+v %v", m, err)
	}
	// A fresh host: manifests are kept by launch command.
	e = newEnv(t, fakeManifest)
	e.bindings.Unset = map[base.Scope]bool{"newproject": true}
	e.bindings.Custom = map[string]bool{"fake": true}
	if _, err := e.host.Manifest(ctx, "newproject", "fake"); connector.KindOf(err) != connector.ErrUnavailable {
		t.Errorf("custom with no sandbox: %v", err)
	}
}
