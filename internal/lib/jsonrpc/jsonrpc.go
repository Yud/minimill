// Package jsonrpc implements JSON-RPC 2.0 over a byte stream, one message
// per line (the framing MCP and ACP use over stdio). A Conn can both send
// requests and serve them. Requests are served concurrently; notifications
// are handled one at a time, in the order they arrive.
package jsonrpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
)

// Standard JSON-RPC error codes.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
)

// Error is a JSON-RPC error object.
type Error struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *Error) Error() string { return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message) }

// ErrClosed is returned by Call once the connection is closed.
var ErrClosed = errors.New("jsonrpc: connection closed")

// Handler serves incoming requests. Returning an *Error sends it as is; any
// other error is sent as an internal error.
type Handler func(ctx context.Context, method string, params json.RawMessage) (any, error)

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"` // a number or a string
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// Conn is a JSON-RPC connection.
type Conn struct {
	r       *bufio.Reader
	w       io.Writer
	handler Handler

	writeMu sync.Mutex

	mu      sync.Mutex
	nextID  int64
	pending map[string]chan *message
	closed  bool
	err     error

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
}

// NewConn starts reading from r. handler may be nil if the conn only sends
// requests.
func NewConn(r io.Reader, w io.Writer, handler Handler) *Conn {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Conn{
		r:       bufio.NewReader(r),
		w:       w,
		handler: handler,
		pending: map[string]chan *message{},
		ctx:     ctx,
		cancel:  cancel,
		done:    make(chan struct{}),
	}
	go c.readLoop()
	return c
}

// Done is closed when the connection ends, from either side.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Err returns why the connection ended, once Done is closed.
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Close ends the connection. Pending calls fail with ErrClosed.
func (c *Conn) Close() { c.shutdown(ErrClosed) }

// Notify sends a notification: a message without an id, which gets no
// response.
func (c *Conn) Notify(method string, params any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.write(&message{JSONRPC: "2.0", Method: method, Params: raw})
}

// Call sends a request and decodes its result into result (which may be nil).
func (c *Conn) Call(ctx context.Context, method string, params, result any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("rpc: encoding params for %s: %w", method, err)
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrClosed
	}
	c.nextID++
	id := strconv.FormatInt(c.nextID, 10)
	ch := make(chan *message, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	if err := c.write(&message{JSONRPC: "2.0", ID: json.RawMessage(id), Method: method, Params: raw}); err != nil {
		return err
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		// A response may have arrived just before the connection ended.
		select {
		case m := <-ch:
			return decodeResult(m, result)
		default:
		}
		return ErrClosed
	case m := <-ch:
		return decodeResult(m, result)
	}
}

func decodeResult(m *message, result any) error {
	if m.Error != nil {
		return m.Error
	}
	if result == nil || len(m.Result) == 0 {
		return nil
	}
	if err := json.Unmarshal(m.Result, result); err != nil {
		return fmt.Errorf("rpc: decoding result: %w", err)
	}
	return nil
}

func (c *Conn) write(m *message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := c.w.Write(b); err != nil {
		c.shutdown(fmt.Errorf("rpc: write: %w", err))
		return ErrClosed
	}
	return nil
}

func (c *Conn) readLoop() {
	for {
		line, err := c.r.ReadBytes('\n')
		if len(line) > 0 {
			c.dispatch(line)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = ErrClosed
			}
			c.shutdown(err)
			return
		}
	}
}

func (c *Conn) dispatch(line []byte) {
	var m message
	if err := json.Unmarshal(line, &m); err != nil || m.JSONRPC != "2.0" {
		// Not a JSON-RPC message. A connector that writes anything else to
		// stdout breaks the contract, but one bad line shouldn't end the
		// connection.
		return
	}
	switch {
	case m.Method != "" && m.ID == nil:
		c.serve(&m) // a notification: in order, before reading on
	case m.Method != "":
		go c.serve(&m)
	case m.ID != nil:
		c.mu.Lock()
		ch, ok := c.pending[string(m.ID)]
		c.mu.Unlock()
		if ok {
			ch <- &m
		}
	}
}

func (c *Conn) serve(m *message) {
	var result any
	var err error
	if c.handler == nil {
		err = &Error{Code: CodeMethodNotFound, Message: "no methods served"}
	} else {
		result, err = c.handler(c.ctx, m.Method, m.Params)
	}
	if m.ID == nil {
		return // a notification: no response
	}
	resp := &message{JSONRPC: "2.0", ID: m.ID}
	if err != nil {
		var rerr *Error
		if !errors.As(err, &rerr) {
			rerr = &Error{Code: CodeInternalError, Message: err.Error()}
		}
		resp.Error = rerr
	} else {
		raw, merr := json.Marshal(result)
		if merr != nil {
			resp.Error = &Error{Code: CodeInternalError, Message: "encoding result: " + merr.Error()}
		} else {
			resp.Result = raw
		}
	}
	_ = c.write(resp)
}

func (c *Conn) shutdown(err error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.err = err
	c.mu.Unlock()
	c.cancel()
	close(c.done)
}
