package chief

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/Yud/minimill/internal/contracts/agent"
	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/lib/transcript"
)

// apiClient calls the daemon's API in process, as the GUI would.
type apiClient struct {
	ctx     context.Context
	h       http.Handler
	token   string
	project string
}

func (c *Chief) client(ctx context.Context, project string) apiClient {
	return apiClient{ctx: ctx, h: c.o.API, token: c.o.Token, project: project}
}

// errNotFound is an API 404, and ErrConflict a 409: what you'd change
// changed since.
var (
	errNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
)

// apiError is an API call that failed: its message, and its status as
// errNotFound or ErrConflict.
type apiError struct {
	code int
	msg  string
}

func (e *apiError) Error() string { return e.msg }

func (e *apiError) Is(target error) bool {
	return (target == errNotFound && e.code == http.StatusNotFound) ||
		(target == ErrConflict && e.code == http.StatusConflict)
}

// do calls a path under the project.
func (a apiClient) do(method, path string, body any) ([]byte, error) {
	return a.call(method, "/api/projects/"+url.PathEscape(a.project)+path, body)
}

func (a apiClient) call(method, path string, body any) ([]byte, error) {
	var r *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	} else {
		r = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(a.ctx, method, path, r)
	if err != nil {
		return nil, err
	}
	// The API answers only requests to localhost.
	req.Host = "localhost"
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Content-Type", "application/json")
	w := &recorder{header: http.Header{}, code: http.StatusOK}
	a.h.ServeHTTP(w, req)
	if w.code >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(w.body.Bytes(), &e)
		if e.Error == "" {
			e.Error = strings.TrimSpace(w.body.String())
		}
		return nil, &apiError{code: w.code, msg: e.Error}
	}
	return w.body.Bytes(), nil
}

type recorder struct {
	header http.Header
	code   int
	body   bytes.Buffer
}

func (r *recorder) Header() http.Header         { return r.header }
func (r *recorder) Write(b []byte) (int, error) { return r.body.Write(b) }
func (r *recorder) WriteHeader(code int)        { r.code = code }

// indent re-indents JSON for the agent, without the keys it doesn't need.
func indent(b []byte, drop ...string) string {
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return string(b)
	}
	if m, ok := v.(map[string]any); ok {
		for _, k := range drop {
			delete(m, k)
		}
	}
	out, _ := json.MarshalIndent(v, "", "  ")
	return string(out)
}

// args is a tool call's arguments.
type args map[string]any

func (a args) str(k string) string {
	s, _ := a[k].(string)
	return strings.TrimSpace(s)
}

func (a args) need(k string) (string, error) {
	if s := a.str(k); s != "" {
		return s, nil
	}
	return "", fmt.Errorf("%s is required", k)
}

func (a args) num(k string) (int, bool, error) {
	v, ok := a[k]
	if !ok || v == nil {
		return 0, false, nil
	}
	f, ok := v.(float64)
	if !ok || f != float64(int(f)) || f < 0 {
		return 0, false, fmt.Errorf("%s must be a whole number", k)
	}
	return int(f), true, nil
}

func (a args) files() ([]configc.WorkflowFile, error) {
	raw, _ := json.Marshal(a["files"])
	var fs []configc.WorkflowFile
	if err := json.Unmarshal(raw, &fs); err != nil || len(fs) == 0 {
		return nil, errors.New("files is required: every file of the workflow's folder, each {path, content}, workflow.yaml first")
	}
	return fs, nil
}

func (a args) origin() configc.Origin {
	if b, _ := a["shared"].(bool); b {
		return configc.OriginShared
	}
	return configc.OriginProject
}

func obj(props map[string]any, required ...string) map[string]any {
	// Never null: an MCP client rejects the whole tool list for it.
	if props == nil {
		props = map[string]any{}
	}
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		r := make([]any, len(required))
		for i, k := range required {
			r[i] = k
		}
		s["required"] = r
	}
	return s
}

var (
	str     = map[string]any{"type": "string"}
	integer = map[string]any{"type": "integer"}
	files   = map[string]any{
		"type":        "array",
		"description": "Every text file of the workflow's folder, workflow.yaml first. Files left out are removed.",
		"items":       obj(map[string]any{"path": str, "content": str}, "path", "content"),
	}
	shared = map[string]any{"type": "boolean", "description": "Save in your shared folder (~/.minimill), for every project, instead of this project's .minimill. Default false."}
)

// tools are the session's own tools, for one project's conversation.
func (c *Chief) tools(project string, cv *conv) []agent.Tool {
	tool := func(name, desc string, schema map[string]any, run func(api apiClient, a args) (string, error)) agent.Tool {
		return agent.Tool{Name: name, Description: desc, InputSchema: schema, Call: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var a args
			if err := json.Unmarshal(raw, &a); err != nil {
				return "", fmt.Errorf("the arguments aren't a JSON object: %w", err)
			}
			return run(c.client(ctx, project), a)
		}}
	}
	run := func(a args) (string, error) {
		id, err := a.need("run")
		return "/api/runs/" + url.PathEscape(id), err
	}

	own := []agent.Tool{
		tool("docs", "Read Minimill's guides. Topic connectors is the guide to writing a connector; its files are manifest.schema.json, protocol.openrpc.json and interfaces.json, the connector contract. Topic formats is the guide to file format versions; its file changelog.yaml lists every breaking change to a kind of file and how to fix it.", obj(map[string]any{
			"topic": map[string]any{"type": "string", "description": "The guide's topic: connectors or formats."},
			"file":  map[string]any{"type": "string", "description": "A file that comes with the guide, such as manifest.schema.json. Leave it out for the guide itself."},
		}, "topic"), func(api apiClient, a args) (string, error) {
			topic, err := a.need("topic")
			if err != nil {
				return "", err
			}
			path := "/api/docs/" + url.PathEscape(topic)
			if f := a.str("file"); f != "" {
				path += "/" + url.PathEscape(f)
			}
			b, err := api.call(http.MethodGet, path, nil)
			return string(b), err
		}),
		tool("propose_import", "Preview and propose importing a workflow or agent with its dependencies. The human must apply the proposal. Leave name out to list available definitions.", obj(map[string]any{
			"kind":   map[string]any{"type": "string", "enum": []string{"workflow", "agent"}},
			"source": map[string]any{"type": "string", "description": "builtin (the default) or the source project ID."},
			"name":   str,
		}, "kind"), func(api apiClient, a args) (string, error) {
			req := configc.ImportRequest{Source: cmp.Or(a.str("source"), "builtin"), Kind: a.str("kind"), Name: a.str("name")}
			if req.Kind != "workflow" && req.Kind != "agent" {
				return "", errors.New("choose workflow or agent")
			}
			b, err := api.do(http.MethodPost, "/imports/preview", req)
			if err != nil {
				return "", err
			}
			var preview configc.ImportPreview
			if err := json.Unmarshal(b, &preview); err != nil {
				return "", err
			}
			if req.Name == "" {
				return indent(b), nil
			}
			req.Targets = make(map[string]string, len(preview.Items))
			req.SourceHashes = make(map[string]string, len(preview.Items))
			var target string
			var changed bool
			for _, item := range preview.Items {
				key := item.Kind + ":" + item.Name
				req.Targets[key] = item.Target
				req.SourceHashes[key] = item.SourceHash
				changed = changed || !item.Reuse
				if item.Kind == req.Kind && item.Name == req.Name {
					target = item.Target
				}
			}
			if !changed {
				return "These definitions are already in the project.", nil
			}
			c.propose(cv, Proposal{
				Kind: KindImport, Name: target, Import: &req, ImportItems: preview.Items,
				Summary: fmt.Sprintf("Import the %s %s from %s.", req.Kind, req.Name, req.Source),
				Diff:    workflowDiff(nil, preview.Files),
			})
			return "Proposed. The human can apply or discard the import.", nil
		}),
		tool("list_workflows", "The project's workflows: name, description, where each comes from, and problems.", obj(nil),
			func(api apiClient, _ args) (string, error) {
				b, err := api.do(http.MethodGet, "/workflows", nil)
				return indent(b), err
			}),
		tool("get_workflow", "A workflow's files (workflow.yaml, prompts, schemas), where it's saved, what uses it, and its problems.", obj(map[string]any{"name": str}, "name"),
			func(api apiClient, a args) (string, error) {
				name, err := a.need("name")
				if err != nil {
					return "", err
				}
				b, err := api.do(http.MethodGet, "/workflows/"+url.PathEscape(name), nil)
				return indent(b, "workflows", "hash"), err
			}),
		tool("check_workflow", "Check a draft of a workflow's folder without saving it. Returns its problems, or says it has none.", obj(map[string]any{"name": str, "files": files, "shared": shared}, "name", "files"),
			func(api apiClient, a args) (string, error) {
				name, err := a.need("name")
				if err != nil {
					return "", err
				}
				fs, err := a.files()
				if err != nil {
					return "", err
				}
				return checkWorkflow(api, name, configc.WorkflowEdit{Origin: a.origin(), Files: fs})
			}),
		tool("list_agents", "The project's agents: runtime, model, instructions, where each comes from.", obj(nil),
			func(api apiClient, _ args) (string, error) {
				b, err := api.do(http.MethodGet, "/agents", nil)
				return indent(b), err
			}),
		tool("get_settings", "The project's settings file as written, the effective settings from every layer, and problems.", obj(nil),
			func(api apiClient, _ args) (string, error) {
				b, err := api.do(http.MethodGet, "/settings", nil)
				return indent(b, "hash"), err
			}),
		tool("list_runs", "The project's runs, newest first.", obj(map[string]any{
			"workflow": str, "status": map[string]any{"type": "string", "description": "running, waiting, succeeded, failed, cancelled, interrupted"}, "limit": integer,
		}), func(api apiClient, a args) (string, error) {
			q := url.Values{"project": {project}}
			for _, k := range []string{"workflow", "status"} {
				if v := a.str(k); v != "" {
					q.Set(k, v)
				}
			}
			n, ok, err := a.num("limit")
			if err != nil {
				return "", err
			}
			if !ok {
				n = 20
			}
			q.Set("limit", strconv.Itoa(n))
			b, err := api.call(http.MethodGet, "/api/runs?"+q.Encode(), nil)
			return indent(b), err
		}),
		tool("get_run", "A run: its status, inputs, steps with their attempts and outputs, and questions asked.", obj(map[string]any{"run": str}, "run"),
			func(api apiClient, a args) (string, error) {
				path, err := run(a)
				if err != nil {
					return "", err
				}
				b, err := api.call(http.MethodGet, path, nil)
				return indent(b, "definition"), err
			}),
		tool("get_diff", "The code a run changed: the whole run's diff, or one step's.", obj(map[string]any{"run": str, "step": integer}, "run"),
			func(api apiClient, a args) (string, error) {
				path, err := run(a)
				if err != nil {
					return "", err
				}
				if n, ok, err := a.num("step"); err != nil {
					return "", err
				} else if ok && n > 0 {
					path += "/steps/" + strconv.Itoa(n) + "/diff"
				} else {
					path += "/diff"
				}
				b, err := api.call(http.MethodGet, path, nil)
				if err != nil {
					return "", err
				}
				var d struct{ From, To, Patch string }
				if err := json.Unmarshal(b, &d); err != nil {
					return "", err
				}
				if d.Patch == "" {
					return "No changes.", nil
				}
				return d.Patch, nil
			}),
		tool("get_transcript", "What an agent step's session said and did, as text, a page at a time (the last page unless you give an offset).", obj(map[string]any{
			"run": str, "step": map[string]any{"type": "integer", "description": "The step's id, from get_run."}, "attempt": integer, "offset": integer,
		}, "run", "step"), func(api apiClient, a args) (string, error) {
			path, err := run(a)
			if err != nil {
				return "", err
			}
			step, ok, err := a.num("step")
			if err != nil {
				return "", err
			}
			if !ok || step == 0 {
				return "", errors.New("step is required: a step id from get_run")
			}
			attempt, ok, err := a.num("attempt")
			if err != nil {
				return "", err
			}
			steps := fmt.Sprintf("%s/steps/%d/attempts", path, step)
			if !ok || attempt == 0 {
				b, err := api.call(http.MethodGet, steps, nil)
				if err != nil {
					return "", err
				}
				var list []struct{ Attempt int }
				_ = json.Unmarshal(b, &list)
				if len(list) == 0 {
					return "", fmt.Errorf("step %d has no attempts", step)
				}
				attempt = list[len(list)-1].Attempt
			}
			b, err := api.call(http.MethodGet, fmt.Sprintf("%s/%d/transcript", steps, attempt), nil)
			if err != nil {
				return "", err
			}
			text := transcript.Render(b)
			if text == "" {
				return fmt.Sprintf("Step %d attempt %d has no transcript: it isn't an agent step, or it hasn't started.", step, attempt), nil
			}
			offset, given, err := a.num("offset")
			if err != nil {
				return "", err
			}
			return transcript.Page(text, offset, given, attempt), nil
		}),
		tool("propose_workflow", "Propose a new or changed workflow as one change: its whole folder, the child workflows (used with uses:, or run by a route step's run:) it creates, changes or deletes, and the agents it creates or changes. It's checked as a whole first; fix any errors and propose again. The human applies it all with a button, and can undo it.", obj(map[string]any{
			"name": str, "summary": map[string]any{"type": "string", "description": "What it changes, in a sentence or two."}, "files": files, "shared": shared,
			"agents": map[string]any{
				"type":        "array",
				"description": "Agents the change creates or changes, each whole, as for propose_agent (get_agent shows the current one; keep its description, model and other settings unless you change them). Leave out those that don't change.",
				"items": obj(map[string]any{
					"name": str, "description": str, "runtime": str, "model": str, "instructions": str, "max_running": integer,
					"disable_tools": map[string]any{"type": "array", "items": str}, "disable_external_mcps": map[string]any{"type": "boolean"},
				}, "name", "instructions"),
			},
			"children": map[string]any{
				"type":        "array",
				"description": "Child workflows this workflow uses that the change creates or changes: each its whole folder. Leave out those that don't change.",
				"items":       obj(map[string]any{"name": str, "files": files}, "name", "files"),
			},
			"delete_children": map[string]any{
				"type":        "array",
				"description": "Child workflows this workflow uses now that the change deletes: no longer used by anything.",
				"items":       str,
			},
		}, "name", "summary", "files"), func(api apiClient, a args) (string, error) {
			name, err := a.need("name")
			if err != nil {
				return "", err
			}
			summary, err := a.need("summary")
			if err != nil {
				return "", err
			}
			fs, err := a.files()
			if err != nil {
				return "", err
			}
			if ref := c.keyOf(cv).Workflow(); ref != "" {
				wf := ref
				if _, n, ok := workflowRef(api, ref); ok {
					wf = n
				}
				if name != wf {
					return "", fmt.Errorf("this conversation is about the workflow %s: propose changes to it and its child workflows only", wf)
				}
			}
			cs, err := c.changeSet(api, c.keyOf(cv), name, a.origin(), fs, a)
			if err != nil {
				return "", err
			}
			b, err := api.do(http.MethodPost, "/workflow-changes/check", map[string]any{"root": name, "changes": cs.changes})
			if err != nil {
				return "", errors.New("Not proposed: " + err.Error())
			}
			var chk configc.WorkflowCheck
			if err := json.Unmarshal(b, &chk); err != nil {
				return "", err
			}
			// Only its own children: each one it writes must be used by it.
			for _, ch := range cs.changes[1:] {
				if ch.Edit == nil && !ch.Delete && chk.Workflows[ch.Name] == nil {
					return "", fmt.Errorf("Not proposed: %s isn't used by %s. Change only %s and the child workflows it uses", ch.Name, name, name)
				}
			}
			desc := describeProblems(chk.Problems)
			if strings.HasPrefix(desc, "Errors") {
				return "", errors.New("Not proposed: " + desc)
			}
			diff := changeSetDiff(cs.changes, cs.current, cs.agents)
			if diff == "" {
				return "", errSame
			}
			c.propose(cv, Proposal{Kind: KindWorkflow, Name: name, Summary: summary, Changes: cs.changes, Diff: diff})
			return "Proposed. The human sees it with an Apply button. " + desc, nil
		}),
		tool("propose_agent", "Propose a new or changed agent. The human applies it with a button.", obj(map[string]any{
			"name": str, "summary": str, "description": str,
			"runtime":      map[string]any{"type": "string", "description": "claude-code, codex or grok; empty for the project's default."},
			"model":        str,
			"instructions": map[string]any{"type": "string", "description": "The agent's own prompt: who it is and how it works."},
			"max_running":  integer, "shared": shared,
			"disable_tools": map[string]any{"type": "array", "items": str,
				"description": "The tools it doesn't get: a connector (linear), its reads or writes (notion.read, notion.write), minimill for all of Minimill's optional tools, or one of them (minimill.ask_human, minimill.pause, minimill.report_progress). Everything else is on. This limits tools, not access: the agent may still reach a service through an external MCP or the shell. Leave it out to keep the agent's; an empty list turns all back on."},
			"disable_external_mcps": map[string]any{"type": "boolean",
				"description": "Stop it from using the MCP servers set up in its runtime, such as Claude Code; Minimill's own tools are always available. Leave it out to keep the agent's; false for a new one."},
		}, "name", "summary", "instructions"), func(api apiClient, a args) (string, error) {
			name, err := a.need("name")
			if err != nil {
				return "", err
			}
			summary, err := a.need("summary")
			if err != nil {
				return "", err
			}
			instructions, err := a.need("instructions")
			if err != nil {
				return "", err
			}
			maxRunning, _, err := a.num("max_running")
			if err != nil {
				return "", err
			}
			edit := configc.AgentEdit{
				Origin: a.origin(), Name: name, Description: a.str("description"), Runtime: a.str("runtime"),
				Model: a.str("model"), Instructions: instructions, MaxRunning: maxRunning,
			}
			b, err := api.do(http.MethodGet, "/agents", nil)
			if err != nil {
				return "", err
			}
			var list []configc.AgentInfo
			if err := json.Unmarshal(b, &list); err != nil {
				return "", err
			}
			var cur *configc.AgentInfo
			for i, ag := range list {
				if ag.Name != name {
					continue
				}
				// The list holds the one in use.
				cur = &list[i]
				if ag.Source.Origin == edit.Origin {
					edit.Hash = ag.Hash
				}
			}
			switch t, ok := a["disable_tools"].([]any); {
			case ok:
				for _, v := range t {
					if s, _ := v.(string); strings.TrimSpace(s) != "" {
						edit.DisableTools = append(edit.DisableTools, strings.TrimSpace(s))
					}
				}
			case cur != nil:
				edit.DisableTools = cur.DisableTools
			}
			if d, ok := a["disable_external_mcps"].(bool); ok {
				edit.DisableExternalMCPs = d
			} else if cur != nil {
				edit.DisableExternalMCPs = cur.DisableExternalMCPs
			}
			diff := agentDiff(cur, edit)
			if diff == "" {
				return "", errSame
			}
			c.propose(cv, Proposal{Kind: KindAgent, Name: name, Summary: summary, Agent: &edit, Diff: diff})
			return "Proposed. The human sees it with an Apply button.", nil
		}),
		tool("propose_settings", "Propose the project's settings file: all of it, as an object in the file's format (get_settings shows the current one). The human applies it with a button.", obj(map[string]any{
			"summary":  str,
			"settings": map[string]any{"type": "object", "description": "The whole settings file."},
		}, "summary", "settings"), func(api apiClient, a args) (string, error) {
			summary, err := a.need("summary")
			if err != nil {
				return "", err
			}
			settings, ok := a["settings"].(map[string]any)
			if !ok {
				return "", errors.New("settings is required: the whole settings file, as an object")
			}
			b, err := api.do(http.MethodGet, "/settings", nil)
			if err != nil {
				return "", err
			}
			var cur configc.ProjectSettings
			if err := json.Unmarshal(b, &cur); err != nil {
				return "", err
			}
			diff := settingsDiff(cmp.Or(cur.Project, project), cur.Settings, settings)
			if diff == "" {
				return "", errSame
			}
			c.propose(cv, Proposal{Kind: KindSettings, Name: project, Summary: summary, Settings: settings, SettingsHash: cur.Hash, Diff: diff})
			return "Proposed. The human sees it with an Apply button.", nil
		}),
	}
	// Triggers start a workflow: only its own conversation proposes them,
	// for now. One creating a workflow has the tools from the start: its
	// session goes on when the workflow is saved.
	if k := c.keyOf(cv); k.Workflow() != "" || k.creating() {
		own = append(own, c.triggerTools(project, cv, tool)...)
	}
	return own
}

// errSame: a proposal that changes nothing isn't shown.
var errSame = errors.New("Not proposed: it's the same as what's there now")

// checkWorkflow checks a draft and describes its problems: "Errors…" when
// it can't be saved.
func checkWorkflow(api apiClient, name string, edit configc.WorkflowEdit) (string, error) {
	b, err := api.do(http.MethodPost, "/workflows/"+url.PathEscape(name)+"/check", edit)
	if err != nil {
		return "", err
	}
	var chk configc.WorkflowCheck
	if err := json.Unmarshal(b, &chk); err != nil {
		return "", err
	}
	return describeProblems(chk.Problems), nil
}

// workflowRef finds a workflow by id or name, in the project's list:
// its id and name. ok is false if there's none.
func workflowRef(api apiClient, ref string) (id, name string, ok bool) {
	b, err := api.do(http.MethodGet, "/workflows", nil)
	if err != nil {
		return "", "", false
	}
	var list []configc.WorkflowInfo
	if json.Unmarshal(b, &list) != nil {
		return "", "", false
	}
	for _, w := range list {
		if w.ID == ref && ref != "" {
			return w.ID, w.Name, true
		}
	}
	for _, w := range list {
		if w.Name == ref {
			return w.ID, w.Name, true
		}
	}
	return "", "", false
}

// describeProblems says what a check found: "Errors…" when it can't be
// saved.
func describeProblems(ps configc.Problems) string {
	var errs, warns []string
	for _, p := range ps {
		line := p.File
		if p.Line > 0 {
			line += ":" + strconv.Itoa(p.Line)
		}
		if p.Field != "" {
			line += " (" + p.Field + ")"
		}
		line += ": " + p.Message
		if p.Warning {
			warns = append(warns, line)
		} else {
			errs = append(errs, line)
		}
	}
	var out strings.Builder
	if len(errs) > 0 {
		fmt.Fprintf(&out, "Errors, which must be fixed:\n- %s\n", strings.Join(errs, "\n- "))
	}
	if len(warns) > 0 {
		fmt.Fprintf(&out, "Warnings:\n- %s\n", strings.Join(warns, "\n- "))
	}
	if out.Len() == 0 {
		return "No problems."
	}
	return strings.TrimSpace(out.String())
}

// proposedSet is a workflow proposal's change set, and each folder as it
// is now (nil for a new one), for the diff.
type proposedSet struct {
	changes []configc.WorkflowChange
	current map[string][]configc.WorkflowFile
	// agents are the agents it changes, as they are now.
	agents map[string]*configc.AgentInfo
}

// changeSet builds a workflow proposal's change set: the workflow first,
// then its children. Each change starts from the version where it's
// saved: a child stays where it is, unless it's built in, when a copy in
// the workflow's place overrides it.
func (c *Chief) changeSet(api apiClient, k Key, name string, origin configc.Origin, files []configc.WorkflowFile, a args) (*proposedSet, error) {
	ps := &proposedSet{current: map[string][]configc.WorkflowFile{}, agents: map[string]*configc.AgentInfo{}}
	open := func(n string) (*configc.WorkflowDoc, error) {
		b, err := api.do(http.MethodGet, "/workflows/"+url.PathEscape(n), nil)
		if errors.Is(err, errNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		var doc configc.WorkflowDoc
		return &doc, json.Unmarshal(b, &doc)
	}
	// child says a workflow can't be started: it runs only inside another.
	child := func(doc *configc.WorkflowDoc) bool {
		w := doc.Workflows[doc.Name]
		return w != nil && w.Workspace == ""
	}

	root, err := open(name)
	if err != nil {
		return nil, err
	}
	rc := configc.WorkflowChange{Name: name, Origin: origin, Files: files}
	if root != nil {
		if k.creating() {
			return nil, fmt.Errorf("a workflow named %s exists already: choose another name", name)
		}
		ps.current[name] = root.Files
		if root.Source.Origin == origin {
			rc.Hash = root.Hash
		}
	}
	ps.changes = append(ps.changes, rc)

	var children []struct {
		Name  string                 `json:"name"`
		Files []configc.WorkflowFile `json:"files"`
	}
	if raw, ok := a["children"]; ok && raw != nil {
		b, _ := json.Marshal(raw)
		if err := json.Unmarshal(b, &children); err != nil {
			return nil, errors.New("children must be a list of {name, files}")
		}
	}
	seen := map[string]bool{name: true}
	for _, ch := range children {
		if seen[ch.Name] {
			return nil, fmt.Errorf("%s is in the change twice", ch.Name)
		}
		seen[ch.Name] = true
		if len(ch.Files) == 0 {
			return nil, fmt.Errorf("child %s: files is required, its whole folder", ch.Name)
		}
		doc, err := open(ch.Name)
		if err != nil {
			return nil, err
		}
		cc := configc.WorkflowChange{Name: ch.Name, Origin: origin, Files: ch.Files}
		if doc != nil {
			if !child(doc) {
				return nil, fmt.Errorf("%s can be started on its own, so it isn't a child workflow: change it in its own editor", ch.Name)
			}
			ps.current[ch.Name] = doc.Files
			if doc.Source.Origin != configc.OriginBuiltin {
				cc.Origin, cc.Hash = doc.Source.Origin, doc.Hash
			}
		}
		ps.changes = append(ps.changes, cc)
	}

	var deletes []string
	if raw, ok := a["delete_children"]; ok && raw != nil {
		b, _ := json.Marshal(raw)
		if err := json.Unmarshal(b, &deletes); err != nil {
			return nil, errors.New("delete_children must be a list of workflow names")
		}
	}
	for _, n := range deletes {
		if seen[n] {
			return nil, fmt.Errorf("%s is in the change twice", n)
		}
		seen[n] = true
		if root == nil || root.Workflows[n] == nil {
			return nil, fmt.Errorf("%s isn't a child workflow of %s: delete only the children it uses now", n, name)
		}
		doc, err := open(n)
		if err != nil {
			return nil, err
		}
		switch {
		case doc == nil:
			return nil, fmt.Errorf("there's no workflow %s", n)
		case doc.Source.Origin == configc.OriginBuiltin:
			return nil, fmt.Errorf("%s is built in, so it can't be deleted; stop using it instead", n)
		case !child(doc):
			return nil, fmt.Errorf("%s can be started on its own, so it isn't a child workflow and can't be deleted here", n)
		}
		ps.current[n] = doc.Files
		ps.changes = append(ps.changes, configc.WorkflowChange{Name: n, Origin: doc.Source.Origin, Delete: true, Hash: doc.Hash})
	}

	var edits []configc.AgentEdit
	if raw, ok := a["agents"]; ok && raw != nil {
		b, _ := json.Marshal(raw)
		if err := json.Unmarshal(b, &edits); err != nil {
			return nil, errors.New("agents must be a list of agents, each with a name and instructions")
		}
	}
	if len(edits) > 0 {
		b, err := api.do(http.MethodGet, "/agents", nil)
		if err != nil {
			return nil, err
		}
		var list []configc.AgentInfo
		if err := json.Unmarshal(b, &list); err != nil {
			return nil, err
		}
		agentSeen := map[string]bool{}
		for _, e := range edits {
			if agentSeen[e.Name] {
				return nil, fmt.Errorf("agent %s is in the change twice", e.Name)
			}
			agentSeen[e.Name] = true
			if strings.TrimSpace(e.Instructions) == "" {
				return nil, fmt.Errorf("agent %s: instructions is required", e.Name)
			}
			e.Origin = origin
			cc := configc.WorkflowChange{Name: e.Name, Agent: true, Origin: origin}
			for i, ag := range list {
				if ag.Name != e.Name {
					continue
				}
				// The list holds the one in use: a built-in one is
				// overridden by a copy in the workflow's place.
				ps.agents[e.Name] = &list[i]
				if ag.Source.Origin != configc.OriginBuiltin {
					e.Origin, cc.Origin, cc.Hash = ag.Source.Origin, ag.Source.Origin, ag.Hash
				}
			}
			e.Hash = cc.Hash
			cc.Edit = &e
			ps.changes = append(ps.changes, cc)
		}
	}
	return ps, nil
}
