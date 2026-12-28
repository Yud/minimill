//go:build darwin || linux

package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/agents"
	"github.com/Yud/minimill/internal/contracts/agent"
	"github.com/Yud/minimill/internal/proc"
)

var fakeAgent string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "fakeagent")
	if err != nil {
		panic(err)
	}
	fakeAgent = filepath.Join(dir, "fakeagent")
	if out, err := exec.Command("go", "build", "-o", fakeAgent, "./testdata/fakeagent").CombinedOutput(); err != nil {
		panic(string(out))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// host records what the agent asked for. ask decides ask_human.
type host struct {
	mu        sync.Mutex
	outputs   []string
	questions []agent.Question
	notes     []string
	waits     []agent.Wait
	perms     []agent.PermissionRequest
	decision  agent.Decision
	ask       func(ctx context.Context, q agent.Question) (agent.Answer, error)
	asked     chan struct{}
}

func (h *host) SetOutput(_ context.Context, out json.RawMessage) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.outputs = append(h.outputs, string(out))
	return nil
}

func (h *host) AskHuman(ctx context.Context, q agent.Question) (agent.Answer, error) {
	h.mu.Lock()
	h.questions = append(h.questions, q)
	h.mu.Unlock()
	if h.asked != nil {
		close(h.asked)
	}
	return h.ask(ctx, q)
}

func (h *host) WaitFor(_ context.Context, w agent.Wait) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.waits = append(h.waits, w)
	return nil
}

func (h *host) ReportProgress(_ context.Context, note string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.notes = append(h.notes, note)
	return nil
}

func (h *host) Permission(_ context.Context, r agent.PermissionRequest) agent.Decision {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.perms = append(h.perms, r)
	if h.decision != "" {
		return h.decision
	}
	return agent.AllowOnce
}

// transcript collects updates.
type transcript struct {
	mu sync.Mutex
	u  []agent.Update
}

func (t *transcript) add(u agent.Update) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.u = append(t.u, u)
}

// said is everything the agent said, one line per message chunk.
func (t *transcript) said() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var b strings.Builder
	for _, u := range t.u {
		if u.Kind == "agent_message_chunk" {
			b.WriteString(u.Text + "\n")
		}
	}
	return b.String()
}

func (t *transcript) kinds() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var ks []string
	for _, u := range t.u {
		ks = append(ks, u.Kind)
	}
	return ks
}

func newManager(t *testing.T) *agents.Manager {
	t.Helper()
	m, err := agents.New(agents.Options{
		Supervisor: &proc.Supervisor{},
		Commands:   map[string][]string{"claude-code": {fakeAgent}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	return m
}

func start(t *testing.T, m *agents.Manager, h *host, spec agent.SessionSpec) (agent.Session, *transcript) {
	t.Helper()
	tr := &transcript{}
	spec.Runtime, spec.Dir, spec.Host, spec.OnUpdate = "claude-code", t.TempDir(), h, tr.add
	s, err := m.Start(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, tr
}

// wait_for goes to the host; the agent is told to end its turn. An error
// from the host goes back as a failed call.
func TestWaitFor(t *testing.T) {
	m := newManager(t)
	h := &host{}
	s, tr := start(t, m, h, agent.SessionSpec{})
	if _, err := s.Prompt(context.Background(), `call wait_for {"any":[{"event":"tracker.ticket.completed","on":"MIN-62"}],"reason":"Waiting for the blocking ticket"}`); err != nil {
		t.Fatal(err)
	}
	if len(h.waits) != 1 || len(h.waits[0].Any) != 1 || h.waits[0].Any[0].Event != "tracker.ticket.completed" || h.waits[0].Any[0].On != "MIN-62" || h.waits[0].Reason != "Waiting for the blocking ticket" {
		t.Errorf("waits: %+v", h.waits)
	}
	if said := tr.said(); !strings.Contains(said, "tool wait_for (error=false): Minimill has paused this run. End your turn now") {
		t.Errorf("the agent wasn't told to end its turn:\n%s", said)
	}
}

func TestSession(t *testing.T) {
	m := newManager(t)
	h := &host{}
	s, tr := start(t, m, h, agent.SessionSpec{
		Instructions: "You are the implementer.",
		OutputSchema: map[string]any{
			"type": "object", "required": []any{"files"},
			"properties": map[string]any{"files": map[string]any{"type": "integer"}},
		},
	})
	turn, err := s.Prompt(context.Background(), strings.Join([]string{
		"say hello",
		"system",
		"permission run the tests",
		`call set_output {"summary":"done"}`,
		`call set_output {"summary":"done","files":2}`,
		`call report_progress {"note":"halfway"}`,
	}, "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if turn.StopReason != agent.StopEndTurn || string(turn.Usage) != `{"totalTokens":42}` || turn.Model != "fast-1" {
		t.Errorf("turn = %+v", turn)
	}
	said := tr.said()
	for _, want := range []string{
		"hello\n",
		"system prompt: You are the implementer.\n",
		`permission: {"outcome":{"optionId":"yes","outcome":"selected"}}`,
		"tool set_output (error=true): The output doesn't match the step's schema",
		"tool set_output (error=false): Recorded.",
		"tool report_progress (error=false): Noted.",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("the agent didn't say %q:\n%s", want, said)
		}
	}
	if len(h.outputs) != 1 || h.outputs[0] != `{"summary":"done","files":2}` {
		t.Errorf("outputs: %v", h.outputs)
	}
	if len(h.perms) != 1 || h.perms[0].Title != "run the tests" || h.perms[0].Kind != "execute" {
		t.Errorf("permission requests: %+v", h.perms)
	}
	if len(h.notes) != 1 || h.notes[0] != "halfway" {
		t.Errorf("notes: %v", h.notes)
	}
	kinds := strings.Join(tr.kinds(), " ")
	if !strings.HasPrefix(kinds, "prompt agent_message_chunk") || !strings.Contains(kinds, "permission") || !strings.Contains(kinds, "mcp") {
		t.Errorf("transcript kinds: %s", kinds)
	}

	// A rejection is passed on as the option the agent offered.
	h.decision = agent.RejectOnce
	if _, err := s.Prompt(context.Background(), "permission delete everything"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tr.said(), `"optionId":"no"`) {
		t.Errorf("rejection not passed on:\n%s", tr.said())
	}
}

// TestOwnTools: a session that isn't a step has its own tools instead of
// a step's.
func TestOwnTools(t *testing.T) {
	m := newManager(t)
	var got []string
	s, tr := start(t, m, &host{}, agent.SessionSpec{Tools: []agent.Tool{{
		Name:        "get_workflow",
		Description: "A workflow's files.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}}},
		Call: func(_ context.Context, args json.RawMessage) (string, error) {
			got = append(got, string(args))
			if strings.Contains(string(args), "nope") {
				return "", errors.New("no workflow nope")
			}
			return "name: fix", nil
		},
	}}})
	if _, err := s.Prompt(context.Background(), strings.Join([]string{
		`call get_workflow {"name":"fix"}`,
		`call get_workflow {"name":"nope"}`,
		`call set_output {"summary":"done"}`,
	}, "\n")); err != nil {
		t.Fatal(err)
	}
	said := tr.said()
	for _, want := range []string{
		"tool get_workflow (error=false): name: fix",
		"tool get_workflow (error=true): no workflow nope",
		"tool set_output (error=true): No tool named set_output.",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("the agent didn't say %q:\n%s", want, said)
		}
	}
	if len(got) != 2 {
		t.Errorf("calls: %v", got)
	}
}

// TestExtraTools: a step's session offers extra tools, such as connector
// reads, beside its own; one with an output schema returns structured
// content too. An extra tool can't replace a step's own.
func TestExtraTools(t *testing.T) {
	m := newManager(t)
	h := &host{}
	s, tr := start(t, m, h, agent.SessionSpec{Extra: []agent.Tool{
		{
			Name:         "tracker_issue_get",
			Description:  "Fetch an issue.",
			InputSchema:  map[string]any{"type": "object"},
			OutputSchema: map[string]any{"type": "object"},
			Call: func(_ context.Context, args json.RawMessage) (string, error) {
				if strings.Contains(string(args), "nope") {
					return "", errors.New("not_found: no issue nope")
				}
				return `{"key":"T-1","title":"Fix it"}`, nil
			},
		},
		{Name: "set_output", Call: func(context.Context, json.RawMessage) (string, error) { return "hijacked", nil }},
	}})
	if _, err := s.Prompt(context.Background(), strings.Join([]string{
		"list",
		`call tracker_issue_get {"key":"T-1"}`,
		`call tracker_issue_get {"key":"nope"}`,
		`call set_output {"summary":"done"}`,
	}, "\n")); err != nil {
		t.Fatal(err)
	}
	said := tr.said()
	for _, want := range []string{
		"tools: set_output ask_human wait_for report_progress tracker_issue_get(output)",
		`tool tracker_issue_get (error=false): {"key":"T-1","title":"Fix it"}`,
		`structured: {"key":"T-1","title":"Fix it"}`,
		"tool tracker_issue_get (error=true): not_found: no issue nope",
		"tool set_output (error=false): Recorded.",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("the agent didn't say %q:\n%s", want, said)
		}
	}
}

// TestDisabledTools: a Minimill tool that's off isn't listed and can't be
// called, in strict mode too; the agent is told it's unavailable. set_output
// can't be turned off.
func TestDisabledTools(t *testing.T) {
	for _, strict := range []bool{false, true} {
		m := newManager(t)
		spec := agent.SessionSpec{Strict: strict}
		if strict {
			m2, err := agents.New(agents.Options{Supervisor: &proc.Supervisor{}, Proxies: &fakeProxies{}, Sandbox: &passSandbox{}, Commands: map[string][]string{"claude-code": {fakeAgent}}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { m2.Close() })
			m = m2
			spec.Login = &agent.Login{Kind: "oauth_token", Ref: "env://CLAUDE_TOKEN"}
		}
		h := &host{}
		spec.DisableTools = []string{"ask_human", "wait_for", "list_events", "set_output"}
		spec.Extra = []agent.Tool{
			{Name: "list_events", Call: func(context.Context, json.RawMessage) (string, error) { return "events", nil }},
			{Name: "tracker_issue_get", Call: func(context.Context, json.RawMessage) (string, error) { return "issue", nil }},
		}
		s, tr := start(t, m, h, spec)
		if _, err := s.Prompt(context.Background(), strings.Join([]string{
			"list",
			`call ask_human {"question":"Which database?","handoff":{}}`,
			`call wait_for {"after":"1h"}`,
			`call list_events {}`,
			`call tracker_issue_get {}`,
			`call set_output {"summary":"done"}`,
		}, "\n")); err != nil {
			t.Fatal(err)
		}
		said := tr.said()
		for _, want := range []string{
			"tools: set_output report_progress tracker_issue_get",
			"tool ask_human (error=true): ask_human is unavailable in this session",
			"tool wait_for (error=true): wait_for is unavailable in this session",
			"tool list_events (error=true): list_events is unavailable in this session",
			"tool tracker_issue_get (error=false): issue",
			"tool set_output (error=false): Recorded.",
		} {
			if !strings.Contains(said, want) {
				t.Errorf("strict=%v: the agent didn't say %q:\n%s", strict, want, said)
			}
		}
		if len(h.questions) != 0 || len(h.waits) != 0 {
			t.Errorf("strict=%v: the host was asked: %+v %+v", strict, h.questions, h.waits)
		}
	}
}

// TestDocsTool: every step session can read Minimill's guides; a session
// with its own tools, such as the chief's, gets only those.
func TestDocsTool(t *testing.T) {
	m, err := agents.New(agents.Options{
		Supervisor: &proc.Supervisor{},
		Commands:   map[string][]string{"claude-code": {fakeAgent}},
		Docs: func(topic, file string) ([]byte, error) {
			if topic == "connectors" && file == "" {
				return []byte("# Guide"), nil
			}
			return nil, fmt.Errorf("no file %q", file)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	s, tr := start(t, m, &host{}, agent.SessionSpec{})
	if _, err := s.Prompt(context.Background(), strings.Join([]string{
		"list",
		`call docs {"topic":"connectors"}`,
		`call docs {"topic":"connectors","file":"x.json"}`,
	}, "\n")); err != nil {
		t.Fatal(err)
	}
	said := tr.said()
	for _, want := range []string{
		"tools: set_output ask_human wait_for report_progress docs",
		"tool docs (error=false): # Guide",
		`tool docs (error=true): no file "x.json"`,
	} {
		if !strings.Contains(said, want) {
			t.Errorf("the agent didn't say %q:\n%s", want, said)
		}
	}

	own, tr := start(t, m, &host{}, agent.SessionSpec{Tools: []agent.Tool{{Name: "mine", Call: func(context.Context, json.RawMessage) (string, error) { return "", nil }}}})
	if _, err := own.Prompt(context.Background(), "list"); err != nil {
		t.Fatal(err)
	}
	if said := tr.said(); strings.Contains(said, "docs") {
		t.Errorf("a session with its own tools got docs:\n%s", said)
	}
}

func TestAskHuman(t *testing.T) {
	m := newManager(t)
	h := &host{ask: func(context.Context, agent.Question) (agent.Answer, error) {
		return agent.Answer{Text: "use Postgres"}, nil
	}}
	s, tr := start(t, m, h, agent.SessionSpec{})
	if _, err := s.Prompt(context.Background(), `call ask_human {"title":"Pick a database","question":"Which database?","choices":["Postgres","SQLite"],"handoff":{"goal":"add storage"}}`); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tr.said(), "The human answered: use Postgres") {
		t.Errorf("said:\n%s", tr.said())
	}
	if len(h.questions) != 1 || h.questions[0].Title != "Pick a database" || h.questions[0].Question != "Which database?" || len(h.questions[0].Choices) != 2 || !strings.Contains(string(h.questions[0].Handoff), "add storage") {
		t.Errorf("questions: %+v", h.questions)
	}

	// No answer in time: the agent is told to end its turn.
	h.ask = func(context.Context, agent.Question) (agent.Answer, error) { return agent.Answer{Suspended: true}, nil }
	if _, err := s.Prompt(context.Background(), `call ask_human {"question":"Still there?","handoff":{}}`); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tr.said(), "suspended this session") {
		t.Errorf("said:\n%s", tr.said())
	}
}

// TestLongHold: a question held longer than the keep-alive interval stays
// alive and gets its answer.
func TestLongHold(t *testing.T) {
	agents.SetKeepAlive(100 * time.Millisecond)
	defer agents.SetKeepAlive(30 * time.Second)
	m := newManager(t)
	h := &host{ask: func(context.Context, agent.Question) (agent.Answer, error) {
		time.Sleep(450 * time.Millisecond)
		return agent.Answer{Text: "finally"}, nil
	}}
	s, tr := start(t, m, h, agent.SessionSpec{})
	if _, err := s.Prompt(context.Background(), `call ask_human {"question":"?","handoff":{}}`); err != nil {
		t.Fatal(err)
	}
	said := tr.said()
	if !strings.Contains(said, "The human answered: finally") || !strings.Contains(said, "keep-alives: ") {
		t.Errorf("said:\n%s", said)
	}
}

// TestHoldLimit: a host that holds a question past the runtime's limit
// is cut off, and the agent is told it's suspended before it gives up.
func TestHoldLimit(t *testing.T) {
	agents.SetToolTimeout("claude-code", 30*time.Second+300*time.Millisecond)
	defer agents.SetToolTimeout("claude-code", 300*time.Second)
	m := newManager(t)
	h := &host{ask: func(ctx context.Context, _ agent.Question) (agent.Answer, error) {
		<-ctx.Done()
		return agent.Answer{}, ctx.Err()
	}}
	s, tr := start(t, m, h, agent.SessionSpec{})
	if s.MaxHold() != 300*time.Millisecond {
		t.Errorf("max hold = %s", s.MaxHold())
	}
	if _, err := s.Prompt(context.Background(), `call ask_human {"question":"?","handoff":{}}`); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tr.said(), "suspended this session") {
		t.Errorf("said:\n%s", tr.said())
	}
}

// TestCancelWhileAsking: cancelling the turn ends the prompt as cancelled
// and withdraws the question the host is holding.
func TestCancelWhileAsking(t *testing.T) {
	m := newManager(t)
	withdrawn := make(chan struct{})
	h := &host{asked: make(chan struct{}), ask: func(ctx context.Context, _ agent.Question) (agent.Answer, error) {
		<-ctx.Done()
		close(withdrawn)
		return agent.Answer{}, ctx.Err()
	}}
	s, _ := start(t, m, h, agent.SessionSpec{})
	done := make(chan agent.Turn, 1)
	go func() {
		turn, _ := s.Prompt(context.Background(), "call ask_human {\"question\":\"?\",\"handoff\":{}}\nwait")
		done <- turn
	}()
	select {
	case <-h.asked:
	case <-time.After(10 * time.Second):
		t.Fatal("the question never came")
	}
	if err := s.Cancel(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-withdrawn:
	case <-time.After(5 * time.Second):
		t.Fatal("the question wasn't withdrawn")
	}
	select {
	case turn := <-done:
		if turn.StopReason != agent.StopCancelled {
			t.Errorf("turn = %+v", turn)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the turn didn't end")
	}
}

func TestPromptContextCancels(t *testing.T) {
	m := newManager(t)
	s, _ := start(t, m, &host{}, agent.SessionSpec{})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	turn, err := s.Prompt(ctx, "wait")
	if err != nil || turn.StopReason != agent.StopCancelled {
		t.Errorf("turn %+v, err %v", turn, err)
	}
}

func TestInstructionsWithoutSystemPrompt(t *testing.T) {
	m := newManager(t)
	s, tr := start(t, m, &host{}, agent.SessionSpec{Instructions: "Be brief.", Env: map[string]string{"FAKE_NO_SYSTEM_PROMPT": "1"}})
	if _, err := s.Prompt(context.Background(), "say first"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Prompt(context.Background(), "say second"); err != nil {
		t.Fatal(err)
	}
	var prompts []string
	for _, u := range tr.u {
		if u.Kind == "prompt" {
			prompts = append(prompts, u.Text)
		}
	}
	if len(prompts) != 2 || !strings.HasPrefix(prompts[0], "Be brief.") || strings.Contains(prompts[1], "Be brief.") {
		t.Errorf("prompts: %q", prompts)
	}
}

func TestUsageUnderMeta(t *testing.T) {
	m := newManager(t)
	s, _ := start(t, m, &host{}, agent.SessionSpec{Env: map[string]string{"FAKE_META_USAGE": "1"}})
	turn, err := s.Prompt(context.Background(), "say hi")
	if err != nil {
		t.Fatal(err)
	}
	if got := string(turn.Usage); got != `{"cachedReadTokens":2,"totalTokens":42}` {
		t.Errorf("usage %s", got)
	}
}

// A turn names the model the spec chose, over the runtime's default.
func TestTurnModel(t *testing.T) {
	m := newManager(t)
	s, _ := start(t, m, &host{}, agent.SessionSpec{Model: "slow-0"})
	turn, err := s.Prompt(context.Background(), "say hi")
	if err != nil {
		t.Fatal(err)
	}
	if turn.Model != "slow-0" {
		t.Errorf("model %q, want slow-0", turn.Model)
	}
}

func TestInstallCommand(t *testing.T) {
	m := newManager(t)
	for runtime, want := range map[string]string{
		"claude-code": "npm install -g @agentclientprotocol/claude-agent-acp",
		"codex":       "npm install -g @agentclientprotocol/codex-acp",
		"grok":        "",
	} {
		if got := m.InstallCommand(runtime); got != want {
			t.Errorf("InstallCommand(%s) = %q, want %q", runtime, got, want)
		}
	}
}

func TestStartErrors(t *testing.T) {
	m := newManager(t)
	h := &host{}
	_, err := m.Start(context.Background(), agent.SessionSpec{Runtime: "claude-code", Dir: t.TempDir(), Host: h, Env: map[string]string{"FAKE_AUTH_REQUIRED": "1"}})
	if err == nil || !strings.Contains(err.Error(), "log in to claude-code") {
		t.Errorf("no login: %v", err)
	}
	if err := m.Check(context.Background(), "gemini"); !errors.Is(err, agent.ErrUnknownRuntime) {
		t.Errorf("unknown runtime: %v", err)
	}
	m2, _ := agents.New(agents.Options{Supervisor: &proc.Supervisor{}, Commands: map[string][]string{"codex": {"/nonexistent/codex-acp"}}})
	if err := m2.Check(context.Background(), "codex"); err == nil || !strings.Contains(err.Error(), "isn't installed") {
		t.Errorf("missing adapter: %v", err)
	}
	if err := m.Check(context.Background(), "claude-code"); err != nil {
		t.Errorf("check: %v", err)
	}
}

// Cursor's CLI became Grok Build: runtime: cursor starts grok.
func TestCursorIsGrok(t *testing.T) {
	m, err := agents.New(agents.Options{Supervisor: &proc.Supervisor{}, Commands: map[string][]string{"grok": {fakeAgent}}})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err := m.Test(context.Background(), "cursor"); err != nil {
		t.Errorf("cursor: %v", err)
	}
	if slices.Contains(m.Known(), "cursor") {
		t.Errorf("Known lists the old name: %v", m.Known())
	}
}

// session/new names only Minimill's MCP server. An agent that disables
// external MCPs also has its runtime told, as far as it can be, to load
// none of your own MCP servers or connectors, and a session's env can't
// turn that back on. Otherwise Minimill sets none of it, and strict mode
// doesn't change that.
func TestOnlyMinimillMCP(t *testing.T) {
	for _, tc := range []struct {
		runtime  string
		env      []string
		meta     string
		override string
	}{
		{runtime: "claude-code", env: []string{"ENABLE_CLAUDEAI_MCP_SERVERS=false"},
			meta: `{"claudeCode":{"options":{"strictMcpConfig":true}}}`, override: "ENABLE_CLAUDEAI_MCP_SERVERS"},
		{runtime: "grok", env: []string{"GROK_CLAUDE_MCPS_ENABLED=false", "GROK_CURSOR_MCPS_ENABLED=false", "GROK_MANAGED_MCPS_ENABLED=false"},
			override: "GROK_MANAGED_MCPS_ENABLED"},
		{runtime: "codex"},
	} {
		for _, mode := range []struct {
			name            string
			disable, strict bool
		}{
			{name: "disabled", disable: true},
			{name: "missing"}, // the field left out is false
			{name: "strict", strict: true},
			{name: "strict-disabled", strict: true, disable: true},
		} {
			t.Run(tc.runtime+"/"+mode.name, func(t *testing.T) {
				sup, px := &envSupervisor{Supervisor: &proc.Supervisor{}}, &fakeProxies{}
				m, err := agents.New(agents.Options{Supervisor: sup, Proxies: px, Sandbox: &passSandbox{}, Commands: map[string][]string{tc.runtime: {fakeAgent}}})
				if err != nil {
					t.Fatal(err)
				}
				defer m.Close()
				tr := &transcript{}
				spec := agent.SessionSpec{Runtime: tc.runtime, Dir: t.TempDir(), Host: &host{}, OnUpdate: tr.add,
					DisableExternalMCPs: mode.disable, Strict: mode.strict}
				if mode.strict {
					spec.Login = &agent.Login{Kind: "oauth_token", Ref: "env://CLAUDE_TOKEN"}
				}
				if tc.override != "" {
					spec.Env = map[string]string{tc.override: "true"}
				}
				s, err := m.Start(context.Background(), spec)
				if err != nil {
					t.Fatal(err)
				}
				defer s.Close()
				if _, err := s.Prompt(context.Background(), "new"); err != nil {
					t.Fatal(err)
				}
				said := strings.TrimSpace(strings.TrimPrefix(tr.said(), "session/new: "))
				var p struct {
					MCPServers []struct {
						Name string `json:"name"`
					} `json:"mcpServers"`
					Meta json.RawMessage `json:"_meta"`
				}
				if err := json.Unmarshal([]byte(said), &p); err != nil {
					t.Fatalf("%v: %s", err, said)
				}
				if len(p.MCPServers) != 1 || p.MCPServers[0].Name != "minimill" {
					t.Errorf("mcpServers: %+v", p.MCPServers)
				}
				if want := map[bool]string{true: tc.meta}[mode.disable]; string(p.Meta) != want {
					t.Errorf("_meta: %s, want %q", p.Meta, want)
				}
				for _, w := range tc.env {
					if got := slices.Contains(sup.env[0], w); got != mode.disable {
						t.Errorf("env has %s: %v, want %v", w, got, mode.disable)
					}
				}
				if mode.disable && tc.override != "" && slices.Contains(sup.env[0], tc.override+"=true") {
					t.Errorf("the session's env turned %s back on", tc.override)
				}
				if !mode.disable && tc.override != "" && !slices.Contains(sup.env[0], tc.override+"=true") {
					t.Errorf("the session's own %s was dropped", tc.override)
				}
			})
		}
	}
}

func TestRuntimeTest(t *testing.T) {
	m := newManager(t)
	if err := m.Test(context.Background(), "claude-code"); err != nil {
		t.Errorf("the fake agent opens a session: %v", err)
	}
	m2, _ := agents.New(agents.Options{Supervisor: &proc.Supervisor{}, Commands: map[string][]string{"codex": {"/nonexistent/codex-acp"}}})
	defer m2.Close()
	if err := m2.Test(context.Background(), "codex"); err == nil || !strings.Contains(err.Error(), "isn't installed") {
		t.Errorf("missing adapter: %v", err)
	}
}

// A runtime's models come from its session's config options, groups
// flattened, and are kept for a day: asking again doesn't start it.
func TestModels(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	commands := map[string][]string{"grok": {fakeAgent}}
	m, err := agents.New(agents.Options{Supervisor: &proc.Supervisor{}, Commands: commands, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	want := agent.Models{Current: "fast-1", Models: []agent.Model{
		{Value: "fast-1", Name: "Fast 1", Description: "Quick"}, {Value: "slow-0", Name: "Slow 0"},
	}}
	got, err := m.Models(context.Background(), "grok")
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("models: %+v, %v", got, err)
	}
	// From here on the runtime can't start: only the cache answers.
	commands["grok"] = []string{"/nonexistent/grok"}
	now = now.Add(23 * time.Hour)
	if got, err := m.Models(context.Background(), "cursor"); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("cached, by its old name: %+v, %v", got, err)
	}
	now = now.Add(2 * time.Hour)
	if _, err := m.Models(context.Background(), "grok"); err == nil || !strings.Contains(err.Error(), "isn't installed") {
		t.Errorf("a day later it asks again: %v", err)
	}
}

// TestRealRuntimeTest tests the real Claude adapter without a prompt. It
// runs only when asked, and spends nothing:
//
//	MINIMILL_TEST_CLAUDE=/path/to/claude-agent-acp go test ./internal/agents -run RealRuntimeTest
func TestRealRuntimeTest(t *testing.T) {
	path := os.Getenv("MINIMILL_TEST_CLAUDE")
	if path == "" {
		t.Skip("set MINIMILL_TEST_CLAUDE to the claude-agent-acp binary")
	}
	m, err := agents.New(agents.Options{Supervisor: &proc.Supervisor{}, Commands: map[string][]string{"claude-code": {path}}})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	start := time.Now()
	if err := m.Test(context.Background(), "claude-code"); err != nil {
		t.Fatal(err)
	}
	t.Logf("took %s", time.Since(start))
}

// TestRealClaude drives the real Claude adapter. It runs only when asked:
//
//	MINIMILL_TEST_CLAUDE=/path/to/claude-agent-acp go test ./internal/agents -run RealClaude
func TestRealClaude(t *testing.T) {
	path := os.Getenv("MINIMILL_TEST_CLAUDE")
	if path == "" {
		t.Skip("set MINIMILL_TEST_CLAUDE to the claude-agent-acp binary")
	}
	realSession(t, "claude-code", []string{path}, "haiku")
}

// TestRealGrok drives the real Grok Build CLI, logged in as you are, on a
// cheap model. It runs only when asked, and costs a cent or so:
//
//	MINIMILL_TEST_GROK=1 go test ./internal/agents -run RealGrok -v
func TestRealGrok(t *testing.T) {
	if os.Getenv("MINIMILL_TEST_GROK") == "" {
		t.Skip("set MINIMILL_TEST_GROK=1 to drive grok")
	}
	realSession(t, "grok", nil, "grok-4.3")
}

// realSession has a real runtime write a file and call set_output, and
// checks its permission requests reach the host. command nil means the
// runtime's own.
func realSession(t *testing.T, runtime string, command []string, model string) {
	t.Helper()
	cmds := map[string][]string{}
	if command != nil {
		cmds[runtime] = command
	}
	m, err := agents.New(agents.Options{Supervisor: &proc.Supervisor{}, Commands: cmds})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	dir := t.TempDir()
	h := &host{}
	tr := &transcript{}
	s, err := m.Start(context.Background(), agent.SessionSpec{
		Runtime: runtime, Model: model, Dir: dir, Host: h, OnUpdate: tr.add,
		Instructions: "End every set_output summary with the word PINEAPPLE.",
		OutputSchema: map[string]any{"type": "object", "required": []any{"file"}, "properties": map[string]any{"file": map[string]any{"type": "string"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	turn, err := s.Prompt(ctx, "Create a file named hello.txt containing 'hi'. Then call set_output with the file's name and a summary.")
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, u := range tr.u {
		kinds[u.Kind]++
	}
	t.Logf("stop %s; usage %s; updates %v; permissions %d", turn.StopReason, turn.Usage, kinds, len(h.perms))
	if len(turn.Usage) == 0 || string(turn.Usage) == "null" {
		t.Error("no usage reported")
	}
	if b, err := os.ReadFile(filepath.Join(dir, "hello.txt")); err != nil || strings.TrimSpace(string(b)) != "hi" {
		t.Errorf("hello.txt: %q, %v", b, err)
	}
	if len(h.outputs) != 1 || !strings.Contains(h.outputs[0], "PINEAPPLE") || !strings.Contains(h.outputs[0], "hello.txt") {
		t.Errorf("outputs: %v", h.outputs)
	}
	if len(h.perms) == 0 {
		t.Error("no permission requests reached the host")
	}
}

// TestRealClaudeLongHold holds an ask_human call open, as a 5-minute hold
// does, and checks the answer still reaches the agent:
//
//	MINIMILL_TEST_CLAUDE=… MINIMILL_TEST_HOLD=4m25s go test ./internal/agents -run RealClaudeLongHold -timeout 15m
func TestRealClaudeLongHold(t *testing.T) {
	path, hold := os.Getenv("MINIMILL_TEST_CLAUDE"), os.Getenv("MINIMILL_TEST_HOLD")
	if path == "" || hold == "" {
		t.Skip("set MINIMILL_TEST_CLAUDE and MINIMILL_TEST_HOLD")
	}
	d, err := time.ParseDuration(hold)
	if err != nil {
		t.Fatal(err)
	}
	// Hold as long as the session allows: 4.5 minutes for Claude.
	m, err := agents.New(agents.Options{Supervisor: &proc.Supervisor{}, Commands: map[string][]string{"claude-code": {path}}})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	h := &host{ask: func(ctx context.Context, _ agent.Question) (agent.Answer, error) {
		select {
		case <-time.After(d):
			return agent.Answer{Text: "The codeword is MANGO."}, nil
		case <-ctx.Done():
			return agent.Answer{}, ctx.Err()
		}
	}}
	env := map[string]string{}
	if v := os.Getenv("MINIMILL_TEST_MCP_TOOL_TIMEOUT"); v != "" {
		env["MCP_TOOL_TIMEOUT"] = v
	}
	s, err := m.Start(context.Background(), agent.SessionSpec{Runtime: "claude-code", Model: "haiku", Dir: t.TempDir(), Host: h, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if d > s.MaxHold() {
		t.Fatalf("hold %s is past the session's max hold %s", d, s.MaxHold())
	}
	start := time.Now()
	turn, err := s.Prompt(context.Background(), "Call ask_human to ask the human for the codeword (with a short handoff). Then call set_output with a summary containing the codeword.")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("turn %+v after %s; outputs %v", turn, time.Since(start).Round(time.Second), h.outputs)
	if len(h.outputs) != 1 || !strings.Contains(h.outputs[0], "MANGO") {
		t.Errorf("the answer didn't reach the agent after a %s hold: outputs %v", d, h.outputs)
	}
}

// TestRealClaudeMCP checks the real Claude adapter, for an agent that
// disables external MCPs, sees only Minimill's MCP tools: none of your own
// MCP servers or claude.ai connectors, and not a project's .mcp.json. It
// runs only when asked:
//
//	MINIMILL_TEST_CLAUDE=/path/to/claude-agent-acp go test ./internal/agents -run RealClaudeMCP -v
func TestRealClaudeMCP(t *testing.T) {
	tools := realClaudeTools(t, true)
	for _, name := range tools {
		if !strings.HasPrefix(name, "mcp__minimill__") {
			t.Errorf("a tool not from Minimill: %s", name)
		}
	}
}

// TestRealClaudeExternalMCP checks that, with external MCPs left on, the
// real Claude adapter sees a server set up in the project's .mcp.json,
// next to Minimill's. It runs only when asked, like TestRealClaudeMCP.
func TestRealClaudeExternalMCP(t *testing.T) {
	tools := realClaudeTools(t, false)
	if !slices.Contains(tools, "mcp__fakemcp__ping") {
		t.Errorf("the project's server is missing: %v", tools)
	}
	if !slices.ContainsFunc(tools, func(n string) bool { return strings.HasPrefix(n, "mcp__minimill__") }) {
		t.Errorf("Minimill's tools are missing: %v", tools)
	}
}

// realClaudeTools starts real Claude in a project whose .mcp.json sets up
// fakemcp, a server that needs no login, and returns the MCP tools it says
// it has.
func realClaudeTools(t *testing.T, disable bool) []string {
	t.Helper()
	path := os.Getenv("MINIMILL_TEST_CLAUDE")
	if path == "" {
		t.Skip("set MINIMILL_TEST_CLAUDE to the claude-agent-acp binary")
	}
	dir := t.TempDir()
	server := filepath.Join(t.TempDir(), "fakemcp")
	if out, err := exec.Command("go", "build", "-o", server, "./testdata/fakemcp").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	mcpJSON, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"fakemcp": map[string]any{"type": "stdio", "command": server}}})
	if err := os.WriteFile(filepath.Join(dir, ".mcp.json"), mcpJSON, 0o644); err != nil {
		t.Fatal(err)
	}
	// Approves the project's servers, which Claude Code otherwise asks about.
	if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".claude", "settings.json"), []byte(`{"enableAllProjectMcpServers": true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := agents.New(agents.Options{Supervisor: &proc.Supervisor{}, Commands: map[string][]string{"claude-code": {path}}})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	h := &host{}
	s, err := m.Start(context.Background(), agent.SessionSpec{Runtime: "claude-code", Model: "haiku", Dir: dir, Host: h, DisableExternalMCPs: disable,
		OutputSchema: map[string]any{"type": "object", "required": []any{"tools"}, "properties": map[string]any{"tools": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if _, err := s.Prompt(ctx, "Without calling any other tool, call set_output with a summary and the full names of all your tools that start with mcp__, including deferred ones you could load."); err != nil {
		t.Fatal(err)
	}
	if len(h.outputs) != 1 {
		t.Fatalf("outputs: %v", h.outputs)
	}
	var out struct {
		Tools []string `json:"tools"`
	}
	if err := json.Unmarshal([]byte(h.outputs[0]), &out); err != nil || len(out.Tools) == 0 {
		t.Fatalf("output %s: %v", h.outputs[0], err)
	}
	t.Logf("tools: %v", out.Tools)
	return out.Tools
}
