package connectorsdk

import "encoding/json"

// ProtocolVersion is the version of the connector protocol this SDK
// speaks. Minimill checks it at initialize.
const ProtocolVersion = 1

// Interface names: contracts several
// connectors implement, so workflows never name a vendor.
const (
	Tracker   = "tracker"
	CodeHost  = "code_host"
	Knowledge = "knowledge"
)

// Manifest describes a connector. Describe returns it. Its JSON Schema is
// schema/manifest.schema.json.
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
	// (Minimill injects it). Empty means direct.
	AuthMode     string   `json:"auth_mode,omitempty"`
	Hosts        []string `json:"hosts,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`

	// Implements maps the interfaces it implements to its own operations
	// and events, by interface name.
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
	// Advanced fields are folded away under "More options".
	Advanced bool `json:"advanced,omitempty"`
}

// CredentialHelp says how to get a connector's credential, for someone who
// has never made a token.
type CredentialHelp struct {
	// Help says in one line what kind of token it is.
	Help string `json:"help"`
	// TokenURL is the page where you make one.
	TokenURL string `json:"token_url,omitempty"`
	// Steps say exactly how, in order. URLs in them become links.
	Steps []string `json:"steps,omitempty"`
	// EnvName is the variable a pasted token is kept under in the
	// project's .env file. Default: <CONNECTOR>_TOKEN.
	EnvName string `json:"env_name,omitempty"`
	// Login offers a login you may already have, such as a CLI's.
	Login *CredentialLogin `json:"login,omitempty"`
	// RefHint is an example reference, for those who keep tokens
	// elsewhere.
	RefHint string `json:"ref_hint,omitempty"`
	// Username, if set, asks for a username with the token (basic auth).
	Username *ConfigField `json:"username,omitempty"`
}

// CredentialLogin is a login to use instead of a token: the reference is
// Prefix followed by the account you type.
type CredentialLogin struct {
	Label   string      `json:"label"`
	Help    string      `json:"help,omitempty"`
	Prefix  string      `json:"prefix"`
	Account ConfigField `json:"account"`
}

// Match says which URLs are a connector's own.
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
	Hosts []string `json:"hosts,omitempty"`
	// Username is the git username to send with the token over HTTPS,
	// unless the credential names one.
	Username string `json:"username"`
}

// Resource is a kind of thing a connector's events and actions refer to.
type Resource struct {
	// Ref is the pattern of its references, e.g.
	// "github:{owner}/{repo}#{number}". {name} is one part without / # or
	// :; {name...} may have slashes.
	Ref string `json:"ref"`
	// RefRegex optionally restricts the full reference to valid service IDs.
	RefRegex string `json:"ref_regex,omitempty"`
	// Noun is what the service calls one, for people: PR, task, issue.
	Noun       string `json:"noun,omitempty"`
	NounPlural string `json:"noun_plural,omitempty"`
	// Title labels one an action created, filled from the action's
	// output: "PR #{number}".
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
	// Query is the query whose watch reports the event. Empty for events
	// reported only by resource watches.
	Query         string          `json:"query,omitempty"`
	PayloadSchema json.RawMessage `json:"payload_schema,omitempty"`
	Description   string          `json:"description,omitempty"`
	// Example is a payload, so the GUI can show the fields.
	Example json.RawMessage `json:"example,omitempty"`
}

// Operation describes an action, read or query.
type Operation struct {
	Description  string          `json:"description,omitempty"`
	InputSchema  json.RawMessage `json:"input_schema,omitempty"`
	OutputSchema json.RawMessage `json:"output_schema,omitempty"`
	// Outward marks actions with effects outside the laptop.
	Outward bool `json:"outward,omitempty"`
	// Creates, on an action, names the resource type it creates. The
	// type must have a Title.
	Creates string `json:"creates,omitempty"`
	// Agent offers the read or action to agents as a tool.
	Agent bool `json:"agent,omitempty"`
}

// Implementation is how a connector implements an interface: the
// interface's names mapped to its own.
type Implementation struct {
	Version int               `json:"version"`
	Actions map[string]string `json:"actions,omitempty"`
	Reads   map[string]string `json:"reads,omitempty"`
	Events  map[string]string `json:"events,omitempty"`
}

// CredentialKind is the form a credential takes.
type CredentialKind string

const (
	// CredentialToken is a bearer token.
	CredentialToken CredentialKind = "token"
	// CredentialBasic is a username and a token, sent as HTTP basic auth.
	CredentialBasic CredentialKind = "basic"
)
