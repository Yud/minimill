// fakeagent is an ACP v1 agent for agents' tests. Each line of a prompt is
// a command:
//
//	say <text>            send an agent_message_chunk
//	system                say the system prompt it was given
//	new                   say session/new's params, as JSON
//	permission <title>    ask permission to run a tool; say the outcome
//	permission-mcp <title> the same for an MCP tool, marked as codex-acp does
//	call <tool> <json>    call a tool on the session's MCP server; say the result
//	ask-first             from here on, ask permission before each call, as
//	                      Claude does ("minimill: <tool>", kind other)
//	wait                  wait until the turn is cancelled
//	write <file> <text>   write a file in the session's folder
//	silent <duration>     send nothing for that long (or until cancelled)
//	until <file>          send nothing until the file is in the session's
//	                      folder (or until cancelled)
//	first: <command>      run only if the prompt has no human's answer
//	then: <command>       run only if it has one (a resumed session, or one
//	                      that starts again after wait_for)
//	remind: <command>     run when reminded to call set_output
//
// A rules file (FAKE_RULES, or ~/.fakeagent-rules) adds commands to prompts
// that contain a given text (see ruleLines).
// FAKE_NO_SYSTEM_PROMPT=1 drops the systemPrompt capability;
// FAKE_AUTH_REQUIRED=1 makes session/new fail as an agent without a login
// does; FAKE_META_USAGE=1 reports usage under _meta, as Grok does.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type msg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

var (
	wmu     sync.Mutex
	mu      sync.Mutex
	nextID  = 100
	pending = map[string]chan msg{}
	mcpURL  string
	system  string
	// newParams are session/new's params.
	newParams json.RawMessage
	cancel    chan struct{}
	mcpInit   bool
	// calls counts tool calls, for their ids.
	calls int
	// keepAlives counts keep-alive comments seen in event streams.
	keepAlives int
	cwd        string
	reminded   []string
)

func send(m msg) {
	m.JSONRPC = "2.0"
	b, _ := json.Marshal(m)
	wmu.Lock()
	defer wmu.Unlock()
	os.Stdout.Write(append(b, '\n'))
}

func reply(id json.RawMessage, result any) {
	b, _ := json.Marshal(result)
	send(msg{ID: id, Result: b})
}

func call(method string, params any) msg {
	mu.Lock()
	nextID++
	id := json.RawMessage(fmt.Sprintf(`"agent-%d"`, nextID)) // a string id
	ch := make(chan msg, 1)
	pending[string(id)] = ch
	mu.Unlock()
	b, _ := json.Marshal(params)
	send(msg{ID: id, Method: method, Params: b})
	return <-ch
}

func say(text string) {
	b, _ := json.Marshal(map[string]any{"sessionId": "s1", "update": map[string]any{
		"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": text}}})
	send(msg{Method: "session/update", Params: b})
}

func mcp(method string, params any, id int) (json.RawMessage, error) {
	body := map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
	if id > 0 {
		body["id"] = id
	}
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, mcpURL, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream") // as MCP clients must
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if id == 0 {
		return nil, nil
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		var data []byte
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, ": ") {
				keepAlives++
			}
			if d, ok := strings.CutPrefix(line, "data: "); ok {
				data = []byte(d)
			}
		}
		raw = data
	}
	var r struct {
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	if r.Error != nil {
		return nil, fmt.Errorf("%s", r.Error)
	}
	return r.Result, nil
}

// ruleLines gives the commands a rules file adds to a prompt: FAKE_RULES,
// or else ~/.fakeagent-rules (Minimill passes agents HOME but not other
// variables). The file holds blocks: a line `when <text>`, then the
// commands to run when the prompt contains that text. It scripts steps
// whose prompt the test doesn't write, such as a workflow's own review.
func ruleLines(text string) []string {
	path := os.Getenv("FAKE_RULES")
	if path == "" {
		path = filepath.Join(os.Getenv("HOME"), ".fakeagent-rules")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []string
	match := false
	for _, line := range strings.Split(string(data), "\n") {
		if w, ok := strings.CutPrefix(strings.TrimSpace(line), "when "); ok {
			match = strings.Contains(text, w)
			continue
		}
		if match {
			out = append(out, line)
		}
	}
	return out
}

func prompt(id json.RawMessage, text string) {
	mu.Lock()
	cancel = make(chan struct{})
	c := cancel
	mu.Unlock()
	answered := strings.Contains(text, "## The human's answer") || strings.Contains(text, "## What you waited for")
	askFirst := false
	lines := strings.Split(text, "\n")
	if strings.Contains(text, "without calling set_output") {
		lines = reminded
	} else {
		lines = append(lines, ruleLines(text)...)
	}
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if l, ok := strings.CutPrefix(line, "first: "); ok {
			if answered {
				continue
			}
			line = l
		}
		if l, ok := strings.CutPrefix(line, "then: "); ok {
			if !answered {
				continue
			}
			line = l
		}
		if l, ok := strings.CutPrefix(line, "remind: "); ok {
			reminded = append(reminded, l)
			continue
		}
		cmd, arg, _ := strings.Cut(line, " ")
		switch cmd {
		case "write":
			name, content, _ := strings.Cut(arg, " ")
			_ = os.WriteFile(filepath.Join(cwd, name), []byte(content+"\n"), 0o644)
		case "silent":
			d, _ := time.ParseDuration(arg)
			select {
			case <-c:
				reply(id, map[string]any{"stopReason": "cancelled"})
				return
			case <-time.After(d):
			}
		case "until":
			for {
				if _, err := os.Stat(filepath.Join(cwd, arg)); err == nil {
					break
				}
				select {
				case <-c:
					reply(id, map[string]any{"stopReason": "cancelled"})
					return
				case <-time.After(10 * time.Millisecond):
				}
			}
		case "say":
			say(arg)
		case "system":
			say("system prompt: " + system)
		case "new":
			say("session/new: " + string(newParams))
		case "permission", "permission-mcp":
			b, _ := json.Marshal(map[string]any{"sessionId": "s1",
				"_meta":    map[string]any{"is_mcp_tool_approval": cmd == "permission-mcp"},
				"toolCall": map[string]any{"toolCallId": "t1", "title": arg, "kind": "execute"},
				"options": []any{
					map[string]any{"optionId": "yes", "name": "Allow", "kind": "allow_once"},
					map[string]any{"optionId": "always", "name": "Always", "kind": "allow_always"},
					map[string]any{"optionId": "no", "name": "Reject", "kind": "reject_once"},
				}})
			r := call("session/request_permission", json.RawMessage(b))
			say("permission: " + string(r.Result))
		case "ask-first":
			askFirst = true
		case "list":
			res, err := mcp("tools/list", nil, 2)
			if err != nil {
				say("tool error: " + err.Error())
				continue
			}
			var r struct {
				Tools []struct {
					Name         string          `json:"name"`
					OutputSchema json.RawMessage `json:"outputSchema"`
				} `json:"tools"`
			}
			_ = json.Unmarshal(res, &r)
			var names []string
			for _, t := range r.Tools {
				if len(t.OutputSchema) > 0 {
					t.Name += "(output)"
				}
				names = append(names, t.Name)
			}
			say("tools: " + strings.Join(names, " "))
		case "call":
			tool, args, _ := strings.Cut(arg, " ")
			if askFirst {
				b, _ := json.Marshal(map[string]any{"sessionId": "s1",
					"toolCall": map[string]any{"toolCallId": "t-" + tool, "title": "minimill: " + tool, "kind": "other"},
					"options": []any{
						map[string]any{"optionId": "yes", "name": "Allow", "kind": "allow_once"},
						map[string]any{"optionId": "no", "name": "Reject", "kind": "reject_once"},
					}})
				r := call("session/request_permission", json.RawMessage(b))
				if !bytes.Contains(r.Result, []byte(`"yes"`)) {
					say("tool " + tool + " refused: " + string(r.Result))
					continue
				}
			}
			if !mcpInit {
				_, _ = mcp("initialize", map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "fake"}}, 1)
				_, _ = mcp("notifications/initialized", nil, 0)
				_, _ = mcp("tools/list", nil, 2)
				mcpInit = true
			}
			// The tool use's id under _meta, as Claude Code sends it.
			calls++
			meta := map[string]any{"claudecode/toolUseId": fmt.Sprintf("toolu_%d", calls)}
			res, err := mcp("tools/call", map[string]any{"name": tool, "arguments": json.RawMessage(args), "_meta": meta}, 3)
			if err != nil {
				say("tool error: " + err.Error())
				continue
			}
			var r struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
				IsError    bool            `json:"isError"`
				Structured json.RawMessage `json:"structuredContent"`
			}
			_ = json.Unmarshal(res, &r)
			say(fmt.Sprintf("tool %s (error=%v): %s", tool, r.IsError, r.Content[0].Text))
			if len(r.Structured) > 0 {
				say("structured: " + string(r.Structured))
			}
			if keepAlives > 0 {
				say(fmt.Sprintf("keep-alives: %d", keepAlives))
			}
		case "wait":
			<-c
			reply(id, map[string]any{"stopReason": "cancelled"})
			return
		}
	}
	if os.Getenv("FAKE_META_USAGE") != "" { // as Grok replies, trimmed
		reply(id, map[string]any{"stopReason": "end_turn", "_meta": map[string]any{"totalTokens": 42, "usage": map[string]any{
			"totalTokens": 42, "cachedReadTokens": 2, "modelUsage": map[string]any{"grok-4.3": map[string]any{"totalTokens": 42}},
		}}})
		return
	}
	reply(id, map[string]any{"stopReason": "end_turn", "usage": map[string]any{"totalTokens": 42}})
}

func main() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var m msg
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		if m.Method == "" { // a response to one of our requests
			mu.Lock()
			ch := pending[string(m.ID)]
			mu.Unlock()
			if ch != nil {
				ch <- m
			}
			continue
		}
		switch m.Method {
		case "initialize":
			caps := map[string]any{"mcpCapabilities": map[string]any{"http": true}, "sessionCapabilities": map[string]any{"close": map[string]any{}}}
			if os.Getenv("FAKE_NO_SYSTEM_PROMPT") == "" {
				caps["sessionCapabilities"].(map[string]any)["systemPrompt"] = map[string]any{}
			}
			reply(m.ID, map[string]any{"protocolVersion": 1, "agentCapabilities": caps, "authMethods": []any{}})
		case "session/new":
			if os.Getenv("FAKE_AUTH_REQUIRED") != "" {
				send(msg{ID: m.ID, Error: json.RawMessage(`{"code":-32000,"message":"Authentication required"}`)})
				continue
			}
			var p struct {
				Cwd        string `json:"cwd"`
				MCPServers []struct {
					URL string `json:"url"`
				} `json:"mcpServers"`
				SystemPrompt struct {
					Content []struct {
						Text string `json:"text"`
					} `json:"content"`
				} `json:"systemPrompt"`
			}
			_ = json.Unmarshal(m.Params, &p)
			newParams = m.Params
			cwd = p.Cwd
			if len(p.MCPServers) > 0 {
				mcpURL = p.MCPServers[0].URL
			}
			if len(p.SystemPrompt.Content) > 0 {
				system = p.SystemPrompt.Content[0].Text
			}
			// Models as ACP config options: a plain option and a group.
			reply(m.ID, map[string]any{"sessionId": "s1", "configOptions": []any{
				map[string]any{"id": "fast", "type": "boolean", "currentValue": false},
				map[string]any{"id": "mode", "category": "mode", "type": "select", "currentValue": "default", "options": []any{map[string]any{"value": "default", "name": "Default"}}},
				map[string]any{"id": "model", "name": "Model", "category": "model", "type": "select", "currentValue": "fast-1", "options": []any{
					map[string]any{"value": "fast-1", "name": "Fast 1", "description": "Quick"},
					map[string]any{"group": "older", "name": "Older", "options": []any{map[string]any{"value": "slow-0", "name": "Slow 0"}}},
				}},
			}})
		case "session/set_config_option", "session/set_mode":
			var p struct{ ConfigID, Value, ModeID string }
			_ = json.Unmarshal(m.Params, &p)
			mode := p.ModeID
			if p.ConfigID == "mode" {
				mode = p.Value
			}
			if mode != "" && mode == os.Getenv("FAKE_REJECT_MODE") && mode == os.Getenv("INITIAL_AGENT_MODE") {
				send(msg{ID: m.ID, Error: json.RawMessage(`{"code":-32602,"message":"mode unavailable"}`)})
				continue
			}
			reply(m.ID, map[string]any{})
		case "session/close":
			reply(m.ID, map[string]any{})
		case "session/prompt":
			var p struct {
				Prompt []struct {
					Text string `json:"text"`
				} `json:"prompt"`
			}
			_ = json.Unmarshal(m.Params, &p)
			go prompt(m.ID, p.Prompt[0].Text)
		case "session/cancel":
			mu.Lock()
			if cancel != nil {
				close(cancel)
				cancel = nil
			}
			mu.Unlock()
		default:
			if m.ID != nil {
				send(msg{ID: m.ID, Error: json.RawMessage(`{"code":-32601,"message":"method not found"}`)})
			}
		}
	}
}
