package chief_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/chief"
)

// call sends a request to the chief's handler and decodes the reply.
func call(t *testing.T, h http.Handler, method, path, body string) (int, chief.Conversation, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var conv chief.Conversation
	_ = json.Unmarshal(w.Body.Bytes(), &conv)
	return w.Code, conv, w.Body.String()
}

func TestHandler(t *testing.T) {
	s := newChief(t, "claude-code")
	h := s.c.Handler()
	const base = "/api/projects/shop/chief"

	code, conv, body := call(t, h, "GET", base, "")
	if code != 200 || conv.Project != shopID || conv.Messages == nil {
		t.Fatalf("empty conversation: %d %s", code, body)
	}
	if code, _, _ := call(t, h, "GET", "/api/projects/nope/chief", ""); code != 404 {
		t.Errorf("unknown project: %d", code)
	}

	code, conv, body = call(t, h, "POST", base+"/messages", `{"text":"say working\nhang","page":{"path":"/runs"}}`)
	if code != 202 || !conv.Busy {
		t.Fatalf("send: %d %s", code, body)
	}
	if code, _, body := call(t, h, "POST", base+"/messages", `{"text":"say again"}`); code != 409 || !strings.Contains(body, "still answering") {
		t.Errorf("send while busy: %d %s", code, body)
	}
	if code, _, _ := call(t, h, "POST", base+"/messages", `{"text":"say x","extra":1}`); code != 400 {
		t.Errorf("unknown field: %d", code)
	}
	if code, _, _ := call(t, h, "DELETE", base, ""); code != 409 {
		t.Errorf("reset while busy: %d", code)
	}
	if code, _, _ := call(t, h, "POST", base+"/cancel", ""); code != 200 {
		t.Errorf("cancel: %d", code)
	}
	conv = s.wait(t)
	if last := conv.Messages[len(conv.Messages)-1]; last.Role != chief.RoleError || last.Text != "Stopped." {
		t.Errorf("after cancel:\n%s", said(conv))
	}

	// Proposals: apply, a stale apply, discard.
	s.send(t, strings.Join([]string{
		`call propose_workflow {"name":"fix","summary":"Lint.","files":[{"path":"workflow.yaml","content":"name: fix\nsteps: []\n"},{"path":"prompt.md","content":"Fix it.\n"}]}`,
		`call propose_agent {"name":"implementer","summary":"Terser.","instructions":"Be terse."}`,
	}, "\n"), chief.Page{})
	_, conv, _ = call(t, h, "GET", base, "")
	var ids []string
	for _, m := range conv.Messages {
		if m.Proposal != nil {
			ids = append(ids, m.ID)
		}
	}
	if len(ids) != 2 {
		t.Fatalf("proposals:\n%s", said(conv))
	}
	if code, conv, body := call(t, h, "POST", base+"/proposals/"+ids[0]+"/apply", ""); code != 200 || proposal(conv, ids[0]).Status != chief.StatusApplied {
		t.Errorf("apply: %d %s", code, body)
	}
	if code, _, _ := call(t, h, "POST", base+"/proposals/"+ids[0]+"/apply", ""); code != 409 {
		t.Errorf("apply twice: %d", code)
	}
	s.api.hash = "v2"
	if code, _, body := call(t, h, "POST", base+"/proposals/"+ids[1]+"/apply", ""); code != 409 || !strings.Contains(body, "changed since") {
		t.Errorf("stale apply: %d %s", code, body)
	}
	if code, conv, _ := call(t, h, "POST", base+"/proposals/"+ids[1]+"/discard", ""); code != 200 || proposal(conv, ids[1]).Status != chief.StatusDiscarded {
		t.Errorf("discard: %d", code)
	}
	if code, _, _ := call(t, h, "POST", base+"/proposals/nope/discard", ""); code != 404 {
		t.Errorf("unknown proposal: %d", code)
	}

	if code, conv, _ := call(t, h, "DELETE", base, ""); code != 200 || len(conv.Messages) != 0 {
		t.Errorf("reset: %d %+v", code, conv)
	}
	if code, _, _ := call(t, h, "GET", base+"/nope", ""); code != 404 {
		t.Errorf("unknown route: %d", code)
	}

	// A workflow's conversation, by topic; undo after apply.
	wf := base + "?topic=workflow:fix"
	if code, conv, _ := call(t, h, "GET", wf, ""); code != 200 || conv.Topic != "workflow:fix" || len(conv.Messages) != 0 {
		t.Errorf("a workflow's conversation: %d %+v", code, conv)
	}
	if code, _, _ := call(t, h, "GET", base+"?topic=bad", ""); code != 400 {
		t.Errorf("a bad topic: %d", code)
	}
	s.api.hash = "v1"
	if code, _, body := call(t, h, "POST", base+"/messages?topic=workflow:fix", `{"text":"call propose_workflow {\"name\":\"fix\",\"summary\":\"Lint.\",\"files\":[{\"path\":\"workflow.yaml\",\"content\":\"name: fix\\n\"}]}"}`); code != 202 {
		t.Fatalf("send: %d %s", code, body)
	}
	var id string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && id == ""; time.Sleep(5 * time.Millisecond) {
		_, conv, _ := call(t, h, "GET", wf, "")
		for _, m := range conv.Messages {
			if m.Proposal != nil && !conv.Busy {
				id = m.ID
			}
		}
	}
	if code, _, _ := call(t, h, "POST", base+"/proposals/"+id+"/undo?topic=workflow:fix", ""); code != 409 {
		t.Errorf("undo before apply: %d", code)
	}
	if code, conv, body := call(t, h, "POST", base+"/proposals/"+id+"/apply?topic=workflow:fix", ""); code != 200 || proposal(conv, id).Status != chief.StatusApplied {
		t.Fatalf("apply: %d %s", code, body)
	}
	if code, conv, body := call(t, h, "POST", base+"/proposals/"+id+"/undo?topic=workflow:fix", ""); code != 200 || proposal(conv, id).Status != chief.StatusUndone {
		t.Errorf("undo: %d %s", code, body)
	}
}

// TestProposalDiffs: a proposal carries a diff from what's there now.
func TestProposalDiffs(t *testing.T) {
	s := newChief(t, "claude-code")
	conv := s.send(t, strings.Join([]string{
		`call propose_workflow {"name":"fix","summary":"Lint.","files":[{"path":"workflow.yaml","content":"name: fix\nsteps: []\n"},{"path":"prompt.md","content":"Fix it."}]}`,
		`call propose_workflow {"name":"new-one","summary":"New.","files":[{"path":"workflow.yaml","content":"name: new-one\n"}]}`,
		`call propose_agent {"name":"implementer","summary":"Terser.","instructions":"Be terse.","model":"opus"}`,
		`call propose_settings {"summary":"Codex.","settings":{"runtime":"codex"}}`,
	}, "\n"), chief.Page{})
	var diffs []string
	for _, m := range conv.Messages {
		if m.Proposal != nil {
			diffs = append(diffs, m.Proposal.Diff)
		}
	}
	if len(diffs) != 4 {
		t.Fatalf("proposals:\n%s", said(conv))
	}
	for i, want := range [][]string{
		{"diff --git a/fix/workflow.yaml b/fix/workflow.yaml\n--- a/fix/workflow.yaml\n+++ b/fix/workflow.yaml", "+steps: []", "--- /dev/null\n+++ b/fix/prompt.md", "+Fix it.\n"},
		{"--- /dev/null\n+++ b/new-one/workflow.yaml", "+name: new-one"},
		{"implementer.md", "+model: opus", "+Be terse."},
		{"shop.yaml", "+runtime: codex"},
	} {
		for _, w := range want {
			if !strings.Contains(diffs[i], w) {
				t.Errorf("diff %d lacks %q:\n%s", i, w, diffs[i])
			}
		}
	}
	// Proposing what's already there shows nothing.
	conv = s.send(t, `call propose_workflow {"name":"fix","summary":"Same.","files":[{"path":"workflow.yaml","content":"name: fix\nsteps:\n  - { id: loop, uses: loop }\n"}]}`, chief.Page{})
	if text := said(conv); !strings.Contains(text, "[propose_workflow error] Not proposed: it's the same") {
		t.Errorf("same as now:\n%s", text)
	}
	if n := len(conv.Messages); conv.Messages[n-1].Proposal != nil || conv.Messages[n-2].Proposal != nil {
		t.Errorf("a proposal that changes nothing was shown:\n%s", said(conv))
	}
	// workflow.yaml comes first.
	if strings.Index(diffs[0], "workflow.yaml") > strings.Index(diffs[0], "prompt.md") {
		t.Errorf("order:\n%s", diffs[0])
	}
}
