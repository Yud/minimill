//go:build darwin || linux

package agents_test

import (
	"os"
	"path/filepath"
	"slices"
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
