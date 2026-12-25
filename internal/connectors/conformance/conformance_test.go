package conformance_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/connectors/builtin"
	"github.com/Yud/minimill/internal/connectors/conformance"
	"github.com/Yud/minimill/internal/contracts/proc"
)

// configs are the built-in connectors' required settings, for the suite.
var configs = map[string]string{"jira": `{"base_url": "https://acme.atlassian.net"}`}

// pipeProc serves a Go connector in-process over pipes. noise, if set,
// is written to stdout before the first response.
type pipeProc struct {
	inR, outR *io.PipeReader
	inW, outW *io.PipeWriter
	done      chan struct{}
}

func start(c connectorsdk.Connector, noise string) proc.Proc {
	p := &pipeProc{done: make(chan struct{})}
	p.inR, p.inW = io.Pipe()
	p.outR, p.outW = io.Pipe()
	var w io.Writer = p.outW
	if noise != "" {
		w = &noisy{w: p.outW, noise: noise}
	}
	go func() {
		_ = connectorsdk.Serve(context.Background(), p.inR, w, c)
		_ = p.outW.Close()
		close(p.done)
	}()
	return p
}

func (p *pipeProc) Stdin() io.WriteCloser { return p.inW }
func (p *pipeProc) Stdout() io.Reader     { return p.outR }
func (p *pipeProc) Wait() error           { <-p.done; return nil }
func (p *pipeProc) Kill() error {
	_ = p.inR.Close()
	_ = p.outW.Close()
	return nil
}

type noisy struct {
	w     io.Writer
	noise string
}

func (n *noisy) Write(b []byte) (int, error) {
	if n.noise != "" {
		_, _ = io.WriteString(n.w, n.noise)
		n.noise = ""
	}
	return n.w.Write(b)
}

func run(t *testing.T, newConn func() connectorsdk.Connector, config, noise string) []conformance.Result {
	t.Helper()
	res, err := conformance.Run(context.Background(), conformance.Options{
		Start:   func(context.Context) (proc.Proc, error) { return start(newConn(), noise), nil },
		Config:  json.RawMessage(config),
		Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// failed returns the names of the checks that failed.
func failed(res []conformance.Result) []string {
	var out []string
	for _, r := range res {
		if r.Err != nil {
			out = append(out, r.Name)
		}
	}
	return out
}

// TestBuiltinConnectorsConform runs the suite in-process. cmd/minimill's
// TestConnectorTestCommand runs it on real subprocesses.
func TestBuiltinConnectorsConform(t *testing.T) {
	for _, name := range builtin.Names() {
		t.Run(name, func(t *testing.T) {
			res := run(t, func() connectorsdk.Connector { c, _ := builtin.New(name); return c }, configs[name], "")
			for _, r := range res {
				if r.Err != nil {
					t.Errorf("%s: %v", r.Name, r.Err)
				}
			}
		})
	}
}

// echo is a small connector that follows the contract. Its fields break
// it in one way each.
type echo struct {
	api string

	skipValidation bool // reads call the service whatever the input
	checkSucceeds  bool // check doesn't ask the service
	badOutput      bool // a read returns what its output schema doesn't allow
	noAuth         bool // its manifest has no auth: it needs no login
}

func (e *echo) Manifest() connectorsdk.Manifest {
	m := connectorsdk.Manifest{
		Name: "echo", Version: "0.1.0", Protocol: connectorsdk.ProtocolVersion,
		Auth: []connectorsdk.CredentialKind{connectorsdk.CredentialToken}, AuthMode: "proxy", Hosts: []string{"api.example.com"},
		Reads: map[string]connectorsdk.Operation{"echo": {
			InputSchema:  json.RawMessage(`{"type": "object", "required": ["text"], "properties": {"text": {"type": "string"}}}`),
			OutputSchema: json.RawMessage(`{"type": "object", "required": ["text"], "properties": {"text": {"type": "string"}}}`),
		}},
		Display: connectorsdk.Display{Label: "Echo", Credential: connectorsdk.CredentialHelp{Help: "Any token."}},
	}
	if e.noAuth {
		m.Auth, m.Display.Credential = nil, connectorsdk.CredentialHelp{}
	}
	return m
}

func (e *echo) UseProxy(base string) error {
	u, err := connectorsdk.ProxyURL(base, "https://api.example.com/me")
	e.api = u
	return err
}

func (e *echo) Initialize(_ context.Context, _ json.RawMessage, cred *connectorsdk.Credential) error {
	if e.noAuth && cred != nil {
		return connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "echo needs no credential")
	}
	return nil
}
func (e *echo) UpdateCredential(connectorsdk.Credential) error { return nil }

func (e *echo) Check(ctx context.Context) (connectorsdk.CheckResult, error) {
	if e.checkSucceeds {
		return connectorsdk.CheckResult{Account: "someone"}, nil
	}
	return connectorsdk.CheckResult{}, e.get(ctx)
}

func (e *echo) get(ctx context.Context) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, e.api, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return connectorsdk.Errorf(connectorsdk.ErrUnavailable, "%v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return connectorsdk.Errorf(connectorsdk.ErrUnauthorized, "rejected")
	}
	return nil
}

func (e *echo) Read(ctx context.Context, name string, input json.RawMessage) (any, error) {
	if name != "echo" {
		return nil, connectorsdk.Errorf(connectorsdk.ErrUnsupported, "no read %q", name)
	}
	if e.badOutput {
		return map[string]any{"text": 42}, nil
	}
	var in struct {
		Text *string `json:"text"`
	}
	if !e.skipValidation {
		if err := json.Unmarshal(input, &in); err != nil || in.Text == nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "echo needs text")
		}
	}
	if err := e.get(ctx); err != nil {
		return nil, err
	}
	return map[string]any{"text": *in.Text}, nil
}

func (e *echo) Act(_ context.Context, name string, _ json.RawMessage, _ string) (any, error) {
	return nil, connectorsdk.Errorf(connectorsdk.ErrUnsupported, "no action %q", name)
}

// TestSuiteCatchesBrokenConnectors checks the suite itself: a connector
// that follows the contract passes, and each way of breaking it fails the
// check it should.
func TestSuiteCatchesBrokenConnectors(t *testing.T) {
	if got := failed(run(t, func() connectorsdk.Connector { return &echo{} }, "", "")); len(got) > 0 {
		t.Fatalf("a connector that follows the contract failed %v", got)
	}
	for _, tc := range []struct {
		name  string
		conn  func() connectorsdk.Connector
		noise string
		want  []string
	}{
		{"calls the service on a bad input", func() connectorsdk.Connector { return &echo{skipValidation: true} }, "",
			[]string{"read echo with an invalid input is invalid_input"}},
		{"check ignores the service", func() connectorsdk.Connector { return &echo{checkSucceeds: true} }, "",
			[]string{"check reports unauthorized when the service rejects the credential"}},
		{"an output that doesn't fit", func() connectorsdk.Connector { return &echo{badOutput: true} }, "",
			[]string{"read echo's output fits its output schema", "read echo with an invalid input is invalid_input"}},
		{"prints to stdout", func() connectorsdk.Connector { return &echo{} }, "starting up\n",
			[]string{"stdout carries only JSON-RPC responses that fit the contract"}},
		{"answers a request nobody sent", func() connectorsdk.Connector { return &echo{} }, `{"jsonrpc": "2.0", "id": 999, "result": {}}` + "\n",
			[]string{"stdout carries only JSON-RPC responses that fit the contract"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := failed(run(t, tc.conn, "", tc.noise))
			slices.Sort(got)
			slices.Sort(tc.want)
			if !slices.Equal(got, tc.want) {
				t.Errorf("failed %v, want %v", got, tc.want)
			}
		})
	}
}

// TestRequiredConfig says which setting is missing.
func TestRequiredConfig(t *testing.T) {
	jira := func() connectorsdk.Connector { c, _ := builtin.New("jira"); return c }
	for _, r := range run(t, jira, "", "") {
		if strings.HasPrefix(r.Name, "initialize") && r.Err != nil {
			if !strings.Contains(r.Err.Error(), "base_url") {
				t.Errorf("initialize: %v, want it to name base_url", r.Err)
			}
			return
		}
	}
	t.Error("initialize passed without jira's base_url")
}

// TestSuiteAcceptsNoAuth: a connector with no auth needs no login. The
// suite starts it without a credential and skips the login check.
func TestSuiteAcceptsNoAuth(t *testing.T) {
	res := run(t, func() connectorsdk.Connector { return &echo{noAuth: true, checkSucceeds: true} }, "", "")
	if got := failed(res); len(got) > 0 {
		t.Fatalf("a connector with no auth failed %v", got)
	}
	i := slices.IndexFunc(res, func(r conformance.Result) bool {
		return r.Name == "check reports unauthorized when the service rejects the credential"
	})
	if i < 0 || res[i].Skipped == "" {
		t.Errorf("the login check isn't skipped: %+v", res)
	}
}

// TestSuiteAcceptsConnectorWithoutEvents: a connector with only reads has
// no events and no poll capability. It passes, and the suite checks that
// it refuses to poll.
func TestSuiteAcceptsConnectorWithoutEvents(t *testing.T) {
	c := &echo{}
	if m := c.Manifest(); len(m.Events) > 0 || len(m.Actions) > 0 || slices.Contains(m.Capabilities, "poll") {
		t.Fatalf("echo isn't a connector with only reads: %+v", m)
	}
	res := run(t, func() connectorsdk.Connector { return c }, "", "")
	if got := failed(res); len(got) > 0 {
		t.Fatalf("a connector with only reads failed %v", got)
	}
	const refuses = "poll without the poll capability is unsupported"
	if !slices.ContainsFunc(res, func(r conformance.Result) bool { return r.Name == refuses && r.Err == nil && r.Skipped == "" }) {
		t.Errorf("the suite didn't check %q: %+v", refuses, res)
	}
}
