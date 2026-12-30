package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/sandbox"
	"github.com/Yud/minimill/internal/contracts/store"
	"github.com/Yud/minimill/internal/contracts/workspace"
	"github.com/Yud/minimill/internal/lib/expr"
)

// The run workflow. Its code reruns after a crash; everything it decides
// depends only on results DBOS checkpointed, so a rerun takes the same
// path. Work and writes happen only inside DBOS steps.

// runState is one execution of a run's workflow.
type runState struct {
	c    *Core
	ctx  dbos.Context
	run  store.RunID
	snap configc.RunSnapshot
	// ws is the run's workspace once prepared is set: read it through
	// workspace(). It is prepared just before the first step that needs
	// it.
	ws       workspace.Workspace
	prepared bool
	// head is the workspace's commit: where the next step starts. Steps
	// that change files move it when they succeed; a rerun of the
	// workflow rebuilds it from the checkpointed results.
	head string
	// runData and repoData are the run-wide template names.
	runData, repoData map[string]any
	// root is the root workflow's frame, whose data the workspace's base
	// is evaluated in.
	root *frame
}

// frame is one workflow being walked: the run's root, or a child.
type frame struct {
	wf     *configc.Workflow
	parent store.StepID
	round  int
	// path names DBOS steps: "tests[2]/fix".
	path   string
	inputs map[string]any
	steps  map[string]any // id → {output, status, outcome, skipped, rounds}
	// inRepeat is true inside a repeated child workflow, at any depth:
	// Skip step then stops the nearest repeat instead of only the step.
	inRepeat bool
	// lib holds the workflows, vars and agents this frame's steps call:
	// nil for the run's own snapshot, or a route step's child loaded when
	// its event arrived.
	lib *configc.RunSnapshot
}

// lib is what a frame's steps call: see frame.lib.
func (r *runState) lib(f *frame) *configc.RunSnapshot {
	if f.lib != nil {
		return f.lib
	}
	return &r.snap
}

// The ways a walk stops early.
type (
	// ended: an end step, or an end: on a step, ended the workflow.
	ended struct{ outcome string }
	// stepFailed: a step failed for good, which fails the run.
	stepFailed struct {
		step store.StepID
		msg  string
		// why says in a few words why it failed, when that's known:
		// "GitHub rejected the credentials". msg is the raw error.
		why string
	}
	// aborted: you chose Abort.
	aborted struct{ step store.StepID }
)

func (e *ended) Error() string      { return "ended: " + e.outcome }
func (e *stepFailed) Error() string { return e.msg }
func (e *aborted) Error() string    { return "aborted by you" }

func (c *Core) runWorkflow(ctx dbos.Context, run string) (string, error) {
	ctx, cancel := dbos.WithCancel(ctx)
	defer c.setExecuting(run, cancel)()
	r := &runState{c: c, ctx: ctx, run: store.RunID(run)}
	err := r.runAll()
	if err != nil {
		r.engineFailed(err)
	}
	return "", err
}

// engineFailed ends a run whose workflow stopped on an error of its own,
// not a step's. The engine won't run it again, so without this it would
// look as if it's still going. It isn't a DBOS step: the engine may be
// what failed, as when a replay doesn't match the recorded steps.
func (r *runState) engineFailed(cause error) {
	if r.ctx.Err() != nil || errors.Is(cause, dbos.ErrConflictingWorkflowID) {
		return // Minimill is stopping, the run was cancelled, or another execution has it
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), 10*time.Second)
	defer cancel()
	end := store.RunEnd{Status: store.RunFailed, Error: cause.Error(), Why: "Minimill couldn't continue it"}
	// The step it was in, so you can retry from there.
	if rows, err := r.c.o.Store.ReadModel().Steps(ctx, r.run); err == nil {
		for _, s := range rows {
			if s.Parent == 0 && s.EndedAt.IsZero() && s.Status != store.StepSuperseded {
				end.FailedStep = s.ID
			}
		}
	}
	err := r.c.o.Store.Tx(ctx, func(q store.Querier) error { return r.c.o.Store.EndRun(ctx, q, r.run, end, time.Now()) })
	if err != nil && !errors.Is(err, store.ErrRunEnded) {
		r.c.o.Logger.Error("recording that a run failed", "run", string(r.run), "cause", cause, "err", err)
	}
}

// wallNow is the time to save in a step and compare later. A live
// time.Now() also has a monotonic reading, which comparisons use and saving
// drops. A replay could then decide differently from the live run.
func wallNow() time.Time { return time.Now().Round(0) }

// runAll walks the run's workflow and records how it ended.
func (r *runState) runAll() error {
	c, run := r.c, string(r.run)
	if _, err := r.tx("start", func(cx context.Context, q store.Querier) (int64, error) {
		return 0, c.o.Store.StartRun(cx, q, r.run, time.Now())
	}); err != nil {
		return err
	}
	def, err := dbos.RunAsStep(r.ctx, func(cx context.Context) (string, error) {
		d, err := c.o.Store.ReadModel().Definition(cx, r.run)
		return string(d.Definition), err
	}, dbos.WithStepName("definition"))
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(def), &r.snap); err != nil {
		return fmt.Errorf("run %s: definition: %w", run, err)
	}
	root := r.snap.Workflows[r.snap.Workflow]
	if r.snap.Settings.Strict && !c.o.SandboxAvailable {
		return r.finish(&stepFailed{msg: sandbox.ErrUnavailable.Error(), why: "Strict mode requires a sandbox"}, root)
	}
	r.runData = map[string]any{"id": string(r.run), "workflow": r.snap.Workflow}
	r.setRepoData()
	r.root = &frame{wf: root, inputs: r.snap.Inputs, steps: map[string]any{}}
	return r.finish(r.walk(r.root), root)
}

// finish ends the run from how the walk stopped.
func (r *runState) finish(walkErr error, root *configc.Workflow) error {
	end := store.RunEnd{Status: store.RunSucceeded}
	var e *ended
	var sf *stepFailed
	var ab *aborted
	switch {
	case walkErr == nil:
	case errors.As(walkErr, &e):
		end.Outcome = e.outcome
		if root.Outcomes[e.outcome] == "failed" {
			end.Status, end.Error, end.Why = store.RunFailed, e.outcome, "ended with "+e.outcome
		}
	case errors.As(walkErr, &sf):
		end.Status, end.FailedStep, end.Error, end.Why = store.RunFailed, sf.step, sf.msg, sf.why
	case errors.As(walkErr, &ab):
		end.Status, end.FailedStep, end.Error = store.RunAborted, ab.step, "aborted by you"
	default:
		return walkErr // a run cancelled, or an engine error: see engineFailed
	}
	_, err := r.tx("end", func(cx context.Context, q store.Querier) (int64, error) {
		return 0, r.c.o.Store.EndRun(cx, q, r.run, end, time.Now())
	})
	return err
}

// tx runs fn as a DBOS transaction step in the shared database.
func (r *runState) tx(name string, fn func(context.Context, store.Querier) (int64, error)) (int64, error) {
	return dbos.RunAsTransaction(r.ctx, r.c.ds, func(cx context.Context, t dbos.Tx) (int64, error) {
		return fn(cx, dbosQuerier{t})
	}, dbos.WithStepName(name))
}

// --- preparation ---------------------------

// prepare prepares the run's workspace just before the first step that
// needs it, as a prepare step in that
// step's workflow (frame f), so the timeline shows it where it happened. It runs between
// steps, never inside another step's work, so a replay prepares at the
// same point.
func (r *runState) prepare(f *frame, parent store.StepID, round int) error {
	ref := store.StepRef{Parent: parent, Round: round, Workflow: f.wf.Name, StepID: "prepare", Kind: "prepare"}
	root := r.snap.Workflows[r.snap.Workflow]
	out, err := r.attempts(ref, f.path+"prepare", policyFor("prepare", nil), nil, func(cx context.Context, step store.StepID, attempt int) doResult {
		base, rule, err := r.base(root)
		if err != nil {
			return failure(fmt.Errorf("workspace: base: %w", err), false)
		}
		spec := workspace.Spec{
			Run: string(r.run), Project: string(r.snap.Project.Path), Source: root.Workspace, Base: base,
			UserName: r.snap.Settings.Git.UserName, UserEmail: r.snap.Settings.Git.UserEmail,
		}
		if root.Workspace == workspaceWorkItem {
			branch, err := r.c.workItemBranch(cx, r.run)
			if err != nil {
				return failure(fmt.Errorf("workspace: %w", err), false)
			}
			spec.Branch = branch
		}
		var note string
		if root.Workspace != workspaceWorkItem {
			spec.NewBranch, note = r.branchName(root)
		}
		ws, err := r.c.o.Workspaces.Ensure(cx, spec)
		if err != nil {
			noBase := errors.Is(err, workspace.ErrNoBase)
			exists := errors.Is(err, workspace.ErrBranchExists)
			switch {
			case noBase && rule != nil:
				// The ticket asked for this branch: say where it came from,
				// and don't fall back to the repo's base.
				err = fmt.Errorf("%s's %s %q gives %q, which isn't a branch on the remote", cmp.Or(rule.Ticket, "the ticket"), rule.Field, rule.Matched, rule.Branch)
			case exists:
				err = fmt.Errorf("branch %q already exists on the remote: delete it to run this ticket again", spec.NewBranch)
			}
			return failure(fmt.Errorf("workspace: %w", err), !noBase && !exists)
		}
		if err := r.runSetup(cx, step, attempt, "setup.log", ws); err != nil {
			return failure(err, false)
		}
		return success(prepared{Workspace: ws, BranchNote: note})
	})
	if err != nil {
		var sf *stepFailed
		if errors.As(err, &sf) {
			sf.msg = "preparation failed: " + sf.msg
		}
		return err
	}
	if err := json.Unmarshal(out, &r.ws); err != nil {
		return err
	}
	r.head = r.ws.Head
	r.prepared = true
	r.setRepoData()
	return nil
}

// runSetup runs the repo's setup hook in a workspace, logging to a file of
// the step's attempt. It does nothing without a hook.
func (r *runState) runSetup(cx context.Context, step store.StepID, attempt int, log string, ws workspace.Workspace) error {
	setup := r.snap.Settings.Repo.Setup
	if setup == "" {
		return nil
	}
	w, closeLog := r.artifact(step, attempt, log)
	res, err := r.c.o.Workspaces.Exec(cx, ws, workspace.Command{Script: setup, Timeout: 15 * time.Minute, Log: w, Strict: r.snap.Settings.Strict, Project: r.snap.Project.ID})
	closeLog()
	if err != nil {
		return fmt.Errorf("setup hook: %w", err)
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("setup hook exited with %d: %s%s", res.ExitCode, lastLine(res.Tail), blocked(res))
	}
	return nil
}

// base evaluates the root workflow's workspace base, in the root
// workflow's data, with repo.base the repo's setting. Empty means the repo's base: its setting, else the
// remote's default branch. It runs inside the prepare step, so the branch
// is recorded with the workspace and a replay uses the same one. rule is
// what the project's base branch rule found, when the branch is the one
// it gave.
func (r *runState) base(root *configc.Workflow) (branch string, rule *expr.BaseMatch, err error) {
	if root.WorkspaceBase == "" {
		return r.snap.Settings.Repo.Base, nil, nil
	}
	repo := maps.Clone(r.repoData)
	repo["base"] = r.snap.Settings.Repo.Base
	var found []expr.BaseMatch
	fromTicket := expr.BaseFromTicket(r.baseRule(), func(m expr.BaseMatch) { found = append(found, m) })
	v, err := renderValue(root.WorkspaceBase, with(r.data(r.root), map[string]any{"repo": repo, "base_from_ticket": fromTicket}))
	if err != nil {
		return "", nil, err
	}
	switch v := v.(type) {
	case nil:
		return r.snap.Settings.Repo.Base, nil, nil
	case string:
		if v = strings.TrimSpace(v); v != "" {
			for i := len(found) - 1; i >= 0; i-- {
				if found[i].Branch == v {
					return v, &found[i], nil
				}
			}
			return v, nil, nil
		}
		return r.snap.Settings.Repo.Base, nil, nil
	}
	return "", nil, fmt.Errorf("is %v, not a branch name", v)
}

// prepared is the prepare step's output: the workspace, and why its branch
// has the default name when the workflow named it otherwise.
type prepared struct {
	workspace.Workspace
	BranchNote string `json:"branch_note,omitempty"`
}

// branchName evaluates the root workflow's workspace branch, in the root
// workflow's data. Empty means
// the default, minimill/<run id>; note then says why, when the workflow
// named one. It runs inside the prepare step, so the name is recorded with
// the workspace and a replay uses the same one.
func (r *runState) branchName(root *configc.Workflow) (name, note string) {
	if root.WorkspaceBranch == "" {
		return "", ""
	}
	repo := maps.Clone(r.repoData)
	repo["base"] = r.snap.Settings.Repo.Base
	v, err := renderValue(root.WorkspaceBranch, with(r.data(r.root), map[string]any{"repo": repo}))
	if err != nil {
		return "", fmt.Sprintf("workspace.branch: %v; using the default name", err)
	}
	s, ok := v.(string)
	if !ok && v != nil {
		return "", fmt.Sprintf("workspace.branch is %v, not a branch name; using the default name", v)
	}
	if s = strings.TrimSpace(s); s == "" {
		return "", "workspace.branch is empty; using the default name"
	}
	if err := expr.CheckBranchName(s); err != nil {
		return "", fmt.Sprintf("workspace.branch %q isn't a valid branch name: %v; using the default name", s, err)
	}
	return s, ""
}

// baseRule is the project's base branch rule, or nil.
func (r *runState) baseRule() *expr.BaseRule {
	if rule := r.snap.Settings.BaseFromTicket; rule != nil {
		return (*expr.BaseRule)(rule)
	}
	return nil
}

// setRepoData sets the repo template names: before preparation, only those
// the project's settings give; after, the workspace's too.
func (r *runState) setRepoData() {
	r.repoData = map[string]any{
		"name":     r.snap.Project.Name,
		"checkout": string(r.snap.Project.Path), // your own checkout, not the run's clone
		"commands": toAnyMap(r.snap.Settings.Repo.Commands),
	}
	if r.prepared {
		r.repoData["path"], r.repoData["base"], r.repoData["branch"] = r.ws.Path, r.ws.Base, r.ws.Branch
		r.repoData["remote"], r.repoData["slug"] = r.ws.Remote, repoSlug(r.ws.Remote)
	}
}

// workspace is the run's workspace, for step's work. Every use goes through
// it: a step that reads the workspace before it's prepared is a bug in
// what NeedsWorkspace says, so tests fail loudly, naming the step.
func (r *runState) workspace(step string) workspace.Workspace {
	if !r.prepared {
		msg := fmt.Sprintf("run %s: step %s uses the workspace before it's prepared: its kind's NeedsWorkspace must say yes", r.run, step)
		if testing.Testing() {
			panic(msg)
		}
		r.c.o.Logger.Error(msg)
	}
	return r.ws
}

// --- walking ----------------------------------------------------------------

// walk runs a workflow's steps in order.
func (r *runState) walk(f *frame) error {
	for i := range f.wf.Steps {
		s := &f.wf.Steps[i]
		res, err := r.step(f, s, f.parent, f.round)
		var su *skipUp
		if errors.As(err, &su) && !f.inRepeat {
			res, err = su.res, nil // no repeat around it: only this step is skipped
		}
		if err != nil {
			return err
		}
		f.steps[s.ID] = res
		if err := r.afterStep(f, s, res, ""); err != nil {
			return err
		}
		if s.End != "" && s.Kind != configc.KindEnd {
			return &ended{outcome: s.End}
		}
	}
	return nil
}

// data is the template data for a step in a frame.
func (r *runState) data(f *frame) map[string]any {
	return map[string]any{
		"inputs": f.inputs,
		"vars":   r.lib(f).Vars[f.wf.Name],
		"steps":  f.steps,
		"run":    r.runData,
		"repo":   r.repoData,
		// base_from_ticket(ticket) applies the project's base branch rule.
		"base_from_ticket": expr.BaseFromTicket(r.baseRule(), nil),
	}
}

// stepData is the data for a step's own templates: a pasted shared step
// sees its own inputs, rendered in the calling workflow.
func (r *runState) stepData(f *frame, s *configc.Step) (map[string]any, error) {
	d := r.data(f)
	if s.Shared == nil {
		return d, nil
	}
	in, err := renderValue(anyMap(s.Shared.With), d)
	if err != nil {
		return nil, fmt.Errorf("with: %w", err)
	}
	inputs := in.(map[string]any)
	for _, decl := range s.Shared.Inputs {
		if _, ok := inputs[decl.Name]; !ok && decl.HasDefault {
			inputs[decl.Name] = decl.Default
		}
	}
	return with(d, map[string]any{"inputs": inputs, "steps": map[string]any{}}), nil
}

// step runs one step and returns what later steps see of it.
func (r *runState) step(f *frame, s *configc.Step, parent store.StepID, round int) (map[string]any, error) {
	if !r.prepared && s.NeedsWorkspace() {
		if err := r.prepare(f, parent, round); err != nil {
			return nil, err
		}
	}
	ref := store.StepRef{Parent: parent, Round: round, Workflow: f.wf.Name, StepID: s.ID, Kind: s.Kind}
	name := f.path + s.ID
	switch s.Kind {
	case configc.KindShell, configc.KindAction:
		if c := r.missingCommand(s); c != "" {
			return nil, r.skipMissing(ref, name, c)
		}
		out, err := r.attempts(ref, name, policyFor(s.Kind, s.Retry), s, func(cx context.Context, step store.StepID, attempt int) doResult {
			return r.work(cx, f, s, step, attempt)
		})
		if err != nil {
			return nil, err
		}
		return result(out, store.StepSucceeded), nil
	case configc.KindAskHuman:
		return r.askHuman(f, s, ref, name)
	case configc.KindBranch:
		return r.branch(f, s, ref, name)
	case configc.KindUses:
		return r.uses(f, s, ref, name)
	case configc.KindEnd:
		if _, _, err := r.begin(ref, name+"#1", false); err != nil {
			return nil, err
		}
		return nil, &ended{outcome: s.End}
	case configc.KindAgent:
		return r.agentStep(f, s, ref, name)
	case configc.KindRoute:
		return r.route(f, s, ref, name)
	}
	return nil, fmt.Errorf("step %s: unknown kind %q", s.ID, s.Kind)
}

// failNow records a step that fails at once, without running anything.
func (r *runState) failNow(ref store.StepRef, name, msg string) error {
	step, _, err := r.begin(ref, name+"#1", false)
	if err != nil {
		return err
	}
	if _, err := r.tx(name+"#1.end", func(cx context.Context, q store.Querier) (int64, error) {
		return 0, r.c.o.Store.FailStep(cx, q, r.run, step, 1, store.Failure{Error: msg}, time.Now())
	}); err != nil {
		return err
	}
	return &stepFailed{step: step, msg: msg}
}

var repoCommand = regexp.MustCompile(`repo\.commands\.([A-Za-z_][A-Za-z0-9_]*)`)

// missingCommand is the first repo command a shell step runs that the
// project doesn't set, such as test in {{ repo.commands.test }}.
func (r *runState) missingCommand(s *configc.Step) string {
	if s.Kind != configc.KindShell {
		return ""
	}
	for _, m := range repoCommand.FindAllStringSubmatch(s.Shell.Command, -1) {
		if strings.TrimSpace(r.snap.Settings.Repo.Commands[m[1]]) == "" {
			return m[1]
		}
	}
	return ""
}

// skipMissing skips a shell step whose command the project doesn't set,
// without running anything. The skip carries up to the nearest repeat, so
// test-and-fix's rounds end as skipped and ticket-to-pr goes on, saying the
// tests didn't run, instead of passing an empty command as a pass.
func (r *runState) skipMissing(ref store.StepRef, name, command string) error {
	step, _, err := r.begin(ref, name+"#1", false)
	if err != nil {
		return err
	}
	note := fmt.Sprintf("Skipped: this project has no %s command. Add one in the project's Settings, under Commands.", command)
	out := map[string]any{"missing_command": command}
	b, _ := json.Marshal(out)
	if _, err := r.tx(name+"#1.skip", func(cx context.Context, q store.Querier) (int64, error) {
		return 0, r.c.o.Store.SkipStep(cx, q, r.run, step, 1, b, note, time.Now())
	}); err != nil {
		return err
	}
	return &skipUp{note: note, res: skippedResult(out)}
}

// begin starts an attempt: the step's row, the attempt, and (for work that
// runs code) its marker. It returns the step's id.
func (r *runState) begin(ref store.StepRef, name string, mark bool) (store.StepID, int, error) {
	ref.Head = r.head
	attempt := 1
	if i := strings.LastIndex(name, "#"); i >= 0 {
		fmt.Sscan(name[i+1:], &attempt)
	}
	id, err := r.tx(name+".begin", func(cx context.Context, q store.Querier) (int64, error) {
		now := time.Now()
		step, err := r.c.o.Store.StartStep(cx, q, r.run, ref, attempt, now)
		if err == nil && mark {
			err = r.c.o.Store.MarkStarted(cx, q, step, attempt, now)
		}
		return int64(step), err
	})
	return store.StepID(id), attempt, err
}

// succeed records a step's success with its output.
func (r *runState) succeed(name string, step store.StepID, attempt int, output json.RawMessage, commit string, usage json.RawMessage) error {
	_, err := r.tx(name+".end", func(cx context.Context, q store.Querier) (int64, error) {
		if err := r.recordCommit(cx, q, step, attempt, commit); err != nil {
			return 0, err
		}
		if err := r.c.o.Store.SucceedStep(cx, q, r.run, step, attempt, output, usage, time.Now()); err != nil {
			return 0, err
		}
		return 0, r.c.o.Store.ClearMarker(cx, q, step, attempt)
	})
	return err
}

// recordCommit records the commit an attempt ended at, if it has one.
func (r *runState) recordCommit(ctx context.Context, q store.Querier, step store.StepID, attempt int, commit string) error {
	if commit == "" {
		return nil
	}
	return r.c.o.Store.RecordCommit(ctx, q, r.run, step, attempt, commit, time.Now())
}

// --- attempts ---------------------------------------------------------------

// doResult is what a step's work returns, checkpointed by DBOS.
type doResult struct {
	Output json.RawMessage `json:"output,omitempty"`
	Error  string          `json:"error,omitempty"`
	// Why says in a few words why it failed, when that's known.
	Why       string `json:"why,omitempty"`
	Retryable bool   `json:"retryable,omitempty"`
	// RetryAfter is a wait the failure asked for, in milliseconds.
	RetryAfter int64 `json:"retry_after,omitempty"`
	// Interrupted means the attempt was cut off by a crash or shutdown
	// and is waiting for your decision in Inbox.
	Interrupted bool  `json:"interrupted,omitempty"`
	Inbox       int64 `json:"inbox,omitempty"`
	// Commit is the workspace commit the attempt ended at, for steps that
	// can change files.
	Commit string `json:"commit,omitempty"`
	// Agent is set when an agent session ended on a question.
	Agent *agentResult `json:"agent,omitempty"`
	// Wait is set when an agent session ended on wait_for.
	Wait *waitRequest `json:"wait,omitempty"`
	// Skip is set when you skipped the step while it ran.
	Skip *skipRequest `json:"skip,omitempty"`
	// Usage is what the agent runtime reported for the attempt.
	Usage json.RawMessage `json:"usage,omitempty"`
}

func success(v any) doResult {
	b, err := json.Marshal(v)
	if err != nil {
		return failure(err, false)
	}
	return doResult{Output: b}
}

func failure(err error, retryable bool) doResult {
	return doResult{Error: err.Error(), Retryable: retryable}
}

// policy is how a step retries.
type policy struct {
	attempts   int
	backoff    time.Duration
	factor     float64
	maxBackoff time.Duration
	within     time.Duration
	timeout    time.Duration
}

func policyFor(kind string, r *configc.Retry) policy {
	p := policy{attempts: 1, backoff: 10 * time.Second, factor: 2, maxBackoff: 5 * time.Minute}
	switch kind {
	case configc.KindAction, "prepare":
		p.attempts, p.timeout = 4, 2*time.Minute
	case configc.KindAgent:
		p.attempts, p.timeout = 2, 15*time.Minute
	case configc.KindShell:
		p.attempts, p.timeout = 1, 30*time.Minute
	}
	if kind == "prepare" {
		p.timeout = 30 * time.Minute // a clone and a setup hook
	}
	if r != nil {
		if r.Attempts > 0 {
			p.attempts = r.Attempts
		}
		if d, err := time.ParseDuration(r.Backoff); err == nil {
			p.backoff = d
		}
		if r.Factor >= 1 {
			p.factor = r.Factor
		}
		if d, err := time.ParseDuration(r.MaxBackoff); err == nil {
			p.maxBackoff = d
		}
		if d, err := time.ParseDuration(r.Within); err == nil {
			p.within = d
		}
	}
	return p
}

// wait is the backoff before attempt n+1.
func (p policy) wait(n int) time.Duration {
	d := time.Duration(float64(p.backoff) * math.Pow(p.factor, float64(n-1)))
	if d > p.maxBackoff || d < 0 {
		d = p.maxBackoff
	}
	return d
}

// attempts runs a step's work until it succeeds, fails for good, or runs
// out of attempts. Each attempt is three DBOS steps: begin and end are
// transactions recording it, do is the work.
func (r *runState) attempts(ref store.StepRef, name string, p policy, s *configc.Step, work func(context.Context, store.StepID, int) doResult) (json.RawMessage, error) {
	p = withTimeout(p, s)
	return r.attemptLoop(ref, name, p, func(an string, step store.StepID, attempt int) (doResult, error) {
		return dbos.RunAsStep(r.ctx, func(cx context.Context) (doResult, error) {
			return r.do(cx, step, attempt, p.timeout, work), nil
		}, dbos.WithStepName(an+".do"))
	})
}

// withTimeout applies a step's own timeout to its kind's policy.
func withTimeout(p policy, s *configc.Step) policy {
	if s != nil && s.Timeout != "" {
		if d, err := time.ParseDuration(s.Timeout); err == nil {
			p.timeout = d
		}
	}
	return p
}

// attemptLoop runs a step's attempts: begin, run, and then succeed, retry
// after a wait, or fail for good. run does an attempt's work in one or
// more DBOS steps; an error from it ends the step as it is (an abort, a
// skip, a cancelled run).
func (r *runState) attemptLoop(ref store.StepRef, name string, p policy, run func(an string, step store.StepID, attempt int) (doResult, error)) (json.RawMessage, error) {
	var spent time.Duration
	for attempt := 1; ; attempt++ {
		an := fmt.Sprintf("%s#%d", name, attempt)
		step, _, err := r.begin(ref, an, true)
		if err != nil {
			return nil, err
		}
		res, err := run(an, step, attempt)
		if err != nil {
			return nil, err
		}
		if res.Interrupted {
			retry, err := r.decideInterrupted(an, step, attempt, res.Inbox)
			if err != nil {
				return nil, err
			}
			if retry {
				continue
			}
			return json.RawMessage(`null`), nil // skipped
		}
		if res.Skip != nil {
			return nil, r.skipByYou(an, step, attempt, res.Commit, "", res.Skip.Reason)
		}
		if res.Error == "" {
			if err := r.succeed(an, step, attempt, res.Output, res.Commit, res.Usage); err != nil {
				return nil, err
			}
			if res.Commit != "" {
				r.head = res.Commit
			}
			return res.Output, nil
		}
		wait := p.wait(attempt)
		if res.RetryAfter > 0 {
			wait = time.Duration(res.RetryAfter) * time.Millisecond
		}
		more := res.Retryable && attempt < p.attempts && (p.within == 0 || spent+wait <= p.within)
		if !more {
			if _, err := r.tx(an+".end", func(cx context.Context, q store.Querier) (int64, error) {
				if err := r.recordCommit(cx, q, step, attempt, res.Commit); err != nil {
					return 0, err
				}
				if err := r.c.o.Store.FailStep(cx, q, r.run, step, attempt, store.Failure{Error: res.Error, Usage: res.Usage}, time.Now()); err != nil {
					return 0, err
				}
				return 0, r.c.o.Store.ClearMarker(cx, q, step, attempt)
			}); err != nil {
				return nil, err
			}
			return nil, &stepFailed{step: step, msg: res.Error, why: res.Why}
		}
		if _, err := r.tx(an+".end", func(cx context.Context, q store.Querier) (int64, error) {
			now := time.Now()
			if err := r.recordCommit(cx, q, step, attempt, res.Commit); err != nil {
				return 0, err
			}
			if err := r.c.o.Store.FailAttempt(cx, q, r.run, step, attempt, store.Failure{Error: res.Error, Usage: res.Usage}, now.Add(wait), now); err != nil {
				return 0, err
			}
			return 0, r.c.o.Store.ClearMarker(cx, q, step, attempt)
		}); err != nil {
			return nil, err
		}
		if _, err := dbos.Sleep(r.ctx, wait); err != nil {
			return nil, err
		}
		spent += wait
	}
}

// interruptedAttempt reports an attempt cut off by a crash or shutdown,
// which waits for your decision (or a failure to find out).
func (r *runState) interruptedAttempt(ctx context.Context, step store.StepID, attempt int) (doResult, bool) {
	attempts, err := r.c.o.Store.ReadModel().Attempts(ctx, step)
	if err != nil {
		return failure(err, true), true
	}
	for _, a := range attempts {
		if a.Attempt == attempt && a.Status == store.AttemptInterrupted {
			items, err := r.c.o.Store.ReadModel().Inbox(ctx, store.InboxFilter{Run: r.run})
			if err != nil {
				return failure(err, true), true
			}
			for _, it := range items {
				if it.Step == step && it.Attempt == attempt && it.Kind == store.InboxInterrupted {
					return doResult{Interrupted: true, Inbox: int64(it.ID)}, true
				}
			}
		}
	}
	return doResult{}, false
}

// do runs an attempt's work, unless the attempt was cut off by a crash or
// shutdown and is waiting for your decision: a rerun of the workflow
// reaches do again, and the work must not run twice on its own.
func (r *runState) do(ctx context.Context, step store.StepID, attempt int, timeout time.Duration, work func(context.Context, store.StepID, int) doResult) doResult {
	if res, stop := r.interruptedAttempt(ctx, step, attempt); stop {
		return res
	}
	cx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	r.c.setWorking(string(r.run), step, stop)
	defer r.c.setWorking(string(r.run), 0, nil)
	if timeout > 0 {
		var cancel context.CancelFunc
		cx, cancel = context.WithTimeout(cx, timeout)
		defer cancel()
	}
	res := work(cx, step, attempt)
	// Work that ended by itself just before the skip keeps its result.
	if sk := skipOf(cx); sk != nil && res.Error != "" {
		return doResult{Skip: sk, Commit: res.Commit, Usage: res.Usage}
	}
	if errors.Is(cx.Err(), context.DeadlineExceeded) && res.Error != "" {
		res.Error = fmt.Sprintf("timed out after %s", timeout)
		res.Retryable = true
	}
	return res
}

// decideInterrupted waits for your decision on an attempt cut off by a
// crash: retry it, skip the step, or abort the run.
func (r *runState) decideInterrupted(name string, step store.StepID, attempt int, item int64) (bool, error) {
	a, err := dbos.Recv[corec.Answer](r.ctx, topic(store.InboxID(item)), forever)
	if err != nil {
		return false, err
	}
	switch a.Choice {
	case "retry":
		return true, nil
	case "skip":
		_, err := r.tx(name+".skip", func(cx context.Context, q store.Querier) (int64, error) {
			return 0, r.c.o.Store.SkipStep(cx, q, r.run, step, 0, nil, "skipped by you after an interruption", time.Now())
		})
		return false, err
	}
	return false, &aborted{step: step}
}

// --- the kinds --------------------------------------------------------------

// work runs a shell or action step's attempt.
func (r *runState) work(ctx context.Context, f *frame, s *configc.Step, step store.StepID, attempt int) doResult {
	d, err := r.stepData(f, s)
	if err != nil {
		return failure(err, false)
	}
	d = with(d, map[string]any{"step": map[string]any{"attempt": attempt}})
	switch s.Kind {
	case configc.KindShell:
		return r.shell(ctx, s, d, step, attempt)
	case configc.KindAction:
		return r.action(ctx, s, d, step)
	}
	return failure(fmt.Errorf("kind %s", s.Kind), false)
}

func (r *runState) shell(ctx context.Context, s *configc.Step, d map[string]any, step store.StepID, attempt int) doResult {
	// The command sees only repo and vars; everything else arrives through
	// env.
	cmd, err := renderText(s.Shell.Command, map[string]any{"repo": d["repo"], "vars": d["vars"]})
	if err != nil {
		return failure(fmt.Errorf("command: %w", err), false)
	}
	env := map[string]string{}
	for k, v := range s.Shell.Env {
		if env[k], err = renderText(v, d); err != nil {
			return failure(fmt.Errorf("env %s: %w", k, err), false)
		}
	}
	if err := r.startClean(ctx, s, attempt); err != nil {
		return failure(err, false)
	}
	log, closeLog := r.artifact(step, attempt, "output.log")
	res, err := r.c.o.Workspaces.Exec(ctx, r.workspace(s.ID), workspace.Command{Script: cmd, Env: env, Log: log, Strict: r.snap.Settings.Strict, Project: r.snap.Project.ID})
	closeLog()
	commit, cerr := r.commit(ctx, s, attempt)
	var d2 doResult
	out := map[string]any{"exit_code": res.ExitCode, "log": res.Tail}
	switch {
	case err != nil:
		d2 = failure(err, true)
	case res.ExitCode != 0 && !s.Shell.AllowFailure:
		d2 = failure(fmt.Errorf("exited with %d: %s%s", res.ExitCode, lastLine(res.Tail), blocked(res)), true)
		d2.Output, _ = json.Marshal(out)
	default:
		d2 = success(out)
	}
	if cerr != nil {
		return failure(fmt.Errorf("committing the step's changes: %w", cerr), false)
	}
	d2.Commit = commit
	return d2
}

// blocked names the sandbox rule a failed command hit, for its message.
func blocked(res workspace.Result) string {
	if res.Blocked == "" {
		return ""
	}
	return " (blocked by strict mode's sandbox: " + res.Blocked + ")"
}

// startClean puts the workspace back where the step started before a
// retry, so every attempt starts from the same files. The failed
// attempt's changes stay in its recorded commit.
func (r *runState) startClean(ctx context.Context, s *configc.Step, attempt int) error {
	if attempt == 1 || r.head == "" {
		return nil
	}
	if err := r.c.o.Workspaces.Reset(ctx, r.workspace(s.ID), r.head); err != nil {
		return fmt.Errorf("resetting the workspace for this attempt: %w", err)
	}
	return nil
}

// commit commits what an attempt changed, even when it failed or timed
// out or was skipped, so its changes are on record. A cancelled run commits
// nothing: the files stay as they are.
func (r *runState) commit(ctx context.Context, s *configc.Step, attempt int) (string, error) {
	if r.head == "" || errors.Is(ctx.Err(), context.Canceled) && skipOf(ctx) == nil {
		return "", nil
	}
	cx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	return r.c.o.Workspaces.Commit(cx, r.workspace(s.ID), fmt.Sprintf("minimill: %s (run %s, attempt %d)", s.ID, r.run, attempt))
}

func (r *runState) action(ctx context.Context, s *configc.Step, d map[string]any, step store.StepID) doResult {
	in, err := renderValue(anyMap(s.Action.With), d)
	if err != nil {
		return failure(fmt.Errorf("with: %w", err), false)
	}
	switch s.Action.Name {
	case "git.push":
		return r.push(ctx, s, in)
	case "git.merge":
		return r.merge(ctx, s)
	}
	if r.c.o.Connectors == nil {
		return failure(errors.New("no connectors are available"), false)
	}
	input, err := json.Marshal(in)
	if err != nil {
		return failure(err, false)
	}
	name, op, _ := strings.Cut(s.Action.Name, ".")
	var m connector.Manifest
	if iface, iop, ok := connector.SplitInterface(s.Action.Name); ok {
		// An interface call: the connector that serves it for this run,
		// and its own name for the operation.
		inMap, _ := in.(map[string]any)
		remote, err := r.remote(ctx)
		if err != nil {
			return failure(err, true)
		}
		res, err := r.c.resolveInterface(ctx, r.snap.Settings, resolveRequest{iface: iface, input: inMap, remote: remote})
		if err != nil {
			return failure(err, false)
		}
		own, _ := res.manifest.OwnOperation(iface, iop)
		if own == "" {
			return failure(fmt.Errorf("connector %s implements %s but not its %s", res.name, iface, iop), false)
		}
		name, op, m = res.name, own, res.manifest
	}
	conn, ok := r.snap.Settings.Connectors[name]
	if !ok {
		return failure(fmt.Errorf("no folder config above %s configures connector %s", r.snap.Project.Path, name), false)
	}
	if m.Name == "" {
		var err error
		if m, err = r.c.o.Connectors.Manifest(ctx, conn.Scope, name); err != nil {
			return connectorFailure(err, name)
		}
	}
	// The run page shows what served the step, and the GUI finds the
	// ticket by the interface operation that read it.
	if err := r.c.o.Store.Tx(ctx, func(q store.Querier) error {
		return r.c.o.Store.SetStepAction(ctx, q, step, s.Action.Name, name+"."+op)
	}); err != nil {
		return failure(err, true)
	}
	var out json.RawMessage
	if _, isAct := m.Actions[op]; isAct {
		// The key makes the act idempotent across retries and reruns.
		out, err = r.c.o.Connectors.Act(ctx, conn.Scope, name, op, input, fmt.Sprintf("%s/%d", r.run, step))
	} else {
		out, err = r.c.o.Connectors.Read(ctx, conn.Scope, name, op, input)
	}
	if err != nil {
		return connectorFailure(err, cmp.Or(m.Display.Label, name))
	}
	// Before preparation there's no branch yet: the link waits for none.
	if err := r.c.linkResource(ctx, r.run, r.snap.Project.ID, r.ws.Branch, out); err != nil {
		// The action happened; only the link is missing, so triggers on
		// the resource's events won't find this run's work item.
		r.c.o.Logger.Warn("couldn't link the action's resource to the work item", "run", r.run, "step", s.ID, "err", err)
	}
	r.recordCreated(ctx, s, step, m, op, out)
	return doResult{Output: out}
}

// remote is the run's git remote: the workspace's, or before it's
// prepared, your checkout's, which the workspace will have.
func (r *runState) remote(ctx context.Context) (string, error) {
	if r.prepared {
		return r.ws.Remote, nil
	}
	return r.c.o.Workspaces.Remote(ctx, string(r.snap.Project.Path))
}

// push is the git.push action: the workspace's work goes to the remote as
// one commit.
func (r *runState) push(ctx context.Context, s *configc.Step, in any) doResult {
	msg := fmt.Sprintf("Changes from Minimill run %s", r.run)
	if m, ok := in.(map[string]any); ok {
		if v, ok := m["message"].(string); ok && v != "" {
			msg = v
		}
	}
	ws := r.workspace(s.ID)
	res, err := r.c.o.Workspaces.Push(ctx, ws, workspace.PushSpec{Commit: r.head, Message: msg})
	if err != nil {
		return failure(err, !errors.Is(err, workspace.ErrConflict) && !errors.Is(err, workspace.ErrNothingToPush) && !errors.Is(err, workspace.ErrConflictMarkers))
	}
	return success(map[string]any{"commit": res.Commit, "branch": ws.Branch, "up_to_date": res.UpToDate})
}

// merge is the git.merge action: the base branch is merged into the
// workspace's branch, not yet committed. A clean merge is committed here, so the push finds it
// recorded. Conflicts stay in the files for an agent to fix.
func (r *runState) merge(ctx context.Context, s *configc.Step) doResult {
	res, err := r.c.o.Workspaces.Merge(ctx, r.workspace(s.ID))
	if err != nil {
		return failure(err, !errors.Is(err, workspace.ErrNoBase))
	}
	conflicts := res.Conflicts
	if conflicts == nil {
		conflicts = []string{}
	}
	out := success(map[string]any{"clean": res.Clean, "conflicts": conflicts})
	if res.Clean {
		commit, err := r.commit(ctx, s, 1)
		if err != nil {
			return failure(fmt.Errorf("committing the merge: %w", err), false)
		}
		out.Commit = commit
	}
	return out
}

// connectorFailure retries only what can get better on its own. service is
// the connector's name for people.
func connectorFailure(err error, service string) doResult {
	f := failure(err, false)
	f.Why = connectorWhy(connector.KindOf(err), service)
	switch connector.KindOf(err) {
	case connector.ErrUnavailable, connector.ErrUnauthorized, connector.ErrInternal:
		f.Retryable = true
	case connector.ErrRateLimited:
		f.Retryable = true
		var e *connector.Error
		if errors.As(err, &e) && e.RetryAfter > 0 {
			f.RetryAfter = e.RetryAfter.Milliseconds()
		}
	}
	return f
}

// connectorWhy says why a connector call failed, for a notice's title.
// Empty for a kind that says little on its own: the raw error does.
func connectorWhy(kind connector.ErrorKind, service string) string {
	switch kind {
	case connector.ErrUnauthorized:
		return service + " rejected the credentials"
	case connector.ErrRateLimited:
		return service + "'s rate limit was reached"
	case connector.ErrUnavailable:
		return service + " couldn't be reached"
	}
	return ""
}

// askHuman puts an item in your inbox and waits for your answer.
func (r *runState) askHuman(f *frame, s *configc.Step, ref store.StepRef, name string) (map[string]any, error) {
	type question struct {
		Title string          `json:"title"`
		Body  json.RawMessage `json:"body"`
	}
	q, err := dbos.RunAsStep(r.ctx, func(context.Context) (question, error) {
		d, err := r.stepData(f, s)
		if err != nil {
			return question{}, err
		}
		msg, err := renderText(s.AskHuman.Message, d)
		if err != nil {
			return question{}, fmt.Errorf("message: %w", err)
		}
		show := []string{}
		for _, x := range s.AskHuman.Show {
			if x == "diff" || x == "diff_stat" {
				show = append(show, x)
				continue
			}
			t, err := renderText(x, d)
			if err != nil {
				return question{}, fmt.Errorf("show: %w", err)
			}
			show = append(show, t)
		}
		choices := []string{}
		for _, c := range s.AskHuman.Choices {
			choices = append(choices, c.Name)
		}
		body, _ := json.Marshal(map[string]any{"message": msg, "show": show, "choices": choices})
		return question{Title: msg, Body: body}, nil
	}, dbos.WithStepName(name+"#1.ask"))
	if err != nil {
		return nil, r.failNow(ref, name, err.Error())
	}
	an := name + "#1"
	step, _, err := r.begin(ref, an, false)
	if err != nil {
		return nil, err
	}
	item, err := r.tx(an+".wait", func(cx context.Context, qr store.Querier) (int64, error) {
		id, err := r.c.o.Store.WaitStep(cx, qr, r.run, step, 1, store.InboxRequest{Kind: store.InboxDecision, Title: q.Title, Body: q.Body}, time.Now())
		return int64(id), err
	})
	if err != nil {
		return nil, err
	}
	a, err := dbos.Recv[corec.Answer](r.ctx, topic(store.InboxID(item)), forever)
	if err != nil {
		return nil, err
	}
	if a.Choice == "abort" {
		return nil, &aborted{step: step}
	}
	out := map[string]any{"choice": a.Choice, "comment": a.Text}
	b, _ := json.Marshal(out)
	if _, err := r.tx(an+".end", func(cx context.Context, qr store.Querier) (int64, error) {
		now := time.Now()
		if err := r.c.o.Store.ResumeStep(cx, qr, r.run, step, 1, store.InboxID(item), b, now); err != nil {
			return 0, err
		}
		return 0, r.c.o.Store.SucceedStep(cx, qr, r.run, step, 1, b, nil, now)
	}); err != nil {
		return nil, err
	}
	for _, c := range s.AskHuman.Choices {
		if c.Name == a.Choice && c.End != "" {
			return nil, &ended{outcome: c.End}
		}
	}
	return result(b, store.StepSucceeded), nil
}

// branch runs the first case whose condition holds.
func (r *runState) branch(f *frame, s *configc.Step, ref store.StepRef, name string) (map[string]any, error) {
	an := name + "#1"
	step, _, err := r.begin(ref, an, false)
	if err != nil {
		return nil, err
	}
	chosen, err := dbos.RunAsStep(r.ctx, func(context.Context) (int, error) {
		d, err := r.stepData(f, s)
		if err != nil {
			return -1, err
		}
		for i, c := range s.Branch {
			if c.Else {
				return i, nil
			}
			ok, err := condition(c.When, d)
			if err != nil {
				return -1, fmt.Errorf("case %d: %w", i+1, err)
			}
			if ok {
				return i, nil
			}
		}
		return -1, nil
	}, dbos.WithStepName(an+".choose"))
	if err != nil {
		return nil, r.fail(an, step, err.Error())
	}
	out := map[string]any{}
	if chosen >= 0 {
		c := &s.Branch[chosen]
		out["case"] = any(chosen + 1)
		if c.Name != "" {
			out["case"] = c.Name
		}
		if c.Step != nil {
			cf := &frame{wf: f.wf, parent: step, path: name + "/", inputs: f.inputs, steps: f.steps, inRepeat: f.inRepeat, lib: f.lib}
			res, err := r.step(cf, c.Step, step, 0)
			if err == nil {
				// The case's step is seen as the branch, as later steps see it.
				err = r.afterStep(cf, c.Step, res, s.ID)
			}
			if err != nil {
				var sf *stepFailed
				var su *skipUp
				switch {
				case errors.As(err, &sf):
					return nil, r.failWith(an, step, sf)
				case errors.As(err, &su):
					return nil, r.passSkip(an, step, su)
				}
				return nil, err
			}
			for k, v := range asMap(res["output"]) {
				out[k] = v
			}
		}
		b, _ := json.Marshal(out)
		if err := r.succeed(an, step, 1, b, "", nil); err != nil {
			return nil, err
		}
		if c.End != "" {
			return nil, &ended{outcome: c.End}
		}
		return result(b, store.StepSucceeded), nil
	}
	b, _ := json.Marshal(out)
	return result(b, store.StepSucceeded), r.succeed(an, step, 1, b, "", nil)
}

// passSkip marks a step that a skip passes through as skipped, and carries
// the skip on up.
func (r *runState) passSkip(name string, step store.StepID, su *skipUp) error {
	if _, err := r.tx(name+".skip", func(cx context.Context, q store.Querier) (int64, error) {
		return 0, r.c.o.Store.SkipStep(cx, q, r.run, step, 1, nil, su.note, time.Now()) // uses and branch steps run one attempt
	}); err != nil {
		return err
	}
	return &skipUp{note: su.note, res: skippedResult(nil)}
}

// uses runs a child workflow, repeating it while its until isn't met.
func (r *runState) uses(f *frame, s *configc.Step, ref store.StepRef, name string) (map[string]any, error) {
	an := name + "#1"
	step, _, err := r.begin(ref, an, false)
	if err != nil {
		return nil, err
	}
	child := r.lib(f).Workflows[s.Uses.Workflow]
	max := 1
	if s.Uses.Repeat != nil {
		n, err := dbos.RunAsStep(r.ctx, func(context.Context) (int, error) {
			v, err := renderValue(s.Uses.Repeat.Max, r.data(f))
			if err != nil {
				return 0, err
			}
			n, ok := toInt(v)
			if !ok || n < 1 {
				return 0, fmt.Errorf("repeat max is %v; it must be a number from 1", v)
			}
			return n, nil
		}, dbos.WithStepName(an+".max"))
		if err != nil {
			return nil, r.fail(an, step, err.Error())
		}
		max = n
	}
	var output any
	var outcome string
	rounds := 0
	for round := 1; round <= max; round++ {
		rounds = round
		repeatRound := 0
		if s.Uses.Repeat != nil {
			repeatRound = round
		}
		rn := fmt.Sprintf("%s[%d]", an, round)
		type roundIn struct {
			Inputs map[string]any `json:"inputs"`
		}
		in, err := dbos.RunAsStep(r.ctx, func(context.Context) (roundIn, error) {
			d := r.data(f)
			if s.Uses.Repeat != nil {
				d = with(d, map[string]any{"repeat": map[string]any{"index": round, "previous": output}})
			}
			v, err := renderValue(anyMap(s.Uses.With), d)
			if err != nil {
				return roundIn{}, fmt.Errorf("with: %w", err)
			}
			inputs := v.(map[string]any)
			for _, decl := range child.Inputs {
				if _, ok := inputs[decl.Name]; !ok {
					inputs[decl.Name] = decl.Default
				}
			}
			return roundIn{Inputs: inputs}, nil
		}, dbos.WithStepName(rn+".with"))
		if err != nil {
			return nil, r.fail(an, step, err.Error())
		}
		cf := &frame{wf: child, parent: step, round: repeatRound, path: fmt.Sprintf("%s[%d]/", name, round), inputs: in.Inputs, steps: map[string]any{},
			inRepeat: f.inRepeat || s.Uses.Repeat != nil, lib: f.lib}
		walkErr := r.walk(cf)
		var e *ended
		var su *skipUp
		switch {
		case errors.As(walkErr, &su) && s.Uses.Repeat != nil:
			// The nearest repeat: it stops, skipped, and the walk goes on.
			if err := r.passSkip(an, step, su); err != nil {
				var up *skipUp
				if errors.As(err, &up) {
					res := up.res
					res["rounds"] = round
					return res, nil
				}
				return nil, err
			}
		case errors.As(walkErr, &su):
			return nil, r.passSkip(an, step, su)
		case walkErr == nil:
		case errors.As(walkErr, &e):
			outcome = e.outcome
			if child.Outcomes[e.outcome] == "failed" {
				return nil, r.failWith(an, step, &stepFailed{step: step, msg: fmt.Sprintf("%s: %s", s.ID, e.outcome)})
			}
		default:
			var sf *stepFailed
			if errors.As(walkErr, &sf) {
				return nil, r.failWith(an, step, sf)
			}
			return nil, walkErr
		}
		type roundOut struct {
			Output json.RawMessage `json:"output"`
			Done   bool            `json:"done"`
		}
		ro, err := dbos.RunAsStep(r.ctx, func(context.Context) (roundOut, error) {
			v, err := renderValue(anyMap(child.Output), r.data(cf))
			if err != nil {
				return roundOut{}, fmt.Errorf("%s output: %w", child.Name, err)
			}
			b, _ := json.Marshal(v)
			done := true
			if s.Uses.Repeat != nil {
				if done, err = condition(s.Uses.Repeat.Until, map[string]any{"output": v}); err != nil {
					return roundOut{}, fmt.Errorf("until: %w", err)
				}
			}
			return roundOut{Output: b, Done: done}, nil
		}, dbos.WithStepName(rn+".output"))
		if err != nil {
			return nil, r.fail(an, step, err.Error())
		}
		_ = json.Unmarshal(ro.Output, &output)
		if ro.Done || outcome != "" {
			break
		}
	}
	b, _ := json.Marshal(output)
	if err := r.succeed(an, step, 1, b, "", nil); err != nil {
		return nil, err
	}
	res := result(b, store.StepSucceeded)
	res["rounds"] = rounds
	if outcome != "" {
		res["outcome"] = outcome
	}
	return res, nil
}

// fail records a step that failed for good on its first attempt.
func (r *runState) fail(name string, step store.StepID, msg string) error {
	return r.failWith(name, step, &stepFailed{step: step, msg: msg})
}

// failWith fails a uses or branch step because of a failure inside it.
func (r *runState) failWith(name string, step store.StepID, sf *stepFailed) error {
	if _, err := r.tx(name+".end", func(cx context.Context, q store.Querier) (int64, error) {
		return 0, r.c.o.Store.FailStep(cx, q, r.run, step, 1, store.Failure{Error: sf.msg}, time.Now())
	}); err != nil {
		return err
	}
	return sf
}

// --- helpers ----------------------------------------------------------------

// artifact opens a step attempt's file for appending, or a discarding
// writer if it can't.
func (r *runState) artifact(step store.StepID, attempt int, file string) (io.Writer, func()) {
	w, err := r.c.o.Store.Artifacts().Append(r.run, step, attempt, file)
	if err != nil {
		return io.Discard, func() {}
	}
	return w, func() { w.Close() }
}

// result is what later steps see of a finished step.
func result(output json.RawMessage, status string) map[string]any {
	var v any
	if len(output) > 0 {
		_ = json.Unmarshal(output, &v)
	}
	return map[string]any{"output": v, "status": status, "skipped": false}
}

func lastLine(s string) string {
	s = strings.TrimRight(s, "\n")
	if i := strings.LastIndex(s, "\n"); i >= 0 {
		return s[i+1:]
	}
	return s
}

func anyMap(m map[string]any) any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func toAnyMap(m map[string]string) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func toInt(v any) (int, bool) {
	switch v := v.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		if v == math.Trunc(v) {
			return int(v), true
		}
	}
	return 0, false
}

// repoSlug is the repo's path on its host, as code hosts name a repo
// (acme/app, or acme/backend/app on GitLab), from an SSH or HTTPS remote.
// It's empty for anything else, such as a path on disk.
func repoSlug(remote string) string {
	_, path := remoteParts(remote)
	return path
}
