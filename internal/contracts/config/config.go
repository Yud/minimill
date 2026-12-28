// Package config is the contract for Minimill's configuration: your
// settings, folder configs and triggers.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Yud/minimill/internal/contracts/base"
)

// RepoPath is the absolute, clean path of a checkout, such as
// /Users/me/work/acme/backend.
type RepoPath string

// Registry loads and validates configuration. Implementations are safe for
// concurrent use.
type Registry interface {
	// Settings returns the layered settings for a folder: built-in
	// defaults, then your settings, then each folder config from the
	// outermost to the folder itself. It works for any folder,
	// not only checkouts, so a connector's scope can be looked up the same
	// way. A config with problems returns a *Problems error.
	Settings(path RepoPath) (Settings, error)
	// Triggers returns every trigger, including broken ones.
	Triggers() []Trigger
	// Validate checks your settings, the triggers, and every folder config
	// that applies to a project or to one of extra.
	Validate(extra ...RepoPath) []Problem
	// Declared returns the credential references each config file declares,
	// keyed by the file's folder (base.Everywhere for your settings), for
	// every config that applies to a project or to one of extra.
	Declared(extra ...RepoPath) (map[base.Scope][]string, error)

	// Projects returns every project, including broken ones.
	Projects() []Project
	// Workflows lists the workflows a project can see: its own, yours and
	// the built-ins, the first of each name winning.
	Workflows(project string) ([]WorkflowInfo, error)
	// Snapshot loads a workflow for a run on project, checks inputs and
	// start-form vars, and returns what the run is frozen with. Problems
	// with the workflow, the inputs or the vars are returned as Problems.
	Snapshot(project, workflow string, inputs, vars map[string]any) (RunSnapshot, error)
	// RouteChild loads a route step's child workflow for a run that's
	// waiting, from the versions accepted now: by id when given, so a rename keeps it, else by name.
	// Its inputs are checked like Snapshot's; it needs no workspace.
	RouteChild(project, id, name string, inputs map[string]any) (RunSnapshot, error)
	// Changes lists a project's workflows, shared steps, agents and
	// shared prompts that differ from the versions you accepted.
	Changes(project string) ([]Change, error)
	// Accept accepts the current version of one of them. hash is the
	// version you looked at; if the file changed since, nothing is
	// accepted.
	Accept(project, kind, name, hash string) error
	// ChangeDiff returns one of Changes as a unified diff, from the
	// accepted version to the current one; ErrNoChange if it has none.
	ChangeDiff(project, kind, name string) (string, error)

	// Agents lists the agents a project can use, each from the first
	// place that has it (the project's, yours, the built-ins), with the
	// workflows that use it.
	Agents(project string) ([]AgentInfo, error)
	// SaveAgent creates or edits an agent in the project's folder or
	// yours. It's validated before it's written, and
	// accepted, since you made the edit. Editing needs the hash of the
	// version you started from: ErrChanged if the file changed since;
	// creating one that exists is ErrExists.
	SaveAgent(project string, edit AgentEdit) (AgentInfo, error)
	// DeleteAgent deletes an agent's file at the version you looked at
	DeleteAgent(project string, origin Origin, name, hash string) error

	// Workflow opens a workflow's folder for editing: the first place
	// that has it (the project's, yours, the built-ins), checked as the
	// files are now. ErrNotFound if no place has it.
	Workflow(project, name string) (WorkflowDoc, error)
	// CheckWorkflow checks a draft of a workflow's folder as if it were
	// saved in edit.Origin (empty: where it is now, or the project's
	// folder for a new one), writing nothing: its problems, and the
	// workflow as far as it parses, for the editor's diagram.
	CheckWorkflow(project, name string, edit WorkflowEdit) (WorkflowCheck, error)
	// SaveWorkflow writes a workflow's folder in the project's folder or
	// yours: the files given, and text files left out are removed. It's
	// checked first (errors are returned as Problems) and accepted, since
	// you made the edit. Editing needs the hash of the version you
	// started from: ErrChanged if the folder changed since; creating one
	// that exists is ErrExists.
	SaveWorkflow(project, name string, edit WorkflowEdit) (WorkflowDoc, error)
	// DeleteWorkflow deletes a workflow's folder at the version you looked
	// at. An *InUseError says which workflows use it.
	DeleteWorkflow(project string, origin Origin, name, hash string) error
	// CheckWorkflowChanges checks a change set as if it were applied: the
	// workflows it writes, and every workflow that uses one it writes or
	// deletes. Workflows are root's and its children, as far as they
	// parse, for the diagram. Nothing is written.
	CheckWorkflowChanges(project, root string, changes []WorkflowChange) (WorkflowCheck, error)
	// ApplyWorkflowChanges checks a change set, then writes it all or
	// nothing: ErrChanged if a folder changed since its Hash, Problems if
	// it has errors, an *InUseError if a deleted workflow is still used.
	// It returns what each folder held before, to undo it.
	ApplyWorkflowChanges(project string, changes []WorkflowChange) ([]AppliedChange, error)
	// Import previews or copies an accepted definition and its dependencies
	// into the project. A stale source or overwrite hash returns ErrChanged.
	Import(project string, req ImportRequest, preview bool) (ImportPreview, error)
	// RenameWorkflow gives a workflow another name, keeping its id, at the
	// version hash: its folder moves, and the workflows that use it are
	// changed to use the new name, all or nothing.
	RenameWorkflow(project, name, to, hash string) (WorkflowDoc, error)
}

// WorkflowChange is one workflow folder of a change set: written with
// Files, or deleted. With Agent set it's an agent file instead: Files holds
// its one file (the whole agent file, front matter and instructions), and
// it can be written but not deleted.
type WorkflowChange struct {
	Name string `json:"name"`
	// Agent says the change is the agent file agents/<Name>.md.
	Agent bool `json:"agent,omitempty"`
	// Edit is an agent's fields, instead of Files: they're written as its
	// file, keeping the permissions it has. It makes the change an agent's.
	Edit *AgentEdit `json:"edit,omitempty"`
	// Restore says the change puts back what an applied change set
	// replaced (Undo). A set of only these is written even if what it puts
	// back has errors, as it did before.
	Restore bool `json:"restore,omitempty"`
	// Origin is where it's saved: OriginProject or OriginShared.
	Origin Origin         `json:"origin"`
	Files  []WorkflowFile `json:"files,omitempty"`
	Delete bool           `json:"delete,omitempty"`
	// Hash is the folder's version where it's saved, when the change was
	// made; empty for a folder that wasn't there.
	Hash string `json:"hash,omitempty"`
}

// AppliedChange is a folder a change set wrote or deleted: its version
// now (empty when deleted), and what it held before (Existed false when
// it wasn't there), which is what undoing it writes back.
type AppliedChange struct {
	Name    string         `json:"name"`
	Agent   bool           `json:"agent,omitempty"`
	Origin  Origin         `json:"origin"`
	Hash    string         `json:"hash,omitempty"`
	Existed bool           `json:"existed"`
	Before  []WorkflowFile `json:"before,omitempty"`
}

// Undo is the change set that puts back what an applied one changed,
// starting from the versions it left.
func Undo(applied []AppliedChange) []WorkflowChange {
	out := make([]WorkflowChange, 0, len(applied))
	for _, a := range applied {
		c := WorkflowChange{Name: a.Name, Agent: a.Agent, Origin: a.Origin, Hash: a.Hash, Restore: true}
		if a.Existed {
			c.Files = a.Before
		} else {
			c.Delete = true
		}
		out = append(out, c)
	}
	return out
}

// WorkflowFile is one text file of a workflow's folder, such as
// workflow.yaml or prompts/implement.md.
type WorkflowFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// WorkflowCheck is what checking a workflow finds.
type WorkflowCheck struct {
	// Workflows are the workflow and the child workflows it uses, as far
	// as they parse: a step with an error may be missing, and a file that
	// doesn't parse leaves its workflow out.
	Workflows map[string]*Workflow `json:"workflows"`
	Problems  Problems             `json:"problems,omitempty"`
}

// WorkflowDoc is a workflow's folder as the editor opens it.
type WorkflowDoc struct {
	Name string `json:"name"`
	// ID is its identity, which renaming it doesn't change (Workflow.ID).
	ID     string `json:"id,omitempty"`
	Source Source `json:"source"`
	// Hash is the folder's version: pass it back to save or delete it.
	Hash string `json:"hash"`
	// Files are its text files, workflow.yaml first.
	Files []WorkflowFile `json:"files"`
	// Other are files that aren't text, which saving keeps.
	Other []string `json:"other,omitempty"`
	// Overrides is the workflow of the same name this one hides, such as
	// a built-in, or nil.
	Overrides *Source `json:"overrides,omitempty"`
	// UsedBy are the workflows whose steps use it.
	UsedBy []string `json:"used_by"`
	WorkflowCheck
}

// WorkflowEdit is a workflow's folder as you save it.
type WorkflowEdit struct {
	// Origin is where it's saved: OriginProject or OriginShared.
	Origin Origin         `json:"origin"`
	Files  []WorkflowFile `json:"files"`
	// Hash is the version you edited, or empty to create a new workflow.
	Hash string `json:"hash,omitempty"`
}

// AgentInfo is an agent as the agents page shows it.
type AgentInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Runtime is the one its file names, or empty for the project's
	// default.
	Runtime string `json:"runtime,omitempty"`
	// RunsOn is the runtime it runs on in this project: an override in
	// the settings, else its file's, else the settings' default runtime.
	RunsOn      string         `json:"runs_on"`
	Model       string         `json:"model,omitempty"`
	Permissions map[string]any `json:"permissions,omitempty"`
	// DisableTools are the tools its file turns off (Agent.DisableTools).
	DisableTools []string `json:"disable_tools,omitempty"`
	// DisableExternalMCPs is Agent.DisableExternalMCPs.
	DisableExternalMCPs bool   `json:"disable_external_mcps,omitempty"`
	Instructions        string `json:"instructions"`
	MaxRunning          int    `json:"max_running,omitempty"`
	Source              Source `json:"source"`
	// Hash is the file's content hash: pass it back to edit or delete
	// this version.
	Hash string `json:"hash"`
	// Overrides is the agent of the same name this one hides, such as a
	// built-in, or nil.
	Overrides *Source `json:"overrides,omitempty"`
	// UsedBy are the workflows whose steps run it.
	UsedBy   []string `json:"used_by"`
	Problems Problems `json:"problems,omitempty"`
}

// AgentEdit is an agent as you save it. Its permissions, whose format
// comes with policy, are kept as the file has them.
type AgentEdit struct {
	// Origin is where it's saved: OriginProject or OriginShared.
	Origin      Origin `json:"origin"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Runtime is empty for the project's default.
	Runtime      string `json:"runtime,omitempty"`
	Model        string `json:"model,omitempty"`
	Instructions string `json:"instructions"`
	// MaxRunning limits how many of it may run at once; 0 for no limit of
	// its own.
	MaxRunning int `json:"max_running,omitempty"`
	// DisableTools are the tools it turns off (Agent.DisableTools); empty
	// for none.
	DisableTools []string `json:"disable_tools,omitempty"`
	// DisableExternalMCPs is Agent.DisableExternalMCPs.
	DisableExternalMCPs bool `json:"disable_external_mcps,omitempty"`
	// Hash is the version you edited, or empty to create a new agent.
	Hash string `json:"hash,omitempty"`
}

// ProjectSettings is a project's own settings file
// (~/.minimill/projects/<project>.yaml) and what applies to the project.
type ProjectSettings struct {
	StrictUnavailable string `json:"strict_unavailable,omitempty"`
	Project           string `json:"project"`
	File              string `json:"file"`
	// Hash is the file's version, to pass back when saving; empty while
	// there's no file.
	Hash string `json:"hash,omitempty"`
	// Settings are the file's own, as JSON values; empty without a file.
	Settings map[string]any `json:"settings"`
	// YAML is the file as written, comments and all.
	YAML string `json:"yaml"`
	// Effective are the layered settings for the project: built-in
	// defaults, your settings, folder configs, then this file. Missing
	// while a file has problems.
	Effective *Settings `json:"effective,omitempty"`
	// Problems are those of every file that applies.
	Problems Problems `json:"problems,omitempty"`
	// Detected are commands the checkout's own files suggest (a Makefile's
	// test target, package.json's test script...) that no settings set yet.
	Detected map[string]string `json:"detected,omitempty"`
	// CheckoutGit is the identity git gives in the project's checkout (its
	// includeIf rules applied): what commits use when the settings set
	// none. Filled in by the API; empty values when git has none.
	CheckoutGit *Git `json:"checkout_git,omitempty"`
}

// ErrExists: creating something that's already there.
var ErrExists = errors.New("already exists")

// ErrInUse: removing something others still use.
var ErrInUse = errors.New("in use")

// ErrNotFound: no such project.
var ErrNotFound = errors.New("not found")

// InUseError: deleting an agent or workflow that workflows still use, with
// no other copy of it left for them.
type InUseError struct {
	Kind      string // agent or workflow
	Name      string
	Workflows []string
}

func (e *InUseError) Error() string {
	return fmt.Sprintf("%s %s is used by %s: change them first", e.Kind, e.Name, strings.Join(e.Workflows, ", "))
}

// ErrNoChange: a file has no change waiting to be accepted.
var ErrNoChange = errors.New("no change waiting to be accepted")

// ErrChanged: the file changed again since the version you looked at, so
// it isn't accepted; look again.
var ErrChanged = errors.New("changed since you looked")

// DefaultRuntime is the runtime agents use when neither their file nor
// any settings name one.
const DefaultRuntime = "claude-code"

// DefaultKeepRunDays is how many days after a run ended its data is kept,
// when the project's settings say nothing else.
const DefaultKeepRunDays = 28

// DefaultAgentLimit is how many agents run at once when your settings
// don't set limits.agents: low, and you raise it.
const DefaultAgentLimit = 2

// Settings are the layered settings for one folder.
type Settings struct {
	Path RepoPath `json:"path"`
	// Sources are the config files that were applied, outermost first.
	Sources []string `json:"sources,omitempty"`
	// Runtime is the runtime for agents whose file names none: the
	// innermost runtime setting, or DefaultRuntime.
	Runtime string `json:"runtime"`
	// Connectors are keyed by connector name.
	Connectors map[string]Connector `json:"connectors,omitempty"`
	// Interfaces name the connector that serves an interface, by
	// interface name, when several configured ones implement it
	Interfaces map[string]string `json:"interfaces,omitempty"`
	Git        Git               `json:"git"`
	Env        Env               `json:"env"`
	// Agents holds overrides of agent definitions, by agent name.
	Agents map[string]AgentOverride `json:"agents,omitempty"`
	// Workflows holds settings for workflows, by workflow name.
	Workflows map[string]WorkflowSettings `json:"workflows,omitempty"`
	Repo      Repo                        `json:"repo"`
	// BaseFromTicket is the project's rule for finding a run's base
	// branch in a ticket field; nil if it has none.
	BaseFromTicket *BaseRule `json:"base_from_ticket,omitempty"`
	// Strict turns strict mode on for the project's runs
	// starts and keeps it in its snapshot. In a RunSnapshot it is the
	// run's own mode: false if the workflow that starts the run is in
	// StrictOff.
	Strict bool `json:"strict,omitempty"`
	// StrictOff lists the ids (wf_…) of workflows that run without strict
	// mode in a strict project. It's kept by id, outside workflow.yaml,
	// which an agent can edit.
	StrictOff []string `json:"strict_off,omitempty"`
	// KeepRunDays is how many days after a run ended its data is kept,
	// from the project's keep_run_data: DefaultKeepRunDays if unset. It
	// is 0 when KeepRunForever is set.
	KeepRunDays int `json:"keep_run_days"`
	// KeepRunForever says the project's run data is never deleted
	// (keep_run_data: forever).
	KeepRunForever bool `json:"keep_run_forever,omitempty"`
	// Runtimes holds settings for agent runtimes, by runtime name.
	Runtimes map[string]RuntimeSettings `json:"runtimes,omitempty"`
	// AgentLimits are every limits.agents that applies, outermost first,
	// each with the folder that sets it (base.Everywhere for your
	// settings): a run's agents count against all of them. The first is
	// your settings' limit, or DefaultAgentLimit if they set none.
	AgentLimits []AgentLimit `json:"agent_limits,omitempty"`
}

// AgentLimit is how many agents may run at once beneath a folder.
type AgentLimit struct {
	Scope base.Scope `json:"scope"`
	Max   int        `json:"max"`
}

// AgentOverride changes an agent's runtime, model or permissions for the
// repos beneath a folder config, never its instructions.
type AgentOverride struct {
	Runtime     string         `json:"runtime,omitempty"`
	Model       string         `json:"model,omitempty"`
	Permissions map[string]any `json:"permissions,omitempty"`
}

// RuntimeSettings are one runtime's settings.
type RuntimeSettings struct {
	// Login is the runtime's model login, or nil. Only strict mode uses
	// it, through the credential proxy; otherwise agents use their own.
	Login *RuntimeLogin `json:"login,omitempty"`
}

// RuntimeLogin is a runtime's model login as a config declares it: a
// reference, never a value. It is replaced as a whole by an inner config.
type RuntimeLogin struct {
	// Kind is "oauth_token" (from `claude setup-token`) or "api_key".
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
	// Scope is the innermost folder config that declares it: the folder
	// the reference resolves for.
	Scope base.Scope `json:"scope"`
}

// WorkflowSettings tune a workflow for the repos beneath a folder config.
type WorkflowSettings struct {
	// Vars override the workflow's var defaults.
	Vars map[string]any `json:"vars,omitempty"`
}

// Connector is one connector's layered settings.
type Connector struct {
	Name string `json:"name"`
	// Scope is the innermost folder config that configures this connector.
	// It identifies the connector's process and the folder its credential
	// resolves for.
	Scope  base.Scope      `json:"scope"`
	Config json.RawMessage `json:"config,omitempty"`
	// Credential is nil when no config declares one. It is replaced as a
	// whole by an inner config, never merged field by field.
	Credential *Credential `json:"credential,omitempty"`
	// PollEvery is how often the connector is polled for triggers' events
	// (poll_every); zero means the default, once a minute. It's never
	// below MinPollEvery.
	PollEvery time.Duration `json:"poll_every,omitempty"`
}

// MinPollEvery is the shortest poll_every: a shorter one is raised to it.
const MinPollEvery = 30 * time.Second

// Credential is a credential as a config declares it: a reference, never a
// value.
type Credential struct {
	Kind     string `json:"kind"` // "token" or "basic"
	Username string `json:"username,omitempty"`
	Ref      string `json:"ref"`
}

// Git configures the identity of the commits Minimill makes. Empty fields
// mean "use the checkout's git config".
type Git struct {
	UserName  string `json:"user_name,omitempty"`
	UserEmail string `json:"user_email,omitempty"`
}

// Env says what agents may see of your environment.
type Env struct {
	Pass []string `json:"pass,omitempty"`
}

// Repo holds settings for one repo.
type Repo struct {
	// Base is the branch new work starts from. Empty means the remote's
	// default branch.
	Base     string            `json:"base,omitempty"`
	Commands map[string]string `json:"commands,omitempty"`
	Setup    string            `json:"setup,omitempty"`
}

// BaseRule is where a project's tickets name their base branch
// ticket field, and an optional branch template with $1, $2… for its
// groups.
type BaseRule struct {
	Field  string `json:"field"`
	Regex  string `json:"regex"`
	Branch string `json:"branch,omitempty"`
}

// Project is a repo Minimill works on, by its checkout.
type Project struct {
	// ID is stable: renames don't change it, and the project's own files
	// (~/.minimill/projects/<id>/) are named after it.
	ID   string   `json:"id"`
	Name string   `json:"name"`
	Path RepoPath `json:"path"`
	// Broken says why the project can't be used (its folder is gone or
	// isn't a git checkout), or is empty. A broken project is shown, never
	// dropped.
	Broken string   `json:"broken,omitempty"`
	Source Position `json:"source"`
}

// Trigger ties an event to a workflow and a project.
type Trigger struct {
	// ID is stable: the router keys its decisions and run ids on it. A
	// trigger without an id in the file gets one derived from its project,
	// workflow and event.
	ID string `json:"id"`
	// Enabled is false for a trigger that's kept without reacting.
	Enabled bool `json:"enabled"`
	// Workflow is the workflow's name, found from its id when the file
	// names it by id, so a rename doesn't break the trigger.
	Workflow string `json:"workflow"`
	// WorkflowID is the workflow's id, or empty while it has none (it
	// isn't saved by Minimill yet) or can't be found.
	WorkflowID string `json:"workflow_id,omitempty"`
	// Project is the project's id; the file may name it by name, or by
	// an unknown name or id (then Broken says so, and Project is as written).
	Project string `json:"project"`
	// ProjectName is the project's name, or empty if it's unknown.
	ProjectName string `json:"project_name,omitempty"`
	// Repo is the project's checkout, or empty if the project is unknown.
	Repo     RepoPath          `json:"repo,omitempty"`
	On       TriggerOn         `json:"on"`
	WorkItem WorkItemRule      `json:"work_item"`
	Inputs   map[string]string `json:"inputs,omitempty"`
	// Repeat is "never" (the default), "after_failure" or "always".
	Repeat string `json:"repeat,omitempty"`
	// When is a condition on the work item, checked before starting.
	When string `json:"when,omitempty"`
	// Source is where the trigger is defined.
	Source Position `json:"source"`
	// Broken says why the trigger can't run (its project is unknown or
	// broken), or is empty.
	Broken string `json:"broken,omitempty"`
}

// TriggerOn is the event a trigger reacts to.
type TriggerOn struct {
	Event string `json:"event"`
	// With are the parameters of the query that reports the event, such
	// as {jql: "project = ACME"}, checked against its input schema.
	With map[string]any `json:"with,omitempty"`
	If   string         `json:"if,omitempty"`
}

// WorkItemRule says how an event finds its work item.
type WorkItemRule struct {
	// Key is a template for the work item's key, such as
	// "{{ event.payload.key }}". Empty is the ticket's key, or the event's
	// id for an event about no ticket.
	Key string `json:"key,omitempty"`
	// Create allows creating the work item when none matches.
	Create bool `json:"create,omitempty"`
	// Match is how to find an existing item: "key" (the default) or
	// "links".
	Match string `json:"match,omitempty"`
}

// Position is a place in a file.
type Position struct {
	File   string
	Line   int
	Column int
}

func (p Position) String() string {
	switch {
	case p.Line == 0:
		return p.File
	case p.Column == 0:
		return fmt.Sprintf("%s:%d", p.File, p.Line)
	}
	return fmt.Sprintf("%s:%d:%d", p.File, p.Line, p.Column)
}

// Problem is something wrong in a config file.
type Problem struct {
	Position
	// Field is the path of the offending value, such as
	// "connectors.jira.credential.kind", or empty.
	Field   string
	Message string
	// Warning marks a problem that doesn't stop the file from being used,
	// such as a branch with no case for some outcomes.
	Warning bool
}

func (p Problem) String() string {
	msg := p.Message
	if p.Warning {
		msg = "warning: " + msg
	}
	if p.Field != "" {
		msg = p.Field + ": " + msg
	}
	if p.File == "" {
		return msg
	}
	return fmt.Sprintf("%s: %s", p.Position, msg)
}

// Errors returns the problems that aren't warnings.
func (ps Problems) Errors() Problems {
	var out Problems
	for _, p := range ps {
		if !p.Warning {
			out = append(out, p)
		}
	}
	return out
}

// Problems is the error for a config that doesn't validate.
type Problems []Problem

func (ps Problems) Error() string {
	lines := make([]string, len(ps))
	for i, p := range ps {
		lines[i] = p.String()
	}
	return strings.Join(lines, "\n")
}
