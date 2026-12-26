// Package workspace is the contract for Minimill's workspaces: the clone a
// run works in, never your own checkout. Core uses
// it; the Workspace manager (internal/workspaces) implements it.
package workspace

import (
	"context"
	"errors"
	"io"
	"time"
)

// Errors a push can end with that retrying won't fix.
var (
	// ErrNothingToPush: the workspace has no changes from its base.
	ErrNothingToPush = errors.New("nothing to push")
	// ErrConflict: the remote branch has commits Minimill didn't push, or
	// the workspace isn't at the commit Minimill recorded.
	ErrConflict = errors.New("the branch moved")
	// ErrConflictMarkers: the work to push still has git's conflict
	// markers from a merge.
	ErrConflictMarkers = errors.New("the merge still has conflict markers")
)

// ErrNoIdentity: neither the project's settings nor git give a name and
// email for Minimill's commits.
var ErrNoIdentity = errors.New("Minimill has no name and email for its commits")

// ErrNoBase: the run's base branch isn't a branch on the remote. Trying
// again doesn't help.
var ErrNoBase = errors.New("the base branch isn't on the remote")

// ErrBranchExists: the branch a new workspace would create, Spec.NewBranch,
// is already on the remote. Trying again doesn't help.
var ErrBranchExists = errors.New("the branch already exists on the remote")

// Workspaces manages workspaces and runs commands in them.
type Workspaces interface {
	// Check says, without changing anything, whether Ensure could make a
	// workspace for spec: the checkout has an origin remote, and Minimill's
	// commits would have an identity. Run is ignored. Starting a run checks
	// this, so a broken setup is refused before the run exists.
	Check(ctx context.Context, spec Spec) error
	// Remote is the URL of your checkout's origin remote: the remote a
	// workspace made from it will have, read without making one.
	Remote(ctx context.Context, project string) (string, error)
	// Ensure creates the workspace for a run, or reattaches an existing
	// one and checks it's at the last recorded commit with a clean tree.
	Ensure(ctx context.Context, spec Spec) (Workspace, error)
	// Exec runs a command in the workspace, sandboxed and without
	// credentials. A non-zero exit is reported in the Result, not as an
	// error; err means the command couldn't run, timed out or ctx ended.
	Exec(ctx context.Context, ws Workspace, cmd Command) (Result, error)
	// Commit commits whatever changed, if anything, and returns HEAD.
	Commit(ctx context.Context, ws Workspace, message string) (string, error)
	// Reset puts the workspace back at a recorded commit, removing
	// untracked files that aren't gitignored (retry from a step).
	Reset(ctx context.Context, ws Workspace, commit string) error
	// Push pushes the workspace's work to the remote as one commit on top
	// of what was pushed before (or the base), through the mirror and
	// never from the workspace itself. It's never forced, and pushing
	// work the remote already has does nothing.
	Push(ctx context.Context, ws Workspace, spec PushSpec) (PushResult, error)
	// Merge fetches the run's base branch and merges it into the
	// workspace's branch without committing. Files that conflict keep
	// git's conflict markers, for an agent to fix.
	Merge(ctx context.Context, ws Workspace) (MergeResult, error)
	// Diff returns the patch from one commit to another, or with to empty,
	// to the working tree as it is now, new files included. It never
	// changes the workspace, its index included.
	Diff(ctx context.Context, ws Workspace, from, to string) (string, error)
	// Reopen gives you a run's workspace to work in yourself:
	// the workspace as it is, uncommitted changes included, or if it was
	// deleted, a new clone of the branch the run pushed, or of its base
	// if it never pushed. recreated says which. ws is the run's recorded
	// workspace; the result has Head set to where it is now.
	Reopen(ctx context.Context, ws Workspace) (reopened Workspace, recreated bool, err error)
	// Unpushed says, without touching the network, what Release would
	// lose: "uncommitted changes", "commits that were never pushed", or
	// empty if the workspace is gone or all its work is on the remote
	// (or it has none). ws is the run's recorded workspace.
	Unpushed(ctx context.Context, ws Workspace) (string, error)
	// Release deletes the workspace and Minimill's refs for its branch in
	// the mirror. The remote branch is left alone.
	Release(ctx context.Context, ws Workspace) error
}

// Spec says which workspace a run needs.
type Spec struct {
	// Run is the run's id. Until work items exist (v0.2) each run has a
	// workspace of its own, named after the run.
	Run string
	// Project is your checkout, which the workspace is cloned from.
	Project string
	// Source is "new_branch" or "work_item".
	Source string
	// Base is the branch to start from; empty for the remote's default.
	Base string
	// Branch, for a work_item workspace, is the remote branch to continue,
	// such as a PR's head branch that an earlier run pushed: the
	// workspace is a clone of it, and pushes go to it. Empty for a new
	// branch.
	Branch string
	// NewBranch, for a new_branch workspace, is the name of the branch it
	// creates; empty for minimill/<run id>. It must not be on the remote
	// yet (ErrBranchExists). The folder is named after Run either way.
	NewBranch string
	// UserName and UserEmail are the identity of the commits Minimill
	// makes. Empty means your checkout's git config.
	UserName, UserEmail string
	// Head is the last commit recorded for the workspace, or empty if
	// none is. A reattached workspace must be at it with a clean tree.
	Head string
	// Discard resets a reattached workspace to Head instead of failing
	// when it isn't clean: the leftovers of a cancelled run.
	Discard bool
}

// Workspace is a run's workspace.
type Workspace struct {
	Path   string `json:"path"`
	Branch string `json:"branch"`
	Base   string `json:"base"`
	// Head is the commit the workspace is at.
	Head string `json:"head"`
	// Remote is the remote's URL, which names the mirror.
	Remote string `json:"remote"`
	// Project is your checkout the workspace was cloned from.
	Project string `json:"project"`
	// UserName and UserEmail are the identity of Minimill's commits.
	UserName  string `json:"user_name"`
	UserEmail string `json:"user_email"`
	// Continues says it was cloned from a branch on the remote, which it
	// pushes to (Spec.Branch): its push must start from the remote's tip.
	Continues bool `json:"continues,omitempty"`
}

// PushSpec says what to push.
type PushSpec struct {
	// Commit is the commit Minimill last recorded for the branch. If the
	// branch is anywhere else, nothing is pushed. Empty pushes whatever
	// the branch is at.
	Commit string
	// Message is the pushed commit's message.
	Message string
}

// PushResult is what a push did.
type PushResult struct {
	// Commit is the commit the remote branch is at.
	Commit string
	// UpToDate is true when the remote already had the work.
	UpToDate bool
}

// MergeResult is what a merge did.
type MergeResult struct {
	// Clean is true when nothing conflicted.
	Clean bool
	// Conflicts are the files with conflicts.
	Conflicts []string
}

// Command is a command to run in a workspace.
type Command struct {
	// Script is run by the shell.
	Script string
	Env    map[string]string
	// Timeout bounds the command; zero means none.
	Timeout time.Duration
	// Log receives stdout and stderr as they're written.
	Log io.Writer
	// Strict runs the command in the sandbox, where it can write only to
	// the workspace and a temp folder of its own (strict mode).
	Strict bool
	// Project is the id of the run's project, whose strict commands share
	// package caches.
	Project string
}

// Result is how a command ended.
type Result struct {
	ExitCode int
	// Tail is the end of the output, for the step's output and messages.
	Tail string
	// Blocked names the sandbox rule a strict command that failed hit, if
	// its output shows one.
	Blocked string
}
