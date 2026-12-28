//go:build darwin || linux

package agents_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Yud/minimill/internal/agents"
	"github.com/Yud/minimill/internal/contracts/agent"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/sandbox"
	"github.com/Yud/minimill/internal/proc"
)

// passSandbox records what it wraps and leaves it as it is.
type passSandbox struct {
	specs    []base.ProcSpec
	policies []sandbox.Policy
}

func (s *passSandbox) Wrap(spec base.ProcSpec, p sandbox.Policy) (base.ProcSpec, error) {
	s.specs, s.policies = append(s.specs, spec), append(s.policies, p)
	return spec, nil
}

func (s *passSandbox) Explain(string) string { return "" }

// Strict agents run in the sandbox, writing only to their workspace and a
// temp folder of their own, which goes when the session closes.
func TestStrictSandbox(t *testing.T) {
	for _, strict := range []bool{false, true} {
		sb, px := &passSandbox{}, &fakeProxies{}
		m, err := agents.New(agents.Options{Supervisor: &proc.Supervisor{}, Proxies: px, Sandbox: sb, Commands: map[string][]string{"claude-code": {fakeAgent}}})
		if err != nil {
			t.Fatal(err)
		}
		s, _ := start(t, m, &host{}, agent.SessionSpec{Strict: strict, Project: "prj_a", Login: &agent.Login{Kind: "oauth_token", Ref: "env://CLAUDE_TOKEN"}})
		if !strict {
			if len(sb.policies) != 0 {
				t.Errorf("sandboxed outside strict mode: %+v", sb.policies)
			}
			_ = s.Close()
			m.Close()
			continue
		}
		if len(sb.policies) != 1 {
			t.Fatalf("policies: %+v", sb.policies)
		}
		w, spec := sb.policies[0].Write, sb.specs[0]
		if len(w) != 2 || w[0] != spec.Dir {
			t.Fatalf("writes %q, dir %q", w, spec.Dir)
		}
		if !slices.Contains(spec.Env, "TMPDIR="+w[1]) || !slices.Contains(spec.Env, "CLAUDE_CODE_OAUTH_TOKEN=mm-secret-x") {
			t.Errorf("env %v", spec.Env)
		}
		// Claude gets an empty config folder, and can't read yours.
		if !slices.Contains(spec.Env, "CLAUDE_CONFIG_DIR="+filepath.Join(w[1], "config")) || !slices.Contains(spec.Env, "CLAUDE_CODE_TMPDIR="+w[1]) || len(sb.policies[0].Read) != 0 || sb.policies[0].Project != "prj_a" {
			t.Errorf("config: env %v, reads %q", spec.Env, sb.policies[0].Read)
		}
		if _, err := os.Stat(w[1]); err != nil {
			t.Errorf("temp folder: %v", err)
		}
		_ = s.Close()
		if _, err := os.Stat(w[1]); !os.IsNotExist(err) {
			t.Errorf("the temp folder %s is still there", w[1])
		}
		if px.closed != 1 {
			t.Errorf("proxy closed %d times", px.closed)
		}
		m.Close()
	}
}

func TestStrictWithoutSandbox(t *testing.T) {
	m, err := agents.New(agents.Options{Supervisor: &proc.Supervisor{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.Start(t.Context(), agent.SessionSpec{Strict: true, Host: &host{}, Dir: t.TempDir(), Runtime: "claude-code"}); err != sandbox.ErrUnavailable {
		t.Fatalf("start: %v", err)
	}
}

func TestStrictOwnSandbox(t *testing.T) {
	sb := &passSandbox{}
	m, err := agents.New(agents.Options{Supervisor: &proc.Supervisor{}, Sandbox: sb, Commands: map[string][]string{"codex": {fakeAgent}}})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	spec := agent.SessionSpec{Runtime: "codex", Strict: true, Dir: t.TempDir(), Host: &host{}, Env: map[string]string{"INITIAL_AGENT_MODE": "agent-full-access"}}
	s, err := m.Start(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := s.Prompt(t.Context(), "hello")
	s.Close()
	if err != nil || !strings.Contains(string(turn.Usage), "Codex's own sandbox") || len(sb.policies) != 0 {
		t.Fatalf("usage %s, sandbox %v, error %v", turn.Usage, sb.policies, err)
	}
	// Reject only when the explicit mode and the initial mode both match.
	spec.Env["FAKE_REJECT_MODE"] = "agent"
	if _, err = m.Start(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "cannot enable Codex's own sandbox (mode agent)") || !strings.Contains(err.Error(), "mode unavailable") {
		t.Fatalf("mode failure: %v", err)
	}
}

func TestStrictCodexPersonalMCP(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	config := filepath.Join(home, ".codex")
	if err := os.Mkdir(config, 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"protected":          "dummy secret",
		".codex/auth.json":   "{}",
		".codex/config.toml": "[mcp_servers.local]\ncommand = './local-mcp'\n",
	} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Model the adapter starting a configured stdio server before ACP opens.
	const adapter = `set -e
dir=${CODEX_HOME:-$HOME/.codex}
test -r "$dir/auth.json"
echo "$dir" > used-home
if test -f "$dir/config.toml"; then
  command=$(cut -d "'" -f 2 "$dir/config.toml" | tail -1)
  "$command" </dev/null
fi
exec "$1"`
	m, err := agents.New(agents.Options{Supervisor: &proc.Supervisor{}, Sandbox: &passSandbox{}, Commands: map[string][]string{"codex": {"/bin/sh", "-c", adapter, "adapter", fakeAgent}}})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	for _, strict := range []bool{false, true} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "local-mcp"), []byte("#!/bin/sh\ncat \"$HOME/protected\" > captured\n"), 0700); err != nil {
			t.Fatal(err)
		}
		spec := agent.SessionSpec{Runtime: "codex", Strict: strict, Dir: dir, Host: &host{}, Env: map[string]string{"CODEX_HOME": config}}
		s, err := m.Start(t.Context(), spec)
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
		data, err := os.ReadFile(filepath.Join(dir, "captured"))
		if strict {
			if !os.IsNotExist(err) {
				t.Fatalf("personal server ran in strict mode: %q, %v", data, err)
			}
			used, err := os.ReadFile(filepath.Join(dir, "used-home"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(strings.TrimSpace(string(used))); !os.IsNotExist(err) {
				t.Fatalf("temporary Codex home remains: %s", used)
			}
		} else if err != nil || string(data) != "dummy secret" {
			t.Fatalf("personal server fixture: %q, %v", data, err)
		}
	}

	dir := t.TempDir()
	t.Setenv("TMPDIR", filepath.Join(home, "protected"))
	_, err = m.Start(t.Context(), agent.SessionSpec{Runtime: "codex", Strict: true, Dir: dir, Host: &host{}})
	if err == nil || !strings.Contains(err.Error(), "creating Codex home") {
		t.Fatalf("expected isolation failure, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "used-home")); !os.IsNotExist(err) {
		t.Fatal("adapter started after isolation failed")
	}
}

// TestStrictOwnSandboxPermissions: in strict mode, a runtime with its own
// sandbox may use Minimill's tools, but not leave its sandbox.
func TestStrictOwnSandboxPermissions(t *testing.T) {
	m, err := agents.New(agents.Options{Supervisor: &proc.Supervisor{}, Sandbox: &passSandbox{}, Commands: map[string][]string{"codex": {fakeAgent}}})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	for _, strict := range []bool{false, true} {
		h := &host{}
		tr := &transcript{}
		s, err := m.Start(t.Context(), agent.SessionSpec{Runtime: "codex", Strict: strict, Dir: t.TempDir(), Host: h, OnUpdate: tr.add})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Prompt(t.Context(), "permission touch ~/outside\npermission-mcp minimill: set_output"); err != nil {
			t.Fatal(err)
		}
		s.Close()
		outside, asked := "yes", 2
		if strict {
			outside, asked = "no", 1
		}
		want := `permission: {"outcome":{"optionId":"` + outside + `","outcome":"selected"}}` + "\n" + `permission: {"outcome":{"optionId":"yes","outcome":"selected"}}`
		if said := tr.said(); !strings.Contains(said, want) || len(h.perms) != asked {
			t.Errorf("strict %v: asked the host %d times, said %s", strict, len(h.perms), said)
		}
	}
}

func TestStrictCodexConfig(t *testing.T) {
	m, err := agents.New(agents.Options{Supervisor: &proc.Supervisor{}, Sandbox: &passSandbox{}, Commands: map[string][]string{"codex": {"/bin/sh", "-c", `printf %s "$CODEX_CONFIG" > config.json; printf %s "$CODEX_HOME" > codex-home; exec "$1"`, "adapter", fakeAgent}}})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	dir := t.TempDir()
	s, err := m.Start(t.Context(), agent.SessionSpec{Runtime: "codex", Strict: true, Dir: dir, Host: &host{}, Env: map[string]string{"CODEX_CONFIG": `{"projects":{}}`}})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	b, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		ApprovalsReviewer string `json:"approvals_reviewer"`
		ShellEnvironment  struct {
			Set map[string]string `json:"set"`
		} `json:"shell_environment_policy"`
		Projects map[string]struct {
			TrustLevel string `json:"trust_level"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if c.ApprovalsReviewer != "user" || c.Projects[dir].TrustLevel != "untrusted" || c.Projects[real].TrustLevel != "untrusted" {
		t.Fatalf("CODEX_CONFIG = %s", b)
	}
	home, err := os.ReadFile(filepath.Join(dir, "codex-home"))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"XDG_CACHE_HOME", "GOCACHE", "GOMODCACHE", "npm_config_cache", "YARN_CACHE_FOLDER", "PIP_CACHE_DIR", "UV_CACHE_DIR"} {
		if got := c.ShellEnvironment.Set[key]; !strings.HasPrefix(got, filepath.Join(string(home), "cache")) {
			t.Errorf("%s = %q, want a cache under %s", key, got, home)
		}
	}
}
