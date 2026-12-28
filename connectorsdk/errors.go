package connectorsdk

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// ErrorKind classifies connector errors so Minimill can react to them.
type ErrorKind string

const (
	ErrUnauthorized ErrorKind = "unauthorized" // credentials missing, expired or revoked
	ErrNotFound     ErrorKind = "not_found"    // the resource doesn't exist or isn't visible
	ErrRateLimited  ErrorKind = "rate_limited" // retry after Error.RetryAfter
	ErrInvalidInput ErrorKind = "invalid_input"
	ErrUnavailable  ErrorKind = "unavailable" // transient: the service is down
	ErrUnsupported  ErrorKind = "unsupported" // the connector doesn't have this capability or operation
	ErrProtocol     ErrorKind = "protocol"    // the contract was broken
	ErrInternal     ErrorKind = "internal"
)

// Error is an error Minimill should react to. Return one from a method;
// any other error is sent as an internal error.
type Error struct {
	Kind       ErrorKind
	Message    string
	RetryAfter time.Duration
	HTTPStatus int // Optional HTTP status for local handling. Omitted from RPC errors.
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %s", e.Kind, e.Message) }

// Errorf returns an *Error of the given kind.
func Errorf(kind ErrorKind, format string, args ...any) *Error {
	return &Error{Kind: kind, Message: fmt.Sprintf(format, args...)}
}

// KindOf returns the kind of an *Error, or ErrInternal for any other
// error.
func KindOf(err error) ErrorKind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return ErrInternal
}

// JSON-RPC error codes: the standard ones, then the connector's, in the
// range JSON-RPC reserves for applications.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603

	CodeUnauthorized = -32001
	CodeNotFound     = -32002
	CodeRateLimited  = -32003
	CodeInvalidInput = -32004
	CodeUnavailable  = -32005
	CodeUnsupported  = -32006
)

// ErrorCodes are the connector's error codes, by kind.
var ErrorCodes = map[ErrorKind]int{
	ErrUnauthorized: CodeUnauthorized,
	ErrNotFound:     CodeNotFound,
	ErrRateLimited:  CodeRateLimited,
	ErrInvalidInput: CodeInvalidInput,
	ErrUnavailable:  CodeUnavailable,
	ErrUnsupported:  CodeUnsupported,
}

// ErrorData is the data of a rate_limited error.
type ErrorData struct {
	RetryAfterSeconds float64 `json:"retry_after_seconds,omitempty"`
}

// rpcError is a JSON-RPC error object.
type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message) }

// toRPC converts an error a method returned to a JSON-RPC error.
func toRPC(err error) *rpcError {
	var rerr *rpcError
	if errors.As(err, &rerr) {
		return rerr
	}
	var cerr *Error
	if !errors.As(err, &cerr) {
		return &rpcError{Code: CodeInternalError, Message: err.Error()}
	}
	code, ok := ErrorCodes[cerr.Kind]
	if !ok {
		code = CodeInternalError
	}
	e := &rpcError{Code: code, Message: cerr.Message}
	if cerr.RetryAfter > 0 {
		e.Data, _ = json.Marshal(ErrorData{RetryAfterSeconds: cerr.RetryAfter.Seconds()})
	}
	return e
}
