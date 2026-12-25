//go:build darwin || linux

package workspaces

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/Yud/minimill/internal/contracts/base"
)

// hardened are the flags of every git command Minimill runs. Hooks never
// run, in a clone or the mirror, and neither does an fsmonitor. Nor does
// git look inside nested repos (submodules), whose config a step may have
// written: status would run git there, filters and all. Flags on
// the command line win over any config file, including the clone's own.
// git passes them on to the git processes it starts, such as upload-pack
// when the mirror fetches from a clone.
var hardened = []string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "diff.ignoreSubmodules=all"}

// trust says whether a git command may use credentials. Only commands run
// in the mirror do.
type trust int

const (
	// untrusted commands run in a clone, or read from one, and get no
	// credentials: no token and no SSH agent.
	untrusted trust = iota
	// mirror commands run in the mirror and may reach the remote.
	mirror
)

// git runs a git command in dir and returns its trimmed stdout.
func (m *Manager) git(ctx context.Context, t trust, auth Auth, dir string, args ...string) (string, error) {
	return m.gitWith(ctx, t, auth, nil, dir, args...)
}

// gitWith is git with extra environment variables.
func (m *Manager) gitWith(ctx context.Context, t trust, auth Auth, extra []string, dir string, args ...string) (string, error) {
	full := append(append([]string{}, hardened...), args...)
	env := append(m.gitEnv(t), extra...)
	if t == mirror && !auth.Token.IsZero() {
		if auth.Username == "" {
			return "", fmt.Errorf("git %s: a token for the remote came without a git username", args[0])
		}
		// Only this credential, handed over through the environment: no
		// helper of yours runs, and nothing is stored.
		full = append([]string{"-c", "credential.helper="}, full...)
		env = append(env, "GIT_ASKPASS="+m.askpass, "MINIMILL_GIT_USERNAME="+auth.Username, "MINIMILL_GIT_PASSWORD="+auth.Token.Reveal())
	}
	res, err := m.o.Supervisor.Run(ctx, base.ProcSpec{
		Path: m.o.Git, Args: full, Env: env, Dir: dir, Name: "git " + args[0],
	}, nil)
	if err != nil {
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	if res.ExitCode != 0 {
		msg := strings.TrimSpace(string(res.Stderr))
		if msg == "" {
			msg = strings.TrimSpace(string(res.Stdout))
		}
		if out := strings.TrimSpace(string(res.Stdout)); out != "" && out != msg {
			msg += "\n" + out
		}
		return "", &GitError{Args: args, ExitCode: res.ExitCode, Stderr: msg}
	}
	return strings.TrimSpace(string(res.Stdout)), nil
}

// gitEnv is git's environment: enough to find your global config (for the
// identity and signing settings) and, in the mirror, your SSH agent.
func (m *Manager) gitEnv(t trust) []string {
	env := []string{"GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1"}
	keep := []string{"PATH", "HOME", "USER", "LOGNAME", "TMPDIR", "LANG", "LC_ALL"}
	if t == mirror {
		keep = append(keep, "SSH_AUTH_SOCK")
	}
	for _, k := range keep {
		if v, ok := m.o.Getenv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// Auth is the credential for an HTTPS remote. A zero Auth leaves
// authentication to your own git setup (an SSH key, a credential helper),
// which runs only in the mirror too.
type Auth struct {
	// Username is what git sends with the token: the code host's
	// connector says which (x-access-token for GitHub, oauth2 for
	// GitLab). Required with a token.
	Username string
	Token    base.Secret
}

// GitError is a git command that exited with an error.
type GitError struct {
	Args     []string
	ExitCode int
	Stderr   string
}

func (e *GitError) Error() string {
	return fmt.Sprintf("git %s exited with %d: %s", e.Args[0], e.ExitCode, e.Stderr)
}

// askpassScript answers git's prompts from the environment git was started
// with. It holds no secret itself.
const askpassScript = `#!/bin/sh
case "$1" in
  Username*) printf '%s\n' "$MINIMILL_GIT_USERNAME" ;;
  *) printf '%s\n' "$MINIMILL_GIT_PASSWORD" ;;
esac
`

func writeAskpass(path string) error {
	if b, err := os.ReadFile(path); err == nil && string(b) == askpassScript {
		return nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(askpassScript), 0o700); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
