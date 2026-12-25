// Package conformance is the connector conformance suite: it starts a
// connector, talks to it over stdio as Minimill would, and checks that it
// follows the contract. Messages and
// the manifest are checked against the published schemas,
// connectorsdk/schema. `minimill connector test <name>` runs it.
//
// No real service is needed. The connector runs in proxy mode, and the
// "proxy" is a fake upstream that rejects every call with a 401.
package conformance

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Yud/minimill/connectorsdk/schema"
	"github.com/Yud/minimill/internal/contracts/connector"
	"github.com/Yud/minimill/internal/contracts/proc"
	libschema "github.com/Yud/minimill/internal/lib/schema"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Options say how to run the suite.
type Options struct {
	// Start starts a fresh connector process. The suite starts two: one
	// for most checks, and one to refuse an unknown protocol version.
	Start func(ctx context.Context) (proc.Proc, error)
	// Config is the connector's settings, sent in initialize, such as
	// {"base_url": "https://acme.atlassian.net"}. Optional.
	Config json.RawMessage
	// Timeout caps each call. Default 10s.
	Timeout time.Duration
	// Upstream is the listener the fake upstream serves on, so the caller
	// knows its port, such as to let a sandboxed connector reach only it.
	// Run closes it. Optional: by default it listens on a free port on
	// 127.0.0.1.
	Upstream net.Listener
	// Described, if set, gets the manifest describe returned, when it fits
	// the schema: what the connector says it reaches and does.
	Described func(connector.Manifest)
}

// Result is one check's outcome. Err is nil when it passed; Skipped says
// why it didn't run.
type Result struct {
	Name    string
	Err     error
	Skipped string
}

// Placeholder values the suite sends. The fake upstream rejects them all.
const (
	placeholderToken = "conformance-placeholder-token"
	placeholderUser  = "you@example.com"
	protocolVersion  = 1
)

// JSON-RPC and connector error codes, as the published schema names them.
const (
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeUnauthorized   = -32001
	codeInvalidInput   = -32004
	codeUnsupported    = -32006
)

// Run runs the suite and returns each check's result, in order. An error
// means the suite itself couldn't run, such as a broken published schema.
func Run(ctx context.Context, opts Options) ([]Result, error) {
	if opts.Timeout == 0 {
		opts.Timeout = 10 * time.Second
	}
	c, err := loadContract()
	if err != nil {
		return nil, err
	}
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"message": "Bad credentials", "errors": [{"message": "unauthorized"}]}`)
	}))
	if opts.Upstream != nil {
		_ = upstream.Listener.Close()
		upstream.Listener = opts.Upstream
	}
	upstream.Start()
	defer upstream.Close()
	s := &suite{opts: opts, contract: c, upstream: upstream.URL}
	s.run(ctx)
	return s.results, nil
}

type suite struct {
	opts     Options
	contract *contract
	upstream string
	results  []Result
}

func (s *suite) pass(name string) { s.results = append(s.results, Result{Name: name}) }
func (s *suite) skip(name, why string) {
	s.results = append(s.results, Result{Name: name, Skipped: why})
}
func (s *suite) fail(name string, format string, a ...any) {
	s.results = append(s.results, Result{Name: name, Err: fmt.Errorf(format, a...)})
}

// record adds a check that passed if err is nil.
func (s *suite) record(name string, err error) {
	if err != nil {
		s.results = append(s.results, Result{Name: name, Err: err})
		return
	}
	s.pass(name)
}

func (s *suite) run(ctx context.Context) {
	cl, err := s.start(ctx)
	if err != nil {
		s.fail("start", "%v", err)
		return
	}
	defer cl.kill()

	// describe, before initialize.
	m, ok := s.describe(ctx, cl)
	if !ok {
		s.finish(ctx, cl)
		return
	}
	ops := s.compileSchemas(m)

	// Anything but describe before initialize is refused.
	resp, err := cl.call(ctx, "check", nil)
	s.record("check before initialize is invalid_request", wantError(resp, err, codeInvalidRequest))

	if !s.initialize(ctx, cl, m) {
		s.finish(ctx, cl)
		return
	}

	// check, against an upstream that rejects the credential. A connector
	// with no auth needs no login, so it has no credential to reject.
	const unauthorized = "check reports unauthorized when the service rejects the credential"
	if len(m.Auth) == 0 {
		s.skip(unauthorized, "its manifest has no auth: it needs no login")
	} else {
		resp, err = cl.call(ctx, "check", nil)
		if err == nil && resp.Error == nil {
			if verr := s.contract.result("check", resp.Result); verr != nil {
				s.fail("check fits the schema", "%v", verr)
			}
		}
		s.record(unauthorized, wantError(resp, err, codeUnauthorized))
	}

	resp, err = cl.call(ctx, "conformance.no_such_method", nil)
	s.record("an unknown method is method_not_found", wantError(resp, err, codeMethodNotFound))

	s.operations(ctx, cl, "read", m.Reads, ops)
	s.operations(ctx, cl, "act", m.Actions, ops)
	s.poll(ctx, cl, m)
	s.finish(ctx, cl)

	s.unknownProtocol(ctx)
}

// start starts a connector and reads its stdout.
func (s *suite) start(ctx context.Context) (*client, error) {
	p, err := s.opts.Start(ctx)
	if err != nil {
		return nil, err
	}
	return newClient(p, s.opts.Timeout), nil
}

func (s *suite) describe(ctx context.Context, cl *client) (connector.Manifest, bool) {
	const name = "describe returns a manifest that fits the schema"
	var m connector.Manifest
	resp, err := cl.call(ctx, "describe", nil)
	if err == nil && resp.Error != nil {
		err = fmt.Errorf("error %d: %s", resp.Error.Code, resp.Error.Message)
	}
	if err == nil {
		err = s.contract.result("describe", resp.Result)
	}
	if err == nil {
		err = json.Unmarshal(resp.Result, &m)
	}
	if err != nil {
		s.fail(name, "%v", err)
		return m, false
	}
	s.pass(name)
	if s.opts.Described != nil {
		s.opts.Described(m)
	}
	return m, true
}

// compileSchemas compiles each schema in the manifest, and returns the
// operations' by "<kind>:<name>:<input|output>".
func (s *suite) compileSchemas(m connector.Manifest) map[string]*jsonschema.Schema {
	out := map[string]*jsonschema.Schema{}
	var errs []error
	add := func(key string, raw json.RawMessage) {
		if len(raw) == 0 {
			return
		}
		sch, err := libschema.Compile(key, raw)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %v", key, err))
			return
		}
		out[key] = sch
	}
	for _, kind := range []struct {
		name string
		ops  map[string]connector.Operation
	}{{"read", m.Reads}, {"act", m.Actions}, {"query", m.Queries}} {
		for _, n := range sortedKeys(kind.ops) {
			add(kind.name+":"+n+":input", kind.ops[n].InputSchema)
			add(kind.name+":"+n+":output", kind.ops[n].OutputSchema)
		}
	}
	for _, n := range sortedKeys(m.Events) {
		add("event:"+n+":payload", m.Events[n].PayloadSchema)
	}
	s.record("the manifest's schemas compile", errors.Join(errs...))
	return out
}

// initParams are initialize's params. A connector with no auth gets no
// credential, as the host starts it.
func (s *suite) initParams(m connector.Manifest, protocol int) map[string]any {
	p := map[string]any{"protocol": protocol, "proxy_base_url": s.upstream}
	if len(m.Auth) > 0 {
		kind := m.Auth[0]
		cred := map[string]any{"kind": kind, "token": placeholderToken}
		if kind == connector.CredentialBasic {
			cred["username"] = placeholderUser
		}
		p["credential"] = cred
	}
	if len(s.opts.Config) > 0 {
		p["config"] = s.opts.Config
	}
	return p
}

func (s *suite) initialize(ctx context.Context, cl *client, m connector.Manifest) bool {
	const name = "initialize, in proxy mode, returns ok"
	resp, err := cl.call(ctx, "initialize", s.initParams(m, protocolVersion))
	if err == nil && resp.Error != nil {
		err = fmt.Errorf("error %d: %s", resp.Error.Code, resp.Error.Message)
		if resp.Error.Code == codeUnsupported {
			err = fmt.Errorf("%w (the suite runs every connector in proxy mode, against a fake upstream)", err)
		}
		if missing := missingConfig(m, s.opts.Config); len(missing) > 0 {
			err = fmt.Errorf("%w (required config %s: pass it with --config)", err, strings.Join(missing, ", "))
		}
	}
	if err == nil {
		err = s.contract.result("initialize", resp.Result)
	}
	s.record(name, err)
	return err == nil
}

// missingConfig lists the required config fields cfg doesn't set.
func missingConfig(m connector.Manifest, cfg json.RawMessage) []string {
	var set map[string]any
	_ = json.Unmarshal(cfg, &set)
	var out []string
	for _, f := range m.Display.Config {
		if _, ok := set[f.Key]; f.Required && !ok {
			out = append(out, f.Key)
		}
	}
	return out
}

// operations checks each read or action: an invalid input is
// invalid_input, and an unknown name is unsupported.
func (s *suite) operations(ctx context.Context, cl *client, method string, ops map[string]connector.Operation, schemas map[string]*jsonschema.Schema) {
	params := func(name string, input any) map[string]any {
		p := map[string]any{"name": name, "input": input}
		if method == "act" {
			p["idempotency_key"] = "conformance-" + name
		}
		return p
	}
	for _, n := range sortedKeys(ops) {
		check := fmt.Sprintf("%s %s with an invalid input is invalid_input", method, n)
		in := schemas[method+":"+n+":input"]
		if in == nil {
			s.skip(check, "it has no input schema, or one that doesn't compile")
			continue
		}
		bad, ok := invalidInput(in)
		if !ok {
			s.skip(check, "its input schema accepts anything the suite tried")
			continue
		}
		resp, err := cl.call(ctx, method, params(n, bad))
		if err == nil && resp.Error == nil {
			if out := schemas[method+":"+n+":output"]; out != nil {
				if verr := libschema.Validate(out, resp.Result); verr != nil {
					s.fail(fmt.Sprintf("%s %s's output fits its output schema", method, n), "%v", verr)
				}
			}
		}
		if err := wantError(resp, err, codeInvalidInput); err != nil {
			s.fail(check, "input %s: %v", mustJSON(bad), err)
		} else {
			s.pass(check)
		}
	}
	resp, err := cl.call(ctx, method, params("conformance.no_such_operation", map[string]any{}))
	s.record(fmt.Sprintf("%s of an unknown name is unsupported", method), wantError(resp, err, codeUnsupported))
}

// invalidInput returns a value the schema rejects.
func invalidInput(s *jsonschema.Schema) (any, bool) {
	for _, v := range []any{map[string]any{}, "conformance", []any{}, 0, nil, map[string]any{"conformance_unknown_field": true}} {
		if libschema.Validate(s, mustJSON(v)) != nil {
			return v, true
		}
	}
	return nil, false
}

// poll checks a poll with no watches, or that a connector without the
// poll capability refuses to poll.
func (s *suite) poll(ctx context.Context, cl *client, m connector.Manifest) {
	if !slices.Contains(m.Capabilities, "poll") {
		resp, err := cl.call(ctx, "poll", map[string]any{"watches": []any{}})
		s.record("poll without the poll capability is unsupported", wantError(resp, err, codeUnsupported))
		return
	}
	const name = "poll with no watches returns a result that fits the schema"
	resp, err := cl.call(ctx, "poll", map[string]any{"watches": []any{}})
	if err == nil && resp.Error != nil {
		err = fmt.Errorf("error %d: %s", resp.Error.Code, resp.Error.Message)
	}
	if err == nil {
		err = s.contract.result("poll", resp.Result)
	}
	s.record(name, err)
}

// finish calls shutdown, waits for the process to exit, then checks that
// all it wrote to stdout was JSON-RPC.
func (s *suite) finish(ctx context.Context, cl *client) {
	resp, err := cl.call(ctx, "shutdown", nil)
	if err == nil && resp.Error != nil {
		err = fmt.Errorf("error %d: %s", resp.Error.Code, resp.Error.Message)
	}
	if err == nil {
		err = s.contract.result("shutdown", resp.Result)
	}
	s.record("shutdown returns ok", err)
	if err == nil {
		s.record("the connector exits after shutdown", cl.waitExit(s.opts.Timeout))
	}
	cl.kill()
	s.record("stdout carries only JSON-RPC responses that fit the contract", errors.Join(cl.violations()...))
}

// unknownProtocol checks, on a fresh process, that initialize refuses a
// protocol version the connector doesn't speak.
func (s *suite) unknownProtocol(ctx context.Context) {
	const name = "initialize with an unknown protocol version is unsupported"
	cl, err := s.start(ctx)
	if err != nil {
		s.fail(name, "%v", err)
		return
	}
	defer cl.kill()
	resp, err := cl.call(ctx, "describe", nil)
	var m connector.Manifest
	if err == nil && resp.Error == nil {
		_ = json.Unmarshal(resp.Result, &m)
	}
	resp, err = cl.call(ctx, "initialize", s.initParams(m, 999))
	s.record(name, wantError(resp, err, codeUnsupported))
}

// wantError checks that a call failed with the code.
func wantError(resp *response, err error, code int) error {
	if err != nil {
		return err
	}
	if resp.Error == nil {
		return fmt.Errorf("got a result, %s; want error %s (%d)", trim(resp.Result), codeName(code), code)
	}
	if resp.Error.Code != code {
		return fmt.Errorf("got error %s (%d) %q; want %s (%d)", codeName(resp.Error.Code), resp.Error.Code, resp.Error.Message, codeName(code), code)
	}
	return nil
}

func codeName(code int) string {
	for name, c := range errorCodes {
		if c == code {
			return name
		}
	}
	return "unknown"
}

func trim(raw json.RawMessage) string {
	if len(raw) > 200 {
		return string(raw[:200]) + "…"
	}
	return string(raw)
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// contract is the published schemas, compiled.
type contract struct {
	results map[string]*jsonschema.Schema // by method
}

// errorCodes are the error codes the published protocol defines, by name.
// loadContract fills it.
var errorCodes = map[string]int{}

var loadOnce = sync.OnceValues(func() (*contract, error) {
	const base = "https://minimill.invalid/connectorsdk/"
	comp := jsonschema.NewCompiler()
	var proto struct {
		Methods []struct {
			Name string `json:"name"`
		} `json:"methods"`
		Components struct {
			Errors map[string]struct {
				Code int `json:"code"`
			} `json:"errors"`
		} `json:"components"`
	}
	for _, name := range []string{schema.Manifest, schema.Protocol} {
		raw, err := fs.ReadFile(schema.FS(), name)
		if err != nil {
			return nil, err
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("%s: %v", name, err)
		}
		if err := comp.AddResource(base+name, doc); err != nil {
			return nil, err
		}
		if name == schema.Protocol {
			if err := json.Unmarshal(raw, &proto); err != nil {
				return nil, fmt.Errorf("%s: %v", name, err)
			}
		}
	}
	c := &contract{results: map[string]*jsonschema.Schema{}}
	for i, m := range proto.Methods {
		s, err := comp.Compile(fmt.Sprintf("%s%s#/methods/%d/result/schema", base, schema.Protocol, i))
		if err != nil {
			return nil, fmt.Errorf("%s result: %v", m.Name, err)
		}
		c.results[m.Name] = s
	}
	for name, e := range proto.Components.Errors {
		errorCodes[name] = e.Code
	}
	return c, nil
})

func loadContract() (*contract, error) { return loadOnce() }

// result checks a method's result against the published schema.
func (c *contract) result(method string, raw json.RawMessage) error {
	s, ok := c.results[method]
	if !ok {
		return fmt.Errorf("the protocol has no method %s", method)
	}
	if err := libschema.Validate(s, raw); err != nil {
		return fmt.Errorf("the %s result doesn't fit the schema: %v", method, err)
	}
	return nil
}

// response is a JSON-RPC response.
type response struct {
	ID     int64           `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	} `json:"error"`
}

// client talks to one connector process. It reads every line the
// connector writes to stdout, and keeps what isn't a valid response.
type client struct {
	p       proc.Proc
	timeout time.Duration

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan *response
	bad     []string
	eof     chan struct{}
}

func newClient(p proc.Proc, timeout time.Duration) *client {
	c := &client{p: p, timeout: timeout, pending: map[int64]chan *response{}, eof: make(chan struct{})}
	go c.read()
	return c
}

func (c *client) read() {
	defer close(c.eof)
	br := bufio.NewReader(c.p.Stdout())
	for {
		line, err := br.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			c.line(line)
		}
		if err != nil {
			return
		}
	}
}

// line takes one line of stdout.
func (c *client) line(line []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	bad := func(why string) { c.bad = append(c.bad, fmt.Sprintf("%s: %s", why, trim(bytes.TrimSpace(line)))) }
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(line, &fields); err != nil {
		bad("not a JSON object")
		return
	}
	if string(fields["jsonrpc"]) != `"2.0"` {
		bad(`no "jsonrpc": "2.0"`)
		return
	}
	_, hasResult := fields["result"]
	_, hasError := fields["error"]
	if hasResult == hasError {
		bad("a response has exactly one of result and error")
		return
	}
	var r response
	if err := json.Unmarshal(line, &r); err != nil {
		bad(err.Error())
		return
	}
	ch, ok := c.pending[r.ID]
	if !ok {
		bad("a response to no request the suite sent")
		return
	}
	delete(c.pending, r.ID)
	if r.Error != nil && codeName(r.Error.Code) == "unknown" {
		bad(fmt.Sprintf("error code %d isn't one of the protocol's", r.Error.Code))
	}
	ch <- &r
}

// call sends a request and waits for its response.
func (c *client) call(ctx context.Context, method string, params any) (*response, error) {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan *response, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	if params == nil {
		params = map[string]any{}
	}
	req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}
	b := append(mustJSON(req), '\n')
	if _, err := c.p.Stdin().Write(b); err != nil {
		return nil, fmt.Errorf("%s: writing the request: %v", method, err)
	}
	t := time.NewTimer(c.timeout)
	defer t.Stop()
	select {
	case r := <-ch:
		return r, nil
	case <-c.eof:
		select {
		case r := <-ch:
			return r, nil
		default:
		}
		return nil, fmt.Errorf("%s: the connector closed stdout without answering", method)
	case <-t.C:
		return nil, fmt.Errorf("%s: no answer within %s", method, c.timeout)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// waitExit waits for the process to exit. It leaves stdin open: the
// connector must exit because of shutdown, not because stdin closed.
func (c *client) waitExit(timeout time.Duration) error {
	done := make(chan struct{})
	go func() { _ = c.p.Wait(); close(done) }()
	select {
	case <-done:
		<-c.eof
		return nil
	case <-time.After(timeout):
		return fmt.Errorf("still running %s after shutdown", timeout)
	}
}

func (c *client) kill() { _ = c.p.Kill() }

// violations are the lines on stdout that weren't valid responses.
func (c *client) violations() []error {
	select {
	case <-c.eof:
	case <-time.After(time.Second):
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []error
	for _, b := range c.bad {
		out = append(out, errors.New(b))
	}
	return out
}
