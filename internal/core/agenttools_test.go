package core_test

import (
	"context"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/agents"
	"github.com/Yud/minimill/internal/contracts/store"
	"github.com/Yud/minimill/internal/proc"
)

// TestAgentCallsAction: an action a connector offers to agents is a tool.
// The call is recorded under the agent's step as an action step, with a
// key from the run, the step and the call's id, and the PR it opens is
// one of the run's resources created. A failed call fails only its row.
func TestAgentCallsAction(t *testing.T) {
	t.Parallel()
	fake := buildFakeAgent(t)
	e := newEnvWith(t, map[string]string{
		"work/.minimill.yaml":                      "connectors:\n  github: {}\n  jira:\n    config: { base_url: \"https://example.atlassian.net\" }\n",
		"work/app/.minimill/agents/implementer.md": implementer,
		"work/app/.minimill/workflows/ship/workflow.yaml": `
name: ship
workspace: { source: new_branch }
steps:
  - id: implement
    agent: implementer
    prompt: |
      call github_pr_open {"repo":"acme/app","head":"feature","base":"main","title":"x"}
      call set_output {"summary":"opened a PR"}
`,
	}, true, func(e *env) {
		m, err := agents.New(agents.Options{Supervisor: &proc.Supervisor{}, Commands: map[string][]string{"claude-code": {fake}}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { m.Close() })
		e.agents, e.hold = m, time.Minute
	})
	run := e.startRun("ship", nil)
	if r := e.wait(run, store.RunSucceeded, store.RunFailed); r.Status != store.RunSucceeded {
		t.Fatalf("run: %+v\n%s", r, e.dump(run))
	}
	impl := e.step(run, "implement")
	steps, err := e.st.ReadModel().Steps(context.Background(), store.RunID(run))
	if err != nil {
		t.Fatal(err)
	}
	var call store.Step
	for _, s := range steps {
		if s.Parent == impl.ID {
			call = s
		}
	}
	if call.StepID != "implement.github.pr.open.toolu_1" || call.Kind != "action" || call.Status != store.StepSucceeded ||
		call.Action != "github.pr.open" || call.ServedBy != "github.pr.open" || len(call.Output) == 0 {
		t.Fatalf("the call's row: %+v\n%s", call, e.dump(run))
	}
	e.conns.mu.Lock()
	keys := e.conns.keys
	e.conns.mu.Unlock()
	if want := run + "/" + itoa(int64(impl.ID)) + "/toolu_1"; len(keys) != 1 || keys[0] != want {
		t.Errorf("keys = %v, want [%s]", keys, want)
	}
	if rs := e.resources(run); len(rs) != 1 || rs[0].Ref != "github:acme/app#1" || rs[0].Title != "PR #1" || rs[0].Step != call.ID {
		t.Errorf("resources = %+v", rs)
	}
}
