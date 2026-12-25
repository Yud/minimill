package connectorsdk

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Methods a connector serves. Their parameters and results are in
// schema/protocol.openrpc.json.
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
// auth.update, over stdin.
type Credential struct {
	Kind     CredentialKind `json:"kind"`
	Username string         `json:"username,omitempty"`
	Token    string         `json:"token"`
}

// InitializeParams are the params of initialize.
type InitializeParams struct {
	Protocol int `json:"protocol"`
	// Config is the connector's settings from the folder config.
	Config     json.RawMessage `json:"config,omitempty"`
	Credential *Credential     `json:"credential,omitempty"`
	// ProxyBaseURL is set in proxy mode: the connector sends every API
	// call through Minimill's proxy at this URL (see ProxyURL), and
	// Credential's token is a placeholder the proxy swaps for the real
	// one.
	ProxyBaseURL string `json:"proxy_base_url,omitempty"`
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
	Watches []Watch         `json:"watches"`
	Cursor  json.RawMessage `json:"cursor,omitempty"`
}

// PollResult is the result of poll.
type PollResult struct {
	Events []Event `json:"events"`
	// Cursor is opaque to Minimill: it stores it and passes it back.
	Cursor            json.RawMessage `json:"cursor"`
	RetryAfterSeconds float64         `json:"retry_after_seconds,omitempty"`
}

// CheckResult is the result of check.
type CheckResult struct {
	// Account is who the credential logs in as, in words. Optional.
	Account string `json:"account,omitempty"`
}

// Watch is something Minimill asks a connector to watch.
type Watch struct {
	ID string `json:"id"`
	// Resource is set for a resource watch, e.g. "github:acme/billing#481".
	Resource string `json:"resource,omitempty"`
	// Since, on a resource watch, is when the resource became of
	// interest. The first poll of a resource reports what happened after
	// it and only records what came before. Zero means unknown: the first
	// poll only records.
	Since time.Time `json:"since,omitzero"`
	// Query and Input are set for a query watch.
	Query  string          `json:"query,omitempty"`
	Input  json.RawMessage `json:"input,omitempty"`
	Events []string        `json:"events"`
	// Current asks a query watch for what matches now, not what changed:
	// every item it lists is reported, and the cursor passed in is
	// passed back as it was.
	Current bool `json:"current,omitempty"`
}

// Event is a normalized fact from a service.
type Event struct {
	ID         string          `json:"id"`
	Type       string          `json:"type"`
	Resource   string          `json:"resource"`
	OccurredAt time.Time       `json:"occurred_at"`
	Links      []string        `json:"links,omitempty"`
	Payload    json.RawMessage `json:"payload,omitempty"`
	// Watches are the ids of the watches that reported the event.
	Watches []string `json:"watches,omitempty"`
}

// ProxyURL is the URL a connector in proxy mode uses in place of
// upstream, an https URL: the proxy's base URL, then upstream's host and
// path. For example https://api.github.com/graphql through
// http://127.0.0.1:5000 is http://127.0.0.1:5000/api.github.com/graphql.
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
