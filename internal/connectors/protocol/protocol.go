// Package protocol defines the connector wire protocol: JSON-RPC 2.0 over
// stdio, one message per line. It is what a connector in any language
// implements.
//
// Sequence: the core starts the process, calls describe, then initialize
// (with the credential, or a placeholder and the proxy's base URL in proxy
// mode), then any number of check, read, act and poll calls.
// On a 401 the connector returns an unauthorized error and the core may send
// auth.update. The core calls shutdown, or closes stdin, to stop it.
package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/Yud/minimill/internal/contracts/connector"
	"github.com/Yud/minimill/internal/lib/jsonrpc"
)

// Methods a connector serves.
const (
	MethodDescribe   = "describe"
	MethodInitialize = "initialize"
	MethodCheck      = "check"
	MethodRead       = "read"
	MethodAct        = "act"
	MethodPoll       = "poll"
	MethodAuthUpdate = "auth.update"
	MethodShutdown   = "shutdown"
)

// Credential is a resolved credential, sent only in initialize and
// auth.update, over stdin. It is never put in an environment variable,
// argument or file.
type Credential struct {
	Kind     connector.CredentialKind `json:"kind"`
	Username string                   `json:"username,omitempty"`
	Token    string                   `json:"token"`
}

// InitializeParams are the params of initialize.
type InitializeParams struct {
	Protocol int `json:"protocol"`
	// Config is the connector's settings from the folder config, for
	// example {"base_url": "https://acme.atlassian.net"}.
	Config     json.RawMessage `json:"config,omitempty"`
	Credential *Credential     `json:"credential,omitempty"`
	// ProxyBaseURL is set in proxy mode: the connector sends every API
	// call through the core's proxy at this URL (see ProxyURL), and
	// Credential's token is a placeholder the proxy swaps for the real
	// one.
	ProxyBaseURL string `json:"proxy_base_url,omitempty"`
}

// ProxyURL is the URL a connector in proxy mode uses in place of
// upstream, an https URL: the proxy's base URL, then upstream's host and
// path. For example https://api.github.com/graphql through
// http://127.0.0.1:5000 is http://127.0.0.1:5000/api.github.com/graphql.
// Upstream stays the connector's own setting, such as an API URL.
func ProxyURL(proxyBase, upstream string) (string, error) {
	u, err := url.Parse(upstream)
	if err != nil {
		return "", err
	}
	if u.Scheme != "https" || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("%q: the proxy forwards only to https://<host> URLs", upstream)
	}
	out := strings.TrimRight(proxyBase, "/") + "/" + u.Host + u.EscapedPath()
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	return out, nil
}

// AuthUpdateParams are the params of auth.update.
type AuthUpdateParams struct {
	Credential Credential `json:"credential"`
}

// ReadParams are the params of read.
type ReadParams struct {
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// ActParams are the params of act.
type ActParams struct {
	Name           string          `json:"name"`
	Input          json.RawMessage `json:"input"`
	IdempotencyKey string          `json:"idempotency_key"`
}

// PollParams are the params of poll.
type PollParams struct {
	Watches []connector.Watch `json:"watches"`
	Cursor  json.RawMessage   `json:"cursor,omitempty"`
}

// PollResult is the result of poll.
type PollResult struct {
	Events            []connector.Event `json:"events"`
	Cursor            json.RawMessage   `json:"cursor"`
	RetryAfterSeconds float64           `json:"retry_after_seconds,omitempty"`
}

// Connector error codes, in the JSON-RPC range reserved for applications.
const (
	CodeUnauthorized = -32001
	CodeNotFound     = -32002
	CodeRateLimited  = -32003
	CodeInvalidInput = -32004
	CodeUnavailable  = -32005
	CodeUnsupported  = -32006
)

var kindToCode = map[connector.ErrorKind]int{
	connector.ErrUnauthorized: CodeUnauthorized,
	connector.ErrNotFound:     CodeNotFound,
	connector.ErrRateLimited:  CodeRateLimited,
	connector.ErrInvalidInput: CodeInvalidInput,
	connector.ErrUnavailable:  CodeUnavailable,
	connector.ErrUnsupported:  CodeUnsupported,
}

type errorData struct {
	RetryAfterSeconds float64 `json:"retry_after_seconds,omitempty"`
}

// ToRPC converts an error returned by a connector implementation to a
// JSON-RPC error.
func ToRPC(err error) *jsonrpc.Error {
	var cerr *connector.Error
	if !errors.As(err, &cerr) {
		return &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: err.Error()}
	}
	code, ok := kindToCode[cerr.Kind]
	if !ok {
		code = jsonrpc.CodeInternalError
	}
	e := &jsonrpc.Error{Code: code, Message: cerr.Message}
	if cerr.RetryAfter > 0 {
		e.Data, _ = json.Marshal(errorData{RetryAfterSeconds: cerr.RetryAfter.Seconds()})
	}
	return e
}

// FromRPC converts an error from a call to a connector into a
// *connector.Error.
func FromRPC(err error) *connector.Error {
	var rerr *jsonrpc.Error
	if !errors.As(err, &rerr) {
		if errors.Is(err, jsonrpc.ErrClosed) {
			return connector.Errorf(connector.ErrUnavailable, "connector process exited")
		}
		return connector.Errorf(connector.ErrInternal, "%v", err)
	}
	kind := connector.ErrInternal
	for k, c := range kindToCode {
		if c == rerr.Code {
			kind = k
		}
	}
	switch rerr.Code {
	case jsonrpc.CodeMethodNotFound:
		kind = connector.ErrUnsupported
	case jsonrpc.CodeInvalidParams:
		kind = connector.ErrInvalidInput
	case jsonrpc.CodeParseError, jsonrpc.CodeInvalidRequest:
		kind = connector.ErrProtocol
	}
	out := &connector.Error{Kind: kind, Message: rerr.Message}
	if len(rerr.Data) > 0 {
		var d errorData
		if json.Unmarshal(rerr.Data, &d) == nil && d.RetryAfterSeconds > 0 {
			out.RetryAfter = time.Duration(d.RetryAfterSeconds * float64(time.Second))
		}
	}
	return out
}
