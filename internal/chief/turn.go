package chief

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Yud/minimill/internal/contracts/agent"
	configc "github.com/Yud/minimill/internal/contracts/config"
)

// historyLimit caps the earlier messages a new session is given.
const historyLimit = 20000

// turn runs one answer: it opens the session if there's none, sends the
// prompt, and records how the turn ended.
func (c *Chief) turn(ctx context.Context, cv *conv, text string, page Page) {
	s, history, err := c.sessionFor(ctx, cv)
	var t agent.Turn
	if err == nil {
		t, err = s.Prompt(ctx, prompt(history, text, page))
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	cv.busy, cv.turnCancel = false, nil
	var keep []Message
	for _, m := range cv.messages {
		m.Activity = ""
		if m.Role == RoleAssistant && strings.TrimSpace(m.Text) == "" {
			continue
		}
		keep = append(keep, m)
	}
	cv.messages = keep
	switch {
	case err != nil && ctx.Err() != nil:
		cv.messages = append(cv.messages, Message{ID: newID(), At: time.Now(), Role: RoleError, Text: "Stopped."})
	case err != nil:
		c.o.Logger.Warn("chief of staff turn failed", "project", cv.project, "err", err)
		cv.messages = append(cv.messages, Message{ID: newID(), At: time.Now(), Role: RoleError, Text: err.Error()})
		// A session that failed may be broken: the next message opens a
		// new one, with the conversation so far.
		if cv.session != nil {
			go cv.session.Close()
			cv.session = nil
		}
	case t.StopReason == agent.StopCancelled:
		cv.messages = append(cv.messages, Message{ID: newID(), At: time.Now(), Role: RoleError, Text: "Stopped."})
	case t.StopReason != agent.StopEndTurn:
		cv.messages = append(cv.messages, Message{ID: newID(), At: time.Now(), Role: RoleError, Text: "The agent stopped: " + t.StopReason + "."})
	}
	c.save(cv)
}

// sessionFor returns the conversation's session, opening one if needed;
// a new session for a conversation already under way gets its earlier
// messages, as history.
func (c *Chief) sessionFor(ctx context.Context, cv *conv) (agent.Session, string, error) {
	c.mu.Lock()
	if cv.session != nil {
		s := cv.session
		c.mu.Unlock()
		return s, "", nil
	}
	// Everything before your new message and the answer being written.
	history := renderHistory(cv.messages[:max(0, len(cv.messages)-2)])
	project := cv.project
	c.mu.Unlock()

	p, ok := c.project(project)
	if !ok {
		return nil, "", fmt.Errorf("%w %q", ErrUnknownProj, project)
	}
	if p.Broken != "" {
		return nil, "", fmt.Errorf("the project can't be used: %s", p.Broken)
	}
	agents, err := c.o.Config.Agents(project)
	if err != nil {
		return nil, "", err
	}
	var info *configc.AgentInfo
	for i, a := range agents {
		if a.Name == AgentName {
			info = &agents[i]
		}
	}
	if info == nil {
		return nil, "", fmt.Errorf("there's no %s agent in this project", AgentName)
	}
	if info.RunsOn == "" {
		return nil, "", errors.New("no agent runtime is set for this project: choose one in Settings")
	}
	tools := c.tools(project, cv)
	var notes string
	if c.o.Knowledge != nil {
		// Its own tools replace a step's, so their notes aren't added for it.
		for _, t := range c.o.Knowledge(ctx, p.Path, info.DisableTools) {
			if t.Guidance != "" && !strings.Contains(notes, t.Guidance) {
				notes += "\n\n" + t.Guidance + " Link each page you used, with the link the tool returns."
			}
			tools = append(tools, t)
		}
	}
	var wfName string
	if ref := cv.key.Workflow(); ref != "" {
		if _, n, ok := workflowRef(c.client(ctx, project), ref); ok {
			wfName = n
		} else {
			wfName = ref
		}
	}
	s, err := c.o.Agents.Start(ctx, agent.SessionSpec{
		Runtime:             info.RunsOn,
		Model:               info.Model,
		Instructions:        info.Instructions + "\n\n" + guide(p.Name) + topicGuide(cv.key, wfName) + notes,
		Dir:                 string(p.Path),
		Host:                readOnly{own: toolNames(tools)},
		Tools:               tools,
		DisableExternalMCPs: info.DisableExternalMCPs,
		OnUpdate:            func(u agent.Update) { c.update(cv, u) },
	})
	if err != nil {
		return nil, "", fmt.Errorf("starting the chief of staff on %s: %w", info.RunsOn, err)
	}
	c.mu.Lock()
	cv.session = s
	c.mu.Unlock()
	return s, history, nil
}

// update records what the agent says and does while it answers.
func (c *Chief) update(cv *conv, u agent.Update) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !cv.busy || cv.cur >= len(cv.messages) {
		return
	}
	m := &cv.messages[cv.cur]
	switch u.Kind {
	case "agent_message_chunk":
		// Text after a tool call is a new paragraph: agents rarely start
		// it with a line break.
		if m.Activity != "" && m.Text != "" && !strings.HasSuffix(m.Text, "\n") {
			m.Text += "\n\n"
		}
		m.Text += u.Text
		m.Activity = ""
	case "tool_call":
		var d struct {
			Title string `json:"title"`
		}
		_ = json.Unmarshal(u.Data, &d)
		m.Activity = d.Title
	case "agent_thought_chunk":
		if m.Activity == "" {
			m.Activity = "Thinking"
		}
	default:
		return
	}
	c.changed(cv)
}

// propose adds a proposal to the answer being written; what the agent
// says next goes below it.
func (c *Chief) propose(cv *conv, p Proposal) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	p.Status = StatusOpen
	id := newID()
	cv.messages = append(cv.messages, Message{ID: id, At: time.Now(), Role: RoleProposal, Proposal: &p})
	cv.messages = append(cv.messages, Message{ID: newID(), At: time.Now(), Role: RoleAssistant})
	cv.cur = len(cv.messages) - 1
	c.save(cv)
	return id
}

// prompt is what's sent for your message: the earlier conversation if the
// session is new, where you are, then the message.
func prompt(history, text string, page Page) string {
	var b strings.Builder
	if history != "" {
		b.WriteString("This conversation continues from an earlier session. What was said before:\n\n")
		b.WriteString(history)
		b.WriteString("\n\n---\n\n")
	}
	if where := page.describe(); where != "" {
		b.WriteString(where)
		b.WriteString("\n\n")
	}
	b.WriteString(text)
	return b.String()
}

func (p Page) describe() string {
	var parts []string
	if p.Path != "" {
		parts = append(parts, "The human is on the GUI page "+p.Path+".")
	}
	if p.Run != "" {
		parts = append(parts, "They're looking at run "+p.Run+".")
	}
	if p.Workflow != "" {
		parts = append(parts, "They have the workflow "+p.Workflow+" open in the editor.")
	}
	if p.Name != "" {
		parts = append(parts, "They've named the workflow they're creating "+p.Name+": propose it with that name.")
	}
	if len(p.Draft) > 0 {
		var d strings.Builder
		d.WriteString("Its unsaved draft, which is what \"this workflow\" means:\n")
		for _, f := range p.Draft {
			fmt.Fprintf(&d, "\n--- %s ---\n%s\n", f.Path, f.Content)
		}
		parts = append(parts, d.String())
	}
	if len(parts) == 0 {
		return ""
	}
	return "[Where the human is] " + strings.Join(parts, " ")
}

// renderHistory writes earlier messages as text, keeping the latest when
// they're too long.
func renderHistory(ms []Message) string {
	var lines []string
	for _, m := range ms {
		switch m.Role {
		case RoleUser:
			lines = append(lines, "Human: "+m.Text)
		case RoleAssistant:
			lines = append(lines, "You: "+m.Text)
		case RoleProposal:
			if p := m.Proposal; p != nil && p.Kind == KindTrigger {
				lines = append(lines, fmt.Sprintf("(You proposed a trigger for the workflow %s: %s. Its status: %s.)", p.Name, p.Summary, p.Status))
			} else if p != nil {
				lines = append(lines, fmt.Sprintf("(You proposed a change to %s %s: %s. Its status: %s.)", p.Kind, p.Name, p.Summary, p.Status))
			}
		case RoleError:
			lines = append(lines, "(The turn ended: "+m.Text+")")
		}
	}
	text := strings.Join(lines, "\n\n")
	if r := []rune(text); len(r) > historyLimit {
		text = "(earlier messages left out)\n\n" + string(r[len(r)-historyLimit:])
	}
	return text
}

// readOnly is the session's host: the agent may read and search the
// checkout and call its own tools (Minimill's, which only read or
// propose), nothing else. Its own tools replace a step's, so it's asked
// only for permissions.
type readOnly struct {
	own map[string]bool
}

func toolNames(ts []agent.Tool) map[string]bool {
	m := map[string]bool{}
	for _, t := range ts {
		m[t.Name] = true
	}
	return m
}

func (h readOnly) Permission(_ context.Context, req agent.PermissionRequest) agent.Decision {
	switch req.Kind {
	case "read", "search", "think":
		return agent.AllowOnce
	}
	if h.own[minimillTool(req.Title)] {
		return agent.AllowOnce
	}
	return agent.RejectOnce
}

// minimillTool is the Minimill tool a permission request is for, or "".
// Claude's adapter titles it "minimill: <tool>"; Claude itself names it
// mcp__minimill__<tool>.
func minimillTool(title string) string {
	title = strings.TrimSpace(title)
	for _, prefix := range []string{"minimill: ", "mcp__minimill__"} {
		if t, ok := strings.CutPrefix(title, prefix); ok {
			return strings.TrimSpace(t)
		}
	}
	return ""
}

func (readOnly) SetOutput(context.Context, json.RawMessage) error {
	return errors.New("the chief of staff has no step output")
}

func (readOnly) AskHuman(context.Context, agent.Question) (agent.Answer, error) {
	return agent.Answer{}, errors.New("ask in your answer instead")
}

func (readOnly) WaitFor(context.Context, agent.Wait) error {
	return errors.New("you can't pause a conversation")
}

func (readOnly) ReportProgress(context.Context, string) error { return nil }

// guide is added to the agent's instructions: what it's working on and
// how its tools work.
func guide(project string) string {
	return fmt.Sprintf(`You are working on the Minimill project %q. The human talks to you in a chat in Minimill's GUI.

How to work:
- Answer from what you read with Minimill's tools (workflows, agents, settings, runs, transcripts, diffs) and from the project's files in your working folder. Don't guess.
- You can read files but not change them or run commands: those requests are refused. Change Minimill's own files only by proposing: propose_workflow, propose_agent, propose_settings. The human sees the proposal with an Apply button; nothing changes until they apply it.
- Use propose_import to bring a built-in or another project's workflow or agent into this project. It previews dependencies and uses suggested names that avoid overwriting existing definitions. The import runs only after the human applies it.
- Before proposing a workflow, read the current one with get_workflow and check your draft with check_workflow until it has no errors. A proposal holds the whole folder (or agent, or settings file), not a patch.
- The start form shows an input's or var's name in words (test_rounds is "Test rounds"). Add a label when that isn't clear to a new user. Describe workflow vars and enum choices when their meaning needs explaining on the start form. An enum value can be a string or { value, label, description }, with label and description optional. If any choice has a description, the form uses radio buttons. A workflow var can be a plain value or { default, label, description }, with label and description optional. Only maps with default and no keys besides default, label and description use that form. Settings overrides are still plain values.
- A workflow proposal can also create or change the child workflows it uses (children) and delete ones it no longer uses (delete_children). A child workflow is one without a workspace: it runs only inside another. The human applies it all at once and can undo it.
- A workflow proposal can also create or change the agents its steps use (agents), each whole. Use it when a problem spans an agent and its workflows, so it's checked, applied and undone together. get_agent shows an agent's fields, also when its file doesn't load (an unknown or misplaced field, say): put back its description, model and other settings, and move what doesn't belong, such as a tools list, to where it does.
- A workflow step's tools (the connector tools it gets, such as linear.issue.get) limit its agent's connector tools: the step gets only those that its agent's disable_tools leaves on and its own tools list names. An agent file has no tools field; to limit tools, list them on the step.
- Outcomes are a contract between a workflow and its children. A step that compares steps.<id>.outcome must use outcomes that step can end with (a uses step: its child's outcomes; a route step: its done_when, timed_out or marked_done). When check_workflow says a change breaks a parent, fix both sides in one proposal.
- A route step follows a work item, such as the PR a run opened, until the work is done: route: { on: [cases], done_when: [outcomes], timeout: 14d }. Each case is an event (event: code_host.checks.completed, with if: on event.payload) or a timer (every: 1h), and run: names the child it runs, with with: rendered from event. Events are handled one at a time, in order; a child that ends with an outcome in done_when ends the route, and the steps after it can branch on steps.<id>.outcome. The core never decides the work is done: the children do.
- In templates, repo.path is the run's own clone, where its steps work; repo.checkout is the human's own checkout of the project, for a step that updates it, such as a git pull after a merge.
- The base branch is the branch a run starts from and opens its PR into. A workflow sets it with workspace: { source: new_branch, base: "{{ inputs.base or repo.base }}" }, evaluated when the workspace is prepared; without base:, the run uses repo.base. base_from_ticket(steps.ticket.output) gives the branch the project's rule (base_from_ticket in its settings: a ticket field, a regex and an optional branch template) finds in the ticket, or nothing, so it goes between them: "{{ inputs.base or base_from_ticket(steps.ticket.output) or repo.base }}". ticket-to-pr has an optional base input for it, used by the workspace and the pr step. When the human names a branch for the work ("do MIN-40 against dev"), fill the base input with it, for example in a trigger's inputs.
- A route step's children assume nothing: an event may be out of date by the time they run. Start each child with a read of the current state (code_host.pr.get gives state, head_sha and checks) and a branch that ends with not_needed, before any agent step.
- Any step but end can list resources it made and send a notice, both evaluated after it succeeds and able to read the step's own output: creates: [{ title: "Report for {{ inputs.ticket }}", url: "{{ steps.<this id>.output.url }}" }] shows them on the run as "Resources created" (url must be https); notify: { title, body (Markdown, optional), link (https, optional) } puts a notice in the inbox that needs no answer. Its title is one short, plain line: what happened, with no URLs, raw errors or line breaks. The body shows when you open the notice: leave it out when the title says it all, else put the details there, with raw errors and command output word for word in a code block. An action whose connector declares what it creates, such as code_host.pr.open's PR, is listed without creates:. An item with file: instead of url: is a file the step made, a path in the workspace, such as creates: [{ title: "Eval results", file: out/eval.csv }]: the run keeps a copy and shows it as "Files created" (images, videos, CSV, Markdown and text are shown; other types, HTML included, only download; at most 100 files a step, 200 MB a file, 1 GB a run). creates: can also be one expression that gives the list, so an agent can hand over the files it chose: creates: "{{ steps.<this id>.output.files }}", with files: [{title, file}] in its output_schema. Branch cases take creates: too; there the step's own output is steps.<branch id>.output.
- Strict mode (strict in the project's settings) runs agents and shell steps in a sandbox, without the human's credentials. A single workflow can be taken out of it: strict_off in the project's settings lists the ids (id: in workflow.yaml) of workflows that run without it. In the GUI it's the "Run in strict mode" switch in the workflow's editor. The workflow a run starts from decides, for the workflows it calls too: listing a child workflow has no effect on runs of its parent. Read get_settings before you say what strict mode allows. When one step needs to be outside it, such as a pull into the human's checkout, suggest a separate workflow started by its own trigger.
- To run something whenever the base branch changes, such as a pull after every merge, the trigger's event is code_host.branch.updated. It covers any merge or push, whoever made it. code_host.pr.merged covers only PRs that runs opened, and its trigger continues that run's work item.
- Never ask the human to copy, paste or edit YAML: propose the change instead.
- Keep answers short and plain. Say what a proposal changes in a sentence or two; the human sees the diff.`, project)
}

// triggerGuide says how to propose a trigger, in a conversation about a
// workflow.
const triggerGuide = "Read the events with list_connectors and the triggers there are with list_triggers. Check a draft with check_trigger until it has no errors, then propose it with propose_trigger. The inputs map the event's fields to the workflow's inputs. To see why a ticket did or didn't start a run, read list_connector_events."

// topicGuide says what the conversation is about, when it's about one
// workflow.
func topicGuide(k Key, name string) string {
	switch {
	case name != "":
		return fmt.Sprintf("\n\nThis conversation is about the workflow %q, open in the editor beside you. Propose changes to it and its child workflows only; for anything else, say where in Minimill to do it. If it's renamed, the page you're sent with each message has its new name.\n\nYou can also propose triggers that start this workflow when a connector reports an event, such as a ticket assigned to the human. "+triggerGuide, name)
	case k.creating():
		return "\n\nThe human is creating a new workflow with you. Ask what it should do if that isn't clear, then propose it with a new name. Once they apply it, this conversation is about that workflow.\n\nYou can also propose triggers that start the workflow when a connector reports an event, but only once it's saved. If it's meant to run on an event, say so when you propose it: they apply it, then ask you for its trigger, and you propose that here too. " + triggerGuide
	}
	return ""
}
