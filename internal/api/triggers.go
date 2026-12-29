package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	configc "github.com/Yud/minimill/internal/contracts/config"
	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
)

// Connectors and triggers.

// Triggers is what Core tells about connectors, their events and
// triggers.
type Triggers interface {
	Connectors(ctx context.Context) ([]corec.ConnectorSummary, error)
	Connector(ctx context.Context, name, project string) (corec.ConnectorDetail, error)
	// AgentTools are the sources of tools an agent can have in a project.
	AgentTools(ctx context.Context, project string) ([]corec.AgentToolGroup, error)
	PollNow(name string)
	CheckTrigger(ctx context.Context, t configc.Trigger) (corec.TriggerCheck, error)
	TestTrigger(ctx context.Context, t configc.Trigger, changed []string) (corec.TriggerTest, error)
	RunCurrent(ctx context.Context, t configc.Trigger, events []string) ([]string, error)
}

func (s *Server) triggerRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/projects/{project}/agent-tools", s.agentTools)
	m.HandleFunc("GET /api/connectors", s.connectors)
	m.HandleFunc("GET /api/connectors/{name}", s.connector)
	m.HandleFunc("POST /api/connectors/{name}/poll", s.pollConnector)
	m.HandleFunc("GET /api/connector-events", s.connectorEvents)
	m.HandleFunc("GET /api/triggers", s.triggers)
	m.HandleFunc("POST /api/triggers", s.createTrigger)
	m.HandleFunc("POST /api/triggers/check", s.checkTrigger)
	m.HandleFunc("POST /api/triggers/test", s.testTrigger)
	m.HandleFunc("PUT /api/triggers/{id}", s.saveTrigger)
	m.HandleFunc("DELETE /api/triggers/{id}", s.deleteTrigger)
	m.HandleFunc("POST /api/triggers/{id}/enable", s.enableTrigger)
	m.HandleFunc("GET /api/triggers/{id}/current", s.currentTickets)
	m.HandleFunc("POST /api/triggers/{id}/run-current", s.runCurrent)
	m.HandleFunc("GET /api/triggers/{id}/decisions", s.triggerDecisions)
}

// triggersOK answers 501 when the server has no Triggers.
func (s *Server) triggersOK(w http.ResponseWriter) bool {
	if s.o.Triggers == nil {
		writeError(w, http.StatusNotImplemented, "triggers aren't available")
		return false
	}
	return true
}

func (s *Server) connectors(w http.ResponseWriter, r *http.Request) {
	if !s.triggersOK(w) {
		return
	}
	list, err := s.o.Triggers.Connectors(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"connectors": list})
}

// agentTools lists the tools an agent can have in a project, for the
// agent's page.
func (s *Server) agentTools(w http.ResponseWriter, r *http.Request) {
	if !s.triggersOK(w) {
		return
	}
	groups, err := s.o.Triggers.AgentTools(r.Context(), r.PathValue("project"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, orEmpty(groups))
}

func (s *Server) connector(w http.ResponseWriter, r *http.Request) {
	if !s.triggersOK(w) {
		return
	}
	name := r.PathValue("name")
	d, err := s.o.Triggers.Connector(r.Context(), name, r.URL.Query().Get("project"))
	if err != nil {
		s.fail(w, err)
		return
	}
	// Its triggers: on its own events, or on the interface events they
	// implement.
	events := map[string]bool{}
	for i, e := range d.Events {
		d.Events[i].NoKey = noKey(e.PayloadSchema)
		events[e.Type] = true
		if e.Interface != "" {
			events[e.Interface] = true
		}
	}
	var mine []configc.Trigger
	for _, t := range s.o.Config.Triggers() {
		if events[t.On.Event] {
			mine = append(mine, t)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"connector": d, "triggers": orEmpty(mine)})
}

func (s *Server) pollConnector(w http.ResponseWriter, r *http.Request) {
	if !s.triggersOK(w) {
		return
	}
	s.o.Triggers.PollNow(r.PathValue("name"))
	writeJSON(w, http.StatusAccepted, map[string]any{})
}

// connectorEvent is an event with what each trigger did with it.
type connectorEvent struct {
	corec.Event
	Decisions []decision `json:"decisions"`
}

type decision struct {
	Trigger  string `json:"trigger"`
	Outcome  string `json:"outcome"`
	Reason   string `json:"reason,omitempty"`
	Run      string `json:"run,omitempty"`
	WorkItem string `json:"work_item,omitempty"`
	// Checks are every check the trigger made; a decision from before
	// checks were kept, or a delivery, has none.
	Checks json.RawMessage `json:"checks,omitempty"`
}

func (s *Server) connectorEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.ConnectorEventFilter{Connector: q.Get("connector"), Type: q.Get("type"), Limit: 50}
	if l := q.Get("limit"); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n <= 0 || n > 500 {
			writeError(w, http.StatusBadRequest, "limit must be a whole number from 1 to 500")
			return
		}
		f.Limit = n
	}
	page := 0
	if raw := q.Get("page"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "page must be a positive whole number")
			return
		}
		page = n
	}
	if ref := q.Get("project"); ref != "" {
		if f.Connector == "" {
			writeError(w, http.StatusBadRequest, "connector is required with project")
			return
		}
		p, ok := s.project(ref)
		if !ok {
			writeError(w, http.StatusNotFound, "no project "+ref)
			return
		}
		settings, err := s.o.Config.Settings(p.Path)
		if err != nil {
			s.fail(w, err)
			return
		}
		c, ok := settings.Connectors[f.Connector]
		if !ok || p.Broken != "" {
			writeJSON(w, http.StatusOK, map[string]any{"events": []connectorEvent{}, "total": 0, "page": 1})
			return
		}
		f.Scope = f.Connector + "@" + string(c.Scope)
		f.Connector = ""
	}
	response := map[string]any{}
	if page > 0 {
		total, err := s.o.Read.CountConnectorEvents(r.Context(), f)
		if err != nil {
			s.fail(w, err)
			return
		}
		page = min(page, 1+max(0, total-1)/f.Limit)
		f.Offset = (page - 1) * f.Limit
		response["total"], response["page"] = total, page
	}
	evs, err := s.o.Read.ConnectorEvents(r.Context(), f)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := make([]connectorEvent, 0, len(evs))
	for _, e := range evs {
		ds, err := s.o.Read.Decisions(r.Context(), e.Scope, e.ID)
		if err != nil {
			s.fail(w, err)
			return
		}
		ce := connectorEvent{Event: corec.Event{Scope: e.Scope, ID: e.ID, Type: e.Type, Resource: e.Resource, OccurredAt: e.OccurredAt,
			ReceivedAt: e.ReceivedAt, Links: e.Links, Payload: e.Payload}, Decisions: []decision{}}
		for _, d := range ds {
			ce.Decisions = append(ce.Decisions, decision{Trigger: d.Trigger, Outcome: d.Outcome, Reason: d.Reason, Run: string(d.Run), WorkItem: d.WorkItem, Checks: d.Checks})
		}
		out = append(out, ce)
	}
	response["events"] = out
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) triggers(w http.ResponseWriter, r *http.Request) {
	v, err := s.o.Config.TriggersVersion()
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"version": v, "triggers": orEmpty(s.o.Config.Triggers())})
}

// triggerEdit is a trigger to save, with the version of the file you read.
type triggerEdit struct {
	Trigger configc.Trigger `json:"trigger"`
	Version string          `json:"version"`
	// Restore, on create, keeps the trigger's id: undoing a delete.
	Restore bool `json:"restore,omitempty"`
}

func (s *Server) createTrigger(w http.ResponseWriter, r *http.Request) {
	var e triggerEdit
	if !decode(w, r, &e) {
		return
	}
	if !e.Restore {
		e.Trigger.ID = ""
	}
	s.writeTrigger(w, r, e)
}

func (s *Server) saveTrigger(w http.ResponseWriter, r *http.Request) {
	var e triggerEdit
	if !decode(w, r, &e) {
		return
	}
	e.Trigger.ID = r.PathValue("id")
	e.Restore = false
	s.writeTrigger(w, r, e)
}

// writeTrigger checks a trigger against its connector, then saves it,
// which checks it against its workflow.
func (s *Server) writeTrigger(w http.ResponseWriter, r *http.Request, e triggerEdit) {
	if s.o.Triggers != nil {
		c, err := s.o.Triggers.CheckTrigger(r.Context(), s.withRepo(e.Trigger))
		if err != nil {
			s.fail(w, err)
			return
		}
		if len(c.Problems) > 0 {
			s.fail(w, checkProblems(c.Problems))
			return
		}
	}
	save := s.o.Config.SaveTrigger
	if e.Restore {
		save = s.o.Config.RestoreTrigger
	}
	saved, err := save(e.Trigger, e.Version)
	if err != nil {
		s.fail(w, err)
		return
	}
	v, err := s.o.Config.TriggersVersion()
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"trigger": saved, "version": v})
}

func (s *Server) deleteTrigger(w http.ResponseWriter, r *http.Request) {
	s.done(w, s.o.Config.DeleteTrigger(r.PathValue("id"), r.URL.Query().Get("version")))
}

// enableTrigger turns a trigger on or off. To also run the tickets that
// match now, the GUI lists them (currentTickets) and runs the ones you
// choose (runCurrent).
func (s *Server) enableTrigger(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled bool   `json:"enabled"`
		Version string `json:"version"`
	}
	if !decode(w, r, &body) {
		return
	}
	id := r.PathValue("id")
	for _, t := range s.o.Config.Triggers() {
		if t.ID == id {
			t.Enabled = body.Enabled
			saved, err := s.o.Config.SaveTrigger(t, body.Version)
			if err != nil {
				s.fail(w, err)
				return
			}
			v, err := s.o.Config.TriggersVersion()
			if err != nil {
				s.fail(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"trigger": saved, "version": v})
			return
		}
	}
	s.fail(w, configc.ErrNotFound)
}

// triggerByID finds a trigger in the file, with its project's checkout.
func (s *Server) triggerByID(id string) (configc.Trigger, bool) {
	for _, t := range s.o.Config.Triggers() {
		if t.ID == id {
			return t, true
		}
	}
	return configc.Trigger{}, false
}

// currentTickets lists the tickets that match a trigger's query now, what
// each connector answered, and what the trigger would do with each, with
// every check: a dry run.
// changed pretends those fields changed on a "changed" event.
func (s *Server) currentTickets(w http.ResponseWriter, r *http.Request) {
	if !s.triggersOK(w) {
		return
	}
	t, ok := s.triggerByID(r.PathValue("id"))
	if !ok {
		s.fail(w, configc.ErrNotFound)
		return
	}
	res, err := s.o.Triggers.TestTrigger(r.Context(), t, splitList(r.URL.Query().Get("changed")))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// testTrigger is the same dry run for a trigger as the dialog has it,
// saved or not.
func (s *Server) testTrigger(w http.ResponseWriter, r *http.Request) {
	if !s.triggersOK(w) {
		return
	}
	var body struct {
		Trigger configc.Trigger `json:"trigger"`
		Changed []string        `json:"changed"`
	}
	if !decode(w, r, &body) {
		return
	}
	res, err := s.o.Triggers.TestTrigger(r.Context(), s.withRepo(body.Trigger), body.Changed)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// triggerDecisions lists a trigger's latest decisions on real events,
// newest first, each with its event and every check.
func (s *Server) triggerDecisions(w http.ResponseWriter, r *http.Request) {
	limit := 20
	if l := r.URL.Query().Get("limit"); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n <= 0 || n > 100 {
			writeError(w, http.StatusBadRequest, "limit must be a whole number from 1 to 100")
			return
		}
		limit = n
	}
	ds, err := s.o.Read.TriggerDecisions(r.Context(), r.PathValue("id"), limit)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := make([]corec.TriggerDecision, 0, len(ds))
	for _, d := range ds {
		td := corec.TriggerDecision{Outcome: d.Outcome, Reason: d.Reason, Run: string(d.Run), WorkItem: d.WorkItem, DecidedAt: d.DecidedAt, Checks: []corec.Check{}}
		if len(d.Checks) > 0 {
			if err := json.Unmarshal(d.Checks, &td.Checks); err != nil {
				s.fail(w, err)
				return
			}
		}
		e, err := s.o.Read.ConnectorEvent(r.Context(), d.Scope, d.EventID)
		switch {
		case err == nil:
			td.Event = &corec.Event{Scope: e.Scope, ID: e.ID, Type: e.Type, Resource: e.Resource, OccurredAt: e.OccurredAt,
				ReceivedAt: e.ReceivedAt, Links: e.Links, Payload: e.Payload, Watches: e.Watches}
		case !errors.Is(err, store.ErrNotFound):
			s.fail(w, err)
			return
		}
		out = append(out, td)
	}
	writeJSON(w, http.StatusOK, map[string]any{"decisions": out})
}

// splitList splits a comma-separated list, leaving out empty items.
func splitList(s string) []string {
	var out []string
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// runCurrent runs an enabled trigger on the tickets you chose, by their
// event ids from currentTickets.
func (s *Server) runCurrent(w http.ResponseWriter, r *http.Request) {
	if !s.triggersOK(w) {
		return
	}
	var body struct {
		Events []string `json:"events"`
	}
	if !decode(w, r, &body) {
		return
	}
	t, ok := s.triggerByID(r.PathValue("id"))
	if !ok {
		s.fail(w, configc.ErrNotFound)
		return
	}
	missing, err := s.o.Triggers.RunCurrent(r.Context(), t, body.Events)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"missing": orEmpty(missing)})
}

func (s *Server) checkTrigger(w http.ResponseWriter, r *http.Request) {
	if !s.triggersOK(w) {
		return
	}
	var body struct {
		Trigger configc.Trigger `json:"trigger"`
	}
	if !decode(w, r, &body) {
		return
	}
	c, err := s.o.Triggers.CheckTrigger(r.Context(), s.withRepo(body.Trigger))
	if err != nil {
		s.fail(w, err)
		return
	}
	// And against its workflow, as saving it would. Those problems say
	// better what the core's "couldn't start" says, so it gives way.
	if config := s.o.Config.TriggerProblems(body.Trigger).Errors(); len(config) > 0 {
		c.Problems = slices.DeleteFunc(c.Problems, func(p corec.CheckProblem) bool {
			return p.Field == "inputs" && strings.HasPrefix(p.Message, "couldn't start: ")
		})
		for _, p := range config {
			c.Problems = append(c.Problems, corec.CheckProblem{Field: p.Field, Message: p.Message})
		}
	}
	// A trigger with problems doesn't run, whichever check found them.
	c.Runs = c.Runs && len(c.Problems) == 0
	writeJSON(w, http.StatusOK, c)
}

// withRepo fills in the trigger's project checkout, which the check uses
// to find the connector's scope.
func (s *Server) withRepo(t configc.Trigger) configc.Trigger {
	t.Repo = ""
	if p, ok := s.project(t.Project); ok {
		t.Project, t.ProjectName = p.ID, p.Name
		if p.Broken == "" {
			t.Repo = p.Path
		}
	}
	return t
}

func checkProblems(ps []corec.CheckProblem) configc.Problems {
	out := make(configc.Problems, len(ps))
	for i, p := range ps {
		out[i] = configc.Problem{Field: p.Field, Message: p.Message}
	}
	return out
}

func orEmpty[T any](l []T) []T {
	if l == nil {
		return []T{}
	}
	return l
}
