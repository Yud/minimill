package api

import (
	"encoding/json"
	"time"

	"github.com/Yud/minimill/internal/contracts/store"
)

// The API's JSON shapes: the read model's records with snake_case names,
// and empty values left out. Times are RFC 3339.

type runJSON struct {
	ID string `json:"id"`
	// Project is the project's id; a run from before projects had ids,
	// of a project that's since removed, has its name.
	Project string `json:"project"`
	// ProjectName is the project's name now, empty if it's removed.
	ProjectName string          `json:"project_name,omitempty"`
	Workflow    string          `json:"workflow"`
	Status      string          `json:"status"`
	Outcome     string          `json:"outcome,omitempty"`
	FailedStep  int64           `json:"failed_step,omitempty"`
	Error       string          `json:"error,omitempty"`
	Inputs      json.RawMessage `json:"inputs,omitempty"`
	WorkItem    string          `json:"work_item,omitempty"`
	Trigger     string          `json:"trigger,omitempty"`
	CreatedAt   *time.Time      `json:"created_at,omitempty"`
	StartedAt   *time.Time      `json:"started_at,omitempty"`
	EndedAt     *time.Time      `json:"ended_at,omitempty"`
	// WaitingFor is the run a queued run waits for, if any.
	WaitingFor *waitingJSON `json:"waiting_for,omitempty"`
	// CurrentStep is the step id a running or waiting run is on, in the
	// runs list.
	CurrentStep string `json:"current_step,omitempty"`
	// RouteWait is what it waits for, while it waits for events and not
	// for you.
	RouteWait *routeWaitJSON `json:"route_wait,omitempty"`
	// Resources are the resources it created.
	Resources []resourceJSON `json:"resources,omitempty"`
	// Files are the files its steps created.
	Files []fileJSON `json:"files,omitempty"`
}

// resourceJSON is a resource a run created.
type resourceJSON struct {
	Ref   string `json:"ref,omitempty"`
	Title string `json:"title"`
	URL   string `json:"url"`
	// Step is the step that made it.
	Step int64 `json:"step"`
	// Run is the run that made it, for a work item's resources.
	Run string `json:"run,omitempty"`
}

func toResource(r store.Resource) resourceJSON {
	return resourceJSON{Ref: r.Ref, Title: r.Title, URL: r.URL, Step: int64(r.Step)}
}

func toRun(r store.Run) runJSON {
	return runJSON{
		ID: string(r.ID), Project: r.Project, Workflow: r.Workflow, Status: r.Status,
		Outcome: r.Outcome, FailedStep: int64(r.FailedStep), Error: r.Error,
		Inputs: raw(r.Inputs), WorkItem: r.WorkItem, Trigger: r.Trigger, CreatedAt: when(r.CreatedAt), StartedAt: when(r.StartedAt), EndedAt: when(r.EndedAt),
	}
}

type stepJSON struct {
	ID        int64           `json:"id"`
	Parent    int64           `json:"parent,omitempty"`
	Round     int             `json:"round,omitempty"`
	Workflow  string          `json:"workflow"`
	StepID    string          `json:"step_id"`
	Kind      string          `json:"kind"`
	Status    string          `json:"status"`
	Attempts  int             `json:"attempts"`
	NextTryAt *time.Time      `json:"next_try_at,omitempty"`
	Output    json.RawMessage `json:"output,omitempty"`
	Error     string          `json:"error,omitempty"`
	StartedAt *time.Time      `json:"started_at,omitempty"`
	EndedAt   *time.Time      `json:"ended_at,omitempty"`
	Head      string          `json:"head,omitempty"`
	// Action is what an action step called, as written; ServedBy, the
	// connector's operation that served it.
	Action   string `json:"action,omitempty"`
	ServedBy string `json:"served_by,omitempty"`
	// SkippedWaits lists the reasons for waits the human chose to skip.
	SkippedWaits []string `json:"skipped_waits,omitempty"`
}

func toStep(s store.Step) stepJSON {
	return stepJSON{
		SkippedWaits: s.SkippedWaits,
		ID:           int64(s.ID), Parent: int64(s.Parent), Round: s.Round, Workflow: s.Workflow,
		StepID: s.StepID, Kind: s.Kind, Status: s.Status, Attempts: s.Attempts,
		NextTryAt: when(s.NextTryAt), Output: raw(s.Output), Error: s.Error,
		StartedAt: when(s.StartedAt), EndedAt: when(s.EndedAt), Head: s.Head,
		Action: s.Action, ServedBy: s.ServedBy,
	}
}

type attemptJSON struct {
	Step      int64           `json:"step"`
	Attempt   int             `json:"attempt"`
	Status    string          `json:"status"`
	Error     string          `json:"error,omitempty"`
	Usage     json.RawMessage `json:"usage,omitempty"`
	StartedAt *time.Time      `json:"started_at,omitempty"`
	EndedAt   *time.Time      `json:"ended_at,omitempty"`
	Commit    string          `json:"commit,omitempty"`
}

func toAttempt(a store.Attempt) attemptJSON {
	return attemptJSON{
		Step: int64(a.Step), Attempt: a.Attempt, Status: a.Status, Error: a.Error,
		Usage: raw(a.Usage), StartedAt: when(a.StartedAt), EndedAt: when(a.EndedAt), Commit: a.Commit,
	}
}

type spanJSON struct {
	Step      int64      `json:"step,omitempty"`
	Attempt   int        `json:"attempt,omitempty"`
	Kind      string     `json:"kind"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
}

func toSpan(s store.Span) spanJSON {
	return spanJSON{Step: int64(s.Step), Attempt: s.Attempt, Kind: s.Kind, StartedAt: when(s.StartedAt), EndedAt: when(s.EndedAt)}
}

type eventJSON struct {
	ID      int64           `json:"id"`
	Run     string          `json:"run"`
	Seq     int             `json:"seq"`
	At      time.Time       `json:"at"`
	Type    string          `json:"type"`
	Step    int64           `json:"step,omitempty"`
	Attempt int             `json:"attempt,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func toEvent(e store.Event) eventJSON {
	return eventJSON{ID: e.ID, Run: string(e.Run), Seq: e.Seq, At: e.At, Type: e.Type, Step: int64(e.Step), Attempt: e.Attempt, Data: raw(e.Data)}
}

type itemJSON struct {
	ID         int64           `json:"id"`
	Run        string          `json:"run"`
	Step       int64           `json:"step,omitempty"`
	Attempt    int             `json:"attempt,omitempty"`
	Kind       string          `json:"kind"`
	Title      string          `json:"title"`
	Body       json.RawMessage `json:"body,omitempty"`
	Status     string          `json:"status"`
	Answer     json.RawMessage `json:"answer,omitempty"`
	CreatedAt  *time.Time      `json:"created_at,omitempty"`
	AnsweredAt *time.Time      `json:"answered_at,omitempty"`
}

func toItem(it store.InboxItem) itemJSON {
	return itemJSON{
		ID: int64(it.ID), Run: string(it.Run), Step: int64(it.Step), Attempt: it.Attempt,
		Kind: it.Kind, Title: it.Title, Body: raw(it.Body), Status: it.Status,
		Answer: raw(it.Answer), CreatedAt: when(it.CreatedAt), AnsweredAt: when(it.AnsweredAt),
	}
}

func mapAll[T, U any](in []T, f func(T) U) []U {
	out := make([]U, len(in))
	for i, v := range in {
		out[i] = f(v)
	}
	return out
}

// raw leaves out empty JSON, which can't be encoded as a RawMessage.
func raw(b json.RawMessage) json.RawMessage {
	if len(b) == 0 {
		return nil
	}
	return b
}

func when(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// waitConditionJSON is one condition of an agent's wait.
type waitConditionJSON struct {
	Event string   `json:"event"`
	On    []string `json:"on"`
	If    string   `json:"if,omitempty"`
}

// waitConditions is an agent's conditions as the API shows them.
func waitConditions(in []store.WaitCondition) []waitConditionJSON {
	var out []waitConditionJSON
	for _, c := range in {
		out = append(out, waitConditionJSON{Event: c.Event, On: c.On, If: c.If})
	}
	return out
}

// routeWaitJSON is a route step waiting for events on its work item.
type routeWaitJSON struct {
	Step     int64    `json:"step"`
	WorkItem string   `json:"work_item"`
	Links    []string `json:"links,omitempty"`
	Events   []string `json:"events"`
	// Reason is what an agent waits for, when its wait_for paused the run.
	Reason string `json:"reason,omitempty"`
	// Conditions are an agent's: each an event and the resource it is about.
	Conditions []waitConditionJSON `json:"conditions,omitempty"`
	// Since is when it first waited.
	Since *time.Time `json:"since,omitempty"`
}
