package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/Yud/minimill/internal/config"
	"github.com/Yud/minimill/internal/connectors/build"
	"github.com/Yud/minimill/internal/connectors/builtin"
	"github.com/Yud/minimill/internal/connectors/host"
	"github.com/Yud/minimill/internal/contracts/base"
	contract "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
	sandboxc "github.com/Yud/minimill/internal/contracts/sandbox"
	secretsc "github.com/Yud/minimill/internal/contracts/secrets"
	"github.com/Yud/minimill/internal/proc"
	"github.com/Yud/minimill/internal/sandbox"
	"github.com/Yud/minimill/internal/secrets"
	"github.com/Yud/minimill/shipped"
	"github.com/Yud/minimill/shipped/docs"
)

func newRegistry() (*config.Registry, error) {
	return config.New(config.Options{
		Version: version,
		CanonicalRef: func(ref string) (string, error) {
			c, err := secrets.Canonical(secretsc.Ref(ref))
			return string(c), err
		},
		Actions:      builtinActions(),
		Events:       builtinEvents(),
		AgentTools:   builtinAgentTools(),
		TicketSchema: builtinTicketSchemas(),
		Builtin:      shipped.FS(),
		Changelog:    docs.ChangelogData(),
		BuiltinConnector: func(name string) bool {
			_, ok := builtin.New(name)
			return ok
		},
	})
}

// builtinTicketSchemas gives the built-in trackers' ticket.get output
// schemas, by connector name, so a project's base_from_ticket field can
// be checked against them.
func builtinTicketSchemas() func(string) (json.RawMessage, bool) {
	known := map[string]json.RawMessage{}
	for _, name := range builtin.Names() {
		m, _ := builtin.Manifest(name)
		if own, _ := m.OwnOperation(connector.Tracker, "ticket.get"); own != "" {
			known[name] = m.Reads[own].OutputSchema
		}
	}
	return func(name string) (json.RawMessage, bool) {
		s, ok := known[name]
		return s, ok
	}
}

// builtinActions lets workflows' action steps be checked against the
// built-in connectors' manifests: an action step can call a connector's
// action or read, named <connector>.<operation>, or an interface's.
func builtinActions() func(string) (bool, bool) {
	type op struct{ outward bool }
	ops := map[string]op{}
	for _, name := range builtin.Names() {
		m, _ := builtin.Manifest(name)
		for o, def := range m.Actions {
			ops[name+"."+o] = op{outward: def.Outward}
		}
		for o := range m.Reads {
			ops[name+"."+o] = op{}
		}
	}
	// And an interface's, <interface>.<operation>, which the connector
	// serving it at run time performs.
	for iname, iface := range connector.Interfaces {
		for o, def := range iface.Actions {
			ops[iname+"."+o] = op{outward: def.Outward}
		}
		for o := range iface.Reads {
			ops[iname+"."+o] = op{}
		}
	}
	return func(action string) (bool, bool) {
		o, ok := ops[action]
		return o.outward, ok
	}
}

// builtinAgentTools lets agents' and agent steps' tools be checked: a tool
// is a built-in connector's read or action offered to agents,
// <connector>.<op>, or the interface operation it implements,
// <interface>.<op>.
func builtinAgentTools() func(string) bool {
	known := map[string]bool{}
	add := func(name string, m connector.Manifest, ops map[string]connector.Operation, action bool) {
		for op, def := range ops {
			if !def.Agent {
				continue
			}
			known[name+"."+op] = true
			if iface := m.InterfaceOperationOf(op, action); iface != "" {
				known[iface] = true
			}
		}
	}
	for _, name := range builtin.Names() {
		m, _ := builtin.Manifest(name)
		add(name, m, m.Reads, false)
		add(name, m, m.Actions, true)
	}
	return func(tool string) bool { return known[tool] }
}

// builtinEvents lets route steps' cases and triggers be checked: an
// event is a built-in connector's own, <connector>.<event>, or an
// interface's, with its payload schema. An interface event's payload is
// the reporting connector's own, so its schema is any of the interface's
// and those of the connectors implementing it (anyOf): a field one
// connector adds, such as Asana's project, isn't unknown.
func builtinEvents() func(string) (json.RawMessage, bool) {
	known := map[string]json.RawMessage{}
	impl := map[string][]json.RawMessage{}
	for _, name := range builtin.Names() {
		m, _ := builtin.Manifest(name)
		for e, def := range m.Events {
			known[e] = def.PayloadSchema
			if iface := m.InterfaceEventOf(e); iface != "" && len(def.PayloadSchema) > 0 {
				impl[iface] = append(impl[iface], def.PayloadSchema)
			}
		}
	}
	for iname, iface := range connector.Interfaces {
		for e, def := range iface.Events {
			name := iname + "." + e
			known[name] = def.PayloadSchema
			if len(impl[name]) > 0 {
				branches := append([]json.RawMessage{def.PayloadSchema}, impl[name]...)
				if merged, err := json.Marshal(map[string]any{"anyOf": branches}); err == nil {
					known[name] = merged
				}
			}
		}
	}
	return func(event string) (json.RawMessage, bool) {
		s, ok := known[event]
		return s, ok
	}
}

func configCmd(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: minimill config validate [repo…] | config show <repo>")
	}
	reg, err := newRegistry()
	if err != nil {
		return err
	}
	switch args[0] {
	case "validate":
		repos := make([]contract.RepoPath, 0, len(args)-1)
		for _, a := range args[1:] {
			repos = append(repos, contract.RepoPath(a))
		}
		problems := reg.Validate(repos...)
		for _, p := range problems {
			fmt.Fprintln(stdout, p)
		}
		broken := 0
		for _, b := range reg.Triggers() {
			if b.Broken != "" {
				broken++
				fmt.Fprintf(stdout, "%s: warning: trigger %s is broken: %s\n", b.Source, b.Workflow, b.Broken)
			}
		}
		if len(problems) > 0 {
			return fmt.Errorf("%d problem(s)", len(problems))
		}
		fmt.Fprintf(stdout, "ok: %d trigger(s)", len(reg.Triggers()))
		if broken > 0 {
			fmt.Fprintf(stdout, ", %d broken", broken)
		}
		fmt.Fprintln(stdout)
		return nil
	case "show":
		if len(args) != 2 {
			return fmt.Errorf("usage: minimill config show <repo>")
		}
		s, err := reg.Settings(contract.RepoPath(args[1]))
		if err != nil {
			return err
		}
		js, err := json.Marshal(s)
		if err != nil {
			return err
		}
		y, err := yaml.JSONToYAML(js)
		if err != nil {
			return err
		}
		_, err = stdout.Write(y)
		return err
	}
	return fmt.Errorf("unknown config command %q", args[0])
}

// connectorCheck runs `minimill connector check <repo> <connector>`: it
// starts the connector with the credential the repo's folder configs
// declare and asks it to authenticate.
func connectorCheck(args []string, stdout io.Writer) error {
	if len(args) != 2 {
		return fmt.Errorf("usage: minimill connector check <repo> <connector>")
	}
	reg, err := newRegistry()
	if err != nil {
		return err
	}
	repo, name := contract.RepoPath(args[0]), args[1]
	s, err := reg.Settings(repo)
	if err != nil {
		return err
	}
	c, ok := s.Connectors[name]
	if !ok {
		return fmt.Errorf("no config above %s configures connector %q", s.Path, name)
	}
	h, closeHost, err := newHost(reg, []contract.RepoPath{s.Path})
	if err != nil {
		return err
	}
	defer closeHost()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := h.Check(ctx, c.Scope, name)
	if err != nil {
		return fmt.Errorf("%s (configured in %s): %w", name, c.Scope, err)
	}
	fmt.Fprintf(stdout, "ok: %s, configured in %s", name, c.Scope)
	if res.Account != "" {
		fmt.Fprintf(stdout, ", as %s", res.Account)
	}
	fmt.Fprintln(stdout)
	return nil
}

// newHost wires the connector host to the registry, the secrets resolver
// and the sandbox. Credentials resolve only for the folders that declare
// them. stop stops the host and the sandbox.
func newHost(reg *config.Registry, repos []contract.RepoPath) (h *host.Host, stop func(), err error) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	sup := &proc.Supervisor{Logger: logger}
	res, err := newResolver(reg, repos, sup, logger)
	if err != nil {
		return nil, nil, err
	}
	dir, err := minimillDir()
	if err != nil {
		return nil, nil, err
	}
	sb, closeSandbox, err := sandbox.New(dir, logger)
	if err != nil {
		return nil, nil, err
	}
	if h, err = newHostWith(reg, sup, res, sb, logger); err != nil {
		_ = closeSandbox()
		return nil, nil, err
	}
	return h, func() { h.Close(); _ = closeSandbox() }, nil
}

// newResolver resolves the credentials your configs declare, each only for
// the folder or project that declares it. It reads the configs at every
// lookup, so a project or credential added while the daemon runs works
// without a restart. A config that's wrong now is an error here.
func newResolver(reg *config.Registry, repos []contract.RepoPath, sup *proc.Supervisor, logger *slog.Logger) (*secrets.Resolver, error) {
	scope := registryScope{reg: reg, repos: repos, logger: logger}
	if _, err := scope.build(); err != nil {
		return nil, err
	}
	return secrets.New(secrets.Options{Supervisor: sup, Scope: scope, Logger: logger}), nil
}

// registryScope is a secrets.Scope read from the registry at each lookup.
type registryScope struct {
	reg    *config.Registry
	repos  []contract.RepoPath
	logger *slog.Logger
}

func (s registryScope) build() (*secrets.FolderScope, error) {
	declared, err := s.reg.Declared(s.repos...)
	if err != nil {
		return nil, err
	}
	refs := map[base.Scope][]secretsc.Ref{}
	for scope, list := range declared {
		for _, r := range list {
			refs[scope] = append(refs[scope], secretsc.Ref(r))
		}
	}
	var projects []base.Scope
	for _, p := range s.reg.Projects() {
		projects = append(projects, base.Scope(p.Path))
	}
	return secrets.NewFolderScope(refs, projects...)
}

// Allows implements secrets.Scope. A config with problems allows nothing,
// and says why in the log.
func (s registryScope) Allows(scope base.Scope, ref secretsc.Ref) bool {
	fs, err := s.build()
	if err != nil {
		s.logger.Warn("credentials can't resolve until the config is fixed", "error", err)
		return false
	}
	return fs.Allows(scope, ref)
}

func newHostWith(reg *config.Registry, sup *proc.Supervisor, res secretsc.Resolver, sb sandboxc.Sandbox, logger *slog.Logger) (*host.Host, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return host.New(host.Options{
		Supervisor: sup,
		Secrets:    res,
		Proxies:    secrets.Proxies{Resolver: res, Logger: logger},
		Sandbox:    sb,
		Bindings:   registryBindings{reg: reg, exe: exe, builds: newBuilder(reg)},
		Logger:     logger,
	}), nil
}

// registryBindings answers the host's questions from the registry.
type registryBindings struct {
	reg    *config.Registry
	exe    string
	builds *build.Builder
}

func (b registryBindings) Launch(scope base.Scope, name string) (base.ProcSpec, bool, error) {
	return b.launch(scope, name)
}

// launch returns how to start a connector for a scope ("" for none), and
// whether it's a custom one. A built-in connector's name always means the
// built-in one: a custom connector can't take it.
func (b registryBindings) launch(scope base.Scope, name string) (base.ProcSpec, bool, error) {
	if _, ok := builtin.New(name); ok {
		// Built-in connectors run as subprocesses of this binary, with an
		// empty environment.
		return base.ProcSpec{Path: b.exe, Args: []string{"connector", "serve", name}, Name: "connector:" + name}, false, nil
	}
	c, err := customConnector(b.reg, scope, name)
	if err != nil {
		return base.ProcSpec{}, true, err
	}
	spec, err := customLaunch(b.builds, c)
	return spec, true, err
}

func (b registryBindings) Binding(scope base.Scope, name string) (host.Binding, error) {
	launch, custom, err := b.launch(scope, name)
	if err != nil {
		return host.Binding{}, err
	}
	s, err := b.reg.Settings(contract.RepoPath(scope))
	if err != nil {
		return host.Binding{}, err
	}
	c, ok := s.Connectors[name]
	if !ok || c.Scope != scope {
		return host.Binding{}, &host.NotConfiguredError{Scope: scope, Name: name}
	}
	out := host.Binding{Launch: launch, Config: c.Config, Strict: s.Strict, Custom: custom}
	if c.Credential != nil {
		out.Credential = &host.CredentialSpec{
			Kind:     connector.CredentialKind(c.Credential.Kind),
			Username: c.Credential.Username,
			Ref:      secretsc.Ref(c.Credential.Ref),
		}
	}
	return out, nil
}
