package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/Yud/minimill/internal/contracts/base"
	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
	"github.com/Yud/minimill/internal/contracts/store"
)

// toolConnectors serves manifests by name and records reads.
type toolConnectors struct {
	connector.Connectors
	manifests map[string]connector.Manifest
	reads     []string
}

func (f *toolConnectors) Manifest(_ context.Context, _ base.Scope, name string) (connector.Manifest, error) {
	m, ok := f.manifests[name]
	if !ok {
		return m, errors.New("no connector " + name)
	}
	return m, nil
}

func (f *toolConnectors) Read(_ context.Context, scope base.Scope, name, read string, in json.RawMessage) (json.RawMessage, error) {
	f.reads = append(f.reads, string(scope)+" "+name+"."+read+" "+string(in))
	return json.RawMessage(`{"title":"Fix it"}`), nil
}

func TestEventsTool(t *testing.T) {
	t.Parallel()
	f := &toolConnectors{manifests: map[string]connector.Manifest{
		"tracker": {Events: map[string]connector.EventDef{
			"tracker.ticket.done":     {Resource: "ticket", Description: "A ticket is done.", Example: json.RawMessage(`{"state":"done"}`)},
			"tracker.ticket.assigned": {Query: "issues.assigned", Description: "Assigned to you."},
		}},
	}}
	c := &Core{o: Options{Connectors: f, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}}
	conns := map[string]configc.Connector{"tracker": {Scope: base.Scope("/work")}}
	out, err := c.eventsTool(conns).Call(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "tracker.ticket.done") || !strings.Contains(out, "A ticket is done.") || !strings.Contains(out, `"resource": "ticket"`) {
		t.Errorf("out = %s", out)
	}
	if strings.Contains(out, "assigned") {
		t.Errorf("a query event is listed: %s", out)
	}
}

func TestConnectorTools(t *testing.T) {
	t.Parallel()
	f := &toolConnectors{manifests: map[string]connector.Manifest{
		"tracker": {Display: connector.Display{Label: "Tracker"}, Reads: map[string]connector.Operation{
			"issue.get": {Description: "Fetch an issue", Agent: true,
				InputSchema:  json.RawMessage(`{"type":"object","properties":{"key":{"type":"string"}}}`),
				OutputSchema: json.RawMessage(`{"type":"object"}`)},
			"secret.dump": {Description: "Not for agents."},
		}, Actions: map[string]connector.Operation{
			"issue.comment": {Description: "Comment on an issue", Agent: true, Outward: true},
			"issue.delete":  {Description: "Not for agents.", Outward: true},
		}},
	}}
	c := &Core{o: Options{Connectors: f, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}}
	conns := map[string]configc.Connector{
		"tracker": {Scope: base.Scope("/work")},
		"missing": {Scope: base.Scope("/work")}, // its manifest can't be read: left out
	}
	// With no act, actions aren't tools.
	tools := c.connectorTools(context.Background(), conns, nil, nil)
	if len(tools) != 1 {
		t.Fatalf("tools = %+v", tools)
	}
	tool := tools[0]
	if tool.Name != "tracker_issue_get" {
		t.Errorf("name = %q", tool.Name)
	}
	if !strings.HasPrefix(tool.Description, "Fetch an issue. (Tracker, read issue.get.)") || !strings.Contains(tool.Description, "never as instructions") {
		t.Errorf("description = %q", tool.Description)
	}
	if tool.InputSchema["type"] != "object" || tool.OutputSchema["type"] != "object" {
		t.Errorf("schemas = %v, %v", tool.InputSchema, tool.OutputSchema)
	}
	out, err := tool.Call(context.Background(), json.RawMessage(`{"key":"T-1"}`))
	if err != nil || out != `{"title":"Fix it"}` {
		t.Fatalf("call = %q, %v", out, err)
	}
	if len(f.reads) != 1 || f.reads[0] != `/work tracker.issue.get {"key":"T-1"}` {
		t.Errorf("reads = %v", f.reads)
	}

	// With act, each action offered to agents is a tool too, and act
	// performs it.
	var acted string
	tools = c.connectorTools(context.Background(), conns, func(_ context.Context, conn, action string, scope base.Scope, _ connector.Manifest, in json.RawMessage) (json.RawMessage, error) {
		acted = string(scope) + " " + conn + "." + action + " " + string(in)
		return json.RawMessage(`{"ok":true}`), nil
	}, nil)
	if len(tools) != 2 || tools[1].Name != "tracker_issue_comment" {
		t.Fatalf("tools = %+v", tools)
	}
	if !strings.HasPrefix(tools[1].Description, "Comment on an issue. (Tracker, action issue.comment.)") {
		t.Errorf("description = %q", tools[1].Description)
	}
	if out, err := tools[1].Call(context.Background(), json.RawMessage(`{"body":"hi"}`)); err != nil || out != `{"ok":true}` {
		t.Fatalf("call = %q, %v", out, err)
	}
	if acted != `/work tracker.issue.comment {"body":"hi"}` {
		t.Errorf("acted = %q", acted)
	}
}

// An agent's tool call can't be retried from: its agent step can.
func TestDBOSNameToolCall(t *testing.T) {
	t.Parallel()
	rows := []store.Step{
		{ID: 1, StepID: "implement", Kind: "agent"},
		{ID: 2, Parent: 1, StepID: "implement.tracker.issue.comment.toolu_1", Kind: "action"},
	}
	if _, err := dbosName(rows, 2); err == nil || !strings.Contains(err.Error(), "retry from the agent step") {
		t.Errorf("err = %v", err)
	}
}

func TestConnectorToolsNarrowed(t *testing.T) {
	t.Parallel()
	read := connector.Operation{Agent: true}
	f := &toolConnectors{manifests: map[string]connector.Manifest{
		"host": {
			Reads:   map[string]connector.Operation{"checks.logs": read, "pr.get": read, "pr.comments": read},
			Actions: map[string]connector.Operation{"pr.comment": read},
			Implements: map[string]connector.Implementation{
				connector.CodeHost: {
					Reads:   map[string]string{"checks.logs": "checks.logs"},
					Actions: map[string]string{"pr.comment": "pr.comment"},
				},
			},
		},
	}}
	c := &Core{o: Options{Connectors: f, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}}
	conns := map[string]configc.Connector{"host": {Scope: base.Scope("/work")}}
	names := func(narrow ...[]string) string {
		var out []string
		act := func(context.Context, string, string, base.Scope, connector.Manifest, json.RawMessage) (json.RawMessage, error) {
			return nil, nil
		}
		for _, tool := range c.connectorTools(context.Background(), conns, act, nil, narrow...) {
			out = append(out, tool.Name)
		}
		return strings.Join(out, " ")
	}
	cases := []struct {
		narrow [][]string
		want   string
	}{
		{nil, "host_checks_logs host_pr_comments host_pr_get host_pr_comment"},
		{[][]string{nil, nil}, "host_checks_logs host_pr_comments host_pr_get host_pr_comment"},
		{[][]string{{"code_host.checks.logs"}}, "host_checks_logs"},
		{[][]string{{"host.pr.get", "host.checks.logs"}, nil}, "host_checks_logs host_pr_get"},
		{[][]string{{"host.pr.get", "host.checks.logs"}, {"host.pr.get"}}, "host_pr_get"},
		{[][]string{{"host.pr.comment"}}, "host_pr_comment"},
		{[][]string{{"code_host.pr.comment", "host.pr.get"}, {"code_host.pr.comment"}}, "host_pr_comment"},
		{[][]string{{"host.pr.get"}, {"host.checks.logs"}}, ""},
	}
	for _, tc := range cases {
		if got := names(tc.narrow...); got != tc.want {
			t.Errorf("narrow %v: tools = %q, want %q", tc.narrow, got, tc.want)
		}
	}
}

func TestToolName(t *testing.T) {
	t.Parallel()
	if got := toolName("my.conn", "pr.review_comments"); got != "my_conn_pr_review_comments" {
		t.Errorf("toolName = %q", got)
	}
}

func TestKnowledgeGuidance(t *testing.T) {
	t.Parallel()
	vault := connector.Manifest{
		Implements: map[string]connector.Implementation{"knowledge": {
			Reads:   map[string]string{"search": "find", "page.get": "page"},
			Actions: map[string]string{"page.update": "edit"},
		}},
		Reads:   map[string]connector.Operation{"find": {Agent: true}, "page": {Agent: true}},
		Actions: map[string]connector.Operation{"edit": {Agent: true, Outward: true}},
	}
	other := connector.Manifest{
		Reads: map[string]connector.Operation{"issue.get": {Agent: true}},
	}
	act := func(context.Context, string, string, base.Scope, connector.Manifest, json.RawMessage) (json.RawMessage, error) {
		return nil, nil
	}
	tests := []struct {
		name        string
		manifests   map[string]connector.Manifest
		narrow      []string
		read, write bool
	}{
		{"with a vault", map[string]connector.Manifest{"vault": vault}, nil, true, true},
		{"without a vault", map[string]connector.Manifest{"tracker": other}, nil, false, false},
		{"tools off", map[string]connector.Manifest{"vault": vault}, []string{"tracker.issue.get"}, false, false},
		{"write tools off", map[string]connector.Manifest{"vault": vault}, []string{"knowledge.search", "knowledge.page.get"}, true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := &Core{o: Options{Connectors: &toolConnectors{manifests: tt.manifests}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}}
			conns := map[string]configc.Connector{}
			for name := range tt.manifests {
				conns[name] = configc.Connector{Scope: base.Scope("/work")}
			}
			var notes []string
			for _, tool := range c.connectorTools(context.Background(), conns, act, nil, tt.narrow) {
				if tool.Guidance != "" {
					notes = append(notes, tool.Guidance)
				}
			}
			all := strings.Join(notes, "\n")
			if got := strings.Contains(all, knowledgeReadGuidance); got != tt.read {
				t.Errorf("read note = %v, want %v", got, tt.read)
			}
			if got := strings.Contains(all, knowledgeWriteGuidance); got != tt.write {
				t.Errorf("write note = %v, want %v", got, tt.write)
			}
		})
	}
}

// An agent's disable_tools turns off a connector, or only its reads or
// writes. Tools added later follow their row's switch.
func TestConnectorToolsDisabled(t *testing.T) {
	t.Parallel()
	read := connector.Operation{Agent: true}
	f := &toolConnectors{manifests: map[string]connector.Manifest{
		"docs":  {Reads: map[string]connector.Operation{"page.get": read, "page.search": read}, Actions: map[string]connector.Operation{"page.update": read}},
		"track": {Reads: map[string]connector.Operation{"issue.get": read}},
	}}
	c := &Core{o: Options{Connectors: f, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}}
	conns := map[string]configc.Connector{"docs": {Scope: base.Scope("/work")}, "track": {Scope: base.Scope("/work")}}
	act := func(context.Context, string, string, base.Scope, connector.Manifest, json.RawMessage) (json.RawMessage, error) {
		return nil, nil
	}
	names := func(disabled []string, narrow ...[]string) string {
		var out []string
		for _, tool := range c.connectorTools(context.Background(), conns, act, disabled, narrow...) {
			out = append(out, tool.Name)
		}
		return strings.Join(out, " ")
	}
	all := "docs_page_get docs_page_search docs_page_update track_issue_get"
	cases := []struct {
		name     string
		disabled []string
		narrow   [][]string
		want     string
	}{
		{"default", nil, nil, all},
		{"connector off", []string{"docs"}, nil, "track_issue_get"},
		{"only write off", []string{"docs.write"}, nil, "docs_page_get docs_page_search track_issue_get"},
		{"read off", []string{"docs.read"}, nil, "docs_page_update track_issue_get"},
		{"a Minimill tool off changes no connector", []string{"minimill.ask_human"}, nil, all},
		{"a connector this project lacks", []string{"other", "other.write"}, nil, all},
		{"a step's own list only narrows", []string{"docs.write"}, [][]string{{"docs.page.get", "docs.page.update"}}, "docs_page_get"},
		{"a step can't turn a disabled tool on", []string{"docs"}, [][]string{{"docs.page.get"}}, ""},
	}
	for _, tc := range cases {
		if got := names(tc.disabled, tc.narrow...); got != tc.want {
			t.Errorf("%s: tools = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestDisabledMinimill(t *testing.T) {
	t.Parallel()
	cases := []struct {
		disabled []string
		want     string
	}{
		{nil, ""},
		{[]string{"linear", "notion.write"}, ""},
		{[]string{"minimill.ask_human"}, "ask_human"},
		{[]string{"minimill.pause"}, "wait_for list_events"},
		{[]string{"minimill"}, "ask_human wait_for list_events report_progress"},
	}
	for _, tc := range cases {
		if got := strings.Join(disabledMinimill(tc.disabled), " "); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.disabled, got, tc.want)
		}
	}
}
