package core

// Agent steps. An attempt is one or more agent sessions: the first
// gets the task; when the agent asks you something and no answer comes
// within the hold, its session is suspended and the run waits durably for
// your answer, which starts a fresh session with the task, the agent's
// handoff, the question and the answer.
// An agent can also pause the run with wait_for: the
// session ends, the workspace is deleted, and a new session starts on a
// fresh one when the event comes.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/Yud/minimill/internal/contracts/agent"
	"github.com/Yud/minimill/internal/contracts/base"
	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
	"github.com/Yud/minimill/internal/lib/expr"
	"github.com/Yud/minimill/internal/lib/usage"
)

const (
	// defaultHold is how long a question keeps the agent's session alive
	// before it's suspended, unless the runtime allows less.
	defaultHold = 5 * time.Minute
	// defaultStall is how long an agent may go without any update while
	// no tool call is running.
	defaultStall = 5 * time.Minute
	// suspendGrace is how long a suspended agent has to end its turn.
	suspendGrace = time.Minute
	// Your own choices on an agent's question, besides its own.
	choiceSkip  = "skip"
	choiceAbort = "abort"
)

const reminder = "You ended your turn without calling set_output. Call set_output (Minimill's MCP server) with the step's result now. If you can't finish the task, call ask_human and say why."

// agentResult is how an agent session ended, beyond its output: with a
// question left open (suspended), or with your Skip step or Abort given
// while the session was held.
type agentResult struct {
	Item     int64           `json:"item"`
	Question string          `json:"question"`
	Handoff  json.RawMessage `json:"handoff,omitempty"`
	// Choice is "skip" or "abort" when you chose it during the hold.
	Choice string `json:"choice,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// skipUp carries a skip up to the nearest repeat (or the step's own
// workflow, without one): each step it passes is marked skipped with note.
// It comes from Skip step, or from a shell step with nothing to run.
type skipUp struct {
	note string
	res  map[string]any
}

func (e *skipUp) Error() string { return e.note }

func skippedResult(output any) map[string]any {
	return map[string]any{"output": output, "status": store.StepSkipped, "skipped": true}
}

func (r *runState) agentStep(f *frame, s *configc.Step, ref store.StepRef, name string) (map[string]any, error) {
	def := r.lib(f).Agents[s.Agent.Agent]
	switch {
	case def == nil:
		return nil, r.failNow(ref, name, fmt.Sprintf("agent %s isn't in the run's snapshot", s.Agent.Agent))
	case r.c.o.Agents == nil:
		return nil, r.failNow(ref, name, "no agent runtimes are available")
	}
	// The task prompt, rendered once so a rerun of the workflow sees the
	// same text.
	task, err := dbos.RunAsStep(r.ctx, func(context.Context) (string, error) {
		d, err := r.stepData(f, s)
		if err != nil {
			return "", err
		}
		return renderText(s.Agent.Prompt, d)
	}, dbos.WithStepName(name+".prompt"))
	if err != nil {
		return nil, r.failNow(ref, name, "prompt: "+err.Error())
	}
	stall := defaultStall
	if d, err := time.ParseDuration(s.StallTimeout); err == nil && d > 0 {
		stall = d
	}
	p := withTimeout(policyFor(s.Kind, s.Retry), s)

	out, err := r.attemptLoop(ref, name, p, func(an string, step store.StepID, attempt int) (doResult, error) {
		prompt := task
		var used json.RawMessage // summed over the attempt's sessions
		for session := 1; ; session++ {
			sn := fmt.Sprintf("%s.s%d", an, session)
			res, err := dbos.RunAsStep(r.ctx, func(cx context.Context) (doResult, error) {
				if res, stop := r.interruptedAttempt(cx, step, attempt); stop {
					return res, nil
				}
				// A session runs once it has an agent slot; one you
				// answered goes first.
				return r.withSlot(cx, def, step, attempt, session > 1, func() doResult {
					return r.do(cx, step, attempt, p.timeout, func(cx context.Context, step store.StepID, attempt int) doResult {
						return r.agentSession(cx, s, ref.Workflow, def, step, attempt, session, prompt, stall)
					})
				})
			}, dbos.WithStepName(sn+".do"))
			used = usage.Add(used, res.Usage)
			res.Usage = used
			if err == nil && !res.Interrupted && res.Wait != nil {
				// Paused by wait_for: no session runs and no slot is held
				// while the run waits; a new session starts the task again.
				note, why, err := r.waitStep(sn, s, step, attempt, res.Commit, res.Wait)
				switch {
				case err != nil:
					return doResult{}, err
				case why != "":
					f := failure(errors.New(why), false)
					f.Usage = used
					return f, nil
				}
				prompt = wakePrompt(task, res.Wait, note)
				continue
			}
			if err != nil || res.Interrupted || res.Agent == nil {
				return res, err
			}
			q := res.Agent
			var a corec.Answer
			if q.Choice != "" {
				a = corec.Answer{Choice: q.Choice, Text: q.Reason}
			} else {
				// Suspended: no process runs while you think about it.
				if _, err := r.tx(sn+".suspend", func(cx context.Context, tq store.Querier) (int64, error) {
					if err := r.recordCommit(cx, tq, step, attempt, res.Commit); err != nil {
						return 0, err
					}
					return 0, r.c.o.Store.ClearMarker(cx, tq, step, attempt)
				}); err != nil {
					return doResult{}, err
				}
				if a, err = dbos.Recv[corec.Answer](r.ctx, topic(store.InboxID(q.Item)), forever); err != nil {
					return doResult{}, err
				}
			}
			switch a.Choice {
			case choiceAbort:
				return doResult{}, &aborted{step: step}
			case choiceSkip:
				return doResult{}, r.skipAgent(sn, step, attempt, res.Commit, q, a.Text)
			}
			// Your answer starts a fresh session where the last one
			// stopped: the workspace isn't reset.
			answer, _ := json.Marshal(a)
			if _, err := r.tx(sn+".resume", func(cx context.Context, tq store.Querier) (int64, error) {
				now := time.Now()
				if err := r.c.o.Store.ResumeStep(cx, tq, r.run, step, attempt, store.InboxID(q.Item), answer, now); err != nil {
					return 0, err
				}
				return 0, r.c.o.Store.MarkStarted(cx, tq, step, attempt, now)
			}); err != nil {
				return doResult{}, err
			}
			prompt = resumePrompt(task, q, answerText(a))
		}
	})
	var su *skipUp
	switch {
	case errors.As(err, &su):
		return nil, err
	case err != nil:
		return nil, err
	}
	return result(out, store.StepSucceeded), nil
}

// skipAgent applies Skip step on an agent's question: the step's summary
// is what the agent had done, from its handoff.
func (r *runState) skipAgent(name string, step store.StepID, attempt int, commit string, q *agentResult, reason string) error {
	var h struct {
		Done string `json:"done"`
	}
	_ = json.Unmarshal(q.Handoff, &h)
	return r.skipByYou(name, step, attempt, commit, h.Done, reason)
}

// skipByYou records that you skipped a step: its changes are kept
// (committed when its work ended), and its summary says what was done, if
// that's known, and your reason.
func (r *runState) skipByYou(name string, step store.StepID, attempt int, commit, done, reason string) error {
	note := "skipped by you"
	if reason != "" {
		note += ": " + reason
	}
	summary := "S" + note[1:]
	if done != "" {
		summary = done + "\n\n" + summary
	}
	if _, err := r.tx(name+".skip", func(cx context.Context, tq store.Querier) (int64, error) {
		if err := r.recordCommit(cx, tq, step, attempt, commit); err != nil {
			return 0, err
		}
		if err := r.c.o.Store.SkipStep(cx, tq, r.run, step, attempt, nil, note, time.Now()); err != nil {
			return 0, err
		}
		return 0, r.c.o.Store.ClearMarker(cx, tq, step, attempt)
	}); err != nil {
		return err
	}
	if commit != "" {
		r.head = commit // the changes are kept: later steps start from them
	}
	return &skipUp{note: note, res: skippedResult(map[string]any{"summary": summary})}
}

func answerText(a corec.Answer) string {
	switch {
	case a.Choice != "" && a.Text != "":
		return a.Choice + ": " + a.Text
	case a.Choice != "":
		return a.Choice
	}
	return a.Text
}

func resumePrompt(task string, q *agentResult, answer string) string {
	var b strings.Builder
	b.WriteString("You're continuing a task that an earlier session started. It stopped to ask the human a question, and the human has answered. The workspace is as the earlier session left it, with its changes committed.\n\n## The task\n\n")
	b.WriteString(task)
	if len(q.Handoff) > 0 && string(q.Handoff) != "null" {
		var pretty strings.Builder
		var v any
		if json.Unmarshal(q.Handoff, &v) == nil {
			enc := json.NewEncoder(&pretty)
			enc.SetIndent("", "  ")
			_ = enc.Encode(v)
		}
		b.WriteString("\n\n## Handoff from the earlier session\n\n```json\n" + pretty.String() + "```")
	}
	b.WriteString("\n\n## The question\n\n" + q.Question)
	b.WriteString("\n\n## The human's answer\n\n" + answer)
	b.WriteString("\n\nCarry on from here. When you're done, call set_output.")
	return b.String()
}

// login is the model login the run's settings give a runtime, or nil.
func (r *runState) login(runtime string) *agent.Login {
	l := r.snap.Settings.Runtimes[runtime].Login
	if l == nil {
		return nil
	}
	return &agent.Login{Kind: l.Kind, Ref: l.Ref, Scope: l.Scope}
}

// agentSession runs one session of an attempt and commits what it changed.
func (r *runState) agentSession(ctx context.Context, s *configc.Step, wf string, def *configc.Agent, step store.StepID, attempt, session int, prompt string, stall time.Duration) doResult {
	if session == 1 {
		if err := r.startClean(ctx, s, attempt); err != nil {
			return failure(err, false)
		}
	}
	log, closeLog := r.artifact(step, attempt, "transcript.jsonl")
	defer closeLog()
	skipped, err := r.c.o.Store.ReadModel().SkippedWaits(ctx, r.run)
	if err != nil {
		return failure(err, false)
	}
	h := &agentHost{r: r, s: s, step: step, attempt: attempt}
	for _, w := range skipped {
		h.skipped = append(h.skipped, w.Links...)
	}
	if len(h.skipped) > 0 {
		prompt += "\n\nThe human chose to continue without waiting for these resources. This decision overrides instructions to wait for blockers. Carry on without them, even if they are still open. You may wait for other blockers.\n" + expr.DataBlock(strings.Join(h.skipped, "\n"))
	}
	w := &watch{last: time.Now(), open: map[string]bool{}}
	var logMu sync.Mutex
	off := disabledMinimill(def.DisableTools)
	sess, err := r.c.o.Agents.Start(ctx, agent.SessionSpec{
		Runtime: def.Runtime, Model: def.Model, Instructions: def.Instructions,
		Dir: r.workspace(s.ID).Path, OutputSchema: s.Agent.OutputSchema, Host: h,
		Strict: r.snap.Settings.Strict, Project: r.snap.Project.ID, Login: r.login(def.Runtime), DisableExternalMCPs: def.DisableExternalMCPs,
		DisableTools: off,
		Extra: append(r.c.connectorTools(ctx, r.snap.Settings.Connectors, func(ctx context.Context, conn, action string, scope base.Scope, m connector.Manifest, in json.RawMessage) (json.RawMessage, error) {
			return r.toolAction(ctx, s, wf, step, conn, action, scope, m, in)
		}, def.DisableTools, s.Agent.Tools), r.c.eventsTool(r.snap.Settings.Connectors)),
		OnUpdate: func(u agent.Update) {
			w.see(u)
			logMu.Lock()
			defer logMu.Unlock()
			writeUpdate(log, session, u)
		},
	})
	if err != nil {
		return failure(err, false) // not installed, not logged in: retrying won't help
	}
	h.setSession(sess)

	stop := make(chan struct{})
	go func() { // stall detection, and stopping a suspended agent that won't
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				if w.stalled(stall) || h.overdue() {
					_ = sess.Cancel()
				}
			}
		}
	}()
	turn, err := sess.Prompt(ctx, prompt)
	spent := turn.Usage
	if err == nil && turn.StopReason == agent.StopEndTurn && !h.done() {
		h.reminded = true
		turn, err = sess.Prompt(ctx, reminder)
		spent = usage.Add(spent, turn.Usage)
	}
	if turn.Model != "" { // the step view shows it beside the tokens
		m, _ := json.Marshal(map[string]string{"model": turn.Model})
		spent = usage.Add(spent, m)
	}
	close(stop)
	_ = sess.Close()

	commit, cerr := r.commit(ctx, s, attempt)
	var res doResult
	switch {
	case h.question() != nil:
		res = doResult{Agent: h.question()}
	case h.waited() != nil:
		res = doResult{Wait: h.waited()}
	case w.wasStalled():
		res = failure(fmt.Errorf("the agent stalled: no activity for %s with no tool running", stall), true)
	case err != nil:
		res = failure(err, true)
	case h.output != nil:
		res = doResult{Output: h.output}
	case turn.StopReason == agent.StopRefusal:
		res = failure(errors.New("the agent refused the task"), false)
	case turn.StopReason == agent.StopCancelled:
		res = failure(errors.New("the agent's turn was cancelled"), true)
	case turn.StopReason != agent.StopEndTurn:
		res = failure(fmt.Errorf("the agent stopped (%s) without calling set_output", turn.StopReason), true)
	default:
		res = failure(errors.New("the agent ended its turn without calling set_output, even after a reminder"), true)
	}
	if cerr != nil {
		res = failure(fmt.Errorf("committing the step's changes: %w", cerr), false)
		res.Usage = spent
		return res
	}
	res.Commit = commit
	res.Usage = spent
	return res
}

func writeUpdate(w io.Writer, session int, u agent.Update) {
	b, err := json.Marshal(struct {
		Session int `json:"session"`
		agent.Update
	}{session, u})
	if err == nil {
		_, _ = w.Write(append(b, '\n'))
	}
}

// watch tracks a session's updates for stall detection: any update is a
// sign of life, and a tool call that's pending or running is never a stall.
type watch struct {
	mu      sync.Mutex
	last    time.Time
	open    map[string]bool // tool calls not finished, by id
	didStal bool
}

func (w *watch) see(u agent.Update) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.last = u.At
	if u.Kind != "tool_call" && u.Kind != "tool_call_update" {
		return
	}
	var t struct {
		ID     string `json:"toolCallId"`
		Status string `json:"status"`
	}
	_ = json.Unmarshal(u.Data, &t)
	switch t.Status {
	case "completed", "failed":
		delete(w.open, t.ID)
	case "pending", "in_progress":
		w.open[t.ID] = true
	default:
		if u.Kind == "tool_call" {
			w.open[t.ID] = true
		}
	}
}

func (w *watch) stalled(limit time.Duration) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.open) == 0 && time.Since(w.last) > limit {
		w.didStal = true
	}
	return w.didStal
}

func (w *watch) wasStalled() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.didStal
}

// agentHost is what Core does for a session (agent.Host).
type agentHost struct {
	skipped []string
	r       *runState
	s       *configc.Step
	step    store.StepID
	attempt int

	mu          sync.Mutex
	sess        agent.Session
	output      json.RawMessage
	reminded    bool
	open        *agentResult // the question the session was suspended on
	waiting     *waitRequest // what wait_for accepted
	suspendedAt time.Time
}

func (h *agentHost) setSession(s agent.Session) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sess = s
}

func (h *agentHost) done() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.output != nil || h.open != nil || h.waiting != nil
}

func (h *agentHost) waited() *waitRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.waiting
}

func (h *agentHost) question() *agentResult {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.open
}

// overdue: a suspended agent that hasn't ended its turn in time is
// stopped; one stopped by your Skip or Abort is stopped at once.
func (h *agentHost) overdue() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.waiting != nil && time.Since(h.suspendedAt) > suspendGrace {
		return true
	}
	if h.open == nil {
		return false
	}
	return h.open.Choice != "" || time.Since(h.suspendedAt) > suspendGrace
}

// SetOutput implements agent.Host.
func (h *agentHost) SetOutput(_ context.Context, out json.RawMessage) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.output = out
	return nil
}

// ReportProgress implements agent.Host. The note is in the transcript.
func (h *agentHost) ReportProgress(context.Context, string) error { return nil }

// Permission implements agent.Host: everything is allowed until policy
// exists; the transcript records each request.
func (h *agentHost) Permission(context.Context, agent.PermissionRequest) agent.Decision {
	return agent.AllowOnce
}

// questionTitle is the title the agent gave its question, on one line, or
// else the question.
func questionTitle(q agent.Question) string {
	return cmp.Or(strings.Join(strings.Fields(q.Title), " "), q.Question)
}

// AskHuman implements agent.Host: the question goes to your inbox at once,
// and the session is held for an answer, up to the hold.
func (h *agentHost) AskHuman(ctx context.Context, q agent.Question) (agent.Answer, error) {
	h.mu.Lock()
	if h.open != nil {
		h.mu.Unlock()
		return agent.Answer{Suspended: true}, nil
	}
	sess := h.sess
	h.mu.Unlock()
	r := h.r
	body, _ := json.Marshal(map[string]any{"agent": true, "question": q.Question, "choices": q.Choices, "handoff": q.Handoff})
	var item store.InboxID
	var answers <-chan corec.Answer
	err := r.c.o.Store.Tx(ctx, func(tq store.Querier) error {
		id, err := r.c.o.Store.WaitStep(ctx, tq, r.run, h.step, h.attempt, store.InboxRequest{Kind: store.InboxQuestion, Title: questionTitle(q), Body: body}, time.Now())
		if err != nil {
			return err
		}
		item = id
		// Register before the transaction makes the question visible.
		answers = r.c.wait(int64(item))
		return nil
	})
	id := int64(item)
	if answers != nil {
		defer r.c.stopWaiting(id, answers)
	}
	if err != nil {
		return agent.Answer{}, err
	}
	hold := r.c.o.Hold
	if hold == 0 {
		hold = defaultHold
	}
	if m := sess.MaxHold(); m > 0 && m < hold {
		hold = m
	}
	result := &agentResult{Item: id, Question: q.Question, Handoff: q.Handoff}
	select {
	case a := <-answers:
		if a.Choice == choiceSkip || a.Choice == choiceAbort {
			result.Choice, result.Reason = a.Choice, a.Text
			h.suspend(result)
			return agent.Answer{Suspended: true}, nil
		}
		b, _ := json.Marshal(a)
		if err := r.c.o.Store.Tx(ctx, func(tq store.Querier) error {
			return r.c.o.Store.ResumeStep(ctx, tq, r.run, h.step, h.attempt, store.InboxID(id), b, time.Now())
		}); err != nil {
			return agent.Answer{}, err
		}
		return agent.Answer{Text: answerText(a)}, nil
	case <-time.After(hold):
		h.suspend(result)
		return agent.Answer{Suspended: true}, nil
	case <-ctx.Done():
		return agent.Answer{}, ctx.Err()
	}
}

func (h *agentHost) suspend(q *agentResult) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.open, h.suspendedAt = q, time.Now()
}
