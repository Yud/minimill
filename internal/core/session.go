package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
	"github.com/Yud/minimill/internal/contracts/workspace"
)

// sessionAgent is the command a session runs: Claude Code, the only
// runtime in v0.1.
const sessionAgent = "claude"

// sessionTools are the MCP tools a session gets, all read-only.
var sessionTools = []string{"get_step", "get_transcript", "get_diff", "get_events"}

// OpenSession implements contracts/core.Core.
func (c *Core) OpenSession(ctx context.Context, run string) (corec.Session, error) {
	if c.o.Sessions == "" || len(c.o.MCPCommand) == 0 {
		return corec.Session{}, errors.New("core: sessions aren't set up (Sessions, MCPCommand)")
	}
	rm := c.o.Store.ReadModel()
	r, err := rm.Run(ctx, store.RunID(run))
	if err != nil {
		return corec.Session{}, err
	}
	rows, err := rm.Steps(ctx, r.ID)
	if err != nil {
		return corec.Session{}, err
	}
	ws, ok, err := workspaceOf(rows)
	if err != nil {
		return corec.Session{}, err
	}
	if !ok {
		return corec.Session{}, fmt.Errorf("%w: run %s never had a workspace: it ended before preparing one", corec.ErrInvalid, run)
	}
	start := ws.Head
	now, recreated, err := c.o.Workspaces.Reopen(ctx, ws)
	if err != nil {
		return corec.Session{}, fmt.Errorf("core: preparing the workspace: %w", err)
	}
	items, err := rm.Inbox(ctx, store.InboxFilter{Run: r.ID, Status: store.InboxOpen})
	if err != nil {
		return corec.Session{}, err
	}
	stat := ""
	if patch, err := c.o.Workspaces.Diff(ctx, now, start, ""); err == nil {
		stat = diffStat(patch)
	} else if !recreated {
		stat = "(couldn't make the diff: " + err.Error() + ")"
	}

	dir := filepath.Join(c.o.Sessions, run)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return corec.Session{}, err
	}
	s := corec.Session{
		Workspace: now.Path, Branch: now.Branch, Recreated: recreated, Active: r.EndedAt.IsZero(),
		Brief: filepath.Join(dir, "brief.md"), MCPConfig: filepath.Join(dir, "mcp.json"), Script: filepath.Join(dir, "session.command"),
	}
	var repo configc.RepoPath
	for _, p := range c.o.Registry.Projects() {
		if p.ID == r.Project && p.Broken == "" {
			repo = p.Path
		}
	}
	tickets := map[store.StepID]bool{}
	for _, st := range rows {
		if c.readsTicket(ctx, repo, st) {
			tickets[st.ID] = true
		}
	}
	brief := writeBrief(r, rows, items, now, s, stat, tickets)
	mcp, _ := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{
		"minimill": map[string]any{"type": "stdio", "command": c.o.MCPCommand[0], "args": append(append([]string{}, c.o.MCPCommand[1:]...), run)},
	}}, "", "  ")
	// The prompt goes first: claude's --mcp-config, --allowedTools and
	// --add-dir each take every argument after them. --add-dir: the brief
	// is outside the workspace.
	args := []string{
		fmt.Sprintf("Read %s first: it says what Minimill run %s did in this workspace. Then tell me in a few lines where things stand, and wait for what I want to do.", s.Brief, run),
		"--mcp-config", s.MCPConfig, "--allowedTools", "mcp__minimill", "--add-dir", dir,
	}
	s.Command = "cd " + shellQuote(s.Workspace) + " && " + sessionAgent + " " + shellJoin(args)
	// The agent runs in your interactive shell, so it finds what your
	// shell's startup puts on PATH; a shell stays open after it.
	script := "#!/bin/sh\n# Minimill: an agent session on run " + run + ".\ncd " + shellQuote(s.Workspace) + " || exit 1\n" +
		`exec "${SHELL:-/bin/zsh}" -lic '` + sessionAgent + ` "$@"; exec "${SHELL:-/bin/zsh}" -l' minimill-session ` + shellJoin(args) + "\n"
	for _, f := range []struct {
		path string
		body string
		mode os.FileMode
	}{{s.Brief, brief, 0o600}, {s.MCPConfig, string(mcp) + "\n", 0o600}, {s.Script, script, 0o700}} {
		if err := os.WriteFile(f.path, []byte(f.body), f.mode); err != nil {
			return corec.Session{}, err
		}
		if err := os.Chmod(f.path, f.mode); err != nil {
			return corec.Session{}, err
		}
	}
	return s, nil
}

// writeBrief says what the run did, short: the agent asks Minimill's
// tools for more.
// tickets are the steps that read a ticket (readsTicket).
func writeBrief(r store.Run, rows []store.Step, items []store.InboxItem, ws workspace.Workspace, s corec.Session, stat string, tickets map[store.StepID]bool) string {
	var b strings.Builder
	p := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }
	p("# Minimill run %s\n\n", r.ID)
	p("Workflow `%s` in project `%s`. Status: **%s**", r.Workflow, r.Project, r.Status)
	if r.Outcome != "" {
		p(", outcome `%s`", r.Outcome)
	}
	p(".\n\n")
	if r.Error != "" {
		p("Final error: %s\n\n", r.Error)
	}
	if s.Active {
		p("The run is still going. Its next step needs the workspace clean: commit or undo any change you make before it goes on.\n\n")
	}
	if len(r.Inputs) > 0 && string(r.Inputs) != "{}" && string(r.Inputs) != "null" {
		p("## Inputs\n\n%s\n", fenced(r.Inputs))
	}

	current := make([]store.Step, 0, len(rows))
	depth := map[store.StepID]int{}
	for _, st := range rows {
		if st.Status == store.StepSuperseded {
			continue
		}
		depth[st.ID] = depth[st.Parent] + 1
		current = append(current, st)
	}
	var pr string
	var ticket []string
	p("## Steps\n\n")
	for _, st := range current {
		out := map[string]any{}
		_ = json.Unmarshal(st.Output, &out)
		p("%s- `%s` (%s, id %d", strings.Repeat("  ", depth[st.ID]-1), st.StepID, st.Kind, st.ID)
		if st.Round > 0 {
			p(", round %d", st.Round)
		}
		p("): %s", st.Status)
		if st.Attempts > 1 {
			p(" after %d attempts", st.Attempts)
		}
		if st.Error != "" {
			p(". Error: %s", oneLine(st.Error, 300))
		}
		if sum, ok := out["summary"].(string); ok && sum != "" {
			if tickets[st.ID] {
				// A ticket: its title and text, as tracker.ticket.get
				// returns them.
				desc, _ := out["description"].(string)
				ticket = append(ticket, "**"+sum+"**\n\n"+clip(desc, 3000))
			} else {
				p(". %s", oneLine(sum, 600))
			}
		}
		for _, k := range sortedKeys(out) {
			if v, ok := out[k].(string); ok && (k == "url" || strings.HasSuffix(k, "_url")) && strings.HasPrefix(v, "https://") {
				p(" [%s](%s)", k, v)
			}
		}
		// What an action made, such as code_host.pr.open's PR: the
		// resource it linked to the run's work item (linkResource).
		if res, ok := out["resource"].(string); ok && isResourceRef(res) {
			if u, ok := out["url"].(string); ok && strings.HasPrefix(u, "https://") {
				pr = u
			}
		}
		p("\n")
	}
	p("\n")
	if len(ticket) > 0 {
		p("## Ticket\n\n%s\n\n", strings.Join(ticket, "\n\n"))
	}
	for _, it := range items {
		var body struct {
			Question string          `json:"question"`
			Choices  json.RawMessage `json:"choices"`
			Handoff  json.RawMessage `json:"handoff"`
		}
		_ = json.Unmarshal(it.Body, &body)
		q := body.Question
		if q == "" {
			q = it.Title
		}
		p("## Waiting for you (step id %d)\n\n%s\n\n", it.Step, q)
		if len(body.Choices) > 0 && string(body.Choices) != "null" {
			p("Choices: %s\n\n", body.Choices)
		}
		if len(body.Handoff) > 0 && string(body.Handoff) != "null" {
			p("The agent's handoff:\n\n%s\n", fenced(body.Handoff))
		}
		p("Answer it in Minimill's GUI, not here.\n\n")
	}
	p("## Workspace\n\n- Folder: `%s`\n- Branch: `%s` (base `%s`)\n", ws.Path, ws.Branch, ws.Base)
	if pr != "" {
		p("- Opened by the run: %s\n", pr)
	}
	if s.Recreated {
		p("- It had been deleted: this is a new clone of the branch the run pushed (or of the base, if it never pushed). Work that wasn't pushed is gone.\n")
	}
	if stat != "" {
		p("\nWhat the run changed (`git diff --stat` from where it started):\n\n```\n%s```\n", stat)
	}
	p("\n## More detail\n\nMinimill's MCP server `minimill` has read-only tools: `%s`. Use the step ids above. Ask for a transcript only when you need it: they're long.\n\nThis session isn't recorded in the run, and Minimill doesn't push what you do here.\n", strings.Join(sessionTools, "`, `"))
	return b.String()
}

// diffStat is `git diff --stat` of a patch, without its graph.
func diffStat(patch string) string {
	type count struct{ add, del int }
	var files []string
	counts := map[string]*count{}
	var cur *count
	for _, line := range strings.Split(patch, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			name := line[strings.LastIndex(line, " b/")+3:]
			files = append(files, name)
			cur = &count{}
			counts[name] = cur
		case cur == nil, strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
		case strings.HasPrefix(line, "+"):
			cur.add++
		case strings.HasPrefix(line, "-"):
			cur.del++
		}
	}
	if len(files) == 0 {
		return "(no changes)\n"
	}
	var b strings.Builder
	add, del := 0, 0
	for _, f := range files {
		c := counts[f]
		add, del = add+c.add, del+c.del
		fmt.Fprintf(&b, " %s | +%d -%d\n", f, c.add, c.del)
	}
	fmt.Fprintf(&b, " %d file(s) changed, %d insertion(s), %d deletion(s)\n", len(files), add, del)
	return b.String()
}

func fenced(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return "```\n" + string(raw) + "\n```\n"
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	return "```json\n" + clip(string(b), 4000) + "\n```\n"
}

func oneLine(s string, n int) string {
	return clip(strings.Join(strings.Fields(s), " "), n)
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// shellQuote quotes s for a POSIX shell.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-./=:@") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func shellJoin(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = shellQuote(a)
	}
	return strings.Join(q, " ")
}

// readsTicket says a step read a ticket: it called tracker.ticket.get,
// or the connector operation that implements it.
func (c *Core) readsTicket(ctx context.Context, repo configc.RepoPath, st store.Step) bool {
	if st.Action == connector.Tracker+".ticket.get" {
		return true
	}
	name, op, ok := strings.Cut(st.ServedBy, ".")
	if !ok || c.o.Connectors == nil {
		return false
	}
	m, err := c.manifestIn(ctx, repo, name)
	if err != nil {
		return false
	}
	own, _ := m.OwnOperation(connector.Tracker, "ticket.get")
	return own != "" && own == op
}
