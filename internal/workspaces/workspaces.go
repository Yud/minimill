//go:build darwin || linux

// Package workspaces is the Workspace manager: one
// bare mirror per remote that only Minimill writes to, and one plain clone
// per run next to your checkout, where agents and shell steps work.
//
// The rule it keeps: credentialed git never runs in a repo an
// agent can write to. Clones get no credentials; changes reach the remote
// by the mirror fetching from the clone and pushing itself, with hooks
// turned off everywhere.
//
// Not yet: commands run without the sandbox, and work items
// (v0.2), so each run has a workspace of its own.
package workspaces

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/Yud/minimill/internal/contracts/proc"
	"github.com/Yud/minimill/internal/contracts/sandbox"
	"github.com/Yud/minimill/internal/contracts/workspace"
)

// Options configure a Manager.
type Options struct {
	// Home is Minimill's folder (~/.minimill); mirrors live in its repos/.
	Home       string
	Supervisor proc.Supervisor
	// Git is the git executable; empty looks it up on PATH.
	Git string
	// Credentials returns the credential for a project's remote, used
	// only in the mirror. Nil, or a zero Auth, leaves authentication to
	// your own git setup.
	Credentials func(ctx context.Context, project, remote string) (Auth, error)
	// Getenv reads Minimill's own environment, of which commands get only
	// a few variables; nil means os.LookupEnv.
	Getenv func(string) (string, bool)
	// Sandbox is required for strict commands.
	Sandbox sandbox.Sandbox
	Logger  *slog.Logger
}

// Manager implements contracts/workspace.Workspaces.
type Manager struct {
	o        Options
	reposDir string
	askpass  string

	mu    sync.Mutex
	locks map[string]*sync.Mutex // by mirror folder
}

var _ workspace.Workspaces = (*Manager)(nil)

// New returns a Manager.
func New(o Options) (*Manager, error) {
	if o.Home == "" || o.Supervisor == nil {
		return nil, errors.New("workspaces: Home and Supervisor are required")
	}
	if o.Git == "" {
		p, err := exec.LookPath("git")
		if err != nil {
			return nil, fmt.Errorf("workspaces: git isn't installed: %w", err)
		}
		o.Git = p
	}
	if o.Getenv == nil {
		o.Getenv = os.LookupEnv
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	m := &Manager{
		o:        o,
		reposDir: filepath.Join(o.Home, "repos"),
		askpass:  filepath.Join(o.Home, "bin", "git-askpass"),
		locks:    map[string]*sync.Mutex{},
	}
	if err := os.MkdirAll(filepath.Dir(m.askpass), 0o700); err != nil {
		return nil, fmt.Errorf("workspaces: %w", err)
	}
	if err := writeAskpass(m.askpass); err != nil {
		return nil, fmt.Errorf("workspaces: %w", err)
	}
	return m, nil
}

// lock serializes git commands in one mirror: concurrent fetches would
// fight over its ref locks.
func (m *Manager) lock(mirrorDir string) func() {
	m.mu.Lock()
	l, ok := m.locks[mirrorDir]
	if !ok {
		l = &sync.Mutex{}
		m.locks[mirrorDir] = l
	}
	m.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// Dir is where a run's workspace lives: next to your checkout, so tools
// that walk up from it find the same settings you do.
func Dir(project, key string) string {
	project = filepath.Clean(project)
	return filepath.Join(filepath.Dir(project), ".minimill", "workspaces", filepath.Base(project), key)
}

// Check implements workspace.Workspaces.
func (m *Manager) Check(ctx context.Context, spec workspace.Spec) error {
	if !filepath.IsAbs(spec.Project) {
		return fmt.Errorf("project path %q isn't absolute", spec.Project)
	}
	remote, err := m.git(ctx, untrusted, Auth{}, spec.Project, "remote", "get-url", "origin")
	if err != nil {
		return fmt.Errorf("your checkout %s has no origin remote to clone from: %w", spec.Project, err)
	}
	if _, err := mirrorDir(m.reposDir, remote); err != nil {
		return err
	}
	_, _, err = m.identity(ctx, spec)
	return err
}

// Remote implements workspace.Workspaces.
func (m *Manager) Remote(ctx context.Context, project string) (string, error) {
	if !filepath.IsAbs(project) {
		return "", fmt.Errorf("project path %q isn't absolute", project)
	}
	remote, err := m.git(ctx, untrusted, Auth{}, project, "remote", "get-url", "origin")
	if err != nil {
		return "", fmt.Errorf("reading your checkout's remote: %w", err)
	}
	return remote, nil
}

// Ensure implements workspace.Workspaces.
func (m *Manager) Ensure(ctx context.Context, spec workspace.Spec) (workspace.Workspace, error) {
	key := spec.Run
	if !validKey.MatchString(key) {
		return workspace.Workspace{}, fmt.Errorf("workspace name %q: use letters, digits, - and _", key)
	}
	if spec.Head != "" && !validCommit.MatchString(spec.Head) {
		return workspace.Workspace{}, fmt.Errorf("recorded commit %q isn't a commit id", spec.Head)
	}
	if !filepath.IsAbs(spec.Project) {
		return workspace.Workspace{}, fmt.Errorf("project path %q isn't absolute", spec.Project)
	}
	remote, err := m.git(ctx, untrusted, Auth{}, spec.Project, "remote", "get-url", "origin")
	if err != nil {
		return workspace.Workspace{}, fmt.Errorf("reading your checkout's remote: %w", err)
	}
	mdir, err := mirrorDir(m.reposDir, remote)
	if err != nil {
		return workspace.Workspace{}, err
	}
	ws := workspace.Workspace{Path: Dir(spec.Project, key), Branch: "minimill/" + key, Remote: remote, Project: spec.Project}
	if spec.Branch != "" {
		if !validBranch(spec.Branch) {
			return workspace.Workspace{}, fmt.Errorf("branch %q isn't a branch name Minimill continues", spec.Branch)
		}
		ws.Branch, ws.Continues = spec.Branch, true
	} else if spec.NewBranch != "" {
		if !validBranch(spec.NewBranch) {
			return workspace.Workspace{}, fmt.Errorf("branch %q isn't a branch name Minimill creates", spec.NewBranch)
		}
		ws.Branch = spec.NewBranch
	}
	auth, err := m.credentials(ctx, spec.Project, remote)
	if err != nil {
		return workspace.Workspace{}, err
	}

	unlock := m.lock(mdir)
	defer unlock()
	if err := m.syncMirror(ctx, mdir, remote, auth); err != nil {
		return workspace.Workspace{}, err
	}
	if ws.Base, err = m.base(ctx, mdir, spec.Base); err != nil {
		return workspace.Workspace{}, err
	}
	if _, err := os.Stat(ws.Path); err == nil {
		// An earlier attempt made it, after checking its branch was new.
		return m.reattach(ctx, ws, spec)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return workspace.Workspace{}, err
	}
	if spec.Branch == "" && spec.NewBranch != "" {
		// A new branch must be new: the first push would otherwise land on
		// a branch Minimill didn't make, the base included.
		if _, err := m.git(ctx, mirror, Auth{}, mdir, "rev-parse", "--verify", "--quiet", "refs/heads/"+ws.Branch); err == nil {
			return workspace.Workspace{}, fmt.Errorf("%w: %q", workspace.ErrBranchExists, ws.Branch)
		}
	}
	return m.create(ctx, ws, mdir, spec)
}

func (m *Manager) credentials(ctx context.Context, project, remote string) (Auth, error) {
	if m.o.Credentials == nil {
		return Auth{}, nil
	}
	a, err := m.o.Credentials(ctx, project, remote)
	if err != nil {
		return Auth{}, fmt.Errorf("credential for %s: %w", remote, err)
	}
	return a, nil
}

// syncMirror creates the mirror the first time a remote is used, and
// fetches it otherwise.
func (m *Manager) syncMirror(ctx context.Context, mdir, remote string, auth Auth) error {
	if _, err := os.Stat(mdir); err == nil {
		if _, err := m.git(ctx, mirror, auth, mdir, "fetch", "--quiet", "--prune", "--no-tags", "origin"); err != nil {
			return fmt.Errorf("fetching %s: %w", remote, err)
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(mdir), 0o700); err != nil {
		return err
	}
	// Clone beside it and rename, so a mirror cut off halfway is never
	// mistaken for a whole one.
	tmp := mdir + ".partial"
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	if _, err := m.git(ctx, mirror, auth, filepath.Dir(mdir), "clone", "--quiet", "--bare", "--template=", "--", remote, tmp); err != nil {
		return fmt.Errorf("cloning %s: %w", remote, err)
	}
	// Not --mirror: its fetch would prune Minimill's own refs, which the
	// remote doesn't have. Branches are mirrored; Minimill keeps its own
	// under refs/minimill/.
	if _, err := m.git(ctx, mirror, Auth{}, tmp, "config", "remote.origin.fetch", "+refs/heads/*:refs/heads/*"); err != nil {
		return err
	}
	return os.Rename(tmp, mdir)
}

// base checks the branch to start from, or finds the remote's default.
func (m *Manager) base(ctx context.Context, mdir, base string) (string, error) {
	if base == "" {
		ref, err := m.git(ctx, mirror, Auth{}, mdir, "symbolic-ref", "--quiet", "HEAD")
		if err != nil {
			return "", fmt.Errorf("finding the remote's default branch: %w", err)
		}
		base = strings.TrimPrefix(ref, "refs/heads/")
	} else if !validBranch(base) {
		return "", fmt.Errorf("%w: %q isn't a branch name", workspace.ErrNoBase, base)
	}
	if _, err := m.git(ctx, mirror, Auth{}, mdir, "rev-parse", "--verify", "--quiet", "refs/heads/"+base+"^{commit}"); err != nil {
		return "", fmt.Errorf("%w: %q", workspace.ErrNoBase, base)
	}
	return base, nil
}

func (m *Manager) create(ctx context.Context, ws workspace.Workspace, mdir string, spec workspace.Spec) (workspace.Workspace, error) {
	if spec.Branch == "" {
		return m.clone(ctx, ws, mdir, ws.Base, spec)
	}
	// Continuing a branch on the remote: the PR's, as it is now.
	if _, err := m.git(ctx, mirror, Auth{}, mdir, "rev-parse", "--verify", "--quiet", "refs/heads/"+spec.Branch+"^{commit}"); err != nil {
		return workspace.Workspace{}, fmt.Errorf("the remote has no branch %q to continue: was it deleted?", spec.Branch)
	}
	return m.clone(ctx, ws, mdir, spec.Branch, spec)
}

// validBranch says a branch is one a workspace may continue: a plain
// name, nothing git would read as an option or a range.
func validBranch(b string) bool {
	return b != "" && !strings.HasPrefix(b, "-") && !strings.Contains(b, "..") && !strings.ContainsAny(b, " ~^:?*[\\") &&
		!strings.HasSuffix(b, ".lock") && !strings.HasSuffix(b, "/") && !strings.HasPrefix(b, "/")
}

// clone makes the workspace a clone of the mirror's branch from, on
// ws.Branch: a new branch, or from itself when it's that branch.
func (m *Manager) clone(ctx context.Context, ws workspace.Workspace, mdir, from string, spec workspace.Spec) (workspace.Workspace, error) {
	name, email, err := m.identity(ctx, spec)
	if err != nil {
		return workspace.Workspace{}, err
	}
	ws.UserName, ws.UserEmail = name, email
	parent := filepath.Dir(ws.Path)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return workspace.Workspace{}, err
	}
	tmp := ws.Path + ".partial"
	if err := removeAll(tmp); err != nil {
		return workspace.Workspace{}, err
	}
	// Its own copy of the objects (--no-hardlinks), so nothing done in the
	// clone can reach the mirror's files; no template hooks.
	if _, err := m.git(ctx, untrusted, Auth{}, parent,
		"clone", "--quiet", "--no-hardlinks", "--template=", "--branch", from, "--", mdir, tmp); err != nil {
		_ = removeAll(tmp)
		return workspace.Workspace{}, fmt.Errorf("creating the workspace: %w", err)
	}
	var steps [][]string
	if from != ws.Branch {
		steps = append(steps, []string{"switch", "--quiet", "--create", ws.Branch})
	}
	steps = append(steps, [][]string{
		// Keep the review base even when we cloned a continuing branch.
		{"update-ref", "refs/minimill/base", "refs/remotes/origin/" + ws.Base},
		// A casual git push fails at once. The real protection is that
		// nothing in the clone has credentials.
		{"remote", "remove", "origin"},
		{"config", "user.name", name},
		{"config", "user.email", email},
	}...)
	for _, s := range steps {
		if _, err := m.git(ctx, untrusted, Auth{}, tmp, s...); err != nil {
			_ = removeAll(tmp)
			return workspace.Workspace{}, fmt.Errorf("creating the workspace: %w", err)
		}
	}
	if ws.Head, err = m.git(ctx, untrusted, Auth{}, tmp, "rev-parse", "HEAD"); err != nil {
		return workspace.Workspace{}, err
	}
	if err := os.Rename(tmp, ws.Path); err != nil {
		return workspace.Workspace{}, err
	}
	return ws, nil
}

// Reopen implements workspace.Workspaces.
func (m *Manager) Reopen(ctx context.Context, ws workspace.Workspace) (workspace.Workspace, bool, error) {
	if !strings.Contains(filepath.ToSlash(ws.Path), "/.minimill/workspaces/") || ws.Branch == "" {
		return workspace.Workspace{}, false, fmt.Errorf("%s isn't a Minimill workspace", ws.Path)
	}
	if _, err := os.Stat(ws.Path); err == nil {
		top, err := m.git(ctx, untrusted, Auth{}, ws.Path, "rev-parse", "--show-toplevel")
		if err != nil || realPath(top) != realPath(ws.Path) {
			return workspace.Workspace{}, false, fmt.Errorf("%s isn't a git clone: delete it to start again", ws.Path)
		}
		if ws.Head, err = m.git(ctx, untrusted, Auth{}, ws.Path, "rev-parse", "HEAD"); err != nil {
			return workspace.Workspace{}, false, err
		}
		return ws, false, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return workspace.Workspace{}, false, err
	}
	mdir, err := mirrorDir(m.reposDir, ws.Remote)
	if err != nil {
		return workspace.Workspace{}, false, err
	}
	auth, err := m.credentials(ctx, ws.Project, ws.Remote)
	if err != nil {
		return workspace.Workspace{}, false, err
	}
	unlock := m.lock(mdir)
	defer unlock()
	if err := m.syncMirror(ctx, mdir, ws.Remote, auth); err != nil {
		return workspace.Workspace{}, false, err
	}
	// The pushed branch if the remote has it, otherwise the base.
	from := ws.Branch
	if _, err := m.git(ctx, mirror, Auth{}, mdir, "rev-parse", "--verify", "--quiet", "refs/heads/"+ws.Branch+"^{commit}"); err != nil {
		if ws.Base, err = m.base(ctx, mdir, ws.Base); err != nil {
			return workspace.Workspace{}, false, err
		}
		from = ws.Base
	}
	ws, err = m.clone(ctx, ws, mdir, from, workspace.Spec{Project: ws.Project, UserName: ws.UserName, UserEmail: ws.UserEmail})
	return ws, true, err
}

// identity is the git identity for Minimill's commits: the folder config's,
// or your checkout's, which applies your includeIf rules.
func (m *Manager) identity(ctx context.Context, spec workspace.Spec) (name, email string, err error) {
	name, email = spec.UserName, spec.UserEmail
	if name == "" {
		name = m.gitConfig(ctx, spec.Project, "user.name")
	}
	if email == "" {
		email = m.gitConfig(ctx, spec.Project, "user.email")
	}
	if name == "" || email == "" {
		return "", "", fmt.Errorf("%w: neither the project's settings nor git (user.name and user.email) give them for %s", workspace.ErrNoIdentity, spec.Project)
	}
	return name, email, nil
}

// CheckoutIdentity is the git identity a checkout gives, which applies
// your includeIf rules; empty values when git has none.
func (m *Manager) CheckoutIdentity(ctx context.Context, dir string) (name, email string) {
	return m.gitConfig(ctx, dir, "user.name"), m.gitConfig(ctx, dir, "user.email")
}

func (m *Manager) gitConfig(ctx context.Context, dir, key string) string {
	v, err := m.git(ctx, untrusted, Auth{}, dir, "config", "--get", key)
	if err != nil {
		return ""
	}
	return v
}

// reattach checks an existing workspace: on its branch, at the recorded
// commit, with a clean tree.
func (m *Manager) reattach(ctx context.Context, ws workspace.Workspace, spec workspace.Spec) (workspace.Workspace, error) {
	g := func(args ...string) (string, error) {
		return m.git(ctx, untrusted, Auth{}, ws.Path, args...)
	}
	top, err := g("rev-parse", "--show-toplevel")
	if err != nil || realPath(top) != realPath(ws.Path) {
		return workspace.Workspace{}, fmt.Errorf("%s isn't a git clone: delete it to start again", ws.Path)
	}
	head, err := g("rev-parse", "HEAD")
	if err != nil {
		return workspace.Workspace{}, err
	}
	branch, _ := g("symbolic-ref", "--quiet", "--short", "HEAD")
	status, err := g("status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return workspace.Workspace{}, err
	}
	var problem string
	switch {
	case spec.Head == "":
		// Nothing recorded: an earlier attempt of the run's preparation
		// created it, and no step has run.
	case branch != ws.Branch:
		problem = fmt.Sprintf("is on %q, not %q", branch, ws.Branch)
	case head != spec.Head:
		problem = fmt.Sprintf("is at %s, not the recorded %s", short(head), short(spec.Head))
	case status != "":
		problem = "has uncommitted changes"
	}
	if problem != "" {
		if !spec.Discard {
			return workspace.Workspace{}, fmt.Errorf("workspace %s %s", ws.Path, problem)
		}
		if err := m.Reset(ctx, ws, spec.Head); err != nil {
			return workspace.Workspace{}, err
		}
		head = spec.Head
	}
	ws.Head = head
	if ws.UserName, ws.UserEmail, err = m.identity(ctx, spec); err != nil {
		return workspace.Workspace{}, err
	}
	return ws, nil
}

// Commit implements workspace.Workspaces.
func (m *Manager) Commit(ctx context.Context, ws workspace.Workspace, message string) (string, error) {
	g := func(args ...string) (string, error) {
		return m.git(ctx, untrusted, Auth{}, ws.Path, args...)
	}
	if _, err := g("add", "--all"); err != nil {
		return "", err
	}
	staged, err := g("diff", "--cached", "--name-only")
	if err != nil {
		return "", err
	}
	// A merge with nothing to add still has to be committed to finish it.
	_, merging := g("rev-parse", "--verify", "--quiet", "MERGE_HEAD")
	if staged != "" || merging == nil {
		if _, err := g("commit", "--quiet", "--no-verify", "--message", message); err != nil {
			return "", err
		}
	}
	// Agents may have committed on their own; HEAD is what the step left.
	return g("rev-parse", "HEAD")
}

// Merge implements workspace.Workspaces. The base goes into the mirror first, then into the clone by
// a fetch run inside it, so the clone never has credentials.
func (m *Manager) Merge(ctx context.Context, ws workspace.Workspace) (workspace.MergeResult, error) {
	mdir, err := mirrorDir(m.reposDir, ws.Remote)
	if err != nil {
		return workspace.MergeResult{}, err
	}
	auth, err := m.credentials(ctx, ws.Project, ws.Remote)
	if err != nil {
		return workspace.MergeResult{}, err
	}
	unlock := m.lock(mdir)
	defer unlock()
	if err := m.syncMirror(ctx, mdir, ws.Remote, auth); err != nil {
		return workspace.MergeResult{}, err
	}
	if _, err := m.base(ctx, mdir, ws.Base); err != nil {
		return workspace.MergeResult{}, err
	}
	g := func(args ...string) (string, error) { return m.git(ctx, untrusted, Auth{}, ws.Path, args...) }
	const ref = "refs/minimill/base"
	if _, err := g("fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--", mdir, "+refs/heads/"+ws.Base+":"+ref); err != nil {
		return workspace.MergeResult{}, fmt.Errorf("fetching %s: %w", ws.Base, err)
	}
	// Exit 1 means conflicts; the files say which.
	_, mergeErr := g("merge", "--quiet", "--no-commit", "--no-ff", ref)
	out, err := g("diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return workspace.MergeResult{}, err
	}
	if out == "" {
		if mergeErr != nil {
			return workspace.MergeResult{}, fmt.Errorf("merging %s: %w", ws.Base, mergeErr)
		}
		return workspace.MergeResult{Clean: true}, nil
	}
	return workspace.MergeResult{Conflicts: strings.Split(out, "\n")}, nil
}

// Diff implements workspace.Workspaces. The working tree is diffed through
// a throwaway index, so new files show up and the agent's own index is
// left alone. External diff tools and textconv filters don't run.
func (m *Manager) Diff(ctx context.Context, ws workspace.Workspace, from, to string) (string, error) {
	if !validCommit.MatchString(from) || (to != "" && !validCommit.MatchString(to)) {
		return "", fmt.Errorf("diff %q..%q: not commit ids", from, to)
	}
	flags := []string{"diff", "--no-color", "--no-ext-diff", "--no-textconv", "--find-renames"}
	if to != "" {
		return m.git(ctx, untrusted, Auth{}, ws.Path, append(flags, from, to, "--")...)
	}
	tmp, err := os.MkdirTemp("", "minimill-diff-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	index := []string{"GIT_INDEX_FILE=" + filepath.Join(tmp, "index")}
	for _, args := range [][]string{{"read-tree", "HEAD"}, {"add", "--all"}} {
		if _, err := m.gitWith(ctx, untrusted, Auth{}, index, ws.Path, args...); err != nil {
			return "", err
		}
	}
	return m.gitWith(ctx, untrusted, Auth{}, index, ws.Path, append(flags, "--cached", from, "--")...)
}

// Reset implements workspace.Workspaces.
func (m *Manager) Reset(ctx context.Context, ws workspace.Workspace, commit string) error {
	if !validCommit.MatchString(commit) {
		return fmt.Errorf("%q isn't a commit id", commit)
	}
	for _, args := range [][]string{
		// Back on the branch, whatever the agent switched to.
		{"checkout", "--quiet", "--force", "-B", ws.Branch, commit},
		// Untracked files that aren't gitignored, nested repos included;
		// gitignored ones (dependencies, build caches) stay.
		{"clean", "--quiet", "--force", "--force", "-d"},
	} {
		if _, err := m.git(ctx, untrusted, Auth{}, ws.Path, args...); err != nil {
			return fmt.Errorf("resetting the workspace: %w", err)
		}
	}
	return nil
}

// Push implements workspace.Workspaces. The
// workspace's per-step commits stay local: the remote gets one commit with
// the branch's tree, on top of what Minimill pushed before or, the first
// time, the base.
func (m *Manager) Push(ctx context.Context, ws workspace.Workspace, spec workspace.PushSpec) (workspace.PushResult, error) {
	if spec.Commit != "" && !validCommit.MatchString(spec.Commit) {
		return workspace.PushResult{}, fmt.Errorf("%q isn't a commit id", spec.Commit)
	}
	if ws.UserName == "" || ws.UserEmail == "" {
		return workspace.PushResult{}, errors.New("the workspace has no git identity")
	}
	message := spec.Message
	if message == "" {
		message = "Changes from Minimill (" + ws.Branch + ")"
	}
	mdir, err := mirrorDir(m.reposDir, ws.Remote)
	if err != nil {
		return workspace.PushResult{}, err
	}
	auth, err := m.credentials(ctx, ws.Project, ws.Remote)
	if err != nil {
		return workspace.PushResult{}, err
	}
	unlock := m.lock(mdir)
	defer unlock()
	g := func(args ...string) (string, error) { return m.git(ctx, mirror, Auth{}, mdir, args...) }
	opt := func(ref string) string { v, _ := g("rev-parse", "--verify", "--quiet", ref+"^{commit}"); return v }

	// The remote as it is now: the branch may have moved since.
	if err := m.syncMirror(ctx, mdir, ws.Remote, auth); err != nil {
		return workspace.PushResult{}, err
	}
	// The mirror fetches from the clone: no credentials, and none of the
	// clone's hooks (git passes -c on to upload-pack).
	incoming := "refs/minimill/incoming/" + ws.Branch
	if _, err := m.git(ctx, untrusted, Auth{}, mdir, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head",
		"--", ws.Path, "+refs/heads/"+ws.Branch+":"+incoming); err != nil {
		return workspace.PushResult{}, fmt.Errorf("fetching from the workspace: %w", err)
	}
	tip := opt(incoming)
	if tip == "" {
		return workspace.PushResult{}, errors.New("the workspace's branch has no commit")
	}
	if spec.Commit != "" && tip != spec.Commit {
		return workspace.PushResult{}, fmt.Errorf("%w: the workspace's branch is at %s, not the recorded %s; nothing was pushed", workspace.ErrConflict, short(tip), short(spec.Commit))
	}

	// What to build on: the commit Minimill pushed last, or the base the
	// first time (or after the remote branch was deleted).
	remoteTip, lastPushed := opt("refs/heads/"+ws.Branch), opt("refs/minimill/pushed/"+ws.Branch)
	parent := lastPushed
	// A workspace that continues a branch was cloned from the remote's
	// tip: whatever's there, a human's commits too, is under its work,
	// so it builds on that.
	if ws.Continues && remoteTip != "" {
		if _, err := g("merge-base", "--is-ancestor", remoteTip, tip); err != nil {
			// Our own push, cut off before it was recorded: its parent is
			// under our work, and its tree is ours.
			if p, _ := g("rev-parse", remoteTip+"^"); p != "" {
				_, under := g("merge-base", "--is-ancestor", p, tip)
				rt, _ := g("rev-parse", remoteTip+"^{tree}")
				tt, _ := g("rev-parse", tip+"^{tree}")
				if under == nil && rt == tt {
					return m.recordPush(ctx, mdir, ws, remoteTip, true)
				}
			}
			// Pushed to since this workspace was cloned: building on it
			// would drop that work.
			return workspace.PushResult{}, fmt.Errorf("%w: %s moved since this run started (it's at %s); nothing was pushed", workspace.ErrConflict, ws.Branch, short(remoteTip))
		}
		parent, lastPushed = remoteTip, remoteTip
	}
	if remoteTip == "" || lastPushed == "" {
		if parent, err = g("merge-base", tip, "refs/heads/"+ws.Base); err != nil {
			return workspace.PushResult{}, fmt.Errorf("the workspace's branch doesn't start from %s: %w", ws.Base, err)
		}
	}
	tree, err := g("rev-parse", tip+"^{tree}")
	if err != nil {
		return workspace.PushResult{}, err
	}
	// Deterministic: the same work on the same parent gives the same
	// commit, so a push retried after a crash recognizes its own commit.
	date, err := g("log", "-1", "--format=%cI", tip)
	if err != nil {
		return workspace.PushResult{}, err
	}
	// A merge of the base into the branch (git.merge) has the base's side
	// as a second parent, so the pushed commit is a merge commit too.
	parents := []string{"-p", parent}
	merged, err := m.mergedBase(ctx, mdir, ws.Base, parent, tip)
	if err != nil {
		return workspace.PushResult{}, err
	}
	if len(merged) > 0 {
		if out, _ := g("grep", "-l", "-I", "-E", "^(<<<<<<<|>>>>>>>) ", tip); out != "" {
			return workspace.PushResult{}, fmt.Errorf("%w in:\n%s\nnothing was pushed", workspace.ErrConflictMarkers, out)
		}
		for _, c := range merged {
			parents = append(parents, "-p", c)
		}
	}
	squash, err := m.gitWith(ctx, mirror, Auth{}, []string{
		"GIT_AUTHOR_NAME=" + ws.UserName, "GIT_AUTHOR_EMAIL=" + ws.UserEmail, "GIT_AUTHOR_DATE=" + date,
		"GIT_COMMITTER_NAME=" + ws.UserName, "GIT_COMMITTER_EMAIL=" + ws.UserEmail, "GIT_COMMITTER_DATE=" + date,
	}, mdir, append(append([]string{"commit-tree", tree}, parents...), "-m", message)...)
	if err != nil {
		return workspace.PushResult{}, err
	}
	switch remoteTip {
	case squash: // pushed before, cut off before it was recorded
		return m.recordPush(ctx, mdir, ws, squash, true)
	case "", lastPushed:
	default:
		return workspace.PushResult{}, fmt.Errorf("%w: someone else pushed to %s (it's at %s); nothing was pushed", workspace.ErrConflict, ws.Branch, short(remoteTip))
	}
	if pt, _ := g("rev-parse", parent+"^{tree}"); pt == tree {
		if remoteTip == "" {
			return workspace.PushResult{}, fmt.Errorf("%w: the workspace has no changes from %s", workspace.ErrNothingToPush, ws.Base)
		}
		return workspace.PushResult{Commit: remoteTip, UpToDate: true}, nil
	}
	if _, err := m.git(ctx, mirror, auth, mdir, "push", "--quiet", "--no-verify", "origin", squash+":refs/heads/"+ws.Branch); err != nil {
		return workspace.PushResult{}, fmt.Errorf("pushing %s: %w", ws.Branch, err)
	}
	return m.recordPush(ctx, mdir, ws, squash, false)
}

// mergedBase returns the commits of the base branch that the work between
// parent and tip merged in, other than what parent already has. Merges
// whose second parent isn't on the base are ignored.
func (m *Manager) mergedBase(ctx context.Context, mdir, base, parent, tip string) ([]string, error) {
	g := func(args ...string) (string, error) { return m.git(ctx, mirror, Auth{}, mdir, args...) }
	out, err := g("rev-list", "--merges", "--parents", parent+".."+tip)
	if err != nil || out == "" {
		return nil, err
	}
	var res []string
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		for _, c := range f[2:] {
			if _, err := g("merge-base", "--is-ancestor", c, "refs/heads/"+base); err != nil {
				continue
			}
			if _, err := g("merge-base", "--is-ancestor", c, parent); err == nil || slices.Contains(res, c) {
				continue
			}
			res = append(res, c)
		}
	}
	return res, nil
}

// recordPush keeps the pushed commit in the mirror, so the next push
// builds on it.
func (m *Manager) recordPush(ctx context.Context, mdir string, ws workspace.Workspace, commit string, upToDate bool) (workspace.PushResult, error) {
	if _, err := m.git(ctx, mirror, Auth{}, mdir, "update-ref", "refs/minimill/pushed/"+ws.Branch, commit); err != nil {
		return workspace.PushResult{}, err
	}
	return workspace.PushResult{Commit: commit, UpToDate: upToDate}, nil
}

// Unpushed implements workspace.Workspaces. Pushes are squashed, so
// "pushed" means the branch's tree is the one Minimill last pushed. A
// workspace that was never pushed has nothing to lose when its tree is
// still the one it started with (ws.Head).
func (m *Manager) Unpushed(ctx context.Context, ws workspace.Workspace) (string, error) {
	if !strings.Contains(filepath.ToSlash(ws.Path), "/.minimill/workspaces/") {
		return "", fmt.Errorf("%s isn't a Minimill workspace", ws.Path)
	}
	if _, err := os.Stat(ws.Path); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	g := func(args ...string) (string, error) { return m.git(ctx, untrusted, Auth{}, ws.Path, args...) }
	status, err := g("status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return "", err
	}
	if status != "" {
		return "uncommitted changes", nil
	}
	tree, err := g("rev-parse", "HEAD^{tree}")
	if err != nil {
		return "", err
	}
	const lost = "commits that were never pushed"
	if ws.Remote != "" {
		if mdir, err := mirrorDir(m.reposDir, ws.Remote); err == nil {
			if _, err := os.Stat(mdir); err == nil {
				unlock := m.lock(mdir)
				defer unlock()
				if pushed, err := m.git(ctx, mirror, Auth{}, mdir, "rev-parse", "--verify", "--quiet", "refs/minimill/pushed/"+ws.Branch+"^{tree}"); err == nil {
					if pushed == tree {
						return "", nil
					}
					return lost, nil
				}
			}
		}
	}
	if start, err := g("rev-parse", "--verify", "--quiet", ws.Head+"^{tree}"); err == nil && start == tree {
		return "", nil
	}
	return lost, nil
}

// Release implements workspace.Workspaces.
func (m *Manager) Release(ctx context.Context, ws workspace.Workspace) error {
	if !strings.Contains(filepath.ToSlash(ws.Path), "/.minimill/workspaces/") {
		return fmt.Errorf("%s isn't a Minimill workspace", ws.Path)
	}
	if err := removeAll(ws.Path); err != nil {
		return fmt.Errorf("deleting the workspace: %w", err)
	}
	if ws.Remote == "" {
		return nil
	}
	mdir, err := mirrorDir(m.reposDir, ws.Remote)
	if err != nil {
		return err
	}
	if _, err := os.Stat(mdir); err != nil {
		return nil
	}
	unlock := m.lock(mdir)
	defer unlock()
	for _, ref := range []string{"refs/minimill/pushed/" + ws.Branch, "refs/minimill/incoming/" + ws.Branch} {
		if _, err := m.git(ctx, mirror, Auth{}, mdir, "update-ref", "-d", ref); err != nil {
			return err
		}
	}
	return nil
}

var validCommit = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// removeAll deletes a tree, including read-only folders some tools create
// (Go's module cache, for one).
func removeAll(p string) error {
	if err := os.RemoveAll(p); err == nil {
		return nil
	}
	_ = filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(path, 0o700)
		}
		return nil
	})
	return os.RemoveAll(p)
}
