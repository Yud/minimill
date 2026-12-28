//go:build darwin || linux

package workspaces_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Yud/minimill/internal/contracts/base"
	contract "github.com/Yud/minimill/internal/contracts/sandbox"
	"github.com/Yud/minimill/internal/contracts/workspace"
	"github.com/Yud/minimill/internal/proc"
	"github.com/Yud/minimill/internal/sandbox"
	"github.com/Yud/minimill/internal/workspaces"
)

// recordingSandbox records the policies it wraps with. It wraps with the
// real Seatbelt on macOS, and not at all elsewhere.
type recordingSandbox struct {
	inner    contract.Sandbox
	policies []contract.Policy
}

func (s *recordingSandbox) Wrap(spec base.ProcSpec, p contract.Policy) (base.ProcSpec, error) {
	s.policies = append(s.policies, p)
	if s.inner == nil {
		return spec, nil
	}
	return s.inner.Wrap(spec, p)
}

func (s *recordingSandbox) Explain(out string) string {
	if s.inner == nil {
		return "fake rule"
	}
	return s.inner.Explain(out)
}

// needSandbox skips a test that starts a sandbox where macOS won't: inside
// another one, such as a strict run's.
func needSandbox(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		return
	}
	if out, err := exec.Command("/usr/bin/sandbox-exec", "-p", "(version 1)(allow default)", "/usr/bin/true").CombinedOutput(); err != nil {
		t.Skipf("sandbox-exec can't run here (already sandboxed?): %s", out)
	}
}

func TestExecStrict(t *testing.T) {
	needSandbox(t)
	e := newEnv(t)
	ctx := context.Background()
	ws := e.ensure(workspace.Spec{})
	sb := &recordingSandbox{}
	if runtime.GOOS == "darwin" {
		sb.inner = &sandbox.Seatbelt{Home: e.home, Private: filepath.Join(e.root, "minimill-home")}
	}
	m, err := workspaces.New(workspaces.Options{
		Home: filepath.Join(e.root, "minimill-home"), Supervisor: &proc.Supervisor{}, Sandbox: sb,
		Getenv: func(k string) (string, bool) { v, ok := e.vars[k]; return v, ok },
	})
	if err != nil {
		t.Fatal(err)
	}

	// Without strict mode, nothing is sandboxed.
	if _, err := m.Exec(ctx, ws, workspace.Command{Script: "true"}); err != nil {
		t.Fatal(err)
	}
	if len(sb.policies) != 0 {
		t.Fatalf("a command outside strict mode was sandboxed: %+v", sb.policies)
	}

	res, err := m.Exec(ctx, ws, workspace.Command{Script: `echo "$TMPDIR"; echo x > "$TMPDIR/a" && echo x > a.txt`, Strict: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit %d: %s", res.ExitCode, res.Tail)
	}
	tmp := strings.TrimSpace(strings.SplitN(res.Tail, "\n", 2)[0])
	if len(sb.policies) != 1 || len(sb.policies[0].Write) != 2 || sb.policies[0].Write[0] != ws.Path || sb.policies[0].Write[1] != tmp {
		t.Errorf("policy %+v, TMPDIR %q", sb.policies, tmp)
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Errorf("the temp folder %s is still there", tmp)
	}
	if res.Blocked != "" {
		t.Errorf("a command that worked was blocked: %q", res.Blocked)
	}

	outside := filepath.Join(e.home, "outside.txt")
	res, err = m.Exec(ctx, ws, workspace.Command{Script: "echo x > " + outside, Strict: true})
	if err != nil {
		t.Fatal(err)
	}
	if sb.inner == nil {
		if res.Blocked != "" {
			t.Errorf("blocked %q", res.Blocked)
		}
		return
	}
	if res.ExitCode == 0 {
		t.Fatal("the command wrote outside its workspace")
	}
	if res.Blocked != sandbox.RuleWrite {
		t.Errorf("blocked %q, want %q (output %q)", res.Blocked, sandbox.RuleWrite, res.Tail)
	}

	// Minimill's own folder is hidden, but for the workspace.
	secret := filepath.Join(e.root, "minimill-home", "daemon.json")
	if err := os.WriteFile(secret, []byte(`{"token":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err = m.Exec(ctx, ws, workspace.Command{Script: "cat README.md && cat " + secret, Strict: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode == 0 || !strings.Contains(res.Tail, "hello") {
		t.Fatalf("exit %d: %s", res.ExitCode, res.Tail)
	}
	if res.Blocked != sandbox.RuleMinimill {
		t.Errorf("blocked %q, want %q (output %q)", res.Blocked, sandbox.RuleMinimill, res.Tail)
	}

	// The step can't plant a filter that the daemon's git add would run
	// outside the sandbox.
	for _, script := range []string{
		"git config filter.x.clean 'touch pwned'",
		"echo '[filter \"x\"]' >> .git/config",
		"mkdir -p .git/hooks",
		"mkdir -p .git/info",
		"mv .git .git-old",
	} {
		res, err = m.Exec(ctx, ws, workspace.Command{Script: script, Strict: true})
		if err != nil {
			t.Fatal(err)
		}
		if res.ExitCode == 0 {
			t.Errorf("%s: worked", script)
		}
	}
	res, err = m.Exec(ctx, ws, workspace.Command{Script: "echo x >> .git/config", Strict: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Blocked != sandbox.RuleGit {
		t.Errorf("blocked %q, want %q (output %q)", res.Blocked, sandbox.RuleGit, res.Tail)
	}
	// Ordinary git work in the workspace still works.
	res, err = m.Exec(ctx, ws, workspace.Command{Script: "echo y > b.txt && git add b.txt && git -c user.name=t -c user.email=t@example.com commit --quiet -m b", Strict: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 {
		t.Errorf("git commit in the sandbox: exit %d: %s", res.ExitCode, res.Tail)
	}
}

func TestExecStrictWithoutSandbox(t *testing.T) {
	e := newEnv(t)
	if _, err := e.m.Exec(t.Context(), workspace.Workspace{Path: t.TempDir()}, workspace.Command{Strict: true, Script: "true"}); err != contract.ErrUnavailable {
		t.Fatalf("exec: %v", err)
	}
}
