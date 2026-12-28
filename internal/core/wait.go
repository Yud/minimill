package core

// An agent pausing its run: the agent calls
// wait_for. Its session ends, and the run waits durably, holding no agent
// slot, for an event on a link or for a time. The poller watches the link
// and the router delivers the event, as for a route step. If the agent had
// changed no file, the workspace is deleted, and a new one is made from the
// latest base when the wait ends. If it had, its changes are committed on
// the run's branch, locally, and the workspace stays; when the wait ends,
// the latest base is merged into it. Setup runs, and the step starts again
// in a new session, with a note on what it waited for.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/Yud/minimill/internal/contracts/agent"
	"github.com/Yud/minimill/internal/contracts/base"
	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/store"
	"github.com/Yud/minimill/internal/contracts/workspace"
)

const (
	defaultWaitTimeout  = 30 * 24 * time.Hour
	defaultWaitCheck    = time.Hour
	defaultWaitFailures = 6
	// choiceCarryOn is your choice, on a wait's question, to go on without
	// what the agent waited for.
	choiceCarryOn = "carry_on"
)

// waitRequest is what wait_for accepted.
type waitRequest struct {
	// Any are the conditions, with the resources found; the first event
	// to meet one ends the wait.
	Any    []store.WaitCondition `json:"any,omitempty"`
	After  string                `json:"after,omitempty"`
	Reason string                `json:"reason"`
	// Values are the run's values (run.base) a condition's if reads.
	Values map[string]any `json:"values,omitempty"`

	kept bool // the workspace stayed with the agent's changes, and the base was merged in
}

// events names the events the wait is for, for people.
func (w *waitRequest) events() string {
	var names []string
	for _, cond := range w.Any {
		if !slices.Contains(names, cond.Event) {
			names = append(names, cond.Event)
		}
	}
	return strings.Join(names, " or ")
}

func (c *Core) waitTimeout() time.Duration {
	if c.o.WaitTimeout > 0 {
		return c.o.WaitTimeout
	}
	return defaultWaitTimeout
}

func (c *Core) waitCheck() time.Duration {
	if c.o.WaitCheck > 0 {
		return c.o.WaitCheck
	}
	return defaultWaitCheck
}

func (c *Core) waitFailures() int {
	if c.o.WaitFailures > 0 {
		return c.o.WaitFailures
	}
	return defaultWaitFailures
}

// pollFailures is how many polls of a connector scope failed in a row.
func (c *Core) pollFailures(scope base.Scope, name string) int {
	c.poll.mu.Lock()
	defer c.poll.mu.Unlock()
	if st := c.poll.state[EventScope(scope, name)]; st != nil {
		return st.Failures
	}
	return 0
}

// WaitFor implements agent.Host.
func (h *agentHost) WaitFor(ctx context.Context, w agent.Wait) error {
	h.mu.Lock()
	pending := h.open != nil || h.waiting != nil
	h.mu.Unlock()
	if pending {
		return errors.New("this run is already pausing: end your turn")
	}
	req, err := h.r.acceptWait(ctx, w, h.skipped)
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.waiting, h.suspendedAt = req, time.Now()
	return nil
}

// acceptWait checks what the agent asked for.
func (r *runState) acceptWait(ctx context.Context, w agent.Wait, skipped []string) (*waitRequest, error) {
	req := &waitRequest{After: strings.TrimSpace(w.After), Reason: strings.TrimSpace(w.Reason)}
	switch {
	case req.Reason == "":
		return nil, errors.New("say what you wait for in reason, in a short sentence")
	case len(w.Any) == 0 && req.After == "":
		return nil, errors.New("give the conditions in any, each an event and the resource it's about (see list_events), or only a time in after")
	case len(w.Any) > 0 && req.After != "":
		return nil, errors.New("give the conditions in any, or only a time in after, not both")
	}
	if req.After != "" {
		if d, err := configc.ParseDuration(req.After); err != nil || d <= 0 {
			return nil, fmt.Errorf("after %q isn't a duration such as 2h or 3d", req.After)
		}
		return req, nil
	}
	req.Values = maps.Clone(r.runData)
	if req.Values == nil {
		req.Values = map[string]any{}
	}
	req.Values["base"] = r.ws.Base
	var err error
	if req.Any, err = r.acceptConditions(ctx, w.Any, req.Values); err != nil {
		return nil, err
	}
	for _, cond := range req.Any {
		for _, link := range cond.On {
			if slices.Contains(skipped, link) {
				return nil, fmt.Errorf("the human chose to skip %s. Carry on without it, even if it is still open", link)
			}
		}
	}
	return req, nil
}

// workspaceChanged says whether anything in the workspace differs from
// when it was made: files changed now, or by an earlier step's commit.
func (r *runState) workspaceChanged(ctx context.Context, s *configc.Step) (bool, error) {
	if r.ws.Head == "" {
		return false, nil
	}
	cx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	d, err := r.c.o.Workspaces.Diff(cx, r.workspace(s.ID), r.ws.Head, "")
	return strings.TrimSpace(d) != "", err
}

// waitSources are the connectors that report the events the wait is for.
func (r *runState) waitSources(ctx context.Context, w *waitRequest) []eventSource {
	var out []eventSource
	for _, cond := range w.Any {
		for _, src := range r.c.eventSources(ctx, r.snap.Project.Path, cond.Event) {
			if src.def.Resource != "" && !slices.ContainsFunc(out, func(o eventSource) bool { return o.name == src.name && o.own == src.own }) {
				out = append(out, src)
			}
		}
	}
	return out
}

// wakes says whether a stored event is the one a wait is for: of a
// condition's type, about its resource or one linked to it, and meeting its
// if.
func (r *runState) wakes(ctx context.Context, w *waitRequest, srcs []eventSource, e store.ConnectorEvent) bool {
	i := slices.IndexFunc(srcs, func(s eventSource) bool { return s.own == e.Type })
	return i >= 0 && r.c.matchesWait(ctx, r.snap.Project.ID, w.Any, w.Values, srcs[i].manifest, e)
}

func eventWords(e store.ConnectorEvent) string {
	n := e.Type
	if e.Resource != "" {
		n += " on " + e.Resource
	}
	return n
}

// happened returns the note for an event the wait is for that is already
// stored, or "". An event the router delivered before the wait began, or
// one the poller found in the link's history, counts.
func (r *runState) happened(ctx context.Context, w *waitRequest) (string, error) {
	srcs := r.waitSources(ctx, w)
	for _, src := range srcs {
		evs, err := r.c.o.Store.ReadModel().ConnectorEvents(ctx, store.ConnectorEventFilter{Scope: EventScope(src.conn.Scope, src.name), Type: src.own, Limit: 1000})
		if err != nil {
			return "", err
		}
		for _, e := range evs {
			if r.wakes(ctx, w, srcs, e) {
				return "It had already happened: " + happenedNote(e) + ".", nil
			}
		}
	}
	return "", nil
}

// waitStep pauses the run for a wait_for: it registers the wait, deletes
// the workspace, waits, and makes a new workspace from the latest base. It
// returns what to tell the new session, or, when the run can't go on, why.
func (r *runState) waitStep(sn string, s *configc.Step, step store.StepID, attempt int, commit string, w *waitRequest) (note, why string, err error) {
	wn := sn + ".wait"
	type began struct {
		At       time.Time `json:"at"`
		WorkItem string    `json:"work_item"`
	}
	b, err := dbos.RunAsStep(r.ctx, func(cx context.Context) (began, error) {
		run, err := r.c.o.Store.ReadModel().Run(cx, r.run)
		if err != nil {
			return began{}, err
		}
		return began{At: wallNow(), WorkItem: run.WorkItem}, nil
	}, dbos.WithStepName(wn+".start"))
	if err != nil {
		return "", "", err
	}
	// Whether the agent changed files, which the end of its session
	// committed. If it did, the workspace stays.
	type changedFiles struct {
		Changed bool   `json:"changed"`
		Err     string `json:"err,omitempty"`
	}
	k, err := dbos.RunAsStep(r.ctx, func(cx context.Context) (changedFiles, error) {
		c, err := r.workspaceChanged(cx, s)
		if err != nil {
			return changedFiles{Err: "can't tell whether files changed: " + err.Error()}, nil
		}
		return changedFiles{Changed: c}, nil
	}, dbos.WithStepName(wn+".changed"))
	if err != nil || k.Err != "" {
		return "", k.Err, err
	}
	w.kept = k.Changed
	if k.Changed && commit != "" {
		r.head = commit
	}
	// Registered before anything is deleted or looked up, so an event can't
	// slip between the lookup and the router seeing the wait.
	var events, links []string
	for _, cond := range w.Any {
		if !slices.Contains(events, cond.Event) {
			events = append(events, cond.Event)
		}
		for _, l := range cond.On {
			if !slices.Contains(links, l) {
				links = append(links, l)
			}
		}
	}
	if _, err := r.tx(wn+".register", func(cx context.Context, q store.Querier) (int64, error) {
		if err := r.recordCommit(cx, q, step, attempt, commit); err != nil {
			return 0, err
		}
		if err := r.c.o.Store.ClearMarker(cx, q, step, attempt); err != nil {
			return 0, err
		}
		return 0, r.c.o.Store.WaitForEvents(cx, q, store.RouteWait{
			Run: r.run, Step: step, Project: r.snap.Project.ID, WorkItem: b.WorkItem,
			Events: events, Agent: true, Links: links, Reason: w.Reason, Conditions: w.Any, RunValues: w.Values,
		}, attempt, b.At)
	}); err != nil {
		return "", "", err
	}
	// The wait deletes the workspace when nothing in it was changed.
	msg, err := dbos.RunAsStep(r.ctx, func(cx context.Context) (string, error) {
		if k.Changed {
			return "", nil
		}
		if err := r.c.o.Workspaces.Release(cx, r.workspace(s.ID)); err != nil {
			return "couldn't delete the workspace to wait: " + err.Error(), nil
		}
		return "", nil
	}, dbos.WithStepName(wn+".release"))
	if err != nil || msg != "" {
		return "", msg, err
	}

	if len(w.Any) > 0 {
		if note, err = dbos.RunAsStep(r.ctx, func(cx context.Context) (string, error) { return r.happened(cx, w) }, dbos.WithStepName(wn+".happened")); err != nil {
			return "", "", err
		}
	}
	if note == "" {
		if note, why, err = r.waitLoop(wn, step, attempt, b.At, w, links); err != nil || why != "" {
			return "", why, err
		}
	}

	// Awake: a new workspace from the latest base, or the kept one with the
	// base merged in, set up as at the start.
	type fresh struct {
		WS    workspace.Workspace `json:"ws"`
		Head  string              `json:"head,omitempty"`
		Merge string              `json:"merge,omitempty"`
		Err   string              `json:"err,omitempty"`
	}
	f, err := dbos.RunAsStep(r.ctx, func(cx context.Context) (fresh, error) {
		if k.Changed {
			head, merge, err := r.wakeKept(cx, s, step, attempt)
			if err != nil {
				return fresh{Err: "bringing the base branch into the workspace: " + err.Error()}, nil
			}
			return fresh{WS: r.ws, Head: head, Merge: merge}, nil
		}
		root := r.snap.Workflows[r.snap.Workflow]
		spec := workspace.Spec{
			Run: string(r.run), Project: string(r.snap.Project.Path), Source: root.Workspace, Base: r.ws.Base,
			UserName: r.snap.Settings.Git.UserName, UserEmail: r.snap.Settings.Git.UserEmail,
		}
		if root.Workspace == workspaceWorkItem {
			branch, err := r.c.workItemBranch(cx, r.run)
			if err != nil {
				return fresh{Err: "making a new workspace: " + err.Error()}, nil
			}
			spec.Branch = branch
		} else {
			spec.NewBranch = r.ws.Branch
		}
		ws, err := r.c.o.Workspaces.Ensure(cx, spec)
		if err != nil {
			return fresh{Err: "making a new workspace: " + err.Error()}, nil
		}
		if err := r.runSetup(cx, step, attempt, "setup-after-wait.log", ws); err != nil {
			return fresh{Err: "making a new workspace: " + err.Error()}, nil
		}
		return fresh{WS: ws}, nil
	}, dbos.WithStepName(wn+".fresh"))
	if err != nil || f.Err != "" {
		return "", f.Err, err
	}
	r.ws, r.head = f.WS, f.WS.Head
	if k.Changed {
		r.head = f.Head
		note += "\n\n" + f.Merge
	}
	r.setRepoData()
	if _, err := r.tx(wn+".wake", func(cx context.Context, q store.Querier) (int64, error) {
		now := time.Now()
		if err := r.c.o.Store.EndRouteWait(cx, q, r.run, now); err != nil {
			return 0, err
		}
		if err := r.c.o.Store.HandleEvent(cx, q, r.run, step, attempt, "woke: "+w.Reason, now); err != nil {
			return 0, err
		}
		return 0, r.c.o.Store.MarkStarted(cx, q, step, attempt, now)
	}); err != nil {
		return "", "", err
	}
	return note, "", nil
}

// wakeKept brings the latest base into the workspace that stayed. A clean
// merge is committed; conflicts stay in the files for the agent to fix.
// Setup runs after. It returns the commit later retries start from, and
// what to tell the agent about the merge.
func (r *runState) wakeKept(cx context.Context, s *configc.Step, step store.StepID, attempt int) (head, note string, err error) {
	ws := r.workspace(s.ID)
	head = r.head
	res, err := r.c.o.Workspaces.Merge(cx, ws)
	if err != nil {
		return "", "", err
	}
	base := ws.Base
	if res.Clean {
		commit, err := r.c.o.Workspaces.Commit(cx, ws, fmt.Sprintf("minimill: merge %s (run %s)", base, r.run))
		if err != nil {
			return "", "", fmt.Errorf("committing the merge: %w", err)
		}
		head = commit
		note = fmt.Sprintf("The latest %s was merged into your branch, without conflicts, and committed.", base)
		if d, err := r.c.o.Workspaces.Diff(cx, ws, r.head, commit); err == nil {
			var files []string
			for _, l := range strings.Split(d, "\n") {
				if f, ok := strings.CutPrefix(l, "+++ b/"); ok {
					files = append(files, f)
				}
			}
			if len(files) > 0 {
				if len(files) > 20 {
					files = append(files[:20], "…")
				}
				note += " What it changed: " + strings.Join(files, ", ") + "."
			}
		}
	} else {
		note = fmt.Sprintf("The latest %s was merged into your branch, and these files have conflicts: %s. Fix them first, keeping your own work and what came from %s, and leave no conflict markers. Don't commit: Minimill does.", base, strings.Join(res.Conflicts, ", "), base)
	}
	if err := r.runSetup(cx, step, attempt, "setup-after-wait.log", ws); err != nil {
		if res.Clean {
			return "", "", err
		}
		note += " Setup failed with the conflicts in place (" + err.Error() + "): run it again when they are fixed."
	}
	return head, note, nil
}

// waitLoop waits for the event, the time, a click on Continue anyway, or your answer
// to a question, and returns what to tell the agent. After the timeout, or
// when the connector keeps failing, it asks you in the inbox; the question
// doesn't stop the wait.
func (r *runState) waitLoop(wn string, step store.StepID, attempt int, start time.Time, w *waitRequest, links []string) (string, string, error) {
	timeout := r.c.waitTimeout()
	deadline := start.Add(timeout)
	var due time.Time // a wait for a time only
	if w.After != "" {
		d, _ := configc.ParseDuration(w.After)
		due = start.Add(d)
	}
	var asked int64 // the open question, if any
	floor := 0      // failures already asked about
	// answerAsk closes a question still open when the wait ends another way.
	answerAsk := func(seq int, reason string) error {
		if asked == 0 {
			return nil
		}
		_, err := r.tx(fmt.Sprintf("%s.close%d", wn, seq), func(cx context.Context, q store.Querier) (int64, error) {
			b, _ := json.Marshal(map[string]any{"choice": "", "comment": reason})
			err := r.c.o.Store.AnswerItem(cx, q, store.InboxID(asked), b, time.Now())
			if errors.Is(err, store.ErrAlreadyAnswered) {
				err = nil
			}
			return 0, err
		})
		return err
	}
	ask := func(seq int, text string) (int64, error) {
		body, _ := json.Marshal(map[string]any{"message": text, "show": []string{}, "choices": []string{choiceWaitLonger, choiceCarryOn}, "route": true})
		return r.tx(fmt.Sprintf("%s.ask%d", wn, seq), func(cx context.Context, q store.Querier) (int64, error) {
			id, err := r.c.o.Store.Notify(cx, q, r.run, step, attempt, store.InboxRequest{Kind: store.InboxDecision, Title: text, Body: body}, time.Now())
			return int64(id), err
		})
	}
	carryOn := func() (string, error) {
		if len(links) == 0 {
			return "The human ended the timer early.", nil
		}
		_, err := r.tx(wn+".skip", func(cx context.Context, q store.Querier) (int64, error) {
			return 0, r.c.o.Store.SkipWait(cx, q, r.run, step, attempt, store.SkippedWait{Reason: w.Reason, Links: links}, time.Now())
		})
		return "The human chose to continue without waiting for this.", err
	}
	for seq := 1; ; seq++ {
		now, err := dbos.RunAsStep(r.ctx, func(context.Context) (time.Time, error) { return wallNow(), nil }, dbos.WithStepName(fmt.Sprintf("%s.now%d", wn, seq)))
		if err != nil {
			return "", "", err
		}
		until := now.Add(forever)
		if !due.IsZero() {
			until = due
		}
		if asked == 0 {
			until = minTime(until, deadline)
			if len(w.Any) > 0 {
				until = minTime(until, now.Add(r.c.waitCheck()))
			}
		}
		msg, err := dbos.Recv[routeMsg](r.ctx, routeTopic, max(until.Sub(now), 0))
		if errors.Is(err, context.DeadlineExceeded) {
			msg, err = routeMsg{}, nil
		}
		if err != nil {
			return "", "", err
		}
		note := ""
		switch msg.Kind {
		case routeEvent:
			note, err = dbos.RunAsStep(r.ctx, func(cx context.Context) (string, error) {
				e, err := r.c.o.Store.ReadModel().ConnectorEvent(cx, msg.Scope, msg.Event)
				srcs := r.waitSources(cx, w)
				if err != nil || !r.wakes(cx, w, srcs, e) {
					return "", nil // not for this wait, or a stale delivery
				}
				return "It happened: " + happenedNote(e) + ".", nil
			}, dbos.WithStepName(fmt.Sprintf("%s.event%d", wn, seq)))
		case routeMarkDone:
			var ok bool
			if ok, err = r.inWait(fmt.Sprintf("%s.inwait%d", wn, seq), msg); err == nil && ok {
				note, err = carryOn()
			}
		case routeAnswer:
			switch {
			case asked == 0 || msg.Item != asked:
			case msg.Choice == choiceCarryOn:
				asked = 0
				note, err = carryOn()
			case msg.Choice == "abort":
				return "", "", &aborted{step: step}
			default: // wait longer
				asked, deadline = 0, now.Add(timeout)
			}
		default: // the wait ran out
			var at time.Time
			if at, err = dbos.RunAsStep(r.ctx, func(context.Context) (time.Time, error) { return wallNow(), nil }, dbos.WithStepName(fmt.Sprintf("%s.woke%d", wn, seq))); err != nil {
				return "", "", err
			}
			switch {
			case !due.IsZero() && !at.Before(due):
				note = "The time you asked for has passed."
			case asked != 0:
			case !at.Before(deadline):
				asked, err = ask(seq, fmt.Sprintf("%s: the run has waited %s. Wait another %s, or carry on without it?", w.Reason, human(timeout), human(timeout)))
			case len(w.Any) > 0:
				var failures int
				failures, err = dbos.RunAsStep(r.ctx, func(cx context.Context) (int, error) {
					n := 0
					for _, src := range r.waitSources(cx, w) {
						n = max(n, r.c.pollFailures(src.conn.Scope, src.name))
					}
					return n, nil
				}, dbos.WithStepName(fmt.Sprintf("%s.health%d", wn, seq)))
				if err == nil && failures-floor >= r.c.waitFailures() {
					floor = failures
					asked, err = ask(seq, fmt.Sprintf("%s: Minimill can't reach the connector that reports %s: %d polls in a row failed, so it may never hear of it. Keep waiting, or carry on without it?", w.Reason, w.events(), failures))
				}
			}
		}
		if err != nil {
			return "", "", err
		}
		if note != "" {
			return note, "", answerAsk(seq, "the wait ended")
		}
	}
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// wakePrompt starts the new session after a wait: the task again, and what
// the agent waited for.
func wakePrompt(task string, w *waitRequest, note string) string {
	var b strings.Builder
	if w.kept {
		b.WriteString("You're continuing a task. An earlier session paused the run with wait_for after it had changed files, and the run has woken.\n\n## The task\n\n")
		b.WriteString(task)
		b.WriteString("\n\n## What you waited for\n\n" + w.Reason + "\n\n" + note)
		b.WriteString("\n\nThe workspace is the one you left, with your changes committed on its branch, and setup has run again. Carry on where you stopped. When you're done, call set_output.")
		return b.String()
	}
	b.WriteString("You're starting a task again. An earlier session paused the run with wait_for before it changed any file, and the run has woken.\n\n## The task\n\n")
	b.WriteString(task)
	b.WriteString("\n\n## What you waited for\n\n" + w.Reason + "\n\n" + note)
	b.WriteString("\n\nThe workspace is a new copy of the latest base branch, with setup run again. Nothing of the earlier session is in it. Start the task now. When you're done, call set_output.")
	return b.String()
}
