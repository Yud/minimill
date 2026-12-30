// Package core runs workflows: one DBOS workflow per run
// walks the run's frozen definition, recording every step in the Store in
// the same transactions DBOS checkpoints them in.
//
// This first version runs shell, action, ask_human, branch, uses (with
// repeat) and end steps, and Core's own prepare step. Agent steps wait for
// agent control, retry-from for the next change.
package core

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	_ "github.com/dbos-inc/dbos-transact-golang/dbos/driver/sqlite" // DBOS on SQLite

	"github.com/Yud/minimill/internal/contracts/agent"
	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
	"github.com/Yud/minimill/internal/contracts/workspace"
)

// appVersion is pinned: DBOS's default, a hash of the binary, would strand
// waiting runs after every upgrade. Bump it only with a
// plan for runs in progress.
const appVersion = "minimill-1"

const (
	queueName    = "runs"
	workflowName = "minimill.run"
	// forever bounds waits for you, which have no timeout of their own.
	forever = 100 * 365 * 24 * time.Hour
)

// Options are what Core runs on.
type Options struct {
	SandboxAvailable bool
	// DB is the SQLite handle the Store opened, which DBOS shares.
	DB         *sql.DB
	Store      store.Store
	Registry   configc.Registry
	Workspaces workspace.Workspaces
	Connectors connector.Connectors
	// Agents starts agent sessions; without it, agent steps fail.
	Agents agent.Runtimes
	// Hold is how long an agent's question keeps its session alive
	// before it's suspended; zero means 5 minutes. The runtime's own
	// limit caps it.
	Hold   time.Duration
	Logger *slog.Logger
	// RunsConcurrency bounds how many runs execute at once. Zero means
	// no limit. Agents are limited separately (limits.agents).
	RunsConcurrency int
	// Sessions is the folder OpenSession writes its files to, one folder
	// per run; without it, OpenSession fails.
	Sessions string
	// MCPCommand starts Minimill's read-only MCP server for a session,
	// with the run's id appended: [minimill-binary, "mcp", "--dir", dir,
	// "--run"].
	MCPCommand []string
	// PollEvery is how often each connector scope a trigger needs is
	// polled; zero means once a minute.
	PollEvery time.Duration
	// PollTick is how often the poller looks for scopes due; zero means
	// every 5 seconds.
	PollTick time.Duration
	// WaitTimeout is how long an agent's wait_for may last before your
	// inbox is asked; zero means 30 days. WaitCheck is how often a wait
	// looks at its connector (zero: an hour), and WaitFailures how many
	// failed polls in a row make it ask (zero: 6).
	WaitTimeout  time.Duration
	WaitCheck    time.Duration
	WaitFailures int
	// CacheDir holds strict mode's package caches, one folder per project
	// id; without it, none are cleaned up.
	CacheDir string
	// CleanupEvery is how often old run data is deleted, besides once at
	// launch; zero means once a day.
	CleanupEvery time.Duration
}

// Core implements contracts/core.Core.
type Core struct {
	o     Options
	dbos  dbos.Context
	ds    *dbos.DataSource
	queue dbos.Queue

	mu sync.Mutex
	// working maps a run to the cancel function of the step it's
	// executing, so CancelRun can stop it.
	working map[string]working
	// executing are the runs' executions in this process. A cancelled run
	// has ended in the Store while its execution is still stopping.
	executing map[string]*execution
	// waiters are agent sessions holding for an answer, by inbox item.
	waiters map[int64]chan corec.Answer
	// slots limit how many agent sessions run at once.
	slots *slots
	// poll polls connectors for the triggers' events.
	poll *poller
	// cleanStop stops the daily cleanup of old run data, and cleanDone
	// closes when it has.
	cleanStop context.CancelFunc
	cleanDone chan struct{}
}

// wait registers for an answer to an inbox item, delivered in process
// while an agent session holds for it.
func (c *Core) wait(item int64) <-chan corec.Answer {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.waiters == nil {
		c.waiters = map[int64]chan corec.Answer{}
	}
	ch := make(chan corec.Answer, 1)
	c.waiters[item] = ch
	return ch
}

func (c *Core) stopWaiting(item int64, answers <-chan corec.Answer) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.waiters[item] == answers {
		delete(c.waiters, item)
	}
}

var _ corec.Core = (*Core)(nil)

// New sets up Core. Call Launch to start running workflows.
func New(ctx context.Context, o Options) (*Core, error) {
	if o.DB == nil || o.Store == nil || o.Registry == nil || o.Workspaces == nil {
		return nil, errors.New("core: DB, Store, Registry and Workspaces are required")
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	// Runs outlive ctx: Shutdown stops them. DBOS derives each run's
	// context from this one, and a run whose context is cancelled is
	// marked cancelled for good, so it isn't recovered at the next start.
	// The daemon's ctx ends on Ctrl-C, before Shutdown.
	d, err := dbos.NewContext(context.WithoutCancel(ctx), dbos.Config{
		AppName:            "minimill",
		SQLiteSystemDB:     o.DB,
		ApplicationVersion: appVersion,
		Logger:             o.Logger,
	})
	if err != nil {
		return nil, fmt.Errorf("core: %w", err)
	}
	c := &Core{o: o, dbos: d, working: map[string]working{}, executing: map[string]*execution{}, slots: newSlots(), poll: newPoller()}
	if c.ds, err = dbos.NewDataSource(d, o.DB); err != nil {
		return nil, fmt.Errorf("core: %w", err)
	}
	opts := []dbos.QueueOption{dbos.WithPartitionConcurrency(1)}
	if o.RunsConcurrency > 0 {
		opts = append(opts, dbos.WithWorkerConcurrency(o.RunsConcurrency))
	}
	if c.queue, err = dbos.RegisterQueue(d, queueName, opts...); err != nil {
		return nil, fmt.Errorf("core: %w", err)
	}
	dbos.RegisterWorkflow(d, c.runWorkflow, dbos.WithWorkflowName(workflowName))
	if _, err := dbos.RegisterQueue(d, eventsQueue, dbos.WithWorkerConcurrency(1)); err != nil {
		return nil, fmt.Errorf("core: %w", err)
	}
	dbos.RegisterWorkflow(d, c.routeWorkflowFn, dbos.WithWorkflowName(routeWorkflow))
	return c, nil
}

// Launch recovers from a crash or shutdown and starts running workflows,
// in this order: leftover markers become interrupted
// attempts first, so no step is run again before it's marked; then DBOS
// recovers runs; then answers that never reached their run are sent again.
// A step cut off by a planned stop is answered Retry here, so it starts
// again on its own (actions and pushes are idempotent, and the workspace
// is reset first); after a crash, every step waits for you.
// (Killing leftover processes is the supervisor's, at its own start.)
func (c *Core) Launch(ctx context.Context) error {
	markers, err := c.o.Store.ReadModel().Markers(ctx)
	if err != nil {
		return err
	}
	for _, m := range markers {
		err := c.o.Store.Tx(ctx, func(q store.Querier) error {
			item, err := c.o.Store.InterruptStep(ctx, q, m.Run, m.Step, m.Attempt, time.Now())
			if err != nil || !m.Stopped {
				return err
			}
			return c.o.Store.AnswerItem(ctx, q, item, retryAfterStop, time.Now())
		})
		if err != nil && !errors.Is(err, store.ErrRunEnded) {
			return fmt.Errorf("core: marking step %d of run %s interrupted: %w", m.Step, m.Run, err)
		}
	}
	if err := dbos.Launch(c.dbos); err != nil {
		return fmt.Errorf("core: %w", err)
	}
	if err := c.resendAnswers(ctx); err != nil {
		return err
	}
	c.checkWorkflows(ctx)
	c.startPolling()
	c.startCleanup()
	return nil
}

// retryAfterStop is the answer Launch gives a step cut off by a planned
// stop.
var retryAfterStop = json.RawMessage(`{"choice":"retry","text":"Retried by Minimill: it was stopped on purpose while this step ran."}`)

// Shutdown stops running workflows. Steps cut off keep their markers and
// are reported as interrupted at the next Launch. Their markers are
// marked as left by a planned stop; a crash leaves them unmarked.
func (c *Core) Shutdown(timeout time.Duration) {
	c.stopPolling()
	c.stopCleanup()
	dbos.Shutdown(c.dbos, timeout)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.o.Store.Tx(ctx, func(q store.Querier) error { return c.o.Store.StopMarkers(ctx, q) }); err != nil {
		c.o.Logger.Warn("marking cut-off steps as stopped", "err", err)
	}
}

// StartRun implements contracts/core.Core.
func (c *Core) StartRun(ctx context.Context, req corec.StartRun) (string, error) {
	id := req.RunID
	if id == "" {
		id = newULID()
	} else if _, err := c.o.Store.ReadModel().Run(ctx, store.RunID(id)); err == nil {
		return id, nil // already started: starting is idempotent
	}
	snap, err := c.o.Registry.Snapshot(req.Project, req.Workflow, req.Inputs, req.Vars)
	if err != nil {
		return "", err
	}
	// A setup that can't make a workspace is refused now, not in the run's
	// prepare step.
	if err := c.o.Workspaces.Check(ctx, workspace.Spec{
		Project: string(snap.Project.Path), Base: snap.Settings.Repo.Base,
		UserName: snap.Settings.Git.UserName, UserEmail: snap.Settings.Git.UserEmail,
	}); errors.Is(err, workspace.ErrNoIdentity) {
		// A problem on the git field: the start form links it to Settings.
		return "", configc.Problems{{Field: "git", Message: "Minimill has no name and email for its commits. Set them in the project's Settings, under Git identity."}}
	} else if err != nil {
		return "", fmt.Errorf("%w: %v", corec.ErrInvalid, err)
	}
	// One that continues a work item's PR needs the work item and its
	// branch: a trigger on the PR gives it, or
	// you pick it in the start form.
	root := snap.Workflows[snap.Workflow]
	if root != nil && root.Workspace == workspaceWorkItem {
		if req.WorkItem == "" {
			return "", fmt.Errorf("%w: %s continues a PR's branch, so it needs the work item whose PR it continues", corec.ErrInvalid, snap.Workflow)
		}
		w, err := c.o.Store.ReadModel().WorkItem(ctx, req.WorkItem)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return "", fmt.Errorf("%w: there's no work item %s", corec.ErrInvalid, req.WorkItem)
		case err != nil:
			return "", err
		case w.Project != "" && w.Project != snap.Project.ID:
			return "", fmt.Errorf("%w: work item %s is in another project, not %s", corec.ErrInvalid, req.WorkItem, snap.Project.Name)
		case w.Status != store.WorkItemOpen:
			return "", fmt.Errorf("%w: work item %s is closed: the run that owned it ended", corec.ErrInvalid, req.WorkItem)
		case w.Branch == "":
			return "", fmt.Errorf("%w: Minimill didn't open a PR for work item %s, so there's no branch to continue", corec.ErrInvalid, req.WorkItem)
		}
	}
	def, err := json.Marshal(snap)
	if err != nil {
		return "", err
	}
	inputs, err := json.Marshal(snap.Inputs)
	if err != nil {
		return "", err
	}
	var workflowID string
	if root != nil {
		workflowID = root.ID
	}
	// The run and its DBOS workflow are created in one transaction, so
	// neither exists without the other.
	tx, err := c.o.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if err := c.o.Store.CreateRun(ctx, sqlQuerier{tx}, store.NewRun{
		ID: store.RunID(id), Project: snap.Project.ID, Workflow: snap.Workflow,
		WorkflowID: workflowID, Inputs: inputs, Definition: def, Versions: snap.Versions,
		WorkItem: req.WorkItem, Trigger: req.Trigger, At: time.Now(),
	}); err != nil {
		return "", err
	}
	// The first run on a work item owns it, and its end closes it, unless it only continues a
	// PR someone else's work item has.
	if req.WorkItem != "" && root != nil && root.Workspace != workspaceWorkItem {
		if err := c.o.Store.SetWorkItemOwner(ctx, sqlQuerier{tx}, req.WorkItem, store.RunID(id)); err != nil {
			return "", err
		}
	}
	if _, err := dbos.Enqueue[string](c.dbos, queueName, workflowName, id,
		dbos.WithEnqueueWorkflowID(id),
		dbos.WithEnqueueQueuePartitionKey(partitionKey(snap.Project.ID, req.WorkItem, id)),
		dbos.WithEnqueueApplicationVersion(appVersion),
		dbos.WithEnqueueTransaction(tx)); err != nil {
		return "", fmt.Errorf("core: queueing run %s: %w", id, err)
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return id, nil
}

// partitionKey is the run's place on the runs queue, which runs one run
// per partition. Runs on a work item share its partition, so they go one
// at a time, in the order they started: a second review's address-review
// waits for the first's push instead of racing it. A run with no work item has one of its own. A run
// started by hand gets its work item later, when it opens a PR; only a
// retry of it then joins the work item's partition.
func partitionKey(project, workItem, run string) string {
	if workItem != "" {
		return project + "/work-item/" + workItem
	}
	return project + "/" + run
}

// CancelRun implements contracts/core.Core: the Store first, so whatever
// the step does next is refused; then DBOS; then the step's process.
func (c *Core) CancelRun(ctx context.Context, run, reason string) error {
	msg := "cancelled by you"
	if reason != "" {
		msg += ": " + reason
	}
	err := c.o.Store.Tx(ctx, func(q store.Querier) error {
		return c.o.Store.EndRun(ctx, q, store.RunID(run), store.RunEnd{Status: store.RunCancelled, Error: msg}, time.Now())
	})
	switch {
	case errors.Is(err, store.ErrRunEnded):
		return nil
	case err != nil:
		return err
	}
	if err := dbos.CancelWorkflow(c.dbos, run); err != nil {
		c.o.Logger.Warn("cancelling the run's workflow", "run", run, "err", err)
	}
	c.mu.Lock()
	w, x := c.working[run], c.executing[run]
	c.mu.Unlock()
	if w.cancel != nil {
		w.cancel(nil)
	}
	// DBOS only marks the workflow: a run that waits would go on waiting.
	if x != nil {
		x.cancel()
	}
	return nil
}

// SkipStep implements contracts/core.Core: it stops the step's work, whose
// attempt then records the skip.
func (c *Core) SkipStep(ctx context.Context, run string, step int64, reason string) error {
	steps, err := c.o.Store.ReadModel().Steps(ctx, store.RunID(run))
	if err != nil {
		return err
	}
	i := slices.IndexFunc(steps, func(s store.Step) bool { return int64(s.ID) == step })
	if i < 0 {
		return fmt.Errorf("step %d of run %s: %w", step, run, store.ErrNotFound)
	}
	s := steps[i]
	if s.Kind != configc.KindAgent && s.Kind != configc.KindShell {
		return fmt.Errorf("%w: %s is a %s step: only agent and shell steps can be skipped while they run", corec.ErrInvalid, s.StepID, s.Kind)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	w := c.working[run]
	if s.Status != store.StepRunning || w.cancel == nil || w.step != s.ID {
		return fmt.Errorf("%w: %s isn't running", corec.ErrInvalid, s.StepID)
	}
	w.cancel(&skipRequest{Reason: strings.TrimSpace(reason)})
	return nil
}

// Answer implements contracts/core.Core: the answer is recorded, then sent
// to the waiting run. If Minimill stops in between, Launch sends it again.
func (c *Core) Answer(ctx context.Context, item int64, a corec.Answer) error {
	items, err := c.o.Store.ReadModel().Inbox(ctx, store.InboxFilter{})
	if err != nil {
		return err
	}
	var it *store.InboxItem
	for i := range items {
		if int64(items[i].ID) == item {
			it = &items[i]
		}
	}
	if it == nil {
		return fmt.Errorf("inbox item %d: %w", item, store.ErrNotFound)
	}
	if it.Kind == store.InboxCleanup {
		return c.answerCleanup(ctx, *it, a)
	}
	var body struct {
		Choices []string `json:"choices"`
		// Agent marks an agent's question: it takes a free-text answer,
		// and Skip step besides Abort.
		Agent bool `json:"agent"`
		// Route marks a route step's question (its timeout), which the
		// route reads among its events.
		Route bool `json:"route"`
	}
	_ = json.Unmarshal(it.Body, &body)
	switch {
	case a.Choice == "abort" || contains(body.Choices, a.Choice):
	case body.Agent && a.Choice == choiceSkip:
	case body.Agent && a.Choice == "" && strings.TrimSpace(a.Text) != "":
	case body.Agent:
		return fmt.Errorf("%w: %q isn't one of the choices: %s, skip, abort, or a free-text answer", corec.ErrInvalid, a.Choice, strings.Join(body.Choices, ", "))
	default:
		return fmt.Errorf("%w: %q isn't one of the choices: %s, abort", corec.ErrInvalid, a.Choice, strings.Join(body.Choices, ", "))
	}
	answer, err := json.Marshal(a)
	if err != nil {
		return err
	}
	if err := c.o.Store.Tx(ctx, func(q store.Querier) error {
		return c.o.Store.AnswerItem(ctx, q, store.InboxID(item), answer, time.Now())
	}); err != nil {
		return err
	}
	// A session holding for this answer gets it at once; the run gets it
	// as a message too, which it reads if the session was suspended.
	c.mu.Lock()
	if ch, ok := c.waiters[item]; ok {
		select {
		case ch <- a:
		default:
		}
	}
	c.mu.Unlock()
	if body.Route {
		return dbos.Send(c.dbos, string(it.Run), routeMsg{Kind: routeAnswer, Item: item, Choice: a.Choice}, routeTopic)
	}
	return dbos.Send(c.dbos, string(it.Run), a, topic(store.InboxID(item)))
}

// MarkDone implements contracts/core.Core.
func (c *Core) MarkDone(ctx context.Context, run string, step int64, since time.Time) error {
	waits, err := c.o.Store.ReadModel().RouteWaits(ctx)
	if err != nil {
		return err
	}
	for _, w := range waits {
		if string(w.Run) == run {
			if int64(w.Step) != step || !w.StartedAt.Equal(since) {
				return fmt.Errorf("%w: run %s isn't in that wait any more", corec.ErrInvalid, run)
			}
			return dbos.Send(c.dbos, run, routeMsg{Kind: routeMarkDone, Step: step, Since: since}, routeTopic)
		}
	}
	return fmt.Errorf("%w: run %s isn't waiting for events", corec.ErrInvalid, run)
}

// RetryChild implements contracts/core.Core. The route keeps the case and
// event of each notice it can retry; it ignores a retry it has already
// taken, so pressing Retry twice runs the child once.
func (c *Core) RetryChild(ctx context.Context, item int64) error {
	items, err := c.o.Store.ReadModel().Inbox(ctx, store.InboxFilter{})
	if err != nil {
		return err
	}
	var it *store.InboxItem
	for i := range items {
		if int64(items[i].ID) == item {
			it = &items[i]
		}
	}
	if it == nil {
		return fmt.Errorf("inbox item %d: %w", item, store.ErrNotFound)
	}
	var body struct {
		Retry bool `json:"retry"`
	}
	_ = json.Unmarshal(it.Body, &body)
	switch {
	case it.Kind != store.InboxNotice || !body.Retry:
		return fmt.Errorf("%w: inbox item %d isn't about a route step's child that can run again", corec.ErrInvalid, item)
	case it.Status != store.InboxOpen:
		return fmt.Errorf("%w: inbox item %d is already closed", corec.ErrInvalid, item)
	}
	waits, err := c.o.Store.ReadModel().RouteWaits(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(waits, func(w store.RouteWait) bool { return w.Run == it.Run }) {
		return fmt.Errorf("%w: run %s isn't waiting for events any more", corec.ErrInvalid, it.Run)
	}
	if err := dbos.Send(c.dbos, string(it.Run), routeMsg{Kind: routeRetry, Item: item}, routeTopic); err != nil {
		return err
	}
	return c.Dismiss(ctx, item)
}

// CloseWorkItem implements contracts/core.Core.
func (c *Core) CloseWorkItem(ctx context.Context, key string) error {
	w, err := c.o.Store.ReadModel().WorkItem(ctx, key)
	if err != nil {
		return err
	}
	if w.OwnerRun != "" {
		if r, err := c.o.Store.ReadModel().Run(ctx, w.OwnerRun); err == nil && r.EndedAt.IsZero() {
			return fmt.Errorf("%w: run %s owns work item %s and is still %s: it closes the work item when it ends", corec.ErrInvalid, r.ID, key, r.Status)
		}
	}
	return c.o.Store.Tx(ctx, func(q store.Querier) error { return c.o.Store.CloseWorkItem(ctx, q, key, time.Now()) })
}

// Dismiss implements contracts/core.Core.
func (c *Core) Dismiss(ctx context.Context, item int64) error {
	return c.o.Store.Tx(ctx, func(q store.Querier) error {
		return c.o.Store.DismissItem(ctx, q, store.InboxID(item), time.Now())
	})
}

// resendAnswers sends answers again whose run is still waiting for them.
// The run takes the first and ignores the rest.
func (c *Core) resendAnswers(ctx context.Context) error {
	items, err := c.o.Store.ReadModel().Inbox(ctx, store.InboxFilter{Status: store.InboxAnswered})
	if err != nil {
		return err
	}
	for _, it := range items {
		steps, err := c.o.Store.ReadModel().Steps(ctx, it.Run)
		if err != nil {
			return err
		}
		for _, s := range steps {
			if s.ID == it.Step && s.Status == store.StepWaiting {
				var a corec.Answer
				var body struct {
					Route bool `json:"route"`
				}
				_ = json.Unmarshal(it.Body, &body)
				if body.Route && json.Unmarshal(it.Answer, &a) == nil {
					if err := dbos.Send(c.dbos, string(it.Run), routeMsg{Kind: routeAnswer, Item: int64(it.ID), Choice: a.Choice}, routeTopic); err != nil {
						c.o.Logger.Warn("resending an answer", "run", it.Run, "item", it.ID, "err", err)
					}
					continue
				}
				if json.Unmarshal(it.Answer, &a) == nil {
					if err := dbos.Send(c.dbos, string(it.Run), a, topic(it.ID)); err != nil {
						c.o.Logger.Warn("resending an answer", "run", it.Run, "item", it.ID, "err", err)
					}
				}
			}
		}
	}
	return nil
}

func topic(item store.InboxID) string { return fmt.Sprintf("inbox:%d", item) }

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// working is the step a run is executing (0 while it waits for an agent
// slot), and how to stop it.
type working struct {
	step   store.StepID
	cancel context.CancelCauseFunc
}

// execution is one execution of a run's workflow. done is closed when it
// has ended and will record nothing more.
type execution struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// setExecuting registers a run's execution, and returns what ends it.
func (c *Core) setExecuting(run string, cancel context.CancelFunc) (end func()) {
	x := &execution{cancel: cancel, done: make(chan struct{})}
	c.mu.Lock()
	c.executing[run] = x
	c.mu.Unlock()
	return func() {
		cancel()
		c.mu.Lock()
		if c.executing[run] == x {
			delete(c.executing, run)
		}
		c.mu.Unlock()
		close(x.done)
	}
}

// skipRequest is why a step's work was stopped: you skipped the step.
type skipRequest struct {
	Reason string `json:"reason,omitempty"`
}

func (*skipRequest) Error() string { return "skipped by you" }

// skipOf is the skip that stopped ctx, or nil.
func skipOf(ctx context.Context) *skipRequest {
	var sk *skipRequest
	errors.As(context.Cause(ctx), &sk)
	return sk
}

// setWorking registers the step a run is executing; a nil cancel removes it.
func (c *Core) setWorking(run string, step store.StepID, cancel context.CancelCauseFunc) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cancel == nil {
		delete(c.working, run)
	} else {
		c.working[run] = working{step: step, cancel: cancel}
	}
}

// newULID returns a ULID: 48 bits of milliseconds and 80 random bits, in
// Crockford's base32, so run ids sort by creation time.
func newULID() string {
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	var b [16]byte
	ms := uint64(time.Now().UnixMilli())
	for i := 5; i >= 0; i-- {
		b[i] = byte(ms)
		ms >>= 8
	}
	_, _ = rand.Read(b[6:])
	// 128 bits → 26 characters, 5 bits each, most significant first.
	out := make([]byte, 26)
	var acc uint64
	var bits uint
	j := 0
	// The first character holds the top 3 bits (26*5 = 130 = 128 + 2).
	acc, bits = 0, 2
	for _, x := range b {
		acc = acc<<8 | uint64(x)
		bits += 8
		for bits >= 5 {
			bits -= 5
			out[j] = alphabet[(acc>>bits)&31]
			j++
		}
	}
	return string(out)
}

// sqlQuerier adapts a database/sql transaction to the Store's Querier.
type sqlQuerier struct{ tx *sql.Tx }

func (q sqlQuerier) Exec(ctx context.Context, query string, args ...any) (int64, error) {
	r, err := q.tx.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

func (q sqlQuerier) Query(ctx context.Context, query string, args ...any) (store.Rows, error) {
	return q.tx.QueryContext(ctx, query, args...)
}

func (q sqlQuerier) QueryRow(ctx context.Context, query string, args ...any) store.Row {
	return q.tx.QueryRowContext(ctx, query, args...)
}

// dbosQuerier adapts the transaction of a DBOS RunAsTransaction step.
type dbosQuerier struct{ tx dbos.Tx }

func (q dbosQuerier) Exec(ctx context.Context, query string, args ...any) (int64, error) {
	r, err := q.tx.Exec(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

func (q dbosQuerier) Query(ctx context.Context, query string, args ...any) (store.Rows, error) {
	return q.tx.Query(ctx, query, args...)
}

func (q dbosQuerier) QueryRow(ctx context.Context, query string, args ...any) store.Row {
	return q.tx.QueryRow(ctx, query, args...)
}
