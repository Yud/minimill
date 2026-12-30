package core_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/config"
	"github.com/Yud/minimill/internal/contracts/agent"
	"github.com/Yud/minimill/internal/contracts/base"
	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
	"github.com/Yud/minimill/internal/contracts/workspace"
	"github.com/Yud/minimill/internal/core"
	"github.com/Yud/minimill/internal/proc"
	storeimpl "github.com/Yud/minimill/internal/store"
	"github.com/Yud/minimill/internal/workspaces"
)

// fakeWorkspaces gives each run a folder and runs shell commands in it for
// real, so cancel and timeouts kill real processes.
type fakeWorkspaces struct {
	root string
	mu   sync.Mutex
	runs []string
	// branches are the branches Ensure was asked to continue, "" for new.
	branches []string
	// checkErr is what Check says about the setup.
	checkErr error
	// named are the new branch names Ensure was asked for, "" for the
	// default; onRemote are the branches already on the remote.
	named    []string
	onRemote map[string]bool
	// strict records each command's Strict; a strict command that fails
	// is blocked by the fake rule "test rule".
	strict []bool
	// remote is your checkout's origin remote.
	remote string
	// slowStop is how long a cancelled command takes to stop.
	slowStop time.Duration
	// running counts the commands running now; resetWhileRunning says a
	// workspace was reset under one.
	running           int
	resetWhileRunning bool
	// released are the workspaces Release deleted; releaseErr makes one
	// fail; unpushed says what Unpushed finds, by workspace.
	released   []string
	releaseErr map[string]error
	unpushed   map[string]string
}

func (w *fakeWorkspaces) Ensure(ctx context.Context, spec workspace.Spec) (workspace.Workspace, error) {
	dir := filepath.Join(w.root, spec.Run)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return workspace.Workspace{}, err
	}
	w.mu.Lock()
	w.branches = append(w.branches, spec.Branch)
	w.named = append(w.named, spec.NewBranch)
	exists := w.onRemote[spec.NewBranch]
	w.mu.Unlock()
	if spec.Base == "gone" {
		return workspace.Workspace{}, fmt.Errorf("%w: %q", workspace.ErrNoBase, spec.Base)
	}
	base := cmp.Or(spec.Base, "main")
	if spec.Branch != "" {
		return workspace.Workspace{Path: dir, Branch: spec.Branch, Base: base, Continues: true}, nil
	}
	if exists {
		return workspace.Workspace{}, fmt.Errorf("%w: %q", workspace.ErrBranchExists, spec.NewBranch)
	}
	return workspace.Workspace{Path: dir, Branch: cmp.Or(spec.NewBranch, "minimill/"+spec.Run), Base: base}, nil
}

func (w *fakeWorkspaces) Exec(ctx context.Context, ws workspace.Workspace, c workspace.Command) (workspace.Result, error) {
	w.mu.Lock()
	w.runs = append(w.runs, c.Script)
	w.strict = append(w.strict, c.Strict)
	w.running++
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		w.running--
		w.mu.Unlock()
	}()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", c.Script)
	// Like the real supervisor, stop the whole process group: on Linux
	// the shell's children would otherwise keep the output pipe open.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	cmd.Dir = ws.Path
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	for k, v := range c.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	var out bytes.Buffer
	cmd.Stdout = io.MultiWriter(&out, c.Log)
	cmd.Stderr = cmd.Stdout
	err := cmd.Run()
	if ctx.Err() != nil {
		time.Sleep(w.slowStop)
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ctx.Err() == nil {
		res := workspace.Result{ExitCode: ee.ExitCode(), Tail: out.String()}
		if c.Strict {
			res.Blocked = "test rule"
		}
		return res, nil
	}
	if err != nil {
		return workspace.Result{}, err
	}
	return workspace.Result{Tail: out.String()}, nil
}

func (w *fakeWorkspaces) Commit(context.Context, workspace.Workspace, string) (string, error) {
	return "", nil
}
func (w *fakeWorkspaces) Reset(context.Context, workspace.Workspace, string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.resetWhileRunning = w.resetWhileRunning || w.running > 0
	return nil
}
func (w *fakeWorkspaces) Check(context.Context, workspace.Spec) error    { return w.checkErr }
func (w *fakeWorkspaces) Remote(context.Context, string) (string, error) { return w.remote, nil }
func (w *fakeWorkspaces) Diff(context.Context, workspace.Workspace, string, string) (string, error) {
	return "", nil
}
func (w *fakeWorkspaces) Push(context.Context, workspace.Workspace, workspace.PushSpec) (workspace.PushResult, error) {
	return workspace.PushResult{}, nil
}
func (w *fakeWorkspaces) Merge(context.Context, workspace.Workspace) (workspace.MergeResult, error) {
	return workspace.MergeResult{Clean: true}, nil
}
func (w *fakeWorkspaces) Release(_ context.Context, ws workspace.Workspace) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.releaseErr[ws.Path] != nil {
		return w.releaseErr[ws.Path]
	}
	w.released = append(w.released, ws.Path)
	return nil
}
func (w *fakeWorkspaces) Unpushed(_ context.Context, ws workspace.Workspace) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.unpushed[ws.Path], nil
}
func (w *fakeWorkspaces) Reopen(_ context.Context, ws workspace.Workspace) (workspace.Workspace, bool, error) {
	return ws, false, nil
}

// fakeConnectors answers jira.issue.get. Given events, it declares them,
// and its polls answer from pollFn.
type fakeConnectors struct {
	mu    sync.Mutex
	calls int
	// events are declared in jira's manifest; their queries too.
	events map[string]connector.EventDef
	// queries replaces the queries the events imply, to give them input
	// schemas.
	queries map[string]connector.Operation
	// pollFn answers a poll; nil answers with no events.
	pollFn func(scope base.Scope, watches []connector.Watch, cursor connector.Cursor) (connector.PollResult, error)
	polls  []fakePoll
	// prs counts the PRs github.pr.open opened.
	prs int
	// keys are the idempotency keys of the acts.
	keys []string
	// ticket holds more fields for the tickets jira.issue.get reads.
	ticket map[string]any
	// onlyIn are connectors only one scope has, as a project's own does.
	onlyIn map[string]base.Scope
}

// fakePoll is a poll the fake received.
type fakePoll struct {
	Scope   base.Scope
	Watches []connector.Watch
	Cursor  string
}

func (f *fakeConnectors) Manifest(ctx context.Context, scope base.Scope, name string) (connector.Manifest, error) {
	if s, ok := f.onlyIn[name]; ok && s != scope {
		return connector.Manifest{}, fmt.Errorf("no connector %q in scope %q", name, scope)
	}
	m := connector.Manifest{Name: name, Reads: map[string]connector.Operation{"issue.get": {}},
		Implements: map[string]connector.Implementation{connector.Tracker: {Version: 1, Reads: map[string]string{"ticket.get": "issue.get"}}}}
	if name == "github" {
		// Resource events, about the PRs runs open.
		return connector.Manifest{
			Name:      name,
			Resources: map[string]connector.Resource{"pr": {Ref: "github:{owner}/{repo}#{number}", Title: "PR #{number}"}},
			Events: map[string]connector.EventDef{
				"github.checks.completed": {Resource: "pr", Example: json.RawMessage(`{"conclusion": "failure", "url": "https://github.com/acme/app/pull/1"}`)},
				"github.pr.merged":        {Resource: "pr", PayloadSchema: json.RawMessage(`{"type":"object","properties":{"number":{"type":"integer"},"base":{"type":"string"},"url":{"type":"string"}}}`)},
				// A query event: about a branch, not a resource.
				"github.branch.updated": {Query: "branch.head", PayloadSchema: json.RawMessage(`{"type":"object","properties":{"repo":{"type":"string"},"branch":{"type":"string"},"sha":{"type":"string"},"previous_sha":{"type":"string"},"url":{"type":"string"}}}`)},
			},
			Queries: map[string]connector.Operation{"branch.head": {InputSchema: json.RawMessage(`{"type":"object","required":["repo"],"additionalProperties":false,"properties":{"repo":{"type":"string"},"branch":{"type":"string"}}}`)}},
			Actions: map[string]connector.Operation{"pr.open": {Outward: true, Creates: "pr", Agent: true}},
			Implements: map[string]connector.Implementation{connector.CodeHost: {
				Version: 1,
				Actions: map[string]string{"pr.open": "pr.open"},
				Events:  map[string]string{"checks.completed": "github.checks.completed", "pr.merged": "github.pr.merged", "branch.updated": "github.branch.updated"},
			}},
			Match: connector.Match{URLs: []string{"https://github.com/"}},
			Git:   &connector.Git{Hosts: []string{"github.com"}, Username: "x-access-token"},
		}, nil
	}
	if name == "widgets" {
		// A connector with a resource type and an event no other has.
		return connector.Manifest{
			Name:      name,
			Resources: map[string]connector.Resource{"widget": {Ref: "widget:{id}"}},
			Events:    map[string]connector.EventDef{"widgets.widget.done": {Resource: "widget", PayloadSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"color":{"type":"string"}}}`)}},
		}, nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if name == "jira" && f.events != nil {
		m.Events, m.Queries = f.events, map[string]connector.Operation{}
		for _, ev := range f.events {
			if ev.Query != "" {
				m.Queries[ev.Query] = connector.Operation{}
			}
		}
		for q, op := range f.queries {
			m.Queries[q] = op
		}
		if _, ok := f.events["jira.issue.assigned"]; ok {
			impl := m.Implements[connector.Tracker]
			impl.Events = map[string]string{"ticket.assigned": "jira.issue.assigned"}
			m.Implements = map[string]connector.Implementation{connector.Tracker: impl}
		}
		if _, ok := f.events["jira.issue.completed"]; ok {
			impl := m.Implements[connector.Tracker]
			impl.Events = maps.Clone(impl.Events)
			if impl.Events == nil {
				impl.Events = map[string]string{}
			}
			impl.Events["ticket.completed"] = "jira.issue.completed"
			m.Implements = map[string]connector.Implementation{connector.Tracker: impl}
			m.Resources = map[string]connector.Resource{"issue": {Ref: "jira:{key}", Resolve: "issue.get"}}
			m.Match = connector.Match{URLs: []string{"https://example.atlassian.net/"}}
		}
	}
	return m, nil
}
func (f *fakeConnectors) Check(context.Context, base.Scope, string) (connector.CheckResult, error) {
	return connector.CheckResult{Account: "sam-rivera"}, nil
}
func (f *fakeConnectors) Poll(_ context.Context, scope base.Scope, _ string, watches []connector.Watch, cursor connector.Cursor) (connector.PollResult, error) {
	f.mu.Lock()
	f.polls = append(f.polls, fakePoll{Scope: scope, Watches: watches, Cursor: string(cursor)})
	fn := f.pollFn
	f.mu.Unlock()
	if fn == nil {
		return connector.PollResult{}, nil
	}
	return fn(scope, watches, cursor)
}

// pollsSoFar returns the polls received.
func (f *fakeConnectors) pollsSoFar() []fakePoll {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.polls)
}
func (f *fakeConnectors) Act(_ context.Context, _ base.Scope, name, op string, _ json.RawMessage, key string) (json.RawMessage, error) {
	if name != "github" || op != "pr.open" {
		return nil, errors.New("no acts here")
	}
	f.mu.Lock()
	f.keys = append(f.keys, key)
	f.prs++
	n := f.prs
	f.mu.Unlock()
	return json.Marshal(map[string]any{"number": n, "url": fmt.Sprintf("https://github.com/acme/app/pull/%d", n), "resource": fmt.Sprintf("github:acme/app#%d", n), "created": true})
}
func (f *fakeConnectors) Read(ctx context.Context, scope base.Scope, name, op string, in json.RawMessage) (json.RawMessage, error) {
	f.mu.Lock()
	f.calls++
	out := maps.Clone(f.ticket)
	f.mu.Unlock()
	var args struct{ Key string }
	_ = json.Unmarshal(in, &args)
	if out == nil {
		out = map[string]any{}
	}
	maps.Copy(out, map[string]any{"key": args.Key, "summary": "Fix the login page", "changed": true})
	if _, ok := f.events["jira.issue.completed"]; ok {
		// A tracker that names tickets by key and web address, and knows
		// only some of them.
		key := args.Key[strings.LastIndex(args.Key, "/")+1:]
		if strings.HasPrefix(key, "GONE-") {
			return nil, errors.New("issue " + key + " does not exist")
		}
		out["key"], out["url"] = key, "https://example.atlassian.net/browse/"+key
	}
	return json.Marshal(out)
}

// projectID is the id of the project with the name, which runs and work
// items name it by.
func (e *env) projectID(name string) string {
	e.t.Helper()
	p, err := e.reg.Project(name)
	if err != nil {
		e.t.Fatal(err)
	}
	return p.ID
}

type env struct {
	noSandbox bool
	t         *testing.T
	home      string
	st        *storeimpl.Store
	reg       *config.Registry
	ws        *fakeWorkspaces
	// real is the Workspace manager on real git, used instead of ws when
	// set (newGitEnv).
	real  workspace.Workspaces
	conns *fakeConnectors
	// agents and hold, when set, give Core agent runtimes (newAgentEnv).
	agents agent.Runtimes
	hold   time.Duration
	// waitTimeout, waitCheck and waitFailures are Core's options of the same
	// names, for an agent's wait_for.
	waitTimeout, waitCheck time.Duration
	waitFailures           int
	// pollEvery, when set, is Core's PollEvery; the poller looks for
	// scopes due every 20ms.
	pollEvery time.Duration
	core      *core.Core
	// stop cancels the context Core was started with, as Ctrl-C does
	// the daemon's.
	stop context.CancelFunc
}

// newEnv sets up a project with workflows and starts Core.
func newEnv(t *testing.T, files map[string]string) *env {
	t.Helper()
	return newEnvWith(t, files, false)
}

func newEnvWith(t *testing.T, files map[string]string, realGit bool, opts ...func(*env)) *env {
	t.Helper()
	if testing.Short() {
		t.Skip("starts DBOS")
	}
	// Tests run in parallel and may share files: write to a copy.
	files = maps.Clone(files)
	home := t.TempDir()
	home, _ = filepath.EvalSymlinks(home)
	if _, ok := files[".minimill/projects.yaml"]; !ok {
		files[".minimill/projects.yaml"] = "- { path: ~/work/app }\n"
	}
	if realGit {
		gitCheckout(t, home)
	} else {
		files["work/app/.git/HEAD"] = "ref: refs/heads/main\n"
	}
	if _, ok := files["work/.minimill.yaml"]; !ok {
		files["work/.minimill.yaml"] = "connectors:\n  jira:\n    config: { base_url: \"https://example.atlassian.net\" }\n"
	}
	for name, body := range files {
		p := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e := &env{t: t, home: home, ws: &fakeWorkspaces{root: filepath.Join(home, "workspaces")}, conns: &fakeConnectors{}}
	var err error
	if realGit {
		e.real, err = workspaces.New(workspaces.Options{
			Home: filepath.Join(home, ".minimill"), Supervisor: &proc.Supervisor{},
			Getenv: func(k string) (string, bool) {
				switch k {
				case "PATH":
					return os.Getenv("PATH"), true
				case "HOME":
					return home, true
				}
				return "", false
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if e.reg, err = config.New(config.Options{Home: home}); err != nil {
		t.Fatal(err)
	}
	infos, err := e.reg.Workflows("app")
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range infos {
		if _, err := e.reg.AcceptWorkflow("app", in.Name); err != nil {
			t.Fatal(err)
		}
	}
	if e.st, err = storeimpl.Open(context.Background(), storeimpl.Options{Path: filepath.Join(home, ".minimill/minimill.db"), RunsDir: filepath.Join(home, ".minimill/runs")}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.st.Close() })
	for _, o := range opts {
		o(e)
	}
	e.start()
	return e
}

func (e *env) start() {
	e.t.Helper()
	var ws workspace.Workspaces = e.ws
	if e.real != nil {
		ws = e.real
	}
	ctx, stop := context.WithCancel(context.Background())
	e.stop = stop
	e.t.Cleanup(stop)
	c, err := core.New(ctx, core.Options{SandboxAvailable: !e.noSandbox, DB: e.st.DB(), Store: e.st, Registry: e.reg, Workspaces: ws, Connectors: e.conns, Agents: e.agents, Hold: e.hold,
		Sessions: filepath.Join(e.home, ".minimill", "sessions"), CacheDir: filepath.Join(e.home, ".minimill", "cache"), MCPCommand: []string{"/bin/minimill", "mcp", "--run"},
		PollEvery: e.pollEvery, PollTick: 20 * time.Millisecond,
		WaitTimeout: e.waitTimeout, WaitCheck: e.waitCheck, WaitFailures: e.waitFailures})
	if err != nil {
		e.t.Fatal(err)
	}
	if err := c.Launch(ctx); err != nil {
		e.t.Fatal(err)
	}
	e.core = c
	e.t.Cleanup(func() { c.Shutdown(2 * time.Second) })
}

func (e *env) startRun(workflow string, inputs map[string]any) string {
	e.t.Helper()
	id, err := e.core.StartRun(context.Background(), corec.StartRun{Project: "app", Workflow: workflow, Inputs: inputs})
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

// wait polls until the run reaches one of the statuses.
func (e *env) wait(run string, statuses ...string) store.Run {
	e.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		r, err := e.st.ReadModel().Run(context.Background(), store.RunID(run))
		if err == nil {
			for _, s := range statuses {
				if r.Status == s {
					return r
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	r, _ := e.st.ReadModel().Run(context.Background(), store.RunID(run))
	e.t.Fatalf("run %s is %s (%s), want %v\n%s", run, r.Status, r.Error, statuses, e.dump(run))
	return r
}

// openItem waits for an open inbox item of the run.
func (e *env) openItem(run string) store.InboxItem {
	e.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		items, _ := e.st.ReadModel().Inbox(context.Background(), store.InboxFilter{Run: store.RunID(run), Status: store.InboxOpen})
		if len(items) > 0 {
			return items[0]
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.t.Fatalf("no inbox item for run %s\n%s", run, e.dump(run))
	return store.InboxItem{}
}

// steps returns "id:status" for the run's steps, in order.
func (e *env) steps(run string) string {
	ss, _ := e.st.ReadModel().Steps(context.Background(), store.RunID(run))
	var out []string
	for _, s := range ss {
		id := s.StepID
		if s.Round > 0 {
			id = fmt.Sprintf("%s[%d]", id, s.Round)
		}
		out = append(out, id+":"+s.Status)
	}
	return strings.Join(out, " ")
}

func (e *env) step(run, id string) store.Step {
	ss, _ := e.st.ReadModel().Steps(context.Background(), store.RunID(run))
	for i := len(ss) - 1; i >= 0; i-- {
		if s := ss[i]; s.StepID == id && s.Status != store.StepSuperseded {
			return s
		}
	}
	e.t.Fatalf("no step %s in %s", id, e.steps(run))
	return store.Step{}
}

func (e *env) dump(run string) string {
	evs, _ := e.st.ReadModel().Events(context.Background(), store.RunID(run))
	var b strings.Builder
	for _, ev := range evs {
		fmt.Fprintf(&b, "  %s step=%d %s\n", ev.Type, ev.Step, ev.Data)
	}
	return b.String()
}

const fixWorkflow = `
name: fix
inputs:
  ticket: { type: string, required: true }
vars: { rounds: 3 }
workspace: { source: new_branch }
outcomes:
  pr_opened: succeeded
  nothing_to_do: succeeded
  rejected: failed
steps:
  - id: ticket
    action: jira.issue.get
    with: { key: "{{ inputs.ticket }}" }
  - id: changed
    branch:
      - when: not steps.ticket.output.changed
        end: nothing_to_do
  - id: work
    shell: "echo working > work.txt"
  - id: tests
    uses: test-loop
    repeat: { until: "output.passed", max: "{{ vars.rounds }}" }
    with: { previous: "{{ repeat.previous }}" }
  - id: approve
    ask_human:
      message: "Push {{ steps.ticket.output.key }} after {{ steps.tests.rounds }} rounds?"
      choices: [approve, { reject: { end: rejected } }]
  - id: done
    shell: 'echo "$SUMMARY" > done.txt'
    env: { SUMMARY: "{{ steps.ticket.output.summary }}" }
    end: pr_opened
`

// test-loop passes on its second round: the first writes a marker file.
const testLoop = `
name: test-loop
inputs:
  previous: { type: object, default: null }
output:
  passed: "{{ steps.test.output.exit_code == 0 }}"
  round_seen: "{{ inputs.previous is none }}"
steps:
  - id: test
    shell: "test -f ran || { touch ran; exit 1; }"
    allow_failure: true
`

func workflows(extra map[string]string) map[string]string {
	files := map[string]string{
		"work/app/.minimill/workflows/fix/workflow.yaml":       fixWorkflow,
		"work/app/.minimill/workflows/test-loop/workflow.yaml": testLoop,
	}
	for k, v := range extra {
		files[k] = v
	}
	return files
}

// TestRunToTheEnd runs a workflow with an action, a branch, shell steps, a
// repeated child workflow and a question, and checks what the Store saw.
func TestRunToTheEnd(t *testing.T) {
	t.Parallel()
	e := newEnv(t, workflows(nil))
	run := e.startRun("fix", map[string]any{"ticket": "ABC-1"})

	item := e.openItem(run)
	if item.Kind != store.InboxDecision || item.Title != "Push ABC-1 after 2 rounds?" {
		t.Errorf("question: %+v", item)
	}
	if r := e.wait(run, store.RunWaiting); r.Status != store.RunWaiting {
		t.Fatal(r)
	}
	if err := e.core.Answer(context.Background(), int64(item.ID), corec.Answer{Choice: "maybe"}); err == nil {
		t.Error("an answer that isn't a choice must be refused")
	}
	if err := e.core.Answer(context.Background(), int64(item.ID), corec.Answer{Choice: "approve", Text: "ship it"}); err != nil {
		t.Fatal(err)
	}
	r := e.wait(run, store.RunSucceeded, store.RunFailed)
	if r.Status != store.RunSucceeded || r.Outcome != "pr_opened" {
		t.Fatalf("run: %+v\n%s", r, e.dump(run))
	}
	want := "ticket:succeeded changed:succeeded prepare:succeeded work:succeeded tests:succeeded test[1]:succeeded test[2]:succeeded approve:succeeded done:succeeded"
	if got := e.steps(run); got != want {
		t.Errorf("steps:\n got %s\nwant %s", got, want)
	}
	tests := e.step(run, "tests")
	if !strings.Contains(string(tests.Output), `"passed":true`) {
		t.Errorf("tests output: %s", tests.Output)
	}
	b, _ := os.ReadFile(filepath.Join(e.ws.root, run, "done.txt"))
	if strings.TrimSpace(string(b)) != "Fix the login page" {
		t.Errorf("env reached the command: %q", b)
	}
	if !strings.Contains(string(e.step(run, "approve").Output), `"comment":"ship it"`) {
		t.Errorf("approve output: %s", e.step(run, "approve").Output)
	}
}

func TestOutcomeThatFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t, workflows(nil))
	run := e.startRun("fix", map[string]any{"ticket": "ABC-2"})
	item := e.openItem(run)
	if err := e.core.Answer(context.Background(), int64(item.ID), corec.Answer{Choice: "reject"}); err != nil {
		t.Fatal(err)
	}
	r := e.wait(run, store.RunFailed, store.RunSucceeded)
	if r.Status != store.RunFailed || r.Outcome != "rejected" {
		t.Errorf("run: %+v", r)
	}
}

func TestAbort(t *testing.T) {
	t.Parallel()
	e := newEnv(t, workflows(nil))
	run := e.startRun("fix", map[string]any{"ticket": "ABC-3"})
	item := e.openItem(run)
	if err := e.core.Answer(context.Background(), int64(item.ID), corec.Answer{Choice: "abort"}); err != nil {
		t.Fatal(err)
	}
	r := e.wait(run, store.RunAborted, store.RunFailed, store.RunSucceeded)
	if r.Status != store.RunAborted || e.step(run, "approve").Status != store.RunAborted {
		t.Errorf("run %+v, steps %s", r, e.steps(run))
	}
	if err := e.core.Answer(context.Background(), int64(item.ID), corec.Answer{Choice: "approve"}); !errors.Is(err, store.ErrAlreadyAnswered) && !errors.Is(err, store.ErrRunEnded) {
		t.Errorf("a second answer: %v", err)
	}
}

func TestRetryAndTimeout(t *testing.T) {
	t.Parallel()
	e := newEnv(t, map[string]string{
		"work/app/.minimill/workflows/flaky/workflow.yaml": `
name: flaky
workspace: { source: new_branch }
steps:
  - id: flaky
    shell: "n=$(cat n 2>/dev/null || echo 0); echo $((n+1)) > n; test $n -ge 2"
    retry: { attempts: 3, backoff: 10ms }
  - id: slow
    shell: "sleep 30"
    timeout: 300ms
`,
	})
	run := e.startRun("flaky", nil)
	r := e.wait(run, store.RunFailed, store.RunSucceeded)
	flaky := e.step(run, "flaky")
	if flaky.Status != store.StepSucceeded || flaky.Attempts != 3 {
		t.Errorf("flaky: %+v", flaky)
	}
	slow := e.step(run, "slow")
	if r.Status != store.RunFailed || slow.Status != store.StepFailed || !strings.Contains(slow.Error, "timed out after 300ms") {
		t.Errorf("run %+v, slow %+v", r, slow)
	}
	attempts, _ := e.st.ReadModel().Attempts(context.Background(), flaky.ID)
	if len(attempts) != 3 || attempts[0].Status != store.StepFailed || attempts[2].Status != store.StepSucceeded {
		t.Errorf("attempts: %+v", attempts)
	}
}

// TestMissingCommand: a shell step that runs a repo command the project
// doesn't set is skipped instead of running an empty command (which would
// pass). The skip ends the repeat around it, and the run goes on knowing
// the tests were skipped, like ticket-to-pr's tests step.
func TestMissingCommand(t *testing.T) {
	t.Parallel()
	e := newEnv(t, map[string]string{
		"work/app/.minimill/workflows/check/workflow.yaml": `
name: check
output: { passed: "{{ steps.test.output.exit_code == 0 }}" }
steps:
  - { id: test, shell: "{{ repo.commands.test }}", allow_failure: true }
`,
		"work/app/.minimill/workflows/ship/workflow.yaml": `
name: ship
workspace: { source: new_branch }
steps:
  - id: tests
    uses: check
    repeat: { until: "output.passed", max: 3 }
  - id: result
    branch:
      - when: steps.tests.skipped
        shell: "echo skipped > result"
      - when: not steps.tests.output.passed
        shell: "echo failed > result"
`,
	})
	run := e.startRun("ship", nil)
	if r := e.wait(run, store.RunSucceeded, store.RunFailed); r.Status != store.RunSucceeded {
		t.Fatalf("run: %+v\n%s", r, e.dump(run))
	}
	if got := e.steps(run); got != "tests:skipped prepare[1]:succeeded test[1]:skipped result:succeeded result.case1:succeeded" {
		t.Errorf("steps: %s", got)
	}
	test := e.step(run, "test")
	if !strings.Contains(test.Error, "no test command") || !strings.Contains(string(test.Output), `"missing_command":"test"`) {
		t.Errorf("test: %+v", test)
	}
	if b, _ := os.ReadFile(filepath.Join(e.ws.root, run, "result")); string(b) != "skipped\n" {
		t.Errorf("result = %q", b)
	}
}

// TestRepoCheckout: repo.checkout is the project's own folder, and
// repo.path the run's clone.
func TestRepoCheckout(t *testing.T) {
	t.Parallel()
	e := newEnv(t, map[string]string{
		"work/app/.minimill/workflows/where/workflow.yaml": `
name: where
workspace: { source: new_branch }
steps:
  - { id: where, shell: 'printf "%s\\n%s" "{{ repo.checkout }}" "{{ repo.path }}" > where' }
`,
	})
	run := e.startRun("where", nil)
	if r := e.wait(run, store.RunSucceeded, store.RunFailed); r.Status != store.RunSucceeded {
		t.Fatalf("run: %+v\n%s", r, e.dump(run))
	}
	b, _ := os.ReadFile(filepath.Join(e.ws.root, run, "where"))
	want := filepath.Join(e.home, "work", "app") + "\n" + filepath.Join(e.ws.root, run)
	if string(b) != want {
		t.Errorf("where = %q, want %q", b, want)
	}
}

func TestCancelMidStep(t *testing.T) {
	t.Parallel()
	e := newEnv(t, map[string]string{
		"work/app/.minimill/workflows/long/workflow.yaml": "name: long\nworkspace: { source: new_branch }\nsteps:\n  - { id: wait, shell: 'touch started; sleep 30' }\n",
	})
	run := e.startRun("long", nil)
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(e.ws.root, run, "started")); err == nil {
			break
		}
	}
	start := time.Now()
	if err := e.core.CancelRun(context.Background(), run, "wrong ticket"); err != nil {
		t.Fatal(err)
	}
	r := e.wait(run, store.RunCancelled)
	if r.Error != "cancelled by you: wrong ticket" || e.step(run, "wait").Status != store.RunCancelled {
		t.Errorf("run %+v, steps %s", r, e.steps(run))
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("cancel took %s", time.Since(start))
	}
	if err := e.core.CancelRun(context.Background(), run, ""); err != nil {
		t.Errorf("cancelling twice: %v", err)
	}
}

func TestPreparationFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t, workflows(map[string]string{
		"work/app/.minimill.yaml": "setup: 'echo installing; exit 3'\n",
	}))
	run := e.startRun("fix", map[string]any{"ticket": "ABC-4"})
	r := e.wait(run, store.RunFailed, store.RunSucceeded)
	if r.Status != store.RunFailed || !strings.HasPrefix(r.Error, "preparation failed: setup hook exited with 3") {
		t.Errorf("run: %+v", r)
	}
	if got := e.steps(run); got != "ticket:succeeded changed:succeeded prepare:failed" {
		t.Errorf("steps: %s", got)
	}
	log, err := e.st.Artifacts().Open(store.RunID(run), e.step(run, "prepare").ID, 1, "setup.log")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(log)
	log.Close()
	if !strings.Contains(string(b), "installing") {
		t.Errorf("setup log: %q", b)
	}
}

// TestNothingToDoNeverClones: the workspace is prepared just before the
// first step that needs it, so a run that ends before one never makes it.
func TestNothingToDoNeverClones(t *testing.T) {
	t.Parallel()
	e := newEnv(t, workflows(map[string]string{
		"work/app/.minimill/workflows/early/workflow.yaml": `
name: early
workspace: { source: new_branch }
outcomes: { nothing_to_do: succeeded }
steps:
  - id: ticket
    action: jira.issue.get
    with: { key: ABC-5 }
  - id: done
    branch:
      - when: steps.ticket.output.changed
        end: nothing_to_do
  - { id: work, shell: "echo working > work.txt" }
`,
	}))
	run := e.startRun("early", nil)
	if r := e.wait(run, store.RunSucceeded, store.RunFailed); r.Status != store.RunSucceeded || r.Outcome != "nothing_to_do" {
		t.Fatalf("run: %+v\n%s", r, e.dump(run))
	}
	if got := e.steps(run); got != "ticket:succeeded done:succeeded" {
		t.Errorf("steps: %s", got)
	}
	e.ws.mu.Lock()
	defer e.ws.mu.Unlock()
	if len(e.ws.branches) != 0 {
		t.Errorf("the workspace was prepared: %q", e.ws.branches)
	}
}

// TestBaseBranch: workspace.base is evaluated when the workspace is
// prepared, from the run's inputs, and repo.base follows it.
func TestBaseBranch(t *testing.T) {
	t.Parallel()
	e := newEnv(t, workflows(map[string]string{
		"work/app/.minimill/workflows/based/workflow.yaml": `
name: based
inputs:
  base: { type: string }
workspace: { source: new_branch, base: "{{ inputs.base or repo.base }}" }
steps:
  - { id: work, shell: "echo {{ repo.base }} > base.txt" }
`,
	}))
	for _, c := range []struct{ input, want string }{{"dev", "dev"}, {"", "main"}} {
		in := map[string]any{}
		if c.input != "" {
			in["base"] = c.input
		}
		run := e.startRun("based", in)
		if r := e.wait(run, store.RunSucceeded, store.RunFailed); r.Status != store.RunSucceeded {
			t.Fatalf("run: %+v\n%s", r, e.dump(run))
		}
		var ws workspace.Workspace
		_ = json.Unmarshal(e.step(run, "prepare").Output, &ws)
		b, _ := os.ReadFile(filepath.Join(e.ws.root, run, "base.txt"))
		if ws.Base != c.want || strings.TrimSpace(string(b)) != c.want {
			t.Errorf("base %q: recorded %q, repo.base %q", c.input, ws.Base, b)
		}
	}

	// A branch that isn't on the remote fails the run at once.
	run := e.startRun("based", map[string]any{"base": "gone"})
	r := e.wait(run, store.RunFailed, store.RunSucceeded)
	if r.Status != store.RunFailed || !strings.Contains(r.Error, `the base branch isn't on the remote: "gone"`) || e.step(run, "prepare").Attempts != 1 {
		t.Errorf("run: %+v\n%s", r, e.dump(run))
	}
}

// TestBaseFromTicket: the project's rule finds the base branch in the
// ticket the run read; a branch that isn't on the remote fails the run,
// naming the ticket, the field, its value and the branch.
func TestBaseFromTicket(t *testing.T) {
	t.Parallel()
	e := newEnv(t, workflows(map[string]string{
		".minimill/projects/app.yaml": "base_from_ticket: { field: labels, regex: '^base:(.+)$' }\n",
		"work/app/.minimill/workflows/based/workflow.yaml": `
name: based
inputs:
  ticket: { type: string }
workspace: { source: new_branch, base: "{{ base_from_ticket(steps.ticket.output) or repo.base }}" }
steps:
  - { id: ticket, action: tracker.ticket.get, with: { key: "{{ inputs.ticket }}" } }
  - { id: work, shell: "echo {{ repo.base }} > base.txt" }
`,
	}))
	for _, c := range []struct {
		labels []any
		want   string
	}{{[]any{"bug", "base:dev"}, "dev"}, {[]any{"bug"}, "main"}} {
		e.conns.mu.Lock()
		e.conns.ticket = map[string]any{"labels": c.labels}
		e.conns.mu.Unlock()
		run := e.startRun("based", map[string]any{"ticket": "ABC-1"})
		if r := e.wait(run, store.RunSucceeded, store.RunFailed); r.Status != store.RunSucceeded {
			t.Fatalf("run: %+v\n%s", r, e.dump(run))
		}
		var ws workspace.Workspace
		_ = json.Unmarshal(e.step(run, "prepare").Output, &ws)
		if ws.Base != c.want {
			t.Errorf("labels %v: base %q, want %q", c.labels, ws.Base, c.want)
		}
	}

	e.conns.mu.Lock()
	e.conns.ticket = map[string]any{"labels": []any{"base:gone"}}
	e.conns.mu.Unlock()
	run := e.startRun("based", map[string]any{"ticket": "ABC-2"})
	r := e.wait(run, store.RunFailed, store.RunSucceeded)
	if r.Status != store.RunFailed || !strings.Contains(r.Error, `ABC-2's labels "base:gone" gives "gone", which isn't a branch on the remote`) || e.step(run, "prepare").Attempts != 1 {
		t.Errorf("run: %+v\n%s", r, e.dump(run))
	}

	// The settings form's Test box.
	res, err := e.core.TestBaseRule(context.Background(), configc.RepoPath(filepath.Join(e.home, "work/app")), nil, "ABC-3")
	if err != nil || res.Ticket != "ABC-3" || res.Field != "labels" || res.Matched != "base:gone" || res.Branch != "gone" {
		t.Errorf("test: %+v, %v", res, err)
	}
	res, err = e.core.TestBaseRule(context.Background(), configc.RepoPath(filepath.Join(e.home, "work/app")),
		&configc.BaseRule{Field: "summary", Regex: `(\w+) the`, Branch: "fix/$1"}, "ABC-3")
	if err != nil || res.Value != "Fix the login page" || res.Branch != "fix/Fix" {
		t.Errorf("test with a draft rule: %+v, %v", res, err)
	}
}

// TestBranchName: workspace.branch names the run's branch, from the ticket
// it read. An empty or invalid name falls back to minimill/<run id>, and
// the prepare step says why; a name already on the remote fails the run
// without retries.
func TestBranchName(t *testing.T) {
	e := newEnv(t, workflows(map[string]string{
		"work/app/.minimill/workflows/named/workflow.yaml": `
name: named
inputs:
  ticket: { type: string }
  name: { type: string }
  title: { type: string }
workspace:
  source: new_branch
  branch: "{{ inputs.name or ((inputs.title or steps.ticket.output.summary) | slug(15)) }}"
steps:
  - { id: ticket, action: tracker.ticket.get, with: { key: "{{ inputs.ticket }}" } }
  - { id: work, shell: "echo {{ repo.branch }} > branch.txt" }
`,
	}))
	for _, c := range []struct{ name, title, want, note string }{
		{"", "", "fix-the-login", ""},
		{"", "?! --", "", "workspace.branch is empty"},
		{"minimill/a..b", "", "", `workspace.branch "minimill/a..b" isn't a valid branch name`},
	} {
		in := map[string]any{"ticket": "ABC-1"}
		if c.name != "" {
			in["name"] = c.name
		}
		if c.title != "" {
			in["title"] = c.title
		}
		run := e.startRun("named", in)
		if r := e.wait(run, store.RunSucceeded, store.RunFailed); r.Status != store.RunSucceeded {
			t.Fatalf("run: %+v\n%s", r, e.dump(run))
		}
		var out struct {
			workspace.Workspace
			BranchNote string `json:"branch_note"`
		}
		_ = json.Unmarshal(e.step(run, "prepare").Output, &out)
		want := cmp.Or(c.want, "minimill/"+run)
		b, _ := os.ReadFile(filepath.Join(e.ws.root, run, "branch.txt"))
		if out.Branch != want || strings.TrimSpace(string(b)) != want {
			t.Errorf("%+v: recorded %q, repo.branch %q, want %q", c, out.Branch, b, want)
		}
		if c.note == "" && out.BranchNote != "" || !strings.Contains(out.BranchNote, c.note) {
			t.Errorf("%+v: note %q", c, out.BranchNote)
		}
	}

	// A name on the remote, the base included, fails at once.
	e.ws.mu.Lock()
	e.ws.onRemote = map[string]bool{"minimill/MIN-42": true, "main": true}
	e.ws.mu.Unlock()
	for _, name := range []string{"minimill/MIN-42", "main"} {
		run := e.startRun("named", map[string]any{"ticket": "ABC-1", "name": name})
		r := e.wait(run, store.RunFailed, store.RunSucceeded)
		want := `branch "` + name + `" already exists on the remote: delete it to run this ticket again`
		if r.Status != store.RunFailed || !strings.Contains(r.Error, want) || e.step(run, "prepare").Attempts != 1 {
			t.Errorf("run: %+v\n%s", r, e.dump(run))
		}
	}
}

// TestBranchNameAfterRestart: once prepared, a run's branch name is on
// record. A run that resumes after a restart doesn't prepare again, so its
// own branch, pushed by then, doesn't fail it.
func TestBranchNameAfterRestart(t *testing.T) {
	e := newEnv(t, map[string]string{
		"work/app/.minimill/workflows/long/workflow.yaml": "name: long\nworkspace: { source: new_branch, branch: minimill/MIN-42 }\nsteps:\n  - { id: wait, shell: 'echo x >> ran; sleep 2' }\n  - { id: after, shell: 'echo {{ repo.branch }} > branch.txt' }\n",
	})
	run, _ := stopDuringShell(e)
	e.ws.mu.Lock()
	e.ws.onRemote = map[string]bool{"minimill/MIN-42": true} // as if it was pushed
	e.ws.mu.Unlock()
	e.start()
	if r := e.wait(run, store.RunSucceeded, store.RunFailed); r.Status != store.RunSucceeded {
		t.Fatalf("run: %+v\n%s", r, e.dump(run))
	}
	e.ws.mu.Lock()
	named := slices.Clone(e.ws.named)
	e.ws.mu.Unlock()
	if !slices.Equal(named, []string{"minimill/MIN-42"}) {
		t.Errorf("prepared %q, want once", named)
	}
	if b, _ := os.ReadFile(filepath.Join(e.ws.root, run, "branch.txt")); strings.TrimSpace(string(b)) != "minimill/MIN-42" {
		t.Errorf("repo.branch after the restart: %q", b)
	}
}

func TestStartRunChecks(t *testing.T) {
	t.Parallel()
	e := newEnv(t, workflows(nil))
	if _, err := e.core.StartRun(context.Background(), corec.StartRun{Project: "app", Workflow: "fix"}); err == nil || !strings.Contains(err.Error(), "inputs.ticket: is required") {
		t.Errorf("missing input: %v", err)
	}
	id, err := e.core.StartRun(context.Background(), corec.StartRun{Project: "app", Workflow: "fix", Inputs: map[string]any{"ticket": "X"}, RunID: "mine-1"})
	if err != nil || id != "mine-1" {
		t.Fatalf("%s, %v", id, err)
	}
	again, err := e.core.StartRun(context.Background(), corec.StartRun{Project: "app", Workflow: "fix", Inputs: map[string]any{"ticket": "X"}, RunID: "mine-1"})
	if err != nil || again != "mine-1" {
		t.Errorf("starting twice: %s, %v", again, err)
	}
	runs, _ := e.st.ReadModel().Runs(context.Background(), store.RunFilter{})
	if len(runs) != 1 {
		t.Errorf("runs: %d", len(runs))
	}
	generated := e.startRun("fix", map[string]any{"ticket": "Y"})
	if len(generated) != 26 {
		t.Errorf("ULID: %q", generated)
	}

	// A setup that can't make a workspace is refused before the run exists.
	e.ws.checkErr = errors.New("your checkout /work/app has no origin remote")
	if _, err := e.core.StartRun(context.Background(), corec.StartRun{Project: "app", Workflow: "fix", Inputs: map[string]any{"ticket": "Z"}}); !errors.Is(err, corec.ErrInvalid) || !strings.Contains(err.Error(), "no origin remote") {
		t.Errorf("broken setup: %v", err)
	}
	// No git identity is a problem on the git field, for the start form
	// to link to Settings.
	e.ws.checkErr = fmt.Errorf("%w: for /work/app", workspace.ErrNoIdentity)
	var ps configc.Problems
	if _, err := e.core.StartRun(context.Background(), corec.StartRun{Project: "app", Workflow: "fix", Inputs: map[string]any{"ticket": "Z"}}); !errors.As(err, &ps) || ps[0].Field != "git" || !strings.Contains(ps[0].Message, "Settings") {
		t.Errorf("no identity: %v", err)
	}
	if runs, _ := e.st.ReadModel().Runs(context.Background(), store.RunFilter{}); len(runs) != 2 {
		t.Errorf("a refused start made a run: %d runs", len(runs))
	}
}

// longShell is a workflow whose shell step takes 2 seconds.
var longShell = map[string]string{
	"work/app/.minimill/workflows/long/workflow.yaml": "name: long\nworkspace: { source: new_branch }\nsteps:\n  - { id: wait, shell: 'echo x >> ran; sleep 2' }\n  - { id: after, shell: 'true' }\n",
}

// stopDuringShell starts longShell and stops Minimill while its step runs.
// ran is the file the step appends an x to.
func stopDuringShell(e *env) (run, ran string) {
	e.t.Helper()
	run = e.startRun("long", nil)
	ran = filepath.Join(e.ws.root, run, "ran")
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(ran); err == nil {
			break
		}
	}
	e.core.Shutdown(100 * time.Millisecond)
	return run, ran
}

// TestShellRetriedAfterStop: a step cut off by a planned stop runs again on
// its own at the next start.
func TestShellRetriedAfterStop(t *testing.T) {
	t.Parallel()
	e := newEnv(t, maps.Clone(longShell))
	run, _ := stopDuringShell(e)
	e.start()
	if r := e.wait(run, store.RunSucceeded, store.RunFailed); r.Status != store.RunSucceeded {
		t.Fatalf("run: %+v\n%s", r, e.dump(run))
	}
	attempts, _ := e.st.ReadModel().Attempts(context.Background(), e.step(run, "wait").ID)
	if len(attempts) != 2 || attempts[0].Status != store.AttemptInterrupted || attempts[1].Status != store.StepSucceeded {
		t.Errorf("attempts: %+v", attempts)
	}
}

// TestInterruptedByRestart: Minimill crashes while a step runs; on the next
// start the step is marked interrupted, not run again, and waits for your
// decision.
func TestInterruptedByRestart(t *testing.T) {
	t.Parallel()
	e := newEnv(t, maps.Clone(longShell))
	run, ran := stopDuringShell(e)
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
	if b, _ := os.ReadFile(ran); strings.Count(string(b), "x") != 1 {
		t.Fatalf("the interrupted step ran again on its own: %q", b)
	}
	if err := e.core.Answer(context.Background(), int64(item.ID), corec.Answer{Choice: "retry"}); err != nil {
		t.Fatal(err)
	}
	r := e.wait(run, store.RunSucceeded, store.RunFailed)
	if r.Status != store.RunSucceeded {
		t.Fatalf("run: %+v\n%s", r, e.dump(run))
	}
	attempts, _ := e.st.ReadModel().Attempts(context.Background(), e.step(run, "wait").ID)
	if len(attempts) != 2 || attempts[0].Status != store.AttemptInterrupted || attempts[1].Status != store.StepSucceeded {
		t.Errorf("attempts: %+v", attempts)
	}
}

// retryFiles is a workflow whose steps fail until a file exists in the
// workspace, inside and outside a child workflow.
var retryFiles = map[string]string{
	"work/app/.minimill/workflows/ship/workflow.yaml": `
name: ship
workspace: { source: new_branch }
steps:
  - { id: first, shell: "echo first >> log" }
  - { id: check, shell: "test -f fixed" }
  - { id: inner, uses: inner }
  - { id: last, shell: "echo last >> log" }
`,
	"work/app/.minimill/workflows/inner/workflow.yaml": `
name: inner
steps:
  - { id: deep, shell: "test -f deep-fixed || sleep 30" }
`,
}

func (e *env) touch(run, file string) {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.ws.root, run, file), nil, 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) retry(run, stepID string) {
	e.t.Helper()
	if err := e.core.RetryFrom(context.Background(), run, int64(e.step(run, stepID).ID)); err != nil {
		e.t.Fatalf("retry from %s: %v\n%s", stepID, err, e.dump(run))
	}
}

// TestRetryRightAfterCancel: a cancelled run's old execution is still
// stopping when the run is retried. The retry waits for it: it could still
// change the workspace, or end the run that was just reopened.
func TestRetryRightAfterCancel(t *testing.T) {
	t.Parallel()
	e := newEnv(t, retryFiles)
	e.ws.slowStop = 300 * time.Millisecond
	run := e.startRun("ship", nil)
	e.wait(run, store.RunFailed)
	e.touch(run, "fixed")
	e.retry(run, "check")
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) && !strings.Contains(e.steps(run), "deep:running"); {
		time.Sleep(20 * time.Millisecond)
	}
	if err := e.core.CancelRun(context.Background(), run, ""); err != nil {
		t.Fatal(err)
	}
	e.touch(run, "deep-fixed")
	e.retry(run, "deep")
	e.ws.mu.Lock()
	early := e.ws.resetWhileRunning
	e.ws.mu.Unlock()
	if early {
		t.Error("the workspace was reset while the cancelled command still ran in it")
	}
	if r := e.wait(run, store.RunSucceeded, store.RunFailed, store.RunCancelled); r.Status != store.RunSucceeded {
		t.Fatalf("run: %+v\n%s", r, e.dump(run))
	}
}

// TestRetryAfterCancelWhileWaiting: a run cancelled while it waits for your
// answer stops waiting at once, and asks again when retried.
func TestRetryAfterCancelWhileWaiting(t *testing.T) {
	t.Parallel()
	e := newEnv(t, map[string]string{"work/app/.minimill/workflows/ask/workflow.yaml": `
name: ask
workspace: { source: new_branch }
steps:
  - id: ok
    ask_human: { message: "Go on?", choices: [yes] }
`})
	run := e.startRun("ask", nil)
	first := e.openItem(run)
	if err := e.core.CancelRun(context.Background(), run, ""); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	e.retry(run, "ok")
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("the retry took %s", d)
	}
	second := e.openItem(run)
	if second.ID == first.ID {
		t.Fatalf("the retried run shows the old question: %+v", second)
	}
	e.answer(second, corec.Answer{Choice: "yes"})
	if r := e.wait(run, store.RunSucceeded, store.RunFailed, store.RunCancelled); r.Status != store.RunSucceeded {
		t.Fatalf("run: %+v\n%s", r, e.dump(run))
	}
}

// TestRetryFrom: a run that failed at a step, then one cancelled inside a
// child workflow, is retried from the step after fixing the cause; earlier
// steps aren't run again, and the history keeps the replaced rows.
func TestRetryFrom(t *testing.T) {
	t.Parallel()
	e := newEnv(t, retryFiles)
	run := e.startRun("ship", nil)
	if r := e.wait(run, store.RunFailed, store.RunSucceeded); r.Status != store.RunFailed {
		t.Fatalf("run: %+v", r)
	}

	e.touch(run, "fixed")
	e.retry(run, "check")
	// The child's step now waits; cancel it there, then retry from it.
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if strings.Contains(e.steps(run), "deep:running") {
			break
		}
	}
	if err := e.core.CancelRun(context.Background(), run, ""); err != nil {
		t.Fatal(err)
	}
	e.wait(run, store.RunCancelled)

	e.touch(run, "deep-fixed")
	e.retry(run, "deep")
	r := e.wait(run, store.RunSucceeded, store.RunFailed, store.RunCancelled)
	if r.Status != store.RunSucceeded {
		t.Fatalf("run: %+v\n%s", r, e.dump(run))
	}
	want := "prepare:succeeded first:succeeded check:superseded check:succeeded inner:succeeded deep:superseded deep:succeeded last:succeeded"
	if got := e.steps(run); got != want {
		t.Errorf("steps:\n got %s\nwant %s", got, want)
	}
	b, _ := os.ReadFile(filepath.Join(e.ws.root, run, "log"))
	if string(b) != "first\nlast\n" {
		t.Errorf("steps ran again: %q", b)
	}

	// A succeeded run isn't retried: start a new one instead.
	err := e.core.RetryFrom(context.Background(), run, int64(e.step(run, "last").ID))
	if err == nil || !strings.Contains(err.Error(), "start a new run") {
		t.Errorf("retrying a succeeded run: %v", err)
	}
}
