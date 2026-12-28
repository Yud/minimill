package chief_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/chief"
	"github.com/Yud/minimill/internal/contracts/agent"
	configc "github.com/Yud/minimill/internal/contracts/config"
)

// fakeRuntimes starts fake sessions whose prompts are scripts, one command
// a line: "say <text>", "call <tool> <json>", "permission <kind>", "fail",
// "hang".
type fakeRuntimes struct {
	mu     sync.Mutex
	specs  []agent.SessionSpec
	prompt []string
	closed int
}

func (f *fakeRuntimes) Known() []string                     { return []string{"claude-code"} }
func (f *fakeRuntimes) Check(context.Context, string) error { return nil }
func (f *fakeRuntimes) Test(context.Context, string) error  { return nil }
func (f *fakeRuntimes) Start(_ context.Context, spec agent.SessionSpec) (agent.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.specs = append(f.specs, spec)
	return &fakeSession{f: f, spec: spec, cancel: make(chan struct{}, 1)}, nil
}

func (f *fakeRuntimes) started() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.specs)
}

type fakeSession struct {
	f      *fakeRuntimes
	spec   agent.SessionSpec
	cancel chan struct{}
}

func (s *fakeSession) say(text string) {
	s.spec.OnUpdate(agent.Update{At: time.Now(), Kind: "agent_message_chunk", Text: text})
}

func (s *fakeSession) Prompt(ctx context.Context, text string) (agent.Turn, error) {
	s.f.mu.Lock()
	s.f.prompt = append(s.f.prompt, text)
	s.f.mu.Unlock()
	// Only your new message is a script, not the history or the page.
	if i := strings.LastIndex(text, "\n\n---\n\n"); i >= 0 {
		text = text[i+7:]
	}
	if i := strings.LastIndex(text, "[Where the human is]"); i >= 0 {
		text = text[strings.Index(text[i:], "\n\n")+i+2:]
	}
	lines := strings.Split(text, "\n")
	for _, l := range lines {
		cmd, rest, _ := strings.Cut(l, " ")
		switch cmd {
		case "say":
			s.say(rest)
		case "call":
			name, raw, _ := strings.Cut(rest, " ")
			found := false
			for _, t := range s.spec.Tools {
				if t.Name == name {
					found = true
					title, _ := json.Marshal(map[string]string{"title": name})
					s.spec.OnUpdate(agent.Update{At: time.Now(), Kind: "tool_call", Data: title})
					out, err := t.Call(ctx, json.RawMessage(raw))
					if err != nil {
						s.say("[" + name + " error] " + err.Error())
					} else {
						s.say("[" + name + "] " + out)
					}
				}
			}
			if !found {
				s.say("[no tool " + name + "]")
			}
		case "permission":
			d := s.spec.Host.Permission(ctx, agent.PermissionRequest{Title: rest, Kind: rest})
			s.say("[permission " + rest + "] " + string(d))
		case "fail":
			return agent.Turn{}, errors.New("the agent crashed")
		case "hang":
			select {
			case <-s.cancel:
				return agent.Turn{StopReason: agent.StopCancelled}, nil
			case <-ctx.Done():
				return agent.Turn{}, ctx.Err()
			}
		}
	}
	return agent.Turn{StopReason: agent.StopEndTurn}, nil
}

func (s *fakeSession) Cancel() error {
	select {
	case s.cancel <- struct{}{}:
	default:
	}
	return nil
}

func (s *fakeSession) Close() error {
	s.f.mu.Lock()
	s.f.closed++
	s.f.mu.Unlock()
	return nil
}

func (s *fakeSession) MaxHold() time.Duration { return time.Minute }

type fakeConfig struct {
	runtime string
	// disable is the chief's disable_external_mcps.
	disable bool
}

func (c fakeConfig) Projects() []configc.Project {
	return []configc.Project{{ID: shopID, Name: "shop", Path: "/repos/shop"}}
}

func (c fakeConfig) Agents(string) ([]configc.AgentInfo, error) {
	return []configc.AgentInfo{{Name: chief.AgentName, RunsOn: c.runtime, Instructions: "You are the chief of staff.", DisableExternalMCPs: c.disable}}, nil
}

// shopID is the test project's id, which the tools call the API with.
const shopID = "prj_shop0000000000000"

// fakeAPI answers the endpoints the tools call, and records saves.
type fakeAPI struct {
	mu    sync.Mutex
	saves []string
	// hash is the version of every file; a save with another fails.
	hash string
	// wfs are the project's workflows, which change sets write.
	wfs     map[string]*fakeWF
	version int
	// triggers is the triggers file, at version tver.
	triggers []configc.Trigger
	tver     int
	// agentDisable is implementer's disable_external_mcps.
	agentDisable bool
	// agentTools is implementer's disable_tools.
	agentTools []string
}

type fakeWF struct {
	id        string
	origin    configc.Origin
	hash      string
	files     []configc.WorkflowFile
	startable bool
}

func newFakeAPI() *fakeAPI {
	return &fakeAPI{hash: "v1", wfs: map[string]*fakeWF{
		"fix":  {id: "wf_fix", origin: configc.OriginProject, hash: "v1", startable: true, files: []configc.WorkflowFile{{Path: "workflow.yaml", Content: "name: fix\nsteps:\n  - { id: loop, uses: loop }\n"}}},
		"loop": {origin: configc.OriginShared, hash: "v1", files: []configc.WorkflowFile{{Path: "workflow.yaml", Content: "name: loop\n"}}},
		"ship": {origin: configc.OriginProject, hash: "v1", startable: true, files: []configc.WorkflowFile{{Path: "workflow.yaml", Content: "name: ship\n"}}},
		"core": {origin: configc.OriginBuiltin, hash: "b1", files: []configc.WorkflowFile{{Path: "workflow.yaml", Content: "name: core\n"}}},
	}}
}

// uses lists the workflows a folder's workflow.yaml names with uses:.
func uses(files []configc.WorkflowFile) []string {
	var out []string
	for _, f := range files {
		for _, l := range strings.Split(f.Content, "\n") {
			if _, rest, ok := strings.Cut(l, "uses: "); ok {
				out = append(out, strings.Trim(strings.TrimSpace(rest), "} "))
			}
		}
	}
	return out
}

// parsed is a workflow and the children it uses that exist in wfs.
func (a *fakeAPI) parsed(name string, files []configc.WorkflowFile, startable bool, exists func(string) bool) map[string]*configc.Workflow {
	ws := map[string]*configc.Workflow{name: {Name: name}}
	if startable {
		ws[name].Workspace = "new_branch"
	}
	for _, u := range uses(files) {
		if exists(u) {
			ws[u] = &configc.Workflow{Name: u}
		}
	}
	return ws
}

func (a *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host != "localhost" || r.Header.Get("Authorization") != "Bearer secret-token" {
		http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
		return
	}
	body, _ := io.ReadAll(r.Body)
	reply := func(code int, v any) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	p := "/api/projects/" + shopID
	switch r.Method + " " + r.URL.Path {
	case "POST " + p + "/imports/preview":
		reply(200, configc.ImportPreview{Items: []configc.ImportItem{
			{Kind: "agent", Name: "review", Target: "review-builtin", SourceHash: "agent-v1"},
			{Kind: "workflow", Name: "ticket-to-pr", Target: "ticket-to-pr", SourceHash: "workflow-v1"},
		}})
	case "POST " + p + "/imports":
		a.saves = append(a.saves, string(body))
		reply(200, configc.ImportPreview{})
	case "GET " + p + "/workflows":
		a.mu.Lock()
		var list []configc.WorkflowInfo
		for name, wf := range a.wfs {
			list = append(list, configc.WorkflowInfo{Name: name, ID: wf.id, Source: configc.Source{Origin: wf.origin}, Startable: wf.startable})
		}
		a.mu.Unlock()
		sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
		reply(200, list)
	case "POST " + p + "/workflow-changes/check", "POST " + p + "/workflow-changes":
		a.changeSet(r.URL.Path, body, reply)
	case "POST " + p + "/workflows/fix/check", "POST " + p + "/workflows/new-one/check":
		var e configc.WorkflowEdit
		_ = json.Unmarshal(body, &e)
		var ps configc.Problems
		if strings.Contains(e.Files[0].Content, "bad") {
			ps = append(ps, configc.Problem{File: "workflow.yaml", Line: 2, Message: "unknown field bad"})
		}
		ps = append(ps, configc.Problem{File: "workflow.yaml", Line: 1, Message: "no description", Warning: true})
		reply(200, configc.WorkflowCheck{Problems: ps})
	case "GET " + p + "/agents":
		reply(200, []configc.AgentInfo{{Name: "implementer", Source: configc.Source{Origin: configc.OriginProject}, Hash: a.hash, DisableExternalMCPs: a.agentDisable, DisableTools: a.agentTools}})
	case "GET " + p + "/settings":
		reply(200, configc.ProjectSettings{Project: "shop", Hash: a.hash, YAML: "runtime: claude-code\n"})
	case "GET /api/docs/connectors":
		_, _ = io.WriteString(w, "# Writing a connector")
	case "GET /api/docs/connectors/manifest.schema.json":
		_, _ = io.WriteString(w, `{"title":"manifest"}`)
	case "GET /api/runs":
		reply(200, []map[string]any{{"id": "7", "project": r.URL.Query().Get("project"), "limit": r.URL.Query().Get("limit")}})
	case "PUT " + p + "/workflows/fix", "PUT " + p + "/workflows/new-one", "PUT " + p + "/agents/implementer", "PUT " + p + "/settings":
		var v struct{ Hash string }
		_ = json.Unmarshal(body, &v)
		if v.Hash != a.hash && !(strings.Contains(r.URL.Path, "new-one") && v.Hash == "") {
			reply(409, map[string]any{"error": "it changed since you opened it"})
			return
		}
		a.mu.Lock()
		a.saves = append(a.saves, r.URL.Path)
		a.mu.Unlock()
		reply(200, map[string]any{})
	default:
		if a.triggerRoutes(r, body, reply) {
			return
		}
		if name, ok := strings.CutPrefix(r.URL.Path, p+"/workflows/"); ok && r.Method == "GET" && !strings.Contains(name, "/") {
			a.mu.Lock()
			wf := a.wfs[name]
			a.mu.Unlock()
			if wf == nil {
				reply(404, map[string]any{"error": "no workflow " + name})
				return
			}
			doc := configc.WorkflowDoc{Name: name, Source: configc.Source{Origin: wf.origin}, Hash: wf.hash, Files: wf.files}
			doc.Workflows = a.parsed(name, wf.files, wf.startable, func(n string) bool { return a.wfs[n] != nil })
			reply(200, doc)
			return
		}
		reply(404, map[string]any{"error": "no route " + r.Method + " " + r.URL.Path})
	}
}

// changeSet checks or applies a change set, as the API would.
func (a *fakeAPI) changeSet(path string, body []byte, reply func(int, any)) {
	var req struct {
		Root    string                   `json:"root"`
		Changes []configc.WorkflowChange `json:"changes"`
	}
	_ = json.Unmarshal(body, &req)
	a.mu.Lock()
	defer a.mu.Unlock()
	after := map[string]bool{}
	for n := range a.wfs {
		after[n] = true
	}
	var root []configc.WorkflowFile
	var ps configc.Problems
	for _, c := range req.Changes {
		after[c.Name] = !c.Delete
		if c.Name == req.Root {
			root = c.Files
		}
		for _, f := range c.Files {
			if strings.Contains(f.Content, "bad") {
				ps = append(ps, configc.Problem{File: c.Name + "/workflow.yaml", Line: 2, Message: "unknown field bad"})
			}
		}
	}
	if strings.HasSuffix(path, "/check") {
		ps = append(ps, configc.Problem{File: "workflow.yaml", Line: 1, Message: "no description", Warning: true})
		reply(200, configc.WorkflowCheck{Problems: ps, Workflows: a.parsed(req.Root, root, false, func(n string) bool { return after[n] })})
		return
	}
	if ps != nil {
		reply(422, map[string]any{"error": ps.Error()})
		return
	}
	for _, c := range req.Changes {
		cur := ""
		if wf := a.wfs[c.Name]; wf != nil && wf.origin == c.Origin {
			cur = wf.hash
		}
		if cur != c.Hash {
			reply(409, map[string]any{"error": "workflow " + c.Name + " was changed on disk since; nothing was changed"})
			return
		}
	}
	var applied []configc.AppliedChange
	for _, c := range req.Changes {
		ac := configc.AppliedChange{Name: c.Name, Origin: c.Origin}
		if wf := a.wfs[c.Name]; wf != nil && wf.origin == c.Origin {
			ac.Existed, ac.Before = true, wf.files
		}
		if c.Delete {
			delete(a.wfs, c.Name)
		} else {
			a.version++
			ac.Hash = fmt.Sprintf("h%d", a.version)
			id, startable := "wf_"+strings.ReplaceAll(c.Name, "-", ""), false
			if old := a.wfs[c.Name]; old != nil {
				id, startable = old.id, old.startable
			}
			a.wfs[c.Name] = &fakeWF{id: id, origin: c.Origin, hash: ac.Hash, files: c.Files, startable: startable}
		}
		a.saves = append(a.saves, "changes/"+c.Name)
		applied = append(applied, ac)
	}
	reply(200, map[string]any{"applied": applied})
}

// shop is the project's own conversation.
var shop = chief.Key{Project: "shop"}

type setup struct {
	c       *chief.Chief
	rt      *fakeRuntimes
	api     *fakeAPI
	dir     string
	changes chan chief.Key
	// disable is the chief's disable_external_mcps.
	disable bool
	// vault is the chief's knowledge tools.
	vault []agent.Tool
}

// TestVaultTools: the vault's tools join the chief's own, and may be called.
func TestVaultTools(t *testing.T) {
	s := &setup{rt: &fakeRuntimes{}, api: newFakeAPI(), dir: t.TempDir(), changes: make(chan chief.Key, 1000)}
	s.vault = []agent.Tool{{Name: "notion_search", Guidance: "Use the vault.", Call: func(context.Context, json.RawMessage) (string, error) {
		return `{"pages":[{"title":"Setup","url":"https://example.com/setup"}]}`, nil
	}}}
	s.c = s.open(t, "claude-code")
	text := said(s.send(t, "call notion_search {}\npermission minimill: notion_search", chief.Page{}))
	for _, want := range []string{"https://example.com/setup", "[permission minimill: notion_search] allow_once"} {
		if !strings.Contains(text, want) {
			t.Errorf("lacks %q:\n%s", want, text)
		}
	}
	if got := s.rt.specs[0].Instructions; !strings.Contains(got, "Use the vault.") {
		t.Errorf("instructions lack the vault note: %s", got)
	}
}

func newChief(t *testing.T, runtime string) *setup {
	t.Helper()
	s := &setup{rt: &fakeRuntimes{}, api: newFakeAPI(), dir: t.TempDir(), changes: make(chan chief.Key, 1000)}
	s.c = s.open(t, runtime)
	return s
}

func (s *setup) open(t *testing.T, runtime string) *chief.Chief {
	c, err := chief.New(chief.Options{
		Agents: s.rt, Config: fakeConfig{runtime: runtime, disable: s.disable}, API: s.api, Token: "secret-token", Dir: s.dir,
		OnChange:  func(k chief.Key) { s.changes <- k },
		Knowledge: func(context.Context, configc.RepoPath, []string) []agent.Tool { return s.vault },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// send sends a message and waits for the answer.
func (s *setup) send(t *testing.T, text string, page chief.Page) chief.Conversation {
	t.Helper()
	if err := s.c.Send(shop, text, page); err != nil {
		t.Fatal(err)
	}
	return s.wait(t)
}

func (s *setup) wait(t *testing.T) chief.Conversation {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conv, err := s.c.Conversation(shop)
		if err != nil {
			t.Fatal(err)
		}
		if !conv.Busy {
			return conv
		}
		time.Sleep(5 * time.Millisecond)
	}
	conv, _ := s.c.Conversation(shop)
	t.Fatalf("the answer didn't end:\n%s", said(conv))
	return chief.Conversation{}
}

func said(conv chief.Conversation) string {
	var b strings.Builder
	for _, m := range conv.Messages {
		b.WriteString(m.Role + ": " + m.Text + "\n")
	}
	return b.String()
}

func TestConversation(t *testing.T) {
	s := newChief(t, "claude-code")
	conv := s.send(t, "say hello\nsay  there\ncall list_runs {}\ncall get_settings {}\ncall nope {}", chief.Page{})
	if len(conv.Messages) != 2 || conv.Messages[0].Role != chief.RoleUser || conv.Messages[1].Role != chief.RoleAssistant {
		t.Fatalf("messages:\n%s", said(conv))
	}
	text := conv.Messages[1].Text
	for _, want := range []string{"hello there\n\n[list_runs]", `"project": "` + shopID + `"`, `"limit": "20"`, "runtime: claude-code", "[no tool nope]"} {
		if !strings.Contains(text, want) {
			t.Errorf("answer lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, `"hash"`) {
		t.Errorf("get_settings shows the hash:\n%s", text)
	}

	spec := s.rt.specs[0]
	if spec.Runtime != "claude-code" || spec.Dir != "/repos/shop" || !strings.HasPrefix(spec.Instructions, "You are the chief of staff.") ||
		!strings.Contains(spec.Instructions, `Minimill project "shop"`) || len(spec.Tools) < 10 {
		t.Errorf("session spec: %+v", spec)
	}

	// The same session answers the next message; your page goes with it.
	conv = s.send(t, "say ok", chief.Page{Path: "/workflows/edit", Workflow: "fix", Draft: []configc.WorkflowFile{{Path: "workflow.yaml", Content: "name: fix # draft\n"}}})
	if s.rt.started() != 1 || len(conv.Messages) != 4 {
		t.Fatalf("started %d sessions; messages:\n%s", s.rt.started(), said(conv))
	}
	last := s.rt.prompt[len(s.rt.prompt)-1]
	if !strings.Contains(last, "open in the editor") || !strings.Contains(last, "name: fix # draft") || !strings.HasSuffix(last, "say ok") {
		t.Errorf("prompt: %s", last)
	}

	// The conversation survives a restart; the new session gets it as
	// history.
	s.c.Close()
	s.c = s.open(t, "claude-code")
	conv, _ = s.c.Conversation(shop)
	if len(conv.Messages) != 4 {
		t.Fatalf("after a restart:\n%s", said(conv))
	}
	s.send(t, "say again", chief.Page{})
	last = s.rt.prompt[len(s.rt.prompt)-1]
	if s.rt.started() != 2 || !strings.Contains(last, "continues from an earlier session") || !strings.Contains(last, "You: hello there") {
		t.Errorf("history prompt: %s", last)
	}

	// A new conversation forgets it, and the next message opens a new
	// session with no history.
	if err := s.c.Reset(shop); err != nil {
		t.Fatal(err)
	}
	if conv, _ = s.c.Conversation(shop); len(conv.Messages) != 0 {
		t.Errorf("after reset:\n%s", said(conv))
	}
	s.send(t, "say fresh", chief.Page{})
	if last = s.rt.prompt[len(s.rt.prompt)-1]; last != "say fresh" || s.rt.started() != 3 {
		t.Errorf("after reset, prompt %q, sessions %d", last, s.rt.started())
	}
	if _, err := os.Stat(filepath.Join(s.dir, shopID+".json")); err != nil {
		t.Error(err)
	}
	if len(s.changes) == 0 {
		t.Error("OnChange wasn't called")
	}
}

// TestDocs: the chief reads the guides through the API, and may call docs
// without asking.
func TestDocs(t *testing.T) {
	s := newChief(t, "claude-code")
	text := said(s.send(t, `call docs {"topic":"connectors"}`+"\n"+`call docs {"topic":"connectors","file":"manifest.schema.json"}`+"\n"+
		`call docs {}`+"\npermission mcp__minimill__docs", chief.Page{}))
	for _, want := range []string{"[docs] # Writing a connector", `[docs] {"title":"manifest"}`, "[docs error] topic is required", "[permission mcp__minimill__docs] allow_once"} {
		if !strings.Contains(text, want) {
			t.Errorf("lacks %q:\n%s", want, text)
		}
	}
}

// TestReadOnly: the agent may read the checkout, not change it.
func TestReadOnly(t *testing.T) {
	s := newChief(t, "claude-code")
	text := said(s.send(t, "permission read\npermission search\npermission edit\npermission execute\npermission delete\n"+
		"permission minimill: get_workflow\npermission mcp__minimill__propose_workflow\npermission other: get_workflow\npermission minimill: set_output", chief.Page{}))
	for _, want := range []string{"[permission read] allow_once", "[permission search] allow_once", "[permission edit] reject_once", "[permission execute] reject_once", "[permission delete] reject_once",
		// Its own tools, as Claude asks for them; not another server's, nor a tool it doesn't have.
		"[permission minimill: get_workflow] allow_once", "[permission mcp__minimill__propose_workflow] allow_once",
		"[permission other: get_workflow] reject_once", "[permission minimill: set_output] reject_once"} {
		if !strings.Contains(text, want) {
			t.Errorf("lacks %q:\n%s", want, text)
		}
	}
}

func TestProposeImport(t *testing.T) {
	s := newChief(t, "claude-code")
	conv := s.send(t, `call propose_import {"kind":"workflow","name":"ticket-to-pr"}`, chief.Page{})
	var id string
	for _, m := range conv.Messages {
		if m.Proposal != nil && m.Proposal.Kind == chief.KindImport {
			id = m.ID
		}
	}
	if id == "" || len(s.api.saves) != 0 {
		t.Fatalf("want an import proposal and no saves, got %s and %v", said(conv), s.api.saves)
	}
	if _, err := s.c.Apply(context.Background(), shop, id); err != nil {
		t.Fatal(err)
	}
	if len(s.api.saves) != 1 {
		t.Fatalf("want one import, got %v", s.api.saves)
	}
	var req configc.ImportRequest
	if err := json.Unmarshal([]byte(s.api.saves[0]), &req); err != nil {
		t.Fatal(err)
	}
	if req.Source != "builtin" || req.Kind != "workflow" || req.Name != "ticket-to-pr" ||
		req.Targets["agent:review"] != "review-builtin" || req.Targets["workflow:ticket-to-pr"] != "ticket-to-pr" ||
		req.SourceHashes["agent:review"] != "agent-v1" || req.SourceHashes["workflow:ticket-to-pr"] != "workflow-v1" ||
		len(req.Overwrite) != 0 {
		t.Fatalf("unexpected import request: %+v", req)
	}
}

func TestProposeWorkflow(t *testing.T) {
	s := newChief(t, "claude-code")
	conv := s.send(t, strings.Join([]string{
		`call check_workflow {"name":"fix","files":[{"path":"workflow.yaml","content":"name: fix\nbad: 1\n"}]}`,
		`call propose_workflow {"name":"fix","summary":"breaks it","files":[{"path":"workflow.yaml","content":"name: fix\nbad: 1\n"}]}`,
		`call propose_workflow {"name":"fix","summary":"Adds a lint step.","files":[{"path":"workflow.yaml","content":"name: fix\nsteps: []\n"}]}`,
		`say Here it is.`,
	}, "\n"), chief.Page{})
	text := said(conv)
	for _, want := range []string{
		"Errors, which must be fixed:\n- workflow.yaml:2: unknown field bad",
		"[propose_workflow error] Not proposed: Errors",
		"[propose_workflow] Proposed.",
		"Warnings:\n- workflow.yaml:1: no description",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("lacks %q:\n%s", want, text)
		}
	}
	// What the agent said after proposing comes below the proposal.
	var roles []string
	for _, m := range conv.Messages {
		roles = append(roles, m.Role)
	}
	if strings.Join(roles, " ") != "user assistant proposal assistant" || !strings.HasSuffix(conv.Messages[3].Text, "Here it is.") {
		t.Fatalf("roles %v:\n%s", roles, text)
	}
	p := conv.Messages[2]
	if p.Proposal.Kind != chief.KindWorkflow || p.Proposal.Status != chief.StatusOpen || len(p.Proposal.Changes) != 1 ||
		p.Proposal.Changes[0].Hash != "v1" || p.Proposal.Changes[0].Origin != configc.OriginProject || p.Proposal.Summary != "Adds a lint step." {
		t.Errorf("proposal: %+v", p.Proposal)
	}

	// Applying saves it with the version it started from.
	if _, err := s.c.Apply(context.Background(), shop, p.ID); err != nil {
		t.Fatal(err)
	}
	conv, _ = s.c.Conversation(shop)
	if conv.Messages[2].Proposal.Status != chief.StatusApplied || len(s.api.saves) != 1 || len(conv.Messages[2].Proposal.Applied) != 1 {
		t.Errorf("after apply: %+v, saves %v", conv.Messages[2].Proposal, s.api.saves)
	}
	if _, err := s.c.Apply(context.Background(), shop, p.ID); !errors.Is(err, chief.ErrNotOpen) {
		t.Errorf("applying twice: %v", err)
	}
}

// TestChangeSet: a workflow with the children it creates, changes and
// deletes is one proposal, applied together and undone together; only
// its own children are in it.
func TestChangeSet(t *testing.T) {
	s := newChief(t, "claude-code")
	fixKey := chief.Key{Project: "shop", Topic: "workflow:fix"}
	send := func(lines ...string) chief.Conversation {
		t.Helper()
		if err := s.c.Send(fixKey, strings.Join(lines, "\n"), chief.Page{}); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if conv, _ := s.c.Conversation(fixKey); !conv.Busy {
				return conv
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("no answer")
		return chief.Conversation{}
	}
	fixUsing := func(child string) string {
		b, _ := json.Marshal("name: fix\nsteps:\n  - { id: check, uses: " + child + " }\n")
		return string(b)
	}
	conv := send(
		// Scope: another workflow, a child it doesn't use, a startable one.
		`call propose_workflow {"name":"ship","summary":"x","files":[{"path":"workflow.yaml","content":"name: ship\n"}]}`,
		`call propose_workflow {"name":"fix","summary":"x","files":[{"path":"workflow.yaml","content":`+fixUsing("loop")+`}],"children":[{"name":"stray","files":[{"path":"workflow.yaml","content":"name: stray\n"}]}]}`,
		`call propose_workflow {"name":"fix","summary":"x","files":[{"path":"workflow.yaml","content":`+fixUsing("ship")+`}],"children":[{"name":"ship","files":[{"path":"workflow.yaml","content":"name: ship\n# changed\n"}]}]}`,
		`call propose_workflow {"name":"fix","summary":"x","files":[{"path":"workflow.yaml","content":`+fixUsing("lint")+`}],"delete_children":["ship"]}`,
		// The change: fix uses a new child lint, and loop goes.
		`call propose_workflow {"name":"fix","summary":"Lint instead of the loop.","files":[{"path":"workflow.yaml","content":`+fixUsing("lint")+`}],"children":[{"name":"lint","files":[{"path":"workflow.yaml","content":"name: lint\n"}]}],"delete_children":["loop"]}`,
	)
	text := said(conv)
	for _, want := range []string{
		"about the workflow fix: propose changes to it and its child workflows only",
		"Not proposed: stray isn't used by fix",
		"ship can be started on its own, so it isn't a child workflow",
		"ship isn't a child workflow of fix",
		"[propose_workflow] Proposed.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("lacks %q:\n%s", want, text)
		}
	}
	var p *chief.Message
	for i := range conv.Messages {
		if conv.Messages[i].Proposal != nil {
			p = &conv.Messages[i]
		}
	}
	if p == nil || len(p.Proposal.Changes) != 3 {
		t.Fatalf("proposal:\n%s", text)
	}
	ch := p.Proposal.Changes
	if ch[0].Name != "fix" || ch[1].Name != "lint" || ch[1].Hash != "" || ch[1].Origin != configc.OriginProject ||
		ch[2].Name != "loop" || !ch[2].Delete || ch[2].Origin != configc.OriginShared || ch[2].Hash != "v1" {
		t.Errorf("changes: %+v", ch)
	}
	for _, want := range []string{"a/fix/workflow.yaml", "+++ b/lint/workflow.yaml", "--- a/loop/workflow.yaml\n+++ /dev/null"} {
		if !strings.Contains(p.Proposal.Diff, want) {
			t.Errorf("diff lacks %q:\n%s", want, p.Proposal.Diff)
		}
	}

	if _, err := s.c.Apply(context.Background(), fixKey, p.ID); err != nil {
		t.Fatal(err)
	}
	if s.api.wfs["lint"] == nil || s.api.wfs["loop"] != nil {
		t.Fatalf("after apply: %v", s.api.wfs)
	}
	if err := s.c.Undo(context.Background(), fixKey, p.ID); err != nil {
		t.Fatal(err)
	}
	if s.api.wfs["lint"] != nil || s.api.wfs["loop"] == nil || !strings.Contains(s.api.wfs["fix"].files[0].Content, "uses: loop") {
		t.Fatalf("after undo: %v", s.api.wfs)
	}
	conv, _ = s.c.Conversation(fixKey)
	if st := proposal(conv, p.ID).Status; st != chief.StatusUndone {
		t.Errorf("status after undo: %s", st)
	}
	if err := s.c.Undo(context.Background(), fixKey, p.ID); !errors.Is(err, chief.ErrNotApplied) {
		t.Errorf("undo twice: %v", err)
	}
}

// TestUndoStale: an undo after the workflow changed again is refused.
func TestUndoStale(t *testing.T) {
	s := newChief(t, "claude-code")
	k := chief.Key{Project: "shop", Topic: "workflow:fix"}
	if err := s.c.Send(k, `call propose_workflow {"name":"fix","summary":"x","files":[{"path":"workflow.yaml","content":"name: fix\n# one\n"}]}`, chief.Page{}); err != nil {
		t.Fatal(err)
	}
	var id string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && id == ""; time.Sleep(5 * time.Millisecond) {
		conv, _ := s.c.Conversation(k)
		for _, m := range conv.Messages {
			if m.Proposal != nil && !conv.Busy {
				id = m.ID
			}
		}
	}
	if _, err := s.c.Apply(context.Background(), k, id); err != nil {
		t.Fatal(err)
	}
	s.api.wfs["fix"].hash = "edited" // you saved it again in the editor
	err := s.c.Undo(context.Background(), k, id)
	if err == nil || !strings.Contains(err.Error(), "changed on disk since") {
		t.Fatalf("stale undo: %v", err)
	}
	conv, _ := s.c.Conversation(k)
	if p := proposal(conv, id); p.Status != chief.StatusApplied || !strings.HasPrefix(p.Error, "Not undone:") {
		t.Errorf("after a stale undo: %+v", p)
	}
}

// TestCreateMoves: a workflow made in a new: conversation takes the
// conversation with it.
func TestCreateMoves(t *testing.T) {
	s := newChief(t, "claude-code")
	k := chief.Key{Project: "shop", Topic: "new:ab12"}
	if err := s.c.Send(k, `call propose_workflow {"name":"fix","summary":"x","files":[{"path":"workflow.yaml","content":"name: fix\n"}]}`+"\n"+
		`call propose_workflow {"name":"triage","summary":"A new one.","files":[{"path":"workflow.yaml","content":"name: triage\n"}]}`, chief.Page{}); err != nil {
		t.Fatal(err)
	}
	var conv chief.Conversation
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if conv, _ = s.c.Conversation(k); !conv.Busy && len(conv.Messages) > 1 {
			break
		}
	}
	if !strings.Contains(said(conv), "a workflow named fix exists already") {
		t.Errorf("existing name:\n%s", said(conv))
	}
	var id string
	for _, m := range conv.Messages {
		if m.Proposal != nil {
			id = m.ID
		}
	}
	moved, err := s.c.Apply(context.Background(), k, id)
	if err != nil {
		t.Fatal(err)
	}
	// By its id, which saving gave it.
	if moved.Topic != "workflow:wf_triage" {
		t.Fatalf("moved to %+v", moved)
	}
	if conv, _ := s.c.Conversation(moved); len(conv.Messages) < 2 || conv.Topic != "workflow:wf_triage" {
		t.Errorf("the workflow's conversation: %+v", conv)
	}
	if conv, _ := s.c.Conversation(k); len(conv.Messages) != 0 {
		t.Errorf("the new: conversation is still there: %+v", conv)
	}
	// It's on disk under its new name, so it survives a restart.
	s.c.Close()
	s.c = s.open(t, "claude-code")
	if conv, _ := s.c.Conversation(moved); len(conv.Messages) < 2 {
		t.Errorf("after a restart: %+v", conv)
	}
	if _, err := s.c.Conversation(chief.Key{Project: "shop", Topic: "bad topic"}); err == nil {
		t.Error("a bad topic was accepted")
	}
}

// TestApplyStale: a proposal for a file that changed since isn't applied.
func TestApplyStale(t *testing.T) {
	s := newChief(t, "claude-code")
	conv := s.send(t, strings.Join([]string{
		`call propose_agent {"name":"implementer","summary":"Terser.","instructions":"Be terse."}`,
		`call propose_settings {"summary":"Codex.","settings":{"runtime":"codex"}}`,
		`call propose_workflow {"name":"new-one","summary":"New.","files":[{"path":"workflow.yaml","content":"name: new-one\n"}]}`,
	}, "\n"), chief.Page{})
	var ids []string
	for _, m := range conv.Messages {
		if m.Proposal != nil {
			ids = append(ids, m.ID)
		}
	}
	if len(ids) != 3 {
		t.Fatalf("proposals:\n%s", said(conv))
	}
	s.api.hash = "v2" // the agent and the settings changed since
	_, err := s.c.Apply(context.Background(), shop, ids[0])
	if err == nil || !strings.Contains(err.Error(), "changed since") {
		t.Errorf("stale apply: %v", err)
	}
	conv, _ = s.c.Conversation(shop)
	if p := proposal(conv, ids[0]); p.Status != chief.StatusOpen || !strings.Contains(p.Error, "changed since") {
		t.Errorf("after a failed apply: %+v", p)
	}
	// A new workflow has no version to be stale against.
	if _, err := s.c.Apply(context.Background(), shop, ids[2]); err != nil {
		t.Errorf("new workflow: %v", err)
	}
	if err := s.c.Discard(shop, ids[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.c.Apply(context.Background(), shop, ids[1]); !errors.Is(err, chief.ErrNotOpen) {
		t.Errorf("applying a discarded proposal: %v", err)
	}
	if _, err := s.c.Apply(context.Background(), shop, "nope"); !errors.Is(err, chief.ErrNotFound) {
		t.Errorf("unknown proposal: %v", err)
	}
}

func proposal(conv chief.Conversation, id string) *chief.Proposal {
	for _, m := range conv.Messages {
		if m.ID == id {
			return m.Proposal
		}
	}
	return nil
}

func TestCancelAndErrors(t *testing.T) {
	s := newChief(t, "claude-code")
	if err := s.c.Send(shop, "say working\nhang", chief.Page{}); err != nil {
		t.Fatal(err)
	}
	if err := s.c.Send(shop, "say too", chief.Page{}); !errors.Is(err, chief.ErrBusy) {
		t.Errorf("second send while busy: %v", err)
	}
	if err := s.c.Reset(shop); !errors.Is(err, chief.ErrBusy) {
		t.Errorf("reset while busy: %v", err)
	}
	if err := s.c.Cancel(shop); err != nil {
		t.Fatal(err)
	}
	conv := s.wait(t)
	if last := conv.Messages[len(conv.Messages)-1]; last.Role != chief.RoleError || last.Text != "Stopped." {
		t.Errorf("after cancel:\n%s", said(conv))
	}

	// A failed turn says why, and the next message opens a new session.
	conv = s.send(t, "fail", chief.Page{})
	if last := conv.Messages[len(conv.Messages)-1]; last.Role != chief.RoleError || !strings.Contains(last.Text, "crashed") {
		t.Errorf("after a failure:\n%s", said(conv))
	}
	s.send(t, "say back", chief.Page{})
	if s.rt.started() != 2 {
		t.Errorf("sessions: %d", s.rt.started())
	}

	if err := s.c.Send(chief.Key{Project: "nope"}, "hi", chief.Page{}); !errors.Is(err, chief.ErrUnknownProj) {
		t.Errorf("unknown project: %v", err)
	}
	if err := s.c.Send(shop, "  ", chief.Page{}); err == nil {
		t.Error("an empty message was sent")
	}
}

func TestNoRuntime(t *testing.T) {
	s := newChief(t, "")
	conv := s.send(t, "say hi", chief.Page{})
	if last := conv.Messages[len(conv.Messages)-1]; last.Role != chief.RoleError || !strings.Contains(last.Text, "choose one in Settings") {
		t.Errorf("without a runtime:\n%s", said(conv))
	}
}

// TestToolSchemas: every tool's input schema is one an MCP client
// accepts. Claude's rejects the whole tool list for one bad schema (a
// null properties did it), and the chief then has no tools at all.
func TestToolSchemas(t *testing.T) {
	s := newChief(t, "claude-code")
	s.send(t, "say hi", chief.Page{})
	s.rt.mu.Lock()
	tools := s.rt.specs[0].Tools
	s.rt.mu.Unlock()
	if len(tools) == 0 {
		t.Fatal("no tools")
	}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch x := v.(type) {
		case nil:
			t.Errorf("%s is null", path)
		case map[string]any:
			for k, e := range x {
				walk(path+"."+k, e)
			}
		case []any:
			for i, e := range x {
				walk(fmt.Sprintf("%s[%d]", path, i), e)
			}
		}
	}
	for _, tl := range tools {
		b, err := json.Marshal(tl.InputSchema)
		if err != nil {
			t.Fatalf("%s: %v", tl.Name, err)
		}
		var schema map[string]any
		if err := json.Unmarshal(b, &schema); err != nil {
			t.Fatalf("%s: %v", tl.Name, err)
		}
		walk(tl.Name, schema)
		if schema["type"] != "object" {
			t.Errorf("%s: type %v", tl.Name, schema["type"])
		}
		if p, ok := schema["properties"]; ok {
			if _, isObj := p.(map[string]any); !isObj {
				t.Errorf("%s: properties is %s", tl.Name, b)
			}
		}
	}
}

// TestMove: a workflow's conversation moves from its name to its id once
// it has one, on disk too; an empty one doesn't, and one isn't moved onto
// another's.
func TestMove(t *testing.T) {
	s := newChief(t, "claude-code")
	from := chief.Key{Project: "shop", Topic: "workflow:fix"}
	to := chief.Key{Project: "shop", Topic: "workflow:wf_fix"}
	say := func(k chief.Key) {
		t.Helper()
		if err := s.c.Send(k, "say hello", chief.Page{}); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if conv, _ := s.c.Conversation(k); !conv.Busy && len(conv.Messages) == 2 {
				return
			}
		}
		t.Fatal("no answer")
	}
	// Nothing to move: nothing happens.
	if err := s.c.Move(from, to); err != nil {
		t.Errorf("empty: %v", err)
	}
	say(from)
	if err := s.c.Move(from, chief.Key{Project: "shop"}); !errors.Is(err, chief.ErrBadMove) {
		t.Errorf("to the project's: %v", err)
	}
	if err := s.c.Move(from, to); err != nil {
		t.Fatal(err)
	}
	if conv, _ := s.c.Conversation(to); len(conv.Messages) != 2 {
		t.Errorf("moved: %+v", conv)
	}
	if conv, _ := s.c.Conversation(from); len(conv.Messages) != 0 {
		t.Errorf("left behind: %+v", conv)
	}
	s.c.Close()
	s.c = s.open(t, "claude-code")
	if conv, _ := s.c.Conversation(to); len(conv.Messages) != 2 {
		t.Errorf("after a restart: %+v", conv)
	}
	// Not onto a conversation that has messages.
	say(from)
	if err := s.c.Move(from, to); !errors.Is(err, chief.ErrBadMove) {
		t.Errorf("onto another: %v", err)
	}

	// By id, the conversation is about fix: proposing another is refused.
	if err := s.c.Send(to, `call propose_workflow {"name":"ship","summary":"x","files":[{"path":"workflow.yaml","content":"name: ship\n# x\n"}]}`, chief.Page{}); err != nil {
		t.Fatal(err)
	}
	var text string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if conv, _ := s.c.Conversation(to); !conv.Busy {
			text = said(conv)
			break
		}
	}
	if !strings.Contains(text, "about the workflow fix:") {
		t.Errorf("scope by id:\n%s", text)
	}
}

// TestConversationKeptUnderTheProjectName: one kept before conversations
// were named by the project's id moves there when it's first read.
func TestConversationKeptUnderTheProjectName(t *testing.T) {
	s := newChief(t, "claude-code")
	old := filepath.Join(s.dir, "shop", "workflow-fix.json")
	if err := os.MkdirAll(filepath.Dir(old), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte(`{"messages":[{"id":"m1","role":"user","text":"from before"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	conv, err := s.c.Conversation(chief.Key{Project: "shop", Topic: "workflow:fix"})
	if err != nil {
		t.Fatal(err)
	}
	if conv.Project != shopID || len(conv.Messages) != 1 || conv.Messages[0].Text != "from before" {
		t.Fatalf("conversation = %+v", conv)
	}
	if _, err := os.Stat(filepath.Join(s.dir, shopID, "workflow-fix.json")); err != nil {
		t.Errorf("not moved to the project's id: %v", err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("the old file is still there: %v", err)
	}
}

// The chief's session disables external MCPs as its agent file says.
func TestChiefDisableExternalMCPs(t *testing.T) {
	for _, disable := range []bool{true, false} {
		s := &setup{rt: &fakeRuntimes{}, api: newFakeAPI(), dir: t.TempDir(), changes: make(chan chief.Key, 1000), disable: disable}
		s.c = s.open(t, "claude-code")
		s.send(t, "say hi", chief.Page{})
		if got := s.rt.specs[0].DisableExternalMCPs; got != disable {
			t.Errorf("disable_external_mcps %v: the session got %v", disable, got)
		}
	}
}

// propose_agent keeps the agent's disable_external_mcps when it leaves the
// field out, and the preview shows a change to it.
func TestProposeAgentExternalMCPs(t *testing.T) {
	s := newChief(t, "claude-code")
	s.api.agentDisable = true
	conv := s.send(t, strings.Join([]string{
		`call propose_agent {"name":"implementer","summary":"Terser.","instructions":"Be terse."}`,
		`call propose_agent {"name":"implementer","summary":"Let it use MCPs.","instructions":"Be terse.","disable_external_mcps":false}`,
		`call propose_agent {"name":"helper","summary":"New.","instructions":"Help."}`,
		`call propose_agent {"name":"locked","summary":"New.","instructions":"Help.","disable_external_mcps":true}`,
	}, "\n"), chief.Page{})
	var ps []*chief.Proposal
	for _, m := range conv.Messages {
		if m.Proposal != nil {
			ps = append(ps, m.Proposal)
		}
	}
	if len(ps) != 4 {
		t.Fatalf("proposals:\n%s", said(conv))
	}
	for i, want := range []struct {
		disable bool
		diff    string
		not     string
	}{
		{true, "+Be terse.", "-disable_external_mcps"},
		{false, "-disable_external_mcps: true", "+disable_external_mcps"},
		{false, "+Help.", "disable_external_mcps"},
		{true, "+disable_external_mcps: true", ""},
	} {
		if ps[i].Agent.DisableExternalMCPs != want.disable {
			t.Errorf("proposal %d: disable_external_mcps %v", i, ps[i].Agent.DisableExternalMCPs)
		}
		if !strings.Contains(ps[i].Diff, want.diff) || (want.not != "" && strings.Contains(ps[i].Diff, want.not)) {
			t.Errorf("proposal %d diff:\n%s", i, ps[i].Diff)
		}
	}
}

// propose_agent keeps the agent's disable_tools when it leaves the field
// out, and the preview shows a change to it.
func TestProposeAgentDisableTools(t *testing.T) {
	s := newChief(t, "claude-code")
	s.api.agentTools = []string{"notion.write"}
	conv := s.send(t, strings.Join([]string{
		`call propose_agent {"name":"implementer","summary":"Terser.","instructions":"Be terse."}`,
		`call propose_agent {"name":"implementer","summary":"Less.","instructions":"Be terse.","disable_tools":["notion.write","minimill.ask_human"]}`,
		`call propose_agent {"name":"implementer","summary":"All on.","instructions":"Be terse.","disable_tools":[]}`,
	}, "\n"), chief.Page{})
	var ps []*chief.Proposal
	for _, m := range conv.Messages {
		if m.Proposal != nil {
			ps = append(ps, m.Proposal)
		}
	}
	if len(ps) != 3 {
		t.Fatalf("proposals:\n%s", said(conv))
	}
	for i, want := range []struct {
		tools []string
		diff  string
	}{
		{[]string{"notion.write"}, " disable_tools: [notion.write]"},
		{[]string{"notion.write", "minimill.ask_human"}, "+disable_tools: [notion.write, minimill.ask_human]"},
		{nil, "-disable_tools: [notion.write]"},
	} {
		if strings.Join(ps[i].Agent.DisableTools, ",") != strings.Join(want.tools, ",") {
			t.Errorf("proposal %d: disable_tools %v", i, ps[i].Agent.DisableTools)
		}
		if !strings.Contains(ps[i].Diff, want.diff) {
			t.Errorf("proposal %d diff:\n%s", i, ps[i].Diff)
		}
	}
}
