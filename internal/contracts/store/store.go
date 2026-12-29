// Package store is the contract for Minimill's own persistence: the run
// event log, the read model the GUI reads, the inbox, step markers and run
// artifacts.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"
)

// ErrNotFound is returned when a run, step or inbox item doesn't exist.
var ErrNotFound = errors.New("not found")

// ErrRunEnded is returned when writing to a run that has ended, such as a
// step finishing after you cancelled its run.
var ErrRunEnded = errors.New("the run has ended")

// ErrNotAllowed is returned when the run's state doesn't allow a change,
// such as retrying a run that is still running.
var ErrNotAllowed = errors.New("not allowed now")

// ErrAlreadyAnswered is returned when answering an inbox item that isn't
// open: the first answer wins.
var ErrAlreadyAnswered = errors.New("already answered")

// Querier runs statements in a transaction. The engine adapts the
// transaction of a DBOS RunAsTransaction step to it, so the Store's writes
// commit together with DBOS's record of the step; the Store's own Tx
// provides one outside a workflow.
type Querier interface {
	Exec(ctx context.Context, query string, args ...any) (rowsAffected int64, err error)
	Query(ctx context.Context, query string, args ...any) (Rows, error)
	QueryRow(ctx context.Context, query string, args ...any) Row
}

// Rows is the result of a query.
type Rows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
	Close() error
}

// Row is a single-row result. Scan returns an error satisfying
// errors.Is(err, sql.ErrNoRows) when no row matched.
type Row interface {
	Scan(dest ...any) error
}

// Store is Minimill's persistence. Implementations are safe for concurrent
// use.
type Store interface {
	Writer
	TriggerWriter
	// SaveWorkflowHealth records whether a workflow loaded, with the hash
	// of its files, and its open notice if it has one. It replaces what
	// was recorded for the project and workflow id.
	SaveWorkflowHealth(ctx context.Context, q Querier, h WorkflowHealth, at time.Time) error
	// Tx runs fn in a write transaction of the Store's own, committing if
	// fn returns nil.
	Tx(ctx context.Context, fn func(Querier) error) error
	ReadModel() ReadModel
	Artifacts() Artifacts
	Close() error
}

// RunID identifies a run. It is also the run's DBOS workflow id.
type RunID string

// StepID identifies a step of a run (a run_steps row).
type StepID int64

// InboxID identifies an inbox item.
type InboxID int64

// Run statuses.
const (
	RunQueued    = "queued"
	RunRunning   = "running"
	RunWaiting   = "waiting"
	RunSucceeded = "succeeded"
	RunFailed    = "failed"
	RunAborted   = "aborted"
	RunCancelled = "cancelled"
)

// Step statuses.
const (
	StepRunning = "running"
	// StepQueued is a step that waits to run, such as an agent step
	// waiting for an agent slot.
	StepQueued    = "queued"
	StepRetrying  = "retrying"
	StepWaiting   = "waiting"
	StepSucceeded = "succeeded"
	StepFailed    = "failed"
	StepSkipped   = "skipped"
	// StepSuperseded is a step replaced by a retry from it or an earlier
	// step: kept in the history, no longer the run's current path.
	StepSuperseded = "superseded"
	// A step or attempt still open when its run ends takes the run's end
	// status: RunAborted, RunCancelled, or for an ancestor of the step that
	// ended the run, RunSucceeded or RunFailed.
)

// Attempt statuses (also StepRunning, StepSucceeded, StepFailed, StepSkipped).
const AttemptInterrupted = "interrupted"

// Span kinds: where a step's time went.
const (
	SpanQueued        = "queued"
	SpanRunning       = "running"
	SpanWaitingForYou = "waiting_for_you"
	// SpanWaitingForEvents is a route step waiting for events on its work
	// item.
	SpanWaitingForEvents = "waiting_for_events"
	SpanRetryWait        = "retry_wait"
)

// Inbox item kinds and statuses.
const (
	InboxQuestion    = "question"    // an agent asked
	InboxDecision    = "decision"    // an ask_human step
	InboxFailed      = "failed"      // a run failed
	InboxInterrupted = "interrupted" // a step was cut off by a crash or shutdown
	// InboxNotice tells you something that needs no answer, such as a
	// route step's child that failed while the route keeps waiting.
	InboxNotice = "notice"
	// InboxCleanup asks about an ended run whose old data holds unpushed
	// work: delete it or keep it. It's about an ended run, so it has no
	// step.
	InboxCleanup = "cleanup"

	InboxOpen      = "open"
	InboxAnswered  = "answered"
	InboxDismissed = "dismissed"
)

// Writer records what happened in runs. Every method appends an event to
// the run's log and updates the read model in the same transaction, q.
type Writer interface {
	CreateRun(ctx context.Context, q Querier, r NewRun) error
	StartRun(ctx context.Context, q Querier, run RunID, at time.Time) error
	// StartStep starts an attempt of a step, creating its row on the first
	// attempt, and returns the step's id.
	StartStep(ctx context.Context, q Querier, run RunID, ref StepRef, attempt int, at time.Time) (StepID, error)
	// SetStepAction records what an action step called (action, as its
	// workflow wrote it) and the connector's operation that served it
	// (servedBy, <connector>.<operation>).
	SetStepAction(ctx context.Context, q Querier, step StepID, action, servedBy string) error
	// WaitStep puts an inbox item in front of you and marks the step and
	// the run waiting.
	WaitStep(ctx context.Context, q Querier, run RunID, step StepID, attempt int, req InboxRequest, at time.Time) (InboxID, error)
	// Notify opens an inbox item without changing the step's or the run's
	// status: an InboxNotice, or an InboxDecision a route step asks while it
	// keeps handling events (its timeout).
	Notify(ctx context.Context, q Querier, run RunID, step StepID, attempt int, req InboxRequest, at time.Time) (InboxID, error)
	// RequestCleanup opens an InboxCleanup item on an ended run; a run
	// that's active is ErrNotAllowed. AnswerItem takes its answer even
	// though the run has ended.
	RequestCleanup(ctx context.Context, q Querier, run RunID, req InboxRequest, at time.Time) (InboxID, error)
	// DeleteRun deletes an ended run's rows: its steps, events, inbox
	// items and the rest. Trigger decisions and work items that name
	// it stay, without the name. A run that's active is ErrNotAllowed.
	DeleteRun(ctx context.Context, q Querier, run RunID) error
	// WaitForEvents marks a route step and its run waiting for events, and
	// records what it waits for, so the poller watches it and the router
	// delivers to it. Calling it again after a
	// child ran marks it waiting again.
	WaitForEvents(ctx context.Context, q Querier, w RouteWait, attempt int, at time.Time) error
	// HandleEvent marks a waiting route step and its run running again,
	// while a child handles what arrived (note, in words).
	HandleEvent(ctx context.Context, q Querier, run RunID, step StepID, attempt int, note string, at time.Time) error
	SkipWait(ctx context.Context, q Querier, run RunID, step StepID, attempt int, skip SkippedWait, at time.Time) error
	// EndRouteWait records that the run's route step no longer waits.
	// EndRun does it too.
	EndRouteWait(ctx context.Context, q Querier, run RunID, at time.Time) error
	// AnswerItem records your answer to an open inbox item. It fails with
	// ErrAlreadyAnswered if the item isn't open.
	AnswerItem(ctx context.Context, q Querier, item InboxID, answer json.RawMessage, at time.Time) error
	// DismissItem closes an open item that needs no answer: a failed run's,
	// once you've seen it. Items that wait for an answer can't be
	// dismissed (ErrNotAllowed).
	DismissItem(ctx context.Context, q Querier, item InboxID, at time.Time) error
	// QueueStep records a running attempt that waits to go on, for a
	// reason such as "waiting for an agent slot": the step is queued, its
	// time counts as queued, and its marker is cleared, since nothing runs.
	QueueStep(ctx context.Context, q Querier, run RunID, step StepID, attempt int, reason string, at time.Time) error
	// UnqueueStep records that the attempt goes on: running again, with
	// its marker.
	UnqueueStep(ctx context.Context, q Querier, run RunID, step StepID, attempt int, at time.Time) error
	// ResumeStep resumes a waiting step once its inbox item is answered.
	// It answers the item too if it's still open.
	ResumeStep(ctx context.Context, q Querier, run RunID, step StepID, attempt int, item InboxID, answer json.RawMessage, at time.Time) error
	// FailAttempt records a failed attempt that will be retried at retryAt.
	FailAttempt(ctx context.Context, q Querier, run RunID, step StepID, attempt int, f Failure, retryAt time.Time, at time.Time) error
	// InterruptStep records an attempt cut off by a crash or shutdown, and
	// opens an inbox item for it.
	InterruptStep(ctx context.Context, q Querier, run RunID, step StepID, attempt int, at time.Time) (InboxID, error)
	SucceedStep(ctx context.Context, q Querier, run RunID, step StepID, attempt int, output json.RawMessage, usage json.RawMessage, at time.Time) error
	FailStep(ctx context.Context, q Querier, run RunID, step StepID, attempt int, f Failure, at time.Time) error
	SkipStep(ctx context.Context, q Querier, run RunID, step StepID, attempt int, output json.RawMessage, reason string, at time.Time) error
	// EndRun records how a run ended. Steps and attempts still open take
	// the run's status, open spans and inbox items are closed, markers are
	// cleared, its route step stops waiting, and the work items it owns
	// close. From then on, writes to the run fail with ErrRunEnded.
	EndRun(ctx context.Context, q Querier, run RunID, end RunEnd, at time.Time) error
	// RetryFrom reopens an ended run (failed, aborted or cancelled) to run
	// again from step: that step and every step after it become
	// superseded, the steps around it are running again, and the run is
	// queued. The work items it owns
	// open again.
	RetryFrom(ctx context.Context, q Querier, run RunID, step StepID, at time.Time) error

	// MarkStarted and ClearMarker bracket the execution of an attempt. A
	// marker still present after a restart means the attempt was cut off.
	MarkStarted(ctx context.Context, q Querier, step StepID, attempt int, at time.Time) error
	// RecordCommit records the workspace commit an attempt ended at.
	RecordCommit(ctx context.Context, q Querier, run RunID, step StepID, attempt int, commit string, at time.Time) error
	ClearMarker(ctx context.Context, q Querier, step StepID, attempt int) error
	// StopMarkers records that the markers left now were cut off by a
	// planned stop, not a crash.
	StopMarkers(ctx context.Context, q Querier) error
	// RecordResource records a resource a run created
	// one, by URL, replaces the earlier record's step, title and URL.
	RecordResource(ctx context.Context, q Querier, r Resource, at time.Time) error
	// RecordFile records a file a step created. Its bytes are in the artifacts already. It
	// returns the file's id.
	RecordFile(ctx context.Context, q Querier, f File, at time.Time) (int64, error)
}

// File is a file a step created, such as a screenshot or a report. Its
// bytes are kept with the step's attempt (Artifacts.OpenFile).
type File struct {
	ID      int64
	Run     RunID
	Step    StepID
	Attempt int
	// Name is its file name in the artifacts.
	Name  string
	Title string
	// Type is its MIME type, such as image/png.
	Type      string
	Size      int64
	CreatedAt time.Time
}

// Resource is a resource a run created, such as the PR an action opened.
type Resource struct {
	Run RunID
	// Step is the step that made it.
	Step StepID
	// Ref is its reference in its connector's form, such as
	// github:acme/billing#481; empty for one only a URL names.
	Ref   string
	Title string
	// URL is an https link to it.
	URL       string
	CreatedAt time.Time
	// WorkItem is the run's work item, when read; empty if it has none.
	WorkItem string
}

// ResourceFilter selects resources created: those of the runs, and those
// of the runs on the work items. Empty selects none.
type ResourceFilter struct {
	Runs      []RunID
	WorkItems []string
}

// NewRun is a run being created.
type NewRun struct {
	ID         RunID
	Project    string
	Workflow   string
	WorkflowID string
	Inputs     json.RawMessage
	// Definition is the frozen run definition, opaque to the Store.
	Definition json.RawMessage
	// Versions maps each workflow, shared step and agent file used to the
	// content hash of its accepted version.
	Versions map[string]string
	// WorkItem is the key of the work item the run works on, or empty.
	WorkItem string
	// Trigger is the id of the trigger that started the run, or empty
	// for a manual start.
	Trigger string
	At      time.Time
}

// StepRef locates a step in a run's tree.
type StepRef struct {
	// Parent is the uses or branch step that runs this one, or 0 at the top.
	Parent StepID
	// Round is the parent's repeat round, or 0 when not repeated.
	Round    int
	Workflow string
	// StepID is the step's id in its workflow. A step written in a branch
	// case is "<branch id>.case<N>". Core's own preparation step is
	// "prepare", kind "prepare".
	StepID string
	Kind   string
	// Head is the workspace's commit when the step started, or empty
	// before there is a workspace. Recorded on the step's first attempt.
	Head string
}

// InboxRequest is what a waiting step asks of you.
type InboxRequest struct {
	Kind  string // InboxQuestion or InboxDecision
	Title string
	Body  json.RawMessage
}

// Failure describes a failed attempt or step.
type Failure struct {
	Error string
	Usage json.RawMessage
}

// RunEnd is how a run ended.
type RunEnd struct {
	Status     string // RunSucceeded, RunFailed, RunAborted or RunCancelled
	Outcome    string
	FailedStep StepID
	Error      string
	// Why says in a few words why it failed, when that's known. The failed
	// run's inbox item has it in its title, and Error in its body.
	Why string
}

// ReadModel answers the GUI's and the API's questions. It never writes.
type ReadModel interface {
	Run(ctx context.Context, id RunID) (Run, error)
	Runs(ctx context.Context, f RunFilter) ([]Run, error)
	WorkflowRunCounts(ctx context.Context, project string) (map[string]int, error)
	Definition(ctx context.Context, id RunID) (Definition, error)
	Steps(ctx context.Context, id RunID) ([]Step, error)
	Attempts(ctx context.Context, step StepID) ([]Attempt, error)
	// Usage is the agent usage of all a run's attempts, summed;
	// empty when none was reported.
	Usage(ctx context.Context, id RunID) (json.RawMessage, error)
	Spans(ctx context.Context, id RunID) ([]Span, error)
	// Events returns a run's events in order.
	Events(ctx context.Context, id RunID) ([]Event, error)
	SkippedWaits(ctx context.Context, run RunID) ([]SkippedWait, error)
	StepEvents(ctx context.Context, step StepID) ([]Event, error)
	// Since returns events of every run after the given event id, in
	// order, for the live stream.
	Since(ctx context.Context, afterID int64, limit int) ([]Event, error)
	// LastEventID returns the id of the newest event, or 0: where a live
	// stream starts when you read a snapshot first.
	LastEventID(ctx context.Context) (int64, error)
	Inbox(ctx context.Context, f InboxFilter) ([]InboxItem, error)
	// WorkflowHealth returns what was recorded about each workflow at the
	// last check.
	WorkflowHealth(ctx context.Context) ([]WorkflowHealth, error)
	// Markers returns the markers left behind, for recovery on startup.
	Markers(ctx context.Context) ([]Marker, error)

	// Cursor returns where a watch's last poll left off, or nil.
	Cursor(ctx context.Context, scope, watch string) (json.RawMessage, error)
	// ConnectorEvent returns a stored event.
	ConnectorEvent(ctx context.Context, scope, id string) (ConnectorEvent, error)
	// ConnectorEvents returns stored events, newest first.
	ConnectorEvents(ctx context.Context, f ConnectorEventFilter) ([]ConnectorEvent, error)
	CountConnectorEvents(ctx context.Context, f ConnectorEventFilter) (int, error)
	// Decisions returns what the triggers did with an event.
	Decisions(ctx context.Context, scope, eventID string) ([]Decision, error)
	// TriggerDecisions returns a trigger's latest decisions, newest first.
	TriggerDecisions(ctx context.Context, trigger string, limit int) ([]Decision, error)
	// RunDecision returns the decision that started a run; ErrNotFound
	// for a run started by hand.
	RunDecision(ctx context.Context, run RunID) (Decision, error)
	WorkItem(ctx context.Context, key string) (WorkItem, error)
	// WorkItems returns the work items the filter selects, oldest first.
	WorkItems(ctx context.Context, f WorkItemFilter) ([]WorkItem, error)
	// RouteWaits returns the route steps waiting now, oldest first.
	RouteWaits(ctx context.Context) ([]RouteWait, error)
	// Resources returns the resources the filter's runs created, in the
	// order they were first recorded.
	Resources(ctx context.Context, f ResourceFilter) ([]Resource, error)
	// Files returns the files the runs created, oldest first.
	Files(ctx context.Context, runs []RunID) ([]File, error)
}

// RouteWait is a run's route step waiting for events on its work item.
type RouteWait struct {
	Run  RunID
	Step StepID
	// Project is the run's project id.
	Project  string
	WorkItem string
	// Events are the event types its cases name: connectors' own or
	// interfaces'.
	Events    []string
	StartedAt time.Time
	// Agent is set for an agent's wait_for: it
	// waits for Events on Links, or for a time, and says why in Reason.
	// Without it, the wait is a route step's, on its work item's links.
	Agent  bool
	Links  []string
	Reason string
	// Conditions are an agent's: the wait ends when an event meets one.
	Conditions []WaitCondition
	// RunValues are the run's values (run.base) a condition's If reads.
	RunValues map[string]any
}

// SkippedWait records a decision to continue without these resources.
type SkippedWait struct {
	Step   StepID   `json:"-"`
	Reason string   `json:"reason"`
	Links  []string `json:"links"`
}

// WaitCondition is one condition of an agent's wait.
type WaitCondition struct {
	// Event is an event type, a connector's own or an interface's.
	Event string `json:"event"`
	// On are the references and web addresses of the resource the event
	// is about. An event about a resource that a work item links together
	// with one of them counts too.
	On []string `json:"on"`
	If string   `json:"if,omitempty"`
}

// WorkItemFilter selects work items. Empty fields match everything.
type WorkItemFilter struct {
	Project string
	Status  string
	// Link selects the work items that have this link.
	Link string
}

// Run is a run as the read model has it.
type Run struct {
	ID         RunID
	Project    string
	Workflow   string
	Status     string
	Outcome    string
	FailedStep StepID
	Error      string
	Inputs     json.RawMessage
	WorkItem   string
	Trigger    string
	CreatedAt  time.Time
	StartedAt  time.Time
	EndedAt    time.Time
}

// RunFilter selects runs. Empty fields match everything.
type RunFilter struct {
	Project  string
	Workflow string
	Status   string
	WorkItem string
	Limit    int
}

// Definition is what a run was frozen with.
type Definition struct {
	Definition json.RawMessage
	Versions   map[string]string
}

// Step is a step of a run.
type Step struct {
	ID        StepID
	Parent    StepID
	Round     int
	Workflow  string
	StepID    string
	Kind      string
	Status    string
	Attempts  int
	NextTryAt time.Time
	Output    json.RawMessage
	Error     string
	StartedAt time.Time
	EndedAt   time.Time
	// Head is the workspace's commit when the step started.
	Head string
	// Action is what an action step called, as its workflow wrote it
	// (tracker.ticket.get), and ServedBy the connector's operation that
	// served it (jira.issue.get). Empty for other steps.
	Action   string
	ServedBy string
	// SkippedWaits lists the reasons for waits the human chose to skip.
	SkippedWaits []string
}

// Attempt is one try of a step.
type Attempt struct {
	Step      StepID
	Attempt   int
	Status    string
	Error     string
	Usage     json.RawMessage
	StartedAt time.Time
	EndedAt   time.Time
	// Commit is the workspace commit the attempt ended at, if it changed
	// files.
	Commit string
}

// Span is a segment of a run's timeline. Step is 0 for the run's own
// queued time; EndedAt is zero while the span is open.
type Span struct {
	Step      StepID
	Attempt   int
	Kind      string
	StartedAt time.Time
	EndedAt   time.Time
}

// Event is an entry of a run's event log.
type Event struct {
	ID      int64
	Run     RunID
	Seq     int
	At      time.Time
	Type    string
	Step    StepID
	Attempt int
	Data    json.RawMessage
}

// InboxFilter selects inbox items. Empty fields match everything.
type InboxFilter struct {
	Run    RunID
	Status string
}

// InboxItem is something waiting for you.
type InboxItem struct {
	ID         InboxID
	Run        RunID
	Step       StepID
	Attempt    int
	Kind       string
	Title      string
	Body       json.RawMessage
	Status     string
	Answer     json.RawMessage
	CreatedAt  time.Time
	AnsweredAt time.Time
}

// Marker is an attempt that started and hasn't finished.
type Marker struct {
	Run       RunID
	Step      StepID
	Attempt   int
	StartedAt time.Time
	// Stopped says a planned stop cut it off, not a crash.
	Stopped bool
}

// Artifacts stores a run's large files on disk, under
// runs/<run>/steps/<step>/<attempt>/<name>.
type Artifacts interface {
	// Path returns where a file is, whether or not it exists.
	Path(run RunID, step StepID, attempt int, name string) (string, error)
	// Create creates or truncates a file.
	Create(run RunID, step StepID, attempt int, name string) (io.WriteCloser, error)
	// Append opens a file for appending, creating it if needed.
	Append(run RunID, step StepID, attempt int, name string) (io.WriteCloser, error)
	Open(run RunID, step StepID, attempt int, name string) (io.ReadCloser, error)
	// CreateFile creates or truncates a file a step created, kept under
	// <attempt>/files/<name>.
	CreateFile(run RunID, step StepID, attempt int, name string) (io.WriteCloser, error)
	// OpenFile opens a file a step created, for reading.
	OpenFile(run RunID, step StepID, attempt int, name string) (io.ReadSeekCloser, error)
	// RemoveRun deletes a run's files.
	RemoveRun(run RunID) error
}

// TriggerWriter records what the router needs:
// events from connectors, cursors, work items and trigger decisions. Like
// Writer, every method writes in the caller's transaction, q.
type TriggerWriter interface {
	// SaveEvent stores an event unless one with the same scope and id is
	// stored already, and reports whether it was new.
	SaveEvent(ctx context.Context, q Querier, e ConnectorEvent) (bool, error)
	// SaveCursor records where a watch's poll left off.
	SaveCursor(ctx context.Context, q Querier, scope, watch string, cursor json.RawMessage, at time.Time) error
	// EnsureWorkItem returns the work item with the key, creating it from
	// w if there is none and create is set. Without create, a missing
	// work item is ErrNotFound.
	EnsureWorkItem(ctx context.Context, q Querier, w WorkItem, create bool) (WorkItem, error)
	// LinkWorkItem adds links to a work item, keeping the ones it has.
	// ErrNotFound if there's no work item with the key.
	LinkWorkItem(ctx context.Context, q Querier, key string, links []string, at time.Time) error
	// CloseWorkItem closes a work item; closing a closed one does
	// nothing.
	CloseWorkItem(ctx context.Context, q Querier, key string, at time.Time) error
	// SetWorkItemBranch records the branch a work item's PR is on.
	SetWorkItemBranch(ctx context.Context, q Querier, key, branch string) error
	// SetRunWorkItem gives a run that has none a work item.
	SetRunWorkItem(ctx context.Context, q Querier, run RunID, key string) error
	// SetWorkItemOwner makes run the work item's owner, whose end closes
	// it, unless it has one.
	SetWorkItemOwner(ctx context.Context, q Querier, key string, run RunID) error
	// RecordDecision records what a trigger did with an event. The first
	// decision stands: recording another for the same trigger and event
	// does nothing.
	RecordDecision(ctx context.Context, q Querier, d Decision) error
}

// ConnectorEvent is an event a connector reported, as stored. Its payload
// is untrusted.
type ConnectorEvent struct {
	// Scope is the connector scope that reported it.
	Scope      string
	ID         string
	Type       string
	Resource   string
	OccurredAt time.Time
	Links      []string
	Payload    json.RawMessage
	ReceivedAt time.Time
	// Watches are the ids of the watches that reported it; empty means
	// every trigger on its type gets it.
	Watches []string
}

// ConnectorEventFilter selects events. Empty fields match everything.
type ConnectorEventFilter struct {
	Scope string
	// Connector matches every scope of a connector.
	Connector string
	Type      string
	// Since keeps events received at or after it.
	Since  time.Time
	Limit  int
	Offset int
}

// Decision outcomes.
const (
	DecisionStarted = "started"
	DecisionSkipped = "skipped"
	// DecisionDelivered: the event went to a run's route step waiting for
	// it, so no trigger saw it. Its Trigger is "run:<run id>".
	DecisionDelivered = "delivered"
)

// Decision is what a trigger did with an event.
type Decision struct {
	Trigger string
	Scope   string
	EventID string
	Outcome string // DecisionStarted, DecisionSkipped or DecisionDelivered
	// Reason says why it skipped, in words.
	Reason    string
	Run       RunID
	WorkItem  string
	DecidedAt time.Time
	// Checks are every check the trigger made, in order, as JSON (Core's
	// []core.Check); nil for older decisions and delivered ones.
	Checks json.RawMessage
}

// Work item statuses.
const (
	WorkItemOpen   = "open"
	WorkItemClosed = "closed"
)

// WorkItem is the thing runs work on, such as a ticket. Its runs are the
// runs whose WorkItem is its key.
type WorkItem struct {
	Key string
	// Project is the project its runs are in; empty for one made before
	// work items had projects.
	Project string
	// Source is what created it, such as the event type, or "run" for
	// one a run made when it opened a PR.
	Source string
	Links  []string
	// LinkedAt is when each link was added. A link missing from it, as
	// in work items made before it was kept, counts from CreatedAt.
	LinkedAt map[string]time.Time
	// Branch is the branch its PR is on, which runs with a work_item
	// workspace continue; empty until a run opens a PR.
	Branch string
	// OwnerRun is the run whose end closes it; empty for one no run made,
	// which stays open until you close it.
	OwnerRun  RunID
	Status    string
	CreatedAt time.Time
	ClosedAt  time.Time
}

// WorkflowHealth is what Minimill remembers about a workflow from its last
// check at startup: whether it loaded, and the hash of its files. If the
// files are the same and it no longer loads, Minimill changed.
type WorkflowHealth struct {
	// Project is the project id; ID is the workflow id.
	Project string
	ID      string
	// Name is the workflow name when it was checked.
	Name   string
	Hash   string
	Loaded bool
	// Notice is what is wrong, with the changelog explanation, while the
	// workflow notice in the inbox is open; empty when there is none.
	Notice string
	// NoticeAt is when the notice opened.
	NoticeAt time.Time
}
