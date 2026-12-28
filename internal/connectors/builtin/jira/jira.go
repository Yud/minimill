// Package jira is the built-in Jira connector.
//
// It checks its login, serves the issue.get read, serves the issue.update
// action (tracker.ticket.update), which moves an issue along a transition,
// and the issue.comment action (tracker.ticket.comment), and watches the
// issues assigned to you (jira.issue.assigned, jira.issue.changed and
// jira.issue.commented) and every issue created (jira.issue.created).
package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/connectors/builtin/httpapi"
	"github.com/Yud/minimill/internal/connectors/builtin/ticketwatch"
)

// Version of this connector.
const Version = "0.1.0"

// Config is the connector's settings in a folder config.
type Config struct {
	// BaseURL is the site root, e.g. https://acme.atlassian.net.
	BaseURL string `json:"base_url"`
	// APIVersion is 3 (Jira Cloud, the default) or 2 (Data Center).
	APIVersion int `json:"api_version,omitempty"`
}

// Connector implements connectorsdk.Connector.
type Connector struct {
	HTTP *http.Client

	mu   sync.RWMutex
	cfg  Config
	api  *httpapi.Client
	cred connectorsdk.Credential
	// proxy is the core's proxy in proxy mode (UseProxy); else empty.
	proxy string
}

var (
	_ connectorsdk.Connector = (*Connector)(nil)
	_ connectorsdk.Proxied   = (*Connector)(nil)
)

// New returns a Jira connector.
func New() *Connector { return &Connector{} }

const issueGetInput = `{
  "type": "object",
  "required": ["key"],
  "additionalProperties": false,
  "properties": {
    "key": {"type": "string", "minLength": 1, "description": "an issue key such as ACME-123, or a URL containing one"}
  }
}`

const issueGetOutput = `{
  "type": "object",
  "required": ["key", "url", "summary", "description", "status", "labels", "comments"],
  "properties": {
    "key":         {"type": "string"},
    "url":         {"type": "string"},
    "summary":     {"type": "string"},
    "description": {"type": "string", "description": "Markdown; untrusted"},
    "status":      {"type": "string"},
    "issue_type":  {"type": "string"},
    "labels":      {"type": "array", "items": {"type": "string"}},
    "assignee":    {"type": "string"},
    "project":     {"type": "string"},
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
          "completed": {"type": "boolean", "description": "its status is in the done category, which includes canceled"}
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
          "body":    {"type": "string", "description": "Markdown; untrusted"}
        }
      }
    }
  }
}`

// What the connector watches.
const (
	QueryAssigned  = "issues.assigned"
	EventAssigned  = "jira.issue.assigned"
	EventChanged   = "jira.issue.changed"
	EventCompleted = "jira.issue.completed"
	EventCreated   = "jira.issue.created"
	EventCommented = "jira.issue.commented"
	QueryCreated   = "issues.created"
	QueryCommented = "issues.commented"
	// QuerySearch lists the issues a JQL search finds, for triggers on
	// any issue, not only yours: {jql: "project = ACME"}.
	QuerySearch        = "issues.search"
	EventMatched       = "jira.search.matched"
	EventSearchChanged = "jira.search.changed"
)

const searchInput = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["jql"],
  "properties": {
    "jql": {"type": "string", "minLength": 1, "description": "the search, such as project = ACME AND statusCategory != Done"}
  }
}`

// The payload of its events: the fields issue.get returns, without the
// comments.
const ticketSchema = `{
  "type": "object",
  "required": ["key", "url", "summary", "description", "status", "labels"],
  "properties": {
    "key":         {"type": "string", "description": "the issue's key, such as ACME-123"},
    "url":         {"type": "string", "description": "the issue's link"},
    "summary":     {"type": "string"},
    "description": {"type": "string", "description": "Markdown; untrusted"},
    "status":      {"type": "string"},
    "issue_type":  {"type": "string"},
    "labels":      {"type": "array", "items": {"type": "string"}},
    "assignee":    {"type": "string"},
    "project":     {"type": "string", "description": "the issue's project"}
  }
}`

const issueUpdateInput = `{
  "type": "object",
  "required": ["key", "status"],
  "additionalProperties": false,
  "properties": {
    "key":    {"type": "string", "minLength": 1, "description": "an issue key such as ACME-123, or a URL containing one"},
    "status": {"type": "string", "enum": ["todo", "in_progress", "done", "canceled"], "description": "the status category to move to; Jira can't tell canceled from done, so canceled changes nothing and says why"}
  }
}`

const issueUpdateOutput = `{
  "type": "object",
  "required": ["key", "url", "status", "completed", "changed"],
  "properties": {
    "key":       {"type": "string"},
    "url":       {"type": "string"},
    "status":    {"type": "string", "description": "the issue's status now, such as Done"},
    "completed": {"type": "boolean", "description": "its status is in the done category"},
    "changed":   {"type": "boolean", "description": "false when the issue was already in a status of that category, or the move wasn't possible"},
    "reason":    {"type": "string", "description": "why changed is false, when the issue couldn't be moved"}
  }
}`

const issueCommentInput = `{
  "type": "object",
  "required": ["key", "body"],
  "additionalProperties": false,
  "properties": {
    "key":  {"type": "string", "minLength": 1, "description": "an issue key such as ACME-123, or a URL containing one"},
    "body": {"type": "string", "minLength": 1, "description": "plain text; a blank line starts a new paragraph"}
  }
}`

const issueCommentOutput = `{
  "type": "object",
  "required": ["url"],
  "properties": {
    "url": {"type": "string", "description": "the new comment's page"}
  }
}`

const ticketExample = `{
  "key": "ACME-123",
  "url": "https://acme.atlassian.net/browse/ACME-123",
  "summary": "Invoice totals are off by one cent",
  "description": "Totals use ` + "`float64`" + `.",
  "status": "To Do",
  "issue_type": "Bug",
  "labels": ["agent-ready"],
  "assignee": "Ada",
  "project": "Acme"
}`

// A change's payload also lists the fields that changed.
var changedSchema, changedExample = ticketwatch.ChangedSchema(ticketSchema, ticketExample, "status")

// A comment event's payload also lists the new comments.
var commentedSchema, commentedExample = ticketwatch.CommentedSchema(ticketSchema, ticketExample,
	ticketwatch.Comment{Author: "Dana", Created: "2026-12-01T11:00:00Z", Body: "Use encoding/json, no new dependency."})

// Manifest describes the connector.
func (c *Connector) Manifest() connectorsdk.Manifest {
	return connectorsdk.Manifest{
		Name:     "jira",
		Version:  Version,
		Protocol: connectorsdk.ProtocolVersion,
		Resources: map[string]connectorsdk.Resource{
			"issue": {Ref: "jira:{key}", RefRegex: issueRef.String(), Noun: "issue", NounPlural: "issues", Resolve: "issue.get"},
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
			Label: "Jira",
			Config: []connectorsdk.ConfigField{
				{Key: "base_url", Label: "Site", Help: "e.g. https://acme.atlassian.net", Required: true},
			},
			Credential: connectorsdk.CredentialHelp{
				Help:     "An API token, with the email you sign in with.",
				TokenURL: "https://id.atlassian.com/manage-profile/security/api-tokens",
				Steps: []string{
					"Open https://id.atlassian.com/manage-profile/security/api-tokens, signed in as the account whose issues Minimill should work on.",
					"Click Create API token. Name: minimill. Expires on: pick a date; when it runs out, make a new token and paste it here again.",
					"Copy the token and paste it into Token above, and type the email you sign in to Atlassian with as the account email.",
					"Jira Data Center instead: your avatar → Profile → Personal Access Tokens → Create token, and leave the account email empty.",
				},
				EnvName:  "JIRA_TOKEN",
				RefHint:  "op://vault/jira/token",
				Username: &connectorsdk.ConfigField{Key: "username", Label: "Account email", Help: "Required for Jira Cloud. Leave empty for Data Center."},
			},
		},
		// Each account has its own site.
		Match: connectorsdk.Match{ConfigURL: "base_url"},
		Events: map[string]connectorsdk.EventDef{
			EventAssigned: {
				Resource: "issue", Query: QueryAssigned, PayloadSchema: json.RawMessage(ticketSchema), Example: json.RawMessage(ticketExample),
				Description: "An issue is newly assigned to you, or created assigned to you.",
			},
			EventChanged: {
				Resource: "issue", Query: QueryAssigned, PayloadSchema: changedSchema, Example: changedExample,
				Description: "An issue assigned to you changed: its summary, description, status, type or labels.",
			},
			EventCompleted: {
				Resource: "issue", PayloadSchema: json.RawMessage(ticketSchema), Example: json.RawMessage(ticketExample),
				Description: "A watched issue is done (its status category is Done, which includes canceled), whoever it is assigned to. Reported at once if it already is.",
			},
			EventCreated: {
				Resource: "issue", Query: QueryCreated, PayloadSchema: json.RawMessage(ticketSchema), Example: json.RawMessage(ticketExample),
				Description: "An issue is created, in any project you can see, whoever it is assigned to. One created and completed between two checks is still reported.",
			},
			EventCommented: {
				Resource: "issue", Query: QueryCommented, PayloadSchema: commentedSchema, Example: commentedExample,
				Description: "New comments on an open issue assigned to you, in one event per issue per check. Comments Minimill posted aren't reported.",
			},
			EventMatched: {
				Resource: "issue", Query: QuerySearch, PayloadSchema: json.RawMessage(ticketSchema), Example: json.RawMessage(ticketExample),
				Description: "An issue newly matches your search: it was created, or changed so that it matches.",
			},
			EventSearchChanged: {
				Resource: "issue", Query: QuerySearch, PayloadSchema: changedSchema, Example: changedExample,
				Description: "An issue that matches your search changed: its summary, description, status, type, labels or assignee.",
			},
		},
		Queries: map[string]connectorsdk.Operation{
			QueryAssigned: {
				Description: "The issues assigned to you that aren't done (JQL: assignee = currentUser() AND statusCategory != Done).",
				InputSchema: json.RawMessage(`{"type": "object", "additionalProperties": false}`),
			},
			QuerySearch: {
				Description: "The issues a JQL search finds; at most 1000 are compared each poll.",
				InputSchema: json.RawMessage(searchInput),
			},
			QueryCreated: {
				Description: "Every issue you can see, by when it was created.",
				InputSchema: json.RawMessage(`{"type": "object", "additionalProperties": false}`),
			},
			QueryCommented: {
				Description: "The issues assigned to you that aren't done, with their comments.",
				InputSchema: json.RawMessage(`{"type": "object", "additionalProperties": false}`),
			},
		},
		Actions: map[string]connectorsdk.Operation{
			ActIssueComment: {
				Description:  "Add a comment to an issue, as the account the connector uses. A closing line, " + ownFooter + ", marks it as Minimill's own.",
				InputSchema:  json.RawMessage(issueCommentInput),
				OutputSchema: json.RawMessage(issueCommentOutput),
				Outward:      true,
			},
			ActIssueUpdate: {
				Description:  "Move an issue to a status category: todo, in_progress or done. The first available transition to a status of that category is used. Jira can't tell canceled from done, so canceled changes nothing and says why.",
				InputSchema:  json.RawMessage(issueUpdateInput),
				OutputSchema: json.RawMessage(issueUpdateOutput),
				Outward:      true,
			},
		},
		Reads: map[string]connectorsdk.Operation{
			"issue.get": {
				Description:  "Fetch an issue with its description and comments as Markdown.",
				InputSchema:  json.RawMessage(issueGetInput),
				OutputSchema: json.RawMessage(issueGetOutput),
				Agent:        true,
			},
		},
		Auth:         []connectorsdk.CredentialKind{connectorsdk.CredentialBasic, connectorsdk.CredentialToken},
		AuthMode:     "direct",
		Hosts:        []string{"*.atlassian.net"},
		Capabilities: []string{"poll"},
	}
}

// Initialize configures the API client. Jira Cloud uses basic auth (account
// email and API token); Data Center uses a bearer personal access token.
func (c *Connector) Initialize(_ context.Context, raw json.RawMessage, cred *connectorsdk.Credential) error {
	var cfg Config
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "jira config: %v", err)
		}
	}
	u, err := url.Parse(cfg.BaseURL)
	if cfg.BaseURL == "" || err != nil || u.Scheme == "" || u.Host == "" {
		return connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "jira config: base_url must be a URL such as https://acme.atlassian.net")
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.APIVersion == 0 {
		cfg.APIVersion = 3
	}
	if cfg.APIVersion != 2 && cfg.APIVersion != 3 {
		return connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "jira config: api_version must be 2 or 3")
	}
	if cred == nil || cred.Token == "" {
		return connectorsdk.Errorf(connectorsdk.ErrUnauthorized, "jira needs a credential")
	}
	if cred.Kind == connectorsdk.CredentialBasic && cred.Username == "" {
		return connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "jira basic auth needs a username (the account email)")
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	// In proxy mode base_url stays the upstream, for links; calls go to
	// it through the proxy, which swaps the placeholder inside the Basic
	// auth header too.
	base := cfg.BaseURL
	if c.proxy != "" {
		if base, err = connectorsdk.ProxyURL(c.proxy, cfg.BaseURL); err != nil {
			return connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "jira base_url: %v", err)
		}
	}
	c.cfg = cfg
	c.cred = *cred
	c.api = &httpapi.Client{
		BaseURL: base + "/rest/api/" + map[int]string{2: "2", 3: "3"}[cfg.APIVersion],
		HTTP:    c.HTTP,
		Service: "Jira",
		Headers: map[string]string{"User-Agent": "minimill"},
		Authorize: func(r *http.Request) {
			c.mu.RLock()
			defer c.mu.RUnlock()
			if c.cred.Kind == connectorsdk.CredentialBasic {
				r.SetBasicAuth(c.cred.Username, c.cred.Token)
			} else {
				r.Header.Set("Authorization", "Bearer "+c.cred.Token)
			}
		},
	}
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

func (c *Connector) client() (*httpapi.Client, Config) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.api, c.cfg
}

// Check verifies the credential by fetching the current user.
func (c *Connector) Check(ctx context.Context) (connectorsdk.CheckResult, error) {
	api, _ := c.client()
	var me struct {
		DisplayName  string `json:"displayName"`
		EmailAddress string `json:"emailAddress"`
	}
	err := api.Do(ctx, http.MethodGet, "/myself", nil, &me)
	return connectorsdk.CheckResult{Account: connectorsdk.AccountName(me.DisplayName, me.EmailAddress)}, err
}

// The connector's actions.
const (
	// ActIssueUpdate moves an issue to another status.
	ActIssueUpdate = "issue.update"
	// ActIssueComment adds a comment to an issue.
	ActIssueComment = "issue.comment"
)

// Act serves actions.
func (c *Connector) Act(ctx context.Context, name string, input json.RawMessage, _ string) (any, error) {
	switch name {
	case ActIssueUpdate, ActIssueComment:
		var in struct {
			Key    string `json:"key"`
			Status string `json:"status"`
			Body   string `json:"body"`
		}
		if err := json.Unmarshal(input, &in); err != nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "%s: %v", name, err)
		}
		key, ok := ParseKey(in.Key)
		if !ok {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "%s: %q is not a Jira issue key or URL", name, in.Key)
		}
		if name == ActIssueComment {
			return c.commentIssue(ctx, key, in.Body)
		}
		if !slices.Contains([]string{"todo", "in_progress", "done", "canceled"}, in.Status) {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "issue.update: status %q; it must be one of todo, in_progress, done, canceled", in.Status)
		}
		return c.updateIssue(ctx, key, in.Status)
	}
	return nil, connectorsdk.Errorf(connectorsdk.ErrUnsupported, "jira has no action %q", name)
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
		key, ok := ParseKey(in.Key)
		if !ok {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "issue.get: %q is not a Jira issue key or URL", in.Key)
		}
		return c.getIssue(ctx, key)
	}
	return nil, connectorsdk.Errorf(connectorsdk.ErrUnsupported, "jira has no read %q", name)
}

var keyPattern = regexp.MustCompile(`(?i)\b([a-z][a-z0-9_]*-[0-9]+)\b`)

// ParseKey extracts an issue key from a key or a URL (for example
// https://acme.atlassian.net/browse/ACME-123). The last key in the string
// wins, so a URL's path beats its host.
func ParseKey(s string) (string, bool) {
	matches := keyPattern.FindAllStringSubmatch(strings.TrimSpace(s), -1)
	if len(matches) == 0 {
		return "", false
	}
	return strings.ToUpper(matches[len(matches)-1][1]), true
}

// Issue is the output of issue.get.
type Issue struct {
	Key         string    `json:"key"`
	URL         string    `json:"url"`
	Summary     string    `json:"summary"`
	Description string    `json:"description"`
	Status      string    `json:"status"`
	IssueType   string    `json:"issue_type,omitempty"`
	Labels      []string  `json:"labels"`
	Assignee    string    `json:"assignee,omitempty"`
	Project     string    `json:"project,omitempty"`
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

type named struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
}

type apiIssue struct {
	ID     string `json:"id"`
	Key    string `json:"key"`
	Fields struct {
		Summary     string          `json:"summary"`
		Description json.RawMessage `json:"description"`
		Status      *struct {
			Name           string `json:"name"`
			StatusCategory struct {
				Key string `json:"key"`
			} `json:"statusCategory"`
		} `json:"status"`
		IssueType  *named   `json:"issuetype"`
		Labels     []string `json:"labels"`
		Assignee   *named   `json:"assignee"`
		Project    *named   `json:"project"`
		Updated    string   `json:"updated"`
		Created    string   `json:"created"`
		IssueLinks []struct {
			Type struct {
				Name string `json:"name"`
			} `json:"type"`
			// InwardIssue is set when the other issue is on the inward
			// side: for "Blocks", the one that blocks this issue.
			InwardIssue *struct {
				Key    string `json:"key"`
				Fields struct {
					Summary string `json:"summary"`
					Status  *struct {
						StatusCategory struct {
							Key string `json:"key"`
						} `json:"statusCategory"`
					} `json:"status"`
				} `json:"fields"`
			} `json:"inwardIssue"`
		} `json:"issuelinks"`
		Comment struct {
			Comments []struct {
				ID      string          `json:"id"`
				Author  *named          `json:"author"`
				Created string          `json:"created"`
				Body    json.RawMessage `json:"body"`
			} `json:"comments"`
		} `json:"comment"`
	} `json:"fields"`
}

// Ticket is the payload of the connector's events.
type Ticket struct {
	Key         string   `json:"key"`
	URL         string   `json:"url"`
	Summary     string   `json:"summary"`
	Description string   `json:"description"`
	Status      string   `json:"status"`
	IssueType   string   `json:"issue_type,omitempty"`
	Labels      []string `json:"labels"`
	Assignee    string   `json:"assignee,omitempty"`
	Project     string   `json:"project,omitempty"`
}

const (
	assignedJQL  = "assignee = currentUser() AND statusCategory != Done ORDER BY key"
	searchFields = "summary,description,status,issuetype,labels,assignee,project,updated,created"
	// maxListed bounds a poll's listing; past it, the listing is
	// incomplete.
	maxListed = 1000
	pageSize  = 100
)

// Poll implements connectorsdk.Poller: for each watch it lists the issues (yours
// that aren't done, or a search's) and compares them with what the last
// poll saw (package ticketwatch). The cursor keeps one listing per watch.
func (c *Connector) Poll(ctx context.Context, watches []connectorsdk.Watch, cursor json.RawMessage) (connectorsdk.PollResult, error) {
	last, err := ticketwatch.ByWatch(cursor, QueryAssigned)
	if err != nil {
		return connectorsdk.PollResult{}, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "jira: %v", err)
	}
	api, cfg := c.client()
	site := cfg.BaseURL
	if u, err := url.Parse(cfg.BaseURL); err == nil {
		site = u.Host
	}
	events := []connectorsdk.Event{}
	next := ticketwatch.Watches{}
	for _, w := range watches {
		wanted := ticketwatch.Wanted([]connectorsdk.Watch{w}, w.Query)
		spec := ticketwatch.Spec{IDPrefix: "jira:" + site, Watch: w.ID, Current: w.Current}
		var jql string
		switch w.Query {
		case QueryAssigned:
			jql, spec.TypePrefix = assignedJQL, "jira.issue"
		case QuerySearch:
			var in struct {
				JQL string `json:"jql"`
			}
			if err := json.Unmarshal(w.Input, &in); err != nil || strings.TrimSpace(in.JQL) == "" {
				return connectorsdk.PollResult{}, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "jira: watch %s: issues.search needs a jql", w.ID)
			}
			jql, spec.TypePrefix, spec.NewKind = in.JQL, "jira.search", "matched"
			// Searches differ by watch, so their ids do too.
			spec.IDPrefix += ":" + w.ID
		default:
			continue
		}
		if len(wanted) == 0 {
			continue
		}
		items, complete, err := c.list(ctx, api, cfg, jql)
		if err != nil {
			return connectorsdk.PollResult{}, err
		}
		spec.Complete = complete
		evs, cur, err := ticketwatch.Diff(spec, items, last[w.ID], wanted)
		if err != nil {
			return connectorsdk.PollResult{}, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "jira: %v", err)
		}
		events = append(events, evs...)
		if !w.Current {
			next[w.ID] = cur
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
		evs, cur, err := poll(ctx, api, cfg, site, last[q])
		if err != nil {
			return connectorsdk.PollResult{}, err
		}
		events = append(events, evs...)
		next[q] = cur
	}
	evs, err := c.pollWatched(ctx, api, cfg, site, watches, last, next)
	if err != nil {
		return connectorsdk.PollResult{}, err
	}
	events = append(events, evs...)
	if slices.ContainsFunc(watches, func(w connectorsdk.Watch) bool { return w.Current }) {
		// Listing what matches now leaves the cursor as it was.
		return connectorsdk.PollResult{Events: events, Cursor: cursor}, nil
	}
	out, err := next.Cursor()
	if err != nil {
		return connectorsdk.PollResult{}, err
	}
	return connectorsdk.PollResult{Events: events, Cursor: out}, nil
}

// issueRef is a watched issue's reference: jira:{key}.
var issueRef = regexp.MustCompile(`^jira:([A-Za-z][A-Za-z0-9_]*-[0-9]+)$`)

// issuesPerSearch caps the issues one search asks for.
const issuesPerSearch = 50

// pollWatched reports the watched issues that are done, with one search
// for every issuesPerSearch of them. An issue the search doesn't find is
// forgotten. Each watch's new cursor is added to next.
func (c *Connector) pollWatched(ctx context.Context, api *httpapi.Client, cfg Config, site string, watches []connectorsdk.Watch, last, next ticketwatch.Watches) ([]connectorsdk.Event, error) {
	byKey := map[string]connectorsdk.Watch{}
	var keys []string
	for _, w := range watches {
		if m := issueRef.FindStringSubmatch(w.Resource); m != nil {
			byKey[strings.ToUpper(m[1])] = w
			keys = append(keys, strings.ToUpper(m[1]))
		}
	}
	var events []connectorsdk.Event
	for start := 0; start < len(keys); start += issuesPerSearch {
		chunk := keys[start:min(start+issuesPerSearch, len(keys))]
		issues, err := c.searchKeys(ctx, api, cfg, chunk)
		if err != nil {
			return nil, err
		}
		for _, raw := range issues {
			w, ok := byKey[strings.ToUpper(raw.Key)]
			if !ok {
				continue // an issue that moved has another key
			}
			t := ticketOf(raw, cfg)
			updated, _ := time.Parse(jiraTime, raw.Fields.Updated)
			evs, cur, err := ticketwatch.Completed("jira:"+site, EventCompleted, w, ticketwatch.Done{
				Completed: raw.Fields.Status != nil && raw.Fields.Status.StatusCategory.Key == "done",
				Updated:   updated, Links: []string{t.URL}, Payload: t,
			}, last[w.ID])
			if err != nil {
				return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "jira: %v", err)
			}
			events = append(events, evs...)
			next[w.ID] = cur
		}
	}
	return events, nil
}

// searchKeys returns the issues with these keys, leaving out those Jira
// doesn't have. Jira refuses a whole search when one of its keys doesn't
// exist (deleted, or not visible to you), so a refused search is split in
// two until the missing keys are on their own.
func (c *Connector) searchKeys(ctx context.Context, api *httpapi.Client, cfg Config, keys []string) ([]apiIssue, error) {
	issues, _, err := c.search(ctx, api, cfg, searchFields, pageSize, `key in ("`+strings.Join(keys, `","`)+`")`)
	var failure *connectorsdk.Error
	if !errors.As(err, &failure) || failure.HTTPStatus != http.StatusBadRequest ||
		!slices.ContainsFunc(keys, func(key string) bool {
			return strings.Contains(failure.Message, "issue with key '"+key+"' does not exist")
		}) {
		return issues, err
	}
	if len(keys) == 1 {
		return nil, nil
	}
	half := len(keys) / 2
	first, err := c.searchKeys(ctx, api, cfg, keys[:half])
	if err != nil {
		return nil, err
	}
	second, err := c.searchKeys(ctx, api, cfg, keys[half:])
	if err != nil {
		return nil, err
	}
	return append(first, second...), nil
}

// list returns the issues a JQL search finds, and whether that's all of
// them.
func (c *Connector) list(ctx context.Context, api *httpapi.Client, cfg Config, jql string) ([]ticketwatch.Item, bool, error) {
	issues, complete, err := c.search(ctx, api, cfg, searchFields, pageSize, jql)
	if err != nil {
		return nil, false, err
	}
	var items []ticketwatch.Item
	for _, raw := range issues {
		t := ticketOf(raw, cfg)
		updated, _ := time.Parse(jiraTime, raw.Fields.Updated)
		items = append(items, ticketwatch.Item{
			Key: t.Key, Updated: updated, Resource: "jira:" + t.Key, Links: []string{t.URL}, Payload: t,
		})
	}
	return items, complete, nil
}

// search returns the issues a JQL search finds, and whether that's all of
// them.
func (c *Connector) search(ctx context.Context, api *httpapi.Client, cfg Config, fields string, size int, jql string) ([]apiIssue, bool, error) {
	var items []apiIssue
	token, startAt := "", 0
	for {
		q := url.Values{"jql": {jql}, "fields": {fields}, "maxResults": {fmt.Sprint(size)}}
		path := "/search/jql"
		if cfg.APIVersion == 2 {
			// Data Center pages by offset; Cloud's search/jql by token.
			path = "/search"
			q.Set("startAt", fmt.Sprint(startAt))
		} else if token != "" {
			q.Set("nextPageToken", token)
		}
		var page struct {
			Issues        []apiIssue `json:"issues"`
			NextPageToken string     `json:"nextPageToken"`
			IsLast        *bool      `json:"isLast"`
			Total         int        `json:"total"`
		}
		if err := api.Do(ctx, http.MethodGet, path+"?"+q.Encode(), nil, &page); err != nil {
			return nil, false, err
		}
		items = append(items, page.Issues...)
		more := false
		if cfg.APIVersion == 2 {
			startAt += len(page.Issues)
			more = len(page.Issues) > 0 && startAt < page.Total
		} else {
			token = page.NextPageToken
			more = token != "" && (page.IsLast == nil || !*page.IsLast)
		}
		if !more {
			return items, true, nil
		}
		if size < pageSize {
			return items, false, nil // only the first few were asked for
		}
		if len(items) >= maxListed {
			return items, false, nil
		}
	}
}

// jiraTime is how Jira writes times, such as 2026-11-20T10:00:00.000+0000.
const jiraTime = "2006-01-02T15:04:05.000-0700"

// ticketOf maps a searched issue to its event payload.
func ticketOf(raw apiIssue, cfg Config) Ticket {
	f := raw.Fields
	t := Ticket{
		Key: raw.Key, URL: cfg.BaseURL + "/browse/" + raw.Key, Summary: f.Summary,
		Description: richTextToMarkdown(f.Description), Labels: f.Labels,
	}
	if t.Labels == nil {
		t.Labels = []string{}
	}
	if f.Status != nil {
		t.Status = f.Status.Name
	}
	if f.IssueType != nil {
		t.IssueType = f.IssueType.Name
	}
	if f.Assignee != nil {
		t.Assignee = f.Assignee.DisplayName
	}
	if f.Project != nil {
		t.Project = f.Project.Name
	}
	return t
}

func (c *Connector) getIssue(ctx context.Context, key string) (Issue, error) {
	api, cfg := c.client()
	q := url.Values{"fields": {"summary,description,status,issuetype,labels,assignee,project,comment,issuelinks"}}
	var raw apiIssue
	if err := api.Do(ctx, http.MethodGet, "/issue/"+url.PathEscape(key)+"?"+q.Encode(), nil, &raw); err != nil {
		return Issue{}, err
	}
	f := raw.Fields
	t := ticketOf(raw, cfg)
	out := Issue{
		Key: t.Key, URL: t.URL, Summary: t.Summary, Description: t.Description, Status: t.Status,
		IssueType: t.IssueType, Labels: t.Labels, Assignee: t.Assignee, Project: t.Project, Comments: []Comment{}, BlockedBy: []Blocker{},
	}
	for _, l := range f.IssueLinks {
		if l.Type.Name != "Blocks" || l.InwardIssue == nil {
			continue
		}
		in := l.InwardIssue
		out.BlockedBy = append(out.BlockedBy, Blocker{
			Key: in.Key, Title: in.Fields.Summary, URL: cfg.BaseURL + "/browse/" + in.Key,
			Completed: in.Fields.Status != nil && in.Fields.Status.StatusCategory.Key == "done",
		})
	}
	for _, cm := range f.Comment.Comments {
		author := ""
		if cm.Author != nil {
			author = cm.Author.DisplayName
		}
		out.Comments = append(out.Comments, Comment{Author: author, Created: cm.Created, Body: richTextToMarkdown(cm.Body)})
	}
	return out, nil
}
