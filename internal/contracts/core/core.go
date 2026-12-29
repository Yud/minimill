// Package core is the contract the public API uses to command Core
package core

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Yud/minimill/internal/contracts/base"
)

// ErrInvalid wraps a command Core refuses as asked: an answer that isn't
// one of the choices, or deleting the workspace of a run still active.
var ErrInvalid = errors.New("invalid request")

// Core runs workflows. Every command returns once its effect is durably
// recorded, not once it has happened; the outcome shows up in the run's
// events.
type Core interface {
	// StartRun checks the request (project, accepted workflow, inputs,
	// vars) and queues the run. Starting with a RunID that already exists
	// returns the existing run.
	StartRun(ctx context.Context, req StartRun) (string, error)
	// CancelRun stops a run, whatever it's doing. Cancelling an ended run
	// does nothing.
	CancelRun(ctx context.Context, run, reason string) error
	// SkipStep stops a running agent or shell step and skips it: the files
	// it changed are kept, and the run goes on. Inside a repeat, the
	// nearest repeat is skipped. ErrInvalid if the step isn't running.
	SkipStep(ctx context.Context, run string, step int64, reason string) error
	// RetryFrom runs a failed, aborted or cancelled run again from one of
	// its steps. Earlier steps keep their results; that step and
	// the ones after it are replaced, in the same run.
	RetryFrom(ctx context.Context, run string, step int64) error
	// Answer answers an inbox item. The first answer wins.
	Answer(ctx context.Context, item int64, answer Answer) error
	// WorkflowNotices lists the workflows that used to load and no longer
	// do, after an update. A notice closes once its workflow loads again.
	WorkflowNotices(ctx context.Context) ([]WorkflowNotice, error)
	// Dismiss closes an inbox item that needs no answer: a failed run's,
	// once you've seen it.
	Dismiss(ctx context.Context, item int64) error
	// MarkDone ends a run's route step that's waiting, with the outcome
	// marked_done; the run goes on
	// with its next step. It ends an agent's wait too, and the run carries
	// on without what it waited for. step and since name the wait you saw:
	// ErrInvalid if the run isn't in that wait any more.
	MarkDone(ctx context.Context, run string, step int64, since time.Time) error
	// RetryChild runs a route step's failed child again, for the event or
	// timer that started it, from its notice in the inbox; the notice
	// closes. ErrInvalid if the item isn't such a notice, is closed, or
	// its run isn't waiting for events.
	RetryChild(ctx context.Context, item int64) error
	// CloseWorkItem closes an open work item by hand: one no run owns,
	// such as a PR a person opened. ErrInvalid if a run that's still going
	// owns it.
	CloseWorkItem(ctx context.Context, key string) error
	// Diff returns what a step changed in the run's workspace: from the
	// commit it started at to where the next step started, or to the
	// working tree while it's the last one. Step 0 is the whole run: from
	// the commit the workspace started at to the working tree.
	Diff(ctx context.Context, run string, step int64) (Diff, error)
	// DeleteWorkspace deletes an ended run's workspace. The remote branch
	// is left alone.
	DeleteWorkspace(ctx context.Context, run string) error
	// OpenSession prepares a run's workspace for you to work in with an
	// agent: as it is, or recreated from the run's branch if it
	// was deleted. It writes a brief of what the run did and the files
	// that start the session. It works for a run in any state and isn't
	// recorded in the run.
	OpenSession(ctx context.Context, run string) (Session, error)
}

// Session is what OpenSession prepared.
type Session struct {
	// Workspace is the folder to work in, on Branch.
	Workspace string `json:"workspace"`
	Branch    string `json:"branch"`
	// Recreated means the workspace had been deleted: it's a new clone of
	// the run's pushed branch, or of its base if it never pushed.
	Recreated bool `json:"recreated,omitempty"`
	// Active means the run is still queued, running or waiting: its next
	// step needs the workspace clean, so commit or undo your changes
	// before it goes on.
	Active bool `json:"active,omitempty"`
	// Brief is the path of the brief: what the run did, in Markdown.
	Brief string `json:"brief"`
	// MCPConfig is the path of the MCP config that attaches Minimill's
	// read-only tools to the session.
	MCPConfig string `json:"mcp_config"`
	// Command starts the session, from any folder.
	Command string `json:"command"`
	// Script runs the command in a terminal and leaves a shell there.
	Script string `json:"script"`
}

// StartRun is a request to start a run.
type StartRun struct {
	Project  string
	Workflow string
	Inputs   map[string]any
	Vars     map[string]any
	// RunID is optional: the caller's own id, which makes starting
	// idempotent. Core generates a ULID otherwise.
	RunID string
	// WorkItem is the key of the work item the run works on, if any.
	WorkItem string
	// Trigger is the id of the trigger that starts the run; empty for a
	// start by hand.
	Trigger string
}

// Answer is your answer to an inbox item.
type Answer struct {
	// Choice is one of the item's choices, or "abort".
	Choice string `json:"choice"`
	// Text is an optional comment, or the free-text answer.
	Text string `json:"text,omitempty"`
}

// Diff is what a step changed.
type Diff struct {
	From string `json:"from"`
	// To is the commit the diff ends at, or empty for the working tree: the
	// step is still running, or nothing ran after it.
	To    string `json:"to,omitempty"`
	Patch string `json:"patch"`
}

// The types below are what the Connectors page and the triggers API read
// about connectors, their events and triggers.
// Core provides them; the API declares the interface it uses.

// AgentToolGroup is one source of tools on the agent page: Minimill's own,
// or a connector of the project that offers tools to agents. Each part has
// an id an agent's disable_tools names as <group id>.<part id>; the group's
// own id turns off all of it.
type AgentToolGroup struct {
	// ID is "minimill" or the connector's name.
	ID    string `json:"id"`
	Label string `json:"label"`
	// Tools are the group's tool names, when it has no parts.
	Tools []string `json:"tools,omitempty"`
	// Parts are Minimill's optional tools, or a connector's reads and
	// writes when it has both.
	Parts []AgentToolPart `json:"parts,omitempty"`
}

// AgentToolPart is a switch below a group's.
type AgentToolPart struct {
	ID    string   `json:"id"`
	Label string   `json:"label"`
	Tools []string `json:"tools"`
}

// ConnectorSummary is one connector in one scope.
type ConnectorSummary struct {
	Name string `json:"name"`
	// Scope is the folder whose config configures it.
	Scope base.Scope `json:"scope"`
	// Projects are the projects that get the connector from this scope.
	Projects []string `json:"projects"`
	Triggers int      `json:"triggers"`
	// EventsLastDay counts the events received in the last 24 hours.
	EventsLastDay int `json:"events_last_day"`
	// Poll is how polling is going, or nil when no trigger needs it.
	Poll *PollStatus `json:"poll,omitempty"`
}

// ConnectorDetail is one connector.
type ConnectorDetail struct {
	Name    string      `json:"name"`
	Version string      `json:"version"`
	Events  []EventInfo `json:"events"`
	// Actions change things in the service; reads only fetch. Both are
	// what a workflow's action steps call.
	Actions []OperationInfo    `json:"actions"`
	Reads   []OperationInfo    `json:"reads"`
	Scopes  []ConnectorSummary `json:"scopes"`
}

// OperationInfo is an action or a read a connector offers.
type OperationInfo struct {
	// Name is the connector's own, such as pr.open; a workflow calls it
	// as <connector>.<name>.
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	InputSchema  json.RawMessage `json:"input_schema,omitempty"`
	OutputSchema json.RawMessage `json:"output_schema,omitempty"`
}

// EventInfo is an event type a connector reports.
type EventInfo struct {
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
	// Query is the query whose watch reports it; empty if triggers can't
	// use it yet (only resource watches report it).
	Query string `json:"query,omitempty"`
	// Resource is the kind of resource whose watch reports it, such as
	// "pr"; a trigger on it finds its work item by links (match: links).
	Resource string `json:"resource,omitempty"`
	// NoKey says the payload schema lists fields but has no item key.
	NoKey bool `json:"no_key,omitempty"`
	// Interface is the interface event it implements, such as
	// code_host.checks.completed; a trigger can name either.
	Interface string `json:"interface,omitempty"`
	// InterfaceInput is the schema of what a trigger on the interface
	// event gives in on.with; empty if it takes nothing.
	InterfaceInput json.RawMessage `json:"interface_input,omitempty"`
	// QueryInput is the schema of the query's parameters, which a
	// trigger gives in on.with.
	QueryInput    json.RawMessage `json:"query_input,omitempty"`
	PayloadSchema json.RawMessage `json:"payload_schema,omitempty"`
	Example       json.RawMessage `json:"example,omitempty"`
	// Latest is the newest real event of the type, if one arrived.
	Latest *Event `json:"latest,omitempty"`
}

// Event is an event a connector reported.
type Event struct {
	Scope      string          `json:"scope"`
	ID         string          `json:"id"`
	Type       string          `json:"type"`
	Resource   string          `json:"resource"`
	OccurredAt time.Time       `json:"occurred_at,omitzero"`
	ReceivedAt time.Time       `json:"received_at,omitzero"`
	Links      []string        `json:"links,omitempty"`
	Payload    json.RawMessage `json:"payload"`
	Watches    []string        `json:"watches,omitempty"`
}

// PollStatus is how polling a connector scope is going.
type PollStatus struct {
	Scope     base.Scope `json:"scope"`
	Connector string     `json:"connector"`
	// Every is how often the scope is polled; EverySeconds is the same,
	// for JSON.
	Every        time.Duration `json:"-"`
	EverySeconds float64       `json:"every_seconds"`
	// Watches are the queries polled, such as "issues.assigned".
	Watches []string `json:"watches"`
	// LastPoll is when the last poll finished; zero before the first.
	LastPoll time.Time `json:"last_poll,omitzero"`
	// LastError is why the last poll failed, or empty.
	LastError string `json:"last_error,omitempty"`
	// Failures counts polls failed in a row.
	Failures int `json:"failures,omitempty"`
	// Rejected are the events the last poll dropped, and why: their
	// payloads broke the connector's contract.
	Rejected []string  `json:"rejected,omitempty"`
	NextPoll time.Time `json:"next_poll"`
}

// TriggerCheck is what checking a trigger found.
type TriggerCheck struct {
	// Problems are what's wrong with it; empty when it's fine.
	Problems []CheckProblem `json:"problems,omitempty"`
	// Event is what it was tried on: the latest real event of its type,
	// or the connector's example (Example set), or nil if neither.
	Event   *Event `json:"event,omitempty"`
	Example bool   `json:"example,omitempty"`
	// Runs says whether the event would start a run: every check passes
	// tell.
	Runs bool `json:"runs"`
	// Reason says why it wouldn't.
	Reason   string         `json:"reason,omitempty"`
	WorkItem string         `json:"work_item,omitempty"`
	Inputs   map[string]any `json:"inputs,omitempty"`
}

// CheckProblem is something wrong with a trigger.
type CheckProblem struct {
	// Field is the trigger's field, such as "on.event" or "inputs.ticket".
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

// CurrentTicket is a ticket that matches a trigger's query now, as an
// event of the trigger's type, and what the trigger would do with it
type CurrentTicket struct {
	Event Event `json:"event"`
	// Runs says the trigger would start a run on it: if:, when: and the
	// repeat policy allow it.
	Runs bool `json:"runs"`
	// Reason says why it wouldn't.
	Reason   string         `json:"reason,omitempty"`
	WorkItem string         `json:"work_item,omitempty"`
	Inputs   map[string]any `json:"inputs,omitempty"`
	// Ran is the run the repeat policy counts, when it blocks.
	Ran string `json:"ran,omitempty"`
	// Checks are every check the trigger made on it, in order.
	Checks []Check `json:"checks"`
}

// Checks a trigger makes on an event, in this order. A dry run leaves out CheckOn and CheckStart.
const (
	CheckOn       = "on"
	CheckConfig   = "config"
	CheckAge      = "age"
	CheckIf       = "if"
	CheckWorkItem = "work_item"
	CheckRepeat   = "repeat"
	CheckWhen     = "when"
	CheckInputs   = "inputs"
	CheckStart    = "start"
)

// How a check went.
const (
	CheckPassed     = "passed"
	CheckFailed     = "failed"
	CheckNotReached = "not_reached"
)

// Check is one check a trigger made on an event.
type Check struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	// Reason says why it failed, in words.
	Reason string `json:"reason,omitempty"`
	// Field is the trigger's field at fault, when the failure is an error
	// in the trigger (a condition that doesn't parse), not a no-match.
	Field string `json:"field,omitempty"`
	// Expr is the condition it evaluated.
	Expr string `json:"expr,omitempty"`
	// Values are what it used: the fields a condition read by their
	// path, the work item's key, the inputs.
	Values map[string]any `json:"values,omitempty"`
	// Run is the run the repeat policy counts, or the run it started.
	Run string `json:"run,omitempty"`
}

// TriggerTest is a dry run of a trigger on what matches its query now.
type TriggerTest struct {
	Sources []TestSource    `json:"sources"`
	Tickets []CurrentTicket `json:"tickets"`
}

// TestSource is one connector a dry run asked, and what it answered.
type TestSource struct {
	Connector string         `json:"connector"`
	Scope     string         `json:"scope"`
	Event     string         `json:"event"`
	Account   string         `json:"account,omitempty"`
	Query     string         `json:"query"`
	With      map[string]any `json:"with,omitempty"`
	AskedAt   time.Time      `json:"asked_at"`
	Count     int            `json:"count"`
	Error     string         `json:"error,omitempty"`
}

// TriggerDecision is a decision a trigger made on a real event, with the
// event and every check.
type TriggerDecision struct {
	Event     *Event    `json:"event,omitempty"`
	Outcome   string    `json:"outcome"`
	Reason    string    `json:"reason,omitempty"`
	Run       string    `json:"run,omitempty"`
	WorkItem  string    `json:"work_item,omitempty"`
	DecidedAt time.Time `json:"decided_at"`
	Checks    []Check   `json:"checks"`
}

// BaseRuleTest is what a project's base branch rule gives for a ticket
// Test box.
type BaseRuleTest struct {
	// Ticket is the ticket's key.
	Ticket string `json:"ticket"`
	Field  string `json:"field"`
	// Value is the field's value as the ticket has it; null if it has
	// none.
	Value any `json:"value"`
	// Matched is the text the regex matched in: the field, or a list's
	// first item that matches. Empty if nothing matched.
	Matched string `json:"matched,omitempty"`
	// Branch is the branch the rule gives; empty if it gives none, and
	// the run uses the repo's base.
	Branch string `json:"branch,omitempty"`
}

// WorkflowNotice tells you a workflow that used to load no longer does,
// after an update.
type WorkflowNotice struct {
	// Project is the project name.
	Project string `json:"project"`
	// ID is the workflow id; Name is its name now.
	ID   string `json:"id"`
	Name string `json:"name"`
	// Problem is what is wrong, with the changelog explanation.
	Problem   string    `json:"problem"`
	CreatedAt time.Time `json:"created_at"`
}
