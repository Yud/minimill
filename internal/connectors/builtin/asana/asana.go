// Package asana is the built-in Asana connector: a task as a ticket.
//
// It checks its login, serves the task.get read, which returns the same
// fields as jira's issue.get, so a workflow reads a ticket the same way
// from either, and watches the tasks assigned to you (asana.task.assigned
// and asana.task.changed), reports new comments, and comments on and
// completes tasks.
package asana

import (
	"context"
	"encoding/json"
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

// DefaultBaseURL is Asana's site.
const DefaultBaseURL = "https://app.asana.com"

// Config is the connector's settings in a folder config. All optional.
type Config struct {
	// BaseURL is Asana's site; the API is under /api/1.0. Default:
	// https://app.asana.com.
	BaseURL string `json:"base_url,omitempty"`
}

// Connector implements connectorsdk.Connector.
type Connector struct {
	HTTP *http.Client

	mu   sync.RWMutex
	api  *httpapi.Client
	cred connectorsdk.Credential
	// proxy is the core's proxy in proxy mode (UseProxy); else empty.
	proxy string
}

var (
	_ connectorsdk.Connector = (*Connector)(nil)
	_ connectorsdk.Proxied   = (*Connector)(nil)
)

// New returns an Asana connector.
func New() *Connector { return &Connector{} }

const taskGetInput = `{
  "type": "object",
  "required": ["key"],
  "additionalProperties": false,
  "properties": {
    "key": {"type": "string", "minLength": 1, "description": "a task's URL, or its id (gid)"}
  }
}`

// The same required fields as jira's issue.get.
const taskGetOutput = `{
  "type": "object",
  "required": ["key", "url", "summary", "description", "status", "labels", "comments"],
  "properties": {
    "key":         {"type": "string", "description": "the task's gid"},
    "url":         {"type": "string"},
    "summary":     {"type": "string"},
    "description": {"type": "string", "description": "plain text; untrusted"},
    "status":      {"type": "string", "description": "the task's section, or completed"},
    "completed":   {"type": "boolean"},
    "project":     {"type": "string"},
    "labels":      {"type": "array", "items": {"type": "string"}, "description": "the task's tags"},
    "assignee":    {"type": "string"},
    "blocked_by": {
      "type": "array",
      "description": "the tasks this one depends on; empty when the plan has no dependencies",
      "items": {
        "type": "object",
        "required": ["key", "title", "url", "completed"],
        "properties": {
          "key":       {"type": "string", "description": "the task's gid"},
          "title":     {"type": "string"},
          "url":       {"type": "string"},
          "completed": {"type": "boolean"}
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
          "body":    {"type": "string", "description": "plain text; untrusted"}
        }
      }
    }
  }
}`

// What the connector watches.
const (
	QueryAssigned  = "tasks.assigned"
	EventAssigned  = "asana.task.assigned"
	EventChanged   = "asana.task.changed"
	EventCompleted = "asana.task.completed"
	EventCommented = "asana.task.commented"

	QueryCommented = "tasks.commented"
)

const taskUpdateInput = `{
  "type": "object",
  "required": ["key", "status"],
  "additionalProperties": false,
  "properties": {
    "key":    {"type": "string", "minLength": 1, "description": "a task's URL, or its id (gid)"},
    "status": {"type": "string", "enum": ["todo", "in_progress", "done", "canceled"], "description": "done completes the task and todo reopens it; Asana has no in_progress or canceled"}
  }
}`

const taskUpdateOutput = `{
  "type": "object",
  "required": ["key", "url", "status", "completed", "changed"],
  "properties": {
    "key":       {"type": "string", "description": "the task's gid"},
    "url":       {"type": "string"},
    "status":    {"type": "string", "description": "the task's section, or completed"},
    "completed": {"type": "boolean"},
    "changed":   {"type": "boolean", "description": "false when the task was already in that state, or the move wasn't possible"},
    "reason":    {"type": "string", "description": "why changed is false, when the task couldn't be moved"}
  }
}`

const taskCommentInput = `{
  "type": "object",
  "required": ["key", "body"],
  "additionalProperties": false,
  "properties": {
    "key":  {"type": "string", "minLength": 1, "description": "a task's URL, or its id (gid)"},
    "body": {"type": "string", "minLength": 1, "description": "plain text"}
  }
}`

const taskCommentOutput = `{
  "type": "object",
  "required": ["url"],
  "properties": {
    "url": {"type": "string", "description": "the task's page"}
  }
}`

// A comment event's payload also lists the new comments.
var commentedSchema, commentedExample = ticketwatch.CommentedSchema(ticketSchema, ticketExample,
	ticketwatch.Comment{Author: "Dana", Created: "2026-12-01T11:00:00.000Z", Body: "Use encoding/json, no new dependency."})

// The connector's actions.
const (
	// ActTaskUpdate completes or reopens a task.
	ActTaskUpdate = "task.update"
	// ActTaskComment adds a comment to a task.
	ActTaskComment = "task.comment"
)

// The payload of its events: the ticket fields task.get returns, without
// the comments.
const ticketSchema = `{
  "type": "object",
  "required": ["key", "url", "summary", "description", "status", "labels"],
  "properties": {
    "key":         {"type": "string", "description": "the task's id (gid)"},
    "url":         {"type": "string", "description": "the task's link"},
    "summary":     {"type": "string", "description": "the task's name"},
    "description": {"type": "string", "description": "its notes, plain text; untrusted"},
    "status":      {"type": "string", "description": "its section"},
    "labels":      {"type": "array", "items": {"type": "string"}, "description": "its tags"},
    "assignee":    {"type": "string", "description": "who it's assigned to"},
    "project":     {"type": "string", "description": "its project"}
  }
}`

const ticketExample = `{
  "key": "1209876543",
  "url": "https://app.asana.com/0/1201234567/1209876543",
  "summary": "Add rate limiting to /login",
  "description": "Five failed attempts a minute per address, then 429.",
  "status": "Ready",
  "labels": ["agent-ready"],
  "assignee": "Ada",
  "project": "Website"
}`

// A change's payload also lists the fields that changed.
var changedSchema, changedExample = ticketwatch.ChangedSchema(ticketSchema, ticketExample, "labels")

// Manifest describes the connector.
func (c *Connector) Manifest() connectorsdk.Manifest {
	return connectorsdk.Manifest{
		Name:     "asana",
		Version:  Version,
		Protocol: connectorsdk.ProtocolVersion,
		Resources: map[string]connectorsdk.Resource{
			"task": {Ref: "asana:{key}", RefRegex: taskRef.String(), Noun: "task", NounPlural: "tasks", Resolve: "task.get"},
		},
		Implements: map[string]connectorsdk.Implementation{
			connectorsdk.Tracker: {
				Version: 1,
				Actions: map[string]string{"ticket.update": ActTaskUpdate, "ticket.comment": ActTaskComment},
				Reads:   map[string]string{"ticket.get": "task.get"},
				Events: map[string]string{
					"ticket.assigned": EventAssigned, "ticket.changed": EventChanged, "ticket.completed": EventCompleted,
					"ticket.commented": EventCommented,
				},
			},
		},
		Display: connectorsdk.Display{
			Label: "Asana",
			Credential: connectorsdk.CredentialHelp{
				Help:     "A personal access token.",
				TokenURL: "https://app.asana.com/0/my-apps",
				Steps: []string{
					"Open https://app.asana.com/0/my-apps, signed in as the account whose tasks Minimill should work on.",
					"Click Create new token, name it minimill, agree to the terms and click Create token.",
					"Copy the token: Asana shows it only once. Paste it into Token above.",
				},
				EnvName: "ASANA_TOKEN",
				RefHint: "op://vault/asana/token",
			},
		},
		// base_url's host is Asana's too, so a proxy forwards to it.
		Match: connectorsdk.Match{URLs: []string{"https://app.asana.com/"}, ConfigURL: "base_url"},
		Events: map[string]connectorsdk.EventDef{
			EventAssigned: {
				Resource: "task", Query: QueryAssigned, PayloadSchema: json.RawMessage(ticketSchema), Example: json.RawMessage(ticketExample),
				Description: "A task is newly assigned to you, or created assigned to you.",
			},
			EventChanged: {
				Resource: "task", Query: QueryAssigned, PayloadSchema: changedSchema, Example: changedExample,
				Description: "A task assigned to you changed: its name, notes, tags or section.",
			},
			EventCompleted: {
				Resource: "task", PayloadSchema: json.RawMessage(ticketSchema), Example: json.RawMessage(ticketExample),
				Description: "A watched task is completed, whoever it is assigned to. Reported at once if it already is. Asana has no canceled state.",
			},
			EventCommented: {
				Resource: "task", Query: QueryCommented, PayloadSchema: commentedSchema, Example: commentedExample,
				Description: "New comments on an open task assigned to you, in one event per task per check. Comments made by the account the connector uses aren't reported.",
			},
		},
		Queries: map[string]connectorsdk.Operation{
			QueryAssigned: {
				Description: "The open tasks assigned to you, in every workspace you're in.",
				InputSchema: json.RawMessage(`{"type": "object"}`),
			},
			QueryCommented: {
				Description: "The open tasks assigned to you, with their comments.",
				InputSchema: json.RawMessage(`{"type": "object"}`),
			},
		},
		Actions: map[string]connectorsdk.Operation{
			ActTaskComment: {
				Description:  "Add a comment to a task, as the account the connector uses. Minimill ignores that account's comments when it watches for new ones.",
				InputSchema:  json.RawMessage(taskCommentInput),
				OutputSchema: json.RawMessage(taskCommentOutput),
				Outward:      true,
			},
			ActTaskUpdate: {
				Description:  "Complete a task (done) or reopen it (todo). Asana has no in_progress or canceled state: those change nothing and say why.",
				InputSchema:  json.RawMessage(taskUpdateInput),
				OutputSchema: json.RawMessage(taskUpdateOutput),
				Outward:      true,
			},
		},
		Reads: map[string]connectorsdk.Operation{
			"task.get": {
				Description:  "Fetch a task with its notes and comments.",
				InputSchema:  json.RawMessage(taskGetInput),
				OutputSchema: json.RawMessage(taskGetOutput),
				Agent:        true,
			},
		},
		Auth:         []connectorsdk.CredentialKind{connectorsdk.CredentialToken},
		AuthMode:     "direct",
		Hosts:        []string{"app.asana.com"},
		Capabilities: []string{"poll"},
	}
}

// Initialize configures the API client. Asana takes a personal access
// token as a bearer token.
func (c *Connector) Initialize(_ context.Context, raw json.RawMessage, cred *connectorsdk.Credential) error {
	var cfg Config
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "asana config: %v", err)
		}
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultBaseURL
	}
	if u, err := url.Parse(cfg.BaseURL); err != nil || u.Scheme == "" || u.Host == "" {
		return connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "asana config: base_url must be a URL such as %s", DefaultBaseURL)
	}
	if cred == nil || cred.Token == "" {
		return connectorsdk.Errorf(connectorsdk.ErrUnauthorized, "asana needs a credential: a personal access token")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// In proxy mode base_url stays the upstream; calls go to it through
	// the proxy.
	base := cfg.BaseURL
	if c.proxy != "" {
		var err error
		if base, err = connectorsdk.ProxyURL(c.proxy, cfg.BaseURL); err != nil {
			return connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "asana base_url: %v", err)
		}
	}
	c.cred = *cred
	c.api = &httpapi.Client{
		BaseURL: strings.TrimRight(base, "/") + "/api/1.0",
		HTTP:    c.HTTP,
		Service: "Asana",
		Headers: map[string]string{"User-Agent": "minimill"},
		Authorize: func(r *http.Request) {
			c.mu.RLock()
			defer c.mu.RUnlock()
			r.Header.Set("Authorization", "Bearer "+c.cred.Token)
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

func (c *Connector) client() *httpapi.Client {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.api
}

// Check verifies the token by fetching the current user.
func (c *Connector) Check(ctx context.Context) (connectorsdk.CheckResult, error) {
	var out struct {
		Data struct {
			Name  string `json:"name"`
			Email string `json:"email"`
		} `json:"data"`
	}
	err := c.client().Do(ctx, http.MethodGet, "/users/me?opt_fields=name,email", nil, &out)
	return connectorsdk.CheckResult{Account: connectorsdk.AccountName(out.Data.Name, out.Data.Email)}, err
}

// Act serves actions.
func (c *Connector) Act(ctx context.Context, name string, input json.RawMessage, _ string) (any, error) {
	switch name {
	case ActTaskUpdate:
		var in struct {
			Key    string `json:"key"`
			Status string `json:"status"`
		}
		if err := json.Unmarshal(input, &in); err != nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "task.update: %v", err)
		}
		gid, ok := ParseTask(in.Key)
		if !ok {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "task.update: %q is not an Asana task URL or id", in.Key)
		}
		if !slices.Contains([]string{"todo", "in_progress", "done", "canceled"}, in.Status) {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "task.update: status %q; it must be one of todo, in_progress, done, canceled", in.Status)
		}
		return c.updateTask(ctx, gid, in.Status)
	case ActTaskComment:
		var in struct {
			Key  string `json:"key"`
			Body string `json:"body"`
		}
		if err := json.Unmarshal(input, &in); err != nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "task.comment: %v", err)
		}
		gid, ok := ParseTask(in.Key)
		if !ok {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "task.comment: %q is not an Asana task URL or id", in.Key)
		}
		return c.commentTask(ctx, gid, in.Body)
	}
	return nil, connectorsdk.Errorf(connectorsdk.ErrUnsupported, "asana has no action %q", name)
}

// Read serves reads.
func (c *Connector) Read(ctx context.Context, name string, input json.RawMessage) (any, error) {
	switch name {
	case "task.get":
		var in struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal(input, &in); err != nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "task.get: %v", err)
		}
		gid, ok := ParseTask(in.Key)
		if !ok {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "task.get: %q is not an Asana task URL or id", in.Key)
		}
		return c.getTask(ctx, gid)
	}
	return nil, connectorsdk.Errorf(connectorsdk.ErrUnsupported, "asana has no read %q", name)
}

var (
	gidPattern = regexp.MustCompile(`^[0-9]{4,}$`)
	// The task in a newer URL: …/task/<gid>.
	taskSegment = regexp.MustCompile(`/task/([0-9]+)`)
)

// ParseTask extracts a task's gid from a gid or a task URL, in either
// form Asana uses:
//
//	https://app.asana.com/0/<project>/<task>[/f]
//	https://app.asana.com/1/<workspace>/project/<project>/task/<task>[?focus=true]
func ParseTask(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if gidPattern.MatchString(s) {
		return s, true
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return "", false
	}
	if m := taskSegment.FindStringSubmatch(u.Path); m != nil {
		return m[1], true
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) >= 3 && parts[0] == "0" {
		// /0/<project>/<task>, with an optional /f (focus) after it.
		task := parts[2]
		if gidPattern.MatchString(task) {
			return task, true
		}
	}
	return "", false
}

// Task is the output of task.get.
type Task struct {
	Key         string    `json:"key"`
	URL         string    `json:"url"`
	Summary     string    `json:"summary"`
	Description string    `json:"description"`
	Status      string    `json:"status"`
	Completed   bool      `json:"completed"`
	Project     string    `json:"project,omitempty"`
	Labels      []string  `json:"labels"`
	Assignee    string    `json:"assignee,omitempty"`
	BlockedBy   []Blocker `json:"blocked_by"`
	Comments    []Comment `json:"comments"`
}

// Blocker is a task that blocks another.
type Blocker struct {
	Key       string `json:"key"`
	Title     string `json:"title"`
	URL       string `json:"url"`
	Completed bool   `json:"completed"`
}

// Comment is a comment on a task.
type Comment struct {
	Author  string `json:"author"`
	Created string `json:"created"`
	Body    string `json:"body"`
}

type named struct {
	Name string `json:"name"`
}

type apiTask struct {
	GID          string  `json:"gid"`
	Name         string  `json:"name"`
	Notes        string  `json:"notes"`
	Completed    bool    `json:"completed"`
	PermalinkURL string  `json:"permalink_url"`
	ModifiedAt   string  `json:"modified_at"`
	Assignee     *named  `json:"assignee"`
	Tags         []named `json:"tags"`
	Memberships  []struct {
		Project *named `json:"project"`
		Section *named `json:"section"`
	} `json:"memberships"`
}

type apiStory struct {
	Type      string `json:"type"`
	Text      string `json:"text"`
	CreatedAt string `json:"created_at"`
	CreatedBy *struct {
		GID  string `json:"gid"`
		Name string `json:"name"`
	} `json:"created_by"`
	GID string `json:"gid"`
}

// Ticket is the payload of the connector's events.
type Ticket struct {
	Key         string   `json:"key"`
	URL         string   `json:"url"`
	Summary     string   `json:"summary"`
	Description string   `json:"description"`
	Status      string   `json:"status"`
	Labels      []string `json:"labels"`
	Assignee    string   `json:"assignee,omitempty"`
	Project     string   `json:"project,omitempty"`
}

// taskFields are the fields a task's ticket needs.
const taskFields = "name,notes,completed,permalink_url,modified_at,assignee.name,tags.name,memberships.project.name,memberships.section.name"

// maxListed bounds a poll's listing; past it, the listing is incomplete.
const maxListed = 1000

// Poll implements connectorsdk.Poller: it lists the open tasks assigned to you and
// compares them with what the last poll saw (package ticketwatch).
// A resource watch on one task reports it once it is completed. The cursor
// keeps one entry per watch.
func (c *Connector) Poll(ctx context.Context, watches []connectorsdk.Watch, cursor json.RawMessage) (connectorsdk.PollResult, error) {
	last, err := ticketwatch.ByWatch(cursor, QueryAssigned)
	if err != nil {
		return connectorsdk.PollResult{}, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "asana: %v", err)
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
	// The comment watch has nothing to say about what matches now.
	if slices.ContainsFunc(watches, func(w connectorsdk.Watch) bool {
		return w.Query == QueryCommented && !w.Current && len(w.Events) > 0
	}) {
		evs, cur, err := c.pollCommented(ctx, last[QueryCommented])
		if err != nil {
			return connectorsdk.PollResult{}, err
		}
		events = append(events, evs...)
		next[QueryCommented] = cur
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

// taskRef is a watched task's reference: asana:{gid}.
var taskRef = regexp.MustCompile(`^asana:([0-9]{4,})$`)

// tasksPerBatch is the most actions Asana takes in one batch request.
const tasksPerBatch = 10

// pollWatched reports the watched tasks that are completed, fetching up
// to tasksPerBatch of them in one batch request. A task that is gone is
// forgotten. Each watch's new cursor is added to next.
func (c *Connector) pollWatched(ctx context.Context, watches []connectorsdk.Watch, last, next ticketwatch.Watches) ([]connectorsdk.Event, error) {
	var ws []connectorsdk.Watch
	for _, w := range watches {
		if taskRef.MatchString(w.Resource) {
			ws = append(ws, w)
		}
	}
	var events []connectorsdk.Event
	for start := 0; start < len(ws); start += tasksPerBatch {
		chunk := ws[start:min(start+tasksPerBatch, len(ws))]
		type action struct {
			Method       string         `json:"method"`
			RelativePath string         `json:"relative_path"`
			Options      map[string]any `json:"options"`
		}
		var actions []action
		for _, w := range chunk {
			actions = append(actions, action{"get", "/tasks/" + strings.TrimPrefix(w.Resource, "asana:"),
				map[string]any{"fields": strings.Split(taskFields, ",")}})
		}
		var got struct {
			Data []struct {
				StatusCode int `json:"status_code"`
				Body       struct {
					Data apiTask `json:"data"`
				} `json:"body"`
			} `json:"data"`
		}
		body := map[string]any{"data": map[string]any{"actions": actions}}
		if err := c.client().Do(ctx, http.MethodPost, "/batch", body, &got); err != nil {
			return nil, err
		}
		for i, w := range chunk {
			if i >= len(got.Data) || got.Data[i].StatusCode != http.StatusOK {
				continue // gone, or no longer visible
			}
			t := got.Data[i].Body.Data
			tk := ticketOf(t, strings.TrimPrefix(w.Resource, "asana:"))
			updated, _ := time.Parse(time.RFC3339Nano, t.ModifiedAt)
			evs, cur, err := ticketwatch.Completed("asana", EventCompleted, w, ticketwatch.Done{
				Completed: t.Completed, Updated: updated, Links: links(tk.URL), Payload: ticketPayload(tk),
			}, last[w.ID])
			if err != nil {
				return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "asana: %v", err)
			}
			events = append(events, evs...)
			next[w.ID] = cur
		}
	}
	return events, nil
}

func ticketPayload(tk Task) Ticket {
	return Ticket{Key: tk.Key, URL: tk.URL, Summary: tk.Summary, Description: tk.Description,
		Status: tk.Status, Labels: tk.Labels, Assignee: tk.Assignee, Project: tk.Project}
}

// listAssigned lists the open tasks assigned to you, in every workspace.
// Complete is false when the listing was cut short.
func (c *Connector) listAssigned(ctx context.Context) (tasks []apiTask, complete bool, err error) {
	api := c.client()
	var me struct {
		Data struct {
			Workspaces []struct {
				GID string `json:"gid"`
			} `json:"workspaces"`
		} `json:"data"`
	}
	if err := api.Do(ctx, http.MethodGet, "/users/me?opt_fields=workspaces.gid", nil, &me); err != nil {
		return nil, false, err
	}
	complete = true
	for _, ws := range me.Data.Workspaces {
		offset := ""
		for {
			q := url.Values{
				"assignee": {"me"}, "workspace": {ws.GID}, "completed_since": {"now"},
				"limit": {"100"}, "opt_fields": {taskFields},
			}
			if offset != "" {
				q.Set("offset", offset)
			}
			var page struct {
				Data     []apiTask `json:"data"`
				NextPage *struct {
					Offset string `json:"offset"`
				} `json:"next_page"`
			}
			if err := api.Do(ctx, http.MethodGet, "/tasks?"+q.Encode(), nil, &page); err != nil {
				return nil, false, err
			}
			for _, t := range page.Data {
				if !t.Completed {
					tasks = append(tasks, t)
				}
			}
			if page.NextPage == nil || page.NextPage.Offset == "" {
				break
			}
			if len(tasks) >= maxListed {
				complete = false
				break
			}
			offset = page.NextPage.Offset
		}
	}
	return tasks, complete, nil
}

// pollAssigned lists the open tasks assigned to you and compares them
// with what the last poll saw.
func (c *Connector) pollAssigned(ctx context.Context, wanted map[string]bool, cur bool, cursor json.RawMessage) ([]connectorsdk.Event, json.RawMessage, error) {
	tasks, complete, err := c.listAssigned(ctx)
	if err != nil {
		return nil, nil, err
	}
	var items []ticketwatch.Item
	for _, t := range tasks {
		tk := ticketOf(t, t.GID)
		updated, _ := time.Parse(time.RFC3339Nano, t.ModifiedAt)
		items = append(items, ticketwatch.Item{
			Key: t.GID, Updated: updated, Resource: "asana:" + t.GID, Links: links(tk.URL),
			Payload: ticketPayload(tk),
		})
	}
	events, next, err := ticketwatch.Diff(ticketwatch.Spec{IDPrefix: "asana", TypePrefix: "asana.task", Complete: complete, Current: cur}, items, cursor, wanted)
	if err != nil {
		return nil, nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "asana: %v", err)
	}
	if events == nil {
		events = []connectorsdk.Event{}
	}
	return events, next, nil
}

// pollCommented lists the open tasks assigned to you with their comments
// and reports the new ones (package ticketwatch). Asana keeps no hidden
// note in a comment, so Minimill's own are the ones the connector's
// account made.
func (c *Connector) pollCommented(ctx context.Context, cursor json.RawMessage) ([]connectorsdk.Event, json.RawMessage, error) {
	tasks, complete, err := c.listAssigned(ctx)
	if err != nil {
		return nil, nil, err
	}
	var me struct {
		Data struct {
			GID string `json:"gid"`
		} `json:"data"`
	}
	if err := c.client().Do(ctx, http.MethodGet, "/users/me?opt_fields=gid", nil, &me); err != nil {
		return nil, nil, err
	}
	var items []ticketwatch.Commented
	for start := 0; start < len(tasks); start += tasksPerBatch {
		chunk := tasks[start:min(start+tasksPerBatch, len(tasks))]
		type action struct {
			Method       string         `json:"method"`
			RelativePath string         `json:"relative_path"`
			Options      map[string]any `json:"options"`
		}
		var actions []action
		for _, t := range chunk {
			actions = append(actions, action{"get", "/tasks/" + t.GID + "/stories",
				map[string]any{"fields": []string{"type", "text", "created_at", "created_by.name", "created_by.gid"}, "limit": 100}})
		}
		var got struct {
			Data []struct {
				StatusCode int `json:"status_code"`
				Body       struct {
					Data []apiStory `json:"data"`
				} `json:"body"`
			} `json:"data"`
		}
		body := map[string]any{"data": map[string]any{"actions": actions}}
		if err := c.client().Do(ctx, http.MethodPost, "/batch", body, &got); err != nil {
			return nil, nil, err
		}
		for i, t := range chunk {
			if i >= len(got.Data) || got.Data[i].StatusCode != http.StatusOK {
				continue // gone, or no longer visible: it's not listed
			}
			tk := ticketOf(t, t.GID)
			updated, _ := time.Parse(time.RFC3339Nano, t.ModifiedAt)
			it := ticketwatch.Commented{Key: t.GID, Updated: updated, Resource: "asana:" + t.GID, Links: links(tk.URL), Payload: ticketPayload(tk)}
			for _, st := range got.Data[i].Body.Data {
				if st.Type != "comment" || (st.CreatedBy != nil && st.CreatedBy.GID != "" && st.CreatedBy.GID == me.Data.GID) {
					continue
				}
				author := ""
				if st.CreatedBy != nil {
					author = st.CreatedBy.Name
				}
				it.Comments = append(it.Comments, ticketwatch.Comment{ID: st.GID, Author: author, Created: st.CreatedAt, Body: st.Text})
			}
			items = append(items, it)
		}
	}
	events, next, err := ticketwatch.Comments("asana", EventCommented, "", complete, items, cursor)
	if err != nil {
		return nil, nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "asana: %v", err)
	}
	if events == nil {
		events = []connectorsdk.Event{}
	}
	return events, next, nil
}

// TaskUpdate is the output of task.update.
type TaskUpdate struct {
	Key       string `json:"key"`
	URL       string `json:"url"`
	Status    string `json:"status"`
	Completed bool   `json:"completed"`
	Changed   bool   `json:"changed"`
	// Reason says why Changed is false when the move wasn't possible.
	Reason string `json:"reason,omitempty"`
}

// updateTask completes a task (done) or reopens it (todo). Asana has no
// in-progress or canceled state, so those change nothing and say why.
func (c *Connector) updateTask(ctx context.Context, gid, status string) (TaskUpdate, error) {
	api := c.client()
	var cur struct {
		Data apiTask `json:"data"`
	}
	if err := api.Do(ctx, http.MethodGet, "/tasks/"+gid+"?opt_fields="+url.QueryEscape(taskFields), nil, &cur); err != nil {
		return TaskUpdate{}, err
	}
	tk := ticketOf(cur.Data, gid)
	out := TaskUpdate{Key: tk.Key, URL: tk.URL, Status: tk.Status, Completed: tk.Completed}
	if status == "in_progress" || status == "canceled" {
		out.Reason = "Asana has no " + strings.ReplaceAll(status, "_", " ") + " state; use done or todo"
		return out, nil
	}
	want := status == "done"
	if tk.Completed == want {
		return out, nil
	}
	var upd struct {
		Data apiTask `json:"data"`
	}
	body := map[string]any{"data": map[string]any{"completed": want}}
	if err := api.Do(ctx, http.MethodPut, "/tasks/"+gid+"?opt_fields="+url.QueryEscape(taskFields), body, &upd); err != nil {
		// Asana refuses a change the token's access forbids. That leaves
		// the task as it is; other errors may be retried.
		if k := connectorsdk.KindOf(err); k == connectorsdk.ErrInvalidInput || k == connectorsdk.ErrNotFound {
			out.Reason = err.Error()
			return out, nil
		}
		return TaskUpdate{}, err
	}
	now := ticketOf(upd.Data, gid)
	out.Status, out.Completed, out.Changed = now.Status, now.Completed, true
	if now.URL != "" {
		out.URL = now.URL
	}
	return out, nil
}

// commentTask adds a comment to a task, as plain text.
func (c *Connector) commentTask(ctx context.Context, gid, body string) (map[string]string, error) {
	api := c.client()
	var got struct {
		Data apiTask `json:"data"`
	}
	if err := api.Do(ctx, http.MethodGet, "/tasks/"+gid+"?opt_fields=permalink_url", nil, &got); err != nil {
		return nil, err
	}
	if err := api.Do(ctx, http.MethodPost, "/tasks/"+gid+"/stories", map[string]any{"data": map[string]any{"text": body}}, nil); err != nil {
		return nil, err
	}
	return map[string]string{"url": got.Data.PermalinkURL}, nil
}

func links(u string) []string {
	if u == "" {
		return nil
	}
	return []string{u}
}

func (c *Connector) getTask(ctx context.Context, gid string) (Task, error) {
	api := c.client()
	var task struct {
		Data apiTask `json:"data"`
	}
	if err := api.Do(ctx, http.MethodGet, "/tasks/"+gid+"?opt_fields="+url.QueryEscape(taskFields), nil, &task); err != nil {
		return Task{}, err
	}
	var stories struct {
		Data []apiStory `json:"data"`
	}
	if err := api.Do(ctx, http.MethodGet, "/tasks/"+gid+"/stories?opt_fields="+url.QueryEscape("type,text,created_at,created_by.name,created_by.gid"), nil, &stories); err != nil {
		return Task{}, err
	}
	out := ticketOf(task.Data, gid)
	var deps struct {
		Data []apiTask `json:"data"`
	}
	err := api.Do(ctx, http.MethodGet, "/tasks/"+gid+"/dependencies?opt_fields="+url.QueryEscape("name,completed,permalink_url"), nil, &deps)
	// Dependencies are a paid feature: Asana answers 402 where the plan
	// has none, and there is nothing to list.
	if err != nil && !strings.Contains(err.Error(), " returned 402") {
		return Task{}, err
	}
	for _, d := range deps.Data {
		key := d.GID
		out.BlockedBy = append(out.BlockedBy, Blocker{Key: key, Title: d.Name, URL: d.PermalinkURL, Completed: d.Completed})
	}
	// Stories are comments and system events ("moved this task…"); only
	// comments are the conversation.
	for _, s := range stories.Data {
		if s.Type != "comment" {
			continue
		}
		author := ""
		if s.CreatedBy != nil {
			author = s.CreatedBy.Name
		}
		out.Comments = append(out.Comments, Comment{Author: author, Created: s.CreatedAt, Body: s.Text})
	}
	return out, nil
}

// ticketOf maps a task to task.get's fields, without comments.
func ticketOf(t apiTask, gid string) Task {
	out := Task{
		Key:         t.GID,
		URL:         t.PermalinkURL,
		Summary:     t.Name,
		Description: t.Notes,
		Completed:   t.Completed,
		Labels:      []string{},
		Comments:    []Comment{},
		BlockedBy:   []Blocker{},
	}
	if out.Key == "" {
		out.Key = gid
	}
	for _, tag := range t.Tags {
		out.Labels = append(out.Labels, tag.Name)
	}
	if t.Assignee != nil {
		out.Assignee = t.Assignee.Name
	}
	for _, m := range t.Memberships {
		if m.Project != nil && out.Project == "" {
			out.Project = m.Project.Name
		}
		if m.Section != nil && out.Status == "" {
			out.Status = m.Section.Name
		}
	}
	if t.Completed {
		out.Status = "completed"
	} else if out.Status == "" {
		out.Status = "open"
	}
	return out
}
