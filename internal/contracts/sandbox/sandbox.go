// Package sandbox is the contract for strict mode's OS sandbox
// workspace manager use it to wrap the processes they start; the sandbox
// module (internal/sandbox) implements it.
package sandbox

import (
	"errors"

	"github.com/Yud/minimill/internal/contracts/base"
)

var ErrUnavailable = errors.New("strict mode requires a sandbox, but none is available. Turn off Strict mode in project settings and start a new run.")

// Policy is what a sandboxed process may do.
type Policy struct {
	// Write are the folders the process may write to. It may write
	// nowhere else.
	Write []string
	// Read are more files and folders it may read. It can always read the
	// Write folders, the system's files, and the folders your tools are
	// installed in. It may read the contents of nothing else.
	Read []string
	// Project is the id of the run's project, or empty. The project's
	// strict runs share one folder for package caches, which the process
	// may write too: npm's, Go's and the like, instead of the ones in
	// your home.
	Project string
	// Isolated takes away the forwarding proxy: the process may connect
	// only to Ports on localhost (and to the system log). With no Ports
	// it has no TCP at all. It can't use system services that could
	// reach the network for it either (name lookups, opening URLs, Apple
	// Events). Connectors use it in strict mode, so their credential
	// proxy is their only way out.
	Isolated bool
	Ports    []int
}

// Sandbox wraps processes in the OS sandbox.
type Sandbox interface {
	// Wrap returns spec changed to run inside the sandbox under policy.
	// Whatever the policy says, the sandbox hides your credential files
	// (~/.ssh, ~/.config/gh, ~/.aws and the like) and the Keychain, and
	// lets it reach other hosts only through Minimill's forwarding proxy
	// (or, if the policy is Isolated, not at all).
	Wrap(spec base.ProcSpec, policy Policy) (base.ProcSpec, error)
	// Explain names the sandbox rule a sandboxed command's output shows
	// it hit, or returns "" if the output shows none.
	Explain(output string) string
}
