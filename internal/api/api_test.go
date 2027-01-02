package api_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Yud/minimill/internal/api"
	"github.com/Yud/minimill/internal/contracts/agent"
	"github.com/Yud/minimill/internal/contracts/base"
	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
	corec "github.com/Yud/minimill/internal/contracts/core"
	secretsc "github.com/Yud/minimill/internal/contracts/secrets"
	"github.com/Yud/minimill/internal/contracts/store"
)

const token = "0123456789abcdef0123456789abcdef"

// fakeCore records commands and returns err.
type fakeCore struct {
	mu    sync.Mutex
	calls []string
	err   error
	// notices are what WorkflowNotices returns.
	notices []corec.WorkflowNotice
}

func (c *fakeCore) record(s string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, s)
	return c.err
}

func (c *fakeCore) StartRun(_ context.Context, r corec.StartRun) (string, error) {
	if err := c.record(fmt.Sprintf("start %s %s %v", r.Project, r.Workflow, r.Inputs)); err != nil {
		return "", err
	}
	return "run1", nil
}
func (c *fakeCore) SkipStep(_ context.Context, run string, step int64, reason string) error {
	return c.record(fmt.Sprintf("skip %s %d %s", run, step, reason))
}
func (c *fakeCore) CancelRun(_ context.Context, run, reason string) error {
	return c.record("cancel " + run + " " + reason)
}
func (c *fakeCore) RetryFrom(_ context.Context, run string, step int64) error {
	return c.record(fmt.Sprintf("retry %s %d", run, step))
}
func (c *fakeCore) Answer(_ context.Context, item int64, a corec.Answer) error {
	return c.record(fmt.Sprintf("answer %d %s %s", item, a.Choice, a.Text))
}
func (c *fakeCore) Dismiss(_ context.Context, item int64) error {
	return c.record(fmt.Sprintf("dismiss %d", item))
}
func (c *fakeCore) MarkDone(_ context.Context, run string, step int64, since time.Time) error {
	return c.record(fmt.Sprintf("mark-done %s %d %s", run, step, since.Format(time.RFC3339Nano)))
}
func (c *fakeCore) WorkflowNotices(context.Context) ([]corec.WorkflowNotice, error) {
	return c.notices, nil
}
func (c *fakeCore) RetryChild(_ context.Context, item int64) error {
	return c.record(fmt.Sprintf("retry-child %d", item))
}
func (c *fakeCore) CloseWorkItem(_ context.Context, key string) error {
	return c.record("close-work-item " + key)
}
func (c *fakeCore) Diff(_ context.Context, run string, step int64) (corec.Diff, error) {
	if err := c.record(fmt.Sprintf("diff %s %d", run, step)); err != nil {
		return corec.Diff{}, err
	}
	return corec.Diff{From: "abc", Patch: "+++ b/a.txt"}, nil
}
func (c *fakeCore) OpenSession(_ context.Context, run string) (corec.Session, error) {
	if err := c.record("session " + run); err != nil {
		return corec.Session{}, err
	}
	return corec.Session{Workspace: "/ws/" + run, Script: "/s/" + run + "/session.command", Command: "cd /ws && claude"}, nil
}
func (c *fakeCore) DeleteWorkspace(_ context.Context, run string) error {
	return c.record("delete " + run)
}

// fakeRead is a read model over a slice of events.
type fakeRead struct {
	mu              sync.Mutex
	events          []store.Event
	connectorEvents []store.ConnectorEvent
	decisions       []store.Decision
}

func (f *fakeRead) add(run string, typ string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := int64(len(f.events) + 1)
	f.events = append(f.events, store.Event{ID: id, Run: store.RunID(run), Type: typ, At: time.Unix(id, 0).UTC()})
}

func (f *fakeRead) Run(_ context.Context, id store.RunID) (store.Run, error) {
	if id == "run2" { // started by a trigger
		return store.Run{ID: id, Project: "app", Workflow: "ticket-to-pr", Status: store.RunRunning, WorkItem: "ACME-1", Trigger: "trg_a", CreatedAt: time.Unix(1, 0)}, nil
	}
	if id != "run1" {
		return store.Run{}, fmt.Errorf("run %s: %w", id, store.ErrNotFound)
	}
	return store.Run{ID: id, Project: "app", Workflow: "ticket-to-pr", Status: store.RunRunning, Inputs: json.RawMessage(`{"ticket":"A-1"}`), CreatedAt: time.Unix(1, 0)}, nil
}
func (f *fakeRead) Runs(_ context.Context, _ store.RunFilter) ([]store.Run, error) {
	r, _ := f.Run(context.Background(), "run1")
	return []store.Run{r}, nil
}
func (f *fakeRead) WorkflowRunCounts(_ context.Context, project string) (map[string]int, error) {
	if project == "prj_aaaaaaaaaaaaaaaa" {
		return map[string]int{"wf_ticket": 8}, nil
	}
	return nil, nil
}

func (f *fakeRead) Definition(context.Context, store.RunID) (store.Definition, error) {
	return store.Definition{Definition: json.RawMessage(`{"workflow":"ticket-to-pr"}`)}, nil
}
func (f *fakeRead) Steps(context.Context, store.RunID) ([]store.Step, error) {
	return []store.Step{{ID: 7, Workflow: "ticket-to-pr", StepID: "implement", Kind: "agent", Status: store.StepWaiting, Attempts: 1, StartedAt: time.Unix(2, 0)}}, nil
}
func (f *fakeRead) Attempts(_ context.Context, step store.StepID) ([]store.Attempt, error) {
	return []store.Attempt{{Step: step, Attempt: 1, Status: store.StepRunning}}, nil
}
func (f *fakeRead) Usage(context.Context, store.RunID) (json.RawMessage, error) {
	return json.RawMessage(`{"totalTokens":7}`), nil
}
func (f *fakeRead) Spans(context.Context, store.RunID) ([]store.Span, error) { return nil, nil }
func (f *fakeRead) Events(_ context.Context, id store.RunID) ([]store.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []store.Event
	for _, e := range f.events {
		if e.Run == id {
			out = append(out, e)
		}
	}
	return out, nil
}
func (f *fakeRead) SkippedWaits(context.Context, store.RunID) ([]store.SkippedWait, error) {
	return nil, nil
}
func (f *fakeRead) StepEvents(context.Context, store.StepID) ([]store.Event, error) { return nil, nil }
func (f *fakeRead) Since(_ context.Context, after int64, limit int) ([]store.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []store.Event
	for _, e := range f.events {
		if e.ID > after && len(out) < limit {
			out = append(out, e)
		}
	}
	return out, nil
}
func (f *fakeRead) LastEventID(context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return int64(len(f.events)), nil
}
func (f *fakeRead) Inbox(context.Context, store.InboxFilter) ([]store.InboxItem, error) {
	return []store.InboxItem{{ID: 3, Run: "run1", Step: 7, Attempt: 1, Kind: store.InboxQuestion, Title: "Docker?", Body: json.RawMessage(`{"agent":true}`), Status: store.InboxOpen}}, nil
}
func (f *fakeRead) WorkflowHealth(context.Context) ([]store.WorkflowHealth, error)  { return nil, nil }
func (f *fakeRead) Markers(context.Context) ([]store.Marker, error)                 { return nil, nil }
func (f *fakeRead) Cursor(context.Context, string, string) (json.RawMessage, error) { return nil, nil }
func (f *fakeRead) ConnectorEvent(_ context.Context, scope, id string) (store.ConnectorEvent, error) {
	for _, e := range f.connectorEvents {
		if e.Scope == scope && e.ID == id {
			return e, nil
		}
	}
	return store.ConnectorEvent{}, store.ErrNotFound
}
func (f *fakeRead) RunDecision(_ context.Context, run store.RunID) (store.Decision, error) {
	for _, d := range f.decisions {
		if d.Run == run && d.Outcome == store.DecisionStarted {
			return d, nil
		}
	}
	return store.Decision{}, store.ErrNotFound
}
func (f *fakeRead) matchingConnectorEvents(filter store.ConnectorEventFilter) []store.ConnectorEvent {
	var events []store.ConnectorEvent
	for _, event := range f.connectorEvents {
		if filter.Scope != "" && event.Scope != filter.Scope ||
			filter.Connector != "" && !strings.HasPrefix(event.Scope, filter.Connector+"@") ||
			filter.Type != "" && event.Type != filter.Type {
			continue
		}
		events = append(events, event)
	}
	return events
}
func (f *fakeRead) ConnectorEvents(_ context.Context, filter store.ConnectorEventFilter) ([]store.ConnectorEvent, error) {
	events := f.matchingConnectorEvents(filter)
	if filter.Limit > 0 {
		start := min(filter.Offset, len(events))
		events = events[start:min(start+filter.Limit, len(events))]
	}
	return events, nil
}
func (f *fakeRead) CountConnectorEvents(_ context.Context, filter store.ConnectorEventFilter) (int, error) {
	return len(f.matchingConnectorEvents(filter)), nil
}
func (f *fakeRead) Decisions(context.Context, string, string) ([]store.Decision, error) {
	return f.decisions, nil
}
func (f *fakeRead) TriggerDecisions(_ context.Context, trigger string, _ int) ([]store.Decision, error) {
	var out []store.Decision
	for _, d := range f.decisions {
		if d.Trigger == trigger {
			out = append(out, d)
		}
	}
	return out, nil
}
func (f *fakeRead) WorkItem(context.Context, string) (store.WorkItem, error) {
	return store.WorkItem{}, store.ErrNotFound
}
func (f *fakeRead) WorkItems(context.Context, store.WorkItemFilter) ([]store.WorkItem, error) {
	return nil, nil
}
func (f *fakeRead) RouteWaits(context.Context) ([]store.RouteWait, error) { return nil, nil }
func (f *fakeRead) Resources(_ context.Context, rf store.ResourceFilter) ([]store.Resource, error) {
	pr := store.Resource{Run: "run1", Step: 3, Ref: "github:acme/app#7", Title: "PR #7", URL: "https://github.com/acme/app/pull/7", WorkItem: "ACME-1"}
	if slices.Contains(rf.Runs, "run1") || slices.Contains(rf.WorkItems, "ACME-1") {
		return []store.Resource{pr}, nil
	}
	return nil, nil
}

// fakeFiles are run1's files created: an image, and a page that only
// downloads.
var fakeFiles = []store.File{
	{ID: 1, Run: "run1", Step: 7, Attempt: 1, Name: "shot.png", Title: "Home", Type: "image/png", Size: 3},
	{ID: 2, Run: "run1", Step: 7, Attempt: 1, Name: "page.html", Title: "Page", Type: "text/html; charset=utf-8", Size: 6},
}

func (f *fakeRead) Files(_ context.Context, runs []store.RunID) ([]store.File, error) {
	if slices.Contains(runs, "run1") {
		return fakeFiles, nil
	}
	return nil, nil
}

type fakeConfig struct {
	accepted *[]string
	// tf holds the triggers file; nil has none.
	tf *triggerFile
}

func (fakeConfig) Changes(string) ([]configc.Change, error) {
	return []configc.Change{{Kind: "workflow", Name: "ticket-to-pr", State: configc.ChangeModified, Current: "sha256:new", Accepted: "sha256:old"}}, nil
}
func (fakeConfig) ChangeDiff(_, kind, name string) (string, error) {
	if name != "ticket-to-pr" {
		return "", fmt.Errorf("%s %s: %w", kind, name, configc.ErrNoChange)
	}
	return "diff --git a/workflows/ticket-to-pr/workflow.yaml b/workflows/ticket-to-pr/workflow.yaml\n", nil
}
func (fakeConfig) Agents(string) ([]configc.AgentInfo, error) {
	return []configc.AgentInfo{
		{Name: "implementer", RunsOn: "claude-code", Hash: "sha256:a", UsedBy: []string{"ticket-to-pr"}},
		{Name: "reviewer", Runtime: "codex", RunsOn: "codex", Hash: "sha256:b", UsedBy: []string{}},
	}, nil
}
func (fakeConfig) SaveAgent(_ string, e configc.AgentEdit) (configc.AgentInfo, error) {
	if e.Hash == "" && e.Name == "implementer" {
		return configc.AgentInfo{}, fmt.Errorf("agent implementer: %w", configc.ErrExists)
	}
	if e.Instructions == "" {
		return configc.AgentInfo{}, configc.Problems{{Message: "the agent has no instructions"}}
	}
	return configc.AgentInfo{Name: e.Name, Runtime: e.Runtime, Instructions: e.Instructions, Hash: "sha256:new"}, nil
}
func (fakeConfig) DeleteAgent(_ string, _ configc.Origin, name, hash string) error {
	if name == "implementer" {
		return &configc.InUseError{Kind: "agent", Name: name, Workflows: []string{"ticket-to-pr"}}
	}
	return nil
}

func (fakeConfig) Workflow(_, name string) (configc.WorkflowDoc, error) {
	if name != "ticket-to-pr" {
		return configc.WorkflowDoc{}, fmt.Errorf("workflow %s: %w", name, configc.ErrNotFound)
	}
	return configc.WorkflowDoc{Name: name, Hash: "sha256:w", Files: []configc.WorkflowFile{{Path: "workflow.yaml", Content: "name: ticket-to-pr\n"}}, UsedBy: []string{}}, nil
}
func (fakeConfig) CheckWorkflow(_, name string, e configc.WorkflowEdit) (configc.WorkflowCheck, error) {
	if len(e.Files) == 0 {
		return configc.WorkflowCheck{}, configc.Problems{{Field: "files", Message: "a workflow's folder needs a workflow.yaml"}}
	}
	return configc.WorkflowCheck{Problems: configc.Problems{{Position: configc.Position{File: "w.yaml", Line: 3}, Message: "a step needs an id"}}}, nil
}
func (fakeConfig) SaveWorkflow(_, name string, e configc.WorkflowEdit) (configc.WorkflowDoc, error) {
	switch {
	case e.Hash == "" && name == "ticket-to-pr":
		return configc.WorkflowDoc{}, fmt.Errorf("workflow %s: %w", name, configc.ErrExists)
	case len(e.Files) == 0:
		return configc.WorkflowDoc{}, configc.Problems{{Field: "files", Message: "a workflow's folder needs a workflow.yaml"}}
	}
	return configc.WorkflowDoc{Name: name, Hash: "sha256:new", Files: e.Files}, nil
}
func (fakeConfig) DeleteWorkflow(_ string, _ configc.Origin, name, _ string) error {
	if name == "test-and-fix" {
		return &configc.InUseError{Kind: "workflow", Name: name, Workflows: []string{"ticket-to-pr"}}
	}
	return nil
}

func (fakeConfig) CheckWorkflowChanges(_, root string, cs []configc.WorkflowChange) (configc.WorkflowCheck, error) {
	if len(cs) == 0 {
		return configc.WorkflowCheck{}, errors.New("the change set is empty")
	}
	return configc.WorkflowCheck{Problems: configc.Problems{{Message: "checked " + root}}}, nil
}
func (fakeConfig) Import(project string, req configc.ImportRequest, preview bool) (configc.ImportPreview, error) {
	if project != "app" || req.Source != "builtin" {
		return configc.ImportPreview{}, configc.ErrNotFound
	}
	if !preview && (req.Overwrite["agent:dev"] != "hash" || req.SourceHashes["agent:dev"] != "source") {
		return configc.ImportPreview{}, configc.ErrChanged
	}
	return configc.ImportPreview{Items: []configc.ImportItem{{Kind: req.Kind, Name: req.Name, ClashHash: "hash", SourceHash: "source"}}}, nil
}

func (fakeConfig) ApplyWorkflowChanges(_ string, cs []configc.WorkflowChange) ([]configc.AppliedChange, error) {
	if cs[0].Hash == "sha256:old" {
		return nil, fmt.Errorf("workflow %s: %w", cs[0].Name, configc.ErrChanged)
	}
	return []configc.AppliedChange{{Name: cs[0].Name, Origin: cs[0].Origin, Hash: "sha256:after", Existed: true, Before: []configc.WorkflowFile{{Path: "workflow.yaml", Content: "old"}}}}, nil
}

func (fakeConfig) RenameWorkflow(_, name, to, hash string) (configc.WorkflowDoc, error) {
	if hash != "sha256:w" {
		return configc.WorkflowDoc{}, fmt.Errorf("workflow %s: %w", name, configc.ErrChanged)
	}
	return configc.WorkflowDoc{Name: to, ID: "wf_same", Hash: "sha256:renamed"}, nil
}

func (fakeConfig) AddProject(name, path string) (configc.Project, error) {
	switch {
	case path == "/work/app":
		return configc.Project{}, fmt.Errorf("%s: %w as project app", path, configc.ErrExists)
	case path == "/work/notrepo":
		return configc.Project{}, configc.Problems{{Field: "path", Message: "/work/notrepo isn't a git repo"}}
	}
	if name == "" {
		name = filepath.Base(path)
	}
	return configc.Project{Name: name, Path: configc.RepoPath(path)}, nil
}
func (fakeConfig) RenameProject(ref, to string) (configc.Project, error) {
	return configc.Project{ID: "prj_backend", Name: to, Path: "/work/backend"}, nil
}

func (fakeConfig) RemoveProject(name string) error {
	if name != "app" {
		return fmt.Errorf("project %q: %w", name, configc.ErrNotFound)
	}
	return nil
}
func (fakeConfig) Settings(configc.RepoPath) (configc.Settings, error) {
	return configc.Settings{Runtime: "claude-code", Connectors: map[string]configc.Connector{"jira": {Name: "jira", Scope: "/work/app"}}}, nil
}

func (fakeConfig) ProjectSettings(project string) (configc.ProjectSettings, error) {
	if project != "app" {
		return configc.ProjectSettings{}, fmt.Errorf("project %q: %w", project, configc.ErrNotFound)
	}
	return configc.ProjectSettings{Project: "app", File: "/home/.minimill/projects/app.yaml", Hash: "sha256:s1",
		Settings: map[string]any{"runtime": "codex"}, YAML: "# mine\nruntime: codex\n"}, nil
}
func (fakeConfig) SaveProjectSettings(project string, settings map[string]any, hash string) (configc.ProjectSettings, error) {
	if hash != "sha256:s1" {
		return configc.ProjectSettings{}, fmt.Errorf("settings: %w", configc.ErrChanged)
	}
	if settings["runtime"] == "BAD" {
		return configc.ProjectSettings{}, configc.Problems{{Field: "runtime", Message: "bad name"}}
	}
	return configc.ProjectSettings{Project: project, Hash: "sha256:s2", Settings: settings}, nil
}
func (fakeConfig) ImportProjectSettings(project string, data []byte, hash string) (configc.ProjectSettings, error) {
	return configc.ProjectSettings{Project: project, Hash: "sha256:s3", YAML: string(data)}, nil
}

type fakeRuntimes struct{}

func (fakeRuntimes) Known() []string { return []string{"claude-code", "codex"} }

func (fakeRuntimes) StrictNotice(runtime string) string {
	if runtime == "codex" {
		return "Own sandbox"
	}
	return ""
}

func (fakeRuntimes) Logins(runtime string) []agent.LoginKind {
	if runtime == "codex" {
		return nil
	}
	return []agent.LoginKind{{Kind: "api_key", Label: "API key", Help: "Make one."}}
}

func (fakeRuntimes) Test(_ context.Context, runtime string) error {
	if runtime == "codex" {
		return errors.New("log in to codex first")
	}
	return nil
}

type fakeSecrets struct{ stored map[secretsc.Ref]string }

func (f fakeSecrets) Store(_ context.Context, ref secretsc.Ref, value string) error {
	f.stored[ref] = value
	return nil
}

type fakeBaseRules struct{}

func (fakeBaseRules) TestBaseRule(_ context.Context, project configc.RepoPath, rule *configc.BaseRule, ticket string) (corec.BaseRuleTest, error) {
	switch {
	case ticket == "":
		return corec.BaseRuleTest{}, fmt.Errorf("%w: name a ticket", corec.ErrInvalid)
	case ticket == "NOPE-1":
		return corec.BaseRuleTest{}, errors.New("reading NOPE-1 with jira: not found")
	}
	field := "labels"
	if rule != nil {
		field = rule.Field
	}
	return corec.BaseRuleTest{Ticket: ticket, Field: field, Value: []any{"base:" + string(project)}, Matched: "base:" + string(project), Branch: string(project)}, nil
}

type fakeConnectors struct{}

func (fakeConnectors) Check(_ context.Context, scope base.Scope, name string) (connector.CheckResult, error) {
	if scope != "/work/app" || name != "jira" {
		return connector.CheckResult{}, fmt.Errorf("unexpected %s %s", scope, name)
	}
	return connector.CheckResult{}, errors.New("jira says 401: check the token")
}

func (fakeRuntimes) Models(_ context.Context, runtime string) (agent.Models, error) {
	if runtime == "codex" {
		return agent.Models{}, errors.New("log in to codex first")
	}
	return agent.Models{Current: "default", Models: []agent.Model{{Value: "default", Name: "Default"}, {Value: "sonnet", Name: "Sonnet"}}}, nil
}

func (fakeRuntimes) InstallCommand(runtime string) string {
	return "npm install -g " + runtime + "-acp"
}

func (fakeRuntimes) Check(_ context.Context, runtime string) error {
	if runtime == "codex" {
		return errors.New("codex-acp isn't installed")
	}
	return nil
}

func (f fakeConfig) Accept(_, kind, name, hash string) error {
	if hash != "sha256:new" {
		return fmt.Errorf("%s %s: %w", kind, name, configc.ErrChanged)
	}
	if f.accepted != nil {
		*f.accepted = append(*f.accepted, kind+" "+name)
	}
	return nil
}

func (fakeConfig) Decline(_, kind, name, hash string) error {
	if hash != "sha256:new" {
		return fmt.Errorf("%s %s: %w", kind, name, configc.ErrChanged)
	}
	return nil
}

func (fakeConfig) Projects() []configc.Project {
	return []configc.Project{{ID: "prj_aaaaaaaaaaaaaaaa", Name: "app", Path: "/work/app"}}
}
func (fakeConfig) ProjectEnvFile(p configc.Project) string {
	return "/home/.minimill/projects/" + p.ID + "/.env"
}
func (fakeConfig) Workflows(string) ([]configc.WorkflowInfo, error) {
	return []configc.WorkflowInfo{
		{Name: "ticket-to-pr", ID: "wf_ticket", Startable: true},
		{Name: "test-and-fix", UsedBy: []string{"ticket-to-pr"}},
	}, nil
}

type dirArtifacts struct{ root string }

func (a dirArtifacts) Path(run store.RunID, step store.StepID, attempt int, name string) (string, error) {
	return filepath.Join(a.root, string(run), strconv.Itoa(int(step)), strconv.Itoa(attempt), name), nil
}

func (a dirArtifacts) OpenFile(run store.RunID, step store.StepID, attempt int, name string) (io.ReadSeekCloser, error) {
	p, _ := a.Path(run, step, attempt, filepath.Join("files", name))
	return os.Open(p)
}

type env struct {
	t    *testing.T
	srv  *httptest.Server
	api  *api.Server
	core *fakeCore
	read *fakeRead
	arts dirArtifacts
	sec  fakeSecrets
	tf   *triggerFile
	trig *fakeTriggers
}

func newEnv(t *testing.T, web *fstest.MapFS) *env {
	t.Helper()
	e := &env{t: t, core: &fakeCore{}, read: &fakeRead{}, arts: dirArtifacts{root: t.TempDir()}, sec: fakeSecrets{stored: map[secretsc.Ref]string{}},
		tf: &triggerFile{version: "v1"}, trig: &fakeTriggers{}}
	o := api.Options{Core: e.core, Read: e.read, Artifacts: e.arts, Config: fakeConfig{tf: e.tf}, Triggers: e.trig, Runtimes: fakeRuntimes{}, Secrets: e.sec, Connectors: fakeConnectors{}, BaseRules: fakeBaseRules{}, PickFolder: func(context.Context) (string, error) { return "/work/picked", nil },
		GitIdentity: func(_ context.Context, dir string) (string, string) {
			if dir == "/work/app" {
				return "Dev", "dev@example.com"
			}
			return "", ""
		}, Token: token, Poll: 10 * time.Millisecond, Heartbeat: 50 * time.Millisecond, Logger: slog.New(slog.DiscardHandler),
		Chief: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, "chief "+r.Method+" "+r.URL.Path)
		})}
	o.ConnectorKinds = func(context.Context) ([]connector.Manifest, error) {
		return []connector.Manifest{{
			Name:      "tasks",
			Display:   connector.Display{Label: "Tasks", Config: []connector.ConfigField{{Key: "site", Label: "Site", Required: true}}, Credential: connector.CredentialHelp{Help: "A token."}},
			Resources: map[string]connector.Resource{"task": {Ref: "tasks:{key}", Noun: "task", NounPlural: "tasks"}},
			Reads:     map[string]connector.Operation{"task.get": {}},
			Events: map[string]connector.EventDef{
				"tasks.task.assigned": {Resource: "task", Query: "mine", PayloadSchema: json.RawMessage(`{"properties": {"key": {}, "url": {}}}`)},
				"tasks.list.updated":  {Query: "lists", PayloadSchema: json.RawMessage(`{"properties": {"url": {}}}`)},
			},
			Implements: map[string]connector.Implementation{connector.Tracker: {Version: 1,
				Reads: map[string]string{"ticket.get": "task.get"}, Events: map[string]string{"ticket.assigned": "tasks.task.assigned"}}},
		}}, nil
	}
	o.ConnectorList = fakeConnectorList{}
	o.Docs = func(topic, file string) ([]byte, error) {
		switch {
		case topic == "connectors" && file == "":
			return []byte("# Guide"), nil
		case topic == "connectors" && file == "a.json":
			return []byte(`{"x":1}`), nil
		}
		return nil, fmt.Errorf("no %s/%s: %w", topic, file, fs.ErrNotExist)
	}
	if web != nil {
		o.Web = *web
	}
	s, err := api.New(o)
	if err != nil {
		t.Fatal(err)
	}
	e.api = s
	e.srv = httptest.NewServer(s)
	t.Cleanup(e.srv.Close)
	return e
}

// do sends a request with the token, and JSON when body isn't empty.
func (e *env) do(method, path, body string, hdr ...string) *http.Response {
	e.t.Helper()
	req, err := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		if hdr[i] == "Host" {
			req.Host = hdr[i+1]
			continue
		}
		req.Header.Set(hdr[i], hdr[i+1])
	}
	res, err := noRedirect.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { res.Body.Close() })
	return res
}

var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func readBody(t *testing.T, res *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAuth(t *testing.T) {
	e := newEnv(t, nil)
	get := func(path string, set func(*http.Request)) *http.Response {
		req, _ := http.NewRequest("GET", e.srv.URL+path, nil)
		if set != nil {
			set(req)
		}
		res, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		return res
	}
	if res := get("/api/projects", nil); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("no token: %d", res.StatusCode)
	}
	if res := get("/api/projects", func(r *http.Request) { r.Header.Set("Authorization", "Bearer wrong") }); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong token: %d", res.StatusCode)
	}
	if res := e.do("GET", "/api/projects", ""); res.StatusCode != http.StatusOK {
		t.Errorf("bearer: %d", res.StatusCode)
	}
	// DNS rebinding: another name pointing at 127.0.0.1.
	if res := e.do("GET", "/api/projects", "", "Host", "evil.example:80"); res.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("foreign Host: %d", res.StatusCode)
	}
	if res := get("/", func(r *http.Request) { r.Host = "evil.example" }); res.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("foreign Host on the GUI: %d", res.StatusCode)
	}

	// The token in the URL becomes a cookie, and the URL loses it.
	res := get("/runs/run1?token="+token+"&tab=chat", nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/runs/run1?tab=chat" {
		t.Fatalf("exchange: %d → %q", res.StatusCode, res.Header.Get("Location"))
	}
	var cookie *http.Cookie
	for _, c := range res.Cookies() {
		if c.Name == api.CookieName {
			cookie = c
		}
	}
	if cookie == nil || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie = %+v", cookie)
	}
	if res := get("/api/projects", func(r *http.Request) { r.AddCookie(cookie) }); res.StatusCode != http.StatusOK {
		t.Errorf("cookie: %d", res.StatusCode)
	}
	if res := get("/?token=wrong", nil); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong token in URL: %d", res.StatusCode)
	}

	// Commands: another origin is refused, and so is a body that isn't JSON.
	if res := e.do("POST", "/api/runs/run1/cancel", `{}`, "Origin", "http://evil.example"); res.StatusCode != http.StatusForbidden {
		t.Errorf("cross-origin: %d", res.StatusCode)
	}
	if res := e.do("POST", "/api/runs/run1/cancel", `{}`, "Origin", e.srv.URL); res.StatusCode != http.StatusNoContent {
		t.Errorf("same origin: %d", res.StatusCode)
	}
	if res := e.do("POST", "/api/runs/run1/cancel", `{}`, "Content-Type", "text/plain"); res.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain: %d", res.StatusCode)
	}
}

func TestReads(t *testing.T) {
	e := newEnv(t, nil)
	e.read.add("run1", "run.created")
	e.read.add("run2", "run.created")

	res := e.do("GET", "/api/runs/run1", "")
	if res.StatusCode != http.StatusOK || res.Header.Get(api.LastEventHeader) != "2" {
		t.Fatalf("run: %d, last event %q", res.StatusCode, res.Header.Get(api.LastEventHeader))
	}
	var detail struct {
		Run struct {
			ID, Status string
			Inputs     map[string]string
			CreatedAt  string  `json:"created_at"`
			EndedAt    *string `json:"ended_at"`
			Resources  []struct {
				Ref, Title, URL string
				Step            int64
			}
		}
		Steps []struct {
			ID     int64  `json:"id"`
			StepID string `json:"step_id"`
			Status string
		}
		Inbox []struct {
			ID   int64 `json:"id"`
			Body map[string]any
		}
		Definition map[string]any
	}
	if err := json.NewDecoder(res.Body).Decode(&detail); err != nil {
		t.Fatal(err)
	}
	if detail.Run.ID != "run1" || detail.Run.Inputs["ticket"] != "A-1" || detail.Run.CreatedAt == "" || detail.Run.EndedAt != nil {
		t.Errorf("run = %+v", detail.Run)
	}
	if rs := detail.Run.Resources; len(rs) != 1 || rs[0].Title != "PR #7" || rs[0].URL != "https://github.com/acme/app/pull/7" || rs[0].Step != 3 || rs[0].Ref != "github:acme/app#7" {
		t.Errorf("resources = %+v", rs)
	}
	if body := readBody(t, e.do("GET", "/api/runs", "")); !strings.Contains(body, `"resources":[{"ref":"github:acme/app#7","title":"PR #7"`) || !strings.Contains(body, `"current_step":"implement"`) {
		t.Errorf("runs = %s", body)
	}
	if len(detail.Steps) != 1 || detail.Steps[0].StepID != "implement" || detail.Steps[0].Status != "waiting" {
		t.Errorf("steps = %+v", detail.Steps)
	}
	if len(detail.Inbox) != 1 || detail.Inbox[0].Body["agent"] != true || detail.Definition["workflow"] != "ticket-to-pr" {
		t.Errorf("inbox = %+v, definition = %v", detail.Inbox, detail.Definition)
	}

	if res := e.do("GET", "/api/runs/nope", ""); res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown run: %d", res.StatusCode)
	}
	if body := readBody(t, e.do("GET", "/api/runs/run1/events", "")); !strings.Contains(body, `"type":"run.created"`) || strings.Contains(body, "run2") {
		t.Errorf("events = %s", body)
	}
	if body := readBody(t, e.do("GET", "/api/runs/run1/steps/7/attempts", "")); !strings.Contains(body, `"attempt":1`) {
		t.Errorf("attempts = %s", body)
	}
	if res := e.do("GET", "/api/runs/run1/steps/x/attempts", ""); res.StatusCode != http.StatusBadRequest {
		t.Errorf("bad step id: %d", res.StatusCode)
	}
	if body := readBody(t, e.do("GET", "/api/projects/app/workflows", "")); !strings.Contains(body, `"startable":true`) {
		t.Errorf("workflows = %s", body)
	}
	if res := e.do("GET", "/api/nope", ""); res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown endpoint: %d", res.StatusCode)
	}
}

func TestCommands(t *testing.T) {
	e := newEnv(t, nil)
	res := e.do("POST", "/api/runs", `{"project":"app","workflow":"ticket-to-pr","inputs":{"ticket":"A-1"}}`)
	if res.StatusCode != http.StatusCreated || !strings.Contains(readBody(t, res), `"id":"run1"`) {
		t.Fatalf("start: %d", res.StatusCode)
	}
	e.do("POST", "/api/runs/run1/retry", `{"step":7}`)
	e.do("POST", "/api/inbox/3/answer", `{"choice":"skip","text":"docker is down"}`)
	e.do("DELETE", "/api/runs/run1/workspace", "")
	e.do("POST", "/api/inbox/4/dismiss", "")
	e.do("POST", "/api/runs/run1/mark-done", `{"step":7,"since":"2026-12-24T10:52:00.123456789Z"}`)
	e.do("POST", "/api/runs/run1/steps/7/skip", `{"reason":"it hangs"}`)
	want := []string{"start app ticket-to-pr map[ticket:A-1]", "retry run1 7", "answer 3 skip docker is down", "delete run1", "dismiss 4", "mark-done run1 7 2026-12-24T10:52:00.123456789Z", "skip run1 7 it hangs"}
	if fmt.Sprint(e.core.calls) != fmt.Sprint(want) {
		t.Errorf("calls = %q, want %q", e.core.calls, want)
	}

	if res := e.do("POST", "/api/runs/run1/retry", `{}`); res.StatusCode != http.StatusBadRequest {
		t.Errorf("retry without step: %d", res.StatusCode)
	}
	if res := e.do("POST", "/api/runs", `{"project":"app","flow":"x"}`); res.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown field: %d", res.StatusCode)
	}

	for _, c := range []struct {
		err  error
		code int
	}{
		{fmt.Errorf("x: %w", store.ErrNotFound), http.StatusNotFound},
		{fmt.Errorf("x: %w", corec.ErrInvalid), http.StatusBadRequest},
		{fmt.Errorf("x: %w", store.ErrAlreadyAnswered), http.StatusConflict},
		{fmt.Errorf("x: %w", store.ErrNotAllowed), http.StatusConflict},
		{configc.Problems{{Message: "input ticket is required"}}, http.StatusUnprocessableEntity},
		{&configc.Problems{{Message: "input ticket is required"}}, http.StatusUnprocessableEntity},
		{fmt.Errorf("disk on fire"), http.StatusInternalServerError},
	} {
		e.core.err = c.err
		res := e.do("POST", "/api/runs", `{"project":"app","workflow":"ticket-to-pr"}`)
		body := readBody(t, res)
		if res.StatusCode != c.code {
			t.Errorf("%v: %d, want %d", c.err, res.StatusCode, c.code)
		}
		if c.code == http.StatusUnprocessableEntity && !strings.Contains(body, "input ticket is required") {
			t.Errorf("problems missing: %s", body)
		}
	}
}

// sseReader reads server-sent events.
type sseReader struct {
	t  *testing.T
	sc *bufio.Scanner
}

func (e *env) stream(path string, hdr ...string) *sseReader {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	e.t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", e.srv.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "text/event-stream")
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" {
		e.t.Fatalf("content type %q", ct)
	}
	e.t.Cleanup(func() { res.Body.Close() })
	return &sseReader{t: e.t, sc: bufio.NewScanner(res.Body)}
}

// next returns the next event's id and data, skipping comments and pings.
func (r *sseReader) next() (id, data string) {
	r.t.Helper()
	ev := r.nextFull()
	return ev.id, ev.data
}

type sseEvent struct{ name, id, data string }

// nextFull returns the next event, skipping comments and pings.
func (r *sseReader) nextFull() sseEvent {
	r.t.Helper()
	var ev sseEvent
	done := make(chan struct{})
	go func() {
		defer close(done)
		for r.sc.Scan() {
			line := r.sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				ev.name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "id: "):
				ev.id = strings.TrimPrefix(line, "id: ")
			case strings.HasPrefix(line, "data: "):
				ev.data = strings.TrimPrefix(line, "data: ")
			case line == "" && ev.name == "ping":
				ev = sseEvent{} // a heartbeat
			case line == "" && ev.data != "":
				return
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		r.t.Fatal("no event within 5s")
	}
	return ev
}

func TestEventStream(t *testing.T) {
	e := newEnv(t, nil)
	e.read.add("run1", "run.created")

	// Without a starting point the stream begins after the newest event.
	live := e.stream("/api/events")
	e.read.add("run1", "run.started")
	if id, data := live.next(); id != "2" || !strings.Contains(data, `"type":"run.started"`) {
		t.Errorf("live: %s %s", id, data)
	}

	// From a snapshot's id, for one run.
	one := e.stream("/api/events?after=0&run=run2")
	e.read.add("run2", "run.created")
	if id, _ := one.next(); id != "3" {
		t.Errorf("run filter: first event %s, want 3", id)
	}

	// A reconnect resumes after Last-Event-ID.
	again := e.stream("/api/events", "Last-Event-ID", "1")
	if id, _ := again.next(); id != "2" {
		t.Errorf("resume: %s, want 2", id)
	}
	if res := e.do("GET", "/api/events?after=x", ""); res.StatusCode != http.StatusBadRequest {
		t.Errorf("bad after: %d", res.StatusCode)
	}
}

// TestEventStreamPing: a quiet stream sends an event named ping, which
// the GUI can see (a comment it can't), so it can tell a quiet stream from
// a dead one.
func TestEventStreamPing(t *testing.T) {
	e := newEnv(t, nil)
	live := e.stream("/api/events")
	done := make(chan string, 1)
	go func() {
		var name string
		for live.sc.Scan() {
			line := live.sc.Text()
			if strings.HasPrefix(line, "event: ") {
				name = strings.TrimPrefix(line, "event: ")
			}
			if strings.HasPrefix(line, "data: ") && name == "ping" {
				done <- line
				return
			}
		}
	}()
	select {
	case line := <-done:
		if line != "data: {}" {
			t.Errorf("ping data: %q", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no ping within 5s")
	}
}

// TestNotices: notices go out on the stream of every run, named and
// without an id, merged while waiting.
func TestNotices(t *testing.T) {
	e := newEnv(t, nil)
	all := e.stream("/api/events")
	one := e.stream("/api/events?after=0&run=run1")
	// A stream subscribes before it sends its headers, so these reach it.
	for range 3 {
		e.api.Notify(api.Notice{Type: api.NoticeChief, Project: "app"})
	}
	e.read.add("run1", "run.created")
	ev := all.nextFull()
	if ev.name != "notice" || ev.id != "" || ev.data != `{"type":"chief","project":"app"}` {
		t.Errorf("notice: %+v", ev)
	}
	if ev := all.nextFull(); ev.name != "" || ev.id != "1" {
		t.Errorf("after the notice, merged, comes the event: %+v", ev)
	}
	if ev := one.nextFull(); ev.name != "" || ev.id != "1" {
		t.Errorf("a run's stream has no notices: %+v", ev)
	}
}

// TestChiefMounted: the chief's routes reach its handler, behind the token.
func TestChiefMounted(t *testing.T) {
	e := newEnv(t, nil)
	for _, path := range []string{"/api/projects/app/chief", "/api/projects/app/chief/proposals/x/apply"} {
		res := e.do("POST", path, "{}")
		if body := readBody(t, res); body != "chief POST "+path {
			t.Errorf("%s: %d %s", path, res.StatusCode, body)
		}
	}
	req, _ := http.NewRequest("GET", e.srv.URL+"/api/projects/app/chief", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("without the token: %d", res.StatusCode)
	}
}

func TestTranscript(t *testing.T) {
	e := newEnv(t, nil)
	path, _ := e.arts.Path("run1", 7, 1, "transcript.jsonl")
	url := "/api/runs/run1/steps/7/attempts/1/transcript"

	// Nothing written yet: empty, not an error.
	if res := e.do("GET", url, ""); res.StatusCode != http.StatusOK || readBody(t, res) != "" {
		t.Errorf("missing transcript: %d", res.StatusCode)
	}
	follow := e.stream(url)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	line1 := `{"session":1,"kind":"prompt"}`
	fmt.Fprintln(f, line1)
	fmt.Fprint(f, `{"session":1,"kind":"agent_mess`) // half a line: not sent yet
	if id, data := follow.next(); data != line1 || id != strconv.Itoa(len(line1)+1) {
		t.Errorf("first line: %s %s", id, data)
	}
	fmt.Fprintln(f, `age_chunk"}`)
	_, data := follow.next()
	if data != `{"session":1,"kind":"agent_message_chunk"}` {
		t.Errorf("joined line: %s", data)
	}

	// Resuming from the first line's offset gives the second.
	resumed := e.stream(url, "Last-Event-ID", strconv.Itoa(len(line1)+1))
	if _, d := resumed.next(); d != data {
		t.Errorf("resumed: %s", d)
	}
	if body := readBody(t, e.do("GET", url, "")); strings.Count(body, "\n") != 2 {
		t.Errorf("whole transcript: %q", body)
	}
}

func TestWeb(t *testing.T) {
	e := newEnv(t, &fstest.MapFS{
		"index.html":    {Data: []byte("<div id=app></div>")},
		"assets/app.js": {Data: []byte("console.log(1)")},
	})
	for path, want := range map[string]string{
		"/":              "<div id=app></div>",
		"/runs/run1":     "<div id=app></div>",
		"/assets/app.js": "console.log(1)",
	} {
		res := e.do("GET", path, "")
		if body := readBody(t, res); res.StatusCode != http.StatusOK || body != want {
			t.Errorf("%s: %d %q", path, res.StatusCode, body)
		}
	}
	// Without a GUI, a page says so.
	plain := newEnv(t, nil)
	if body := readBody(t, plain.do("GET", "/", "")); !strings.Contains(body, "built without the GUI") {
		t.Errorf("no GUI: %q", body)
	}
}

func TestOutputLogAndDiff(t *testing.T) {
	e := newEnv(t, nil)
	path, _ := e.arts.Path("run1", 7, 1, "output.log")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("ok  pkg/a\r\nFAIL pkg/b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res := e.do("GET", "/api/runs/run1/steps/7/attempts/1/output", "")
	if body := readBody(t, res); res.Header.Get("Content-Type") != "text/plain; charset=utf-8" || !strings.Contains(body, "FAIL pkg/b") {
		t.Errorf("output: %s %q", res.Header.Get("Content-Type"), body)
	}
	follow := e.stream("/api/runs/run1/steps/7/attempts/1/output")
	if _, data := follow.next(); data != "ok  pkg/a" {
		t.Errorf("streamed line %q: carriage returns go", data)
	}
	if res := e.do("GET", "/api/runs/run1/steps/7/attempts/1/secrets", ""); res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown file: %d", res.StatusCode)
	}

	if body := readBody(t, e.do("GET", "/api/runs/run1/steps/7/diff", "")); !strings.Contains(body, `"from":"abc"`) || strings.Contains(body, `"to"`) {
		t.Errorf("diff = %s", body)
	}
	if body := readBody(t, e.do("GET", "/api/runs/run1/diff", "")); !strings.Contains(body, `"from":"abc"`) {
		t.Errorf("run diff = %s", body)
	}
	if got := e.core.calls[len(e.core.calls)-1]; got != "diff run1 0" {
		t.Errorf("run diff called %q", got)
	}
	e.core.err = fmt.Errorf("x: %w", store.ErrNotFound)
	if res := e.do("GET", "/api/runs/run1/steps/7/diff", ""); res.StatusCode != http.StatusNotFound {
		t.Errorf("diff without a workspace: %d", res.StatusCode)
	}
}

func TestChangesAndAccept(t *testing.T) {
	e := newEnv(t, nil)
	if body := readBody(t, e.do("GET", "/api/projects/app/changes", "")); !strings.Contains(body, `"state":"modified"`) || !strings.Contains(body, `"current":"sha256:new"`) {
		t.Errorf("changes = %s", body)
	}
	if body := readBody(t, e.do("GET", "/api/projects/app/changes/workflow/ticket-to-pr/diff", "")); !strings.Contains(body, "diff --git") {
		t.Errorf("diff = %s", body)
	}
	if res := e.do("GET", "/api/projects/app/changes/agent/nobody/diff", ""); res.StatusCode != http.StatusNotFound {
		t.Errorf("no change: %d", res.StatusCode)
	}
	if res := e.do("POST", "/api/projects/app/accept", `{"kind":"workflow","name":"ticket-to-pr","hash":"sha256:new"}`); res.StatusCode != http.StatusNoContent {
		t.Errorf("accept: %d", res.StatusCode)
	}
	if res := e.do("POST", "/api/projects/app/accept", `{"kind":"workflow","name":"ticket-to-pr","hash":"sha256:old"}`); res.StatusCode != http.StatusConflict {
		t.Errorf("a stale version: %d", res.StatusCode)
	}
}

func TestDecline(t *testing.T) {
	e := newEnv(t, nil)
	if res := e.do("POST", "/api/projects/app/decline", `{"kind":"agent","name":"dev","hash":"sha256:new"}`); res.StatusCode != http.StatusNoContent {
		t.Errorf("decline: %d", res.StatusCode)
	}
	if res := e.do("POST", "/api/projects/app/decline", `{"kind":"agent","name":"dev","hash":"sha256:old"}`); res.StatusCode != http.StatusConflict {
		t.Errorf("a stale version: %d", res.StatusCode)
	}
}

func TestProjectsAndSetup(t *testing.T) {
	e := newEnv(t, nil)
	body := readBody(t, e.do("GET", "/api/setup", ""))
	want := `{"runtimes":[{"name":"claude-code","logins":[{"kind":"api_key","label":"API key","help":"Make one."}]},{"name":"codex","error":"codex-acp isn't installed","install_command":"npm install -g codex-acp"}],"runtime":"claude-code","projects":1,"ready":true}`
	if strings.TrimSpace(body) != want {
		t.Errorf("setup = %s", body)
	}
	res := e.do("POST", "/api/projects", `{"path":"/work/api"}`)
	if b := readBody(t, res); res.StatusCode != http.StatusCreated || !strings.Contains(b, `"name":"api"`) {
		t.Errorf("add: %d %s", res.StatusCode, b)
	}
	if res := e.do("POST", "/api/projects", `{"path":"/work/app"}`); res.StatusCode != http.StatusConflict {
		t.Errorf("add an existing one: %d", res.StatusCode)
	}
	res = e.do("POST", "/api/projects", `{"path":"/work/notrepo"}`)
	if b := readBody(t, res); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(b, "git repo") {
		t.Errorf("add a folder that isn't a checkout: %d %s", res.StatusCode, b)
	}
	if res := e.do("POST", "/api/projects", `{}`); res.StatusCode != http.StatusBadRequest {
		t.Errorf("no path: %d", res.StatusCode)
	}
	if res := e.do("DELETE", "/api/projects/app", ""); res.StatusCode != http.StatusNoContent {
		t.Errorf("remove: %d", res.StatusCode)
	}
	if res := e.do("DELETE", "/api/projects/nope", ""); res.StatusCode != http.StatusNotFound {
		t.Errorf("remove an unknown one: %d", res.StatusCode)
	}
}

func TestProjectSettingsEndpoints(t *testing.T) {
	e := newEnv(t, nil)
	if b := readBody(t, e.do("GET", "/api/projects/app/settings", "")); !strings.Contains(b, `"settings":{"runtime":"codex"}`) || !strings.Contains(b, `"hash":"sha256:s1"`) ||
		!strings.Contains(b, `"strict_notices":{"reviewer":"Own sandbox"}`) || !strings.Contains(b, `"checkout_git":{"user_name":"Dev","user_email":"dev@example.com"}`) {
		t.Errorf("get: %s", b)
	}
	if res := e.do("GET", "/api/projects/nope/settings", ""); res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown project: %d", res.StatusCode)
	}
	res := e.do("PUT", "/api/projects/app/settings", `{"settings":{"runtime":"cursor"},"hash":"sha256:s1"}`)
	if b := readBody(t, res); res.StatusCode != http.StatusOK || !strings.Contains(b, `"hash":"sha256:s2"`) {
		t.Errorf("save: %d %s", res.StatusCode, b)
	}
	if res := e.do("PUT", "/api/projects/app/settings", `{"settings":{"runtime":"cursor"},"hash":"sha256:old"}`); res.StatusCode != http.StatusConflict {
		t.Errorf("stale: %d", res.StatusCode)
	}
	res = e.do("PUT", "/api/projects/app/settings", `{"settings":{"runtime":"BAD"},"hash":"sha256:s1"}`)
	if b := readBody(t, res); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(b, "bad name") {
		t.Errorf("invalid: %d %s", res.StatusCode, b)
	}
	res = e.do("GET", "/api/projects/app/settings/export", "")
	if b := readBody(t, res); b != "# mine\nruntime: codex\n" || !strings.Contains(res.Header.Get("Content-Disposition"), `filename="app.minimill.yaml"`) {
		t.Errorf("export: %q %v", b, res.Header)
	}
	res = e.do("POST", "/api/projects/app/settings/import", `{"yaml":"runtime: codex\n"}`)
	if b := readBody(t, res); res.StatusCode != http.StatusOK || !strings.Contains(b, `"yaml":"runtime: codex\n"`) {
		t.Errorf("import: %d %s", res.StatusCode, b)
	}
}

func TestSecretsAndTests(t *testing.T) {
	e := newEnv(t, nil)
	// By default, in the project's .env, under <CONNECTOR>_TOKEN or the
	// name given.
	env := "dotenv:///home/.minimill/projects/prj_aaaaaaaaaaaaaaaa/.env#"
	res := e.do("POST", "/api/projects/app/secrets", `{"connector":"my-jira","value":"tok-123"}`)
	if b := readBody(t, res); res.StatusCode != http.StatusOK || !strings.Contains(b, `"ref":"`+env+`MY_JIRA_TOKEN"`) {
		t.Errorf("store: %d %s", res.StatusCode, b)
	}
	e.do("POST", "/api/projects/app/secrets", `{"connector":"github","value":"gh-1","name":"GH_PAT"}`)
	// In the keychain when asked, under the project's id.
	e.do("POST", "/api/projects/app/secrets", `{"connector":"jira","value":"tok-9","store":"keychain"}`)
	want := map[secretsc.Ref]string{
		secretsc.Ref(env + "MY_JIRA_TOKEN"): "tok-123", secretsc.Ref(env + "GH_PAT"): "gh-1",
		"keychain://minimill/prj_aaaaaaaaaaaaaaaa/jira": "tok-9",
	}
	for ref, v := range want {
		if e.sec.stored[ref] != v {
			t.Errorf("stored %s = %q; all: %v", ref, e.sec.stored[ref], e.sec.stored)
		}
	}
	for _, body := range []string{`{"connector":"x","value":"v","store":"vault"}`, `{"connector":"x","value":"v","name":"1-bad"}`} {
		if res := e.do("POST", "/api/projects/app/secrets", body); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %d", body, res.StatusCode)
		}
	}
	if res := e.do("POST", "/api/projects/app/secrets", `{"connector":"../x","value":"v"}`); res.StatusCode != http.StatusBadRequest {
		t.Errorf("bad connector name: %d", res.StatusCode)
	}
	if res := e.do("POST", "/api/projects/nope/secrets", `{"connector":"jira","value":"v"}`); res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown project: %d", res.StatusCode)
	}

	if b := readBody(t, e.do("POST", "/api/runtimes/claude-code/test", "")); strings.TrimSpace(b) != `{"ok":true}` {
		t.Errorf("runtime test: %s", b)
	}
	if b := readBody(t, e.do("POST", "/api/runtimes/codex/test", "")); !strings.Contains(b, `"error":"log in to codex first"`) {
		t.Errorf("failed runtime test: %s", b)
	}
	if b := readBody(t, e.do("GET", "/api/runtimes/claude-code/models", "")); strings.TrimSpace(b) != `{"current":"default","models":[{"value":"default","name":"Default"},{"value":"sonnet","name":"Sonnet"}]}` {
		t.Errorf("runtime models: %s", b)
	}
	if b := readBody(t, e.do("GET", "/api/runtimes/codex/models", "")); strings.TrimSpace(b) != `{"models":[],"error":"log in to codex first"}` {
		t.Errorf("failed runtime models: %s", b)
	}
	if b := readBody(t, e.do("POST", "/api/projects/app/connectors/jira/test", "")); !strings.Contains(b, `"ok":false`) || !strings.Contains(b, "401") {
		t.Errorf("connector test: %s", b)
	}
	if res := e.do("POST", "/api/projects/app/connectors/asana/test", ""); res.StatusCode != http.StatusNotFound {
		t.Errorf("unconfigured connector: %d", res.StatusCode)
	}
	if b := readBody(t, e.do("POST", "/api/projects/app/base-rule/test", `{"ticket": "ABC-1"}`)); strings.TrimSpace(b) != `{"ticket":"ABC-1","field":"labels","value":["base:/work/app"],"matched":"base:/work/app","branch":"/work/app"}` {
		t.Errorf("base rule test: %s", b)
	}
	if b := readBody(t, e.do("POST", "/api/projects/app/base-rule/test", `{"ticket": "ABC-1", "rule": {"field": "project", "regex": "(.+)"}}`)); !strings.Contains(b, `"field":"project"`) {
		t.Errorf("base rule test with a draft rule: %s", b)
	}
	if b := readBody(t, e.do("POST", "/api/projects/app/base-rule/test", `{"ticket": "NOPE-1"}`)); !strings.Contains(b, `"error":"reading NOPE-1 with jira: not found"`) {
		t.Errorf("failed base rule test: %s", b)
	}
	if res := e.do("POST", "/api/projects/app/base-rule/test", `{}`); res.StatusCode != http.StatusBadRequest {
		t.Errorf("no ticket: %d", res.StatusCode)
	}
	if b := readBody(t, e.do("POST", "/api/pick-folder", "{}")); strings.TrimSpace(b) != `{"cancelled":false,"path":"/work/picked"}` {
		t.Errorf("pick folder: %s", b)
	}
	if b := readBody(t, e.do("GET", "/api/pick-folder", "")); strings.TrimSpace(b) != `{"available":true}` {
		t.Errorf("can pick a folder: %s", b)
	}
}

// Where there's no folder dialog, such as on Linux, the GUI is told before
// it offers one.
func TestNoFolderDialog(t *testing.T) {
	s, err := api.New(api.Options{Core: &fakeCore{}, Read: &fakeRead{}, Artifacts: dirArtifacts{root: t.TempDir()}, Config: fakeConfig{}, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/api/pick-folder", nil)
	r.Host = "127.0.0.1"
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if strings.TrimSpace(w.Body.String()) != `{"available":false}` {
		t.Errorf("can pick a folder: %d %s", w.Code, w.Body)
	}
}

func TestAgentsEndpoints(t *testing.T) {
	e := newEnv(t, nil)
	body := readBody(t, e.do("GET", "/api/projects/app/agents", ""))
	if !strings.Contains(body, `"used_by":["ticket-to-pr"]`) || !strings.Contains(body, `"runtime_error":"codex-acp isn't installed"`) || strings.Count(body, "runtime_error") != 1 {
		t.Errorf("agents = %s", body)
	}
	res := e.do("PUT", "/api/projects/app/agents/reviewer", `{"origin":"project","runtime":"codex","instructions":"Be strict.","hash":"sha256:b"}`)
	if b := readBody(t, res); res.StatusCode != http.StatusOK || !strings.Contains(b, `"name":"reviewer"`) {
		t.Errorf("save: %d %s", res.StatusCode, b)
	}
	if res := e.do("PUT", "/api/projects/app/agents/implementer", `{"origin":"project","runtime":"codex","instructions":"x"}`); res.StatusCode != http.StatusConflict {
		t.Errorf("create an existing one: %d", res.StatusCode)
	}
	if res := e.do("PUT", "/api/projects/app/agents/blank", `{"origin":"project","runtime":"codex"}`); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("invalid: %d", res.StatusCode)
	}
	res = e.do("DELETE", "/api/projects/app/agents/implementer?origin=project&hash=sha256:a", "")
	if b := readBody(t, res); res.StatusCode != http.StatusConflict || !strings.Contains(b, `"workflows":["ticket-to-pr"]`) {
		t.Errorf("delete in use: %d %s", res.StatusCode, b)
	}
	if res := e.do("DELETE", "/api/projects/app/agents/reviewer?origin=project&hash=sha256:b", ""); res.StatusCode != http.StatusNoContent {
		t.Errorf("delete: %d", res.StatusCode)
	}
}

func TestImportEndpoints(t *testing.T) {
	e := newEnv(t, nil)
	const url = "/api/projects/app/imports"
	const body = `{"source":"builtin","kind":"agent","name":"dev"}`
	res := e.do("POST", url+"/preview", body)
	if b := readBody(t, res); res.StatusCode != http.StatusOK || !strings.Contains(b, `"clash_hash":"hash"`) || !strings.Contains(b, `"source_hash":"source"`) {
		t.Fatalf("preview: %d %s", res.StatusCode, b)
	}
	if res := e.do("POST", url, body); res.StatusCode != http.StatusConflict {
		t.Fatal(res.StatusCode)
	}
	if res := e.do("POST", url, `{"source":"builtin","kind":"agent","name":"dev","overwrite":{"agent:dev":"hash"},"source_hashes":{"agent:dev":"source"}}`); res.StatusCode != http.StatusOK {
		t.Fatal(res.StatusCode)
	}
}

func TestWorkflowEndpoints(t *testing.T) {
	e := newEnv(t, nil)
	if b := readBody(t, e.do("GET", "/api/projects/app/workflows", "")); !strings.Contains(b, `"runs":8`) || !strings.Contains(b, `"used_by":["ticket-to-pr"]`) {
		t.Errorf("list: %s", b)
	}
	if b := readBody(t, e.do("GET", "/api/projects/app/workflows/ticket-to-pr", "")); !strings.Contains(b, `"hash":"sha256:w"`) || !strings.Contains(b, `"path":"workflow.yaml"`) {
		t.Errorf("open: %s", b)
	}
	if res := e.do("GET", "/api/projects/app/workflows/nope", ""); res.StatusCode != http.StatusNotFound {
		t.Errorf("open a missing one: %d", res.StatusCode)
	}
	// Problems in a draft are the answer: 200, also for a bad folder.
	res := e.do("POST", "/api/projects/app/workflows/ticket-to-pr/check", `{"files":[{"path":"workflow.yaml","content":"x"}]}`)
	if b := readBody(t, res); res.StatusCode != http.StatusOK || !strings.Contains(b, `"Line":3`) || !strings.Contains(b, `"workflows":{}`) {
		t.Errorf("check: %d %s", res.StatusCode, b)
	}
	res = e.do("POST", "/api/projects/app/workflows/ticket-to-pr/check", `{"files":[]}`)
	if b := readBody(t, res); res.StatusCode != http.StatusOK || !strings.Contains(b, "needs a workflow.yaml") {
		t.Errorf("check a bad folder: %d %s", res.StatusCode, b)
	}
	res = e.do("PUT", "/api/projects/app/workflows/hello", `{"origin":"project","files":[{"path":"workflow.yaml","content":"name: hello"}]}`)
	if b := readBody(t, res); res.StatusCode != http.StatusOK || !strings.Contains(b, `"hash":"sha256:new"`) {
		t.Errorf("save: %d %s", res.StatusCode, b)
	}
	if res := e.do("PUT", "/api/projects/app/workflows/ticket-to-pr", `{"origin":"project","files":[{"path":"workflow.yaml","content":"x"}]}`); res.StatusCode != http.StatusConflict {
		t.Errorf("create an existing one: %d", res.StatusCode)
	}
	if res := e.do("PUT", "/api/projects/app/workflows/hello", `{"origin":"project","files":[],"hash":"sha256:new"}`); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("invalid: %d", res.StatusCode)
	}
	res = e.do("DELETE", "/api/projects/app/workflows/test-and-fix?origin=project&hash=sha256:a", "")
	if b := readBody(t, res); res.StatusCode != http.StatusConflict || !strings.Contains(b, `"workflows":["ticket-to-pr"]`) {
		t.Errorf("delete in use: %d %s", res.StatusCode, b)
	}
	if res := e.do("DELETE", "/api/projects/app/workflows/hello?origin=project&hash=sha256:new", ""); res.StatusCode != http.StatusNoContent {
		t.Errorf("delete: %d", res.StatusCode)
	}
}

func TestRenameWorkflowEndpoint(t *testing.T) {
	e := newEnv(t, nil)
	res := e.do("POST", "/api/projects/app/workflows/fix/rename", `{"to":"repair","hash":"sha256:w"}`)
	if b := readBody(t, res); res.StatusCode != http.StatusOK || !strings.Contains(b, `"name":"repair"`) || !strings.Contains(b, `"id":"wf_same"`) {
		t.Errorf("rename: %d %s", res.StatusCode, b)
	}
	if res := e.do("POST", "/api/projects/app/workflows/fix/rename", `{"to":"repair","hash":"sha256:old"}`); res.StatusCode != http.StatusConflict {
		t.Errorf("stale: %d", res.StatusCode)
	}
}

func TestWorkflowChangeEndpoints(t *testing.T) {
	e := newEnv(t, nil)
	res := e.do("POST", "/api/projects/app/workflow-changes/check", `{"root":"fix","changes":[{"name":"fix","origin":"project","files":[{"path":"workflow.yaml","content":"x"}]}]}`)
	if b := readBody(t, res); res.StatusCode != http.StatusOK || !strings.Contains(b, "checked fix") || !strings.Contains(b, `"workflows":{}`) {
		t.Errorf("check: %d %s", res.StatusCode, b)
	}
	res = e.do("POST", "/api/projects/app/workflow-changes", `{"changes":[{"name":"fix","origin":"project","files":[{"path":"workflow.yaml","content":"x"}],"hash":"sha256:a"}]}`)
	if b := readBody(t, res); res.StatusCode != http.StatusOK || !strings.Contains(b, `"applied":[{"name":"fix"`) || !strings.Contains(b, `"before":[{"path":"workflow.yaml","content":"old"}]`) {
		t.Errorf("apply: %d %s", res.StatusCode, b)
	}
	if res := e.do("POST", "/api/projects/app/workflow-changes", `{"changes":[{"name":"fix","origin":"project","hash":"sha256:old","files":[]}]}`); res.StatusCode != http.StatusConflict {
		t.Errorf("stale: %d", res.StatusCode)
	}
}

func TestExport(t *testing.T) {
	e := newEnv(t, nil)
	e.read.add("run1", "run.started")
	e.read.add("other", "run.started")
	e.read.add("run1", "step.started")
	write := func(name, body string) string {
		path, _ := e.arts.Path("run1", 7, 1, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	tpath := write("transcript.jsonl", `{"session":1,"kind":"prompt","text":"Implement A-1"}`+"\n"+`{"session":1,"kind":"agent_mess`)
	write("setup.log", "npm ci\n")

	type file struct {
		Path       string            `json:"path"`
		Text       string            `json:"text"`
		Transcript []json.RawMessage `json:"transcript"`
	}
	var got struct {
		Format string `json:"format"`
		Run    struct {
			ID string `json:"id"`
		} `json:"run"`
		Diff  *corec.Diff `json:"diff"`
		Steps []struct {
			StepID   string      `json:"step_id"`
			Diff     *corec.Diff `json:"diff"`
			Attempts []struct {
				Files map[string]file `json:"files"`
			} `json:"attempts"`
		} `json:"steps"`
		Events []struct {
			Type string `json:"type"`
		} `json:"events"`
	}
	res := e.do("GET", "/api/runs/run1/export", "")
	if res.StatusCode != http.StatusOK || !strings.Contains(res.Header.Get("Content-Disposition"), "minimill-run-run1.json") {
		t.Fatalf("export: %d %q", res.StatusCode, res.Header.Get("Content-Disposition"))
	}
	if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Format != api.ExportFormat || got.Run.ID != "run1" || got.Diff == nil || len(got.Events) != 2 || got.Events[1].Type != "step.started" {
		t.Errorf("export = %+v", got)
	}
	if len(got.Steps) != 1 || got.Steps[0].Diff == nil || len(got.Steps[0].Attempts) != 1 {
		t.Fatalf("steps = %+v", got.Steps)
	}
	files := got.Steps[0].Attempts[0].Files
	if tr := files["transcript"].Transcript; len(tr) != 2 || !strings.Contains(string(tr[0]), "Implement A-1") || string(tr[1]) != `"{\"session\":1,\"kind\":\"agent_mess"` {
		t.Errorf("transcript = %s", tr)
	}
	if files["setup"].Text != "npm ci\n" {
		t.Errorf("setup = %+v", files["setup"])
	}
	if _, ok := files["output"]; ok {
		t.Error("a file that doesn't exist is left out")
	}

	// With paths, files are where they are; a diff that fails doesn't fail
	// the export.
	e.core.err = errors.New("the workspace was deleted")
	res = e.do("GET", "/api/runs/run1/export?artifacts=paths", "")
	body := readBody(t, res)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `"path":"`+tpath+`"`) || strings.Contains(body, "Implement A-1") || !strings.Contains(body, `"diff_error":"the workspace was deleted"`) {
		t.Errorf("paths export: %d %s", res.StatusCode, body)
	}
	if res := e.do("GET", "/api/runs/run1/export?artifacts=zip", ""); res.StatusCode != http.StatusBadRequest {
		t.Errorf("bad artifacts: %d", res.StatusCode)
	}
	if res := e.do("GET", "/api/runs/nope/export", ""); res.StatusCode != http.StatusNotFound {
		t.Errorf("no such run: %d", res.StatusCode)
	}
}

func TestOpenSession(t *testing.T) {
	e := newEnv(t, nil)
	res := e.do("POST", "/api/runs/run1/session", `{}`)
	if body := readBody(t, res); res.StatusCode != http.StatusOK || !strings.Contains(body, `"command":"cd /ws \u0026\u0026 claude"`) || strings.Contains(body, "opened") {
		t.Errorf("session: %d %s", res.StatusCode, body)
	}
	e.core.err = fmt.Errorf("x: %w", store.ErrNotFound)
	if res := e.do("POST", "/api/runs/nope/session", `{}`); res.StatusCode != http.StatusNotFound {
		t.Errorf("no such run: %d", res.StatusCode)
	}
}

func TestFileFrom(t *testing.T) {
	e := newEnv(t, nil)
	url := "/api/runs/run1/steps/7/attempts/1/output?from="
	res := e.do("GET", url+"0", "")
	if body := readBody(t, res); res.StatusCode != http.StatusOK || body != "" || res.Header.Get(api.NextOffsetHeader) != "0" {
		t.Errorf("no file yet: %d %q %q", res.StatusCode, body, res.Header.Get(api.NextOffsetHeader))
	}
	path, _ := e.arts.Path("run1", 7, 1, "output.log")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("one\ntwo\nthr"), 0o600); err != nil {
		t.Fatal(err)
	}
	res = e.do("GET", url+"0", "")
	if body := readBody(t, res); body != "one\ntwo\n" || res.Header.Get(api.NextOffsetHeader) != "8" {
		t.Errorf("whole lines only: %q next %s", body, res.Header.Get(api.NextOffsetHeader))
	}
	res = e.do("GET", url+"4", "")
	if body := readBody(t, res); body != "two\n" || res.Header.Get(api.NextOffsetHeader) != "8" {
		t.Errorf("from 4: %q next %s", body, res.Header.Get(api.NextOffsetHeader))
	}
	if res := e.do("GET", url+"x", ""); res.StatusCode != http.StatusBadRequest {
		t.Errorf("bad offset: %d", res.StatusCode)
	}
}

// TestDocs: the guides built into the binary, and their files.
func TestDocs(t *testing.T) {
	e := newEnv(t, nil)
	res := e.do("GET", "/api/docs/connectors", "")
	if body := readBody(t, res); res.StatusCode != http.StatusOK || body != "# Guide" || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/markdown") {
		t.Errorf("guide: %d %s %q", res.StatusCode, res.Header.Get("Content-Type"), body)
	}
	res = e.do("GET", "/api/docs/connectors/a.json", "")
	if body := readBody(t, res); res.StatusCode != http.StatusOK || body != `{"x":1}` || res.Header.Get("Content-Type") != "application/json" {
		t.Errorf("file: %d %s %q", res.StatusCode, res.Header.Get("Content-Type"), body)
	}
	for _, path := range []string{"/api/docs/nope", "/api/docs/connectors/b.json"} {
		if res := e.do("GET", path, ""); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d", path, res.StatusCode)
		}
	}
}

// TestConnectorKinds: the GUI builds its forms and words from the
// connectors' manifests.
func TestConnectorKinds(t *testing.T) {
	e := newEnv(t, nil)
	var got struct {
		Connectors []struct {
			Name, Label string
			Config      []struct{ Key, Label string }
			Implements  []string
			Nouns       map[string]struct{ Noun, Plural string }
			Events      map[string]struct {
				Resource, Interface string
				NoKey               bool `json:"no_key"`
			}
			Operations map[string]string
		}
		Interfaces []struct {
			Name, Label, Question, Noun string
			Events                      []struct{ Event, Description string }
		}
	}
	if err := json.Unmarshal([]byte(readBody(t, e.do("GET", "/api/connector-kinds", ""))), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Connectors) != 1 {
		t.Fatalf("connectors = %+v", got.Connectors)
	}
	k := got.Connectors[0]
	if k.Label != "Tasks" || k.Config[0].Key != "site" || k.Implements[0] != "tracker" || k.Nouns["task"].Plural != "tasks" ||
		k.Events["tasks.task.assigned"].Interface != "tracker.ticket.assigned" || k.Operations["tracker.ticket.get"] != "task.get" ||
		k.Events["tasks.task.assigned"].NoKey || !k.Events["tasks.list.updated"].NoKey {
		t.Errorf("connector = %+v", k)
	}
	var tracker bool
	for _, in := range got.Interfaces {
		if in.Name == "tracker" {
			tracker = in.Noun == "ticket" && in.Question != "" && len(in.Events) == 5 && in.Events[0].Event == "tracker.ticket.assigned"
		}
	}
	if !tracker {
		t.Errorf("interfaces = %+v", got.Interfaces)
	}
}

type fakeConnectorList struct{}

func (fakeConnectorList) List(string) ([]api.ConnectorInfo, error) {
	return []api.ConnectorInfo{
		{Name: "github", Origin: "builtin"},
		{Name: "bucket", Origin: "project", AlsoGlobal: true},
		{Name: "tickets", Origin: "global", State: configc.ChangeNew, Unavailable: "it waits to be accepted"},
	}, nil
}

func (fakeConnectorList) Share(_, name string) (api.ConnectorInfo, error) {
	if name != "bucket" {
		return api.ConnectorInfo{}, configc.ErrNotFound
	}
	return api.ConnectorInfo{Name: name, Origin: "global"}, nil
}

func (fakeConnectorList) Delete(_, name string) error {
	if name != "bucket" {
		return configc.ErrNotFound
	}
	return nil
}

// TestProjectConnectors: a project's connectors say where each comes from
// JSON command, and one can be deleted.
func TestProjectConnectors(t *testing.T) {
	e := newEnv(t, nil)
	body := readBody(t, e.do("GET", "/api/projects/app/connectors", ""))
	for _, want := range []string{`"origin":"builtin"`, `"also_global":true`, `"origin":"global","state":"new"`, `"unavailable":"it waits to be accepted"`} {
		if !strings.Contains(body, want) {
			t.Errorf("want %s in %s", want, body)
		}
	}
	if res := e.do("POST", "/api/projects/app/connectors/bucket/share", ""); res.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("share without JSON: %d", res.StatusCode)
	}
	if res := e.do("POST", "/api/projects/app/connectors/bucket/share", "{}"); res.StatusCode != http.StatusOK || !strings.Contains(readBody(t, res), `"origin":"global"`) {
		t.Errorf("share: %d", res.StatusCode)
	}
	if res := e.do("POST", "/api/projects/app/connectors/nope/share", "{}"); res.StatusCode != http.StatusNotFound {
		t.Errorf("share a missing one: %d", res.StatusCode)
	}
	if res := e.do("DELETE", "/api/projects/app/connectors/bucket", ""); res.StatusCode != http.StatusNoContent {
		t.Errorf("delete: %d", res.StatusCode)
	}
	if res := e.do("DELETE", "/api/projects/app/connectors/nope", ""); res.StatusCode != http.StatusNotFound {
		t.Errorf("delete a missing one: %d", res.StatusCode)
	}
}

// TestRunFiles: a run lists its
// files, and each is served with headers that stop it running scripts.
// A type the GUI can't show only downloads.
func TestRunFiles(t *testing.T) {
	e := newEnv(t, nil)
	e.read.add("run1", "run.created")
	for _, f := range fakeFiles {
		p, _ := e.arts.Path("run1", f.Step, f.Attempt, filepath.Join("files", f.Name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(strings.Repeat("x", int(f.Size))), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if body := readBody(t, e.do("GET", "/api/runs/run1", "")); !strings.Contains(body, `"files":[{"id":1,"title":"Home","name":"shot.png","type":"image/png","size":3,"step":7,"attempt":1}`) {
		t.Errorf("run = %s", body)
	}
	if body := readBody(t, e.do("GET", "/api/runs", "")); !strings.Contains(body, `"files":[{"id":1`) {
		t.Errorf("runs = %s", body)
	}
	for _, c := range []struct{ url, typ, disposition string }{
		{"/api/runs/run1/files/1", "image/png", `inline; filename=shot.png`},
		{"/api/runs/run1/files/1?download=1", "image/png", `attachment; filename=shot.png`},
		{"/api/runs/run1/files/2", "text/html; charset=utf-8", `attachment; filename=page.html`},
	} {
		res := e.do("GET", c.url, "")
		body := readBody(t, res)
		h := res.Header
		if res.StatusCode != http.StatusOK || h.Get("Content-Type") != c.typ || h.Get("Content-Disposition") != c.disposition ||
			h.Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(h.Get("Content-Security-Policy"), "default-src 'none'") || body == "" {
			t.Errorf("%s: %d %v %q", c.url, res.StatusCode, h, body)
		}
	}
	if res := e.do("GET", "/api/runs/run1/files/9", ""); res.StatusCode != http.StatusNotFound {
		t.Errorf("a missing file: %d", res.StatusCode)
	}
	if res := e.do("GET", "/api/runs/run2/files/1", ""); res.StatusCode != http.StatusNotFound {
		t.Errorf("another run's file: %d", res.StatusCode)
	}
}
