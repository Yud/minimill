package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Yud/minimill/internal/contracts/agent"
	"github.com/Yud/minimill/internal/contracts/base"
	configc "github.com/Yud/minimill/internal/contracts/config"
	corec "github.com/Yud/minimill/internal/contracts/core"
	secretsc "github.com/Yud/minimill/internal/contracts/secrets"
	"github.com/Yud/minimill/internal/contracts/store"
)

// LastEventHeader carries, on every read, the id of the newest event when
// the read began: a client that loads a snapshot and then opens
// /api/events from that id misses nothing.
const LastEventHeader = "Minimill-Last-Event"

// snapshot sets LastEventHeader. It's read before the snapshot itself, so
// an event in between is sent again rather than lost.
func (s *Server) snapshot(w http.ResponseWriter, r *http.Request) bool {
	last, err := s.o.Read.LastEventID(r.Context())
	if err != nil {
		s.fail(w, err)
		return false
	}
	w.Header().Set(LastEventHeader, strconv.FormatInt(last, 10))
	return true
}

type projectJSON struct {
	// ID is stable; a rename changes only Name.
	ID     string `json:"id"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	Broken string `json:"broken,omitempty"`
}

func (s *Server) projects(w http.ResponseWriter, r *http.Request) {
	out := mapAll(s.o.Config.Projects(), func(p configc.Project) projectJSON {
		return toProject(p)
	})
	writeJSON(w, http.StatusOK, out)
}

func toProject(p configc.Project) projectJSON {
	return projectJSON{ID: p.ID, Name: p.Name, Path: string(p.Path), Broken: p.Broken}
}

// renameProject gives a project another name; its id stays.
func (s *Server) renameProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		To string `json:"to"`
	}
	if !decode(w, r, &body) {
		return
	}
	p, err := s.o.Config.RenameProject(r.PathValue("project"), strings.TrimSpace(body.To))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toProject(p))
}

func (s *Server) addProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Path == "" {
		writeError(w, http.StatusBadRequest, "path is required: your checkout's folder")
		return
	}
	p, err := s.o.Config.AddProject(body.Name, body.Path)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, toProject(p))
}

func (s *Server) removeProject(w http.ResponseWriter, r *http.Request) {
	s.done(w, s.o.Config.RemoveProject(r.PathValue("project")))
}

func (s *Server) projectSettings(w http.ResponseWriter, r *http.Request) {
	ps, err := s.o.Config.ProjectSettings(r.PathValue("project"))
	if err != nil {
		s.fail(w, err)
		return
	}
	if p, ok := s.project(r.PathValue("project")); ok && s.o.GitIdentity != nil {
		name, email := s.o.GitIdentity(r.Context(), string(p.Path))
		ps.CheckoutGit = &configc.Git{UserName: name, UserEmail: email}
	}
	s.writeProjectSettings(w, r, ps)
}

func (s *Server) writeProjectSettings(w http.ResponseWriter, r *http.Request, ps configc.ProjectSettings) {
	notices := map[string]string{}
	if s.o.Runtimes != nil {
		agents, _ := s.o.Config.Agents(r.PathValue("project"))
		for _, a := range agents {
			if notice := s.o.Runtimes.StrictNotice(a.RunsOn); notice != "" {
				notices[a.Name] = notice
			}
		}
	}
	writeJSON(w, http.StatusOK, struct {
		configc.ProjectSettings
		StrictNotices map[string]string `json:"strict_notices,omitempty"`
	}{ps, notices})
}

func (s *Server) saveProjectSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Settings map[string]any `json:"settings"`
		Hash     string         `json:"hash"`
	}
	if !decode(w, r, &body) {
		return
	}
	ps, err := s.o.Config.SaveProjectSettings(r.PathValue("project"), body.Settings, body.Hash)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.writeProjectSettings(w, r, ps)
}

func (s *Server) importProjectSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		YAML string `json:"yaml"`
		Hash string `json:"hash"`
	}
	if !decode(w, r, &body) {
		return
	}
	ps, err := s.o.Config.ImportProjectSettings(r.PathValue("project"), []byte(body.YAML), body.Hash)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.writeProjectSettings(w, r, ps)
}

// exportProjectSettings sends a project's settings file as written. It
// holds references to secrets, never their values.
func (s *Server) exportProjectSettings(w http.ResponseWriter, r *http.Request) {
	ps, err := s.o.Config.ProjectSettings(r.PathValue("project"))
	if err != nil {
		s.fail(w, err)
		return
	}
	if ps.Hash == "" {
		writeError(w, http.StatusNotFound, "project "+ps.Project+" has no settings of its own yet")
		return
	}
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+ps.Project+`.minimill.yaml"`)
	_, _ = w.Write([]byte(ps.YAML))
}

// connectorName is what a connector may be called (the folder config
// schema's names).
var connectorName = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// project finds a project by its id or name.
func (s *Server) project(ref string) (configc.Project, bool) {
	for _, p := range s.o.Config.Projects() {
		if p.ID == ref || p.Name == ref {
			return p, true
		}
	}
	return configc.Project{}, false
}

// projectID is the id runs and work items name a project by: a project's
// id, found by id or name, or ref as given for one that's gone.
func (s *Server) projectID(ref string) string {
	if p, ok := s.project(ref); ok {
		return p.ID
	}
	return ref
}

// addProjectNames fills in each run's project name, for the projects
// there are; a run of a removed project keeps only what it was named by.
func (s *Server) addProjectNames(runs []runJSON) {
	names := map[string]string{}
	for _, p := range s.o.Config.Projects() {
		names[p.ID] = p.Name
	}
	for i := range runs {
		runs[i].ProjectName = names[runs[i].Project]
	}
}

// storeSecret keeps a pasted token and returns the reference to put in the
// project's settings. By default it goes in the project's own .env file
// (~/.minimill/projects/<id>/.env) as NAME=value, where NAME is the one
// given (the connector's manifest suggests one) or <CONNECTOR>_TOKEN; with
// store "keychain", in the system keychain as
// keychain://minimill/<project id>/<connector>.
func (s *Server) storeSecret(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Connector string `json:"connector"`
		Value     string `json:"value"`
		Store     string `json:"store,omitempty"`
		Name      string `json:"name,omitempty"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Name == "" {
		body.Name = strings.ToUpper(strings.ReplaceAll(body.Connector, "-", "_")) + "_TOKEN"
	}
	p, ok := s.project(r.PathValue("project"))
	switch {
	case !ok:
		writeError(w, http.StatusNotFound, "no project "+r.PathValue("project"))
		return
	case !connectorName.MatchString(body.Connector):
		writeError(w, http.StatusBadRequest, "connector must be a connector's name, such as jira")
		return
	case body.Value == "":
		writeError(w, http.StatusBadRequest, "value is required: the token to keep")
		return
	case body.Store != "" && body.Store != "dotenv" && body.Store != "keychain":
		writeError(w, http.StatusBadRequest, "store must be dotenv (the default) or keychain")
		return
	case !envVarName.MatchString(body.Name):
		writeError(w, http.StatusBadRequest, "name must be a variable name, such as GITHUB_TOKEN")
		return
	case s.o.Secrets == nil:
		writeError(w, http.StatusNotImplemented, "this Minimill can't store secrets")
		return
	}
	ref := secretsc.Ref("dotenv://" + s.o.Config.ProjectEnvFile(p) + "#" + body.Name)
	if body.Store == "keychain" {
		ref = secretsc.Ref("keychain://minimill/" + p.ID + "/" + body.Connector)
	}
	if err := s.o.Secrets.Store(r.Context(), ref, body.Value); err != nil {
		if secretsc.KindOf(err) == secretsc.ErrInvalidRef {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"ref": string(ref)})
}

var envVarName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// testJSON is a test's result: a failed test is an answer, not an error.
type testJSON struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	// Account is who a connector's credential logs in as.
	Account string `json:"account,omitempty"`
}

func result(err error) testJSON {
	if err != nil {
		return testJSON{Error: err.Error()}
	}
	return testJSON{OK: true}
}

func (s *Server) testRuntime(w http.ResponseWriter, r *http.Request) {
	if s.o.Runtimes == nil {
		writeError(w, http.StatusNotImplemented, "this Minimill can't start runtimes")
		return
	}
	writeJSON(w, http.StatusOK, result(s.o.Runtimes.Test(r.Context(), r.PathValue("runtime"))))
}

// runtimeModelsJSON is a runtime's model list, or why it couldn't be had
// (not installed, not logged in): an answer, like a failed test.
type runtimeModelsJSON struct {
	agent.Models
	Error string `json:"error,omitempty"`
}

func (s *Server) runtimeModels(w http.ResponseWriter, r *http.Request) {
	if s.o.Runtimes == nil {
		writeError(w, http.StatusNotImplemented, "this Minimill can't start runtimes")
		return
	}
	list, err := s.o.Runtimes.Models(r.Context(), r.PathValue("runtime"))
	out := runtimeModelsJSON{Models: list}
	if err != nil {
		out = runtimeModelsJSON{Error: err.Error()}
	}
	if out.Models.Models == nil {
		out.Models.Models = []agent.Model{}
	}
	writeJSON(w, http.StatusOK, out)
}

// testConnector starts a connector with the project's settings and checks
// that it authenticates.
func (s *Server) testConnector(w http.ResponseWriter, r *http.Request) {
	p, ok := s.project(r.PathValue("project"))
	if !ok {
		writeError(w, http.StatusNotFound, "no project "+r.PathValue("project"))
		return
	}
	if s.o.Connectors == nil {
		writeError(w, http.StatusNotImplemented, "this Minimill can't start connectors")
		return
	}
	settings, err := s.o.Config.Settings(p.Path)
	if err != nil {
		s.fail(w, err)
		return
	}
	name := r.PathValue("connector")
	c, ok := settings.Connectors[name]
	if !ok {
		writeError(w, http.StatusNotFound, "project "+p.Name+" has no settings for connector "+name)
		return
	}
	res, err := s.o.Connectors.Check(r.Context(), c.Scope, name)
	out := result(err)
	if err == nil {
		out.Account = res.Account
	}
	writeJSON(w, http.StatusOK, out)
}

// baseRuleTestJSON is what a base branch rule gives for a ticket, or why
// it couldn't be had.
type baseRuleTestJSON struct {
	corec.BaseRuleTest
	Error string `json:"error,omitempty"`
}

// testBaseRule reads a ticket with the project's tracker and applies a
// base branch rule to it: the one sent, or the project's own. A ticket
// that can't be read is an answer, not an HTTP error.
func (s *Server) testBaseRule(w http.ResponseWriter, r *http.Request) {
	p, ok := s.project(r.PathValue("project"))
	if !ok {
		writeError(w, http.StatusNotFound, "no project "+r.PathValue("project"))
		return
	}
	if s.o.BaseRules == nil {
		writeError(w, http.StatusNotImplemented, "this Minimill can't test base branch rules")
		return
	}
	var body struct {
		Ticket string            `json:"ticket"`
		Rule   *configc.BaseRule `json:"rule"`
	}
	if !decode(w, r, &body) {
		return
	}
	res, err := s.o.BaseRules.TestBaseRule(r.Context(), p.Path, body.Rule, body.Ticket)
	switch {
	case errors.Is(err, corec.ErrInvalid):
		s.fail(w, err)
	case err != nil:
		writeJSON(w, http.StatusOK, baseRuleTestJSON{Error: err.Error()})
	default:
		writeJSON(w, http.StatusOK, baseRuleTestJSON{BaseRuleTest: res})
	}
}

// pickFolder shows the folder dialog on your screen, for adding a project.
func (s *Server) pickFolder(w http.ResponseWriter, r *http.Request) {
	if s.o.PickFolder == nil {
		writeError(w, http.StatusNotImplemented, "this Minimill can't show a folder dialog: type the path")
		return
	}
	path, err := s.o.PickFolder(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": path, "cancelled": path == ""})
}

type runtimeJSON struct {
	Name string `json:"name"`
	// Error says why it can't start (its adapter isn't installed), or is
	// empty.
	Error string `json:"error,omitempty"`
	// InstallCommand is the shell command that installs its adapter. It's only
	// set when it can't start and there is an adapter to install.
	InstallCommand string `json:"install_command,omitempty"`
	// Logins are the model logins it takes in strict mode, if any.
	Logins []agent.LoginKind `json:"logins,omitempty"`
}

type setupJSON struct {
	// Runtimes are the ones Minimill knows, and whether each can start.
	Runtimes []runtimeJSON `json:"runtimes"`
	// Runtime is the default runtime in your settings.
	Runtime  string `json:"runtime"`
	Projects int    `json:"projects"`
	// Ready says Minimill can run something: there's a project, and the
	// default runtime can start. The GUI shows setup until it is.
	Ready bool `json:"ready"`
}

func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	out := setupJSON{Runtimes: []runtimeJSON{}, Runtime: configc.DefaultRuntime, Projects: len(s.o.Config.Projects())}
	if st, err := s.o.Config.Settings(configc.RepoPath(base.Everywhere)); err == nil && st.Runtime != "" {
		out.Runtime = st.Runtime
	}
	works := false
	if s.o.Runtimes != nil {
		for _, name := range s.o.Runtimes.Known() {
			rt := runtimeJSON{Name: name, Logins: s.o.Runtimes.Logins(name)}
			if err := s.o.Runtimes.Check(r.Context(), name); err != nil {
				rt.Error, rt.InstallCommand = err.Error(), s.o.Runtimes.InstallCommand(name)
			} else if name == out.Runtime {
				works = true
			}
			out.Runtimes = append(out.Runtimes, rt)
		}
	}
	out.Ready = works && out.Projects > 0
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) workflows(w http.ResponseWriter, r *http.Request) {
	infos, err := s.o.Config.Workflows(r.PathValue("project"))
	if err != nil {
		s.fail(w, err)
		return
	}
	counts, err := s.o.Read.WorkflowRunCounts(r.Context(), s.projectID(r.PathValue("project")))
	if err != nil {
		s.fail(w, err)
		return
	}
	type workflowRow struct {
		configc.WorkflowInfo
		Runs int `json:"runs"`
	}
	rows := make([]workflowRow, 0, len(infos))
	for _, info := range infos {
		rows = append(rows, workflowRow{WorkflowInfo: info, Runs: counts[info.ID]})
	}
	writeJSON(w, http.StatusOK, rows)
}

// workflow opens a workflow's folder for the editor.
func (s *Server) workflow(w http.ResponseWriter, r *http.Request) {
	doc, err := s.o.Config.Workflow(r.PathValue("project"), r.PathValue("name"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, doc)
}

// checkWorkflow checks a draft without saving it. Problems in the draft are
// the answer, not a failure: 200 with them.
func (s *Server) checkWorkflow(w http.ResponseWriter, r *http.Request) {
	var edit configc.WorkflowEdit
	if !decode(w, r, &edit) {
		return
	}
	chk, err := s.o.Config.CheckWorkflow(r.PathValue("project"), r.PathValue("name"), edit)
	var ps configc.Problems
	if errors.As(err, &ps) {
		chk, err = configc.WorkflowCheck{Problems: ps}, nil
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	if chk.Workflows == nil {
		chk.Workflows = map[string]*configc.Workflow{}
	}
	writeJSON(w, http.StatusOK, chk)
}

func (s *Server) saveWorkflow(w http.ResponseWriter, r *http.Request) {
	var edit configc.WorkflowEdit
	if !decode(w, r, &edit) {
		return
	}
	doc, err := s.o.Config.SaveWorkflow(r.PathValue("project"), r.PathValue("name"), edit)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, doc)
}

// renameWorkflow gives a workflow another name, keeping its id.
func (s *Server) renameWorkflow(w http.ResponseWriter, r *http.Request) {
	var req struct {
		To   string `json:"to"`
		Hash string `json:"hash"`
	}
	if !decode(w, r, &req) {
		return
	}
	doc, err := s.o.Config.RenameWorkflow(r.PathValue("project"), r.PathValue("name"), req.To, req.Hash)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, doc)
}

// checkWorkflowChanges checks a change set as if applied; problems in it
// are the answer.
func (s *Server) checkWorkflowChanges(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Root    string                   `json:"root"`
		Changes []configc.WorkflowChange `json:"changes"`
	}
	if !decode(w, r, &req) {
		return
	}
	chk, err := s.o.Config.CheckWorkflowChanges(r.PathValue("project"), req.Root, req.Changes)
	var ps configc.Problems
	if errors.As(err, &ps) {
		chk, err = configc.WorkflowCheck{Problems: ps}, nil
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	if chk.Workflows == nil {
		chk.Workflows = map[string]*configc.Workflow{}
	}
	writeJSON(w, http.StatusOK, chk)
}

func (s *Server) importDefinition(preview bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req configc.ImportRequest
		if !decode(w, r, &req) {
			return
		}
		result, err := s.o.Config.Import(r.PathValue("project"), req, preview)
		if err != nil {
			s.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

// applyWorkflowChanges writes a change set, all or nothing, and says what
// each folder held before.
func (s *Server) applyWorkflowChanges(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Changes []configc.WorkflowChange `json:"changes"`
	}
	if !decode(w, r, &req) {
		return
	}
	applied, err := s.o.Config.ApplyWorkflowChanges(r.PathValue("project"), req.Changes)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"applied": applied})
}

func (s *Server) deleteWorkflow(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.done(w, s.o.Config.DeleteWorkflow(r.PathValue("project"), configc.Origin(q.Get("origin")), r.PathValue("name"), q.Get("hash")))
}

func (s *Server) changes(w http.ResponseWriter, r *http.Request) {
	cs, err := s.o.Config.Changes(r.PathValue("project"))
	if err != nil {
		s.fail(w, err)
		return
	}
	if cs == nil {
		cs = []configc.Change{}
	}
	writeJSON(w, http.StatusOK, cs)
}

func (s *Server) changeDiff(w http.ResponseWriter, r *http.Request) {
	patch, err := s.o.Config.ChangeDiff(r.PathValue("project"), r.PathValue("kind"), r.PathValue("name"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"patch": patch})
}

// accept accepts one changed file at the version you looked at (its
// hash): if it changed again since, nothing is accepted (409).
func (s *Server) accept(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
		Hash string `json:"hash"`
	}
	if !decode(w, r, &req) {
		return
	}
	s.done(w, s.o.Config.Accept(r.PathValue("project"), req.Kind, req.Name, req.Hash))
}

type agentJSON struct {
	configc.AgentInfo
	// RuntimeError says why its runtime can't start, or is empty.
	RuntimeError string `json:"runtime_error,omitempty"`
}

func (s *Server) agents(w http.ResponseWriter, r *http.Request) {
	list, err := s.o.Config.Agents(r.PathValue("project"))
	if err != nil {
		s.fail(w, err)
		return
	}
	checked := map[string]string{}
	out := make([]agentJSON, len(list))
	for i, a := range list {
		out[i] = agentJSON{AgentInfo: a}
		if s.o.Runtimes == nil || a.RunsOn == "" {
			continue
		}
		msg, ok := checked[a.RunsOn]
		if !ok {
			if err := s.o.Runtimes.Check(r.Context(), a.RunsOn); err != nil {
				msg = err.Error()
			}
			checked[a.RunsOn] = msg
		}
		out[i].RuntimeError = msg
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) saveAgent(w http.ResponseWriter, r *http.Request) {
	var edit configc.AgentEdit
	if !decode(w, r, &edit) {
		return
	}
	edit.Name = r.PathValue("name")
	saved, err := s.o.Config.SaveAgent(r.PathValue("project"), edit)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) deleteAgent(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.done(w, s.o.Config.DeleteAgent(r.PathValue("project"), configc.Origin(q.Get("origin")), r.PathValue("name"), q.Get("hash")))
}

func (s *Server) runs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.RunFilter{Workflow: q.Get("workflow"), Status: q.Get("status")}
	if p := q.Get("project"); p != "" {
		f.Project = s.projectID(p)
	}
	if l := q.Get("limit"); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "limit must be a whole number")
			return
		}
		f.Limit = n
	}
	if !s.snapshot(w, r) {
		return
	}
	runs, err := s.o.Read.Runs(r.Context(), f)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := mapAll(runs, toRun)
	s.addProjectNames(out)
	if err := s.addWaits(r.Context(), out); err != nil {
		s.fail(w, err)
		return
	}
	if err := s.addRouteWaits(r.Context(), out); err != nil {
		s.fail(w, err)
		return
	}
	if err := s.addResources(r.Context(), out); err != nil {
		s.fail(w, err)
		return
	}
	if err := s.addFiles(r.Context(), out); err != nil {
		s.fail(w, err)
		return
	}
	if err := s.addCurrentSteps(r.Context(), out); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// startedBy finds the event a trigger started the run on. The event may
// have been trimmed (after 30 days): then only the trigger is known.
func (s *Server) startedBy(ctx context.Context, run store.Run) (*startedBy, error) {
	sb := &startedBy{Trigger: run.Trigger}
	d, err := s.o.Read.RunDecision(ctx, run.ID)
	if errors.Is(err, store.ErrNotFound) {
		return sb, nil
	} else if err != nil {
		return nil, err
	}
	e, err := s.o.Read.ConnectorEvent(ctx, d.Scope, d.EventID)
	if errors.Is(err, store.ErrNotFound) {
		return sb, nil
	} else if err != nil {
		return nil, err
	}
	sb.Event = &corec.Event{Scope: e.Scope, ID: e.ID, Type: e.Type, Resource: e.Resource, OccurredAt: e.OccurredAt,
		ReceivedAt: e.ReceivedAt, Links: e.Links, Payload: e.Payload, Watches: e.Watches}
	return sb, nil
}

type runDetailJSON struct {
	Run   runJSON    `json:"run"`
	Steps []stepJSON `json:"steps"`
	// Inbox holds the run's items, open and closed.
	Inbox []itemJSON `json:"inbox"`
	// Definition is what the run was frozen with, so steps not reached
	// yet can be shown.
	Definition json.RawMessage   `json:"definition,omitempty"`
	Versions   map[string]string `json:"versions,omitempty"`
	// Usage is the agent usage of all the run's attempts, summed.
	Usage json.RawMessage `json:"usage,omitempty"`
	// StartedBy is the trigger and event that started it; nil for a
	// start by hand.
	StartedBy *startedBy `json:"started_by,omitempty"`
	// RouteWait is what its route step waits for, while it waits
	RouteWait *routeWaitJSON `json:"route_wait,omitempty"`
}

// startedBy is the trigger and the event that started a run.
type startedBy struct {
	Trigger string       `json:"trigger"`
	Event   *corec.Event `json:"event,omitempty"`
}

func (s *Server) run(w http.ResponseWriter, r *http.Request) {
	ctx, id := r.Context(), store.RunID(r.PathValue("run"))
	if !s.snapshot(w, r) {
		return
	}
	run, err := s.o.Read.Run(ctx, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	steps, err := s.o.Read.Steps(ctx, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	items, err := s.o.Read.Inbox(ctx, store.InboxFilter{Run: id})
	if err != nil {
		s.fail(w, err)
		return
	}
	def, err := s.o.Read.Definition(ctx, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	used, err := s.o.Read.Usage(ctx, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := runDetailJSON{
		Run: toRun(run), Steps: mapAll(steps, toStep), Inbox: mapAll(items, toItem),
		Definition: raw(def.Definition), Versions: def.Versions, Usage: raw(used),
	}
	one := []runJSON{out.Run}
	s.addProjectNames(one)
	if err := s.addWaits(ctx, one); err != nil {
		s.fail(w, err)
		return
	}
	if err := s.addRouteWaits(ctx, one); err != nil {
		s.fail(w, err)
		return
	}
	if err := s.addResources(ctx, one); err != nil {
		s.fail(w, err)
		return
	}
	if err := s.addFiles(ctx, one); err != nil {
		s.fail(w, err)
		return
	}
	out.Run = one[0]
	waits, err := s.o.Read.RouteWaits(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	for _, rw := range waits {
		if rw.Run == id {
			out.RouteWait = &routeWaitJSON{Step: int64(rw.Step), WorkItem: rw.WorkItem, Links: rw.Links, Events: rw.Events, Reason: rw.Reason, Conditions: waitConditions(rw.Conditions), Since: when(rw.StartedAt)}
			if wi, err := s.o.Read.WorkItem(ctx, rw.WorkItem); err == nil && !rw.Agent {
				out.RouteWait.Links = wi.Links
			}
		}
	}
	if run.Trigger != "" {
		sb, err := s.startedBy(ctx, run)
		if err != nil {
			s.fail(w, err)
			return
		}
		out.StartedBy = sb
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) runEvents(w http.ResponseWriter, r *http.Request) {
	if !s.snapshot(w, r) {
		return
	}
	events, err := s.o.Read.Events(r.Context(), store.RunID(r.PathValue("run")))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, mapAll(events, toEvent))
}

func (s *Server) spans(w http.ResponseWriter, r *http.Request) {
	if !s.snapshot(w, r) {
		return
	}
	spans, err := s.o.Read.Spans(r.Context(), store.RunID(r.PathValue("run")))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, mapAll(spans, toSpan))
}

func (s *Server) attempts(w http.ResponseWriter, r *http.Request) {
	step, ok := pathInt(w, r, "step")
	if !ok {
		return
	}
	if !s.snapshot(w, r) {
		return
	}
	list, err := s.o.Read.Attempts(r.Context(), store.StepID(step))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, mapAll(list, toAttempt))
}

func (s *Server) inbox(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if !s.snapshot(w, r) {
		return
	}
	items, err := s.o.Read.Inbox(r.Context(), store.InboxFilter{Run: store.RunID(q.Get("run")), Status: q.Get("status")})
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, mapAll(items, toItem))
}

// diff serves a step's diff, or the whole run's without a step.
func (s *Server) diff(w http.ResponseWriter, r *http.Request) {
	var step int64
	if r.PathValue("step") != "" {
		var ok bool
		if step, ok = pathInt(w, r, "step"); !ok {
			return
		}
	}
	d, err := s.o.Core.Diff(r.Context(), r.PathValue("run"), step)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// Commands.

type startRunJSON struct {
	Project  string         `json:"project"`
	Workflow string         `json:"workflow"`
	Inputs   map[string]any `json:"inputs,omitempty"`
	Vars     map[string]any `json:"vars,omitempty"`
	// RunID makes starting idempotent: starting it again returns it.
	RunID string `json:"run_id,omitempty"`
	// WorkItem is the work item a workflow that continues one works on.
	WorkItem string `json:"work_item,omitempty"`
}

func (s *Server) startRun(w http.ResponseWriter, r *http.Request) {
	var req startRunJSON
	if !decode(w, r, &req) {
		return
	}
	id, err := s.o.Core.StartRun(r.Context(), corec.StartRun{
		Project: req.Project, Workflow: req.Workflow, Inputs: req.Inputs, Vars: req.Vars, RunID: req.RunID, WorkItem: req.WorkItem,
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (s *Server) cancelRun(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Reason string `json:"reason"`
	}
	if !decode(w, r, &req) {
		return
	}
	s.done(w, s.o.Core.CancelRun(r.Context(), r.PathValue("run"), req.Reason))
}

// skipStep stops a running step and goes on with the run.
func (s *Server) skipStep(w http.ResponseWriter, r *http.Request) {
	step, ok := pathInt(w, r, "step")
	if !ok {
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if !decode(w, r, &req) {
		return
	}
	s.done(w, s.o.Core.SkipStep(r.Context(), r.PathValue("run"), step, req.Reason))
}

func (s *Server) retryFrom(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Step int64 `json:"step"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Step <= 0 {
		writeError(w, http.StatusBadRequest, "step is required: the id of the step to retry from")
		return
	}
	s.done(w, s.o.Core.RetryFrom(r.Context(), r.PathValue("run"), req.Step))
}

func (s *Server) deleteWorkspace(w http.ResponseWriter, r *http.Request) {
	s.done(w, s.o.Core.DeleteWorkspace(r.Context(), r.PathValue("run")))
}

type sessionJSON struct {
	corec.Session
	// Opened says a terminal was opened with the session; OpenError why
	// one couldn't be, when you asked for it.
	Opened    bool   `json:"opened,omitempty"`
	OpenError string `json:"open_error,omitempty"`
}

// openSession prepares an agent session on the run and, with
// open, starts it in a terminal.
func (s *Server) openSession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Open bool `json:"open"`
	}
	if !decode(w, r, &req) {
		return
	}
	sess, err := s.o.Core.OpenSession(r.Context(), r.PathValue("run"))
	if err != nil {
		s.fail(w, err)
		return
	}
	out := sessionJSON{Session: sess}
	switch {
	case !req.Open:
	case s.o.Terminal == nil:
		out.OpenError = "Minimill can't open a terminal here: copy the command"
	default:
		if err := s.o.Terminal(sess.Script); err != nil {
			out.OpenError = err.Error()
		} else {
			out.Opened = true
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) answer(w http.ResponseWriter, r *http.Request) {
	item, ok := pathInt(w, r, "item")
	if !ok {
		return
	}
	var req corec.Answer
	if !decode(w, r, &req) {
		return
	}
	s.done(w, s.o.Core.Answer(r.Context(), item, req))
}

// markDone ends the wait you saw: a route step's, with marked_done, or an
// agent's. step and since are the ones in the run's route_wait.
func (s *Server) markDone(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Step  int64     `json:"step"`
		Since time.Time `json:"since"`
	}
	if !decode(w, r, &req) {
		return
	}
	s.done(w, s.o.Core.MarkDone(r.Context(), r.PathValue("run"), req.Step, req.Since))
}

func (s *Server) dismiss(w http.ResponseWriter, r *http.Request) {
	item, ok := pathInt(w, r, "item")
	if !ok {
		return
	}
	s.done(w, s.o.Core.Dismiss(r.Context(), item))
}

// retryChild runs a route step's failed child again, from its notice.
func (s *Server) retryChild(w http.ResponseWriter, r *http.Request) {
	item, ok := pathInt(w, r, "item")
	if !ok {
		return
	}
	s.done(w, s.o.Core.RetryChild(r.Context(), item))
}

// done answers a command: 204, or the error.
func (s *Server) done(w http.ResponseWriter, err error) {
	if err != nil {
		s.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Helpers.

type errorJSON struct {
	Error string `json:"error"`
	// Problems are the workflow's, the inputs' or the vars' problems when
	// a run can't start, or a file's when it can't be saved.
	Problems configc.Problems `json:"problems,omitempty"`
	// Workflows are the ones that still use what you tried to delete.
	Workflows []string `json:"workflows,omitempty"`
}

// fail answers with the status the error calls for.
func (s *Server) fail(w http.ResponseWriter, err error) {
	body := errorJSON{Error: err.Error()}
	code := http.StatusInternalServerError
	var ps configc.Problems
	var pps *configc.Problems
	var inUse *configc.InUseError
	switch {
	case errors.Is(err, store.ErrNotFound), errors.Is(err, configc.ErrNoChange), errors.Is(err, configc.ErrNotFound):
		code = http.StatusNotFound
	case errors.Is(err, configc.ErrChanged), errors.Is(err, configc.ErrExists), errors.Is(err, configc.ErrInUse):
		code = http.StatusConflict
	case errors.As(err, &inUse):
		code, body.Workflows = http.StatusConflict, inUse.Workflows
	case errors.Is(err, corec.ErrInvalid):
		code = http.StatusBadRequest
	case errors.As(err, &ps):
		code, body.Problems = http.StatusUnprocessableEntity, ps
	case errors.As(err, &pps) && pps != nil:
		code, body.Problems = http.StatusUnprocessableEntity, *pps
	case errors.Is(err, store.ErrAlreadyAnswered), errors.Is(err, store.ErrRunEnded), errors.Is(err, store.ErrNotAllowed):
		code = http.StatusConflict
	}
	if code == http.StatusInternalServerError {
		s.o.Logger.Error("request failed", "err", err)
	}
	writeJSON(w, code, body)
}

// decode reads a JSON body. Commands require Content-Type
// application/json: a cross-site form can't send it without the browser
// asking first, and this server never says yes.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "send JSON, with Content-Type: application/json")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "bad JSON: "+err.Error())
		return false
	}
	return true
}

func pathInt(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	n, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || n <= 0 {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("%s must be a positive whole number", name))
		return 0, false
	}
	return n, true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, errorJSON{Error: msg})
}

// workflowNotices lists the workflows that no longer load after an update.
func (s *Server) workflowNotices(w http.ResponseWriter, r *http.Request) {
	list, err := s.o.Core.WorkflowNotices(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	if list == nil {
		list = []corec.WorkflowNotice{}
	}
	writeJSON(w, http.StatusOK, list)
}
