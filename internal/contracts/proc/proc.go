// Package proc is the contract for starting and supervising processes.
package proc

import (
	"context"
	"io"

	"github.com/Yud/minimill/internal/contracts/base"
)

// Supervisor starts every subprocess Minimill runs.
type Supervisor interface {
	// Start starts a long-lived process. Its lifetime is not tied to ctx,
	// which only bounds starting it; use Proc.Kill to stop it.
	Start(ctx context.Context, spec base.ProcSpec) (Proc, error)

	// Run runs a short command to completion and returns its output. A
	// non-zero exit is reported in Result, not as an error; err means the
	// command couldn't start or ctx ended (the process tree is then
	// killed). Run never logs the command's output, which may contain
	// secrets.
	Run(ctx context.Context, spec base.ProcSpec, stdin []byte) (Result, error)

	// Stream runs a command to completion, writing its stdout and stderr,
	// interleaved, to out as they're written. Like Run, a non-zero exit
	// is reported in exitCode, and when ctx ends the process tree is
	// killed and ctx's error returned. Whatever the command left running
	// in its process group is killed when it exits.
	Stream(ctx context.Context, spec base.ProcSpec, out io.Writer) (exitCode int, err error)
}

// Result is the outcome of Run.
type Result struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
}

// Proc is a running process.
type Proc interface {
	Stdin() io.WriteCloser
	Stdout() io.Reader
	// Wait blocks until the process exits.
	Wait() error
	// Kill stops the process and everything it started.
	Kill() error
}
