// Package linear is the built-in Linear connector: an issue as a ticket.
//
// It checks its login, serves the issue.get read, which returns the same
// fields as asana's task.get and jira's issue.get, so a workflow reads a
// ticket the same way from any of them, serves the issue.update action,
// which moves an issue to a state (tracker.ticket.update), serves the
// issue.comment action (tracker.ticket.comment), and watches the open
// issues assigned to you (linear.issue.assigned, linear.issue.changed and
// linear.issue.commented) and every issue created
// (linear.issue.created). It speaks Linear's GraphQL
// API.
package linear

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/connectors/builtin/ticketwatch"
)

// Version of this connector.
const Version = "0.1.0"

// DefaultAPIURL is Linear's GraphQL endpoint.
const DefaultAPIURL = "https://api.linear.app/graphql"

// Config is the connector's settings in a folder config. All optional.
type Config struct {
	// APIURL is the GraphQL endpoint. Default: https://api.linear.app/graphql.
	APIURL string `json:"api_url,omitempty"`
}

// Connector implements connectorsdk.Connector.
type Connector struct {
	HTTP *http.Client

	mu     sync.RWMutex
	apiURL string
	cred   connectorsdk.Credential
	// proxy is the core's proxy in proxy mode (UseProxy); else empty.
	proxy string
}

var (
	_ connectorsdk.Connector = (*Connector)(nil)
	_ connectorsdk.Proxied   = (*Connector)(nil)
)

// New returns a Linear connector.
func New() *Connector { return &Connector{} }

const issueGetInput = `{
  "type": "object",
  "required": ["key"],
  "additionalProperties": false,
  "properties": {
    "key": {"type": "string", "minLength": 1, "description": "an issue's URL, or its identifier such as ENG-123"}
  }
}`

// The same required fields as asana's task.get.
const issueGetOutput = `{
  "type": "object",
  "required": ["key", "url", "summary", "description", "status", "labels", "comments"],
  "properties": {
    "key":         {"type": "string", "description": "the issue's identifier, such as ENG-123"},
    "id":          {"type": "string", "description": "the issue's id, which doesn't change when it moves to another team"},
    "url":         {"type": "string"},
    "summary":     {"type": "string"},
    "description": {"type": "string", "description": "markdown; untrusted"},
    "status":      {"type": "string", "description": "the issue's workflow state, such as In Progress"},
    "completed":   {"type": "boolean", "description": "its state is done or canceled"},
    "team":        {"type": "string"},
    "project":     {"type": "string"},
    "labels":      {"type": "array", "items": {"type": "string"}},
    "assignee":    {"type": "string"},
    "blocked_by": {
      "type": "array",
      "description": "the issues that block this one",
      "items": {
        "type": "object",
        "required": ["key", "title", "url", "completed"],
        "properties": {
          "key":       {"type": "string"},
          "title":     {"type": "string"},
          "url":       {"type": "string"},
          "completed": {"type": "boolean", "description": "done or canceled"}
        }
      }
    },
    "comments": {
      "type": "array",
      "items": {
        "type": "object",
        "required": ["author", "created", "body"],
        "properties": {
          "author":  {"type": "string"},
          "created": {"type": "string"},
          "body":    {"type": "string", "description": "markdown; untrusted"}
        }
      }
    }
  }
}`

const issueUpdateInput = `{
  "type": "object",
  "required": ["key", "status"],
  "additionalProperties": false,
  "properties": {
    "key":    {"type": "string", "minLength": 1, "description": "an issue's URL, or its identifier such as ENG-123"},
    "status": {"type": "string", "enum": ["todo", "in_progress", "done", "canceled"], "description": "the kind of state to move it to; the issue's team's first state of that kind is used"}
  }
}`

const issueUpdateOutput = `{
  "type": "object",
  "required": ["key", "url", "status", "completed", "changed"],
  "properties": {
    "key":       {"type": "string", "description": "the issue's identifier, such as ENG-123"},
    "url":       {"type": "string"},
    "status":    {"type": "string", "description": "the issue's workflow state now, such as Done"},
    "completed": {"type": "boolean", "description": "its state is done or canceled"},
    "changed":   {"type": "boolean", "description": "false when it was already in a state of that kind, or the move wasn't possible"},
    "reason":    {"type": "string", "description": "why changed is false, when the issue couldn't be moved"}
  }
}`

const issueCommentInput = `{
  "type": "object",
  "required": ["key", "body"],
  "additionalProperties": false,
  "properties": {
    "key":  {"type": "string", "minLength": 1, "description": "an issue's URL, or its identifier such as ENG-123"},
    "body": {"type": "string", "minLength": 1, "description": "markdown"}
  }
}`

const issueCommentOutput = `{
  "type": "object",
  "required": ["url"],
  "properties": {
    "url": {"type": "string", "description": "the new comment's page"}
  }
}`

// What the connector watches.
const (
	QueryAssigned  = "issues.assigned"
	QueryCreated   = "issues.created"
	QueryCommented = "issues.commented"
	EventAssigned  = "linear.issue.assigned"
	EventChanged   = "linear.issue.changed"
	EventCompleted = "linear.issue.completed"
	EventCreated   = "linear.issue.created"
	EventCommented = "linear.issue.commented"
)

// The payload of its events: the ticket fields issue.get returns, without
// the comments.
const ticketSchema = `{
  "type": "object",
  "required": ["key", "id", "url", "summary", "description", "status", "labels"],
  "properties": {
    "key":         {"type": "string", "description": "the issue's identifier, such as ENG-123"},
    "id":          {"type": "string", "description": "the issue's id, which doesn't change when it moves to another team"},
    "url":         {"type": "string", "description": "the issue's link"},
    "summary":     {"type": "string", "description": "its title"},
    "description": {"type": "string", "description": "its description, markdown; untrusted"},
    "status":      {"type": "string", "description": "its workflow state"},
    "labels":      {"type": "array", "items": {"type": "string"}, "description": "its labels"},
    "assignee":    {"type": "string", "description": "who it's assigned to"},
    "team":        {"type": "string", "description": "its team"},
    "project":     {"type": "string", "description": "its project"}
  }
}`

const ticketExample = `{
  "key": "ENG-123",
  "id": "9c2f7a52-3b1e-4d0a-8f67-2a1b3c4d5e6f",
  "url": "https://linear.app/acme/issue/ENG-123/add-rate-limiting-to-login",
  "summary": "Add rate limiting to /login",
  "description": "Five failed attempts a minute per address, then 429.",
  "status": "Todo",
  "labels": ["agent-ready"],
  "assignee": "Sam Rivera",
  "team": "Engineering",
  "project": "Website"
}`

// A change's payload also lists the fields that changed.
var changedSchema, changedExample = ticketwatch.ChangedSchema(ticketSchema, ticketExample, "labels")

// A comment event's payload also lists the new comments.
var commentedSchema, commentedExample = ticketwatch.CommentedSchema(ticketSchema, ticketExample,
	ticketwatch.Comment{Author: "Dana", Created: "2026-12-01T11:00:00.000Z", Body: "Use encoding/json, no new dependency."})

// Manifest describes the connector.
func (c *Connector) Manifest() connectorsdk.Manifest {
	return connectorsdk.Manifest{
		Name:     "linear",
		Version:  Version,
		Protocol: connectorsdk.ProtocolVersion,
		Resources: map[string]connectorsdk.Resource{
			"issue": {Ref: "linear:{id}", RefRegex: "^linear:" + strings.TrimPrefix(uuidPattern.String(), "^"), Noun: "issue", NounPlural: "issues", Resolve: "issue.get"},
		},
		Implements: map[string]connectorsdk.Implementation{
			connectorsdk.Tracker: {
				Version: 1,
				Actions: map[string]string{"ticket.update": ActIssueUpdate, "ticket.comment": ActIssueComment},
				Reads:   map[string]string{"ticket.get": "issue.get"},
				Events: map[string]string{
					"ticket.assigned": EventAssigned, "ticket.changed": EventChanged, "ticket.completed": EventCompleted,
					"ticket.created": EventCreated, "ticket.commented": EventCommented,
				},
			},
		},
		Display: connectorsdk.Display{
			Label: "Linear",
			Credential: connectorsdk.CredentialHelp{
				Help:     "A personal API key.",
				TokenURL: "https://linear.app/settings/account/security",
				Steps: []string{
					"Open https://linear.app/settings/account/security, signed in as the account whose issues Minimill should work on.",
					"Under Personal API keys, click New API key and name it minimill.",
					"Give it Read and Write access, and only the teams Minimill should see if you like. Write lets workflows move issues to another state.",
					"Copy the key: Linear shows it only once. Paste it into Token above.",
				},
				EnvName: "LINEAR_API_KEY",
				RefHint: "op://vault/linear/api-key",
			},
		},
		// api_url's host is Linear's too, so a proxy forwards to it.
		Match: connectorsdk.Match{URLs: []string{"https://linear.app/"}, ConfigURL: "api_url"},
		Events: map[string]connectorsdk.EventDef{
			EventAssigned: {
				Resource: "issue", Query: QueryAssigned, PayloadSchema: json.RawMessage(ticketSchema), Example: json.RawMessage(ticketExample),
				Description: "An issue is newly assigned to you, or created assigned to you.",
			},
			EventChanged: {
				Resource: "issue", Query: QueryAssigned, PayloadSchema: changedSchema, Example: changedExample,
				Description: "An open issue assigned to you changed: its title, description, labels, state, team or project.",
			},
			EventCompleted: {
				Resource: "issue", PayloadSchema: json.RawMessage(ticketSchema), Example: json.RawMessage(ticketExample),
				Description: "A watched issue is done or canceled, whoever it is assigned to. Reported at once if it already is.",
			},
			EventCreated: {
				Resource: "issue", Query: QueryCreated, PayloadSchema: json.RawMessage(ticketSchema), Example: json.RawMessage(ticketExample),
				Description: "An issue is created, in any team or project you can see, whoever it is assigned to. One created and completed between two checks is still reported.",
			},
			EventCommented: {
				Resource: "issue", Query: QueryCommented, PayloadSchema: commentedSchema, Example: commentedExample,
				Description: "New comments on an open issue assigned to you, in one event per issue per check. Comments Minimill posted aren't reported.",
			},
		},
		Queries: map[string]connectorsdk.Operation{
			QueryAssigned: {
				Description: "The open issues assigned to you: not done and not canceled.",
				InputSchema: json.RawMessage(`{"type": "object"}`),
			},
			QueryCreated: {
				Description: "Every issue you can see, by when it was created.",
				InputSchema: json.RawMessage(`{"type": "object"}`),
			},
			QueryCommented: {
				Description: "The open issues assigned to you, with their comments.",
				InputSchema: json.RawMessage(`{"type": "object"}`),
			},
		},
		Actions: map[string]connectorsdk.Operation{
			ActIssueComment: {
				Description:  "Add a comment to an issue, as the account the connector uses. A hidden note marks it as Minimill's own.",
				InputSchema:  json.RawMessage(issueCommentInput),
				OutputSchema: json.RawMessage(issueCommentOutput),
				Outward:      true,
			},
			ActIssueUpdate: {
				Description:  "Move an issue to a kind of state: todo, in_progress, done or canceled. Its team's first state of that kind is used.",
				InputSchema:  json.RawMessage(issueUpdateInput),
				OutputSchema: json.RawMessage(issueUpdateOutput),
				Outward:      true,
			},
		},
		Reads: map[string]connectorsdk.Operation{
			"issue.get": {
				Description:  "Fetch an issue with its description and comments.",
				InputSchema:  json.RawMessage(issueGetInput),
				OutputSchema: json.RawMessage(issueGetOutput),
				Agent:        true,
			},
		},
		Auth:         []connectorsdk.CredentialKind{connectorsdk.CredentialToken},
		AuthMode:     "direct",
		Hosts:        []string{"api.linear.app"},
		Capabilities: []string{"poll"},
	}
}

// Initialize configures the API endpoint and credential.
func (c *Connector) Initialize(_ context.Context, raw json.RawMessage, cred *connectorsdk.Credential) error {
	var cfg Config
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "linear config: %v", err)
		}
	}
	if cfg.APIURL == "" {
		cfg.APIURL = DefaultAPIURL
	}
	if u, err := url.Parse(cfg.APIURL); err != nil || u.Scheme == "" || u.Host == "" {
		return connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "linear config: api_url must be a URL such as %s", DefaultAPIURL)
	}
	if cred == nil || cred.Token == "" {
		return connectorsdk.Errorf(connectorsdk.ErrUnauthorized, "linear needs a credential: a personal API key")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// In proxy mode api_url stays the upstream; calls go to it through
	// the proxy.
	endpoint := cfg.APIURL
	if c.proxy != "" {
		var err error
		if endpoint, err = connectorsdk.ProxyURL(c.proxy, cfg.APIURL); err != nil {
			return connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "linear api_url: %v", err)
		}
	}
	c.cred = *cred
	c.apiURL = endpoint
	return nil
}

// UseProxy sends the API calls through the core's proxy.
func (c *Connector) UseProxy(baseURL string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.proxy = baseURL
	return nil
}

// UpdateCredential replaces the credential.
func (c *Connector) UpdateCredential(cred connectorsdk.Credential) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cred = cred
	return nil
}

// Check verifies the key by fetching the current user.
func (c *Connector) Check(ctx context.Context) (connectorsdk.CheckResult, error) {
	var out struct {
		Viewer struct {
			Name  string `json:"name"`
			Email string `json:"email"`
		} `json:"viewer"`
	}
	err := c.query(ctx, `query { viewer { name email } }`, nil, &out)
	return connectorsdk.CheckResult{Account: connectorsdk.AccountName(out.Viewer.Name, out.Viewer.Email)}, err
}

// The connector's actions.
const (
	// ActIssueUpdate moves an issue to another state.
	ActIssueUpdate = "issue.update"
	// ActIssueComment adds a comment to an issue.
	ActIssueComment = "issue.comment"
)

// Act serves actions.
func (c *Connector) Act(ctx context.Context, name string, input json.RawMessage, _ string) (any, error) {
	switch name {
	case ActIssueUpdate:
		var in struct {
			Key    string `json:"key"`
			Status string `json:"status"`
		}
		if err := json.Unmarshal(input, &in); err != nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "issue.update: %v", err)
		}
		id, ok := ParseIssue(in.Key)
		if !ok {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "issue.update: %q is not a Linear issue URL, identifier or id", in.Key)
		}
		stateType, ok := stateTypes[in.Status]
		if !ok {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "issue.update: status %q; it must be one of todo, in_progress, done, canceled", in.Status)
		}
		return c.updateIssue(ctx, id, stateType)
	case ActIssueComment:
		var in struct {
			Key  string `json:"key"`
			Body string `json:"body"`
		}
		if err := json.Unmarshal(input, &in); err != nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "issue.comment: %v", err)
		}
		id, ok := ParseIssue(in.Key)
		if !ok {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "issue.comment: %q is not a Linear issue URL, identifier or id", in.Key)
		}
		return c.commentIssue(ctx, id, in.Body)
	}
	return nil, connectorsdk.Errorf(connectorsdk.ErrUnsupported, "linear has no action %q", name)
}

// Read serves reads.
func (c *Connector) Read(ctx context.Context, name string, input json.RawMessage) (any, error) {
	switch name {
	case "issue.get":
		var in struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal(input, &in); err != nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "issue.get: %v", err)
		}
		id, ok := ParseIssue(in.Key)
		if !ok {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "issue.get: %q is not a Linear issue URL, identifier or id", in.Key)
		}
		return c.getIssue(ctx, id)
	}
	return nil, connectorsdk.Errorf(connectorsdk.ErrUnsupported, "linear has no read %q", name)
}

var (
	identifierPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*-[0-9]+$`)
	uuidPattern       = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// ParseIssue extracts what Linear's issue query takes from an identifier
// (ENG-123), an issue's id (a UUID) or an issue URL:
//
//	https://linear.app/<workspace>/issue/ENG-123[/<title-slug>]
func ParseIssue(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if identifierPattern.MatchString(s) {
		return strings.ToUpper(s), true
	}
	if uuidPattern.MatchString(s) {
		return strings.ToLower(s), true
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return "", false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "issue" && identifierPattern.MatchString(parts[i+1]) {
			return strings.ToUpper(parts[i+1]), true
		}
	}
	return "", false
}

// Issue is the output of issue.get.
type Issue struct {
	Key         string    `json:"key"`
	ID          string    `json:"id"`
	URL         string    `json:"url"`
	Summary     string    `json:"summary"`
	Description string    `json:"description"`
	Status      string    `json:"status"`
	Completed   bool      `json:"completed"`
	Team        string    `json:"team,omitempty"`
	Project     string    `json:"project,omitempty"`
	Labels      []string  `json:"labels"`
	Assignee    string    `json:"assignee,omitempty"`
	BlockedBy   []Blocker `json:"blocked_by"`
	Comments    []Comment `json:"comments"`
}

// Blocker is an issue that blocks another.
type Blocker struct {
	Key       string `json:"key"`
	Title     string `json:"title"`
	URL       string `json:"url"`
	Completed bool   `json:"completed"`
}

// Comment is a comment on an issue.
type Comment struct {
	Author  string `json:"author"`
	Created string `json:"created"`
	Body    string `json:"body"`
}

// Ticket is the payload of the connector's events.
type Ticket struct {
	Key         string   `json:"key"`
	ID          string   `json:"id"`
	URL         string   `json:"url"`
	Summary     string   `json:"summary"`
	Description string   `json:"description"`
	Status      string   `json:"status"`
	Labels      []string `json:"labels"`
	Assignee    string   `json:"assignee,omitempty"`
	Team        string   `json:"team,omitempty"`
	Project     string   `json:"project,omitempty"`
}

type named struct {
	Name string `json:"name"`
}

type apiIssue struct {
	ID          string  `json:"id"`
	Identifier  string  `json:"identifier"`
	Title       string  `json:"title"`
	Description *string `json:"description"`
	URL         string  `json:"url"`
	UpdatedAt   string  `json:"updatedAt"`
	CreatedAt   string  `json:"createdAt"`
	State       *struct {
		Name string `json:"name"`
		Type string `json:"type"`
	} `json:"state"`
	Labels struct {
		Nodes []named `json:"nodes"`
	} `json:"labels"`
	Assignee *named `json:"assignee"`
	Team     *named `json:"team"`
	Project  *named `json:"project"`
	// Comments are only there when the query asks for them.
	Comments struct {
		Nodes []struct {
			ID        string `json:"id"`
			Body      string `json:"body"`
			CreatedAt string `json:"createdAt"`
			User      *named `json:"user"`
		} `json:"nodes"`
	} `json:"comments"`
}

// issueFields are the fields an issue's ticket needs.
const issueFields = `id identifier title description url updatedAt
  state { name type } labels(first: 50) { nodes { name } }
  assignee { name } team { name } project { name }`

// Workflow state types that mean the issue is finished.
var closedStates = []string{"completed", "canceled"}

const assignedQuery = `query Assigned($after: String) {
  viewer {
    assignedIssues(first: 50, after: $after, filter: {state: {type: {nin: ["completed", "canceled"]}}}) {
      nodes { ` + issueFields + ` }
      pageInfo { hasNextPage endCursor }
    }
  }
}`

// maxListed bounds a poll's listing; past it, the listing is incomplete.
const maxListed = 1000

// Poll implements connectorsdk.Poller: it lists the open issues assigned to you
// and compares them with what the last poll saw (package ticketwatch).
// A resource watch on one issue reports it once it is done or canceled.
// The cursor keeps one entry per watch.
func (c *Connector) Poll(ctx context.Context, watches []connectorsdk.Watch, cursor json.RawMessage) (connectorsdk.PollResult, error) {
	last, err := ticketwatch.ByWatch(cursor, QueryAssigned)
	if err != nil {
		return connectorsdk.PollResult{}, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "linear: %v", err)
	}
	events := []connectorsdk.Event{}
	next := ticketwatch.Watches{}
	if wanted := ticketwatch.Wanted(watches, QueryAssigned); len(wanted) > 0 {
		cur := slices.ContainsFunc(watches, func(w connectorsdk.Watch) bool { return w.Current })
		evs, nextCursor, err := c.pollAssigned(ctx, wanted, cur, last[QueryAssigned])
		if err != nil {
			return connectorsdk.PollResult{}, err
		}
		events = append(events, evs...)
		next[QueryAssigned] = nextCursor // what matches now leaves it as it was
		if cur && last[QueryAssigned] == nil {
			delete(next, QueryAssigned)
		}
	}
	// The creation and comment watches have nothing to say about what
	// matches now.
	for _, q := range []string{QueryCreated, QueryCommented} {
		if !slices.ContainsFunc(watches, func(w connectorsdk.Watch) bool {
			return w.Query == q && !w.Current && len(w.Events) > 0
		}) {
			continue
		}
		poll := c.pollCreated
		if q == QueryCommented {
			poll = c.pollCommented
		}
		evs, cur, err := poll(ctx, last[q])
		if err != nil {
			return connectorsdk.PollResult{}, err
		}
		events = append(events, evs...)
		next[q] = cur
	}
	evs, err := c.pollWatched(ctx, watches, last, next)
	if err != nil {
		return connectorsdk.PollResult{}, err
	}
	events = append(events, evs...)
	out, err := next.Cursor()
	if err != nil {
		return connectorsdk.PollResult{}, err
	}
	return connectorsdk.PollResult{Events: events, Cursor: out}, nil
}

// issuesPerQuery caps the issues one query asks for.
const issuesPerQuery = 50

const issuesQuery = `query Issues($ids: [ID!], $first: Int) {
  issues(first: $first, filter: {id: {in: $ids}}) {
    nodes { ` + issueFields + ` }
  }
}`

// pollWatched reports the watched issues that are done, one request for
// every issuesPerQuery of them. An issue that is gone is forgotten. Each
// watch's new cursor is added to next.
func (c *Connector) pollWatched(ctx context.Context, watches []connectorsdk.Watch, last, next ticketwatch.Watches) ([]connectorsdk.Event, error) {
	var ws []connectorsdk.Watch
	for _, w := range watches {
		if id, ok := strings.CutPrefix(w.Resource, "linear:"); ok && uuidPattern.MatchString(id) {
			ws = append(ws, w)
		}
	}
	var events []connectorsdk.Event
	for start := 0; start < len(ws); start += issuesPerQuery {
		chunk := ws[start:min(start+issuesPerQuery, len(ws))]
		ids := make([]string, len(chunk))
		for i, w := range chunk {
			ids[i] = strings.ToLower(strings.TrimPrefix(w.Resource, "linear:"))
		}
		var got struct {
			Issues struct {
				Nodes []apiIssue `json:"nodes"`
			} `json:"issues"`
		}
		if err := c.query(ctx, issuesQuery, map[string]any{"ids": ids, "first": len(ids)}, &got); err != nil {
			return nil, err
		}
		byID := map[string]apiIssue{}
		for _, is := range got.Issues.Nodes {
			byID[strings.ToLower(is.ID)] = is
		}
		for i, w := range chunk {
			is, ok := byID[ids[i]]
			if !ok {
				continue
			}
			tk := ticketOf(is)
			updated, _ := time.Parse(time.RFC3339Nano, is.UpdatedAt)
			evs, cur, err := ticketwatch.Completed("linear", EventCompleted, w, ticketwatch.Done{
				Completed: tk.Completed, Updated: updated, Links: links(tk.URL), Payload: ticketPayload(tk),
			}, last[w.ID])
			if err != nil {
				return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "linear: %v", err)
			}
			events = append(events, evs...)
			next[w.ID] = cur
		}
	}
	return events, nil
}

func ticketPayload(tk Issue) Ticket {
	return Ticket{Key: tk.Key, ID: tk.ID, URL: tk.URL, Summary: tk.Summary, Description: tk.Description,
		Status: tk.Status, Labels: tk.Labels, Assignee: tk.Assignee, Team: tk.Team, Project: tk.Project}
}

// listAssigned runs a query of the open issues assigned to you, page by
// page. It is complete unless the listing was cut short.
func (c *Connector) listAssigned(ctx context.Context, q string) ([]apiIssue, bool, error) {
	var out []apiIssue
	after := ""
	for {
		vars := map[string]any{}
		if after != "" {
			vars["after"] = after
		}
		var page struct {
			Viewer struct {
				AssignedIssues struct {
					Nodes    []apiIssue `json:"nodes"`
					PageInfo struct {
						HasNextPage bool   `json:"hasNextPage"`
						EndCursor   string `json:"endCursor"`
					} `json:"pageInfo"`
				} `json:"assignedIssues"`
			} `json:"viewer"`
		}
		if err := c.query(ctx, q, vars, &page); err != nil {
			return nil, false, err
		}
		got := page.Viewer.AssignedIssues
		out = append(out, got.Nodes...)
		if !got.PageInfo.HasNextPage || got.PageInfo.EndCursor == "" {
			return out, true, nil
		}
		if len(out) >= maxListed {
			return out, false, nil
		}
		after = got.PageInfo.EndCursor
	}
}

// pollCommented lists the open issues assigned to you with their comments
// and reports the new ones (package ticketwatch).
func (c *Connector) pollCommented(ctx context.Context, cursor json.RawMessage) ([]connectorsdk.Event, json.RawMessage, error) {
	nodes, complete, err := c.listAssigned(ctx, commentedQuery)
	if err != nil {
		return nil, nil, err
	}
	var items []ticketwatch.Commented
	for _, is := range nodes {
		tk := ticketOf(is)
		if tk.Completed {
			continue
		}
		updated, _ := time.Parse(time.RFC3339Nano, is.UpdatedAt)
		it := ticketwatch.Commented{Key: tk.ID, Updated: updated, Resource: "linear:" + tk.ID, Links: links(tk.URL), Payload: ticketPayload(tk)}
		for _, cm := range is.Comments.Nodes {
			author := ""
			if cm.User != nil {
				author = cm.User.Name
			}
			it.Comments = append(it.Comments, ticketwatch.Comment{ID: cm.ID, Author: author, Created: cm.CreatedAt, Body: cm.Body})
		}
		items = append(items, it)
	}
	events, next, err := ticketwatch.Comments("linear", EventCommented, "", complete, items, cursor)
	if err != nil {
		return nil, nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "linear: %v", err)
	}
	if events == nil {
		events = []connectorsdk.Event{}
	}
	return events, next, nil
}

const commentedQuery = `query Commented($after: String) {
  viewer {
    assignedIssues(first: 50, after: $after, filter: {state: {type: {nin: ["completed", "canceled"]}}}) {
      nodes { ` + issueFields + `
        comments(first: 100) { nodes { id body createdAt user { name } } }
      }
      pageInfo { hasNextPage endCursor }
    }
  }
}`

// createdCursor is where the creation watch stopped: the newest creation
// time it saw, and the ids of the issues created at that time.
type createdCursor struct {
	Started bool      `json:"started"`
	Since   time.Time `json:"since"`
	IDs     []string  `json:"ids,omitempty"`
}

const createdQuery = `query Created($first: Int, $after: String, $since: DateTimeOrDuration!) {
  issues(first: $first, after: $after, orderBy: createdAt, filter: {createdAt: {gte: $since}}) {
    nodes { createdAt ` + issueFields + ` }
    pageInfo { hasNextPage endCursor }
  }
}`

// pollCreated reports the issues created since the last poll, whatever
// their state or assignee. The first poll only records the newest.
func (c *Connector) pollCreated(ctx context.Context, raw json.RawMessage) ([]connectorsdk.Event, json.RawMessage, error) {
	var last createdCursor
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &last); err != nil {
			return nil, nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "linear: reading the cursor: %v", err)
		}
	}
	var got []apiIssue
	after := ""
	for {
		// The first poll only needs the newest issue.
		vars := map[string]any{"since": last.Since.UTC().Format(time.RFC3339Nano), "first": issuesPerQuery}
		if !last.Started {
			vars["first"] = 1
		}
		if after != "" {
			vars["after"] = after
		}
		var page struct {
			Issues struct {
				Nodes    []apiIssue `json:"nodes"`
				PageInfo struct {
					HasNextPage bool   `json:"hasNextPage"`
					EndCursor   string `json:"endCursor"`
				} `json:"pageInfo"`
			} `json:"issues"`
		}
		if err := c.query(ctx, createdQuery, vars, &page); err != nil {
			return nil, nil, err
		}
		got = append(got, page.Issues.Nodes...)
		if !last.Started || !page.Issues.PageInfo.HasNextPage || page.Issues.PageInfo.EndCursor == "" || len(got) >= maxListed {
			break
		}
		after = page.Issues.PageInfo.EndCursor
	}
	type made struct {
		is apiIssue
		at time.Time
	}
	var fresh []made
	next := createdCursor{Started: true, Since: last.Since, IDs: last.IDs}
	for _, is := range got {
		at, err := time.Parse(time.RFC3339Nano, is.CreatedAt)
		if err != nil {
			continue
		}
		at = at.UTC()
		if last.Started && at.Equal(last.Since) && slices.Contains(last.IDs, is.ID) {
			continue
		}
		fresh = append(fresh, made{is, at})
	}
	slices.SortFunc(fresh, func(a, b made) int {
		if d := a.at.Compare(b.at); d != 0 {
			return d
		}
		return strings.Compare(a.is.ID, b.is.ID)
	})
	var events []connectorsdk.Event
	for _, m := range fresh {
		switch {
		case m.at.After(next.Since):
			next.Since, next.IDs = m.at, []string{m.is.ID}
		case m.at.Equal(next.Since):
			next.IDs = append(next.IDs, m.is.ID)
		}
		tk := ticketOf(m.is)
		payload, err := json.Marshal(ticketPayload(tk))
		if err != nil {
			return nil, nil, err
		}
		if last.Started {
			events = append(events, connectorsdk.Event{
				ID: "linear:" + tk.ID + ":created", Type: EventCreated, Resource: "linear:" + tk.ID,
				OccurredAt: m.at, Links: links(tk.URL), Payload: payload,
			})
		}
	}
	if events == nil {
		events = []connectorsdk.Event{}
	}
	out, err := json.Marshal(next)
	return events, out, err
}

// pollAssigned lists the open issues assigned to you and compares them
// with what the last poll saw.
func (c *Connector) pollAssigned(ctx context.Context, wanted map[string]bool, cur bool, cursor json.RawMessage) ([]connectorsdk.Event, json.RawMessage, error) {
	var items []ticketwatch.Item
	nodes, complete, err := c.listAssigned(ctx, assignedQuery)
	if err != nil {
		return nil, nil, err
	}
	for _, is := range nodes {
		tk := ticketOf(is)
		if tk.Completed {
			continue
		}
		updated, _ := time.Parse(time.RFC3339Nano, is.UpdatedAt)
		// Keyed by id: an identifier changes when the issue moves
		// to another team.
		items = append(items, ticketwatch.Item{
			Key: tk.ID, Updated: updated, Resource: "linear:" + tk.ID, Links: links(tk.URL),
			Payload: ticketPayload(tk),
		})
	}
	events, next, err := ticketwatch.Diff(ticketwatch.Spec{IDPrefix: "linear", TypePrefix: "linear.issue", Complete: complete, Current: cur}, items, cursor, wanted)
	if err != nil {
		return nil, nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "linear: %v", err)
	}
	if events == nil {
		events = []connectorsdk.Event{}
	}
	return events, next, nil
}

func links(u string) []string {
	if u == "" {
		return nil
	}
	return []string{u}
}

const issueQuery = `query Issue($id: String!) {
  issue(id: $id) {
    ` + issueFields + `
    comments(first: 100) { nodes { body createdAt user { name } } }
    inverseRelations(first: 100) { nodes { type issue { identifier title url state { type } } } }
  }
}`

func (c *Connector) getIssue(ctx context.Context, id string) (Issue, error) {
	var out struct {
		Issue *struct {
			apiIssue
			Comments struct {
				Nodes []struct {
					Body      string `json:"body"`
					CreatedAt string `json:"createdAt"`
					User      *named `json:"user"`
				} `json:"nodes"`
			} `json:"comments"`
			// A relation of type "blocks" points from the blocker to
			// this issue, so it is an inverse relation here.
			InverseRelations struct {
				Nodes []struct {
					Type  string `json:"type"`
					Issue *struct {
						Identifier string `json:"identifier"`
						Title      string `json:"title"`
						URL        string `json:"url"`
						State      *struct {
							Type string `json:"type"`
						} `json:"state"`
					} `json:"issue"`
				} `json:"nodes"`
			} `json:"inverseRelations"`
		} `json:"issue"`
	}
	if err := c.query(ctx, issueQuery, map[string]any{"id": id}, &out); err != nil {
		return Issue{}, err
	}
	if out.Issue == nil {
		return Issue{}, connectorsdk.Errorf(connectorsdk.ErrNotFound, "linear: no issue %s", id)
	}
	is := ticketOf(out.Issue.apiIssue)
	for _, cm := range out.Issue.Comments.Nodes {
		author := ""
		if cm.User != nil {
			author = cm.User.Name
		}
		is.Comments = append(is.Comments, Comment{Author: author, Created: cm.CreatedAt, Body: cm.Body})
	}
	for _, r := range out.Issue.InverseRelations.Nodes {
		if r.Type != "blocks" || r.Issue == nil {
			continue
		}
		b := Blocker{Key: r.Issue.Identifier, Title: r.Issue.Title, URL: r.Issue.URL}
		b.Completed = r.Issue.State != nil && slices.Contains(closedStates, r.Issue.State.Type)
		is.BlockedBy = append(is.BlockedBy, b)
	}
	// Oldest first, like the other trackers' comments.
	slices.SortStableFunc(is.Comments, func(a, b Comment) int { return strings.Compare(a.Created, b.Created) })
	return is, nil
}

// ticketOf maps an issue to issue.get's fields, without comments.
func ticketOf(is apiIssue) Issue {
	out := Issue{
		Key:       is.Identifier,
		ID:        is.ID,
		URL:       is.URL,
		Summary:   is.Title,
		Labels:    []string{},
		Comments:  []Comment{},
		BlockedBy: []Blocker{},
		Status:    "open",
	}
	if is.Description != nil {
		out.Description = *is.Description
	}
	if is.State != nil {
		out.Status = is.State.Name
		out.Completed = slices.Contains(closedStates, is.State.Type)
	}
	for _, l := range is.Labels.Nodes {
		out.Labels = append(out.Labels, l.Name)
	}
	if is.Assignee != nil {
		out.Assignee = is.Assignee.Name
	}
	if is.Team != nil {
		out.Team = is.Team.Name
	}
	if is.Project != nil {
		out.Project = is.Project.Name
	}
	return out
}

// stateTypes maps ticket.update's statuses to Linear's workflow state
// types. Linear's other types, backlog and triage, have no status.
var stateTypes = map[string]string{
	"todo":        "unstarted",
	"in_progress": "started",
	"done":        "completed",
	"canceled":    "canceled",
}

// IssueUpdate is the output of issue.update.
type IssueUpdate struct {
	Key       string `json:"key"`
	URL       string `json:"url"`
	Status    string `json:"status"`
	Completed bool   `json:"completed"`
	Changed   bool   `json:"changed"`
	// Reason says why Changed is false when the move wasn't possible.
	Reason string `json:"reason,omitempty"`
}

type apiState struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Type     string  `json:"type"`
	Position float64 `json:"position"`
}

const issueStatesQuery = `query IssueStates($id: String!) {
  issue(id: $id) {
    id identifier url state { id name type }
    team { states(first: 100) { nodes { id name type position } } }
  }
}`

const issueUpdateMutation = `mutation IssueUpdate($id: String!, $stateId: String!) {
  issueUpdate(id: $id, input: {stateId: $stateId}) {
    success
    issue { identifier url state { name type } }
  }
}`

// updateIssue moves an issue to its team's first state of a type, by
// position (the order Linear shows them in). An issue already in a state
// of that type stays where it is, so a retry changes nothing.
func (c *Connector) updateIssue(ctx context.Context, id, stateType string) (IssueUpdate, error) {
	var got struct {
		Issue *struct {
			ID         string    `json:"id"`
			Identifier string    `json:"identifier"`
			URL        string    `json:"url"`
			State      *apiState `json:"state"`
			Team       *struct {
				States struct {
					Nodes []apiState `json:"nodes"`
				} `json:"states"`
			} `json:"team"`
		} `json:"issue"`
	}
	if err := c.query(ctx, issueStatesQuery, map[string]any{"id": id}, &got); err != nil {
		return IssueUpdate{}, err
	}
	is := got.Issue
	if is == nil {
		return IssueUpdate{}, connectorsdk.Errorf(connectorsdk.ErrNotFound, "linear: no issue %s", id)
	}
	if is.State != nil && is.State.Type == stateType {
		return IssueUpdate{Key: is.Identifier, URL: is.URL, Status: is.State.Name,
			Completed: slices.Contains(closedStates, is.State.Type)}, nil
	}
	var target *apiState
	if is.Team != nil {
		for i, st := range is.Team.States.Nodes {
			if st.Type == stateType && (target == nil || st.Position < target.Position) {
				target = &is.Team.States.Nodes[i]
			}
		}
	}
	if target == nil {
		return IssueUpdate{Key: is.Identifier, URL: is.URL, Status: stateName(is.State),
			Reason: fmt.Sprintf("%s's team has no state of type %s", is.Identifier, stateType)}, nil
	}
	var upd struct {
		IssueUpdate struct {
			Success bool `json:"success"`
			Issue   *struct {
				Identifier string    `json:"identifier"`
				URL        string    `json:"url"`
				State      *apiState `json:"state"`
			} `json:"issue"`
		} `json:"issueUpdate"`
	}
	refused := func(reason string) IssueUpdate {
		return IssueUpdate{Key: is.Identifier, URL: is.URL, Status: stateName(is.State), Reason: reason}
	}
	if err := c.query(ctx, issueUpdateMutation, map[string]any{"id": is.ID, "stateId": target.ID}, &upd); err != nil {
		// Linear refuses a move its workflow or the key's access forbids.
		// That leaves the issue as it is; other errors may be retried.
		if k := connectorsdk.KindOf(err); k == connectorsdk.ErrInvalidInput || k == connectorsdk.ErrNotFound {
			return refused(err.Error()), nil
		}
		return IssueUpdate{}, err
	}
	if !upd.IssueUpdate.Success {
		return refused(fmt.Sprintf("Linear didn't move %s to %s", is.Identifier, target.Name)), nil
	}
	out := IssueUpdate{Key: is.Identifier, URL: is.URL, Status: target.Name,
		Completed: slices.Contains(closedStates, target.Type), Changed: true}
	if u := upd.IssueUpdate.Issue; u != nil && u.State != nil {
		out.Key, out.URL, out.Status = u.Identifier, u.URL, u.State.Name
		out.Completed = slices.Contains(closedStates, u.State.Type)
	}
	return out, nil
}

func stateName(s *apiState) string {
	if s == nil {
		return ""
	}
	return s.Name
}

const issueIDQuery = `query IssueID($id: String!) { issue(id: $id) { id url } }`

const commentCreateMutation = `mutation CommentCreate($issueId: String!, $body: String!) {
  commentCreate(input: {issueId: $issueId, body: $body}) { success comment { url } }
}`

// commentIssue adds a comment to an issue. A hidden note at the end marks
// it as Minimill's own, so the comment watch skips it (package
// ticketwatch). Linear keeps the note in the comment's body and doesn't
// show it.
func (c *Connector) commentIssue(ctx context.Context, id, body string) (map[string]string, error) {
	var found struct {
		Issue *struct {
			ID  string `json:"id"`
			URL string `json:"url"`
		} `json:"issue"`
	}
	if err := c.query(ctx, issueIDQuery, map[string]any{"id": id}, &found); err != nil {
		return nil, err
	}
	if found.Issue == nil {
		return nil, connectorsdk.Errorf(connectorsdk.ErrNotFound, "linear: no issue %s", id)
	}
	var out struct {
		CommentCreate struct {
			Success bool `json:"success"`
			Comment *struct {
				URL string `json:"url"`
			} `json:"comment"`
		} `json:"commentCreate"`
	}
	vars := map[string]any{"issueId": found.Issue.ID, "body": ticketwatch.WithMarker(body)}
	if err := c.query(ctx, commentCreateMutation, vars, &out); err != nil {
		return nil, err
	}
	if !out.CommentCreate.Success {
		return nil, connectorsdk.Errorf(connectorsdk.ErrUnavailable, "linear: commenting on %s failed", id)
	}
	url := found.Issue.URL
	if cm := out.CommentCreate.Comment; cm != nil && cm.URL != "" {
		url = cm.URL
	}
	return map[string]string{"url": url}, nil
}

type gqlError struct {
	Message    string `json:"message"`
	Extensions struct {
		Code                   string `json:"code"`
		Type                   string `json:"type"`
		UserPresentableMessage string `json:"userPresentableMessage"`
	} `json:"extensions"`
}

// query runs a GraphQL query and decodes its data into out. Linear
// answers most errors, a bad key and rate limits included, with a 400
// and a GraphQL error whose code says what went wrong.
func (c *Connector) query(ctx context.Context, q string, vars map[string]any, out any) error {
	c.mu.RLock()
	endpoint, token := c.apiURL, c.cred.Token
	c.mu.RUnlock()
	body, err := json.Marshal(map[string]any{"query": q, "variables": vars})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "%v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "minimill")
	// A personal API key goes in as it is; an OAuth token as a bearer.
	// In proxy mode the token is a placeholder, so it goes in as it is.
	if strings.HasPrefix(token, "lin_oauth_") {
		req.Header.Set("Authorization", "Bearer "+token)
	} else {
		req.Header.Set("Authorization", token)
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return connectorsdk.Errorf(connectorsdk.ErrUnavailable, "Linear: %v", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return connectorsdk.Errorf(connectorsdk.ErrUnavailable, "Linear: reading response: %v", err)
	}
	var res struct {
		Data   json.RawMessage `json:"data"`
		Errors []gqlError      `json:"errors"`
	}
	decodeErr := json.Unmarshal(data, &res)
	if len(res.Errors) > 0 {
		return errorOf(resp, res.Errors)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return statusError(resp, data)
	}
	if decodeErr != nil {
		return connectorsdk.Errorf(connectorsdk.ErrUnavailable, "Linear: decoding response: %v", decodeErr)
	}
	if err := json.Unmarshal(res.Data, out); err != nil {
		return connectorsdk.Errorf(connectorsdk.ErrUnavailable, "Linear: decoding response: %v", err)
	}
	return nil
}

// errorOf maps Linear's GraphQL errors to a connector error.
func errorOf(resp *http.Response, errs []gqlError) error {
	msgs := make([]string, 0, len(errs))
	for _, e := range errs {
		m := e.Message
		if e.Extensions.UserPresentableMessage != "" && e.Extensions.UserPresentableMessage != m {
			m += " (" + e.Extensions.UserPresentableMessage + ")"
		}
		msgs = append(msgs, m)
	}
	msg := "Linear: " + strings.Join(msgs, "; ")
	e := errs[0]
	switch {
	case e.Extensions.Code == "RATELIMITED" || resp.StatusCode == http.StatusTooManyRequests:
		return &connectorsdk.Error{Kind: connectorsdk.ErrRateLimited, Message: msg, RetryAfter: retryAfter(resp)}
	case e.Extensions.Code == "AUTHENTICATION_ERROR" || resp.StatusCode == http.StatusUnauthorized:
		return &connectorsdk.Error{Kind: connectorsdk.ErrUnauthorized, Message: msg}
	case e.Extensions.Code == "FORBIDDEN" || resp.StatusCode == http.StatusForbidden:
		// The key works but can't see it: re-resolving won't help.
		return &connectorsdk.Error{Kind: connectorsdk.ErrInvalidInput, Message: msg + " (the API key may lack access)"}
	case strings.Contains(strings.ToLower(e.Message), "not found"):
		return &connectorsdk.Error{Kind: connectorsdk.ErrNotFound, Message: msg}
	case resp.StatusCode >= 500:
		return &connectorsdk.Error{Kind: connectorsdk.ErrUnavailable, Message: msg, RetryAfter: retryAfter(resp)}
	default:
		return &connectorsdk.Error{Kind: connectorsdk.ErrInvalidInput, Message: msg}
	}
}

// statusError maps an HTTP failure without GraphQL errors.
func statusError(resp *http.Response, body []byte) error {
	s := strings.TrimSpace(string(body))
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	msg := fmt.Sprintf("Linear returned %d: %s", resp.StatusCode, s)
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		return &connectorsdk.Error{Kind: connectorsdk.ErrRateLimited, Message: msg, RetryAfter: retryAfter(resp)}
	case resp.StatusCode == http.StatusUnauthorized:
		return &connectorsdk.Error{Kind: connectorsdk.ErrUnauthorized, Message: msg}
	case resp.StatusCode >= 500:
		return &connectorsdk.Error{Kind: connectorsdk.ErrUnavailable, Message: msg, RetryAfter: retryAfter(resp)}
	default:
		return &connectorsdk.Error{Kind: connectorsdk.ErrInvalidInput, Message: msg}
	}
}

// retryAfter reads Retry-After, or Linear's reset time for its request
// budget (milliseconds since the epoch).
func retryAfter(resp *http.Response) time.Duration {
	if v := resp.Header.Get("Retry-After"); v != "" {
		if secs, err := strconv.Atoi(v); err == nil {
			return time.Duration(secs) * time.Second
		}
	}
	if v := resp.Header.Get("X-RateLimit-Requests-Reset"); v != "" {
		if ms, err := strconv.ParseInt(v, 10, 64); err == nil {
			return max(time.Until(time.UnixMilli(ms)), 0)
		}
	}
	return 0
}
