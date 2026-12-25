// Package transcript renders an agent attempt's transcript (its session
// updates, one JSON line each) as readable text, and pages through it.
package transcript

import (
	"encoding/json"
	"fmt"
	"strings"
)

// PageSize is how much of a transcript one page holds.
const PageSize = 40000

// Page returns PageSize characters of text from offset, or the last
// page, saying where it is in the whole.
func Page(text string, offset int, given bool, attempt int) string {
	r := []rune(text)
	if !given {
		offset = max(0, len(r)-PageSize)
	}
	offset = min(offset, len(r))
	end := min(len(r), offset+PageSize)
	head := fmt.Sprintf("Attempt %d, characters %d–%d of %d.", attempt, offset, end, len(r))
	if offset > 0 {
		head += fmt.Sprintf(" Earlier: offset %d.", max(0, offset-PageSize))
	}
	if end < len(r) {
		head += fmt.Sprintf(" Later: offset %d.", end)
	}
	return head + "\n\n" + string(r[offset:end])
}

// Render turns an agent's session updates into readable text,
// as the run page shows them: messages and thoughts joined, tool calls
// with their final status.
func Render(jsonl []byte) string {
	type line struct {
		Session int            `json:"session"`
		Kind    string         `json:"kind"`
		Text    string         `json:"text"`
		Data    map[string]any `json:"data"`
	}
	type tool struct {
		title, status, output string
		input                 any
	}
	var b strings.Builder
	var parts []func()
	tools := map[string]*tool{}
	lastKind, session := "", -1
	var text *strings.Builder
	str := func(v any) string { s, _ := v.(string); return s }
	content := func(v any) string {
		var out []string
		items, _ := v.([]any)
		for _, it := range items {
			m, _ := it.(map[string]any)
			if c, ok := m["content"].(map[string]any); ok {
				out = append(out, str(c["text"]))
			}
		}
		return strings.Join(out, "\n")
	}
	for _, raw := range strings.Split(string(jsonl), "\n") {
		var l line
		if strings.TrimSpace(raw) == "" || json.Unmarshal([]byte(raw), &l) != nil {
			continue
		}
		if l.Session != session {
			if session != -1 {
				s := l.Session
				parts = append(parts, func() { fmt.Fprintf(&b, "\n=== session %d (resumed after a question) ===\n", s) })
			}
			session, lastKind = l.Session, ""
		}
		switch l.Kind {
		case "agent_message_chunk", "agent_thought_chunk":
			if lastKind != l.Kind {
				label := "Agent"
				if l.Kind == "agent_thought_chunk" {
					label = "Agent (thinking)"
				}
				t := &strings.Builder{}
				text = t
				parts = append(parts, func() { fmt.Fprintf(&b, "\n%s:\n%s\n", label, t.String()) })
			}
			text.WriteString(l.Text)
		case "prompt":
			t := l.Text
			parts = append(parts, func() { fmt.Fprintf(&b, "\nPrompt:\n%s\n", t) })
		case "tool_call":
			t := &tool{title: str(l.Data["title"]), status: str(l.Data["status"]), output: content(l.Data["content"]), input: l.Data["rawInput"]}
			tools[str(l.Data["toolCallId"])] = t
			parts = append(parts, func() {
				fmt.Fprintf(&b, "\nTool call: %s [%s]\n", t.title, t.status)
				if t.input != nil {
					in, _ := json.Marshal(t.input)
					fmt.Fprintf(&b, "  input: %s\n", in)
				}
				if t.output != "" {
					fmt.Fprintf(&b, "  output: %s\n", strings.ReplaceAll(t.output, "\n", "\n  "))
				}
			})
		case "tool_call_update":
			if t := tools[str(l.Data["toolCallId"])]; t != nil {
				if s := str(l.Data["status"]); s != "" {
					t.status = s
				}
				if s := str(l.Data["title"]); s != "" {
					t.title = s
				}
				if s := content(l.Data["content"]); s != "" {
					t.output = s
				}
			}
		case "mcp":
			d, _ := json.Marshal(l.Data)
			parts = append(parts, func() { fmt.Fprintf(&b, "\nMinimill tool: %s\n", d) })
		case "permission":
			title, decision := str(l.Data["title"]), str(l.Data["decision"])
			parts = append(parts, func() { fmt.Fprintf(&b, "\nPermission: %s → %s\n", title, decision) })
		default:
			continue
		}
		lastKind = l.Kind
	}
	for _, p := range parts {
		p()
	}
	return strings.TrimLeft(b.String(), "\n")
}
