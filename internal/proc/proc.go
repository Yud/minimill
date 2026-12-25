//go:build darwin || linux

// Package proc is the process supervisor: every subprocess Minimill runs
// starts here, in its own process group so the whole tree can be killed.
//
// This is the first slice: start, wait, kill, and Run for short commands.
// Orphan reaping, timeouts and stall detection come with the engine.
package proc

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/Yud/minimill/internal/contracts/base"
	contract "github.com/Yud/minimill/internal/contracts/proc"
)

// Supervisor implements contracts/proc.Supervisor.
type Supervisor struct {
	Logger *slog.Logger
}

var _ contract.Supervisor = (*Supervisor)(nil)

// Start starts the process in a new process group, with exactly the
// environment in spec (nothing is inherited). Each line it writes to stderr
// is logged.
func (s *Supervisor) Start(_ context.Context, spec base.ProcSpec) (contract.Proc, error) {
	log := s.Logger
	if log == nil {
		log = slog.Default()
	}
	cmd := exec.Command(spec.Path, spec.Args...)
	cmd.Env = spec.Env
	if cmd.Env == nil {
		cmd.Env = []string{}
	}
	cmd.Dir = spec.Dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("starting %s: %w", spec.Name, err)
	}
	p := &process{cmd: cmd, stdin: stdin, stdout: stdout, done: make(chan struct{})}
	log = log.With("proc", spec.Name, "pid", cmd.Process.Pid)

	var stderrDone sync.WaitGroup
	stderrDone.Add(1)
	go func() {
		defer stderrDone.Done()
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			log.Info(sc.Text(), "stream", "stderr")
		}
	}()
	go func() {
		stderrDone.Wait() // cmd.Wait closes the pipes, so drain stderr first
		p.err = cmd.Wait()
		close(p.done)
	}()
	return p, nil
}

// maxOutput caps each stream of a Run, so a runaway command can't exhaust
// memory.
const maxOutput = 4 << 20

// Run runs a short command in its own process group and returns its output.
// If ctx ends first, the whole group is killed. Output is never logged.
func (s *Supervisor) Run(ctx context.Context, spec base.ProcSpec, stdin []byte) (contract.Result, error) {
	cmd := exec.CommandContext(ctx, spec.Path, spec.Args...)
	cmd.Env = spec.Env
	if cmd.Env == nil {
		cmd.Env = []string{}
	}
	cmd.Dir = spec.Dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	stdout := &capped{max: maxOutput}
	stderr := &capped{max: maxOutput}
	cmd.Stdout, cmd.Stderr = stdout, stderr

	err := cmd.Run()
	res := contract.Result{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	var exit *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit):
		res.ExitCode = exit.ExitCode()
	default:
		return res, fmt.Errorf("running %s: %w", spec.Name, err)
	}
	return res, nil
}

// Stream runs a command in its own process group, writing its output to
// out as it comes. If ctx ends first, the whole group is killed. Output is
// never logged.
func (s *Supervisor) Stream(ctx context.Context, spec base.ProcSpec, out io.Writer) (int, error) {
	cmd := exec.CommandContext(ctx, spec.Path, spec.Args...)
	cmd.Env = spec.Env
	if cmd.Env == nil {
		cmd.Env = []string{}
	}
	cmd.Dir = spec.Dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	// A child left running in the background keeps the output pipe open;
	// don't wait on it for long.
	cmd.WaitDelay = time.Second
	// One writer for both streams, so os/exec uses a single pipe and
	// keeps their order.
	w := &lockedWriter{w: out}
	cmd.Stdout, cmd.Stderr = w, w

	err := cmd.Run()
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // whatever it left behind
	}
	if ctx.Err() != nil {
		return -1, ctx.Err()
	}
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, nil
	case errors.As(err, &exit):
		return exit.ExitCode(), nil
	case errors.Is(err, exec.ErrWaitDelay):
		return cmd.ProcessState.ExitCode(), nil
	default:
		return -1, fmt.Errorf("running %s: %w", spec.Name, err)
	}
}

// lockedWriter is comparable, so os/exec shares one pipe between stdout
// and stderr.
type lockedWriter struct{ w io.Writer }

func (l *lockedWriter) Write(p []byte) (int, error) { return l.w.Write(p) }

// capped is a buffer that silently drops writes beyond max bytes.
type capped struct {
	bytes.Buffer
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.Len(); room > 0 {
		if len(p) > room {
			c.Buffer.Write(p[:room])
		} else {
			c.Buffer.Write(p)
		}
	}
	return len(p), nil
}

type process struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.Reader
	done   chan struct{}
	err    error
}

func (p *process) Stdin() io.WriteCloser { return p.stdin }
func (p *process) Stdout() io.Reader     { return p.stdout }

func (p *process) Wait() error {
	<-p.done
	return p.err
}

// Kill sends SIGKILL to the whole process group.
func (p *process) Kill() error {
	select {
	case <-p.done:
		return nil
	default:
	}
	err := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	if err == syscall.ESRCH {
		return nil
	}
	return err
}
