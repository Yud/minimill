//go:build darwin || linux

package agents

// Minimill's MCP server: the tools agents call (set_output, ask_human,
// report_progress, and extra tools such as connector reads and actions), served over MCP's Streamable HTTP transport on
// 127.0.0.1, one secret URL per session. Each request is one JSON-RPC
// message answered with application/json; there's no SSE stream.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/Yud/minimill/internal/contracts/agent"
)

// mcpVersions are the MCP protocol versions the server speaks, newest
// first.
var mcpVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26"}

type mcpServer struct {
	srv  *http.Server
	base string // http://127.0.0.1:<port>/mcp/

	mu       sync.Mutex
	sessions map[string]*mcpSession
}

// mcpSession is one agent session's view of the server.
type mcpSession struct {
	host     agent.Host
	schema   *jsonschema.Schema
	toolList []any
	// own are a session's own tools, which replace a step's.
	own map[string]agent.Tool
	// extra are tools offered with a step's, such as connector reads and actions.
	extra  map[string]agent.Tool
	record func(kind string, data any)
	// turn returns the context of the turn in progress, which ends when
	// the turn is cancelled or the session closed.
	turn func() context.Context
	// maxHold caps how long ask_human waits for the host.
	maxHold time.Duration
	// notes are added to the step's instructions.
	notes []string
	// off are Minimill's own tools that are turned off: they aren't listed,
	// and a call to one is refused.
	off map[string]bool

	mu       sync.Mutex
	inflight map[string]context.CancelFunc // by JSON-RPC id
}

func startMCP() (*mcpServer, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("agents: MCP server: %w", err)
	}
	s := &mcpServer{sessions: map[string]*mcpSession{}, base: "http://" + ln.Addr().String() + "/mcp/"}
	// No write timeout: ask_human holds its request open while you're
	// asked.
	s.srv = &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.srv.Serve(ln) }()
	return s, nil
}

func (s *mcpServer) close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return s.srv.Shutdown(ctx)
}

// register adds a session and returns its URL.
func (s *mcpServer) register(ms *mcpSession) (string, func(), error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	token := hex.EncodeToString(b)
	ms.inflight = map[string]context.CancelFunc{}
	s.mu.Lock()
	s.sessions[token] = ms
	s.mu.Unlock()
	return s.base + token, func() {
		s.mu.Lock()
		delete(s.sessions, token)
		s.mu.Unlock()
	}, nil
}

type mcpMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
}

func (s *mcpServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutPrefix(r.URL.Path, "/mcp/")
	s.mu.Lock()
	ms := s.sessions[token]
	s.mu.Unlock()
	if !ok || ms == nil {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodPost:
	case http.MethodDelete:
		w.WriteHeader(http.StatusOK) // ending the MCP session: nothing to free
		return
	default:
		w.Header().Set("Allow", "POST, DELETE")
		w.WriteHeader(http.StatusMethodNotAllowed) // no server-sent stream
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var m mcpMessage
	if err := json.Unmarshal(bytes.TrimSpace(body), &m); err != nil || m.Method == "" {
		writeJSON(w, map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": -32700, "message": "expected one JSON-RPC request or notification"}})
		return
	}
	if len(m.ID) == 0 {
		ms.notification(m)
		w.WriteHeader(http.StatusAccepted)
		return
	}
	answer := func() any {
		result, rerr := ms.request(r.Context(), m)
		resp := map[string]any{"jsonrpc": "2.0", "id": m.ID}
		if rerr != nil {
			resp["error"] = rerr
		} else {
			resp["result"] = result
		}
		return resp
	}
	// A tool call may be held for minutes (ask_human). Answering as an
	// event stream sends the headers at once and keeps the connection
	// visibly alive, so the agent's HTTP client doesn't give up waiting.
	f, canFlush := w.(http.Flusher)
	if m.Method != "tools/call" || !canFlush || !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		writeJSON(w, answer())
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	f.Flush()
	done := make(chan any, 1)
	go func() { done <- answer() }()
	tick := time.NewTicker(keepAlive)
	defer tick.Stop()
	for {
		select {
		case resp := <-done:
			b, _ := json.Marshal(resp)
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", b)
			f.Flush()
			return
		case <-tick.C:
			fmt.Fprint(w, ": keep-alive\n\n")
			f.Flush()
		}
	}
}

// keepAlive is how often a held tool call's stream shows it's alive.
var keepAlive = 30 * time.Second

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

type rpcErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (ms *mcpSession) notification(m mcpMessage) {
	if m.Method != "notifications/cancelled" {
		return
	}
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	_ = json.Unmarshal(m.Params, &p)
	ms.mu.Lock()
	cancel := ms.inflight[string(p.RequestID)]
	ms.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (ms *mcpSession) request(ctx context.Context, m mcpMessage) (any, *rpcErr) {
	switch m.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(m.Params, &p)
		version := mcpVersions[0]
		for _, v := range mcpVersions {
			if v == p.ProtocolVersion {
				version = v
			}
		}
		return map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "minimill", "version": "0"},
			"instructions":    ms.instructions(),
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": ms.toolList}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
			Meta      struct {
				// Claude Code sends the id of its tool use.
				ToolUseID string `json:"claudecode/toolUseId"`
			} `json:"_meta"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, &rpcErr{Code: -32602, Message: err.Error()}
		}
		ctx = agent.WithToolCallID(ctx, callID(p.Meta.ToolUseID))
		// The call ends with the turn, if the agent cancels it, or if
		// the agent hangs up.
		cx, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(ms.turn(), cancel)
		ms.mu.Lock()
		ms.inflight[string(m.ID)] = cancel
		ms.mu.Unlock()
		defer func() {
			stop()
			cancel()
			ms.mu.Lock()
			delete(ms.inflight, string(m.ID))
			ms.mu.Unlock()
		}()
		text, isErr := ms.call(cx, p.Name, p.Arguments)
		ms.record("mcp", map[string]any{"tool": p.Name, "arguments": p.Arguments, "result": text, "error": isErr})
		res := map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": isErr}
		// A tool with an output schema returns its result as structured
		// content too, as MCP asks.
		if t, ok := ms.tool(p.Name); ok && t.OutputSchema != nil && !isErr {
			var obj map[string]any
			if json.Unmarshal([]byte(text), &obj) == nil {
				res["structuredContent"] = obj
			}
		}
		return res, nil
	}
	return nil, &rpcErr{Code: -32601, Message: "method not found: " + m.Method}
}

// callID is a tool call's id: the runtime's, or a random one when it
// sends none. JSON-RPC ids restart with each session, so they can't be
// used.
func callID(runtime string) string {
	if runtime != "" {
		return runtime
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "call_" + hex.EncodeToString(b)
}

// errHoldLimit ends a hold that reached the runtime's limit.
var errHoldLimit = errors.New("held as long as the runtime allows")

// suspendedText tells a suspended agent what to do.
const suspendedText = "Minimill has suspended this session while it waits for the human's answer. End your turn now, without doing anything else. A new session will continue from your handoff once the human answers."

// waitingText tells an agent whose wait_for was accepted what to do.
const waitingText = "Minimill has paused this run. End your turn now, without doing anything else and without calling set_output. When what you're waiting for happens, a new session starts the task again on a fresh copy of the latest base branch."

// call runs a tool. The text goes back to the agent; isErr marks a call
// the agent should correct.
func (ms *mcpSession) call(ctx context.Context, name string, args json.RawMessage) (string, bool) {
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	if ms.off[name] {
		return name + " is unavailable in this session. Carry on without it.", true
	}
	if len(ms.own) > 0 {
		t, ok := ms.own[name]
		if !ok {
			return "No tool named " + name + ".", true
		}
		text, err := t.Call(ctx, args)
		if err != nil {
			return err.Error(), true
		}
		return text, false
	}
	if t, ok := ms.extra[name]; ok {
		text, err := t.Call(ctx, args)
		if err != nil {
			return err.Error(), true
		}
		return text, false
	}
	switch name {
	case "set_output":
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(args))
		if err != nil {
			return "set_output: arguments aren't JSON: " + err.Error(), true
		}
		if err := ms.schema.Validate(doc); err != nil {
			return "The output doesn't match the step's schema; fix it and call set_output again:\n" + err.Error(), true
		}
		if err := ms.host.SetOutput(ctx, args); err != nil {
			return "set_output: " + err.Error(), true
		}
		return "Recorded. End your turn when you've nothing more to do.", false
	case "ask_human":
		var q agent.Question
		if err := json.Unmarshal(args, &q); err != nil || strings.TrimSpace(q.Question) == "" {
			return "ask_human needs a question.", true
		}
		// Past maxHold the agent would give up on the call: answer as
		// suspended before it does.
		hold, cancel := context.WithTimeoutCause(ctx, ms.maxHold, errHoldLimit)
		defer cancel()
		a, err := ms.host.AskHuman(hold, q)
		switch {
		case ctx.Err() == nil && errors.Is(context.Cause(hold), errHoldLimit):
			return suspendedText, false
		case errors.Is(err, context.Canceled) || ctx.Err() != nil:
			return "The question was withdrawn: the turn was cancelled.", true
		case err != nil:
			return "ask_human: " + err.Error(), true
		case a.Suspended:
			return suspendedText, false
		}
		return "The human answered: " + a.Text, false
	case "wait_for":
		var w agent.Wait
		if err := json.Unmarshal(args, &w); err != nil {
			return "wait_for: " + err.Error(), true
		}
		if err := ms.host.WaitFor(ctx, w); err != nil {
			return "wait_for: " + err.Error(), true
		}
		return waitingText, false
	case "report_progress":
		var p struct {
			Note string `json:"note"`
		}
		_ = json.Unmarshal(args, &p)
		if err := ms.host.ReportProgress(ctx, p.Note); err != nil {
			return "report_progress: " + err.Error(), true
		}
		return "Noted.", false
	}
	return "No tool named " + name + ".", true
}

// tool returns a session's own or extra tool.
func (ms *mcpSession) tool(name string) (agent.Tool, bool) {
	if len(ms.own) > 0 {
		t, ok := ms.own[name]
		return t, ok
	}
	t, ok := ms.extra[name]
	return t, ok
}

func (ms *mcpSession) instructions() string {
	if len(ms.own) > 0 {
		return "Minimill's tools for this conversation."
	}
	base := "Minimill runs this session as a step of a workflow. Hand over your result with set_output when you're done."
	if !ms.off["wait_for"] {
		base += " If your work depends on something that isn't done yet but will be, such as a blocking ticket or a PR that isn't merged, pause with wait_for."
	}
	if !ms.off["ask_human"] {
		base += " If the task is unclear, or something only a person can fix blocks you, call ask_human."
	}
	notes := ms.notes
	if len(ms.off) > 0 {
		// Its instructions may still mention a tool that's off.
		notes = append([]string{"These tools are unavailable in this session: " + strings.Join(slices.Sorted(maps.Keys(ms.off)), ", ") + ". If your instructions mention one, carry on without it."}, notes...)
	}
	return strings.Join(append([]string{base}, notes...), " ")
}

// ownTools lists a session's own tools.
func ownTools(ts []agent.Tool) []any {
	list := make([]any, 0, len(ts))
	for _, t := range ts {
		schema := t.InputSchema
		if schema == nil {
			schema = map[string]any{"type": "object"}
		}
		entry := map[string]any{"name": t.Name, "description": t.Description, "inputSchema": schema}
		if t.OutputSchema != nil {
			entry["outputSchema"] = t.OutputSchema
		}
		list = append(list, entry)
	}
	return list
}

// DocsTool is the docs tool: it reads a guide built into the binary, or
// one of its files, with read. Step sessions get it; the chief makes its
// own.
func DocsTool(read func(topic, file string) ([]byte, error)) agent.Tool {
	return agent.Tool{
		Name:        "docs",
		Description: "Read Minimill's guides. Topic connectors is the guide to writing a connector; its files are manifest.schema.json, protocol.openrpc.json and interfaces.json, the connector contract. Topic formats is the guide to file format versions; its file changelog.yaml lists every breaking change to a kind of file and how to fix it.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []any{"topic"},
			"properties": map[string]any{
				"topic": map[string]any{"type": "string", "description": "The guide's topic: connectors or formats."},
				"file":  map[string]any{"type": "string", "description": "A file that comes with the guide, such as manifest.schema.json or interfaces.json. Leave it out for the guide itself."},
			},
		},
		Call: func(_ context.Context, args json.RawMessage) (string, error) {
			var p struct{ Topic, File string }
			if err := json.Unmarshal(args, &p); err != nil {
				return "", fmt.Errorf("the arguments aren't a JSON object: %w", err)
			}
			if strings.TrimSpace(p.Topic) == "" {
				return "", errors.New("topic is required")
			}
			b, err := read(strings.TrimSpace(p.Topic), strings.TrimSpace(p.File))
			if err != nil {
				return "", err
			}
			return string(b), nil
		},
	}
}

// stepTools are the tools every step session has.
var stepTools = map[string]struct{}{"set_output": {}, "ask_human": {}, "wait_for": {}, "report_progress": {}}

// tools builds the tool list and set_output's schema for a step's output
// schema: its fields plus the summary every agent step returns.
func tools(output map[string]any) ([]any, *jsonschema.Schema, error) {
	schema := map[string]any{"type": "object"}
	for k, v := range output {
		schema[k] = v
	}
	props := map[string]any{}
	if p, ok := schema["properties"].(map[string]any); ok {
		for k, v := range p {
			props[k] = v
		}
	}
	props["summary"] = map[string]any{"type": "string", "description": "What you did, in a few sentences, for the human reading the run."}
	schema["properties"] = props
	required := []any{"summary"}
	if r, ok := schema["required"].([]any); ok {
		for _, x := range r {
			if x != "summary" {
				required = append(required, x)
			}
		}
	}
	schema["required"] = required

	// Round-trip through JSON so the compiler sees plain JSON values.
	b, err := json.Marshal(schema)
	if err != nil {
		return nil, nil, err
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return nil, nil, err
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("minimill:set_output", doc); err != nil {
		return nil, nil, err
	}
	compiled, err := c.Compile("minimill:set_output")
	if err != nil {
		return nil, nil, fmt.Errorf("the step's output schema: %w", err)
	}
	var inputSchema any
	_ = json.Unmarshal(b, &inputSchema)

	list := []any{
		map[string]any{
			"name":        "set_output",
			"description": "Hand over the step's result. Call it once you've finished the task, then end your turn. If the output is rejected, fix it and call again.",
			"inputSchema": inputSchema,
		},
		map[string]any{
			"name":        "ask_human",
			"description": "Ask the human a question when you're blocked on something only they can resolve (a decision, missing access, a broken environment). Write a handoff so a fresh session can carry on if this one is suspended while waiting.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []any{"question", "handoff"},
				"properties": map[string]any{
					"title":    map[string]any{"type": "string", "description": "The question on one short, plain line: no URLs, raw errors or line breaks. The human sees this first and opens it for the rest. Leave it out when the question is itself one short line."},
					"question": map[string]any{"type": "string", "description": "The whole question, and why it blocks you, in Markdown. It must make sense without the title. Put raw errors and command output word for word in a code block."},
					"choices":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Answers you expect, if any."},
					"handoff": map[string]any{
						"type":        "object",
						"description": "Everything a fresh session needs to continue without you.",
						"properties": map[string]any{
							"goal":     map[string]any{"type": "string"},
							"done":     map[string]any{"type": "string", "description": "What you've done so far."},
							"state":    map[string]any{"type": "string", "description": "The state of the workspace."},
							"findings": map[string]any{"type": "string", "description": "Findings and dead ends."},
							"plans":    map[string]any{"type": "string", "description": "What you'd do for each likely answer."},
						},
					},
				},
			},
		},
		map[string]any{
			"name":        "wait_for",
			"description": "Pause the run until something else is done, such as a blocking ticket, and carry on when it is: no agent runs while it waits. Check for blockers early. If you've changed files, Minimill commits them on your branch, locally, and when the run wakes it merges the latest base branch into it and runs setup again; if that conflicts, fix the conflicts first without losing your work. Say what to wait for in `any`: conditions, each an event from `list_events` and `on`, the resource it is about (its web address, key or reference). The first one that happens wakes the run, and you get that event and its payload. An event about a resource linked to `on` counts too, such as the PR Minimill opened for a ticket. Or give only a time in `after`. If an event, resource or field in `if` is unknown, the call is refused and says what is valid. After this call is accepted, end your turn.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []any{"reason"},
				"properties": map[string]any{
					"any": map[string]any{
						"type":        "array",
						"description": "What to wait for: the first condition that happens wakes the run.",
						"items": map[string]any{
							"type":     "object",
							"required": []any{"event", "on"},
							"properties": map[string]any{
								"event": map[string]any{"type": "string", "description": "An event from list_events, such as code_host.pr.merged."},
								"on":    map[string]any{"type": "string", "description": "The resource it is about: its web address, key or reference, such as MIN-62."},
								"if":    map[string]any{"type": "string", "description": "A condition on the event, such as event.payload.base == run.base. It can use event and run (run.base is the branch your run started from). Optional."},
							},
						},
					},
					"after":  map[string]any{"type": "string", "description": "A time to wait, such as 2h or 3d, instead of any."},
					"reason": map[string]any{"type": "string", "description": "A short sentence, in plain words, saying what the run waits for. Name it, by its key and title if it has them, such as: Waiting for MIN-62: Add a login page. The user reads it on the run page and on Home, so leave out event names and internal ids."},
				},
			},
		},
		map[string]any{
			"name":        "report_progress",
			"description": "Tell the human, in one line, what you're doing now. Optional.",
			"inputSchema": map[string]any{"type": "object", "required": []any{"note"}, "properties": map[string]any{"note": map[string]any{"type": "string"}}},
		},
	}
	return list, compiled, nil
}
