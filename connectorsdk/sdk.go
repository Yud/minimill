// Package connectorsdk serves a Minimill connector written in Go.
//
// A connector is a program Minimill starts as a subprocess. It speaks
// JSON-RPC 2.0 over stdin and stdout, one message per line. The contract is
// published as schemas in schema/: manifest.schema.json for the manifest,
// and protocol.openrpc.json for the methods, their parameters and results,
// and the error codes. This package is one implementation of it, with its
// own types made from the schemas. It imports nothing of Minimill's.
//
// Sequence: Minimill starts the process, calls describe, then initialize
// (with the credential, or a placeholder and the proxy's base URL in proxy
// mode), then any number of check, read, act and poll calls. On a 401 the
// connector returns an unauthorized error, and Minimill may send
// auth.update. Minimill calls shutdown, or closes stdin, to stop it.
//
// A connector's main is usually one line:
//
//	connectorsdk.Serve(ctx, os.Stdin, os.Stdout, New())
package connectorsdk

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// Connector is implemented by a connector written in Go. Methods return
// *Error for errors Minimill should react to (unauthorized, not found,
// rate limited, …).
type Connector interface {
	Manifest() Manifest
	// Initialize receives the settings from the folder config and the
	// credential, if the connector declares one. It is called once, before
	// any other method except Manifest.
	Initialize(ctx context.Context, config json.RawMessage, cred *Credential) error
	// UpdateCredential replaces the credential after the old one was
	// rejected.
	UpdateCredential(cred Credential) error
	Check(ctx context.Context) (CheckResult, error)
	Read(ctx context.Context, name string, input json.RawMessage) (any, error)
	Act(ctx context.Context, name string, input json.RawMessage, key string) (any, error)
}

// Proxied is implemented by connectors that can run in proxy mode.
type Proxied interface {
	// UseProxy is called before Initialize with the proxy's base URL. The
	// connector then sends every API call to ProxyURL(baseURL, <its
	// upstream URL>), with the placeholder token Initialize gets.
	UseProxy(baseURL string) error
}

// Poller is implemented by connectors that declare the poll capability.
type Poller interface {
	Poll(ctx context.Context, watches []Watch, cursor json.RawMessage) (PollResult, error)
}

// message is a JSON-RPC message.
type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Serve serves c on r and w until Minimill calls shutdown, closes r, or
// ctx ends. Requests are served concurrently.
func Serve(ctx context.Context, r io.Reader, w io.Writer, c Connector) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s := &server{c: c, w: w, stop: make(chan struct{})}
	eof := make(chan error, 1)
	go func() {
		br := bufio.NewReader(r)
		for {
			line, err := br.ReadBytes('\n')
			if len(line) > 0 {
				s.dispatch(ctx, line)
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					err = nil
				}
				eof <- err
				return
			}
		}
	}()
	select {
	case <-ctx.Done():
		return nil
	case <-s.stop:
		return nil
	case err := <-eof:
		return err
	}
}

type server struct {
	c Connector

	writeMu sync.Mutex
	w       io.Writer

	mu          sync.Mutex
	initialized bool

	stopOnce sync.Once
	stop     chan struct{}
}

func (s *server) dispatch(ctx context.Context, line []byte) {
	var m message
	if err := json.Unmarshal(line, &m); err != nil || m.JSONRPC != "2.0" || m.Method == "" {
		return // not a request: ignore it
	}
	if m.ID == nil {
		return // a notification: no method takes one
	}
	go s.serve(ctx, &m)
}

func (s *server) serve(ctx context.Context, m *message) {
	resp := &message{JSONRPC: "2.0", ID: m.ID}
	result, err := s.call(ctx, m.Method, m.Params)
	if err == nil {
		raw, merr := json.Marshal(result)
		if merr != nil {
			err = &rpcError{Code: CodeInternalError, Message: "encoding result: " + merr.Error()}
		}
		resp.Result = raw
	}
	if err != nil {
		resp.Result = nil
		resp.Error = toRPC(err)
	}
	s.write(resp)
	if m.Method == MethodShutdown {
		s.stopOnce.Do(func() { close(s.stop) })
	}
}

func (s *server) write(m *message) {
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	b = append(b, '\n')
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, _ = s.w.Write(b)
}

func decode[T any](params json.RawMessage) (T, error) {
	var v T
	if len(params) == 0 {
		return v, nil
	}
	if err := json.Unmarshal(params, &v); err != nil {
		return v, &rpcError{Code: CodeInvalidParams, Message: err.Error()}
	}
	return v, nil
}

func (s *server) call(ctx context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case MethodDescribe:
		return s.c.Manifest(), nil
	case MethodShutdown:
		return struct{}{}, nil
	case MethodInitialize:
		p, err := decode[InitializeParams](params)
		if err != nil {
			return nil, err
		}
		if p.Protocol != ProtocolVersion {
			return nil, Errorf(ErrUnsupported, "protocol %d not supported (want %d)", p.Protocol, ProtocolVersion)
		}
		if p.ProxyBaseURL != "" {
			px, ok := s.c.(Proxied)
			if !ok {
				return nil, Errorf(ErrUnsupported, "this connector can't run in proxy mode")
			}
			if err := px.UseProxy(p.ProxyBaseURL); err != nil {
				return nil, err
			}
		}
		if err := s.c.Initialize(ctx, p.Config, p.Credential); err != nil {
			return nil, err
		}
		s.mu.Lock()
		s.initialized = true
		s.mu.Unlock()
		return struct{}{}, nil
	}

	s.mu.Lock()
	ready := s.initialized
	s.mu.Unlock()
	if !ready {
		return nil, &rpcError{Code: CodeInvalidRequest, Message: fmt.Sprintf("%s called before initialize", method)}
	}

	switch method {
	case MethodCheck:
		return s.c.Check(ctx)
	case MethodAuthUpdate:
		p, err := decode[AuthUpdateParams](params)
		if err != nil {
			return nil, err
		}
		return struct{}{}, s.c.UpdateCredential(p.Credential)
	case MethodRead:
		p, err := decode[ReadParams](params)
		if err != nil {
			return nil, err
		}
		return s.c.Read(ctx, p.Name, p.Input)
	case MethodAct:
		p, err := decode[ActParams](params)
		if err != nil {
			return nil, err
		}
		return s.c.Act(ctx, p.Name, p.Input, p.IdempotencyKey)
	case MethodPoll:
		poller, ok := s.c.(Poller)
		if !ok {
			return nil, Errorf(ErrUnsupported, "this connector doesn't poll")
		}
		p, err := decode[PollParams](params)
		if err != nil {
			return nil, err
		}
		return poller.Poll(ctx, p.Watches, p.Cursor)
	}
	return nil, &rpcError{Code: CodeMethodNotFound, Message: "unknown method " + method}
}

// AccountName is an account in words, for CheckResult.Account: "name
// (email)", or whichever of the two there is.
func AccountName(name, email string) string {
	switch {
	case name == "":
		return email
	case email == "" || email == name:
		return name
	}
	return name + " (" + email + ")"
}
