package main

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Yud/minimill/internal/lib/transcript"
)

// TestSessionMCP talks MCP to `minimill mcp` over pipes, with a fake API
// behind it.
func TestSessionMCP(t *testing.T) {
	transcript := strings.Join([]string{
		`{"session":1,"kind":"prompt","text":"Implement A-1"}`,
		`{"session":1,"kind":"agent_message_chunk","text":"Looking "}`,
		`{"session":1,"kind":"usage_update","data":{}}`,
		`{"session":1,"kind":"agent_message_chunk","text":"at it."}`,
		`{"session":1,"kind":"tool_call","data":{"toolCallId":"t1","title":"make test","status":"pending"}}`,
		`{"session":1,"kind":"tool_call_update","data":{"toolCallId":"t1","status":"failed","content":[{"type":"content","content":{"type":"text","text":"FAIL x"}}]}}`,
		`{"session":2,"kind":"prompt","text":"The answer is yes"}`,
	}, "\n")
	var token string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token = r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/api/runs/R1":
			io.WriteString(w, `{"steps":[{"id":7,"step_id":"implement","status":"failed"}]}`)
		case "/api/runs/R1/steps/7/attempts":
			io.WriteString(w, `[{"attempt":1},{"attempt":2}]`)
		case "/api/runs/R1/steps/7/attempts/2/transcript":
			io.WriteString(w, transcript)
		case "/api/runs/R1/diff":
			io.WriteString(w, `{"from":"abc","patch":"+++ b/a.txt"}`)
		case "/api/runs/R1/events":
			io.WriteString(w, `[{"id":1,"type":"run.started"}]`)
		default:
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"error":"no such step"}`)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	if err := writeInfo(filepath.Join(dir, "daemon.json"), daemonInfo{URL: srv.URL, Token: "tok"}); err != nil {
		t.Fatal(err)
	}

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() {
		_ = (&sessionMCP{dir: dir, run: "R1"}).serve(inR, outW)
		outW.Close()
	}()
	defer inW.Close()
	replies := bufio.NewScanner(outR)
	replies.Buffer(nil, 1<<20)
	id := 0
	call := func(method string, params any) map[string]any {
		t.Helper()
		id++
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		if _, err := inW.Write(append(b, '\n')); err != nil {
			t.Fatal(err)
		}
		if !replies.Scan() {
			t.Fatal("no reply")
		}
		var reply map[string]any
		if err := json.Unmarshal(replies.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		return reply
	}
	tool := func(name string, args map[string]any) (string, bool) {
		t.Helper()
		res := call("tools/call", map[string]any{"name": name, "arguments": args})["result"].(map[string]any)
		text := res["content"].([]any)[0].(map[string]any)["text"].(string)
		return text, res["isError"] == true
	}

	init := call("initialize", map[string]any{"protocolVersion": "2025-06-18"})["result"].(map[string]any)
	if init["protocolVersion"] != "2025-06-18" {
		t.Errorf("initialize: %v", init)
	}
	// A notification gets no reply: the next reply is the next call's.
	if _, err := inW.Write([]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	tools := call("tools/list", nil)["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 4 {
		t.Errorf("tools: %v", tools)
	}

	text, isErr := tool("get_transcript", map[string]any{"step": 7})
	for _, want := range []string{"Attempt 2, characters 0–", "Prompt:\nImplement A-1", "Agent:\nLooking at it.", "Tool call: make test [failed]", "output: FAIL x", "=== session 2", "The answer is yes"} {
		if isErr || !strings.Contains(text, want) {
			t.Errorf("transcript lacks %q:\n%s", want, text)
		}
	}
	if token != "Bearer tok" {
		t.Errorf("token %q", token)
	}
	if text, _ := tool("get_step", map[string]any{"step": 7}); !strings.Contains(text, `"step_id": "implement"`) || !strings.Contains(text, `"attempts_detail"`) {
		t.Errorf("get_step:\n%s", text)
	}
	if text, _ := tool("get_diff", nil); !strings.Contains(text, "From abc to the working tree") {
		t.Errorf("get_diff: %s", text)
	}
	if text, _ := tool("get_events", map[string]any{}); !strings.Contains(text, "run.started") {
		t.Errorf("get_events: %s", text)
	}
	if text, isErr := tool("get_step", map[string]any{"step": 9}); !isErr || !strings.Contains(text, "no step 9") {
		t.Errorf("missing step: %v %s", isErr, text)
	}
	if text, isErr := tool("get_diff", map[string]any{"step": 3}); !isErr || text != "no such step" {
		t.Errorf("API error: %v %s", isErr, text)
	}
	if _, isErr := tool("get_step", map[string]any{}); !isErr {
		t.Error("get_step without a step")
	}
	if r := call("resources/list", nil); r["error"] == nil {
		t.Errorf("unknown method: %v", r)
	}
}

func TestPage(t *testing.T) {
	text := strings.Repeat("a", transcript.PageSize) + strings.Repeat("b", 10)
	if p := transcript.Page(text, 0, false, 1); !strings.Contains(p, "characters 10–40010 of 40010. Earlier: offset 0.") {
		t.Errorf("last page: %s", p[:80])
	}
	if p := transcript.Page(text, 0, true, 1); !strings.Contains(p, "characters 0–40000 of 40010. Later: offset 40000.") {
		t.Errorf("first page: %s", p[:80])
	}
}
