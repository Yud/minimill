// Package agent is the contract for agent control: starting coding agents (Claude Code, Codex, Cursor) in a
// workspace over ACP, prompting them, and serving the Minimill MCP server
// they call. Core uses it and implements Host; internal/agents implements
// Runtimes.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Yud/minimill/internal/contracts/base"
)

// Runtimes starts agent sessions.
type Runtimes interface {
	// Check reports whether a runtime can be started: known, and its
	// adapter found.
	Check(ctx context.Context, runtime string) error
	// Start starts the runtime in a workspace and opens a session.
	Start(ctx context.Context, spec SessionSpec) (Session, error)
}

// Models are the models a runtime offers, as its ACP session lists them
// (the session config option of category "model").
type Models struct {
	// Current is the model a new session starts with: the runtime's
	// default.
	Current string  `json:"current,omitempty"`
	Models  []Model `json:"models"`
}

// Model is one model a runtime offers.
type Model struct {
	// Value is what an agent's model: names, in the runtime's own terms.
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// SessionSpec says what to start.
type SessionSpec struct {
	// Runtime is the agent definition's runtime: "claude-code", "codex"
	// or "grok" ("cursor" is an old name for grok).
	Runtime string
	// Model is the agent's model, in the runtime's own terms, or empty
	// for its default.
	Model string
	// Instructions are the agent's own prompt ("who you are"), added to
	// the runtime's system prompt, or to the first prompt where the
	// runtime can't take one.
	Instructions string
	// Dir is the workspace the agent works in.
	Dir string
	// Env is added to the agent's minimal environment.
	Env map[string]string
	// Strict is the run's strict mode. A runtime that can take its model
	// login through the credential proxy (Claude Code) then needs Login,
	// and gets only the proxy's URL and a placeholder, never the secret.
	// Off, Login is ignored and agents use their own login.
	Strict bool
	// Project is the id of the run's project, whose strict sessions share
	// package caches.
	Project string
	// Login is the runtime's model login, or nil.
	Login *Login
	// DisableExternalMCPs keeps the agent from the MCP servers set up in
	// its runtime (your settings, plugins, claude.ai connectors), as far
	// as the runtime lets us. Off, the runtime loads them as usual.
	// Strict mode doesn't change it.
	DisableExternalMCPs bool
	// OutputSchema is the JSON Schema of the step's output fields, or
	// nil. set_output checks the agent's output against it, with the
	// summary every agent step returns.
	OutputSchema map[string]any
	// Host answers what the agent asks of Minimill.
	Host Host
	// OnUpdate receives the session's updates, in order, for the
	// transcript. It must not block for long.
	OnUpdate func(Update)
	// DisableTools are the names of Minimill's own step tools that are off
	// (ask_human, wait_for, list_events, report_progress). They aren't
	// listed, and a call to one is refused with a note that it's
	// unavailable. set_output can't be turned off.
	DisableTools []string
	// Tools, when set, are the session's own Minimill tools, in place of
	// a workflow step's (set_output, ask_human, report_progress): for a
	// session that isn't a step, such as the chief of staff. Host is then
	// asked only for permissions.
	Tools []Tool
	// Extra are tools offered with a step's, such as its project's
	// connector reads and actions. They're ignored when Tools is set.
	Extra []Tool
}

// LoginKind is a kind of model login a runtime takes in strict mode.
type LoginKind struct {
	// Kind is the name settings use, such as "api_key".
	Kind  string `json:"kind"`
	Label string `json:"label"`
	// Help says how to get one, in a sentence.
	Help string `json:"help"`
	// EnvName is the variable the runtime reads it from.
	EnvName string `json:"-"`
}

// Login is a runtime's model login: a secret reference, never a value.
type Login struct {
	// Kind is "oauth_token" (from `claude setup-token`) or "api_key".
	Kind string
	// Ref is the secret reference, such as keychain://claude/token.
	Ref string
	// Scope is the folder the reference resolves for.
	Scope base.Scope
}

// Tool is one of a session's own Minimill tools.
type Tool struct {
	Name        string
	Description string
	// InputSchema is the JSON Schema of its arguments.
	InputSchema map[string]any
	// OutputSchema, if set, is the JSON Schema of its result, an object.
	// The result then goes back as structured content too.
	OutputSchema map[string]any
	// Call runs it. The text goes back to the agent; an error goes back
	// as a failed call, for the agent to correct.
	// ctx carries the call's id (ToolCallID).
	Call func(ctx context.Context, args json.RawMessage) (string, error)
	// Guidance, if set, is a note added to the step's instructions while
	// the tool is offered. Tools with the same note share it.
	Guidance string
}

type toolCallKey struct{}

// WithToolCallID returns ctx carrying a tool call's id.
func WithToolCallID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, toolCallKey{}, id)
}

// ToolCallID is the id of the tool call ctx runs: the runtime's own id for
// the call when it sends one, or a random one. Empty outside a tool call.
func ToolCallID(ctx context.Context) string {
	id, _ := ctx.Value(toolCallKey{}).(string)
	return id
}

// Session is a running agent.
type Session interface {
	// Prompt sends a prompt and blocks until the agent's turn ends.
	Prompt(ctx context.Context, text string) (Turn, error)
	// Cancel asks the agent to end its turn at once; the Prompt in
	// progress returns StopCancelled. Permission requests and tool calls
	// still open are cancelled.
	Cancel() error
	// Close ends the session and stops the agent and everything it
	// started.
	Close() error
	// MaxHold is the longest a tool call (ask_human) may be held: a
	// little under the runtime's own tool-call timeout. Hold no longer,
	// then suspend; past it, the call is answered as suspended anyway.
	MaxHold() time.Duration
}

// Turn is how a turn ended.
type Turn struct {
	// StopReason is one of the Stop* values.
	StopReason string `json:"stop_reason"`
	// Usage is what the runtime reported for the turn, as it reported it.
	Usage json.RawMessage `json:"usage,omitempty"`
	// Model is the model the turn ran on: the spec's, or the runtime's
	// default when the spec names none. Empty when the runtime doesn't say.
	Model string `json:"model,omitempty"`
}

// Stop reasons (ACP's).
const (
	StopEndTurn         = "end_turn"
	StopMaxTokens       = "max_tokens"
	StopMaxTurnRequests = "max_turn_requests"
	StopRefusal         = "refusal"
	StopCancelled       = "cancelled"
)

// Host is what Core does for a session: the Minimill MCP server's tools
// and the agent's permission requests end up here.
type Host interface {
	// SetOutput receives the step's output, already checked against its
	// schema. An error is returned to the agent.
	SetOutput(ctx context.Context, output json.RawMessage) error
	// AskHuman puts the agent's question to you and blocks until you
	// answer or Core suspends the session. ctx ends if the agent's turn
	// is cancelled.
	AskHuman(ctx context.Context, q Question) (Answer, error)
	// WaitFor pauses the run until an event or a time.
	// Nil means the run will wait: the agent is told to end its turn. An
	// error says why it can't, and goes back to the agent.
	WaitFor(ctx context.Context, w Wait) error
	// ReportProgress receives a short progress note.
	ReportProgress(ctx context.Context, note string) error
	// Permission decides a permission request.
	Permission(ctx context.Context, req PermissionRequest) Decision
}

// Question is an agent's ask_human call.
type Question struct {
	// Title is the question on one short line, for your inbox. Empty: the
	// question's own first line.
	Title    string   `json:"title,omitempty"`
	Question string   `json:"question"`
	Choices  []string `json:"choices,omitempty"`
	// Handoff is what a fresh session needs to carry on if this one is
	// suspended.
	Handoff json.RawMessage `json:"handoff,omitempty"`
}

// Answer is the reply to a Question.
type Answer struct {
	Text string `json:"text,omitempty"`
	// Suspended means no answer came while the session was held: the
	// agent is told to end its turn, and the answer goes to a fresh
	// session later.
	Suspended bool `json:"suspended,omitempty"`
}

// Wait is an agent's wait_for call: the first of several conditions to
// happen, or just a time.
type Wait struct {
	// Any are the conditions: the first to happen wakes the run.
	Any []WaitCondition `json:"any,omitempty"`
	// After is how long to wait, such as "2h" or "3d". Without Any, it's
	// the whole wait.
	After string `json:"after,omitempty"`
	// Reason says what the run waits for, for the people watching it.
	Reason string `json:"reason"`
}

// WaitCondition is one thing a run can wait for.
type WaitCondition struct {
	// Event is an event type, a connector's own or an interface's
	// (code_host.pr.merged), from list_events.
	Event string `json:"event"`
	// On is the resource the event is about: its web address, key or
	// reference. An event about a resource linked to it counts too.
	On string `json:"on"`
	// If is a condition on the event, as a route case's if. It can use
	// event and run, such as run.base.
	If string `json:"if,omitempty"`
}

// PermissionRequest is an agent asking to run a tool.
type PermissionRequest struct {
	Title string `json:"title"`
	// Kind is ACP's tool kind: read, edit, delete, move, search, execute,
	// think, fetch, switch_mode or other.
	Kind string `json:"kind"`
	// Raw is the request as the agent sent it.
	Raw json.RawMessage `json:"raw,omitempty"`
}

// Decision answers a PermissionRequest.
type Decision string

const (
	AllowOnce    Decision = "allow_once"
	AllowAlways  Decision = "allow_always"
	RejectOnce   Decision = "reject_once"
	RejectAlways Decision = "reject_always"
)

// Update is one thing that happened in a session, for the transcript
type Update struct {
	At time.Time `json:"at"`
	// Kind is ACP's session update kind (agent_message_chunk,
	// agent_thought_chunk, tool_call, tool_call_update, plan,
	// usage_update, …), or Minimill's own: "permission" for a decided
	// permission request, "mcp" for a call to Minimill's tools,
	// "prompt" for a prompt sent.
	Kind string `json:"kind"`
	// Text is the text of a message or thought chunk, or of a prompt.
	Text string `json:"text,omitempty"`
	// Data is the rest, as the agent sent it or as Minimill recorded it.
	Data json.RawMessage `json:"data,omitempty"`
}

// ErrUnknownRuntime is returned for a runtime Minimill doesn't know.
var ErrUnknownRuntime = errors.New("unknown agent runtime")
