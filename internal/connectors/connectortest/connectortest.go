// Package connectortest provides fakes for testing the connector host and
// connectors without real processes: an in-memory supervisor that serves Go
// connectors over pipes, a secrets resolver backed by a map, and static
// bindings.
package connectortest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/connectors/host"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/proc"
	"github.com/Yud/minimill/internal/contracts/sandbox"
	"github.com/Yud/minimill/internal/contracts/secrets"
)

// Sandbox leaves the process spec unchanged for the in-memory Supervisor.
type Sandbox struct{}

func (Sandbox) Wrap(spec base.ProcSpec, _ sandbox.Policy) (base.ProcSpec, error) {
	return spec, nil
}

func (Sandbox) Explain(string) string { return "" }

// Supervisor serves the connector named by ProcSpec.Path in-process.
type Supervisor struct {
	Connectors map[string]func() connectorsdk.Connector

	mu      sync.Mutex
	started map[string]int
	running map[string][]*Proc
}

var _ proc.Supervisor = (*Supervisor)(nil)

// Start serves a fresh instance of the connector named spec.Path.
func (s *Supervisor) Start(_ context.Context, spec base.ProcSpec) (proc.Proc, error) {
	f, ok := s.Connectors[spec.Path]
	if !ok {
		return nil, fmt.Errorf("connectortest: no connector %q", spec.Path)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	p := &Proc{stdin: inW, stdout: outR, inR: inR, outW: outW, done: make(chan struct{})}
	go func() {
		_ = connectorsdk.Serve(context.Background(), inR, outW, f())
		_ = outW.Close()
		_ = inR.Close()
		close(p.done)
	}()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started == nil {
		s.started = map[string]int{}
		s.running = map[string][]*Proc{}
	}
	s.started[spec.Path]++
	s.running[spec.Path] = append(s.running[spec.Path], p)
	return p, nil
}

// Stream isn't used by the connector host.
func (s *Supervisor) Stream(context.Context, base.ProcSpec, io.Writer) (int, error) {
	return 0, fmt.Errorf("connectortest: Stream isn't supported")
}

// Run isn't used by the connector host.
func (s *Supervisor) Run(context.Context, base.ProcSpec, []byte) (proc.Result, error) {
	return proc.Result{}, fmt.Errorf("connectortest: Run isn't supported")
}

// Started reports how many times the named connector was started.
func (s *Supervisor) Started(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.started[name]
}

// Crash kills the most recently started process of the named connector.
func (s *Supervisor) Crash(name string) {
	s.mu.Lock()
	ps := s.running[name]
	s.mu.Unlock()
	if len(ps) > 0 {
		_ = ps[len(ps)-1].Kill()
	}
}

// Proc is an in-memory process.
type Proc struct {
	stdin  *io.PipeWriter
	stdout *io.PipeReader
	inR    *io.PipeReader
	outW   *io.PipeWriter
	done   chan struct{}
}

func (p *Proc) Stdin() io.WriteCloser { return p.stdin }
func (p *Proc) Stdout() io.Reader     { return p.stdout }
func (p *Proc) Wait() error           { <-p.done; return nil }

// Kill closes the pipes, which ends the connector's Serve.
func (p *Proc) Kill() error {
	_ = p.stdin.Close()
	_ = p.inR.Close()
	_ = p.outW.Close()
	_ = p.stdout.Close()
	return nil
}

// Secrets resolves references from a map. Set changes a value, to simulate
// a rotated credential.
type Secrets struct {
	mu       sync.Mutex
	values   map[base.Scope]map[secrets.Ref]string
	resolves int
}

var _ secrets.Resolver = (*Secrets)(nil)

// Set stores a value for a scope's reference.
func (s *Secrets) Set(scope base.Scope, ref secrets.Ref, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.values == nil {
		s.values = map[base.Scope]map[secrets.Ref]string{}
	}
	if s.values[scope] == nil {
		s.values[scope] = map[secrets.Ref]string{}
	}
	s.values[scope][ref] = value
}

// Resolves reports how many times a value was resolved.
func (s *Secrets) Resolves() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.resolves
}

func (s *Secrets) Check(ctx context.Context, scope base.Scope, ref secrets.Ref) error {
	_, err := s.Resolve(ctx, scope, ref)
	return err
}

func (s *Secrets) Resolve(_ context.Context, scope base.Scope, ref secrets.Ref) (base.Secret, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.values[scope][ref]
	if !ok {
		return base.Secret{}, fmt.Errorf("no secret %s for scope %s", ref, scope)
	}
	s.resolves++
	return base.NewSecret(v), nil
}

// Bindings is a static host.Bindings. Each connector launches with
// ProcSpec.Path set to its name, which the Supervisor above understands.
type Bindings struct {
	// ByScope maps scope → connector → binding. Launch.Path defaults to
	// the connector's name.
	ByScope map[base.Scope]map[string]host.Binding
	// Unset are scopes where no config sets any connector up: Binding
	// fails with a *host.NotConfiguredError there.
	Unset map[base.Scope]bool
	// Custom are the names Launch says are loaded from a folder.
	Custom map[string]bool
}

var _ host.Bindings = (*Bindings)(nil)

func (b *Bindings) Launch(_ base.Scope, name string) (base.ProcSpec, bool, error) {
	return base.ProcSpec{Path: name, Name: "connector:" + name}, b.Custom[name], nil
}

func (b *Bindings) Binding(scope base.Scope, name string) (host.Binding, error) {
	if b.Unset[scope] {
		return host.Binding{}, &host.NotConfiguredError{Scope: scope, Name: name}
	}
	bind, ok := b.ByScope[scope][name]
	if !ok {
		return host.Binding{}, fmt.Errorf("scope %s doesn't use connector %s", scope, name)
	}
	if bind.Launch.Path == "" {
		bind.Launch.Path = name
	}
	return bind, nil
}

// MustJSON marshals v or panics.
func MustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
