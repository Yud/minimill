package connector

import (
	"encoding/json"
	"maps"
	"net/url"
	"slices"
	"strings"
)

// Interfaces: contracts several connectors implement,
// so workflows, triggers and the core never name a vendor. A workflow
// calls <interface>.<operation> (tracker.ticket.get); a trigger names
// <interface>.<event> (code_host.checks.completed). The core picks the
// connector that serves it, and checks inputs, outputs and payloads
// against the schemas here as well as the connector's own.

// Interface is one interface, at one version.
type Interface struct {
	Name    string `json:"name"`
	Version int    `json:"version"`
	// Description says what it's for, in a sentence.
	Description string `json:"description"`
	// Label, Question and Noun are for people: "Tracker", "Where do
	// your tickets live?", "ticket" (what any implementation's items
	// are called, when no connector is chosen yet).
	Label    string                    `json:"label"`
	Question string                    `json:"question"`
	Noun     string                    `json:"noun"`
	Actions  map[string]Operation      `json:"actions,omitempty"`
	Reads    map[string]Operation      `json:"reads,omitempty"`
	Events   map[string]InterfaceEvent `json:"events,omitempty"`
}

// InterfaceEvent is an event an interface defines.
type InterfaceEvent struct {
	Description string `json:"description"`
	// InputSchema is the parameters of the event, such as the branch to
	// watch: what a trigger gives in on.with. Empty if it takes nothing.
	// The query of a connector's event must accept the same parameters.
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
	// ProjectRepo says the event is about the project's repo. Minimill
	// adds it to the parameters as repo, so a trigger doesn't give it. If
	// the event takes a branch (TakesBranch), it also adds the base branch
	// from the project's settings as branch, when the trigger gives none
	// and the settings have one.
	ProjectRepo   bool            `json:"project_repo,omitempty"`
	PayloadSchema json.RawMessage `json:"payload_schema"`
}

// TakesBranch says the event's parameters have a branch.
func (e InterfaceEvent) TakesBranch() bool {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(e.InputSchema, &s) != nil {
		return false
	}
	_, ok := s.Properties["branch"]
	return ok
}

// Implementation is how a connector implements an interface: the
// interface's names mapped to its own.
type Implementation struct {
	Version int               `json:"version"`
	Actions map[string]string `json:"actions,omitempty"`
	Reads   map[string]string `json:"reads,omitempty"`
	// Events maps the interface's event names (checks.completed) to the
	// connector's event types (github.checks.completed).
	Events map[string]string `json:"events,omitempty"`
}

// Interface names.
const (
	Tracker   = "tracker"
	CodeHost  = "code_host"
	Knowledge = "knowledge"
)

// Interfaces are the interfaces this build defines, by name.
var Interfaces = map[string]Interface{
	Tracker: {
		Name: Tracker, Version: 1,
		Description: "Where tickets live: Asana, Jira, Linear.",
		Label:       "Tracker", Question: "Where do your tickets live?", Noun: "ticket",
		Actions: map[string]Operation{
			"ticket.update": {
				Description:  "Move a ticket to a status: todo, in_progress, done or canceled. Each tracker maps it to its own states. When it can't make the move, it leaves the ticket as it is and returns changed: false with a reason.",
				InputSchema:  json.RawMessage(ticketUpdateInput),
				OutputSchema: json.RawMessage(ticketUpdateOutput),
				Outward:      true,
			},
			"ticket.comment": {
				Description:  "Add a comment to a ticket, as the account the connector uses.",
				InputSchema:  json.RawMessage(ticketCommentInput),
				OutputSchema: json.RawMessage(ticketCommentOutput),
				Outward:      true,
			},
		},
		Reads: map[string]Operation{
			"ticket.get": {
				Description:  "A ticket, with its text and comments.",
				InputSchema:  json.RawMessage(ticketGetInput),
				OutputSchema: json.RawMessage(ticketGetOutput),
			},
		},
		Events: map[string]InterfaceEvent{
			"ticket.created":   {Description: "A ticket was created, in any team or project you can see. A trigger narrows it with a condition. One created and completed between two checks is still reported as created. Turning a trigger on reports nothing that's already there.", PayloadSchema: json.RawMessage(ticketEventSchema)},
			"ticket.commented": {Description: "New comments on an open ticket assigned to you. One event per ticket per check.", PayloadSchema: json.RawMessage(ticketCommentedSchema)},
			"ticket.assigned":  {Description: "A ticket was assigned to you.", PayloadSchema: json.RawMessage(ticketEventSchema)},
			"ticket.changed":   {Description: "A ticket assigned to you changed.", PayloadSchema: json.RawMessage(ticketChangedSchema)},
			"ticket.completed": {Description: "A watched ticket was completed: done or canceled. Reported at once when it already is.", PayloadSchema: json.RawMessage(ticketEventSchema)},
		},
	},
	CodeHost: {
		Name: CodeHost, Version: 1,
		Description: "Where the code is hosted and reviewed: GitHub, GitLab. A PR is a pull request or a merge request.",
		Label:       "Code host", Question: "Where is your code hosted?", Noun: "PR",
		Actions: map[string]Operation{
			"pr.open": {
				Description:  "Open a PR, or return the open one for the same head branch.",
				InputSchema:  json.RawMessage(prOpenInput),
				OutputSchema: json.RawMessage(prOpenOutput),
				Outward:      true,
			},
			"pr.comment": {
				Description:  "Add a comment to a PR, as the account the connector uses.",
				InputSchema:  json.RawMessage(prCommentInput),
				OutputSchema: json.RawMessage(prCommentOutput),
				Outward:      true,
			},
		},
		Reads: map[string]Operation{
			"checks.logs": {
				Description:  "The checks that failed on a commit, with the end of each job's log.",
				InputSchema:  json.RawMessage(checksLogsInput),
				OutputSchema: json.RawMessage(checksLogsOutput),
			},
			"pr.review_comments": {
				Description:  "A PR's review messages and its comments on lines of the diff, only from people who can write to the repo. omitted counts the rest.",
				InputSchema:  json.RawMessage(reviewCommentsInput),
				OutputSchema: json.RawMessage(reviewCommentsOutput),
			},
			"pr.get": {
				Description:  "A PR as it is now: open, merged or closed, its newest commit, and how CI went on it. Check it before acting on an event, which may be out of date.",
				InputSchema:  json.RawMessage(reviewCommentsInput), // repo and number
				OutputSchema: json.RawMessage(prGetOutput),
			},
		},
		Events: map[string]InterfaceEvent{
			"checks.completed":        {Description: "CI finished on a watched PR's newest commit: it passed or failed.", PayloadSchema: json.RawMessage(checksSchema)},
			"review.submitted":        {Description: "Someone gave feedback on a watched PR: approved it, asked for changes, or commented with no verdict. One event per person per check, for their latest.", PayloadSchema: json.RawMessage(reviewSchema)},
			"pr.merged":               {Description: "A watched PR was merged.", PayloadSchema: json.RawMessage(prSchema)},
			"pr.closed":               {Description: "A watched PR was closed without merging.", PayloadSchema: json.RawMessage(prSchema)},
			"pr.conflicted":           {Description: "A watched PR can't merge because of conflicts with its base branch.", PayloadSchema: json.RawMessage(conflictedSchema)},
			"pr.opened":               {Description: "A PR was opened in the project's repo, in any state. One opened and merged between two checks is still reported, with its current state.", InputSchema: json.RawMessage(repoInput), ProjectRepo: true, PayloadSchema: json.RawMessage(repoPRSchema)},
			"pr.ready":                {Description: "A draft PR in the project's repo was marked ready for review.", InputSchema: json.RawMessage(repoInput), ProjectRepo: true, PayloadSchema: json.RawMessage(repoPRSchema)},
			"pr.updated":              {Description: "A PR in the project's repo got new commits. Several between two checks are one event, for the newest.", InputSchema: json.RawMessage(repoInput), ProjectRepo: true, PayloadSchema: json.RawMessage(prUpdatedSchema)},
			"pr.review_requested":     {Description: "Someone asked the account the connector uses to review a PR in the project's repo.", InputSchema: json.RawMessage(repoInput), ProjectRepo: true, PayloadSchema: json.RawMessage(repoPRSchema)},
			"branch.checks_completed": {Description: "CI finished on a branch's newest commit: it passed or failed.", InputSchema: json.RawMessage(branchUpdatedInput), ProjectRepo: true, PayloadSchema: json.RawMessage(branchChecksSchema)},
			"tag.created":             {Description: "A tag was created in the project's repo.", InputSchema: json.RawMessage(repoInput), ProjectRepo: true, PayloadSchema: json.RawMessage(tagCreatedSchema)},
			"branch.updated":          {Description: "A branch of the project's repo got new commits, from a merge or a push. Several updates between two checks are one event, for the newest commit.", InputSchema: json.RawMessage(branchUpdatedInput), ProjectRepo: true, PayloadSchema: json.RawMessage(branchUpdatedSchema)},
		},
	},
	Knowledge: {
		Name: Knowledge, Version: 1,
		Description: "Where a team keeps its docs: Notion, Confluence. Optional. A connector may implement only the reads.",
		Label:       "Knowledge vault", Question: "Where does your team keep its docs?", Noun: "page",
		Actions: map[string]Operation{
			"page.create": {
				Description:  "Create a page under a parent page, from a title and Markdown.",
				InputSchema:  json.RawMessage(pageCreateInput),
				OutputSchema: json.RawMessage(pageCreateOutput),
				Outward:      true,
			},
			"page.update": {
				Description:  "Replace a page's Markdown. Fails if the page was edited after the edited time you pass, which page.get returned.",
				InputSchema:  json.RawMessage(pageUpdateInput),
				OutputSchema: json.RawMessage(pageUpdateOutput),
				Outward:      true,
			},
		},
		Reads: map[string]Operation{
			"search": {
				Description:  "Search the vault for pages. Returns each page's id, title, link and last edit.",
				InputSchema:  json.RawMessage(knowledgeSearchInput),
				OutputSchema: json.RawMessage(knowledgeSearchOutput),
			},
			"page.get": {
				Description:  "A page's title, link and Markdown. A long page is cut: truncated says so, and next_offset starts the next part.",
				InputSchema:  json.RawMessage(pageGetInput),
				OutputSchema: json.RawMessage(pageGetOutput),
			},
		},
	},
}

// IsInterface says name is an interface's: connectors can't use it.
func IsInterface(name string) bool {
	_, ok := Interfaces[name]
	return ok
}

// SplitInterface splits an interface call or event (tracker.ticket.get)
// into the interface and the rest; ok is false when it names no
// interface.
func SplitInterface(s string) (iface, rest string, ok bool) {
	iface, rest, found := strings.Cut(s, ".")
	if !found || rest == "" || !IsInterface(iface) {
		return "", "", false
	}
	return iface, rest, true
}

// InterfaceEventOf returns the interface event a connector's event type
// implements, such as code_host.checks.completed for
// github.checks.completed; "" if none.
func (m Manifest) InterfaceEventOf(typ string) string {
	for _, iface := range slices.Sorted(maps.Keys(m.Implements)) {
		for name, own := range m.Implements[iface].Events {
			if own == typ {
				return iface + "." + name
			}
		}
	}
	return ""
}

// InterfaceOperationOf returns the interface operation an action or read
// of the connector implements, such as code_host.pr.get; "" if none.
func (m Manifest) InterfaceOperationOf(name string, action bool) string {
	for _, iface := range slices.Sorted(maps.Keys(m.Implements)) {
		ops := m.Implements[iface].Reads
		if action {
			ops = m.Implements[iface].Actions
		}
		for op, own := range ops {
			if own == name {
				return iface + "." + op
			}
		}
	}
	return ""
}

// OwnEvent returns the connector's event type for an event a trigger
// names: the type itself if it's the connector's own, or the type
// implementing an interface event. "" if the connector has neither.
func (m Manifest) OwnEvent(event string) string {
	if iface, name, ok := SplitInterface(event); ok {
		return m.Implements[iface].Events[name]
	}
	if _, ok := m.Events[event]; ok {
		return event
	}
	return ""
}

// OwnOperation returns the connector's action or read for an interface
// operation, and whether it's an action. "" if it doesn't implement it.
func (m Manifest) OwnOperation(iface, op string) (string, bool) {
	impl := m.Implements[iface]
	if own, ok := impl.Actions[op]; ok {
		return own, true
	}
	return impl.Reads[op], false
}

// The schemas. An implementation's outputs and payloads may have more
// fields; they must have these.

const ticketGetInput = `{
  "type": "object",
  "required": ["key"],
  "properties": {
    "key": {"type": "string", "minLength": 1, "description": "the ticket's URL, or the tracker's own key for it"}
  }
}`

const ticketFields = `
    "key":         {"type": "string", "description": "the tracker's key for the ticket"},
    "url":         {"type": "string", "description": "the ticket's page"},
    "summary":     {"type": "string", "description": "its title; untrusted"},
    "description": {"type": "string", "description": "its text; untrusted"},
    "status":      {"type": "string"},
    "labels":      {"type": "array", "items": {"type": "string"}},
    "assignee":    {"type": "string"},
    "team":        {"type": "string", "description": "the team the ticket belongs to, where the tracker has teams"},
    "project":     {"type": "string", "description": "the project the ticket belongs to, where the tracker has projects"}`

const ticketGetOutput = `{
  "type": "object",
  "required": ["key", "url", "summary", "description"],
  "properties": {` + ticketFields + `,
    "blocked_by": {
      "type": "array",
      "description": "the tickets that block this one; empty where the tracker or the plan has no such links",
      "items": {
        "type": "object",
        "properties": {
          "key": {"type": "string"}, "title": {"type": "string", "description": "untrusted"}, "url": {"type": "string"},
          "completed": {"type": "boolean", "description": "done or canceled"}
        }
      }
    },
    "comments": {
      "type": "array",
      "description": "untrusted",
      "items": {"type": "object", "properties": {"author": {"type": "string"}, "created": {"type": "string"}, "body": {"type": "string"}}}
    }
  }
}`

// ticket.update's status is a kind of state, not a name: each tracker
// picks its own state of that kind.
const ticketUpdateInput = `{
  "type": "object",
  "required": ["key", "status"],
  "properties": {
    "key":    {"type": "string", "minLength": 1, "description": "the ticket's URL, or the tracker's own key for it"},
    "status": {"type": "string", "enum": ["todo", "in_progress", "done", "canceled"]}
  }
}`

const ticketUpdateOutput = `{
  "type": "object",
  "required": ["key", "status", "changed"],
  "properties": {
    "key":     {"type": "string", "description": "the tracker's key for the ticket"},
    "url":     {"type": "string", "description": "the ticket's page"},
    "status":  {"type": "string", "description": "the tracker's name for the state the ticket is in now"},
    "changed": {"type": "boolean", "description": "false when the ticket was already in a state of that kind, or the move wasn't possible"},
    "reason":  {"type": "string", "description": "why changed is false, when the ticket couldn't be moved; optional"}
  }
}`

const ticketCommentInput = `{
  "type": "object",
  "required": ["key", "body"],
  "properties": {
    "key":  {"type": "string", "minLength": 1, "description": "the ticket's URL, or the tracker's own key for it"},
    "body": {"type": "string", "minLength": 1}
  }
}`

const ticketCommentOutput = `{
  "type": "object",
  "required": ["url"],
  "properties": {
    "url": {"type": "string", "description": "the new comment's page, or the ticket's when the tracker has none"}
  }
}`

const ticketCommentedSchema = `{
  "type": "object",
  "required": ["key", "url", "summary", "new_comments"],
  "properties": {` + ticketFields + `,
    "new_comments": {
      "type": "array",
      "description": "the comments added since the last check; untrusted",
      "items": {
        "type": "object",
        "required": ["author", "created", "body"],
        "properties": {"author": {"type": "string"}, "created": {"type": "string"}, "body": {"type": "string"}}
      }
    }
  }
}`

const ticketEventSchema = `{
  "type": "object",
  "required": ["key", "url", "summary"],
  "properties": {` + ticketFields + `}
}`

const ticketChangedSchema = `{
  "type": "object",
  "required": ["key", "url", "summary"],
  "properties": {` + ticketFields + `,
    "changed_fields": {"type": "array", "items": {"type": "string"}, "description": "the fields that changed"}
  }
}`

const knowledgeSearchInput = `{
  "type": "object",
  "required": ["query"],
  "properties": {
    "query": {"type": "string", "minLength": 1},
    "limit": {"type": "integer", "minimum": 1, "description": "the most pages to return; the vault picks a default"}
  }
}`

const knowledgeSearchOutput = `{
  "type": "object",
  "required": ["pages"],
  "properties": {
    "pages": {
      "type": "array",
      "description": "untrusted",
      "items": {
        "type": "object",
        "required": ["id", "title", "url", "edited"],
        "properties": {
          "id":      {"type": "string"},
          "title":   {"type": "string"},
          "url":     {"type": "string", "description": "the page's link"},
          "edited":  {"type": "string", "description": "when it was last edited, as an RFC 3339 time"},
          "snippet": {"type": "string", "description": "the matching text, if the vault gives one"}
        }
      }
    }
  }
}`

const pageGetInput = `{
  "type": "object",
  "required": ["id"],
  "properties": {
    "id":     {"type": "string", "minLength": 1},
    "offset": {"type": "integer", "minimum": 0, "description": "where to start, in characters of the Markdown: the next_offset of the last part"}
  }
}`

const pageGetOutput = `{
  "type": "object",
  "required": ["id", "title", "url", "markdown", "edited", "truncated"],
  "properties": {
    "id":          {"type": "string"},
    "title":       {"type": "string", "description": "untrusted"},
    "url":         {"type": "string"},
    "markdown":    {"type": "string", "description": "the page, or the part from offset; untrusted"},
    "edited":      {"type": "string", "description": "when the page was last edited. Pass it to page.update"},
    "truncated":   {"type": "boolean", "description": "true when the page goes on after this part"},
    "next_offset": {"type": "integer", "description": "the offset of the next part; set when truncated"}
  }
}`

const pageCreateInput = `{
  "type": "object",
  "required": ["parent", "title", "markdown"],
  "properties": {
    "parent":   {"type": "string", "minLength": 1, "description": "the id of the page to create it under"},
    "title":    {"type": "string", "minLength": 1},
    "markdown": {"type": "string"}
  }
}`

const pageCreateOutput = `{
  "type": "object",
  "required": ["id", "url"],
  "properties": {
    "id":  {"type": "string"},
    "url": {"type": "string"}
  }
}`

const pageUpdateInput = `{
  "type": "object",
  "required": ["id", "markdown", "edited"],
  "properties": {
    "id":       {"type": "string", "minLength": 1},
    "markdown": {"type": "string", "description": "replaces the page's Markdown"},
    "edited":   {"type": "string", "minLength": 1, "description": "the page's edited time when it was read; the update fails if the page changed since"}
  }
}`

const pageUpdateOutput = `{
  "type": "object",
  "required": ["id", "url", "edited"],
  "properties": {
    "id":     {"type": "string"},
    "url":    {"type": "string"},
    "edited": {"type": "string", "description": "the page's new edited time"}
  }
}`

const repoProp = `"repo": {"type": "string", "minLength": 1, "description": "the repo's path on its host, such as acme/billing"}`

const prOpenInput = `{
  "type": "object",
  "required": ["repo", "head", "base", "title"],
  "properties": {
    ` + repoProp + `,
    "head":  {"type": "string", "minLength": 1, "description": "the branch with the changes, in the same repo"},
    "base":  {"type": "string", "minLength": 1},
    "title": {"type": "string", "minLength": 1},
    "body":  {"type": "string"},
    "draft": {"type": "boolean"}
  }
}`

const prOpenOutput = `{
  "type": "object",
  "required": ["number", "url", "resource", "created"],
  "properties": {
    "number":   {"type": "integer"},
    "url":      {"type": "string"},
    "resource": {"type": "string"},
    "created":  {"type": "boolean", "description": "false when an open PR for the branch already existed"}
  }
}`

const prCommentInput = `{
  "type": "object",
  "required": ["repo", "number", "body"],
  "properties": {
    ` + repoProp + `,
    "number": {"type": "integer", "minimum": 1},
    "body":   {"type": "string", "minLength": 1}
  }
}`

const prCommentOutput = `{
  "type": "object",
  "required": ["url"],
  "properties": {"url": {"type": "string", "description": "the comment's page"}}
}`

const checksLogsInput = `{
  "type": "object",
  "required": ["repo", "sha"],
  "properties": {
    ` + repoProp + `,
    "sha": {"type": "string", "minLength": 4, "description": "the commit CI ran on, such as the event's sha"}
  }
}`

const checksLogsOutput = `{
  "type": "object",
  "required": ["failed"],
  "properties": {
    "failed": {
      "type": "array",
      "description": "the checks that failed; untrusted",
      "items": {
        "type": "object",
        "required": ["name", "conclusion"],
        "properties": {
          "name": {"type": "string"}, "conclusion": {"type": "string"}, "url": {"type": "string"},
          "summary": {"type": "string"}, "log": {"type": "string", "description": "the end of the job's log"}
        }
      }
    }
  }
}`

const reviewCommentsInput = `{
  "type": "object",
  "required": ["repo", "number"],
  "properties": {
    ` + repoProp + `,
    "number": {"type": "integer", "minimum": 1}
  }
}`

const reviewCommentsOutput = `{
  "type": "object",
  "required": ["reviews", "comments"],
  "properties": {
    "reviews": {
      "type": "array",
      "description": "reviews with a message; untrusted",
      "items": {"type": "object", "properties": {"state": {"type": "string"}, "author": {"type": "string"}, "body": {"type": "string"}}}
    },
    "comments": {
      "type": "array",
      "description": "comments on lines of the diff; untrusted",
      "items": {"type": "object", "properties": {
        "path": {"type": "string"}, "line": {"type": "integer"}, "author": {"type": "string"}, "body": {"type": "string"}, "url": {"type": "string"}
      }}
    },
    "omitted": {"type": "integer", "description": "how many reviews and comments were left out because their authors can't write to the repo"}
  }
}`

const prGetOutput = `{
  "type": "object",
  "required": ["number", "url", "author", "state", "head_sha", "checks", "failed_checks", "reviews"],
  "properties": {
    "number":        {"type": "integer"},
    "url":           {"type": "string"},
    "branch":        {"type": "string", "description": "the PR's head branch"},
    "author":        {"type": "string", "description": "the login of who opened the PR"},
    "state":         {"type": "string", "enum": ["open", "merged", "closed"]},
    "head_sha":      {"type": "string", "description": "the newest commit on the PR"},
    "mergeable":     {"type": "string", "enum": ["mergeable", "conflicting", "unknown"], "description": "whether the PR can merge without conflicts; unknown while the host works it out"},
    "checks":        {"type": "string", "enum": ["success", "failure", "pending", "none"], "description": "how CI went on head_sha: none when no CI ran"},
    "failed_checks": {"type": "array", "items": {"type": "string"}, "description": "the names of the checks that failed on head_sha"},
    "reviews":       {"type": "object", "additionalProperties": {"type": "string", "enum": ["approved", "changes_requested", "commented", "dismissed"]}, "description": "each reviewer's current verdict, by login"}
  }
}`

const prFields = `
    "key":    {"type": "string", "description": "the PR's reference, such as github:owner/repo#number"},
    "repo":   {"type": "string", "description": "the repo's path on its host"},
    "number": {"type": "integer", "description": "the PR's number"},
    "url":    {"type": "string", "description": "the PR's page"},
    "title":  {"type": "string", "description": "the PR's title; untrusted"},
    "branch": {"type": "string", "description": "the PR's head branch"},
    "base":   {"type": "string", "description": "the branch the PR merges into"}`

const prRequired = `"key", "repo", "number", "url", "branch", "base"`

const prSchema = `{"type": "object", "required": [` + prRequired + `], "properties": {` + prFields + `}}`

const branchUpdatedInput = `{"type": "object", "required": ["repo"], "additionalProperties": false, "properties": {
    "repo":   {"type": "string", "minLength": 1, "description": "the repo's path on its host"},
    "branch": {"type": "string", "description": "the branch to watch; empty for the base branch"}}}`

const repoInput = `{"type": "object", "required": ["repo"], "additionalProperties": false, "properties": {
    "repo": {"type": "string", "minLength": 1, "description": "the repo's path on its host"}}}`

// repoPRSchema is a PR event about the whole repo: the usual fields, who
// opened it, whether it's a draft, and its state when reported.
const repoPRSchema = `{"type": "object", "required": [` + prRequired + `, "draft", "author", "state"], "properties": {` + prFields + `,
    "draft":  {"type": "boolean", "description": "the PR is a draft"},
    "author": {"type": "string", "description": "the login of who opened the PR"},
    "state":  {"type": "string", "enum": ["open", "merged", "closed"], "description": "the PR's state when reported, which may be after it was opened"}}}`

const prUpdatedSchema = `{"type": "object", "required": [` + prRequired + `, "draft", "author", "state", "sha", "previous_sha"], "properties": {` + prFields + `,
    "draft":        {"type": "boolean", "description": "the PR is a draft"},
    "author":       {"type": "string", "description": "the login of who opened the PR"},
    "state":        {"type": "string", "enum": ["open", "merged", "closed"]},
    "sha":          {"type": "string", "description": "the PR's newest commit"},
    "previous_sha": {"type": "string", "description": "its newest commit at the check before"}}}`

const branchChecksSchema = `{"type": "object", "required": ["repo", "branch", "sha", "conclusion", "failed_checks", "url"], "properties": {
    "repo":          {"type": "string", "description": "owner/name"},
    "branch":        {"type": "string"},
    "sha":           {"type": "string", "description": "the commit CI ran on"},
    "conclusion":    {"type": "string", "enum": ["success", "failure"]},
    "failed_checks": {"type": "array", "items": {"type": "string"}, "description": "the names of the checks that failed"},
    "url":           {"type": "string", "description": "the commit's page"}}}`

const tagCreatedSchema = `{"type": "object", "required": ["repo", "tag", "sha", "url"], "properties": {
    "repo": {"type": "string", "description": "owner/name"},
    "tag":  {"type": "string"},
    "sha":  {"type": "string", "description": "the commit the tag points to"},
    "url":  {"type": "string", "description": "the tag's page"}}}`

const branchUpdatedSchema = `{"type": "object", "required": ["repo", "branch", "sha", "previous_sha", "url"], "properties": {
    "repo":         {"type": "string", "description": "owner/name"},
    "branch":       {"type": "string"},
    "sha":          {"type": "string", "description": "the branch's newest commit"},
    "previous_sha": {"type": "string", "description": "its newest commit at the check before"},
    "url":          {"type": "string", "description": "the newest commit's page"}}}`

const checksSchema = `{"type": "object", "required": [` + prRequired + `, "sha", "conclusion", "failed_checks"], "properties": {` + prFields + `,
    "sha":           {"type": "string", "description": "the commit CI ran on"},
    "conclusion":    {"type": "string", "enum": ["success", "failure"]},
    "failed_checks": {"type": "array", "items": {"type": "string"}, "description": "the names of the checks that failed"}}}`

const conflictedSchema = `{"type": "object", "required": [` + prRequired + `, "sha", "base_sha"], "properties": {` + prFields + `,
    "sha":      {"type": "string", "description": "the PR's newest commit"},
    "base_sha": {"type": "string", "description": "the base branch's commit the PR was compared with"}}}`

const reviewSchema = `{"type": "object", "required": [` + prRequired + `, "state", "author", "pr_author"], "properties": {` + prFields + `,
    "state":      {"type": "string", "enum": ["approved", "changes_requested", "commented", "dismissed"]},
    "author":     {"type": "string", "description": "the reviewer's login"},
    "pr_author":  {"type": "string", "description": "the login of who opened the PR. Hosts such as GitHub don't let them ask for changes on it, so their comments are the only way they can"},
    "body":       {"type": "string", "description": "the review's text; untrusted"},
    "review_url": {"type": "string", "description": "the review's page"},
    "author_can_write": {"type": "boolean", "description": "the reviewer can write to the repo. Workflows act only on reviews from people who can"}}}`

// OwnsURL says a link is the connector's own, given its config: it starts
// with one of Match's URLs, or its host is that of the config field
// Match.ConfigURL names (a Jira site).
func (m Manifest) OwnsURL(config json.RawMessage, link string) bool {
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return false
	}
	for _, p := range m.Match.URLs {
		if strings.HasPrefix(link, p) {
			return true
		}
	}
	h := configHost(config, m.Match.ConfigURL)
	return h != "" && strings.EqualFold(h, u.Hostname())
}

// ServesHost says the connector is the code host for git remotes on host:
// one of Git's hosts, or the host of Match.ConfigURL's field.
func (m Manifest) ServesHost(config json.RawMessage, host string) bool {
	if m.Git == nil || host == "" {
		return false
	}
	for _, h := range m.Git.Hosts {
		if strings.EqualFold(h, host) {
			return true
		}
	}
	h := configHost(config, m.Match.ConfigURL)
	return h != "" && strings.EqualFold(h, host)
}

// configHost is the host of the URL in a config's field; "" without one.
func configHost(config json.RawMessage, field string) string {
	if field == "" || len(config) == 0 {
		return ""
	}
	var cfg map[string]any
	if json.Unmarshal(config, &cfg) != nil {
		return ""
	}
	s, _ := cfg[field].(string)
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	return u.Hostname()
}
