package config

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// Which steps need the run's workspace. Core
// prepares the workspace just before the first step that needs it, so steps
// such as fetching the ticket run first.
//
// The default is "needs it": each step kind answers for itself through
// StepBody, and a kind that doesn't answer is treated as needing it.

// StepBody is a step kind's own fields. Every kind implements it, so a new
// kind can't be added to Step.Body without saying whether it needs the
// workspace.
type StepBody interface {
	// NeedsWorkspace says the step's own work needs the run's workspace.
	// A step that runs other steps (uses, route, a branch) answers no:
	// those steps answer for themselves when they run.
	NeedsWorkspace() bool
}

// GitAction is one of Minimill's own git actions.
type GitAction struct {
	// NeedsWorkspace means it works in the run's workspace.
	NeedsWorkspace bool
}

// GitActions are Minimill's own git actions, by name.
var GitActions = map[string]GitAction{
	"git.merge": {NeedsWorkspace: true},
	"git.push":  {NeedsWorkspace: true},
}

// endStep is an end step's body: it has no fields of its own.
type endStep struct{}

// Body is the step's kind fields, or nil for a kind it doesn't know.
func (s *Step) Body() StepBody {
	switch s.Kind {
	case KindAgent:
		return s.Agent
	case KindShell:
		return s.Shell
	case KindAction:
		return s.Action
	case KindAskHuman:
		return s.AskHuman
	case KindBranch:
		return s.Branch
	case KindUses:
		return s.Uses
	case KindRoute:
		return s.Route
	case KindEnd:
		return endStep{}
	}
	return nil
}

// NeedsWorkspace says the run's workspace must be prepared before the step
// runs: its kind needs it, its templates read what only the workspace
// knows (repo.path and the like), or it copies a file from it.
func (s *Step) NeedsWorkspace() bool {
	b := s.Body()
	if b == nil || isNil(b) {
		return true // a kind it doesn't know, or one without its fields
	}
	if b.NeedsWorkspace() {
		return true
	}
	if s.CreatesList != "" {
		return true // the list may name files
	}
	for _, c := range s.Creates {
		if c.File != "" {
			return true
		}
	}
	return s.readsWorkspace()
}

// isNil says a body is a nil pointer, as when Kind and fields disagree.
func isNil(b StepBody) bool {
	switch v := b.(type) {
	case *AgentStep:
		return v == nil
	case *ShellStep:
		return v == nil
	case *ActionStep:
		return v == nil
	case *AskHumanStep:
		return v == nil
	case *UsesStep:
		return v == nil
	case *RouteStep:
		return v == nil
	}
	return false
}

// workspaceNames are the repo.* names the workspace gives: the rest of
// repo (name, checkout, commands) comes from the project's settings.
var workspaceNames = regexp.MustCompile(`\brepo\s*(\.\s*(path|base|branch|remote|slug)\b|\[)`)

// readsWorkspace says one of the step's own templates reads a repo name
// the workspace gives. A branch's case steps aren't its own: they answer
// when they run. It reads the text, so it can only err towards yes.
func (s *Step) readsWorkspace() bool {
	own := *s
	if len(s.Branch) > 0 {
		own.Branch = slices.Clone(s.Branch)
		for i := range own.Branch {
			own.Branch[i].Step = nil
		}
	}
	b, err := json.Marshal(own)
	return err != nil || workspaceNames.Match(b)
}

// NeedsWorkspace implements StepBody: an agent works in the workspace.
func (*AgentStep) NeedsWorkspace() bool { return true }

// NeedsWorkspace implements StepBody: a command runs in the workspace.
func (*ShellStep) NeedsWorkspace() bool { return true }

// NeedsWorkspace implements StepBody: Minimill's git actions say so where
// they're listed; an unknown git action needs it; a connector call runs
// outside the workspace.
func (a *ActionStep) NeedsWorkspace() bool {
	if g, ok := GitActions[a.Name]; ok {
		return g.NeedsWorkspace
	}
	return isGitAction(a.Name)
}

// isGitAction says an action name is in Minimill's git namespace.
func isGitAction(name string) bool { return strings.HasPrefix(name, "git.") }

// NeedsWorkspace implements StepBody: only to show a diff.
func (a *AskHumanStep) NeedsWorkspace() bool {
	return slices.Contains(a.Show, "diff") || slices.Contains(a.Show, "diff_stat")
}

// NeedsWorkspace implements StepBody: a branch's case steps answer when
// they run.
func (Cases) NeedsWorkspace() bool { return false }

// NeedsWorkspace implements StepBody: the child's steps answer when they
// run.
func (*UsesStep) NeedsWorkspace() bool { return false }

// NeedsWorkspace implements StepBody: the children's steps answer when
// they run.
func (*RouteStep) NeedsWorkspace() bool { return false }

// NeedsWorkspace implements StepBody: an end step does nothing.
func (endStep) NeedsWorkspace() bool { return false }

// PreparesAt is the id of the first step of wf that needs the workspace,
// itself or through a step inside it, in file order, or empty when none
// does: where a run of wf prepares it, unless a parent already has. A
// branch case or a route child may not run, so this is the first step
// that may prepare it. workflows holds the child workflows by name.
func PreparesAt(wf *Workflow, workflows map[string]*Workflow) string {
	seen := map[string]bool{}
	for i := range wf.Steps {
		if mayNeedWorkspace(&wf.Steps[i], workflows, seen) {
			return wf.Steps[i].ID
		}
	}
	return ""
}

// mayNeedWorkspace says a step, or a step it runs, may need the workspace.
func mayNeedWorkspace(s *Step, workflows map[string]*Workflow, seen map[string]bool) bool {
	if s.NeedsWorkspace() {
		return true
	}
	child := func(name string) bool {
		wf, ok := workflows[name]
		if !ok || seen[name] {
			return false
		}
		seen[name] = true
		defer delete(seen, name)
		for i := range wf.Steps {
			if mayNeedWorkspace(&wf.Steps[i], workflows, seen) {
				return true
			}
		}
		return false
	}
	switch s.Kind {
	case KindBranch:
		for _, c := range s.Branch {
			if c.Step != nil && mayNeedWorkspace(c.Step, workflows, seen) {
				return true
			}
		}
	case KindUses:
		return child(s.Uses.Workflow)
	case KindRoute:
		for _, c := range s.Route.On {
			if child(c.Run) {
				return true
			}
		}
	}
	return false
}
