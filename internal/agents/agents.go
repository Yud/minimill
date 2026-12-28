//go:build darwin || linux

// Package agents is agent control: it starts coding agents over the Agent Client Protocol (ACP
// v1, JSON-RPC over the agent's stdio), prompts them, turns their updates
// into a transcript, and serves the Minimill MCP server they call.
//
// What the ACP spike found shapes it: Claude starts
// in a mode that decides permissions itself, so its sessions are switched
// to "default" and every permission request reaches the Host; instructions
// go in as session/new's systemPrompt where the runtime takes one.
//
// Agents run as you'd run them yourself, with their own login, and only a
// minimal environment. In strict mode, a runtime that can (Claude Code)
// gets its model login through the credential proxy: the agent sees only
// the proxy's URL and a placeholder. Strict agents use Minimill's
// sandbox unless the runtime requires its own.
package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Yud/minimill/internal/contracts/agent"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/proc"
	"github.com/Yud/minimill/internal/contracts/sandbox"
	"github.com/Yud/minimill/internal/contracts/secrets"
	"github.com/Yud/minimill/internal/lib/jsonrpc"
	"github.com/Yud/minimill/internal/lib/usage"
)

// runtime is how Minimill starts and sets up one runtime.
type runtime struct {
	// command starts its ACP adapter.
	command []string
	// installCommand is the shell command that installs the adapter, or empty if
	// there is no adapter to install: the runtime's own program is enough.
	installCommand string
	// mode is the permission mode to switch new sessions to, if any.
	mode string
	// A runtime with its own sandbox must accept this mode before a prompt.
	ownSandboxMode string
	strictNotice   string
	sandboxLabel   string
	// toolApproval is the _meta field the adapter sets on a permission
	// request for an MCP tool. With its own sandbox, a strict session
	// allows only those: any other request asks to leave the sandbox.
	toolApproval string
	// toolTimeout is how long the runtime waits for an MCP tool call
	// before giving up on it, or zero for the default.
	toolTimeout time.Duration
	// login is how it takes its model login from the environment, or nil
	// if it can't take one through the credential proxy yet.
	login *modelLogin
	// ownDirs are the variables that move its folders, such as its config
	// folder. A strict session gets empty ones of its own, not yours: each
	// is this folder in the session's temp folder.
	ownDirs map[string]string
	// configDir is its config folder in your home. A strict session can
	// read it only if the runtime still signs in with the login there.
	configDir string
	// blockEnv is set in its environment, over the session's, when the
	// agent disables external MCPs (MCP servers Minimill doesn't provide).
	// With blockMeta, it keeps the agent to Minimill's MCP server, as far
	// as the runtime lets us.
	blockEnv map[string]string
	// blockMeta goes in session/new as _meta when the agent disables
	// external MCPs, for options only the runtime knows.
	blockMeta map[string]any
}

// modelLogin is how a runtime takes its model login from the environment,
// for strict mode's credential proxy.
type modelLogin struct {
	// host is the model's API host: the only one the proxy forwards to.
	host string
	// baseURL is the variable that points the runtime at the proxy.
	baseURL string
	// kinds are the logins it takes, the usual one first. The placeholder
	// goes in the kind's EnvName.
	kinds []agent.LoginKind
}

// claudeLogin: claude-agent-acp sends ANTHROPIC_BASE_URL's calls with
// CLAUDE_CODE_OAUTH_TOKEN as a Bearer token, and ANTHROPIC_API_KEY as
// x-api-key (checked 2026-12-20).
var claudeLogin = &modelLogin{
	host:    "api.anthropic.com",
	baseURL: "ANTHROPIC_BASE_URL",
	kinds: []agent.LoginKind{
		{Kind: "oauth_token", Label: "Claude subscription token", EnvName: "CLAUDE_CODE_OAUTH_TOKEN",
			Help: "Run claude setup-token in a terminal and sign in. It prints the token."},
		{Kind: "api_key", Label: "Anthropic API key", EnvName: "ANTHROPIC_API_KEY",
			Help: "Make one in the Claude Console. Runs are billed to it."},
	},
}

// defaultToolTimeout is assumed for runtimes whose limit we haven't
// measured. Claude's is 300 s, and MCP_TOOL_TIMEOUT doesn't raise it
// through the adapter (checked 2026-12-01 with a 330 s hold).
const defaultToolTimeout = 300 * time.Second

// holdMargin keeps a held tool call clear of the runtime's timeout.
const holdMargin = 30 * time.Second

var runtimes = map[string]runtime{
	// Claude Code: strictMcpConfig (Claude Code's --strict-mcp-config)
	// loads only the MCP servers session/new names, so none from your
	// settings, plugins or a project's .mcp.json, and no claude.ai
	// connectors. ENABLE_CLAUDEAI_MCP_SERVERS=false turns the connectors
	// off as well (claude-agent-acp v0.113.0, checked 2026-12-20).
	"claude-code": {command: []string{"claude-agent-acp"}, installCommand: "npm install -g @agentclientprotocol/claude-agent-acp", mode: "default", toolTimeout: 300 * time.Second, login: claudeLogin, ownDirs: map[string]string{"CLAUDE_CONFIG_DIR": "config", "CLAUDE_CODE_TMPDIR": "."},
		blockEnv:  map[string]string{"ENABLE_CLAUDEAI_MCP_SERVERS": "false"},
		blockMeta: map[string]any{"claudeCode": map[string]any{"options": map[string]any{"strictMcpConfig": true}}}},
	// Codex: codex-acp adds session/new's MCP servers to the ones in
	// ~/.codex/config.toml. Strict sessions get a separate Codex home.
	"codex": {command: []string{"codex-acp"}, installCommand: "npm install -g @agentclientprotocol/codex-acp", ownSandboxMode: "agent", sandboxLabel: "Codex's own sandbox", toolApproval: "is_mcp_tool_approval",
		strictNotice: "Codex agents don't use Minimill's sandbox. They run in Codex's own sandbox. Other steps still use strict mode."},
	// Grok Build: it signs in with its own login (`grok`, then the xAI API
	// key or a Cursor account) and takes no system prompt, so instructions
	// go before the first prompt. Its session/new doesn't check the login.
	// The variables turn off the MCP servers it takes from Claude's and
	// Cursor's config, and grok.com's connectors. The servers in
	// ~/.grok/config.toml and plugins still load: no variable or flag
	// turns them off (grok 2026-12, checked with `grok inspect`).
	"grok": {command: []string{"grok", "--no-auto-update", "agent", "stdio"}, mode: "default", configDir: ".grok",
		blockEnv: map[string]string{"GROK_CLAUDE_MCPS_ENABLED": "false", "GROK_CURSOR_MCPS_ENABLED": "false", "GROK_MANAGED_MCPS_ENABLED": "false"}},
}

// aliases are old runtime names that still work. Cursor's CLI became Grok
// Build (2026-12): its `agent` is the same binary as `grok`, and `agent acp`
// is gone.
var aliases = map[string]string{"cursor": "grok"}

// passEnv is what agents see of Minimill's own environment.
var passEnv = []string{"PATH", "HOME", "USER", "LOGNAME", "SHELL", "TMPDIR", "LANG", "LC_ALL", "TERM"}

// Options configure a Manager.
type Options struct {
	Supervisor proc.Supervisor
	// Proxies start the credential proxy for model logins in strict mode.
	Proxies secrets.Proxies
	// Sandbox is required for strict agents.
	Sandbox sandbox.Sandbox
	// Commands override how a runtime's ACP adapter is started, by
	// runtime name: the executable and its arguments.
	Commands map[string][]string
	// Getenv reads Minimill's own environment; nil means os.LookupEnv.
	Getenv func(string) (string, bool)
	Logger *slog.Logger
	// Docs reads the guides built into the binary, for the docs tool
	// every step session has: a topic's guide, or one of its files when
	// file isn't empty. Nil leaves the tool out.
	Docs func(topic, file string) ([]byte, error)
	// Now is the clock the model cache goes by; nil means time.Now.
	Now func() time.Time
}

// Manager implements contracts/agent.Runtimes.
type Manager struct {
	o Options

	mu     sync.Mutex
	mcp    *mcpServer
	models map[string]*modelEntry
}

var _ agent.Runtimes = (*Manager)(nil)

// New returns a Manager. Close it to stop the MCP server.
func New(o Options) (*Manager, error) {
	if o.Supervisor == nil {
		return nil, errors.New("agents: Supervisor is required")
	}
	if o.Getenv == nil {
		o.Getenv = os.LookupEnv
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Manager{o: o}, nil
}

// Close stops the MCP server. Sessions should be closed first.
func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.mcp == nil {
		return nil
	}
	err := m.mcp.close()
	m.mcp = nil
	return err
}

func (m *Manager) command(name string) ([]string, runtime, error) {
	if to, ok := aliases[name]; ok {
		name = to
	}
	rt, ok := runtimes[name]
	cmd := rt.command
	if c, set := m.o.Commands[name]; set && len(c) > 0 {
		cmd, ok = c, true
	}
	if !ok {
		return nil, rt, fmt.Errorf("%w %q: Minimill knows %s", agent.ErrUnknownRuntime, name, strings.Join(m.Known(), ", "))
	}
	path, err := exec.LookPath(cmd[0])
	if err != nil {
		return nil, rt, fmt.Errorf("runtime %s: %s isn't installed or isn't on PATH", name, cmd[0])
	}
	return append([]string{path}, cmd[1:]...), rt, nil
}

// Known lists the runtimes Minimill can start.
func (m *Manager) Known() []string {
	return slices.Sorted(maps.Keys(runtimes))
}

// InstallCommand is the shell command that installs a runtime's ACP adapter, or
// empty if it needs none.
func (m *Manager) InstallCommand(runtime string) string {
	return runtimes[runtime].installCommand
}

// StrictNotice explains a runtime's exception to strict mode.
func (m *Manager) StrictNotice(name string) string { return runtimes[name].strictNotice }

// Logins lists the model logins a runtime takes in strict mode, or nil if
// it takes none through the credential proxy yet.
func (m *Manager) Logins(runtime string) []agent.LoginKind {
	if l := runtimes[runtime].login; l != nil {
		return slices.Clone(l.kinds)
	}
	return nil
}

// Check implements agent.Runtimes.
func (m *Manager) Check(_ context.Context, runtime string) error {
	_, _, err := m.command(runtime)
	return err
}

// Test starts a runtime and opens a session without sending a prompt, so
// it spends nothing: it finds a missing adapter, an adapter that can't
// speak to Minimill, and a runtime you haven't logged in to. The models
// the session lists are kept for Models.
func (m *Manager) Test(ctx context.Context, runtime string) error {
	e := m.modelEntry(runtime)
	e.mu.Lock()
	defer e.mu.Unlock()
	_, err := m.probe(ctx, runtime, e)
	return err
}

// modelsTTL is how long a runtime's model list is kept: opening a session
// to ask takes seconds (grok's about 3), and the list changes when the
// runtime is updated.
const modelsTTL = 24 * time.Hour

// modelEntry is a runtime's cached model list. Its mutex makes concurrent
// askers wait for one session instead of opening one each.
type modelEntry struct {
	mu   sync.Mutex
	at   time.Time
	list agent.Models
}

// Models lists the models a runtime offers. The first ask opens a session
// without a prompt (see Test); the answer is kept for modelsTTL. Failures
// aren't kept.
func (m *Manager) Models(ctx context.Context, runtime string) (agent.Models, error) {
	e := m.modelEntry(runtime)
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.at.IsZero() && m.o.Now().Sub(e.at) < modelsTTL {
		return e.list, nil
	}
	return m.probe(ctx, runtime, e)
}

func (m *Manager) modelEntry(runtime string) *modelEntry {
	if to, ok := aliases[runtime]; ok {
		runtime = to
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.models == nil {
		m.models = map[string]*modelEntry{}
	}
	e := m.models[runtime]
	if e == nil {
		e = &modelEntry{}
		m.models[runtime] = e
	}
	return e
}

// probe opens a session without a prompt in an empty folder, keeps the
// models it lists in e (whose lock the caller holds), and closes it.
func (m *Manager) probe(ctx context.Context, runtime string, e *modelEntry) (agent.Models, error) {
	dir, err := os.MkdirTemp("", "minimill-runtime-test-")
	if err != nil {
		return agent.Models{}, err
	}
	defer os.RemoveAll(dir)
	s, err := m.start(ctx, agent.SessionSpec{Runtime: runtime, Dir: dir, Host: idleHost{}})
	if err != nil {
		return agent.Models{}, err
	}
	if err := s.Close(); err != nil {
		return agent.Models{}, err
	}
	e.list, e.at = s.models, m.o.Now()
	return s.models, nil
}

// idleHost is the host of a session that never gets a prompt.
type idleHost struct{}

func (idleHost) SetOutput(context.Context, json.RawMessage) error {
	return errors.New("not running a step")
}
func (idleHost) AskHuman(context.Context, agent.Question) (agent.Answer, error) {
	return agent.Answer{}, errors.New("not running a step")
}
func (idleHost) WaitFor(context.Context, agent.Wait) error {
	return errors.New("not running a step")
}
func (idleHost) ReportProgress(context.Context, string) error { return nil }
func (idleHost) Permission(context.Context, agent.PermissionRequest) agent.Decision {
	return agent.RejectOnce
}

// Start implements agent.Runtimes.
func (m *Manager) Start(ctx context.Context, spec agent.SessionSpec) (agent.Session, error) {
	s, err := m.start(ctx, spec)
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (m *Manager) start(ctx context.Context, spec agent.SessionSpec) (*session, error) {
	if spec.Strict && m.o.Sandbox == nil {
		return nil, sandbox.ErrUnavailable
	}
	if spec.Host == nil || spec.Dir == "" {
		return nil, errors.New("agents: Start needs a Host and a Dir")
	}
	cmd, rt, err := m.command(spec.Runtime)
	if err != nil {
		return nil, err
	}
	toolList, schema, err := tools(spec.OutputSchema)
	if err != nil {
		return nil, err
	}
	own, extra := map[string]agent.Tool{}, map[string]agent.Tool{}
	var notes []string
	off := map[string]bool{}
	for _, name := range spec.DisableTools {
		if name != "set_output" { // a step can't finish without it
			off[name] = true
		}
	}
	if len(spec.Tools) > 0 {
		toolList, schema = ownTools(spec.Tools), nil
		for _, t := range spec.Tools {
			own[t.Name] = t
		}
	} else {
		extras := spec.Extra
		if m.o.Docs != nil {
			extras = append([]agent.Tool{DocsTool(m.o.Docs)}, extras...)
		}
		for _, t := range extras {
			if _, builtin := stepTools[t.Name]; builtin || off[t.Name] {
				continue
			}
			if _, dup := extra[t.Name]; dup {
				continue
			}
			extra[t.Name] = t
			if t.Guidance != "" && !slices.Contains(notes, t.Guidance) {
				notes = append(notes, t.Guidance)
			}
			toolList = append(toolList, ownTools([]agent.Tool{t})...)
		}
	}
	if len(spec.Tools) == 0 {
		toolList = slices.DeleteFunc(toolList, func(e any) bool {
			m, _ := e.(map[string]any)
			name, _ := m["name"].(string)
			return off[name]
		})
	} else {
		off = nil // its own tools replace the step's
	}
	mcp, err := m.mcpServer()
	if err != nil {
		return nil, err
	}
	env, closeProxy := spec.Env, func() error { return nil }
	if spec.Strict && rt.login != nil {
		if env, closeProxy, err = m.proxyLogin(ctx, spec, rt.login); err != nil {
			return nil, err
		}
	}
	if spec.DisableExternalMCPs && len(rt.blockEnv) > 0 {
		env = maps.Clone(env)
		if env == nil {
			env = map[string]string{}
		}
		maps.Copy(env, rt.blockEnv)
	}

	ps := base.ProcSpec{Path: cmd[0], Args: cmd[1:], Dir: spec.Dir, Name: "agent:" + spec.Runtime}
	if spec.Strict && rt.ownSandboxMode != "" {
		// Codex's sandbox covers commands, but local MCP servers start
		// outside it. Share only the login, never the personal server list.
		home, ok := m.o.Getenv("HOME")
		if !ok || !filepath.IsAbs(home) {
			_ = closeProxy()
			return nil, errors.New("strict mode: Codex needs an absolute HOME")
		}
		if !filepath.IsAbs(os.TempDir()) {
			_ = closeProxy()
			return nil, errors.New("strict mode: Codex needs an absolute temporary directory")
		}
		dir, err := os.MkdirTemp("", "minimill-codex-")
		if err != nil {
			_ = closeProxy()
			return nil, fmt.Errorf("strict mode: creating Codex home: %w", err)
		}
		release := closeProxy
		closeProxy = func() error {
			return errors.Join(os.RemoveAll(dir), release())
		}
		if err := os.Symlink(filepath.Join(home, ".codex", "auth.json"), filepath.Join(dir, "auth.json")); err != nil {
			_ = closeProxy()
			return nil, fmt.Errorf("strict mode: linking Codex login: %w", err)
		}
		env = maps.Clone(env)
		if env == nil {
			env = map[string]string{}
		}
		// The adapter trusts the workspace unless told otherwise, and then
		// Codex starts the MCP servers in the repo's own .codex/config.toml.
		projects := map[string]any{spec.Dir: map[string]string{"trust_level": "untrusted"}}
		if real, err := filepath.EvalSymlinks(spec.Dir); err == nil {
			projects[real] = projects[spec.Dir]
		}
		// Send approval requests to Minimill and keep command caches in
		// the session's writable temporary directory.
		cache := filepath.Join(dir, "cache")
		config, err := json.Marshal(map[string]any{
			"projects":           projects,
			"approvals_reviewer": "user",
			"shell_environment_policy": map[string]any{
				"set": map[string]string{
					"XDG_CACHE_HOME":    cache,
					"GOCACHE":           filepath.Join(cache, "go-build"),
					"GOMODCACHE":        filepath.Join(cache, "go-mod"),
					"npm_config_cache":  filepath.Join(cache, "npm"),
					"YARN_CACHE_FOLDER": filepath.Join(cache, "yarn"),
					"PIP_CACHE_DIR":     filepath.Join(cache, "pip"),
					"UV_CACHE_DIR":      filepath.Join(cache, "uv"),
				},
			},
		})
		if err != nil {
			_ = closeProxy()
			return nil, fmt.Errorf("strict mode: writing Codex settings: %w", err)
		}
		env["CODEX_CONFIG"] = string(config)
		env["CODEX_HOME"] = dir
		env["INITIAL_AGENT_MODE"] = rt.ownSandboxMode
		ps.Env = m.env(env)
	} else if spec.Strict {
		closeProxy, err = m.sandbox(&ps, rt, spec.Project, env, closeProxy)
		if err != nil {
			return nil, err
		}
	} else {
		ps.Env = m.env(env)
	}
	p, err := m.o.Supervisor.Start(ctx, ps)
	if err != nil {
		_ = closeProxy()
		return nil, fmt.Errorf("starting %s: %w", spec.Runtime, err)
	}
	limit := rt.toolTimeout
	if limit == 0 {
		limit = defaultToolTimeout
	}
	s := &session{spec: spec, proc: p, closeProxy: closeProxy, turnCtx: context.Background(), turnCancel: func() {}, maxHold: limit - holdMargin}
	s.conn = jsonrpc.NewConn(p.Stdout(), p.Stdin(), s.handle)
	url, unregister, err := mcp.register(&mcpSession{host: spec.Host, schema: schema, toolList: toolList, own: own, extra: extra, notes: notes, off: off, record: s.record, turn: s.turn, maxHold: s.maxHold})
	if err != nil {
		s.kill()
		_ = closeProxy()
		return nil, err
	}
	s.unregister = unregister
	if err := s.open(ctx, url, rt); err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("%s: %w", spec.Runtime, err)
	}
	return s, nil
}

func (m *Manager) mcpServer() (*mcpServer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.mcp == nil {
		s, err := startMCP()
		if err != nil {
			return nil, err
		}
		m.mcp = s
	}
	return m.mcp, nil
}

// proxyLogin starts the credential proxy for the session's model login. It
// returns the session's environment with the proxy's URL and the
// placeholder in place of any login, and a func that stops the proxy.
func (m *Manager) proxyLogin(ctx context.Context, spec agent.SessionSpec, l *modelLogin) (map[string]string, func() error, error) {
	if spec.Login == nil {
		return nil, nil, fmt.Errorf("strict mode: %s needs a login it can take through Minimill's proxy: add it in Project settings, under Strict mode (runtimes.%s.login in the settings file)", spec.Runtime, spec.Runtime)
	}
	i := slices.IndexFunc(l.kinds, func(k agent.LoginKind) bool { return k.Kind == spec.Login.Kind })
	if i < 0 {
		return nil, nil, fmt.Errorf("strict mode: %s can't take a login of kind %q", spec.Runtime, spec.Login.Kind)
	}
	if m.o.Proxies == nil {
		return nil, nil, errors.New("strict mode: this Minimill can't run the credential proxy for model logins")
	}
	px, err := m.o.Proxies.StartProxy(ctx, spec.Login.Scope, secrets.Ref(spec.Login.Ref), []string{l.host})
	if err != nil {
		return nil, nil, fmt.Errorf("strict mode: starting the proxy for %s's login: %w", spec.Runtime, err)
	}
	env := maps.Clone(spec.Env)
	if env == nil {
		env = map[string]string{}
	}
	for _, k := range l.kinds {
		delete(env, k.EnvName)
	}
	env[l.baseURL] = px.BaseURL + "/" + l.host
	env[l.kinds[i].EnvName] = px.Placeholder
	return env, px.Close, nil
}

// sandbox wraps ps in the sandbox, with env and a temp folder of its own:
// the one place it may write besides its workspace. It returns release
// with the temp folder's removal added.
func (m *Manager) sandbox(ps *base.ProcSpec, rt runtime, project string, env map[string]string, release func() error) (func() error, error) {
	tmp, err := os.MkdirTemp("", "minimill-agent-")
	if err != nil {
		_ = release()
		return nil, err
	}
	both := func() error {
		_ = os.RemoveAll(tmp)
		return release()
	}
	env = maps.Clone(env)
	if env == nil {
		env = map[string]string{}
	}
	env["TMPDIR"] = tmp
	policy := sandbox.Policy{Write: []string{ps.Dir, tmp}, Project: project}
	for k, dir := range rt.ownDirs {
		env[k] = filepath.Join(tmp, dir)
	}
	if home, ok := m.o.Getenv("HOME"); ok && rt.configDir != "" {
		policy.Read = []string{filepath.Join(home, rt.configDir)}
	}
	ps.Env = m.env(env)
	if *ps, err = m.o.Sandbox.Wrap(*ps, policy); err != nil {
		_ = both()
		return nil, fmt.Errorf("sandbox: %w", err)
	}
	return both, nil
}

func (m *Manager) env(extra map[string]string) []string {
	var env []string
	for _, k := range passEnv {
		if _, set := extra[k]; set {
			continue
		}
		if v, ok := m.o.Getenv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	keys := make([]string, 0, len(extra))
	for k := range extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, k+"="+extra[k])
	}
	return env
}

// session implements agent.Session.
type session struct {
	spec         agent.SessionSpec
	proc         proc.Proc
	conn         *jsonrpc.Conn
	id           string
	canClose     bool
	models       agent.Models
	sandboxLabel string
	toolApproval string
	unregister   func()
	closeProxy   func() error
	maxHold      time.Duration
	// pendingInstructions go before the first prompt when the runtime
	// can't take a system prompt.
	pendingInstructions string

	mu         sync.Mutex
	turnCtx    context.Context
	turnCancel context.CancelFunc
	closed     bool
}

// open runs initialize and session/new, then sets the mode and model.
func (s *session) open(ctx context.Context, mcpURL string, rt runtime) error {
	cx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var init struct {
		ProtocolVersion int `json:"protocolVersion"`
		Capabilities    struct {
			MCP struct {
				HTTP bool `json:"http"`
			} `json:"mcpCapabilities"`
			Session struct {
				SystemPrompt *json.RawMessage `json:"systemPrompt"`
				Close        *json.RawMessage `json:"close"`
			} `json:"sessionCapabilities"`
		} `json:"agentCapabilities"`
	}
	if err := s.conn.Call(cx, "initialize", map[string]any{
		"protocolVersion": 1,
		// Agents do their own file and shell work: no fs or terminal.
		"clientCapabilities": map[string]any{
			"fs": map[string]any{"readTextFile": false, "writeTextFile": false}, "terminal": false,
		},
		"clientInfo": map[string]any{"name": "minimill", "version": "0"},
	}, &init); err != nil {
		return fmt.Errorf("initialize: %w", s.explain(err))
	}
	if init.ProtocolVersion != 1 {
		return fmt.Errorf("it speaks ACP version %d; Minimill speaks 1", init.ProtocolVersion)
	}
	if !init.Capabilities.MCP.HTTP {
		return errors.New("it can't reach MCP servers over HTTP, which Minimill's tools need")
	}
	s.canClose = init.Capabilities.Session.Close != nil

	params := map[string]any{
		"cwd":        s.spec.Dir,
		"mcpServers": []any{map[string]any{"type": "http", "name": "minimill", "url": mcpURL, "headers": []any{}}},
	}
	if s.spec.DisableExternalMCPs && rt.blockMeta != nil {
		params["_meta"] = rt.blockMeta
	}
	if s.spec.Instructions != "" {
		if init.Capabilities.Session.SystemPrompt != nil {
			params["systemPrompt"] = map[string]any{"mode": "append", "content": []any{map[string]any{"type": "text", "text": s.spec.Instructions}}}
		} else {
			s.pendingInstructions = s.spec.Instructions
		}
	}
	var sess struct {
		SessionID     string         `json:"sessionId"`
		ConfigOptions []configOption `json:"configOptions"`
	}
	if err := s.conn.Call(cx, "session/new", params, &sess); err != nil {
		return fmt.Errorf("session/new: %w", s.explain(err))
	}
	s.id = sess.SessionID
	s.models = modelsOf(sess.ConfigOptions)
	if s.spec.Strict && rt.ownSandboxMode != "" {
		if err := s.setOption(cx, "mode", rt.ownSandboxMode); err != nil {
			return fmt.Errorf("strict mode: cannot enable %s (mode %s): %w", rt.sandboxLabel, rt.ownSandboxMode, err)
		}
		s.sandboxLabel, s.toolApproval = rt.sandboxLabel, rt.toolApproval
	} else if rt.mode != "" {
		if err := s.setOption(cx, "mode", rt.mode); err != nil {
			return fmt.Errorf("setting permission mode %s: %w", rt.mode, err)
		}
	}
	if s.spec.Model != "" {
		if err := s.setOption(cx, "model", s.spec.Model); err != nil {
			return fmt.Errorf("setting model %s: %w", s.spec.Model, err)
		}
	}
	return nil
}

// configOption is a session config option of ACP's session/new: a select
// whose options are plain values or groups of them. Other kinds (a boolean
// has a true/false currentValue) are read without failing, and skipped.
type configOption struct {
	ID           string          `json:"id"`
	Category     string          `json:"category"`
	CurrentValue json.RawMessage `json:"currentValue"`
	Options      []selectOption  `json:"options"`
}

type selectOption struct {
	Value       string         `json:"value"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Options     []selectOption `json:"options"` // a group's
}

// modelsOf finds the model option: category "model", or id "model", the
// one setOption sets.
func modelsOf(opts []configOption) agent.Models {
	out := agent.Models{Models: []agent.Model{}}
	for _, o := range opts {
		if o.Category != "model" && o.ID != "model" {
			continue
		}
		_ = json.Unmarshal(o.CurrentValue, &out.Current)
		var add func([]selectOption)
		add = func(list []selectOption) {
			for _, v := range list {
				if v.Value == "" {
					add(v.Options)
					continue
				}
				out.Models = append(out.Models, agent.Model{Value: v.Value, Name: v.Name, Description: v.Description})
			}
		}
		add(o.Options)
		break
	}
	return out
}

func (s *session) setOption(ctx context.Context, id, value string) error {
	err := s.conn.Call(ctx, "session/set_config_option", map[string]any{"sessionId": s.id, "configId": id, "value": value}, nil)
	if err != nil && id == "mode" {
		err = s.conn.Call(ctx, "session/set_mode", map[string]any{"sessionId": s.id, "modeId": value}, nil)
	}
	return err
}

// explain turns ACP's "authentication required" into what to do.
func (s *session) explain(err error) error {
	var re *jsonrpc.Error
	if errors.As(err, &re) && strings.Contains(strings.ToLower(re.Message), "auth") {
		return fmt.Errorf("%w: log in to %s first, as you would to use it yourself", err, s.spec.Runtime)
	}
	return err
}

// turn returns the context of the turn in progress.
func (s *session) turn() context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turnCtx
}

// Prompt implements agent.Session.
func (s *session) Prompt(ctx context.Context, text string) (turn agent.Turn, err error) {
	if s.sandboxLabel != "" {
		defer func() {
			label, _ := json.Marshal(map[string]string{"sandbox": s.sandboxLabel})
			turn.Usage = usage.Add(turn.Usage, label)
		}()
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return agent.Turn{}, errors.New("the session is closed")
	}
	s.turnCtx, s.turnCancel = context.WithCancel(context.Background())
	if s.pendingInstructions != "" {
		text = s.pendingInstructions + "\n\n---\n\n" + text
		s.pendingInstructions = ""
	}
	s.mu.Unlock()
	s.record("prompt", map[string]any{"text": text})

	type result struct {
		res struct {
			StopReason string          `json:"stopReason"`
			Usage      json.RawMessage `json:"usage"`
			Meta       struct {
				Usage json.RawMessage `json:"usage"`
			} `json:"_meta"`
		}
		err error
	}
	done := make(chan result, 1)
	go func() {
		var r result
		r.err = s.conn.Call(context.Background(), "session/prompt", map[string]any{
			"sessionId": s.id,
			"prompt":    []any{map[string]any{"type": "text", "text": text}},
		}, &r.res)
		done <- r
	}()
	var r result
	select {
	case r = <-done:
	case <-ctx.Done():
		// Ask the agent to stop, and give it a moment to say so.
		_ = s.Cancel()
		select {
		case r = <-done:
		case <-time.After(10 * time.Second):
			return agent.Turn{}, ctx.Err()
		}
	}
	if r.err != nil {
		return agent.Turn{}, fmt.Errorf("session/prompt: %w", s.explain(r.err))
	}
	spent := r.res.Usage
	if len(spent) == 0 || string(spent) == "null" {
		spent = numbers(r.res.Meta.Usage) // Grok reports it under _meta
	}
	model := s.spec.Model
	if model == "" {
		model = s.models.Current
	}
	return agent.Turn{StopReason: r.res.StopReason, Usage: spent, Model: model}, nil
}

// numbers keeps a usage report's numbers: nested breakdowns (Grok's
// per-model one) wouldn't add up across turns.
func numbers(u json.RawMessage) json.RawMessage {
	var m map[string]any
	if json.Unmarshal(u, &m) != nil || m == nil {
		return nil
	}
	for k, v := range m {
		if _, ok := v.(float64); !ok {
			delete(m, k)
		}
	}
	out, _ := json.Marshal(m)
	return out
}

// Cancel implements agent.Session.
func (s *session) Cancel() error {
	s.mu.Lock()
	cancel := s.turnCancel
	s.mu.Unlock()
	err := s.conn.Notify("session/cancel", map[string]any{"sessionId": s.id})
	cancel() // open permission requests and tool calls
	return err
}

// Close implements agent.Session.
func (s *session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.turnCancel()
	s.mu.Unlock()
	if s.canClose && s.id != "" {
		cx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = s.conn.Call(cx, "session/close", map[string]any{"sessionId": s.id}, nil)
		cancel()
	}
	if s.unregister != nil {
		s.unregister()
	}
	_ = s.proc.Stdin().Close()
	exited := make(chan struct{})
	go func() { _ = s.proc.Wait(); close(exited) }()
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
	}
	s.kill()
	s.conn.Close()
	if s.closeProxy != nil {
		_ = s.closeProxy()
	}
	return nil
}

// MaxHold implements agent.Session.
func (s *session) MaxHold() time.Duration { return s.maxHold }

// kill stops the adapter and everything it started.
func (s *session) kill() { _ = s.proc.Kill() }

// handle serves the agent's requests and notifications.
func (s *session) handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case "session/update":
		s.update(params)
		return nil, nil
	case "session/request_permission":
		return s.permission(params), nil
	}
	return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "Minimill doesn't serve " + method}
}

func (s *session) permission(params json.RawMessage) any {
	var p struct {
		ToolCall struct {
			Title string `json:"title"`
			Kind  string `json:"kind"`
		} `json:"toolCall"`
		Options []struct {
			OptionID string `json:"optionId"`
			Kind     string `json:"kind"`
		} `json:"options"`
		Meta map[string]any `json:"_meta"`
	}
	_ = json.Unmarshal(params, &p)
	cancelled := map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}
	turn := s.turn()
	if turn.Err() != nil {
		return cancelled
	}
	var d agent.Decision
	if s.sandboxLabel != "" && p.Meta[s.toolApproval] != true {
		d = agent.RejectOnce // the runtime's own sandbox is the only one here
	} else {
		d = s.spec.Host.Permission(turn, agent.PermissionRequest{Title: p.ToolCall.Title, Kind: p.ToolCall.Kind, Raw: params})
	}
	s.record("permission", map[string]any{"title": p.ToolCall.Title, "kind": p.ToolCall.Kind, "decision": d})
	if turn.Err() != nil {
		return cancelled
	}
	for _, o := range p.Options {
		if o.Kind == string(d) {
			return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": o.OptionID}}
		}
	}
	return cancelled // the agent didn't offer what was decided
}

func (s *session) update(params json.RawMessage) {
	var p struct {
		Update map[string]json.RawMessage `json:"update"`
	}
	if json.Unmarshal(params, &p) != nil || p.Update == nil {
		return
	}
	u := agent.Update{At: time.Now()}
	_ = json.Unmarshal(p.Update["sessionUpdate"], &u.Kind)
	switch u.Kind {
	case "agent_message_chunk", "agent_thought_chunk", "user_message_chunk":
		var c struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(p.Update["content"], &c)
		u.Text = c.Text
	default:
		delete(p.Update, "sessionUpdate")
		u.Data, _ = json.Marshal(p.Update)
	}
	s.emit(u)
}

// record adds one of Minimill's own entries to the transcript.
func (s *session) record(kind string, data any) {
	u := agent.Update{At: time.Now(), Kind: kind}
	if m, ok := data.(map[string]any); ok && kind == "prompt" {
		u.Text, _ = m["text"].(string)
	} else {
		u.Data, _ = json.Marshal(data)
	}
	s.emit(u)
}

func (s *session) emit(u agent.Update) {
	if s.spec.OnUpdate != nil {
		s.spec.OnUpdate(u)
	}
}
