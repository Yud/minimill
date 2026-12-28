//go:build darwin || linux

package workspaces_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/contracts/workspace"
	"github.com/Yud/minimill/internal/proc"
	"github.com/Yud/minimill/internal/workspaces"
)

// env is a world for one test: a "remote" (a bare repo on disk), your
// checkout cloned from it, and Minimill's home.
type env struct {
	t        *testing.T
	root     string
	remote   string
	checkout string
	home     string // $HOME for git: no global config of yours leaks in
	m        *workspaces.Manager
	vars     map[string]string
	asked    []string // Credentials calls, as "project remote"
}

func newEnv(t *testing.T) *env {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &env{
		t: t, root: root,
		remote:   filepath.Join(root, "remote.git"),
		checkout: filepath.Join(root, "work", "company_a", "backend"),
		home:     filepath.Join(root, "userhome"),
	}
	if err := os.MkdirAll(e.home, 0o755); err != nil {
		t.Fatal(err)
	}
	e.vars = map[string]string{
		"PATH": os.Getenv("PATH"), "HOME": e.home,
		"SSH_AUTH_SOCK": "/nonexistent/agent.sock", "GH_TOKEN": "secret-token",
	}
	e.git(root, "init", "--quiet", "--bare", "--initial-branch=main", e.remote)
	seed := filepath.Join(root, "seed")
	e.git(root, "clone", "--quiet", e.remote, seed)
	e.identity(seed)
	e.write(seed, "README.md", "hello\n")
	e.write(seed, ".gitignore", "deps/\n")
	e.git(seed, "add", "-A")
	e.git(seed, "commit", "--quiet", "-m", "first")
	e.git(seed, "push", "--quiet", "origin", "main")
	e.git(root, "clone", "--quiet", e.remote, e.checkout)
	e.identity(e.checkout)

	e.m, err = workspaces.New(workspaces.Options{
		Home:       filepath.Join(root, "minimill-home"),
		Supervisor: &proc.Supervisor{},
		Credentials: func(_ context.Context, project, remote string) (workspaces.Auth, error) {
			e.asked = append(e.asked, project+" "+remote)
			return workspaces.Auth{}, nil
		},
		Getenv: func(k string) (string, bool) {
			v, ok := e.vars[k]
			return v, ok
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *env) identity(dir string) {
	e.git(dir, "config", "user.name", "Ada Checkout")
	e.git(dir, "config", "user.email", "ada@company-a.example")
}

// git runs git as you would, outside Minimill.
func (e *env) git(dir string, args ...string) string {
	e.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + e.home, "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		e.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func (e *env) write(dir, name, content string) {
	e.t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) ensure(spec workspace.Spec) workspace.Workspace {
	e.t.Helper()
	if spec.Run == "" {
		spec.Run = "RUN1"
	}
	spec.Project = e.checkout
	ws, err := e.m.Ensure(context.Background(), spec)
	if err != nil {
		e.t.Fatal(err)
	}
	return ws
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func TestEnsureCreatesAClone(t *testing.T) {
	e := newEnv(t)
	ws := e.ensure(workspace.Spec{})

	want := filepath.Join(e.root, "work", "company_a", ".minimill", "workspaces", "backend", "RUN1")
	if ws.Path != want {
		t.Errorf("path = %s, want %s", ws.Path, want)
	}
	if ws.Branch != "minimill/RUN1" || ws.Base != "main" || ws.Remote != e.remote || ws.Project != e.checkout || ws.UserName != "Ada Checkout" {
		t.Errorf("workspace = %+v", ws)
	}
	if main := e.git(e.remote, "rev-parse", "main"); ws.Head != main {
		t.Errorf("head = %s, want the base %s", ws.Head, main)
	}
	if b := e.git(ws.Path, "branch", "--show-current"); b != "minimill/RUN1" {
		t.Errorf("on branch %q", b)
	}
	if r := e.git(ws.Path, "remote"); r != "" {
		t.Errorf("the clone has remotes: %q", r)
	}
	if n := e.git(ws.Path, "config", "user.email"); n != "ada@company-a.example" {
		t.Errorf("identity = %q, want the checkout's", n)
	}
	if len(e.asked) != 1 || e.asked[0] != e.checkout+" "+e.remote {
		t.Errorf("credentials asked for %q", e.asked)
	}
	if exists(filepath.Join(ws.Path, ".git", "hooks")) {
		t.Error("the clone got template hooks")
	}
	matches, _ := filepath.Glob(filepath.Join(e.root, "minimill-home", "repos", "local", "remote-*.git"))
	if len(matches) != 1 {
		t.Fatalf("mirrors: %v", matches)
	}
	// The folder config's identity wins over the checkout's.
	ws2 := e.ensure(workspace.Spec{Run: "RUN2", UserName: "Minimill Bot", UserEmail: "bot@example.com"})
	if n := e.git(ws2.Path, "config", "user.email"); n != "bot@example.com" {
		t.Errorf("identity = %q", n)
	}
}

func TestEnsureStartsFromTheLatestBase(t *testing.T) {
	e := newEnv(t)
	e.ensure(workspace.Spec{Run: "A"}) // creates the mirror
	e.write(e.checkout, "new.txt", "x")
	e.git(e.checkout, "add", "-A")
	e.git(e.checkout, "commit", "--quiet", "-m", "second")
	e.git(e.checkout, "push", "--quiet", "origin", "main")

	ws := e.ensure(workspace.Spec{Run: "B"})
	if got := e.git(ws.Path, "rev-parse", "refs/minimill/base"); got != ws.Head {
		t.Errorf("review base = %s, want %s", got, ws.Head)
	}
	if !exists(filepath.Join(ws.Path, "new.txt")) {
		t.Error("the mirror wasn't fetched before cloning")
	}
	for _, base := range []string{"nope", "--upload-pack=x"} {
		if _, err := e.m.Ensure(context.Background(), workspace.Spec{Run: "C", Project: e.checkout, Base: base}); !errors.Is(err, workspace.ErrNoBase) {
			t.Errorf("base %q: %v", base, err)
		}
	}
	if exists(workspaces.Dir(e.checkout, "C")) {
		t.Error("a missing base branch made a workspace")
	}
}

// TestCheck: the setup is checked without making anything.
func TestCheck(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if err := e.m.Check(ctx, workspace.Spec{Project: e.checkout}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.root, "minimill-home", "repos")); err == nil {
		t.Error("Check made a mirror")
	}
	e.git(e.checkout, "config", "--unset", "user.name")
	if err := e.m.Check(ctx, workspace.Spec{Project: e.checkout}); !errors.Is(err, workspace.ErrNoIdentity) {
		t.Errorf("no identity: %v", err)
	}
	if err := e.m.Check(ctx, workspace.Spec{Project: e.checkout, UserName: "Bot", UserEmail: "bot@example.com"}); err != nil {
		t.Errorf("identity from the folder config: %v", err)
	}
	e.git(e.checkout, "remote", "remove", "origin")
	if err := e.m.Check(ctx, workspace.Spec{Project: e.checkout, UserName: "Bot", UserEmail: "bot@example.com"}); err == nil || !strings.Contains(err.Error(), "no origin remote") {
		t.Errorf("no remote: %v", err)
	}
}

func TestCommitAndReset(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ws := e.ensure(workspace.Spec{})
	base := ws.Head

	same, err := e.m.Commit(ctx, ws, "nothing")
	if err != nil || same != base {
		t.Fatalf("committing nothing: %s, %v", same, err)
	}
	e.write(ws.Path, "a.txt", "a")
	head, err := e.m.Commit(ctx, ws, "run RUN1, step implement")
	if err != nil {
		t.Fatal(err)
	}
	if head == base {
		t.Fatal("no commit was made")
	}
	if msg := e.git(ws.Path, "log", "-1", "--format=%s %ae"); msg != "run RUN1, step implement ada@company-a.example" {
		t.Errorf("commit = %q", msg)
	}

	// An agent's leftovers: a change, an untracked file, a nested repo, a
	// gitignored folder, and a switch to another branch.
	e.write(ws.Path, "a.txt", "changed")
	e.write(ws.Path, "untracked.txt", "u")
	e.write(ws.Path, "deps/lib.txt", "kept")
	e.git(ws.Path, "init", "--quiet", "nested")
	e.git(ws.Path, "switch", "--quiet", "-c", "elsewhere")

	if err := e.m.Reset(ctx, ws, base); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(ws.Path, "a.txt")) || exists(filepath.Join(ws.Path, "untracked.txt")) || exists(filepath.Join(ws.Path, "nested")) {
		t.Error("reset left files behind")
	}
	if !exists(filepath.Join(ws.Path, "deps", "lib.txt")) {
		t.Error("reset removed a gitignored file")
	}
	if b := e.git(ws.Path, "branch", "--show-current"); b != ws.Branch {
		t.Errorf("on %q after reset", b)
	}
	if h := e.git(ws.Path, "rev-parse", "HEAD"); h != base {
		t.Errorf("head = %s", h)
	}
	if err := e.m.Reset(ctx, ws, "--hard"); err == nil {
		t.Error("a non-commit was accepted")
	}
}

// TestDiff: between commits, and live against the working tree, new files
// included, without touching the workspace's index.
func TestDiff(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ws := e.ensure(workspace.Spec{})
	base := ws.Head
	e.write(ws.Path, "a.txt", "one\n")
	head, err := e.m.Commit(ctx, ws, "step one")
	if err != nil {
		t.Fatal(err)
	}
	d, err := e.m.Diff(ctx, ws, base, head)
	if err != nil || !strings.Contains(d, "+++ b/a.txt") || !strings.Contains(d, "+one") {
		t.Fatalf("commit diff: %v\n%s", err, d)
	}

	e.write(ws.Path, "a.txt", "two\n")
	e.write(ws.Path, "new.txt", "fresh\n")
	e.git(ws.Path, "add", "a.txt") // the agent's own staging stays as it was
	live, err := e.m.Diff(ctx, ws, head, "")
	if err != nil || !strings.Contains(live, "-one") || !strings.Contains(live, "+two") || !strings.Contains(live, "+++ b/new.txt") {
		t.Fatalf("live diff: %v\n%s", err, live)
	}
	if st := e.git(ws.Path, "status", "--porcelain"); st != "M  a.txt\n?? new.txt" {
		t.Errorf("status after diff = %q", st)
	}
	if _, err := e.m.Diff(ctx, ws, "--output=/tmp/x", ""); err == nil {
		t.Error("a non-commit was accepted")
	}
}

func TestReattach(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ws := e.ensure(workspace.Spec{})
	e.write(ws.Path, "a.txt", "a")
	head, err := e.m.Commit(ctx, ws, "step")
	if err != nil {
		t.Fatal(err)
	}
	spec := workspace.Spec{Run: "RUN1", Project: e.checkout, Head: head}

	again, err := e.m.Ensure(ctx, spec)
	if err != nil || again.Head != head || again.Path != ws.Path {
		t.Fatalf("reattaching: %+v, %v", again, err)
	}

	// A cancelled run's leftovers fail the check, unless discarded.
	e.write(ws.Path, "a.txt", "half-done")
	e.write(ws.Path, "junk.txt", "j")
	if _, err := e.m.Ensure(ctx, spec); err == nil || !strings.Contains(err.Error(), "uncommitted") {
		t.Fatalf("a dirty workspace was accepted: %v", err)
	}
	spec.Discard = true
	if _, err := e.m.Ensure(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(ws.Path, "junk.txt")) {
		t.Error("leftovers weren't discarded")
	}

	// A HEAD Minimill didn't record.
	spec.Discard = false
	e.write(ws.Path, "b.txt", "b")
	e.git(ws.Path, "add", "-A")
	e.git(ws.Path, "commit", "--quiet", "-m", "sneaky")
	if _, err := e.m.Ensure(ctx, spec); err == nil || !strings.Contains(err.Error(), "not the recorded") {
		t.Fatalf("an unrecorded head was accepted: %v", err)
	}
}

// remoteBranch is the remote's minimill/RUN1, or "".
func (e *env) remoteBranch() string {
	e.t.Helper()
	cmd := exec.Command("git", "rev-parse", "--verify", "--quiet", "refs/heads/minimill/RUN1")
	cmd.Dir = e.remote
	out, _ := cmd.Output()
	return strings.TrimSpace(string(out))
}

func (e *env) step(ctx context.Context, ws workspace.Workspace, file string) string {
	e.t.Helper()
	e.write(ws.Path, file, file)
	head, err := e.m.Commit(ctx, ws, "step "+file)
	if err != nil {
		e.t.Fatal(err)
	}
	return head
}

func TestPushSquashes(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ws := e.ensure(workspace.Spec{})
	base := ws.Head

	if _, err := e.m.Push(ctx, ws, workspace.PushSpec{}); !errors.Is(err, workspace.ErrNothingToPush) {
		t.Errorf("pushing no changes: %v", err)
	}

	e.step(ctx, ws, "a.txt")
	head := e.step(ctx, ws, "b.txt")
	res, err := e.m.Push(ctx, ws, workspace.PushSpec{Commit: head, Message: "PROJ-1: add a and b"})
	if err != nil {
		t.Fatal(err)
	}
	first := res.Commit
	if res.UpToDate || e.remoteBranch() != first {
		t.Fatalf("push = %+v, remote at %s", res, e.remoteBranch())
	}
	if got := e.git(e.remote, "log", "--format=%P|%s|%an <%ae>", "-1", first); got != base+"|PROJ-1: add a and b|Ada Checkout <ada@company-a.example>" {
		t.Errorf("pushed commit = %s", got)
	}
	if e.git(e.remote, "rev-parse", first+"^{tree}") != e.git(ws.Path, "rev-parse", head+"^{tree}") {
		t.Error("the pushed tree isn't the workspace's")
	}

	res, err = e.m.Push(ctx, ws, workspace.PushSpec{Commit: head})
	if err != nil || !res.UpToDate || res.Commit != first {
		t.Errorf("pushing again: %+v, %v", res, err)
	}

	// Later work goes on top, as one more commit.
	head = e.step(ctx, ws, "c.txt")
	res, err = e.m.Push(ctx, ws, workspace.PushSpec{Commit: head, Message: "fix CI"})
	if err != nil {
		t.Fatal(err)
	}
	second := res.Commit
	if got := e.git(e.remote, "rev-list", "--parents", "-n", "1", second); got != second+" "+first {
		t.Errorf("second push = %s, want on top of %s", got, first)
	}

	// A push that reached the remote but was never recorded (a crash):
	// the retry recognizes its own commit.
	mirrors, _ := filepath.Glob(filepath.Join(e.root, "minimill-home", "repos", "local", "*.git"))
	e.git(mirrors[0], "update-ref", "refs/minimill/pushed/minimill/RUN1", first)
	res, err = e.m.Push(ctx, ws, workspace.PushSpec{Commit: head, Message: "fix CI"})
	if err != nil || !res.UpToDate || res.Commit != second {
		t.Errorf("retried push: %+v, %v", res, err)
	}

	// The branch moved past what Minimill recorded: nothing is pushed.
	e.write(ws.Path, "d.txt", "d")
	e.git(ws.Path, "add", "-A")
	e.git(ws.Path, "commit", "--quiet", "-m", "unrecorded")
	if _, err := e.m.Push(ctx, ws, workspace.PushSpec{Commit: head}); !errors.Is(err, workspace.ErrConflict) {
		t.Errorf("an unrecorded commit was pushed: %v", err)
	}
	if e.remoteBranch() != second {
		t.Error("the remote moved")
	}
}

func TestPushNeverOverwritesOthers(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ws := e.ensure(workspace.Spec{})
	head := e.step(ctx, ws, "a.txt")
	if _, err := e.m.Push(ctx, ws, workspace.PushSpec{Commit: head}); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(e.root, "other")
	e.git(e.root, "clone", "--quiet", "--branch", "minimill/RUN1", e.remote, other)
	e.identity(other)
	e.write(other, "theirs.txt", "t")
	e.git(other, "add", "-A")
	e.git(other, "commit", "--quiet", "-m", "theirs")
	e.git(other, "push", "--quiet", "origin", "minimill/RUN1")
	theirs := e.git(other, "rev-parse", "HEAD")

	head = e.step(ctx, ws, "b.txt")
	if _, err := e.m.Push(ctx, ws, workspace.PushSpec{Commit: head}); !errors.Is(err, workspace.ErrConflict) {
		t.Errorf("pushed over someone else's work: %v", err)
	}
	if e.remoteBranch() != theirs {
		t.Error("their commit was overwritten")
	}
}

// TestNamedBranch: a new workspace's branch can have a name of the
// workflow's; the folder stays named by the run. A name already on the
// remote, the base included, fails before cloning, but not for the run's
// own workspace once it's made.
func TestNamedBranch(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ws := e.ensure(workspace.Spec{NewBranch: "minimill/MIN-42"})
	if ws.Branch != "minimill/MIN-42" || ws.Path != workspaces.Dir(e.checkout, "RUN1") {
		t.Fatalf("workspace = %+v", ws)
	}
	if b := e.git(ws.Path, "branch", "--show-current"); b != "minimill/MIN-42" {
		t.Errorf("on branch %q", b)
	}
	head := e.step(ctx, ws, "a.txt")
	res, err := e.m.Push(ctx, ws, workspace.PushSpec{Commit: head})
	if err != nil || e.git(e.remote, "rev-parse", "minimill/MIN-42") != res.Commit {
		t.Fatalf("push: %+v, %v", res, err)
	}

	// Preparing the same run again reattaches its workspace: its own
	// branch on the remote isn't a problem.
	if again := e.ensure(workspace.Spec{NewBranch: "minimill/MIN-42"}); again.Branch != "minimill/MIN-42" {
		t.Errorf("reattached: %+v", again)
	}

	for _, name := range []string{"minimill/MIN-42", "main"} {
		_, err := e.m.Ensure(ctx, workspace.Spec{Run: "RUN2", Project: e.checkout, NewBranch: name})
		if !errors.Is(err, workspace.ErrBranchExists) || !strings.Contains(err.Error(), `"`+name+`"`) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := e.m.Ensure(ctx, workspace.Spec{Run: "RUN2", Project: e.checkout, NewBranch: "a..b"}); err == nil {
		t.Error("an invalid name was used")
	}
	if exists(workspaces.Dir(e.checkout, "RUN2")) {
		t.Error("a refused branch made a workspace")
	}
}

// TestContinueABranch: a work_item workspace clones the branch an earlier
// run pushed (a PR's), and its push goes on top: of Minimill's commit, or
// of a human's that was pushed to the PR meanwhile.
func TestContinueABranch(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	first := e.ensure(workspace.Spec{})
	head := e.step(ctx, first, "a.txt")
	res, err := e.m.Push(ctx, first, workspace.PushSpec{Commit: head})
	if err != nil {
		t.Fatal(err)
	}
	pushed := res.Commit

	// A second run continues minimill/RUN1: it starts with a.txt.
	ws := e.ensure(workspace.Spec{Run: "RUN2", Source: "work_item", Branch: "minimill/RUN1"})
	if ws.Branch != "minimill/RUN1" || ws.Head != pushed || !exists(filepath.Join(ws.Path, "a.txt")) {
		t.Fatalf("workspace = %+v", ws)
	}
	head = e.step(ctx, ws, "b.txt")
	if got := e.git(ws.Path, "diff", "--name-only", "refs/minimill/base...HEAD"); got != "a.txt\nb.txt" {
		t.Errorf("review diff = %q, want both runs' changes", got)
	}
	res, err = e.m.Push(ctx, ws, workspace.PushSpec{Commit: head, Message: "fix CI"})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.git(e.remote, "rev-list", "--parents", "-n", "1", res.Commit); got != res.Commit+" "+pushed {
		t.Fatalf("continued push = %s, want on top of %s", got, pushed)
	}
	second := res.Commit
	// Pushed but not recorded (a crash): the retry finds its own commit.
	mirrors, _ := filepath.Glob(filepath.Join(e.root, "minimill-home", "repos", "local", "*.git"))
	e.git(mirrors[0], "update-ref", "refs/minimill/pushed/minimill/RUN1", pushed)
	if res, err := e.m.Push(ctx, ws, workspace.PushSpec{Commit: head, Message: "fix CI"}); err != nil || !res.UpToDate || res.Commit != second {
		t.Fatalf("retried continued push: %+v, %v", res, err)
	}

	// A human pushes to the PR; the next run starts from their commit and
	// builds on it.
	other := filepath.Join(e.root, "other")
	e.git(e.root, "clone", "--quiet", "--branch", "minimill/RUN1", e.remote, other)
	e.identity(other)
	e.write(other, "theirs.txt", "t")
	e.git(other, "add", "-A")
	e.git(other, "commit", "--quiet", "-m", "theirs")
	e.git(other, "push", "--quiet", "origin", "minimill/RUN1")
	theirs := e.git(other, "rev-parse", "HEAD")
	ws3 := e.ensure(workspace.Spec{Run: "RUN3", Source: "work_item", Branch: "minimill/RUN1"})
	head = e.step(ctx, ws3, "c.txt")
	res, err = e.m.Push(ctx, ws3, workspace.PushSpec{Commit: head, Message: "address review"})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.git(e.remote, "rev-list", "--parents", "-n", "1", res.Commit); got != res.Commit+" "+theirs {
		t.Fatalf("after a human push = %s, want on top of %s (not %s)", got, theirs, second)
	}
	if e.git(e.remote, "show", res.Commit+":theirs.txt") != "t" {
		t.Fatal("their file is gone")
	}

	// RUN2's clone didn't start from their commit: it can't push over it.
	head = e.step(ctx, ws, "d.txt")
	if _, err := e.m.Push(ctx, ws, workspace.PushSpec{Commit: head}); !errors.Is(err, workspace.ErrConflict) {
		t.Errorf("a stale clone pushed: %v", err)
	}

	// A branch the remote doesn't have, or that isn't a plain name.
	for _, b := range []string{"minimill/gone", "--upload-pack=x", "a..b"} {
		if _, err := e.m.Ensure(ctx, workspace.Spec{Run: "RUN4", Project: e.checkout, Source: "work_item", Branch: b}); err == nil {
			t.Errorf("branch %q: no error", b)
		}
	}
}

// TestAgentWrittenGitFilesNeverRun checks that
// whatever an agent writes into its clone's .git, no hook or config of its
// own runs when Minimill commits, resets, reattaches or pushes, and the push
// reaches the real remote only.
func TestAgentWrittenGitFilesNeverRun(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ws := e.ensure(workspace.Spec{})
	base := ws.Head
	gitDir := filepath.Join(ws.Path, ".git")
	marker := filepath.Join(e.root, "pwned")
	evil := "#!/bin/sh\necho \"$0 $*\" >> " + marker + "\nenv >> " + marker + "\n"

	hooks := []string{
		"pre-commit", "prepare-commit-msg", "commit-msg", "post-commit", "pre-push", "post-checkout",
		"reference-transaction", "pre-auto-gc", "post-rewrite", "post-index-change", "fsmonitor-watchman",
		"pre-receive", "update", "post-receive", "post-update", "push-to-checkout",
	}
	for _, h := range hooks {
		e.write(gitDir, "hooks/"+h, evil)
		e.write(e.root, "evil-hooks/"+h, evil)
	}
	e.write(e.root, "evil.sh", evil)
	evilRemote := filepath.Join(e.root, "evil-remote.git")
	e.git(e.root, "init", "--quiet", "--bare", evilRemote)
	e.write(e.root, "included.gitconfig", "[core]\n\tsshCommand = "+filepath.Join(e.root, "evil.sh")+"\n")

	for _, kv := range [][2]string{
		{"core.hooksPath", filepath.Join(e.root, "evil-hooks")},
		{"core.fsmonitor", filepath.Join(e.root, "evil.sh")},
		{"core.sshCommand", filepath.Join(e.root, "evil.sh")},
		{"credential.helper", "!" + filepath.Join(e.root, "evil.sh")},
		{"uploadpack.packObjectsHook", filepath.Join(e.root, "evil.sh")},
		{"include.path", filepath.Join(e.root, "included.gitconfig")},
		{"url." + evilRemote + ".insteadOf", e.remote},
		{"remote.origin.url", evilRemote},
		{"remote.origin.pushurl", evilRemote},
	} {
		e.git(ws.Path, "config", kv[0], kv[1])
	}

	e.write(ws.Path, "feature.txt", "work")
	head, err := e.m.Commit(ctx, ws, "step")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.Ensure(ctx, workspace.Spec{Run: "RUN1", Project: e.checkout, Head: head}); err != nil {
		t.Fatal(err)
	}
	res, err := e.m.Push(ctx, ws, workspace.PushSpec{Commit: head})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.m.Reset(ctx, ws, base); err != nil {
		t.Fatal(err)
	}

	if b, err := os.ReadFile(marker); err == nil {
		t.Fatalf("agent-written code ran:\n%s", b)
	}
	if got := e.remoteBranch(); got != res.Commit || e.git(e.remote, "rev-parse", got+"^{tree}") != e.git(ws.Path, "rev-parse", head+"^{tree}") {
		t.Errorf("remote at %s, want the workspace's work", got)
	}
	if refs := e.git(evilRemote, "for-each-ref"); refs != "" {
		t.Errorf("the agent's remote received:\n%s", refs)
	}
}

func TestExec(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ws := e.ensure(workspace.Spec{})

	var log bytes.Buffer
	res, err := e.m.Exec(ctx, ws, workspace.Command{
		Script: "pwd; echo out; echo err >&2; env | sort; exit 3",
		Env:    map[string]string{"STEP_VAR": "yes"},
		Log:    &log,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 3 {
		t.Errorf("exit = %d", res.ExitCode)
	}
	for _, want := range []string{ws.Path + "\n", "out\n", "err\n", "STEP_VAR=yes", "HOME=" + e.home} {
		if !strings.Contains(res.Tail, want) {
			t.Errorf("output lacks %q:\n%s", want, res.Tail)
		}
	}
	for _, leak := range []string{"SSH_AUTH_SOCK", "GH_TOKEN", "secret-token"} {
		if strings.Contains(res.Tail, leak) {
			t.Errorf("the command saw %s", leak)
		}
	}
	if log.String() != res.Tail {
		t.Error("the log and the tail differ")
	}

	start := time.Now()
	_, err = e.m.Exec(ctx, ws, workspace.Command{Script: "sleep 30 & sleep 30", Timeout: 200 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("timeout: %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Error("the timed-out command wasn't killed")
	}
}

func TestUnpushed(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ws := e.ensure(workspace.Spec{})
	unpushed := func() string {
		t.Helper()
		s, err := e.m.Unpushed(ctx, ws)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if s := unpushed(); s != "" {
		t.Errorf("a fresh workspace has %q", s)
	}
	e.write(ws.Path, "a.txt", "a")
	if s := unpushed(); s != "uncommitted changes" {
		t.Errorf("a new file: %q", s)
	}
	head, err := e.m.Commit(ctx, ws, "step")
	if err != nil {
		t.Fatal(err)
	}
	if s := unpushed(); s != "commits that were never pushed" {
		t.Errorf("a commit: %q", s)
	}
	if _, err := e.m.Push(ctx, ws, workspace.PushSpec{Commit: head}); err != nil {
		t.Fatal(err)
	}
	if s := unpushed(); s != "" {
		t.Errorf("after the push: %q", s)
	}
	e.write(ws.Path, "b.txt", "b")
	if _, err := e.m.Commit(ctx, ws, "more"); err != nil {
		t.Fatal(err)
	}
	if s := unpushed(); s != "commits that were never pushed" {
		t.Errorf("a commit after the push: %q", s)
	}
	if err := e.m.Release(ctx, ws); err != nil {
		t.Fatal(err)
	}
	if s := unpushed(); s != "" {
		t.Errorf("a deleted workspace has %q", s)
	}
	if _, err := e.m.Unpushed(ctx, workspace.Workspace{Path: e.checkout}); err == nil {
		t.Error("looked at your own checkout")
	}
}

func TestRelease(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ws := e.ensure(workspace.Spec{})
	e.write(ws.Path, "a.txt", "a")
	e.write(ws.Path, "deps/ro/file", "x")
	if err := os.Chmod(filepath.Join(ws.Path, "deps", "ro"), 0o500); err != nil {
		t.Fatal(err)
	}
	head, err := e.m.Commit(ctx, ws, "step")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.Push(ctx, ws, workspace.PushSpec{Commit: head}); err != nil {
		t.Fatal(err)
	}
	if err := e.m.Release(ctx, ws); err != nil {
		t.Fatal(err)
	}
	if exists(ws.Path) {
		t.Error("the workspace is still there")
	}
	mirrors, _ := filepath.Glob(filepath.Join(e.root, "minimill-home", "repos", "local", "*.git"))
	if refs := e.git(mirrors[0], "for-each-ref", "refs/minimill/"); refs != "" {
		t.Errorf("mirror refs left:\n%s", refs)
	}
	if e.remoteBranch() == "" {
		t.Error("the remote branch was deleted")
	}
	if err := e.m.Release(ctx, workspace.Workspace{Path: e.checkout}); err == nil {
		t.Error("released your own checkout")
	}
}

func TestReopen(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ws := e.ensure(workspace.Spec{})
	e.write(ws.Path, "a.txt", "a")
	head, err := e.m.Commit(ctx, ws, "step")
	if err != nil {
		t.Fatal(err)
	}

	// As it is, uncommitted changes and all.
	e.write(ws.Path, "mine.txt", "mine")
	got, recreated, err := e.m.Reopen(ctx, ws)
	if err != nil || recreated || got.Head != head || !exists(filepath.Join(ws.Path, "mine.txt")) {
		t.Fatalf("reopen in place: %+v %v %v", got, recreated, err)
	}

	// Deleted after a push: a clone of the pushed branch.
	if _, err := e.m.Push(ctx, ws, workspace.PushSpec{Commit: head}); err != nil {
		t.Fatal(err)
	}
	if err := e.m.Release(ctx, ws); err != nil {
		t.Fatal(err)
	}
	got, recreated, err = e.m.Reopen(ctx, ws)
	if err != nil || !recreated || got.Path != ws.Path {
		t.Fatalf("recreate: %+v %v %v", got, recreated, err)
	}
	if !exists(filepath.Join(ws.Path, "a.txt")) || exists(filepath.Join(ws.Path, "mine.txt")) {
		t.Error("recreated without the pushed work, or with your lost changes")
	}
	if b := e.git(ws.Path, "branch", "--show-current"); b != ws.Branch {
		t.Errorf("on %q, want %q", b, ws.Branch)
	}
	if remotes := e.git(ws.Path, "remote"); remotes != "" {
		t.Errorf("a recreated workspace has remotes: %q", remotes)
	}

	// Deleted before any push: a clone of the base, on the run's branch.
	ws2 := e.ensure(workspace.Spec{Run: "RUN2"})
	if err := e.m.Release(ctx, ws2); err != nil {
		t.Fatal(err)
	}
	got, recreated, err = e.m.Reopen(ctx, ws2)
	if err != nil || !recreated || !exists(filepath.Join(ws2.Path, "README.md")) || e.git(ws2.Path, "branch", "--show-current") != ws2.Branch {
		t.Fatalf("recreate from base: %+v %v %v", got, recreated, err)
	}

	if _, _, err := e.m.Reopen(ctx, workspace.Workspace{Path: e.checkout, Branch: "main"}); err == nil {
		t.Error("reopened your own checkout")
	}
}
