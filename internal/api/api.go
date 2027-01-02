// Package api is Minimill's public API: HTTP + JSON for reads and commands, server-sent
// events for live updates. It listens on localhost only and every API
// request carries the daemon's token. The GUI and the CLI are its clients.
//
// Commands go to Core; reads go to the Store's read model. Handlers hold no
// business logic: they decode, call, and encode.
package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Yud/minimill/internal/contracts/agent"
	"github.com/Yud/minimill/internal/contracts/base"
	configc "github.com/Yud/minimill/internal/contracts/config"
	connectorc "github.com/Yud/minimill/internal/contracts/connector"
	corec "github.com/Yud/minimill/internal/contracts/core"
	secretsc "github.com/Yud/minimill/internal/contracts/secrets"
	"github.com/Yud/minimill/internal/contracts/store"
)

// Config is what the API uses of the registry: reads, and accepting a
// changed file, which is your decision about your own files rather
// than something Core runs.
type Config interface {
	Projects() []configc.Project
	Workflows(project string) ([]configc.WorkflowInfo, error)
	Changes(project string) ([]configc.Change, error)
	ChangeDiff(project, kind, name string) (string, error)
	Accept(project, kind, name, hash string) error
	Decline(project, kind, name, hash string) error
	Agents(project string) ([]configc.AgentInfo, error)
	SaveAgent(project string, edit configc.AgentEdit) (configc.AgentInfo, error)
	DeleteAgent(project string, origin configc.Origin, name, hash string) error
	Workflow(project, name string) (configc.WorkflowDoc, error)
	CheckWorkflow(project, name string, edit configc.WorkflowEdit) (configc.WorkflowCheck, error)
	SaveWorkflow(project, name string, edit configc.WorkflowEdit) (configc.WorkflowDoc, error)
	DeleteWorkflow(project string, origin configc.Origin, name, hash string) error
	CheckWorkflowChanges(project, root string, changes []configc.WorkflowChange) (configc.WorkflowCheck, error)
	Import(project string, req configc.ImportRequest, preview bool) (configc.ImportPreview, error)
	ApplyWorkflowChanges(project string, changes []configc.WorkflowChange) ([]configc.AppliedChange, error)
	RenameWorkflow(project, name, to, hash string) (configc.WorkflowDoc, error)
	AddProject(name, path string) (configc.Project, error)
	RemoveProject(name string) error
	RenameProject(ref, to string) (configc.Project, error)
	// ProjectEnvFile is the .env file that keeps a project's pasted tokens.
	ProjectEnvFile(p configc.Project) string
	Settings(path configc.RepoPath) (configc.Settings, error)
	ProjectSettings(project string) (configc.ProjectSettings, error)
	SaveProjectSettings(project string, settings map[string]any, hash string) (configc.ProjectSettings, error)
	ImportProjectSettings(project string, data []byte, hash string) (configc.ProjectSettings, error)
	Triggers() []configc.Trigger
	TriggersVersion() (string, error)
	SaveTrigger(t configc.Trigger, hash string) (configc.Trigger, error)
	RestoreTrigger(t configc.Trigger, hash string) (configc.Trigger, error)
	// TriggerProblems checks a draft trigger against its workflow.
	TriggerProblems(t configc.Trigger) configc.Problems
	DeleteTrigger(id, hash string) error
}

// Runtimes says whether an agent runtime can start: known, and its adapter
// installed.
type Runtimes interface {
	// Known lists the runtimes Minimill can start, by name.
	Known() []string
	Check(ctx context.Context, runtime string) error
	// InstallCommand is the shell command that installs the runtime's adapter, or
	// empty if it needs none.
	InstallCommand(runtime string) string
	// Logins lists the model logins the runtime takes in strict mode.
	Logins(runtime string) []agent.LoginKind
	StrictNotice(runtime string) string
	// Test starts the runtime and opens a session without a prompt.
	Test(ctx context.Context, runtime string) error
	// Models lists the models the runtime offers.
	Models(ctx context.Context, runtime string) (agent.Models, error)
}

// Secrets stores a token pasted into the GUI.
type Secrets interface {
	Store(ctx context.Context, ref secretsc.Ref, value string) error
}

// Connectors checks that a connector starts and authenticates for a scope.
type Connectors interface {
	Check(ctx context.Context, scope base.Scope, name string) (connectorc.CheckResult, error)
}

// BaseRules tests a project's base branch rule on a ticket.
type BaseRules interface {
	// TestBaseRule reads the ticket and applies rule, or the project's own
	// when nil.
	TestBaseRule(ctx context.Context, project configc.RepoPath, rule *configc.BaseRule, ticket string) (corec.BaseRuleTest, error)
}

// Artifacts locates a run's files, such as an agent attempt's transcript.
type Artifacts interface {
	Path(run store.RunID, step store.StepID, attempt int, name string) (string, error)
	// OpenFile opens a file a step created.
	OpenFile(run store.RunID, step store.StepID, attempt int, name string) (io.ReadSeekCloser, error)
}

// Options configure the API.
type Options struct {
	Core      corec.Core
	Read      store.ReadModel
	Artifacts Artifacts
	Config    Config
	// Runtimes checks agents' runtimes for the agents page; nil skips it.
	Runtimes Runtimes
	// Secrets stores tokens in the keychain; nil means it can't.
	Secrets Secrets
	// Connectors tests connectors for the settings page; nil means it
	// can't.
	Connectors Connectors
	// Nil means it can't, and the GUI offers the command to copy.
	// PickFolder asks you for a folder, returning "" if you cancel. Nil
	// means it can't, and the GUI asks for a path.
	PickFolder func(ctx context.Context) (string, error)
	// GitIdentity reads the git identity a checkout gives, for the setup
	// wizard and Settings; nil leaves it out.
	GitIdentity func(ctx context.Context, dir string) (name, email string)
	// ConnectorKinds lists the connectors that can be configured, for the
	// GUI's forms and wording; nil means the route answers 501.
	ConnectorKinds ConnectorKinds
	// ConnectorList lists a project's built-in and custom connectors and
	// shares them; nil means its routes answer 501.
	ConnectorList ConnectorList
	// BaseRules tests base branch rules for the settings form; nil means
	// the route answers 501.
	BaseRules BaseRules
	// Triggers tells about connectors and checks triggers; nil means the
	// connector routes answer 501, and triggers are saved unchecked
	// against connectors.
	Triggers Triggers
	// Docs reads the guides built into the binary: a topic's guide, or
	// one of its files when file isn't empty. An unknown one wraps
	// fs.ErrNotExist. Nil means /api/docs answers 501.
	Docs func(topic, file string) ([]byte, error)
	// Chief serves the chief of staff's routes, under
	// /api/projects/{project}/chief, behind the same checks as the rest.
	// Nil means there's none.
	Chief http.Handler
	// Token is the secret every API request carries: as the cookie the
	// GUI gets when opened with ?token=, or as a bearer token.
	Token string
	// Web holds the GUI's built files, served at /. Nil serves a page
	// saying the GUI isn't built in.
	Web    fs.FS
	Logger *slog.Logger
	// Poll is how often a live stream looks for what's new. Default:
	// 200ms.
	Poll time.Duration
	// Heartbeat is how often an idle stream sends a heartbeat, so proxies
	// and browsers keep it open: a comment, or on /api/events an event
	// named ping. Default: 15s.
	Heartbeat time.Duration
}

// Server serves the API and the GUI.
type Server struct {
	o       Options
	mux     *http.ServeMux
	notices *notifier
}

// CookieName is the cookie that carries the token for the GUI.
const CookieName = "minimill_token"

// New returns the API's handler.
func New(o Options) (*Server, error) {
	if o.Core == nil || o.Read == nil || o.Artifacts == nil || o.Config == nil {
		return nil, errors.New("api: Core, Read, Artifacts and Config are required")
	}
	if len(o.Token) < 16 {
		return nil, errors.New("api: a token of at least 16 characters is required")
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	o.Logger = o.Logger.With("module", "api")
	if o.Poll <= 0 {
		o.Poll = 200 * time.Millisecond
	}
	if o.Heartbeat <= 0 {
		o.Heartbeat = 15 * time.Second
	}
	s := &Server{o: o, mux: http.NewServeMux(), notices: newNotifier()}
	s.routes()
	return s, nil
}

func (s *Server) routes() {
	m := s.mux
	m.HandleFunc("GET /api/setup", s.setup)
	m.HandleFunc("GET /api/projects", s.projects)
	m.HandleFunc("POST /api/projects", s.addProject)
	m.HandleFunc("DELETE /api/projects/{project}", s.removeProject)
	m.HandleFunc("POST /api/projects/{project}/rename", s.renameProject)
	m.HandleFunc("GET /api/projects/{project}/settings", s.projectSettings)
	m.HandleFunc("PUT /api/projects/{project}/settings", s.saveProjectSettings)
	m.HandleFunc("GET /api/projects/{project}/settings/export", s.exportProjectSettings)
	m.HandleFunc("POST /api/projects/{project}/secrets", s.storeSecret)
	m.HandleFunc("GET /api/projects/{project}/connectors", s.projectConnectors)
	m.HandleFunc("POST /api/projects/{project}/connectors/{connector}/share", s.shareConnector)
	m.HandleFunc("DELETE /api/projects/{project}/connectors/{connector}", s.deleteConnector)
	m.HandleFunc("POST /api/projects/{project}/connectors/{connector}/test", s.testConnector)
	m.HandleFunc("POST /api/projects/{project}/base-rule/test", s.testBaseRule)
	m.HandleFunc("POST /api/runtimes/{runtime}/test", s.testRuntime)
	m.HandleFunc("GET /api/runtimes/{runtime}/models", s.runtimeModels)
	m.HandleFunc("GET /api/pick-folder", s.canPickFolder)
	m.HandleFunc("POST /api/pick-folder", s.pickFolder)
	m.HandleFunc("POST /api/projects/{project}/settings/import", s.importProjectSettings)
	m.HandleFunc("GET /api/projects/{project}/workflows", s.workflows)
	m.HandleFunc("GET /api/projects/{project}/workflows/{name}", s.workflow)
	m.HandleFunc("POST /api/projects/{project}/workflows/{name}/check", s.checkWorkflow)
	m.HandleFunc("PUT /api/projects/{project}/workflows/{name}", s.saveWorkflow)
	m.HandleFunc("DELETE /api/projects/{project}/workflows/{name}", s.deleteWorkflow)
	m.HandleFunc("POST /api/projects/{project}/workflows/{name}/rename", s.renameWorkflow)
	m.HandleFunc("POST /api/projects/{project}/imports/preview", s.importDefinition(true))
	m.HandleFunc("POST /api/projects/{project}/imports", s.importDefinition(false))
	m.HandleFunc("POST /api/projects/{project}/workflow-changes/check", s.checkWorkflowChanges)
	m.HandleFunc("POST /api/projects/{project}/workflow-changes", s.applyWorkflowChanges)
	m.HandleFunc("GET /api/projects/{project}/changes", s.changes)
	m.HandleFunc("GET /api/projects/{project}/changes/{kind}/{name}/diff", s.changeDiff)
	m.HandleFunc("POST /api/projects/{project}/accept", s.accept)
	m.HandleFunc("POST /api/projects/{project}/decline", s.decline)
	m.HandleFunc("GET /api/projects/{project}/agents", s.agents)
	m.HandleFunc("PUT /api/projects/{project}/agents/{name}", s.saveAgent)
	m.HandleFunc("DELETE /api/projects/{project}/agents/{name}", s.deleteAgent)
	m.HandleFunc("GET /api/projects/{project}/work-items", s.workItems)
	m.HandleFunc("POST /api/work-items/close", s.closeWorkItem)
	m.HandleFunc("GET /api/runs", s.runs)
	m.HandleFunc("POST /api/runs", s.startRun)
	m.HandleFunc("GET /api/runs/{run}", s.run)
	m.HandleFunc("GET /api/runs/{run}/events", s.runEvents)
	m.HandleFunc("GET /api/runs/{run}/spans", s.spans)
	m.HandleFunc("GET /api/runs/{run}/export", s.export)
	m.HandleFunc("POST /api/runs/{run}/cancel", s.cancelRun)
	m.HandleFunc("POST /api/runs/{run}/retry", s.retryFrom)
	m.HandleFunc("POST /api/runs/{run}/mark-done", s.markDone)
	m.HandleFunc("DELETE /api/runs/{run}/workspace", s.deleteWorkspace)
	m.HandleFunc("POST /api/runs/{run}/session", s.openSession)
	m.HandleFunc("POST /api/runs/{run}/steps/{step}/skip", s.skipStep)
	m.HandleFunc("GET /api/runs/{run}/steps/{step}/attempts", s.attempts)
	m.HandleFunc("GET /api/runs/{run}/diff", s.diff)
	m.HandleFunc("GET /api/runs/{run}/steps/{step}/diff", s.diff)
	m.HandleFunc("GET /api/runs/{run}/steps/{step}/attempts/{attempt}/{file}", s.attemptFile)
	m.HandleFunc("GET /api/runs/{run}/files/{file}", s.runFile)
	m.HandleFunc("GET /api/inbox", s.inbox)
	m.HandleFunc("GET /api/workflow-notices", s.workflowNotices)
	m.HandleFunc("POST /api/inbox/{item}/answer", s.answer)
	m.HandleFunc("POST /api/inbox/{item}/dismiss", s.dismiss)
	m.HandleFunc("POST /api/inbox/{item}/retry", s.retryChild)
	m.HandleFunc("GET /api/events", s.events)
	s.triggerRoutes(m)
	m.HandleFunc("GET /api/connector-kinds", s.connectorKinds)
	m.HandleFunc("GET /api/docs/{topic}", s.docs)
	m.HandleFunc("GET /api/docs/{topic}/{file}", s.docs)
	if s.o.Chief != nil {
		m.Handle("/api/projects/{project}/chief", s.o.Chief)
		m.Handle("/api/projects/{project}/chief/", s.o.Chief)
	}
	m.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "no such API endpoint")
	})
	m.Handle("/", s.web())
}

// ServeHTTP checks where the request comes from and that it carries the
// token, then routes it.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// DNS rebinding: a page on another name that resolves to 127.0.0.1
	// still sends its own name as Host.
	if !loopbackHost(r.Host) {
		writeError(w, http.StatusMisdirectedRequest, "Minimill answers only on localhost")
		return
	}
	// Cross-site requests: a browser sends Origin on them; it must be this
	// server. CLI clients send none and rely on the token alone.
	if o := r.Header.Get("Origin"); o != "" && r.Method != http.MethodGet && r.Method != http.MethodHead {
		u, err := url.Parse(o)
		if err != nil || u.Host != r.Host {
			writeError(w, http.StatusForbidden, "cross-origin request refused")
			return
		}
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		if !s.authorized(r) {
			writeError(w, http.StatusUnauthorized, "missing or wrong token: open the GUI with `minimill ui`")
			return
		}
	} else if t := r.URL.Query().Get("token"); t != "" {
		s.exchange(w, r, t)
		return
	}
	s.mux.ServeHTTP(w, r)
}

// exchange trades the token in the URL that `minimill ui` opens for a
// cookie, and sends the browser to the same page without it.
func (s *Server) exchange(w http.ResponseWriter, r *http.Request, token string) {
	if !s.validToken(token) {
		writeError(w, http.StatusUnauthorized, "wrong token: open the GUI with `minimill ui`")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: CookieName, Value: s.o.Token, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
	u := *r.URL
	q := u.Query()
	q.Del("token")
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.RequestURI(), http.StatusSeeOther)
}

func (s *Server) authorized(r *http.Request) bool {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return s.validToken(strings.TrimPrefix(h, "Bearer "))
	}
	if c, err := r.Cookie(CookieName); err == nil {
		return s.validToken(c.Value)
	}
	return false
}

func (s *Server) validToken(t string) bool {
	return subtle.ConstantTimeCompare([]byte(t), []byte(s.o.Token)) == 1
}

func loopbackHost(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	host = strings.Trim(host, "[]")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
