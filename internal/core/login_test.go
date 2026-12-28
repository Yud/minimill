package core_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/Yud/minimill/internal/contracts/agent"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/store"
)

// specRuntimes records the specs sessions start with, and starts none.
type specRuntimes struct {
	mu    sync.Mutex
	specs []agent.SessionSpec
}

func (r *specRuntimes) Check(context.Context, string) error { return nil }

func (r *specRuntimes) Start(_ context.Context, spec agent.SessionSpec) (agent.Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.specs = append(r.specs, spec)
	return nil, errNoSession
}

var errNoSession = errors.New("no session in this test")

// A strict run gives its agents the runtime's login from its settings.
func TestStrictRunPassesLogin(t *testing.T) {
	t.Parallel()
	rt := &specRuntimes{}
	e := newEnvWith(t, map[string]string{
		".minimill/config.yaml":                    "runtimes:\n  claude-code:\n    login: { kind: oauth_token, ref: \"env://CLAUDE_TOKEN\" }\n",
		"work/app/.minimill/agents/implementer.md": implementer,
		"work/app/.minimill/workflows/ship/workflow.yaml": `
name: ship
workspace: { source: new_branch }
steps:
  - id: implement
    agent: implementer
    prompt: do it
`,
	}, false, func(e *env) { e.agents = rt })
	ps, err := e.reg.ProjectSettings("app")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.reg.SaveProjectSettings("app", map[string]any{"strict": true, "runtime": "codex"}, ps.Hash); err != nil {
		t.Fatal(err)
	}
	run := e.startRun("ship", nil)
	e.wait(run, store.RunFailed)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if len(rt.specs) == 0 {
		t.Fatalf("no session started:\n%s", e.dump(run))
	}
	s := rt.specs[0]
	want := agent.Login{Kind: "oauth_token", Ref: "env://CLAUDE_TOKEN", Scope: base.Everywhere}
	if !strings.HasPrefix(s.Project, "prj_") {
		t.Errorf("project %q, want its id", s.Project)
	}
	if s.Runtime != "claude-code" || !s.Strict || s.Login == nil || *s.Login != want {
		t.Errorf("strict %v, login %+v", s.Strict, s.Login)
	}
}

// A strict run's shell steps run sandboxed, and a step the sandbox blocks
// fails with a message that names the rule.
func TestStrictShellNamesRule(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, map[string]string{
		"work/app/.minimill/workflows/ship/workflow.yaml": `
name: ship
workspace: { source: new_branch }
steps:
  - id: build
    shell: exit 1
`,
	}, false)
	ps, err := e.reg.ProjectSettings("app")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.reg.SaveProjectSettings("app", map[string]any{"strict": true, "runtime": "codex"}, ps.Hash); err != nil {
		t.Fatal(err)
	}
	run := e.startRun("ship", nil)
	r := e.wait(run, store.RunFailed)
	if !strings.Contains(r.Error, "blocked by strict mode's sandbox: test rule") {
		t.Errorf("error %q", r.Error)
	}
	e.ws.mu.Lock()
	defer e.ws.mu.Unlock()
	if len(e.ws.strict) == 0 || !e.ws.strict[0] {
		t.Errorf("strict %v", e.ws.strict)
	}
}

// A step's session disables external MCPs as its agent's file says: off
// when the field is left out. Strict mode doesn't turn it on.
func TestStepDisableExternalMCPs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, line string
		strict     bool
		want       bool
	}{
		{name: "on", line: "disable_external_mcps: true\n", want: true},
		{name: "off", line: "disable_external_mcps: false\n"},
		{name: "missing"},
		{name: "strict", strict: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rt := &specRuntimes{}
			e := newEnvWith(t, map[string]string{
				".minimill/config.yaml":                    "runtimes:\n  claude-code:\n    login: { kind: oauth_token, ref: \"env://CLAUDE_TOKEN\" }\n",
				"work/app/.minimill/agents/implementer.md": "---\nname: implementer\nruntime: claude-code\n" + tc.line + "---\nYou implement.\n",
				"work/app/.minimill/workflows/ship/workflow.yaml": `
name: ship
workspace: { source: new_branch }
steps:
  - id: implement
    agent: implementer
    prompt: do it
`,
			}, false, func(e *env) { e.agents = rt })
			if tc.strict {
				ps, err := e.reg.ProjectSettings("app")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := e.reg.SaveProjectSettings("app", map[string]any{"strict": true}, ps.Hash); err != nil {
					t.Fatal(err)
				}
			}
			run := e.startRun("ship", nil)
			e.wait(run, store.RunFailed)
			rt.mu.Lock()
			defer rt.mu.Unlock()
			if len(rt.specs) == 0 {
				t.Fatalf("no session started:\n%s", e.dump(run))
			}
			if s := rt.specs[0]; s.DisableExternalMCPs != tc.want || s.Strict != tc.strict {
				t.Errorf("disable %v, strict %v; want %v, %v", s.DisableExternalMCPs, s.Strict, tc.want, tc.strict)
			}
		})
	}
}

func TestStrictRunWithoutSandbox(t *testing.T) {
	e := newEnvWith(t, map[string]string{"work/app/.minimill/workflows/ship/workflow.yaml": `
name: ship
workspace: { source: new_branch }
steps:
  - id: build
    shell: echo hello
`}, false, func(e *env) { e.noSandbox = true })
	if _, err := e.reg.SaveProjectSettings("app", map[string]any{"strict": true}, ""); err != nil {
		t.Fatal(err)
	}
	run := e.startRun("ship", nil)
	r := e.wait(run, store.RunFailed)
	if !strings.Contains(r.Error, "sandbox") || !strings.Contains(r.Error, "Turn off Strict mode") {
		t.Fatal(r.Error)
	}
	if steps, err := e.st.ReadModel().Steps(t.Context(), store.RunID(run)); err != nil || len(steps) != 0 {
		t.Fatalf("steps: %v, %v", steps, err)
	}
}
