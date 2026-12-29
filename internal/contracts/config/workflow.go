package config

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Workflow definitions as loaded and checked. They
// are plain data, serialized to JSON when a run is frozen, so Core walks
// the same values the Registry checked.
//
// Strings that hold templates are kept as written; Core renders them with
// lib/expr when the step runs. Values under `with:` are JSON values
// (map[string]any, []any, string, float64, bool, nil) whose strings may
// hold templates.

// Origin says where a file was found.
type Origin string

const (
	OriginProject Origin = "project" // <project>/.minimill/
	OriginShared  Origin = "shared"  // ~/.minimill/
	OriginBuiltin Origin = "builtin" // shipped with the binary
)

// Workflow is a loaded workflow file.
type Workflow struct {
	Name string `json:"name"`
	// ID is its identity, which renaming it doesn't change; empty in a
	// file Minimill hasn't saved yet.
	ID          string `json:"id,omitempty"`
	Description string `json:"description,omitempty"`
	// Inputs are in file order, which is the start form's order.
	Inputs []Input `json:"inputs,omitempty"`
	// Vars are the workflow's defaults, in file order.
	Vars []Var `json:"vars,omitempty"`
	// Workspace is "new_branch" or "work_item"; empty in a workflow meant
	// as a child, which uses its parent's.
	Workspace string `json:"workspace,omitempty"`
	// WorkspaceBase is workspace's base: a template for the branch the
	// run starts from, evaluated when the workspace is prepared. Empty
	// means the repo's base.
	WorkspaceBase string `json:"workspace_base,omitempty"`
	// WorkspaceBranch is workspace's branch: a template for the name of
	// the branch a new_branch run creates, evaluated when the workspace is
	// prepared. Empty means minimill/<run id>.
	WorkspaceBranch string `json:"workspace_branch,omitempty"`
	// PreparesAt is the id of the step the workspace is prepared before,
	// unless a parent workflow already prepared it, or empty when no step
	// needs it (PreparesAt). Set when the workflow loads.
	PreparesAt string `json:"prepares_at,omitempty"`
	// Outcomes maps each outcome to the status it means: "succeeded" or
	// "failed".
	Outcomes map[string]string `json:"outcomes,omitempty"`
	// Output is what a calling step receives, as templates evaluated when
	// the workflow ends.
	Output map[string]any `json:"output,omitempty"`
	Steps  []Step         `json:"steps"`
	Source Source         `json:"source"`
}

// Source is where a file came from.
type Source struct {
	Origin Origin `json:"origin"`
	// Path is the workflow's folder, or the shared step's or agent's file.
	// For built-ins it's the path inside the binary.
	Path string `json:"path"`
}

// Input is one of a workflow's or shared step's inputs.
type Input struct {
	Name        string                 `json:"name"`
	Type        string                 `json:"type"` // string, number, boolean, enum, object
	Required    bool                   `json:"required,omitempty"`
	Label       string                 `json:"label,omitempty"` // on the start form; without it, the name in words
	Description string                 `json:"description,omitempty"`
	Values      []string               `json:"values,omitempty"`  // for enum
	Options     map[string]InputOption `json:"options,omitempty"` // metadata keyed by enum value
	// HasDefault distinguishes a default of null from no default.
	HasDefault bool `json:"has_default,omitempty"`
	Default    any  `json:"default,omitempty"`
}

// InputOption describes an enum value.
type InputOption struct {
	Label       string `json:"label,omitempty"`
	Description string `json:"description,omitempty"`
}

// Var is a var with its default and optional label and description.
type Var struct {
	Name        string `json:"name"`
	Default     any    `json:"default"`
	Label       string `json:"label,omitempty"`
	Description string `json:"description,omitempty"`
}

// Step kinds.
const (
	KindAgent    = "agent"
	KindShell    = "shell"
	KindAction   = "action"
	KindAskHuman = "ask_human"
	KindBranch   = "branch"
	KindUses     = "uses"
	KindEnd      = "end"
	// KindRoute waits for events on the run's work item and runs a child
	// workflow for each, until a child ends it.
	KindRoute = "route"
)

// The outcomes a route step can end with besides its done_when: the
// timeout expired and you chose End, or you pressed Mark done. A child
// workflow can't declare them.
const (
	OutcomeTimedOut   = "timed_out"
	OutcomeMarkedDone = "marked_done"
)

// RouteTimeout is a route step's timeout when it sets none.
const RouteTimeout = "14d"

// ParseDuration parses a route step's durations: a Go duration ("90m",
// "1h30m"), optionally starting with whole days ("14d", "1d12h").
func ParseDuration(s string) (time.Duration, error) {
	days := time.Duration(0)
	if i := strings.Index(s, "d"); i > 0 {
		n, err := strconv.Atoi(s[:i])
		if err != nil {
			return 0, fmt.Errorf("%q isn't a duration such as 30m, 6h or 14d", s)
		}
		days, s = time.Duration(n)*24*time.Hour, s[i+1:]
		if s == "" {
			return days, nil
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("%q isn't a duration such as 30m, 6h or 14d", s)
	}
	return days + d, nil
}

// Step is one step. Exactly one of the kind fields is set, matching Kind.
type Step struct {
	// ID is the step's id. A step written in a branch case has the id
	// "<branch id>.case<N>", N from 1.
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`

	Agent    *AgentStep    `json:"agent,omitempty"`
	Shell    *ShellStep    `json:"shell,omitempty"`
	Action   *ActionStep   `json:"action,omitempty"`
	AskHuman *AskHumanStep `json:"ask_human,omitempty"`
	Branch   Cases         `json:"branch,omitempty"`
	Uses     *UsesStep     `json:"uses,omitempty"`
	Route    *RouteStep    `json:"route,omitempty"`

	// End is the outcome the run ends with: for an end step, at once; for
	// any other, once the step has succeeded.
	End string `json:"end,omitempty"`

	Retry *Retry `json:"retry,omitempty"`
	// Timeout is a Go duration ("2m"), or empty for the kind's default.
	Timeout string `json:"timeout,omitempty"`
	// StallTimeout, for agent steps, is how long the agent may go without
	// any update while no tool call is running; empty means 5m.
	StallTimeout string `json:"stall_timeout,omitempty"`

	// Creates lists resources the step made, and Notify a notice for your
	// inbox: both evaluated after the step succeeds, and both may read
	// the step's own output. Not on end steps.
	Creates []Created `json:"creates,omitempty"`
	// CreatesList is creates: written as one expression that gives the
	// list, such as an agent's choice of files. Empty when Creates is set.
	CreatesList string  `json:"creates_list,omitempty"`
	Notify      *Notify `json:"notify,omitempty"`

	// Shared is set when the step was pasted in from a shared step. Its
	// templates see the shared step's inputs as `inputs`: Core renders
	// Shared.With in the calling workflow first.
	Shared *SharedRef `json:"shared,omitempty"`

	Pos Position `json:"pos"`
}

// Created is a resource or a file a step says it made, as templates. It
// has URL or File, not both.
type Created struct {
	Title string `json:"title"`
	// URL must be an https link once rendered.
	URL string `json:"url,omitempty"`
	// File is a path relative to the workspace: the file is copied into
	// the run's artifacts.
	File string `json:"file,omitempty"`
}

// Notify is a notice a step writes to your inbox, as templates. Body is
// Markdown; Link, an https link, is the notice's Open action.
type Notify struct {
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
	Link  string `json:"link,omitempty"`
}

// AgentStep runs a named agent.
type AgentStep struct {
	Agent string `json:"agent"`
	// Prompt is the task prompt template: written inline, or read from
	// PromptFile when the workflow loaded.
	Prompt     string `json:"prompt"`
	PromptFile string `json:"prompt_file,omitempty"`
	// OutputSchema is the JSON Schema of the agent's output, read from its
	// file, or nil.
	OutputSchema     map[string]any `json:"output_schema,omitempty"`
	OutputSchemaFile string         `json:"output_schema_file,omitempty"`
	// Permissions narrow the agent's defaults. Their format comes with
	// policy, so they're kept as written.
	Permissions map[string]any `json:"permissions,omitempty"`
	// Tools narrow the agent's connector tools further (Agent.Tools).
	// Nil leaves the agent's.
	Tools []string `json:"tools,omitempty"`
}

// ShellStep runs a command in the workspace.
type ShellStep struct {
	// Command may use only repo.* and vars.*.
	Command      string            `json:"command"`
	Env          map[string]string `json:"env,omitempty"`
	AllowFailure bool              `json:"allow_failure,omitempty"`
}

// ActionStep calls a connector or Minimill's git machinery.
type ActionStep struct {
	// Name is "<connector>.<operation>" or "git.<operation>".
	Name string         `json:"name"`
	With map[string]any `json:"with,omitempty"`
}

// AskHumanStep asks you and waits.
type AskHumanStep struct {
	Message string `json:"message"`
	// Show lists "diff", "diff_stat" or Markdown templates.
	Show    []string `json:"show,omitempty"`
	Choices []Choice `json:"choices,omitempty"`
}

// Choice is one of your options. Abort is always offered on top.
type Choice struct {
	Name string `json:"name"`
	// End ends the run with this outcome; empty continues.
	End string `json:"end,omitempty"`
}

// Cases are a branch step's cases, in order.
type Cases []Case

// Case is one case of a branch.
type Case struct {
	// Name labels the case; the output's `case` is the name, or the
	// position from 1 when there's none.
	Name string `json:"name,omitempty"`
	// When is a condition; empty when Else is set.
	When string `json:"when,omitempty"`
	Else bool   `json:"else,omitempty"`
	// Step is what the case runs: an agent, shell, action, uses or
	// ask_human step, with the id "<branch id>.case<N>". Nil for a case
	// that only ends the run.
	Step *Step `json:"step,omitempty"`
	// End ends the run with this outcome, after Step if there is one.
	End string `json:"end,omitempty"`
}

// UsesStep runs a child workflow.
type UsesStep struct {
	Workflow string         `json:"workflow"`
	With     map[string]any `json:"with,omitempty"`
	Repeat   *Repeat        `json:"repeat,omitempty"`
}

// RouteStep waits for events on the run's work item, and timers, and runs a
// child workflow for each, one at a time, until a child ends with an
// outcome in DoneWhen.
type RouteStep struct {
	On       []RouteCase `json:"on"`
	DoneWhen []string    `json:"done_when"`
	// Timeout is a Go duration; empty means RouteTimeout.
	Timeout string `json:"timeout,omitempty"`
}

// RouteCase is one case of a route step: an event or a timer, and the
// child workflow it runs.
type RouteCase struct {
	// Event is an event type, a connector's own or an interface's; empty
	// for a timer.
	Event string `json:"event,omitempty"`
	// If is a condition on `event`.
	If string `json:"if,omitempty"`
	// Every is a timer's period, a Go duration; empty for an event.
	Every string `json:"every,omitempty"`
	// Run is the child workflow's name; RunID its id when it loaded, which
	// the run resolves it by when the event arrives, so a rename doesn't
	// lose it.
	Run   string         `json:"run"`
	RunID string         `json:"run_id,omitempty"`
	With  map[string]any `json:"with,omitempty"`
}

// Repeat repeats a child workflow until its output is good enough.
type Repeat struct {
	// Until is a condition on `output`.
	Until string `json:"until"`
	// Max is the most rounds: a number, or a template such as
	// "{{ vars.test_rounds }}".
	Max any `json:"max"`
}

// Retry overrides a step kind's default retries.
type Retry struct {
	Attempts   int     `json:"attempts,omitempty"`
	Backoff    string  `json:"backoff,omitempty"`
	Factor     float64 `json:"factor,omitempty"`
	MaxBackoff string  `json:"max_backoff,omitempty"`
	Within     string  `json:"within,omitempty"`
}

// SharedRef records a pasted shared step.
type SharedRef struct {
	Name string         `json:"name"`
	With map[string]any `json:"with,omitempty"`
	// Inputs are the shared step's declared inputs.
	Inputs []Input `json:"inputs,omitempty"`
	Source Source  `json:"source"`
}

// Agent is an agent definition, with the
// overrides of the folder configs above the run's project applied.
type Agent struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Runtime is the CLI that runs it, such as claude-code or codex.
	Runtime string `json:"runtime"`
	Model   string `json:"model,omitempty"`
	// MaxRunning limits how many sessions of this agent run at once; 0
	// for no limit of its own.
	MaxRunning int `json:"max_running,omitempty"`
	// Permissions are the default policy for its steps. Their format comes
	// with policy, so they're kept as written.
	Permissions map[string]any `json:"permissions,omitempty"`
	// DisableTools are the tools its steps don't get. Each is a connector
	// (linear), a connector's reads or writes (notion.read, notion.write),
	// all of Minimill's tools (minimill) or one of them
	// (minimill.ask_human, minimill.pause, minimill.report_progress).
	// Everything else is on, including tools added later. A step's own
	// tools list can only narrow what's left. Entries for connectors the
	// project doesn't have are kept: the agent may be shared.
	DisableTools []string `json:"disable_tools,omitempty"`
	// DisableExternalMCPs keeps its sessions from the MCP servers set up
	// in their runtime: only Minimill's tools. False when the file leaves
	// it out.
	DisableExternalMCPs bool `json:"disable_external_mcps,omitempty"`
	// Instructions are the agent's own prompt: the Markdown body.
	Instructions string `json:"instructions"`
	Source       Source `json:"source"`
}

// WorkspaceWorkItem is the workspace source that continues the branch
// its work item's PR is on.
const WorkspaceWorkItem = "work_item"

// WorkflowInfo describes a workflow found for a project, for the workflow
// list and the start form.
type WorkflowInfo struct {
	Name string `json:"name"`
	// ID is its identity (Workflow.ID).
	ID          string `json:"id,omitempty"`
	Description string `json:"description,omitempty"`
	Source      Source `json:"source"`
	// Startable is false for a workflow without a workspace, which runs
	// only as part of another.
	Startable bool `json:"startable"`
	// ContinuesWorkItem marks a workflow that continues a work item's PR
	// branch: starting it needs the work item, which a trigger on the PR
	// finds, or you pick in the start form.
	ContinuesWorkItem bool    `json:"continues_work_item,omitempty"`
	Inputs            []Input `json:"inputs,omitempty"`
	// Vars are the defaults after your settings and folder configs, which
	// the start form can override.
	Vars []Var `json:"vars,omitempty"`
	// Problems are why the workflow can't be used, and warnings.
	Problems Problems `json:"problems,omitempty"`
	// Changes are files this workflow uses that changed since you accepted
	// them, including the workflow itself. Runs use the accepted versions.
	Changes []Change `json:"changes,omitempty"`
	UsedBy  []string `json:"used_by,omitempty"`
}

// RunSnapshot is everything a run is frozen with when it starts.
type RunSnapshot struct {
	Project  Project `json:"project"`
	Workflow string  `json:"workflow"`
	// Workflows holds the workflow and every child workflow it uses.
	Workflows map[string]*Workflow `json:"workflows"`
	// Agents holds the agents their steps run, with folder overrides.
	Agents map[string]*Agent `json:"agents,omitempty"`
	// Inputs are the root workflow's inputs, checked, with defaults.
	Inputs map[string]any `json:"inputs"`
	// Vars are each workflow's resolved vars, by workflow name.
	Vars map[string]map[string]any `json:"vars"`
	// Settings are the project's layered settings.
	Settings Settings `json:"settings"`
	// Versions maps each file used ("workflow:<name>", "step:<name>",
	// "agent:<name>", "prompt:<path>") to the hash of its content.
	Versions map[string]string `json:"versions"`
}

// ChangeState says how a file differs from the version you accepted.
type ChangeState string

const (
	ChangeNew      ChangeState = "new"      // never accepted
	ChangeModified ChangeState = "modified" // differs from the accepted version
	ChangeDeleted  ChangeState = "deleted"  // accepted, now gone
)

// Change is a workflow, shared step, agent or shared prompt that differs
// from the version you accepted. Runs keep using the accepted
// version until you accept the change.
type Change struct {
	Kind   string      `json:"kind"` // workflow, connector, step, agent, prompt
	Name   string      `json:"name"`
	Origin Origin      `json:"origin"`
	Path   string      `json:"path"`
	State  ChangeState `json:"state"`
	// Current and Accepted are content hashes; empty when there is none.
	Current  string `json:"current,omitempty"`
	Accepted string `json:"accepted,omitempty"`
	// AcceptedPath is the folder holding the accepted copy, for a diff.
	AcceptedPath string `json:"accepted_path,omitempty"`
	// Problems are the new version's validation results. A version with
	// errors can't be accepted.
	Problems Problems `json:"problems,omitempty"`
}

// CustomConnector is a connector loaded from a folder, not built in
// <project>/.minimill/connectors/<name>/ or the global
// ~/.minimill/connectors/<name>/. Only an accepted version runs.
type CustomConnector struct {
	Name string `json:"name"`
	// Origin is OriginProject or OriginShared (the global folder).
	Origin Origin `json:"origin"`
	// Path is its folder.
	Path string `json:"path"`
	// Current and Accepted are content hashes of the whole folder; empty
	// when there is none.
	Current  string `json:"current,omitempty"`
	Accepted string `json:"accepted,omitempty"`
	// AcceptedPath is the folder holding the accepted copy: what Minimill
	// builds and runs.
	AcceptedPath string `json:"accepted_path,omitempty"`
	// State is empty when the folder is the accepted version; else the
	// change waiting to be accepted.
	State ChangeState `json:"state,omitempty"`
	// AlsoGlobal is set on a project connector that the global folder has
	// too, under the same name: it was shared.
	AlsoGlobal bool `json:"also_global,omitempty"`
	// Problems are the current version's validation results.
	Problems Problems `json:"problems,omitempty"`
}
