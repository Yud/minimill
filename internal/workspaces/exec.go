//go:build darwin || linux

package workspaces

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"sync"

	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/sandbox"
	"github.com/Yud/minimill/internal/contracts/workspace"
)

// tailSize is how much of a command's output Result.Tail keeps.
const tailSize = 16 << 10

// passEnv is what commands see of Minimill's own environment: no
// tokens and no SSH agent. The folder config's env.pass comes later.
var passEnv = []string{"PATH", "HOME", "USER", "LOGNAME", "SHELL", "TMPDIR", "LANG", "LC_ALL", "TERM"}

// Exec implements workspace.Workspaces.
func (m *Manager) Exec(ctx context.Context, ws workspace.Workspace, c workspace.Command) (workspace.Result, error) {
	if c.Strict && m.o.Sandbox == nil {
		return workspace.Result{}, sandbox.ErrUnavailable
	}
	var tmp string
	if c.Strict {
		// The command's own temp folder: the one place it may write
		// besides the workspace.
		var err error
		if tmp, err = os.MkdirTemp("", "minimill-step-"); err != nil {
			return workspace.Result{}, err
		}
		defer os.RemoveAll(tmp)
	}
	var env []string
	for _, k := range passEnv {
		if _, set := c.Env[k]; set {
			continue
		}
		if k == "TMPDIR" && c.Strict {
			env = append(env, k+"="+tmp)
		} else if v, ok := m.o.Getenv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	keys := make([]string, 0, len(c.Env))
	for k := range c.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, k+"="+c.Env[k])
	}

	cx := ctx
	if c.Timeout > 0 {
		var cancel context.CancelFunc
		cx, cancel = context.WithTimeout(ctx, c.Timeout)
		defer cancel()
	}
	tail := &tailBuffer{}
	var out io.Writer = tail
	if c.Log != nil {
		out = io.MultiWriter(tail, c.Log)
	}
	spec := base.ProcSpec{
		Path: "/bin/sh", Args: []string{"-c", c.Script}, Env: env, Dir: ws.Path, Name: "workspace command",
	}
	if c.Strict {
		var err error
		if spec, err = m.o.Sandbox.Wrap(spec, sandbox.Policy{Write: []string{ws.Path, tmp}, Project: c.Project}); err != nil {
			return workspace.Result{}, fmt.Errorf("sandbox: %w", err)
		}
	}
	code, err := m.o.Supervisor.Stream(cx, spec, out)
	if err != nil {
		if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			return workspace.Result{Tail: tail.String()}, fmt.Errorf("timed out after %s", c.Timeout)
		}
		return workspace.Result{Tail: tail.String()}, err
	}
	res := workspace.Result{ExitCode: code, Tail: tail.String()}
	if c.Strict && code != 0 {
		res.Blocked = m.o.Sandbox.Explain(res.Tail)
	}
	return res, nil
}

// tailBuffer keeps the last tailSize bytes written to it.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - tailSize; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}
