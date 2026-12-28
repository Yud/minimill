package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/Yud/minimill/internal/agents"
	"github.com/Yud/minimill/internal/api"
	"github.com/Yud/minimill/internal/chief"
	"github.com/Yud/minimill/internal/config"
	"github.com/Yud/minimill/internal/connectors/build"
	"github.com/Yud/minimill/internal/connectors/builtin"
	"github.com/Yud/minimill/internal/contracts/base"
	contract "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
	secretsc "github.com/Yud/minimill/internal/contracts/secrets"
	"github.com/Yud/minimill/internal/core"
	"github.com/Yud/minimill/internal/proc"
	"github.com/Yud/minimill/internal/sandbox"
	"github.com/Yud/minimill/internal/secrets"
	"github.com/Yud/minimill/internal/store"
	"github.com/Yud/minimill/internal/workspaces"
	"github.com/Yud/minimill/shipped/docs"
)

// defaultAddr is where the daemon listens unless told otherwise.
const defaultAddr = "127.0.0.1:7745"

// daemonInfo is what a running daemon writes to ~/.minimill/daemon.json
// (mode 0600) for the CLI: where it listens and its token.
type daemonInfo struct {
	PID       int       `json:"pid"`
	URL       string    `json:"url"`
	Token     string    `json:"token"`
	Version   string    `json:"version"`
	StartedAt time.Time `json:"started_at"`
}

// minimillDir is Minimill's own folder, ~/.minimill.
func minimillDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".minimill"), nil
}

// selfDir is a folder where `minimill` runs this binary: its own folder
// when it's named minimill, else a temporary one with a minimill symlink to
// it. `make dev` runs bin/minimill-dev, and bin/minimill next to it may be
// an older build. cleanup removes the temporary folder.
func selfDir(self string) (dir string, cleanup func(), err error) {
	if filepath.Base(self) == "minimill" {
		return filepath.Dir(self), func() {}, nil
	}
	if dir, err = os.MkdirTemp("", "minimill-self-"); err != nil {
		return "", nil, err
	}
	cleanup = func() { os.RemoveAll(dir) }
	if err := os.Symlink(self, filepath.Join(dir, "minimill")); err != nil {
		cleanup()
		return "", nil, err
	}
	return dir, cleanup, nil
}

// commandEnv is the environment workspace commands read from: Minimill's
// own, with a PATH that finds this minimill first (in selfDir) and the go
// command where installers put it, as Minimill finds it to build
// connectors. So the shipped build-connector workflow can run `minimill
// connector test` and `go build`.
func commandEnv(selfDir string, getenv func(string) (string, bool), findGo func() (string, error)) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := getenv(k)
		if k != "PATH" {
			return v, ok
		}
		dirs := []string{selfDir}
		if v != "" {
			dirs = append(dirs, filepath.SplitList(v)...)
		}
		if g, err := findGo(); err == nil && !slices.Contains(dirs, filepath.Dir(g)) {
			dirs = append(dirs, filepath.Dir(g))
		}
		return strings.Join(dirs, string(filepath.ListSeparator)), true
	}
}

// runDaemon runs Minimill until ctx ends; ready is called once it listens.
func runDaemon(ctx context.Context, addr string, logger *slog.Logger, out io.Writer, ready func(daemonInfo)) (err error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("--addr: %w", err)
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("--addr %s: Minimill listens on localhost only", addr)
	}
	dir, err := minimillDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	unlock, err := lockDaemon(dir)
	if err != nil {
		return err
	}
	defer unlock()

	reg, err := newRegistry()
	if err != nil {
		return err
	}
	if problems := reg.Validate(); len(problems) > 0 {
		for _, p := range problems {
			logger.Warn("config problem", "problem", p.String())
		}
	}
	st, err := store.Open(ctx, store.Options{Path: filepath.Join(dir, "minimill.db"), RunsDir: filepath.Join(dir, "runs")})
	if err != nil {
		return err
	}
	defer st.Close()
	projectsByID(ctx, reg, st, logger)

	sup := &proc.Supervisor{Logger: logger}
	res, err := newResolver(reg, nil, sup, logger)
	if err != nil {
		return err
	}
	sb, closeSandbox, err := sandbox.New(dir, logger)
	if err != nil {
		return err
	}
	defer closeSandbox()
	if sb == nil {
		reg.StrictUnavailable = "Not available on Linux yet."
	}
	conns, err := newHostWith(reg, sup, res, sb, logger)
	if err != nil {
		return err
	}
	defer conns.Close()
	self, err := os.Executable()
	if err != nil {
		return err
	}
	bin, cleanupBin, err := selfDir(self)
	if err != nil {
		return err
	}
	defer cleanupBin()
	ws, err := workspaces.New(workspaces.Options{
		Home: dir, Supervisor: sup, Sandbox: sb, Logger: logger,
		Credentials: gitCredentials(reg, res, conns.Manifest),
		Getenv:      commandEnv(bin, os.LookupEnv, build.FindGo),
	})
	if err != nil {
		return err
	}
	ag, err := agents.New(agents.Options{Supervisor: sup, Proxies: secrets.Proxies{Resolver: res, Logger: logger}, Sandbox: sb, Logger: logger, Docs: docs.Read})
	if err != nil {
		return err
	}
	defer ag.Close()

	c, err := core.New(ctx, core.Options{
		SandboxAvailable: sb != nil,
		DB:               st.DB(), Store: st, Registry: reg, Workspaces: ws, Connectors: conns, Agents: ag, Logger: logger,
		Sessions: filepath.Join(dir, "sessions"), MCPCommand: []string{self, "mcp", "--dir", dir, "--run"},
		CacheDir: filepath.Join(dir, "cache"),
	})
	if err != nil {
		return err
	}
	if err := c.Launch(ctx); err != nil {
		return err
	}
	// Steps still running are cut off; the next start reports them as
	// interrupted.
	defer c.Shutdown(10 * time.Second)

	token, err := newToken()
	if err != nil {
		return err
	}
	// The chief of staff's tools call the API, and the API serves the
	// chief's routes: the chief gets the API through a handler set once
	// it's built.
	var handler *api.Server
	toAPI := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, r) })
	cos, err := chief.New(chief.Options{
		Agents: ag, Config: reg, API: toAPI, Token: token, Knowledge: c.KnowledgeTools, Dir: filepath.Join(dir, "chief"), Logger: logger,
		OnChange: func(k chief.Key) {
			handler.Notify(api.Notice{Type: api.NoticeChief, Project: k.Project, Topic: k.Topic})
		},
	})
	if err != nil {
		return err
	}
	// Answers in progress end before the agents' sessions close.
	defer cos.Close()
	handler, err = api.New(api.Options{
		Core: c, Read: st.ReadModel(), Artifacts: st.Artifacts(), Config: reg, Runtimes: ag, Secrets: res, Connectors: conns, PickFolder: folderPicker(), GitIdentity: ws.CheckoutIdentity,
		Chief: cos.Handler(), Triggers: c, BaseRules: c, Token: token, Web: webFiles(), Logger: logger, Terminal: terminalOpener(),
		ConnectorKinds: connectorKinds(conns.Manifest),
		Docs:           docs.Read,
		ConnectorList:  connectorList{reg: reg, builds: newBuilder(reg)},
	})
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listening on %s: %w", addr, err)
	}
	base, cancelRequests := context.WithCancel(context.Background())
	defer cancelRequests()
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return base },
	}
	info := daemonInfo{PID: os.Getpid(), URL: "http://" + ln.Addr().String(), Token: token, Version: version, StartedAt: time.Now()}
	infoPath := filepath.Join(dir, "daemon.json")
	if err := writeInfo(infoPath, info); err != nil {
		ln.Close()
		return err
	}
	defer os.Remove(infoPath)

	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	fmt.Fprintf(out, "Minimill is running on %s. Open the GUI with `minimill ui`; stop with Ctrl-C.\n", info.URL)
	if ready != nil {
		ready(info)
	}

	select {
	case <-ctx.Done():
	case err := <-served:
		return err
	}
	logger.Info("stopping")
	// Live streams end with their request context; then the server waits
	// for the rest.
	cancelRequests()
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(shutCtx)
}

// lockDaemon takes ~/.minimill/daemon.lock, so a second daemon refuses to
// start. The lock goes with the process, however it ends.
func lockDaemon(dir string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(dir, "daemon.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			if info, err := readInfo(dir); err == nil {
				return nil, fmt.Errorf("Minimill is already running (pid %d, %s)", info.PID, info.URL)
			}
			return nil, errors.New("Minimill is already running")
		}
		return nil, fmt.Errorf("locking %s: %w", f.Name(), err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func writeInfo(path string, info daemonInfo) error {
	b, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readInfo(dir string) (daemonInfo, error) {
	var info daemonInfo
	b, err := os.ReadFile(filepath.Join(dir, "daemon.json"))
	if errors.Is(err, os.ErrNotExist) {
		return info, errors.New("Minimill isn't running: start it with `minimill start`")
	}
	if err != nil {
		return info, err
	}
	return info, json.Unmarshal(b, &info)
}

// gitCredentials gives the workspace manager the credential for an HTTPS
// remote: that of the connector, configured in the project's folder
// configs, whose manifest says it hosts the remote's host, with the git
// username its manifest gives. Other remotes, and
// SSH, use your own git setup. The manager names the project by its
// checkout's path.
func gitCredentials(reg *config.Registry, res secretsc.Resolver, manifest func(context.Context, base.Scope, string) (connector.Manifest, error)) func(context.Context, string, string) (workspaces.Auth, error) {
	return func(ctx context.Context, checkout, remote string) (workspaces.Auth, error) {
		u, err := url.Parse(remote)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" {
			return workspaces.Auth{}, nil
		}
		projects := reg.Projects()
		i := slices.IndexFunc(projects, func(p contract.Project) bool { return filepath.Clean(string(p.Path)) == filepath.Clean(checkout) })
		if i < 0 {
			return workspaces.Auth{}, fmt.Errorf("no project has the checkout %s", checkout)
		}
		s, err := reg.Settings(projects[i].Path)
		if err != nil {
			return workspaces.Auth{}, err
		}
		for _, name := range slices.Sorted(maps.Keys(s.Connectors)) {
			c := s.Connectors[name]
			if c.Credential == nil {
				continue
			}
			m, err := manifest(ctx, c.Scope, name)
			if err != nil {
				return workspaces.Auth{}, err
			}
			if !m.ServesHost(c.Config, u.Hostname()) {
				continue
			}
			token, err := res.Resolve(ctx, c.Scope, secretsc.Ref(c.Credential.Ref))
			if err != nil {
				return workspaces.Auth{}, err
			}
			user := c.Credential.Username
			if user == "" {
				user = m.Git.Username
			}
			return workspaces.Auth{Username: user, Token: token}, nil
		}
		return workspaces.Auth{}, nil
	}
}

// uiCmd runs `minimill ui`: opens the GUI of the running daemon in your
// browser, logged in.
func uiCmd(stdout io.Writer) error {
	dir, err := minimillDir()
	if err != nil {
		return err
	}
	info, err := readInfo(dir)
	if err != nil {
		return err
	}
	openGUI(info, stdout)
	return nil
}

// openGUI opens the GUI in your browser, logged in with the token.
func openGUI(info daemonInfo, out io.Writer) {
	link := info.URL + "/?token=" + url.QueryEscape(info.Token)
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	if err := exec.Command(opener, link).Run(); err != nil {
		fmt.Fprintf(out, "Couldn't open a browser (%v). Open this link:\n%s\n", err, link)
	}
}

// connectorKinds lists the manifests of the connectors that can be
// configured: the built-in ones.
func connectorKinds(manifest func(context.Context, base.Scope, string) (connector.Manifest, error)) api.ConnectorKinds {
	return func(ctx context.Context) ([]connector.Manifest, error) {
		var out []connector.Manifest
		for _, name := range builtin.Names() {
			m, err := manifest(ctx, "", name)
			if err != nil {
				return nil, err
			}
			out = append(out, m)
		}
		return out, nil
	}
}

// projectsByID moves what names projects by name to their ids, once: the
// runs and work items in the database, and the triggers file. Projects
// used to be named by name there; ids survive a rename. A failure is
// logged: Minimill still starts.
func projectsByID(ctx context.Context, reg *config.Registry, st *store.Store, logger *slog.Logger) {
	ids := map[string]string{}
	for _, p := range reg.Projects() {
		ids[p.Name] = p.ID
	}
	if n, err := st.ProjectsByID(ctx, ids); err != nil {
		logger.Warn("can't name projects by id in the database", "err", err)
	} else if n > 0 {
		logger.Info("named projects by id in the database", "rows", n)
	}
	if err := reg.TriggersByProjectID(); err != nil {
		logger.Warn("can't name projects by id in the triggers file", "err", err)
	}
}
