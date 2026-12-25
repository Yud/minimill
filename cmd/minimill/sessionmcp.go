package main

// `minimill mcp --run <id>`: the MCP server an agent session on a run gets
// daemon's API, reading daemon.json at each call so a restarted daemon
// doesn't break the session.

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"

	"github.com/Yud/minimill/internal/lib/transcript"
)

// mcpProtocols are the MCP versions this server speaks, newest first.
var mcpProtocols = []string{"2025-11-25", "2025-06-18", "2025-03-26"}

type sessionMCP struct {
	dir string // ~/.minimill, for daemon.json
	run string
}

// mcpCmd serves `minimill mcp [--dir <minimill-dir>] --run <run-id>`. --dir
// is the daemon's folder (~/.minimill by default), so a session talks to
// the daemon that prepared it.
func mcpCmd(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	dir := fs.String("dir", "", "Minimill's folder, where daemon.json is")
	run := fs.String("run", "", "the run's id")
	if err := fs.Parse(args); err != nil || *run == "" || fs.NArg() > 0 {
		return fmt.Errorf("usage: minimill mcp [--dir <folder>] --run <run-id>")
	}
	if *dir == "" {
		d, err := minimillDir()
		if err != nil {
			return err
		}
		*dir = d
	}
	return (&sessionMCP{dir: *dir, run: *run}).serve(stdin, stdout)
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// serve answers JSON-RPC messages, one per line, until stdin ends.
func (m *sessionMCP) serve(stdin io.Reader, stdout io.Writer) error {
	sc := bufio.NewScanner(stdin)
	sc.Buffer(nil, 16<<20)
	enc := json.NewEncoder(stdout)
	for sc.Scan() {
		if len(strings.TrimSpace(sc.Text())) == 0 {
			continue
		}
		var msg rpcMessage
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": nil, "error": rpcError{-32700, "parse error"}})
			continue
		}
		if len(msg.ID) == 0 || msg.Method == "" {
			continue // a notification, or a response we didn't ask for
		}
		result, rerr := m.handle(msg.Method, msg.Params)
		reply := map[string]any{"jsonrpc": "2.0", "id": msg.ID}
		if rerr != nil {
			reply["error"] = rerr
		} else {
			reply["result"] = result
		}
		if err := enc.Encode(reply); err != nil {
			return err
		}
	}
	return sc.Err()
}

func (m *sessionMCP) handle(method string, params json.RawMessage) (any, *rpcError) {
	switch method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(params, &p)
		v := mcpProtocols[0]
		for _, known := range mcpProtocols {
			if p.ProtocolVersion == known {
				v = known
			}
		}
		return map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "minimill", "version": version},
			"instructions":    "Read-only details of Minimill run " + m.run + ": its steps, agents' transcripts, diffs and event log. Step ids are in the brief.",
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": m.tools()}, nil
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &rpcError{-32602, "bad params: " + err.Error()}
		}
		text, err := m.call(p.Name, p.Arguments)
		if err != nil {
			return map[string]any{"content": []any{map[string]any{"type": "text", "text": err.Error()}}, "isError": true}, nil
		}
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}, nil
	}
	return nil, &rpcError{-32601, "no such method: " + method}
}

func (m *sessionMCP) tools() []any {
	step := map[string]any{"type": "integer", "description": "The step's id, as the brief lists it"}
	ro := map[string]any{"readOnlyHint": true}
	obj := func(props map[string]any, required ...string) map[string]any {
		s := map[string]any{"type": "object", "properties": props}
		if len(required) > 0 {
			s["required"] = required
		}
		return s
	}
	return []any{
		map[string]any{"name": "get_step", "annotations": ro,
			"description": "A step of the run: its status, output, error, and each attempt's status, error, usage and commit.",
			"inputSchema": obj(map[string]any{"step": step}, "step")},
		map[string]any{"name": "get_transcript", "annotations": ro,
			"description": "An agent step's conversation: the prompt it was given, its messages, tool calls and questions. Long: it comes in pages, the first from the end unless you give offset.",
			"inputSchema": obj(map[string]any{
				"step":    step,
				"attempt": map[string]any{"type": "integer", "description": "Which attempt; the last if left out"},
				"offset":  map[string]any{"type": "integer", "description": "Where to start, in characters; the page that ends at the end if left out"},
			}, "step")},
		map[string]any{"name": "get_diff", "annotations": ro,
			"description": "A unified diff: what one step changed, or with no step, the whole run from where its workspace started.",
			"inputSchema": obj(map[string]any{"step": step})},
		map[string]any{"name": "get_events", "annotations": ro,
			"description": "The run's event log, in order: steps starting and ending, attempts, errors, questions and answers.",
			"inputSchema": obj(map[string]any{})},
	}
}

func (m *sessionMCP) call(name string, args map[string]any) (string, error) {
	c, err := newClient(m.dir)
	if err != nil {
		return "", err
	}
	run := "/api/runs/" + url.PathEscape(m.run)
	intArg := func(k string) (int, bool, error) {
		v, ok := args[k]
		if !ok || v == nil {
			return 0, false, nil
		}
		f, ok := v.(float64)
		if !ok || f != float64(int(f)) || f < 0 {
			return 0, false, fmt.Errorf("%s must be a whole number", k)
		}
		return int(f), true, nil
	}
	stepArg := func() (int, error) {
		n, ok, err := intArg("step")
		if err == nil && (!ok || n == 0) {
			err = fmt.Errorf("step is required: a step id from the brief")
		}
		return n, err
	}
	switch name {
	case "get_events":
		return getIndented(c, run+"/events")
	case "get_diff":
		n, ok, err := intArg("step")
		if err != nil {
			return "", err
		}
		path := run + "/diff"
		if ok && n > 0 {
			path = run + "/steps/" + strconv.Itoa(n) + "/diff"
		}
		b, err := c.get(path)
		if err != nil {
			return "", err
		}
		var d struct{ From, To, Patch string }
		if err := json.Unmarshal(b, &d); err != nil {
			return "", err
		}
		to := d.To
		if to == "" {
			to = "the working tree"
		}
		if d.Patch == "" {
			return fmt.Sprintf("No changes from %s to %s.", d.From, to), nil
		}
		return fmt.Sprintf("From %s to %s:\n\n%s", d.From, to, d.Patch), nil
	case "get_step":
		n, err := stepArg()
		if err != nil {
			return "", err
		}
		b, err := c.get(run)
		if err != nil {
			return "", err
		}
		var detail struct {
			Steps []map[string]any `json:"steps"`
		}
		if err := json.Unmarshal(b, &detail); err != nil {
			return "", err
		}
		for _, s := range detail.Steps {
			if id, _ := s["id"].(float64); int(id) == n {
				attempts, err := c.get(run + "/steps/" + strconv.Itoa(n) + "/attempts")
				if err != nil {
					return "", err
				}
				s["attempts_detail"] = json.RawMessage(attempts)
				out, _ := json.MarshalIndent(s, "", "  ")
				return string(out), nil
			}
		}
		return "", fmt.Errorf("run %s has no step %d", m.run, n)
	case "get_transcript":
		n, err := stepArg()
		if err != nil {
			return "", err
		}
		attempt, ok, err := intArg("attempt")
		if err != nil {
			return "", err
		}
		if !ok || attempt == 0 {
			b, err := c.get(run + "/steps/" + strconv.Itoa(n) + "/attempts")
			if err != nil {
				return "", err
			}
			var list []struct{ Attempt int }
			_ = json.Unmarshal(b, &list)
			if len(list) == 0 {
				return "", fmt.Errorf("step %d has no attempts", n)
			}
			attempt = list[len(list)-1].Attempt
		}
		b, err := c.get(fmt.Sprintf("%s/steps/%d/attempts/%d/transcript", run, n, attempt))
		if err != nil {
			return "", err
		}
		text := transcript.Render(b)
		if text == "" {
			return fmt.Sprintf("Step %d attempt %d has no transcript: it isn't an agent step, or it hasn't started.", n, attempt), nil
		}
		offset, given, err := intArg("offset")
		if err != nil {
			return "", err
		}
		return transcript.Page(text, offset, given, attempt), nil
	}
	return "", fmt.Errorf("no such tool: %s", name)
}

func getIndented(c *apiClient, path string) (string, error) {
	b, err := c.get(path)
	if err != nil {
		return "", err
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return "", err
	}
	out, _ := json.MarshalIndent(v, "", "  ")
	return string(out), nil
}
