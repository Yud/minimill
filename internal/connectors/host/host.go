// Package host runs connector processes and speaks the connector protocol to
// them. It implements contracts/connector.Connectors.
//
// One process runs per scope and connector, so two folder configs' credentials
// never share a process. The host resolves credentials through
// contracts/secrets and passes them over stdin; a connector never sees a
// reference. In proxy mode (the manifest's auth_mode, a custom connector
// that doesn't say, or strict mode) it passes a placeholder instead, and a
// proxy holds the real token. In strict
// mode the process also runs in the sandbox, and may connect only to its
// proxy.
package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Yud/minimill/internal/connectors/protocol"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/connector"
	"github.com/Yud/minimill/internal/contracts/proc"
	"github.com/Yud/minimill/internal/contracts/sandbox"
	"github.com/Yud/minimill/internal/contracts/secrets"
	"github.com/Yud/minimill/internal/lib/jsonrpc"
)

// Binding says how to run one connector for one scope.
type Binding struct {
	Launch base.ProcSpec
	// Config is the connector's settings from the folder config.
	Config json.RawMessage
	// Credential is nil when the scope has none configured for it.
	Credential *CredentialSpec
	// Strict is the project's strict mode: the connector runs in proxy
	// mode even if its manifest says direct, and in the sandbox with
	// network access only to its proxy.
	Strict bool
	// Custom is a connector loaded from a folder, not built in: it runs in
	// proxy mode unless its manifest says auth_mode: direct.
	Custom bool
}

// CredentialSpec is a credential as a folder config configures it: a
// reference, never a value.
type CredentialSpec struct {
	Kind     connector.CredentialKind
	Username string
	Ref      secrets.Ref
}

// Bindings tells the host which connectors exist and how each scope uses
// them. The composition root builds it from the registry.
type Bindings interface {
	// Launch returns how to start the named connector only to read its
	// manifest, when no config sets it up for the scope: with no scope, a
	// built-in or global one, never a project's; with a project's scope,
	// its own, else the global one. custom says it's loaded from a folder.
	Launch(scope base.Scope, name string) (spec base.ProcSpec, custom bool, err error)
	// Binding returns how to run the named connector for a scope. When no
	// config sets it up there, the error is a *NotConfiguredError.
	Binding(scope base.Scope, name string) (Binding, error)
}

// NotConfiguredError says no config for a scope sets a connector up. Its
// manifest can still be read, from Launch.
type NotConfiguredError struct {
	Scope base.Scope
	Name  string
}

func (e *NotConfiguredError) Error() string {
	return "no config in " + string(e.Scope) + " configures connector " + e.Name
}

// Options configure a Host.
type Options struct {
	Supervisor proc.Supervisor
	Secrets    secrets.Resolver
	// Proxies run the proxy for connectors in proxy mode. Without it,
	// they can't start.
	Proxies secrets.Proxies
	// Sandbox runs connectors in strict mode. Without it (Linux, for
	// now) they run outside the sandbox, in proxy mode.
	Sandbox  sandbox.Sandbox
	Bindings Bindings
	Logger   *slog.Logger
	// CallTimeout applies to calls whose context has no deadline.
	// Default: one minute.
	CallTimeout time.Duration
	// MaxBackoff caps the wait between restarts of a failing connector.
	// Default: 30 seconds.
	MaxBackoff time.Duration
}

// Host implements connector.Connectors.
type Host struct {
	opts Options
	log  *slog.Logger

	mu        sync.Mutex
	instances map[instanceKey]*instance
	// manifests are by launch command (manifestKey), not by name: two
	// projects may have different connectors with the same name, and a
	// new version of one is a new binary.
	manifests map[string]*compiled
	closed    bool
}

var _ connector.Connectors = (*Host)(nil)

type instanceKey struct {
	scope base.Scope
	name  string
}

// instance is one connector process for one scope. Its mutex serializes
// (re)starting it; calls run concurrently once it's up.
type instance struct {
	key instanceKey

	mu       sync.Mutex
	conn     *jsonrpc.Conn
	proc     proc.Proc
	compiled *compiled
	binding  Binding
	// closeProxy stops the instance's proxy in proxy mode; else nil.
	closeProxy func() error
	// tmp is the temp folder of a sandboxed instance; else "".
	tmp string

	failures  int
	lastStart time.Time
}

func (inst *instance) manifestNow() *compiled {
	inst.mu.Lock()
	defer inst.mu.Unlock()
	return inst.compiled
}

// halt stops the instance's process and its proxy. inst.mu is held.
func (inst *instance) halt() {
	if inst.conn != nil {
		stop(inst.conn, inst.proc)
	}
	if inst.closeProxy != nil {
		_ = inst.closeProxy()
	}
	if inst.tmp != "" {
		_ = os.RemoveAll(inst.tmp)
	}
	inst.conn, inst.proc, inst.closeProxy, inst.tmp = nil, nil, nil, ""
}

// New returns a Host.
func New(opts Options) *Host {
	if opts.CallTimeout == 0 {
		opts.CallTimeout = time.Minute
	}
	if opts.MaxBackoff == 0 {
		opts.MaxBackoff = 30 * time.Second
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	return &Host{
		opts:      opts,
		log:       log.With("module", "connectors"),
		instances: map[instanceKey]*instance{},
		manifests: map[string]*compiled{},
	}
}

// Manifest returns the manifest of the connector a scope runs under a
// name. With no scope, it's a built-in or global connector.
func (h *Host) Manifest(ctx context.Context, scope base.Scope, name string) (connector.Manifest, error) {
	c, err := h.manifest(ctx, scope, name)
	if err != nil {
		return connector.Manifest{}, err
	}
	return c.manifest, nil
}

func (h *Host) manifest(ctx context.Context, scope base.Scope, name string) (*compiled, error) {
	// describeOnly: no config sets the connector up for the scope, such
	// as a project's own connector before you set it up, so it runs only
	// to describe itself.
	var b Binding
	describeOnly := scope == ""
	if !describeOnly {
		var err error
		b, err = h.opts.Bindings.Binding(scope, name)
		var nc *NotConfiguredError
		if errors.As(err, &nc) {
			describeOnly = true
		} else if err != nil {
			return nil, err
		}
	}
	if describeOnly {
		spec, custom, err := h.opts.Bindings.Launch(scope, name)
		if err != nil {
			return nil, err
		}
		b = Binding{Launch: spec, Custom: custom}
	}
	spec := b.Launch
	if spec.Name == "" {
		spec.Name = "connector:" + name
	}
	h.mu.Lock()
	c, ok := h.manifests[manifestKey(spec)]
	h.mu.Unlock()
	if ok {
		return c, nil
	}
	ctx, cancel := h.withTimeout(ctx)
	defer cancel()
	if b.Custom && (b.Strict || describeOnly) {
		// A custom connector is code from a folder. In strict mode, or
		// when no project's setting applies, it runs only in the
		// sandbox, with no network, even to describe itself.
		if err := h.sandboxed(name, b); err != nil {
			return nil, err
		}
		tmp, err := os.MkdirTemp("", "minimill-connector-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(tmp)
		return h.isolatedManifest(ctx, name, spec, tmp)
	}
	p, err := h.opts.Supervisor.Start(ctx, spec)
	if err != nil {
		return nil, connector.Errorf(connector.ErrUnavailable, "starting connector %s: %v", name, err)
	}
	conn := jsonrpc.NewConn(p.Stdout(), p.Stdin(), nil)
	defer stop(conn, p)
	return h.describe(ctx, conn, name, spec)
}

// sandboxed fails a custom connector that must run in the sandbox when
// there is none: it never runs outside it instead.
func (h *Host) sandboxed(name string, b Binding) error {
	if b.Custom && h.opts.Sandbox == nil {
		return connector.Errorf(connector.ErrUnavailable, "custom connector %s must run in the sandbox, and there is none here", name)
	}
	return nil
}

// manifestKey is the launch command a manifest was read from.
func manifestKey(spec base.ProcSpec) string {
	return strings.Join(append([]string{spec.Path}, spec.Args...), "\x00")
}

// describe reads and checks the manifest of the connector spec started.
func (h *Host) describe(ctx context.Context, conn *jsonrpc.Conn, name string, spec base.ProcSpec) (*compiled, error) {
	var m connector.Manifest
	if err := conn.Call(ctx, protocol.MethodDescribe, struct{}{}, &m); err != nil {
		return nil, protocol.FromRPC(err)
	}
	if m.Name != name {
		return nil, connector.Errorf(connector.ErrProtocol, "connector %s describes itself as %q", name, m.Name)
	}
	c, err := compileManifest(m)
	if err != nil {
		return nil, connector.Errorf(connector.ErrProtocol, "%v", err)
	}
	h.mu.Lock()
	h.manifests[manifestKey(spec)] = c
	h.mu.Unlock()
	return c, nil
}

// Check reports whether the scope's connector can authenticate and reach
// its service, and the account it logs in as.
func (h *Host) Check(ctx context.Context, scope base.Scope, name string) (connector.CheckResult, error) {
	var res connector.CheckResult
	raw, err := h.call(ctx, scope, name, protocol.MethodCheck, struct{}{})
	if err != nil {
		return res, err
	}
	// A connector that predates the account answers {}, or nothing.
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &res); err != nil {
			return res, fmt.Errorf("%s: check: %w", name, err)
		}
	}
	return res, nil
}

// Read calls a read operation.
func (h *Host) Read(ctx context.Context, scope base.Scope, name, read string, input json.RawMessage) (json.RawMessage, error) {
	return h.operation(ctx, scope, name, "read", read, input, func(c *compiled) (bool, any) {
		_, ok := c.manifest.Reads[read]
		return ok, protocol.ReadParams{Name: read, Input: orEmpty(input)}
	})
}

// Act calls an action. key makes it idempotent.
func (h *Host) Act(ctx context.Context, scope base.Scope, name, action string, input json.RawMessage, key string) (json.RawMessage, error) {
	if key == "" {
		return nil, connector.Errorf(connector.ErrInvalidInput, "act %s.%s: an idempotency key is required", name, action)
	}
	return h.operation(ctx, scope, name, "action", action, input, func(c *compiled) (bool, any) {
		_, ok := c.manifest.Actions[action]
		return ok, protocol.ActParams{Name: action, Input: orEmpty(input), IdempotencyKey: key}
	})
}

// Poll asks the connector for events after cursor.
func (h *Host) Poll(ctx context.Context, scope base.Scope, name string, watches []connector.Watch, cursor connector.Cursor) (connector.PollResult, error) {
	inst, err := h.ready(ctx, scope, name)
	if err != nil {
		return connector.PollResult{}, err
	}
	if !inst.manifestNow().has("poll") {
		return connector.PollResult{}, connector.Errorf(connector.ErrUnsupported, "connector %s doesn't declare the poll capability", name)
	}
	raw, err := h.call(ctx, scope, name, protocol.MethodPoll, protocol.PollParams{Watches: watches, Cursor: json.RawMessage(cursor)})
	if err != nil {
		return connector.PollResult{}, err
	}
	var r protocol.PollResult
	if err := json.Unmarshal(raw, &r); err != nil {
		return connector.PollResult{}, connector.Errorf(connector.ErrProtocol, "connector %s: decoding poll result: %v", name, err)
	}
	out := connector.PollResult{
		Cursor:     connector.Cursor(r.Cursor),
		RetryAfter: time.Duration(r.RetryAfterSeconds * float64(time.Second)),
	}
	// An event of a type implementing an interface must fit the
	// interface's payload schema: triggers on the interface event rely
	// on its fields. One that doesn't is a contract violation, and is
	// dropped.
	c := inst.manifestNow()
	for _, e := range r.Events {
		if err := c.validate(schemaKey("event", e.Type, "payload"), orEmpty(e.Payload)); err != nil {
			msg := fmt.Sprintf("event %s (%s): %v", e.ID, e.Type, err)
			h.log.Warn("connector event dropped: its payload doesn't fit its schema", "connector", name, "scope", scope, "err", msg)
			out.Rejected = append(out.Rejected, msg)
			continue
		}
		out.Events = append(out.Events, e)
	}
	return out, nil
}

func (h *Host) operation(ctx context.Context, scope base.Scope, name, kind, op string, input json.RawMessage,
	params func(*compiled) (bool, any)) (json.RawMessage, error) {
	inst, err := h.ready(ctx, scope, name)
	if err != nil {
		return nil, err
	}
	c := inst.manifestNow()
	ok, p := params(c)
	if !ok {
		return nil, connector.Errorf(connector.ErrUnsupported, "connector %s has no %s %q", name, kind, op)
	}
	if err := c.validate(schemaKey(kind, op, "input"), orEmpty(input)); err != nil {
		return nil, connector.Errorf(connector.ErrInvalidInput, "%s %s.%s: %v", kind, name, op, err)
	}
	out, err := h.call(ctx, scope, name, methodFor(kind), p)
	if err != nil {
		return nil, err
	}
	if err := c.validate(schemaKey(kind, op, "output"), out); err != nil {
		return nil, connector.Errorf(connector.ErrProtocol, "%s %s.%s returned output that doesn't match its schema: %v", kind, name, op, err)
	}
	return out, nil
}

func methodFor(kind string) string {
	if kind == "action" {
		return protocol.MethodAct
	}
	return protocol.MethodRead
}

func orEmpty(input json.RawMessage) json.RawMessage {
	if len(input) == 0 {
		return json.RawMessage(`{}`)
	}
	return input
}

// call sends a request to a running instance, re-resolving the credential
// and retrying once if the connector reports it unauthorized.
func (h *Host) call(ctx context.Context, scope base.Scope, name, method string, params any) (json.RawMessage, error) {
	ctx, cancel := h.withTimeout(ctx)
	defer cancel()

	for attempt := 0; ; attempt++ {
		inst, err := h.ready(ctx, scope, name)
		if err != nil {
			return nil, err
		}
		inst.mu.Lock()
		conn := inst.conn
		inst.mu.Unlock()

		var out json.RawMessage
		err = conn.Call(ctx, method, params, &out)
		if err == nil {
			inst.mu.Lock()
			inst.failures = 0
			inst.mu.Unlock()
			return out, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		cerr := protocol.FromRPC(err)
		if cerr.Kind == connector.ErrUnauthorized && attempt == 0 && h.reauth(ctx, inst) {
			continue
		}
		if cerr.Kind == connector.ErrUnavailable && errors.Is(err, jsonrpc.ErrClosed) && attempt == 0 && method != protocol.MethodAct {
			// The process died. Reads and checks are safe to retry once on
			// a fresh process; acts are left to the caller, which knows
			// the idempotency key.
			continue
		}
		return nil, cerr
	}
}

// reauth re-resolves the instance's credential and sends it with
// auth.update. It reports whether a fresh credential was delivered. In
// proxy mode it does nothing: the proxy already re-resolved the secret and
// retried.
func (h *Host) reauth(ctx context.Context, inst *instance) bool {
	inst.mu.Lock()
	defer inst.mu.Unlock()
	if inst.binding.Credential == nil || inst.conn == nil || inst.closeProxy != nil {
		return false
	}
	cred, err := h.resolve(ctx, inst.key.scope, inst.binding.Credential)
	if err != nil {
		h.log.Warn("re-resolving credential failed", "scope", inst.key.scope, "connector", inst.key.name, "err", err)
		return false
	}
	if err := inst.conn.Call(ctx, protocol.MethodAuthUpdate, protocol.AuthUpdateParams{Credential: *cred}, nil); err != nil {
		h.log.Warn("auth.update failed", "scope", inst.key.scope, "connector", inst.key.name, "err", err)
		return false
	}
	return true
}

// ready returns a running, initialized instance, starting it if needed.
func (h *Host) ready(ctx context.Context, scope base.Scope, name string) (*instance, error) {
	key := instanceKey{scope, name}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil, connector.Errorf(connector.ErrUnavailable, "connector host is shut down")
	}
	inst, ok := h.instances[key]
	if !ok {
		inst = &instance{key: key}
		h.instances[key] = inst
	}
	h.mu.Unlock()

	inst.mu.Lock()
	defer inst.mu.Unlock()
	if inst.conn != nil {
		select {
		case <-inst.conn.Done():
			h.log.Warn("connector process exited", "scope", scope, "connector", name, "err", inst.conn.Err())
			inst.halt()
			inst.failures++
		default:
			// Settings changed since it started (a new token or base
			// URL): start it again with the new ones.
			if b, err := h.opts.Bindings.Binding(scope, name); err != nil || reflect.DeepEqual(b, inst.binding) {
				return inst, nil
			}
			h.log.Info("connector settings changed; restarting it", "scope", scope, "connector", name)
			inst.halt()
		}
	}
	if err := h.waitBackoff(ctx, inst); err != nil {
		return nil, err
	}
	if err := h.start(ctx, inst); err != nil {
		inst.failures++
		return nil, err
	}
	return inst, nil
}

func (h *Host) waitBackoff(ctx context.Context, inst *instance) error {
	if inst.failures == 0 {
		return nil
	}
	backoff := time.Second << min(inst.failures-1, 10)
	backoff = min(backoff, h.opts.MaxBackoff)
	wait := backoff - time.Since(inst.lastStart)
	if wait <= 0 {
		return nil
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return connector.Errorf(connector.ErrUnavailable, "connector %s is restarting after failures", inst.key.name)
	case <-t.C:
		return nil
	}
}

// start launches the process, reads and validates its manifest, and
// initializes it with the scope's settings and credential. inst.mu is held.
func (h *Host) start(ctx context.Context, inst *instance) error {
	scope, name := inst.key.scope, inst.key.name
	b, err := h.opts.Bindings.Binding(scope, name)
	if err != nil {
		return err
	}
	inst.lastStart = time.Now()
	if b.Strict {
		if err := h.sandboxed(name, b); err != nil {
			return err
		}
	}
	spec := b.Launch
	if spec.Name == "" {
		spec.Name = fmt.Sprintf("connector:%s/%s", scope, name)
	}
	sctx, cancel := h.withTimeout(ctx)
	defer cancel()

	var (
		closeProxy func() error
		px         secrets.Proxy
		tmp        string
	)
	cleanup := func() {
		if closeProxy != nil {
			_ = closeProxy()
		}
		if tmp != "" {
			_ = os.RemoveAll(tmp)
		}
	}
	if b.Strict && h.opts.Sandbox != nil {
		// The sandbox lets the process connect only to its proxy, so the
		// proxy starts first.
		if tmp, err = os.MkdirTemp("", "minimill-connector-"); err != nil {
			return err
		}
		var ports []int
		if b.Credential != nil {
			c, err := h.isolatedManifest(sctx, name, spec, tmp)
			if err == nil {
				err = checkKind(scope, c, b)
			}
			if err == nil {
				px, err = h.startProxy(sctx, scope, c, b)
			}
			if err != nil {
				cleanup()
				return err
			}
			closeProxy = px.Close
			port, err := proxyPort(px.BaseURL)
			if err != nil {
				cleanup()
				return err
			}
			ports = []int{port}
		}
		if spec, err = h.isolate(spec, tmp, ports); err != nil {
			cleanup()
			return err
		}
	}

	p, err := h.opts.Supervisor.Start(ctx, spec)
	if err != nil {
		cleanup()
		return connector.Errorf(connector.ErrUnavailable, "starting connector %s for %s: %v", name, scope, err)
	}
	conn := jsonrpc.NewConn(p.Stdout(), p.Stdin(), nil)
	go func() { _ = p.Wait(); conn.Close() }()
	go func() { <-conn.Done(); _ = p.Kill() }()

	fail := func(err error) error {
		stop(conn, p)
		cleanup()
		return err
	}

	c, err := h.describe(sctx, conn, name, b.Launch)
	if err != nil {
		return fail(err)
	}

	params := protocol.InitializeParams{Protocol: connector.ProtocolVersion, Config: b.Config}
	switch {
	case b.Credential != nil:
		if err := checkKind(scope, c, b); err != nil {
			return fail(err)
		}
		if b.Strict || c.manifest.AuthMode == "proxy" || (b.Custom && c.manifest.AuthMode == "") {
			// Proxy mode: the connector gets a placeholder and the
			// proxy's URL; the proxy holds the real token.
			if closeProxy == nil {
				if px, err = h.startProxy(sctx, scope, c, b); err != nil {
					return fail(err)
				}
				closeProxy = px.Close
			}
			params.Credential = &protocol.Credential{Kind: b.Credential.Kind, Username: b.Credential.Username, Token: px.Placeholder}
			params.ProxyBaseURL = px.BaseURL
			break
		}
		cred, err := h.resolve(sctx, scope, b.Credential)
		if err != nil {
			return fail(err)
		}
		params.Credential = cred
	case len(c.manifest.Auth) > 0:
		return fail(connector.Errorf(connector.ErrUnauthorized, "scope %s has no credential configured for %s", scope, name))
	}
	if err := conn.Call(sctx, protocol.MethodInitialize, params, nil); err != nil {
		return fail(protocol.FromRPC(err))
	}

	inst.conn, inst.proc, inst.compiled, inst.binding, inst.closeProxy, inst.tmp = conn, p, c, b, closeProxy, tmp
	h.log.Info("connector started", "scope", scope, "connector", name, "version", c.manifest.Version, "proxy", closeProxy != nil, "sandbox", tmp != "")
	return nil
}

func checkKind(scope base.Scope, c *compiled, b Binding) error {
	if !c.accepts(b.Credential.Kind) {
		return connector.Errorf(connector.ErrInvalidInput,
			"scope %s configures a %q credential for %s, which accepts %v", scope, b.Credential.Kind, c.manifest.Name, c.manifest.Auth)
	}
	return nil
}

// isolate wraps spec in the sandbox: it may write only to tmp, and connect
// only to ports on localhost.
func (h *Host) isolate(spec base.ProcSpec, tmp string, ports []int) (base.ProcSpec, error) {
	spec.Env = append(append([]string(nil), spec.Env...), "TMPDIR="+tmp)
	out, err := h.opts.Sandbox.Wrap(spec, sandbox.Policy{Write: []string{tmp}, Isolated: true, Ports: ports})
	if err != nil {
		return base.ProcSpec{}, connector.Errorf(connector.ErrUnavailable, "sandboxing connector %s: %v", spec.Name, err)
	}
	return out, nil
}

// isolatedManifest returns the connector's manifest, which a sandboxed
// connector's proxy needs before the connector starts. If it isn't known
// yet, it asks the connector, run in the sandbox with no network.
func (h *Host) isolatedManifest(ctx context.Context, name string, launch base.ProcSpec, tmp string) (*compiled, error) {
	h.mu.Lock()
	c, ok := h.manifests[manifestKey(launch)]
	h.mu.Unlock()
	if ok {
		return c, nil
	}
	spec, err := h.isolate(launch, tmp, nil)
	if err != nil {
		return nil, err
	}
	p, err := h.opts.Supervisor.Start(ctx, spec)
	if err != nil {
		return nil, connector.Errorf(connector.ErrUnavailable, "starting connector %s: %v", name, err)
	}
	conn := jsonrpc.NewConn(p.Stdout(), p.Stdin(), nil)
	defer stop(conn, p)
	return h.describe(ctx, conn, name, launch)
}

// proxyPort is the port of a proxy's base URL.
func proxyPort(baseURL string) (int, error) {
	u, err := url.Parse(baseURL)
	if err == nil {
		var port int
		if port, err = strconv.Atoi(u.Port()); err == nil {
			return port, nil
		}
	}
	return 0, connector.Errorf(connector.ErrUnavailable, "the proxy's URL %q has no port: %v", baseURL, err)
}

// startProxy starts the proxy for a connector in proxy mode, limited to
// its hosts.
func (h *Host) startProxy(ctx context.Context, scope base.Scope, c *compiled, b Binding) (secrets.Proxy, error) {
	name := c.manifest.Name
	if h.opts.Proxies == nil {
		return secrets.Proxy{}, connector.Errorf(connector.ErrUnavailable, "connector %s needs proxy mode, which this host can't run", name)
	}
	hosts := c.proxyHosts(b.Config)
	if len(hosts) == 0 {
		return secrets.Proxy{}, connector.Errorf(connector.ErrInvalidInput, "connector %s runs in proxy mode but declares no hosts", name)
	}
	px, err := h.opts.Proxies.StartProxy(ctx, scope, b.Credential.Ref, hosts)
	if err != nil {
		return secrets.Proxy{}, connector.Errorf(connector.ErrUnauthorized, "starting the proxy for %s in scope %s: %v", name, scope, err)
	}
	return px, nil
}

func (h *Host) resolve(ctx context.Context, scope base.Scope, spec *CredentialSpec) (*protocol.Credential, error) {
	s, err := h.opts.Secrets.Resolve(ctx, scope, spec.Ref)
	if err != nil {
		return nil, connector.Errorf(connector.ErrUnauthorized, "resolving credential for scope %s: %v", scope, err)
	}
	return &protocol.Credential{Kind: spec.Kind, Username: spec.Username, Token: s.Reveal()}, nil
}

func (h *Host) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, h.opts.CallTimeout)
}

// Close shuts down every connector process.
func (h *Host) Close() {
	h.mu.Lock()
	h.closed = true
	insts := make([]*instance, 0, len(h.instances))
	for _, inst := range h.instances {
		insts = append(insts, inst)
	}
	h.mu.Unlock()

	for _, inst := range insts {
		inst.mu.Lock()
		inst.halt()
		inst.mu.Unlock()
	}
}

// stop asks the connector to shut down, then kills it.
func stop(conn *jsonrpc.Conn, p proc.Proc) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = conn.Call(ctx, protocol.MethodShutdown, struct{}{}, nil)
	conn.Close()
	_ = p.Kill()
}
