//go:build darwin || linux

package agents_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Yud/minimill/internal/agents"
	"github.com/Yud/minimill/internal/contracts/agent"
	"github.com/Yud/minimill/internal/contracts/base"
	procc "github.com/Yud/minimill/internal/contracts/proc"
	"github.com/Yud/minimill/internal/contracts/secrets"
	"github.com/Yud/minimill/internal/proc"
)

// envSupervisor records the environment each process starts with.
type envSupervisor struct {
	*proc.Supervisor
	mu  sync.Mutex
	env [][]string
}

func (s *envSupervisor) Start(ctx context.Context, spec base.ProcSpec) (procc.Proc, error) {
	s.mu.Lock()
	s.env = append(s.env, spec.Env)
	s.mu.Unlock()
	return s.Supervisor.Start(ctx, spec)
}

// fakeProxies records the proxies started, and which were closed.
type fakeProxies struct {
	mu      sync.Mutex
	started []string
	closed  int
}

func (p *fakeProxies) StartProxy(_ context.Context, scope base.Scope, ref secrets.Ref, hosts []string) (secrets.Proxy, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.started = append(p.started, string(scope)+" "+string(ref)+" "+strings.Join(hosts, ","))
	return secrets.Proxy{BaseURL: "http://127.0.0.1:1", Placeholder: "mm-secret-x", Close: func() error {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.closed++
		return nil
	}}, nil
}

func loginManager(t *testing.T) (*agents.Manager, *envSupervisor, *fakeProxies) {
	t.Helper()
	sup, px := &envSupervisor{Supervisor: &proc.Supervisor{}}, &fakeProxies{}
	m, err := agents.New(agents.Options{Supervisor: sup, Proxies: px, Sandbox: &passSandbox{}, Commands: map[string][]string{"claude-code": {fakeAgent}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	return m, sup, px
}

// In strict mode Claude gets the proxy's URL and a placeholder in place
// of its login; off, nothing changes.
func TestStrictLogin(t *testing.T) {
	for _, tc := range []struct {
		name, kind string
		strict     bool
		want, not  []string
	}{
		{"oauth token", "oauth_token", true,
			[]string{"ANTHROPIC_BASE_URL=http://127.0.0.1:1/api.anthropic.com", "CLAUDE_CODE_OAUTH_TOKEN=mm-secret-x"},
			[]string{"ANTHROPIC_API_KEY=", "CLAUDE_CODE_OAUTH_TOKEN=leaked"}},
		{"api key", "api_key", true,
			[]string{"ANTHROPIC_BASE_URL=http://127.0.0.1:1/api.anthropic.com", "ANTHROPIC_API_KEY=mm-secret-x"},
			[]string{"CLAUDE_CODE_OAUTH_TOKEN="}},
		{"strict off", "oauth_token", false,
			[]string{"CLAUDE_CODE_OAUTH_TOKEN=leaked"},
			[]string{"ANTHROPIC_BASE_URL="}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, sup, px := loginManager(t)
			s, _ := start(t, m, &host{}, agent.SessionSpec{
				Strict: tc.strict, Env: map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "leaked"},
				Login: &agent.Login{Kind: tc.kind, Ref: "env://CLAUDE_TOKEN", Scope: "/work/acme"},
			})
			env := sup.env[0]
			for _, w := range tc.want {
				if !slices.Contains(env, w) {
					t.Errorf("env lacks %s: %v", w, env)
				}
			}
			for _, n := range tc.not {
				if slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, n) }) {
					t.Errorf("env has %s: %v", n, env)
				}
			}
			if tc.strict && !slices.Equal(px.started, []string{"/work/acme env://CLAUDE_TOKEN api.anthropic.com"}) {
				t.Errorf("proxies: %v", px.started)
			}
			if !tc.strict && len(px.started) > 0 {
				t.Errorf("a proxy outside strict mode: %v", px.started)
			}
			_ = s.Close()
			if tc.strict && px.closed != 1 {
				t.Errorf("proxy closed %d times", px.closed)
			}
		})
	}
}

func TestStrictNeedsLogin(t *testing.T) {
	m, sup, px := loginManager(t)
	_, err := m.Start(context.Background(), agent.SessionSpec{Runtime: "claude-code", Dir: t.TempDir(), Host: &host{}, Strict: true})
	if err == nil || !strings.Contains(err.Error(), "runtimes.claude-code.login") {
		t.Errorf("no login: %v", err)
	}
	_, err = m.Start(context.Background(), agent.SessionSpec{Runtime: "claude-code", Dir: t.TempDir(), Host: &host{}, Strict: true,
		Login: &agent.Login{Kind: "password", Ref: "env://X"}})
	if err == nil || !strings.Contains(err.Error(), `kind "password"`) {
		t.Errorf("unknown kind: %v", err)
	}
	if len(sup.env) > 0 || len(px.started) > 0 {
		t.Errorf("started anyway: %d processes, proxies %v", len(sup.env), px.started)
	}
}
