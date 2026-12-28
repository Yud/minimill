// Package connector is the contract between the core and the connectors
// module: integrations with external services that watch, act and read.
package connector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Yud/minimill/internal/contracts/base"
)

// ProtocolVersion is the version of the connector protocol this build speaks.
const ProtocolVersion = 1

// Connectors is what the core uses to talk to connectors. Implementations
// know nothing about subscriptions, work items or runs.
type Connectors interface {
	// Manifest describes the connector a scope runs under a name: a
	// folder config's scope, as Check and Act take. An empty scope means
	// a built-in or global one: never another project's.
	Manifest(ctx context.Context, scope base.Scope, name string) (Manifest, error)
	// Check reports whether the scope's connector can authenticate and
	// reach its service, and the account it logs in as.
	Check(ctx context.Context, scope base.Scope, name string) (CheckResult, error)
	Poll(ctx context.Context, scope base.Scope, name string, watches []Watch, cursor Cursor) (PollResult, error)
	// Act performs an outward action. The key makes it idempotent: acting
	// twice with the same key has the effect of acting once.
	Act(ctx context.Context, scope base.Scope, name, action string, input json.RawMessage, key string) (json.RawMessage, error)
	// Read fetches data, with no side effects.
	Read(ctx context.Context, scope base.Scope, name, read string, input json.RawMessage) (json.RawMessage, error)
}

// CheckResult is what a connector's check returns.
type CheckResult struct {
	// Account is who the credential logs in as, in words, such as a
	// login or a name and email. Optional.
	Account string `json:"account,omitempty"`
}

// Manifest describes a connector. It is returned by the connector's
// describe method.
type Manifest struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Protocol int    `json:"protocol"`

	Resources map[string]Resource  `json:"resources,omitempty"`
	Events    map[string]EventDef  `json:"events,omitempty"`
	Queries   map[string]Operation `json:"queries,omitempty"`
	Actions   map[string]Operation `json:"actions,omitempty"`
	Reads     map[string]Operation `json:"reads,omitempty"`

	// Auth lists the credential kinds the connector accepts.
	Auth []CredentialKind `json:"auth,omitempty"`
	// AuthMode is "direct" (the connector receives the token) or "proxy"
	// (the core injects it). Empty means direct.
	AuthMode     string   `json:"auth_mode,omitempty"`
	Hosts        []string `json:"hosts,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`

	// Implements maps the interfaces it implements
	// to its own operations and events, by interface name.
	Implements map[string]Implementation `json:"implements,omitempty"`
	// Display is how the GUI shows it and asks for its settings.
	Display Display `json:"display"`
	// Match says which URLs are its own: a ticket's or a PR's link.
	Match Match `json:"match"`
	// Git, for a code host, says which git remotes it serves.
	Git *Git `json:"git,omitempty"`
}

// Display is how the GUI shows a connector.
type Display struct {
	// Label is its name for people: GitHub, Jira.
	Label string `json:"label"`
	// Config are the settings form's fields, in order.
	Config []ConfigField `json:"config,omitempty"`
	// Credential says how to get a credential, for the settings form.
	Credential CredentialHelp `json:"credential"`
}

// ConfigField is one of a connector's settings, as a form field.
type ConfigField struct {
	// Key is its key in the connector's config.
	Key      string `json:"key"`
	Label    string `json:"label"`
	Help     string `json:"help,omitempty"`
	Required bool   `json:"required,omitempty"`
	// Advanced fields are folded away under "More options": most people
	// leave them empty, like an Enterprise server's URL.
	Advanced bool `json:"advanced,omitempty"`
}

// CredentialHelp says how to get a connector's credential. The settings
// form walks you through it, so it's written for someone who has never
// made a token.
type CredentialHelp struct {
	// Help says in one line what kind of token it is.
	Help string `json:"help"`
	// TokenURL is the page where you make one.
	TokenURL string `json:"token_url,omitempty"`
	// Steps say exactly how, in order: what to click, what to name it,
	// which permissions to tick. URLs in them become links.
	Steps []string `json:"steps,omitempty"`
	// EnvName is the variable a pasted token is kept under in the
	// project's .env file: GITHUB_TOKEN. Default: <CONNECTOR>_TOKEN.
	EnvName string `json:"env_name,omitempty"`
	// Login offers a login you may already have, such as a CLI's, instead
	// of making a token.
	Login *CredentialLogin `json:"login,omitempty"`
	// RefHint is an example reference, for those who keep tokens
	// elsewhere.
	RefHint string `json:"ref_hint,omitempty"`
	// Username, if set, asks for a username with the token (basic auth:
	// Jira Cloud's account email).
	Username *ConfigField `json:"username,omitempty"`
}

// CredentialLogin is a login to use instead of a token: the reference is
// Prefix followed by the account you type.
type CredentialLogin struct {
	// Label names the choice: "Use my GitHub CLI login".
	Label string `json:"label"`
	// Help says how to check you have it.
	Help string `json:"help,omitempty"`
	// Prefix starts the reference: "gh://".
	Prefix string `json:"prefix"`
	// Account is the field for the account.
	Account ConfigField `json:"account"`
}

// Match says which URLs are a connector's own, so the core can pick it for
// a link, such as a ticket's URL given to tracker.ticket.get.
type Match struct {
	// URLs are prefixes of its links: "https://app.asana.com/".
	URLs []string `json:"urls,omitempty"`
	// ConfigURL names a config field holding a URL whose host is also
	// its own: a Jira site, a GitHub Enterprise server.
	ConfigURL string `json:"config_url,omitempty"`
}

// Git says which git remotes a code host serves, and how git logs in to
// them with its token.
type Git struct {
	// Hosts are the remotes' hosts: github.com. The host of Match's
	// ConfigURL is one too.
	Hosts []string `json:"hosts,omitempty"`
	// Username is the git username to send with the token over HTTPS
	// (x-access-token for GitHub, oauth2 for GitLab), unless the
	// credential names one.
	Username string `json:"username"`
}

// Resource is a kind of thing a connector's events and actions refer to.
type Resource struct {
	// Ref is the pattern of its references, e.g. "github:{owner}/{repo}#{number}".
	// {name} is one part without / # or :; {name...} may have slashes, as
	// in "gitlab:{project...}!{iid}".
	Ref string `json:"ref"`
	// RefRegex optionally restricts the full reference to valid service IDs.
	RefRegex string `json:"ref_regex,omitempty"`
	// Noun is what the service calls one, for people: PR, MR, task,
	// issue. NounPlural is its plural.
	Noun       string `json:"noun,omitempty"`
	NounPlural string `json:"noun_plural,omitempty"`
	// Title is how the GUI labels one an action created, filled from the
	// action's output: "PR #{number}".
	Title string `json:"title,omitempty"`
	// Resolve names a read of the connector that finds one from a web
	// address or a key: it takes {"key": ...} and returns the fields the
	// Ref pattern needs, and its "url" if it has one. An agent that
	// waits on a resource names it that way.
	Resolve string `json:"resolve,omitempty"`
}

// EventDef describes an event type a connector can report.
type EventDef struct {
	Resource string `json:"resource,omitempty"`
	// Query is the query whose watch reports the event, such as
	// "issues.assigned": the core polls it for the triggers on the event.
	// Empty for events reported only by resource watches.
	Query         string          `json:"query,omitempty"`
	PayloadSchema json.RawMessage `json:"payload_schema,omitempty"`
	// Description says when the event happens, in a sentence.
	Description string `json:"description,omitempty"`
	// Example is a payload, so the GUI can show the fields before any
	// real event arrives.
	Example json.RawMessage `json:"example,omitempty"`
}

// Operation describes an action, read or query.
type Operation struct {
	Description  string          `json:"description,omitempty"`
	InputSchema  json.RawMessage `json:"input_schema,omitempty"`
	OutputSchema json.RawMessage `json:"output_schema,omitempty"`
	// Outward marks actions with effects outside the laptop. Whether to ask
	// before them is up to the workflow author.
	Outward bool `json:"outward,omitempty"`
	// Creates, on an action, names the resource type it creates, such as
	// "pr": the run lists it under "Resources created"
	Creates string `json:"creates,omitempty"`
	// Agent, on a read, offers it to agents as a tool on Minimill's MCP
	// server.
	Agent bool `json:"agent,omitempty"`
}

// CredentialKind is the form a credential takes when handed to a connector.
type CredentialKind string

const (
	// CredentialToken is a bearer token.
	CredentialToken CredentialKind = "token"
	// CredentialBasic is a username and a token, sent as HTTP basic auth
	// (for example Jira Cloud's email and API token).
	CredentialBasic CredentialKind = "basic"
)

// Watch is something the core asks a connector to watch.
type Watch struct {
	ID string `json:"id"`
	// Resource is set for a resource watch, e.g. "github:acme/billing#481".
	Resource string `json:"resource,omitempty"`
	// Since, on a resource watch, is when the resource became of interest:
	// when it was linked to a work item. The first poll of a resource
	// reports what happened after it and only records what came before.
	// Zero means unknown: the first poll only records.
	Since time.Time `json:"since,omitzero"`
	// Query and Input are set for a query watch.
	Query  string          `json:"query,omitempty"`
	Input  json.RawMessage `json:"input,omitempty"`
	Events []string        `json:"events"`
	// Current asks a query watch for what matches now, not what changed:
	// every item it lists is reported, as an event of each type in
	// Events, with ids of their own. The cursor passed in is ignored and
	// passed back as it was, so a poll asks either
	// what changed or what matches now, never both. The core uses it to run a trigger on the
	// tickets that already match.
	Current bool `json:"current,omitempty"`
}

// Cursor is opaque to the core. The core stores it and passes it back.
type Cursor json.RawMessage

// PollResult is what a poll returns.
type PollResult struct {
	Events     []Event       `json:"events"`
	Cursor     Cursor        `json:"cursor"`
	RetryAfter time.Duration `json:"-"`
	// Rejected says why events were dropped: their payloads didn't fit
	// the interface their type implements (a contract violation). The
	// host fills it in; connectors don't.
	Rejected []string `json:"-"`
}

// Event is a normalized fact from a service. Its payload is untrusted
type Event struct {
	ID         string          `json:"id"`
	Type       string          `json:"type"`
	Resource   string          `json:"resource"`
	OccurredAt time.Time       `json:"occurred_at"`
	Links      []string        `json:"links,omitempty"`
	Payload    json.RawMessage `json:"payload,omitempty"`
	// Watches are the ids of the watches that reported the event. Only
	// the triggers on those watches get it; an event without any goes to
	// every trigger on its type.
	Watches []string `json:"watches,omitempty"`
}

// ErrorKind classifies connector errors so the core can react to them.
type ErrorKind string

const (
	ErrUnauthorized ErrorKind = "unauthorized" // credentials missing, expired or revoked
	ErrNotFound     ErrorKind = "not_found"    // the resource doesn't exist or isn't visible
	ErrRateLimited  ErrorKind = "rate_limited" // retry after Error.RetryAfter
	ErrInvalidInput ErrorKind = "invalid_input"
	ErrUnavailable  ErrorKind = "unavailable" // transient: the service or the connector process is down
	ErrUnsupported  ErrorKind = "unsupported" // the connector doesn't have this capability or operation
	ErrProtocol     ErrorKind = "protocol"    // the connector broke the contract
	ErrInternal     ErrorKind = "internal"
)

// Error is the error type returned by Connectors.
type Error struct {
	Kind       ErrorKind
	Message    string
	RetryAfter time.Duration
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %s", e.Kind, e.Message) }

// Errorf returns an *Error of the given kind.
func Errorf(kind ErrorKind, format string, args ...any) *Error {
	return &Error{Kind: kind, Message: fmt.Sprintf(format, args...)}
}

// KindOf returns the kind of a connector error, or ErrInternal for any
// other error.
func KindOf(err error) ErrorKind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return ErrInternal
}
