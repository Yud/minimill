package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
	"github.com/Yud/minimill/internal/workspaces"
)

// gitCheckout makes ~/work/app a real checkout of a "remote" on disk, with
// state/ gitignored.
func gitCheckout(t *testing.T, home string) {
	t.Helper()
	remote := filepath.Join(home, "remote.git")
	seed := filepath.Join(home, "seed")
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=Ada", "GIT_AUTHOR_EMAIL=ada@example.com", "GIT_COMMITTER_NAME=Ada", "GIT_COMMITTER_EMAIL=ada@example.com"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run(home, "init", "--quiet", "--bare", "--initial-branch=main", remote)
	run(home, "clone", "--quiet", remote, seed)
	if err := os.WriteFile(filepath.Join(seed, ".gitignore"), []byte("state/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(seed, "add", "-A")
	run(seed, "commit", "--quiet", "-m", "first")
	run(seed, "push", "--quiet", "origin", "main")
	run(home, "clone", "--quiet", remote, filepath.Join(home, "work", "app"))
	run(filepath.Join(home, "work", "app"), "config", "user.name", "Ada")
	run(filepath.Join(home, "work", "app"), "config", "user.email", "ada@example.com")
}

func (e *env) git(dir string, args ...string) string {
	e.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + e.home, "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		e.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// TestWorkspaceCommits runs a workflow on real git: each step that changes
// files is committed; a retry starts from the step's commit; retrying from
// a step resets the workspace to where it started; git.push sends one
// commit; and the workspace can be deleted once the run ends.
func TestWorkspaceCommits(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, map[string]string{
		"work/app/.minimill/workflows/ship/workflow.yaml": `
name: ship
workspace: { source: new_branch }
steps:
  - { id: write, shell: "echo one > one.txt" }
  - id: flaky
    shell: "mkdir -p state; test -f state/ok || { touch state/ok; echo junk > junk.txt; exit 1; }; echo two > two.txt"
    retry: { attempts: 2, backoff: 10ms }
  - { id: mid, shell: "test ! -e mid.txt && echo mid > mid.txt" }
  - { id: last, shell: "echo x > leftover.txt; test -f state/go" }
  - id: push
    action: git.push
    with: { message: "Ship it" }
`,
	}, true)
	ctx := context.Background()
	run := e.startRun("ship", nil)
	if r := e.wait(run, store.RunFailed, store.RunSucceeded); r.Status != store.RunFailed {
		t.Fatalf("run: %+v\n%s", r, e.dump(run))
	}
	ws := workspaces.Dir(filepath.Join(e.home, "work", "app"), run)
	base := e.git(filepath.Join(e.home, "remote.git"), "rev-parse", "main")

	// Each step starts where the one before it ended.
	write, flaky, mid := e.step(run, "write"), e.step(run, "flaky"), e.step(run, "mid")
	wa, _ := e.st.ReadModel().Attempts(ctx, write.ID)
	if write.Head != base || flaky.Head != wa[0].Commit || wa[0].Commit == base {
		t.Errorf("write starts at %s (base %s), ends at %s; flaky starts at %s", write.Head, base, wa[0].Commit, flaky.Head)
	}
	// The failed attempt's changes are on record, and the retry didn't
	// see them.
	fa, _ := e.st.ReadModel().Attempts(ctx, flaky.ID)
	if len(fa) != 2 || fa[0].Commit == "" || fa[1].Commit == "" {
		t.Fatalf("flaky attempts: %+v", fa)
	}
	if files := e.git(ws, "show", "--name-only", "--format=", fa[0].Commit); files != "junk.txt" {
		t.Errorf("the failed attempt's commit has %q", files)
	}
	if files := e.git(ws, "ls-tree", "--name-only", fa[1].Commit); strings.Contains(files, "junk.txt") {
		t.Errorf("the retry kept the failed attempt's changes: %s", files)
	}
	if mid.Head != fa[1].Commit {
		t.Errorf("mid starts at %s, want %s", mid.Head, fa[1].Commit)
	}

	// Retry from mid: its file is gone again (mid fails if it isn't), and
	// last's failed changes with it.
	if err := os.WriteFile(filepath.Join(ws, "state", "go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	e.retry(run, "mid")
	if r := e.wait(run, store.RunFailed, store.RunSucceeded); r.Status != store.RunSucceeded {
		t.Fatalf("run: %+v\n%s", r, e.dump(run))
	}

	// One commit on the remote, with the work and the message.
	remote := filepath.Join(e.home, "remote.git")
	branch := "refs/heads/minimill/" + run
	if got := e.git(remote, "log", "--format=%s", "main.."+branch); got != "Ship it" {
		t.Errorf("pushed commits: %q", got)
	}
	if files := e.git(remote, "ls-tree", "--name-only", branch); files != ".gitignore\nleftover.txt\nmid.txt\none.txt\ntwo.txt" {
		t.Errorf("pushed files:\n%s", files)
	}
	var out struct{ Commit string }
	_ = json.Unmarshal(e.step(run, "push").Output, &out)
	if out.Commit != e.git(remote, "rev-parse", branch) {
		t.Errorf("push output %+v", out)
	}

	// Each step's diff is what it changed, ending where the next began.
	diff := func(name string) corec.Diff {
		t.Helper()
		d, err := e.core.Diff(ctx, run, int64(e.step(run, name).ID))
		if err != nil {
			t.Fatalf("diff %s: %v", name, err)
		}
		return d
	}
	if d := diff("write"); d.To != flaky.Head || !strings.Contains(d.Patch, "+++ b/one.txt") || strings.Contains(d.Patch, "two.txt") {
		t.Errorf("write's diff (to %s):\n%s", d.To, d.Patch)
	}
	if d := diff("flaky"); !strings.Contains(d.Patch, "+++ b/two.txt") || strings.Contains(d.Patch, "junk.txt") {
		t.Errorf("flaky's diff:\n%s", d.Patch)
	}
	if d := diff("push"); d.To != "" || d.Patch != "" {
		t.Errorf("push, the last step, changed nothing: %+v", d)
	}
	// The whole run: from where the workspace started, every step's files.
	whole, err := e.core.Diff(ctx, run, 0)
	if err != nil || whole.From != base || whole.To != "" {
		t.Fatalf("run diff from %s: %v", whole.From, err)
	}
	for _, f := range []string{"one.txt", "two.txt", "mid.txt", "leftover.txt"} {
		if !strings.Contains(whole.Patch, "+++ b/"+f) {
			t.Errorf("the run's diff lacks %s:\n%s", f, whole.Patch)
		}
	}

	if err := e.core.DeleteWorkspace(ctx, run); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ws); !os.IsNotExist(err) {
		t.Errorf("the workspace is still there: %v", err)
	}
	if _, err := e.core.Diff(ctx, run, int64(write.ID)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("diff without a workspace: %v", err)
	}

	// An agent session on the ended run: the workspace comes back from
	// the pushed branch, with a brief and the files that start it.
	s, err := e.core.OpenSession(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Recreated || s.Active || s.Workspace != ws || s.Branch != "minimill/"+run {
		t.Errorf("session: %+v", s)
	}
	if _, err := os.Stat(filepath.Join(ws, "mid.txt")); err != nil {
		t.Errorf("the recreated workspace lacks the pushed work: %v", err)
	}
	brief, _ := os.ReadFile(s.Brief)
	for _, want := range []string{"# Minimill run " + run, "Status: **succeeded**", "- `flaky` (shell, id", "after 2 attempts", "new clone of the branch", "get_transcript"} {
		if !strings.Contains(string(brief), want) {
			t.Errorf("the brief lacks %q:\n%s", want, brief)
		}
	}
	mcp, _ := os.ReadFile(s.MCPConfig)
	if !strings.Contains(string(mcp), `"args": [
        "mcp",
        "--run",
        "`+run+`"`) {
		t.Errorf("mcp config:\n%s", mcp)
	}
	if !strings.HasPrefix(s.Command, "cd "+ws+" && claude 'Read ") || !strings.HasSuffix(s.Command, " --allowedTools mcp__minimill --add-dir "+filepath.Dir(s.Brief)) {
		t.Errorf("command: %s", s.Command)
	}
	if st, err := os.Stat(s.Script); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("script: %v %v", st, err)
	}
	// Opened again, it's the same workspace, your changes kept.
	if err := os.WriteFile(filepath.Join(ws, "mine.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if s, err := e.core.OpenSession(ctx, run); err != nil || s.Recreated {
		t.Errorf("reopen: %+v %v", s, err)
	}
	if _, err := os.Stat(filepath.Join(ws, "mine.txt")); err != nil {
		t.Error("reopening lost your changes")
	}
}
