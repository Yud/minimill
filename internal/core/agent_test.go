package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/agents"
	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
	"github.com/Yud/minimill/internal/proc"
	"github.com/Yud/minimill/internal/workspaces"
)

var (
	fakeOnce  sync.Once
	fakeAgent string
	fakeErr   error
)

// buildFakeAgent builds agent control's fake ACP agent: its prompts are
// scripts (internal/agents/testdata/fakeagent).
func buildFakeAgent(t *testing.T) string {
	t.Helper()
	fakeOnce.Do(func() {
		dir, err := os.MkdirTemp("", "fakeagent")
		if err != nil {
			fakeErr = err
			return
		}
		fakeAgent = filepath.Join(dir, "fakeagent")
		out, err := exec.Command("go", "build", "-o", fakeAgent, "../agents/testdata/fakeagent").CombinedOutput()
		if err != nil {
			fakeErr = &buildErr{string(out)}
		}
	})
	if fakeErr != nil {
		t.Fatal(fakeErr)
	}
	return fakeAgent
}

type buildErr struct{ out string }

func (e *buildErr) Error() string { return "building the fake agent: " + e.out }

const implementer = `---
name: implementer
runtime: claude-code
---
You are the implementer.
`

// newAgentEnv is an env on real git whose agents run the fake agent, with
// questions held for hold.
func newAgentEnv(t *testing.T, workflow string, hold time.Duration) *env {
	t.Helper()
	fake := buildFakeAgent(t)
	return newEnvWith(t, map[string]string{
		"work/app/.minimill/agents/implementer.md":              implementer,
		"work/app/.minimill/workflows/ship/workflow.yaml":       workflow,
		"work/app/.minimill/workflows/ship/schemas/output.json": `{"type":"object","required":["files"],"properties":{"files":{"type":"integer"}}}`,
		"work/app/.minimill/workflows/fix/workflow.yaml": `
name: fix
steps:
  - id: agent
    agent: implementer
    prompt: |
      first: write fix.txt partial
      first: call ask_human {"question":"Docker is down. What now?","handoff":{"done":"wrote fix.txt"}}
      then: call set_output {"summary":"fixed"}
`,
	}, true, func(e *env) {
		m, err := agents.New(agents.Options{Supervisor: &proc.Supervisor{}, Commands: map[string][]string{"claude-code": {fake}}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { m.Close() })
		e.agents, e.hold = m, hold
	})
}

func (e *env) workspace(run string) string {
	return workspaces.Dir(filepath.Join(e.home, "work", "app"), run)
}

// transcript is the attempt's transcript.jsonl, as "session:kind" lines.
func (e *env) transcript(run string, step store.StepID, attempt int) []string {
	e.t.Helper()
	p, err := e.st.Artifacts().Path(store.RunID(run), step, attempt, "transcript.jsonl")
	if err != nil {
		e.t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		e.t.Fatalf("no transcript: %v", err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var u struct {
			Session int    `json:"session"`
			Kind    string `json:"kind"`
			Text    string `json:"text"`
		}
		_ = json.Unmarshal([]byte(line), &u)
		out = append(out, itoa(int64(u.Session))+":"+u.Kind+":"+u.Text)
	}
	return out
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func (e *env) answer(item store.InboxItem, a corec.Answer) {
	e.t.Helper()
	if err := e.core.Answer(context.Background(), int64(item.ID), a); err != nil {
		e.t.Fatal(err)
	}
}

// TestAgentStep: an agent step's output, validated against its schema,
// reaches later steps; its changes are committed; a missing set_output is
// reminded once; the transcript is kept.
func TestAgentStep(t *testing.T) {
	t.Parallel()
	e := newAgentEnv(t, `
name: ship
workspace: { source: new_branch }
steps:
  - id: implement
    agent: implementer
    output_schema: schemas/output.json
    prompt: |
      write feature.txt hello
      permission run the tests
      call set_output {"summary":"added a feature"}
      remind: call set_output {"summary":"added a feature","files":1}
  - id: check
    shell: 'test "$SUMMARY" = "added a feature" && test "$FILES" = 1'
    env: { SUMMARY: "{{ steps.implement.output.summary }}", FILES: "{{ steps.implement.output.files }}" }
`, time.Minute)
	run := e.startRun("ship", nil)
	if r := e.wait(run, store.RunSucceeded, store.RunFailed); r.Status != store.RunSucceeded {
		t.Fatalf("run: %+v\n%s", r, e.dump(run))
	}
	impl := e.step(run, "implement")
	attempts, _ := e.st.ReadModel().Attempts(context.Background(), impl.ID)
	if len(attempts) != 1 || attempts[0].Commit == "" || attempts[0].Commit == impl.Head {
		t.Fatalf("attempts: %+v", attempts)
	}
	// Both turns' usage (the prompt and the reminder) is summed, with the
	// model they ran on.
	if got := string(attempts[0].Usage); got != `{"model":"fast-1","totalTokens":84}` {
		t.Errorf("usage %s, want both turns summed", got)
	}
	// The run's total sums its attempts; the shell step reports none.
	if total, err := e.st.ReadModel().Usage(context.Background(), store.RunID(run)); err != nil || string(total) != `{"model":"fast-1","totalTokens":84}` {
		t.Errorf("run usage %s, %v", total, err)
	}
	if files := e.git(e.workspace(run), "show", "--name-only", "--format=", attempts[0].Commit); files != "feature.txt" {
		t.Errorf("the agent's commit has %q", files)
	}
	tr := strings.Join(e.transcript(run, impl.ID, 1), "\n")
	for _, want := range []string{"1:prompt:write feature.txt", "1:permission:", "1:mcp:", "without calling set_output"} {
		if !strings.Contains(tr, want) {
			t.Errorf("transcript lacks %q:\n%s", want, tr)
		}
	}
}

// TestAgentQuestionAnsweredLive: an answer within the hold goes straight
// back to the session.
func TestAgentQuestionAnsweredLive(t *testing.T) {
	t.Parallel()
	e := newAgentEnv(t, `
name: ship
workspace: { source: new_branch }
steps:
  - id: implement
    agent: implementer
    prompt: |
      call ask_human {"question":"Which database?","choices":["Postgres","SQLite"],"handoff":{}}
      call set_output {"summary":"asked"}
`, time.Minute)
	run := e.startRun("ship", nil)
	item := e.openItem(run)
	if item.Kind != store.InboxQuestion || item.Title != "Which database?" {
		t.Fatalf("item: %+v", item)
	}
	if err := e.core.Answer(context.Background(), int64(item.ID), corec.Answer{Choice: "MySQL"}); err == nil {
		t.Error("a choice the agent didn't offer was accepted")
	}
	e.answer(item, corec.Answer{Text: "Postgres, with pgx"})
	if r := e.wait(run, store.RunSucceeded, store.RunFailed); r.Status != store.RunSucceeded {
		t.Fatalf("run: %+v\n%s", r, e.dump(run))
	}
	tr := strings.Join(e.transcript(run, e.step(run, "implement").ID, 1), "\n")
	if !strings.Contains(tr, "The human answered: Postgres, with pgx") || strings.Contains(tr, "2:") {
		t.Errorf("transcript:\n%s", tr)
	}
}

// TestAgentQuestionSuspends: with no answer in the hold, the session is
// suspended; the answer starts a fresh session from the handoff, on the
// workspace as the first left it.
func TestAgentQuestionSuspends(t *testing.T) {
	t.Parallel()
	e := newAgentEnv(t, `
name: ship
workspace: { source: new_branch }
steps:
  - id: implement
    agent: implementer
    prompt: |
      first: write part1.txt a
      first: call ask_human {"question":"Which database?","handoff":{"done":"wrote part1.txt"}}
      then: write part2.txt b
      then: call set_output {"summary":"done"}
`, 200*time.Millisecond)
	run := e.startRun("ship", nil)
	item := e.openItem(run)
	e.wait(run, store.RunWaiting)
	// Suspended: the session is gone and no marker is left behind.
	// The hold is short, but a loaded machine can be slow to suspend, so poll.
	var markers []store.Marker
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		markers, _ = e.st.ReadModel().Markers(context.Background())
		if len(markers) == 0 {
			break
		}
	}
	if len(markers) != 0 {
		t.Errorf("markers while suspended: %+v", markers)
	}
	// Minimill restarts while you think: the run still waits, and isn't
	// reported as interrupted.
	e.core.Shutdown(time.Second)
	e.start()
	if items, _ := e.st.ReadModel().Inbox(context.Background(), store.InboxFilter{Run: store.RunID(run), Status: store.InboxOpen}); len(items) != 1 || items[0].ID != item.ID {
		t.Fatalf("open items after the restart: %+v", items)
	}
	e.answer(item, corec.Answer{Text: "Postgres"})
	if r := e.wait(run, store.RunSucceeded, store.RunFailed); r.Status != store.RunSucceeded {
		t.Fatalf("run: %+v\n%s", r, e.dump(run))
	}
	ws := e.workspace(run)
	for _, f := range []string{"part1.txt", "part2.txt"} {
		if _, err := os.Stat(filepath.Join(ws, f)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	tr := strings.Join(e.transcript(run, e.step(run, "implement").ID, 1), "\n")
	for _, want := range []string{"suspended this session", "2:prompt:You're continuing", "wrote part1.txt", "Postgres"} {
		if !strings.Contains(tr, want) {
			t.Errorf("transcript lacks %q:\n%s", want, tr)
		}
	}
}

// TestSkipStep: Skip step keeps the agent's changes, marks the step and
// the nearest repeat skipped, and the run goes on with the summary from
// the handoff.
func TestSkipStep(t *testing.T) {
	t.Parallel()
	e := newAgentEnv(t, `
name: ship
workspace: { source: new_branch }
steps:
  - id: tests
    uses: fix
    repeat: { until: "false", max: 3 }
  - id: after
    shell: 'test -f fix.txt'
`, 200*time.Millisecond)
	run := e.startRun("ship", nil)
	item := e.openItem(run)
	e.wait(run, store.RunWaiting)
	e.answer(item, corec.Answer{Choice: "skip", Text: "CI will run them"})
	if r := e.wait(run, store.RunSucceeded, store.RunFailed); r.Status != store.RunSucceeded {
		t.Fatalf("run: %+v\n%s", r, e.dump(run))
	}
	// The agent's work is kept, committed, and the next step starts from it.
	ws := e.workspace(run)
	if e.git(ws, "ls-files", "fix.txt") != "fix.txt" || e.git(ws, "status", "--porcelain") != "" {
		t.Errorf("fix.txt isn't committed: %q", e.git(ws, "status", "--porcelain"))
	}
	if got := e.steps(run); !strings.Contains(got, "tests:skipped") || !strings.Contains(got, "agent[1]:skipped") || strings.Contains(got, "agent[2]") || !strings.Contains(got, "after:succeeded") {
		t.Errorf("steps: %s", got)
	}
}

func TestSkipStepWithoutRepeat(t *testing.T) {
	t.Parallel()
	e := newAgentEnv(t, `
name: ship
workspace: { source: new_branch }
steps:
  - id: once
    uses: fix
  - id: after
    shell: 'test -f fix.txt'
`, 200*time.Millisecond)
	run := e.startRun("ship", nil)
	item := e.openItem(run)
	e.wait(run, store.RunWaiting)
	e.answer(item, corec.Answer{Choice: "skip", Text: "no Docker today"})
	if r := e.wait(run, store.RunSucceeded, store.RunFailed); r.Status != store.RunSucceeded {
		t.Fatalf("run: %+v\n%s", r, e.dump(run))
	}
	// The skip reaches up to the uses step, then the run goes on.
	if got := e.steps(run); !strings.Contains(got, "agent:skipped") || !strings.Contains(got, "after:succeeded") {
		t.Errorf("steps: %s", got)
	}
}

// skipWhenStarted skips a step once its work has made file, trying until
// the step is the one running.
func (e *env) skipWhenStarted(run, step, file, reason string) {
	e.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(e.workspace(run), file)); err != nil {
			continue
		}
		if err := e.core.SkipStep(context.Background(), run, int64(e.step(run, step).ID), reason); err != nil {
			e.t.Fatal(err)
		}
		return
	}
	e.t.Fatalf("%s didn't start:\n%s", step, e.dump(run))
}

// TestSkipRunningStep: a running shell step and a running agent step in a
// branch are stopped and skipped. Their files are kept, committed, and the
// run goes on; a restart afterwards replays it the same.
func TestSkipRunningStep(t *testing.T) {
	t.Parallel()
	e := newAgentEnv(t, `
name: ship
workspace: { source: new_branch }
steps:
  - id: slow
    shell: 'touch slow.txt; sleep 60'
  - id: shots
    branch:
      - when: "true"
        agent: implementer
        prompt: |
          first: write part.txt half
          first: silent 60s
          then: call set_output {"summary":"done"}
  - id: after
    shell: 'test -f slow.txt && test -f part.txt && test "$SKIPPED" = TrueTrue'
    env: { SKIPPED: "{{ steps.slow.skipped }}{{ steps.shots.skipped }}" }
  - id: ask
    ask_human: { message: "Go on?", choices: [yes] }
`, time.Minute)
	run := e.startRun("ship", nil)
	start := time.Now()
	e.skipWhenStarted(run, "slow", "slow.txt", "takes too long")
	e.skipWhenStarted(run, "shots.case1", "part.txt", "")
	item := e.openItem(run)
	if d := time.Since(start); d > 30*time.Second {
		t.Errorf("skipping took %s", d)
	}
	if s := e.step(run, "slow"); s.Status != store.StepSkipped || s.Error != "skipped by you: takes too long" {
		t.Errorf("slow: %+v", s)
	}
	if s := e.step(run, "shots.case1"); s.Status != store.StepSkipped || s.Error != "skipped by you" {
		t.Errorf("shots.case1: %+v", s)
	}
	ws := e.workspace(run)
	if got := e.git(ws, "status", "--porcelain"); got != "" {
		t.Errorf("not committed: %q", got)
	}
	// One that ended, or that isn't an agent or shell step, can't be.
	for _, id := range []string{"slow", "ask"} {
		if err := e.core.SkipStep(context.Background(), run, int64(e.step(run, id).ID), ""); !errors.Is(err, corec.ErrInvalid) {
			t.Errorf("skipping %s: %v", id, err)
		}
	}
	e.core.Shutdown(time.Second)
	e.start()
	e.answer(item, corec.Answer{Choice: "yes"})
	if r := e.wait(run, store.RunSucceeded, store.RunFailed); r.Status != store.RunSucceeded {
		t.Fatalf("run: %+v\n%s", r, e.dump(run))
	}
}

func TestAgentAbort(t *testing.T) {
	t.Parallel()
	e := newAgentEnv(t, `
name: ship
workspace: { source: new_branch }
steps:
  - id: once
    uses: fix
`, time.Minute)
	run := e.startRun("ship", nil)
	item := e.openItem(run)
	e.answer(item, corec.Answer{Choice: "abort"}) // during the hold
	if r := e.wait(run, store.RunAborted, store.RunSucceeded, store.RunFailed); r.Status != store.RunAborted {
		t.Fatalf("run: %+v\n%s", r, e.dump(run))
	}
}

// TestAgentStallsAndFails: silence with no tool running is a stall; an
// agent that never hands over output fails after the reminder.
func TestAgentStallsAndFails(t *testing.T) {
	t.Parallel()
	e := newAgentEnv(t, `
name: ship
workspace: { source: new_branch }
steps:
  - id: quiet
    agent: implementer
    prompt: "silent 30s"
    stall_timeout: 1s
    retry: { attempts: 1 }
`, time.Minute)
	run := e.startRun("ship", nil)
	r := e.wait(run, store.RunFailed, store.RunSucceeded)
	if r.Status != store.RunFailed || !strings.Contains(e.step(run, "quiet").Error, "stalled") {
		t.Errorf("run %+v, step %+v", r, e.step(run, "quiet"))
	}

	e2 := newAgentEnv(t, `
name: ship
workspace: { source: new_branch }
steps:
  - id: lazy
    agent: implementer
    prompt: "say done"
    retry: { backoff: 10ms }
`, time.Minute)
	run = e2.startRun("ship", nil)
	r = e2.wait(run, store.RunFailed, store.RunSucceeded)
	lazy := e2.step(run, "lazy")
	if r.Status != store.RunFailed || lazy.Attempts != 2 || !strings.Contains(lazy.Error, "even after a reminder") {
		t.Errorf("run %+v, step %+v", r, lazy)
	}
}

// TestAgentSlots: with limits.agents 1, a second run's agent step waits,
// shown as queued, until the first agent ends; then it runs. The first
// agent holds its slot until the second is queued: the second run
// prepares its workspace first, which is slow under -race or a busy
// machine.
func TestAgentSlots(t *testing.T) {
	t.Parallel()
	e := newAgentEnv(t, `
name: ship
inputs:
  hold: { type: string, default: silent 100ms }
workspace: { source: new_branch }
steps:
  - id: implement
    agent: implementer
    prompt: |
      {{ inputs.hold }}
      call set_output {"summary":"done"}
`, time.Minute)
	if err := os.WriteFile(filepath.Join(e.home, ".minimill", "config.yaml"), []byte("limits: { agents: 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	first := e.startRun("ship", map[string]any{"hold": "until release"})
	stepStatus := func(run string) string {
		steps, _ := e.st.ReadModel().Steps(context.Background(), store.RunID(run))
		for _, s := range steps {
			if s.StepID == "implement" {
				return s.Status
			}
		}
		return ""
	}
	for deadline := time.Now().Add(20 * time.Second); stepStatus(first) != store.StepRunning; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the first agent didn't start\n%s", e.dump(first))
		}
	}
	second := e.startRun("ship", nil)
	for deadline := time.Now().Add(20 * time.Second); stepStatus(second) != store.StepQueued; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the second agent should wait for a slot: %s\n%s", stepStatus(second), e.dump(second))
		}
	}
	if markers, _ := e.st.ReadModel().Markers(context.Background()); len(markers) != 1 {
		t.Errorf("only the running agent has a marker: %+v", markers)
	}
	if err := os.WriteFile(filepath.Join(e.workspace(first), "release"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, run := range []string{first, second} {
		if r := e.wait(run, store.RunSucceeded, store.RunFailed); r.Status != store.RunSucceeded {
			t.Fatalf("run %s: %s\n%s", run, r.Error, e.dump(run))
		}
	}
	events, _ := e.st.ReadModel().Events(context.Background(), store.RunID(second))
	var types []string
	for _, ev := range events {
		types = append(types, ev.Type)
	}
	if got := strings.Join(types, " "); !strings.Contains(got, "step.queued step.unqueued") {
		t.Errorf("second run's events: %s", got)
	}
	if got := e.dump(first); strings.Contains(got, "step.queued") {
		t.Errorf("the first run never waited:\n%s", got)
	}
}

// slowAgent is an agent step that takes long enough to be cut off.
const slowAgent = `
name: ship
workspace: { source: new_branch }
steps:
  - id: implement
    agent: implementer
    prompt: |
      silent 1s
      call set_output {"summary":"done"}
`

// stopWhileRunning starts the slow agent and stops Minimill once the
// agent's attempt has a marker.
func stopWhileRunning(e *env) string {
	e.t.Helper()
	run := e.startRun("ship", nil)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if markers, _ := e.st.ReadModel().Markers(context.Background()); len(markers) == 1 && strings.Contains(e.steps(run), "implement:running") {
			break
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("the agent step never started\n%s", e.dump(run))
		}
	}
	e.core.Shutdown(100 * time.Millisecond)
	return run
}

// TestAgentRetriedAfterStop: an agent step cut off by a planned stop (the
// daemon replaced) is retried on its own at the next start.
func TestAgentRetriedAfterStop(t *testing.T) {
	t.Parallel()
	e := newAgentEnv(t, slowAgent, 200*time.Millisecond)
	run := stopWhileRunning(e)
	e.start()
	if r := e.wait(run, store.RunSucceeded, store.RunFailed); r.Status != store.RunSucceeded {
		t.Fatalf("run: %+v\n%s", r, e.dump(run))
	}
	attempts, _ := e.st.ReadModel().Attempts(context.Background(), e.step(run, "implement").ID)
	if len(attempts) != 2 || attempts[0].Status != store.AttemptInterrupted || attempts[1].Status != store.StepSucceeded {
		t.Errorf("attempts: %+v", attempts)
	}
	items, _ := e.st.ReadModel().Inbox(context.Background(), store.InboxFilter{Run: store.RunID(run)})
	if len(items) != 1 || items[0].Status != store.InboxAnswered || !strings.Contains(string(items[0].Answer), `"retry"`) {
		t.Errorf("inbox: %+v", items)
	}
}

// TestAgentInterruptedByCrash: after a crash, the agent step waits for
// your decision, as every step does.
func TestAgentInterruptedByCrash(t *testing.T) {
	t.Parallel()
	e := newAgentEnv(t, slowAgent, 200*time.Millisecond)
	run := stopWhileRunning(e)
	// A crash leaves its markers unmarked.
	if _, err := e.st.DB().Exec(`UPDATE step_markers SET stopped = 0`); err != nil {
		t.Fatal(err)
	}
	e.start()
	item := e.openItem(run)
	if item.Kind != store.InboxInterrupted {
		t.Fatalf("item: %+v", item)
	}
	time.Sleep(300 * time.Millisecond)
	if attempts, _ := e.st.ReadModel().Attempts(context.Background(), e.step(run, "implement").ID); len(attempts) != 1 {
		t.Errorf("the step ran again on its own: %+v", attempts)
	}
}
