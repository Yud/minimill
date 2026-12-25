package secrets

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"github.com/Yud/minimill/internal/contracts/base"
	contract "github.com/Yud/minimill/internal/contracts/secrets"
)

var goos = runtime.GOOS

// backend resolves one scheme.
type backend interface {
	check(ctx context.Context, r *Resolver, p parsed) error
	resolve(ctx context.Context, r *Resolver, p parsed) (string, error)
}

var backends = map[string]backend{
	"keychain": keychain{},
	"op":       onePassword{},
	"env":      envVar{},
	"file":     file{},
	"dotenv":   dotenv{},
	"gh":       ghCLI{},
}

func fail(kind contract.ErrorKind, p parsed, format string, args ...any) error {
	return &contract.Error{Kind: kind, Ref: p.canonical, Message: fmt.Sprintf(format, args...)}
}

// baseEnv is what store CLIs may see of the daemon's environment: enough to
// find their config and talk to the desktop session, nothing else.
var baseEnv = []string{
	"HOME", "USER", "LOGNAME", "TMPDIR", "LANG", "LC_ALL", "PATH",
	"XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "DBUS_SESSION_BUS_ADDRESS",
}

// toolEnv builds a tool's environment from the allowlist plus extra
// variable names or prefixes (ending in "*").
func (r *Resolver) toolEnv(extra ...string) []string {
	allowed := append(append([]string{}, baseEnv...), extra...)
	var env []string
	for _, kv := range r.opts.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		for _, a := range allowed {
			if name == a || (strings.HasSuffix(a, "*") && strings.HasPrefix(name, strings.TrimSuffix(a, "*"))) {
				env = append(env, kv)
				break
			}
		}
	}
	return env
}

// run runs a store CLI. A missing tool is ErrUnavailable with installHint.
func (r *Resolver) run(ctx context.Context, p parsed, tool, installHint string, env []string, args ...string) (stdout, stderr string, code int, err error) {
	return r.runWith(ctx, p, tool, installHint, env, nil, args...)
}

// runStdin runs a store CLI with the tool environment, giving it stdin.
func (r *Resolver) runStdin(ctx context.Context, p parsed, tool, installHint string, stdin []byte, args ...string) (stdout, stderr string, code int, err error) {
	return r.runWith(ctx, p, tool, installHint, r.toolEnv(), stdin, args...)
}

func (r *Resolver) runWith(ctx context.Context, p parsed, tool, installHint string, env []string, stdin []byte, args ...string) (stdout, stderr string, code int, err error) {
	path, lerr := r.opts.LookPath(tool)
	if lerr != nil {
		return "", "", 0, fail(contract.ErrUnavailable, p, "%s isn't installed or isn't on PATH; %s", tool, installHint)
	}
	res, rerr := r.opts.Supervisor.Run(ctx, base.ProcSpec{Path: path, Args: args, Env: env, Name: "secrets:" + tool}, stdin)
	if rerr != nil {
		if ctx.Err() != nil {
			return "", "", 0, fail(contract.ErrLocked, p, "%s didn't answer in time; it may be waiting for you to unlock it", tool)
		}
		return "", "", 0, fail(contract.ErrUnavailable, p, "running %s: %v", tool, rerr)
	}
	return string(res.Stdout), firstLine(string(res.Stderr)), res.ExitCode, nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}

func containsAny(s string, subs ...string) bool {
	s = strings.ToLower(s)
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// keychain: the macOS Keychain through /usr/bin/security, or the Secret
// Service through secret-tool on Linux. Add an item with:
//
//	security add-generic-password -s <service> -a <account> -w
//	secret-tool store --label=minimill service <service> account <account>
type keychain struct{}

func (k keychain) check(ctx context.Context, r *Resolver, p parsed) error {
	if r.opts.GOOS == "darwin" {
		// Without -w, security reads only the item's attributes, so this
		// doesn't touch the value or trigger an access prompt.
		_, err := k.darwin(ctx, r, p, false)
		return err
	}
	_, err := k.resolve(ctx, r, p)
	return err
}

func (k keychain) resolve(ctx context.Context, r *Resolver, p parsed) (string, error) {
	switch r.opts.GOOS {
	case "darwin":
		return k.darwin(ctx, r, p, true)
	case "linux":
		out, stderr, code, err := r.run(ctx, p, "secret-tool", "install libsecret-tools (e.g. apt install libsecret-tools)",
			r.toolEnv(), "lookup", "service", p.a, "account", p.b)
		if err != nil {
			return "", err
		}
		switch {
		case code == 0 && out != "":
			return out, nil
		case containsAny(stderr, "locked", "prompt", "dismissed"):
			return "", fail(contract.ErrLocked, p, "the keyring is locked: %s", stderr)
		case code != 0 && stderr != "":
			return "", fail(contract.ErrUnavailable, p, "secret-tool: %s", stderr)
		}
		return "", fail(contract.ErrNotFound, p, "no keyring item with service %q and account %q; add it with: secret-tool store --label=minimill service %s account %s",
			p.a, p.b, p.a, p.b)
	}
	return "", fail(contract.ErrUnavailable, p, "keychain references aren't supported on %s", r.opts.GOOS)
}

// errSecItemNotFound, as security's exit status.
const securityNotFound = 44

func (keychain) darwin(ctx context.Context, r *Resolver, p parsed, value bool) (string, error) {
	args := []string{"find-generic-password", "-s", p.a, "-a", p.b}
	if value {
		args = append(args, "-w")
	}
	out, stderr, code, err := r.run(ctx, p, "security", "it ships with macOS", r.toolEnv(), args...)
	if err != nil {
		return "", err
	}
	switch {
	case code == 0:
		if !value {
			return "", nil
		}
		return strings.TrimSuffix(out, "\n"), nil
	case code == securityNotFound || containsAny(stderr, "could not be found"):
		return "", fail(contract.ErrNotFound, p, "no keychain item with service %q and account %q; add it with: security add-generic-password -s %s -a %s -w",
			p.a, p.b, p.a, p.b)
	case containsAny(stderr, "interaction is not allowed", "user canceled", "locked"):
		return "", fail(contract.ErrLocked, p, "the keychain is locked or access was denied: %s", stderr)
	}
	return "", fail(contract.ErrUnavailable, p, "security exited with %d: %s", code, stderr)
}

// store saves value as the item p names, replacing one that's there.
func (k keychain) store(ctx context.Context, r *Resolver, p parsed, value string) error {
	switch r.opts.GOOS {
	case "darwin":
		// security reads the command from stdin, so the value never
		// appears in a process list. In this mode it exits 0 even when the
		// command fails, so the value is read back to be sure.
		quote := func(s string) string {
			return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
		}
		line := fmt.Sprintf("add-generic-password -U -s %s -a %s -w %s\n", quote(p.a), quote(p.b), quote(value))
		path, err := r.opts.LookPath("security")
		if err != nil {
			return fail(contract.ErrUnavailable, p, "security isn't on PATH; it ships with macOS")
		}
		res, err := r.opts.Supervisor.Run(ctx, base.ProcSpec{Path: path, Args: []string{"-i"}, Env: r.toolEnv(), Name: "secrets:security"}, []byte(line))
		if err != nil {
			return fail(contract.ErrUnavailable, p, "running security: %v", err)
		}
		got, err := k.darwin(ctx, r, p, true)
		if err != nil {
			return err
		}
		if got != value {
			return fail(contract.ErrUnavailable, p, "the keychain didn't save it: %s", firstLine(string(res.Stderr)))
		}
		return nil
	case "linux":
		// secret-tool reads the value from stdin.
		_, stderr, code, err := r.runStdin(ctx, p, "secret-tool", "install libsecret-tools (e.g. apt install libsecret-tools)",
			[]byte(value), "store", "--label=minimill", "service", p.a, "account", p.b)
		if err != nil {
			return err
		}
		if code != 0 {
			return fail(contract.ErrUnavailable, p, "secret-tool: %s", stderr)
		}
		return nil
	}
	return fail(contract.ErrUnavailable, p, "keychain references aren't supported on %s", r.opts.GOOS)
}

// onePassword: the 1Password CLI. With the desktop app integration it
// asks for Touch ID; a service account works through OP_SERVICE_ACCOUNT_TOKEN
// in the daemon's environment. The error texts matched below are
// [verify]: op wasn't available when this was written.
type onePassword struct{}

func (o onePassword) check(ctx context.Context, r *Resolver, p parsed) error {
	_, err := o.resolve(ctx, r, p)
	return err
}

func (onePassword) resolve(ctx context.Context, r *Resolver, p parsed) (string, error) {
	out, stderr, code, err := r.run(ctx, p, "op", "install the 1Password CLI: https://developer.1password.com/docs/cli/get-started/",
		r.toolEnv("OP_*"), "read", "--no-newline", p.a)
	if err != nil {
		return "", err
	}
	switch {
	case code == 0:
		return out, nil
	case containsAny(stderr, "not currently signed in", "not signed in", "sign in", "signin", "authorization",
		"dismissed", "locked", "desktop app", "session expired"):
		return "", fail(contract.ErrLocked, p, "1Password needs you to sign in or unlock: %s", stderr)
	case containsAny(stderr, "isn't an item", "isn't a vault", "isn't a field", "could not find", "not found", "no item", "no such"):
		return "", fail(contract.ErrNotFound, p, "%s", stderr)
	}
	return "", fail(contract.ErrUnavailable, p, "op exited with %d: %s", code, stderr)
}

// envVar: a variable in the daemon's own environment.
type envVar struct{}

func (e envVar) check(ctx context.Context, r *Resolver, p parsed) error {
	_, err := e.resolve(ctx, r, p)
	return err
}

func (envVar) resolve(_ context.Context, r *Resolver, p parsed) (string, error) {
	prefix := p.a + "="
	for _, kv := range r.opts.Environ() {
		if strings.HasPrefix(kv, prefix) {
			if v := strings.TrimPrefix(kv, prefix); v != "" {
				return v, nil
			}
		}
	}
	return "", fail(contract.ErrNotFound, p, "%s isn't set in the Minimill daemon's environment", p.a)
}

// file: a file only the user can read, like an SSH key. One trailing
// newline is trimmed.
type file struct{}

const maxSecretFile = 64 << 10

func (file) stat(p parsed) error {
	info, err := os.Stat(p.a)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return fail(contract.ErrNotFound, p, "%s doesn't exist", p.a)
	case err != nil:
		return fail(contract.ErrUnavailable, p, "%v", err)
	case !info.Mode().IsRegular():
		return fail(contract.ErrInvalidRef, p, "%s isn't a regular file", p.a)
	case info.Mode().Perm()&0o077 != 0:
		return fail(contract.ErrDenied, p, "%s can be read by other users (mode %o); run: chmod 600 %s", p.a, info.Mode().Perm(), p.a)
	case info.Size() > maxSecretFile:
		return fail(contract.ErrInvalidRef, p, "%s is too large to be a secret (%d bytes)", p.a, info.Size())
	}
	return nil
}

func (f file) check(_ context.Context, _ *Resolver, p parsed) error { return f.stat(p) }

func (f file) resolve(_ context.Context, _ *Resolver, p parsed) (string, error) {
	if err := f.stat(p); err != nil {
		return "", err
	}
	fh, err := os.Open(p.a)
	if err != nil {
		return "", fail(contract.ErrUnavailable, p, "%v", err)
	}
	defer fh.Close()
	b, err := io.ReadAll(io.LimitReader(fh, maxSecretFile))
	if err != nil {
		return "", fail(contract.ErrUnavailable, p, "%v", err)
	}
	v := strings.TrimSuffix(string(b), "\n")
	return strings.TrimSuffix(v, "\r"), nil
}

// ghCLI: the token of a gh CLI login (`gh auth token --hostname H --user U`),
// for users who'd rather not create a separate token.
type ghCLI struct{}

func (g ghCLI) check(ctx context.Context, r *Resolver, p parsed) error {
	_, err := g.resolve(ctx, r, p)
	return err
}

func (ghCLI) resolve(ctx context.Context, r *Resolver, p parsed) (string, error) {
	out, stderr, code, err := r.run(ctx, p, "gh", "install the GitHub CLI: https://cli.github.com",
		r.toolEnv("GH_CONFIG_DIR"), "auth", "token", "--hostname", p.a, "--user", p.b)
	if err != nil {
		return "", err
	}
	switch {
	case code == 0:
		return strings.TrimSpace(out), nil
	case containsAny(stderr, "no oauth token found"):
		return "", fail(contract.ErrNotFound, p, "gh isn't logged in as %s on %s; run: gh auth login --hostname %s", p.b, p.a, p.a)
	case containsAny(stderr, "unknown flag"):
		return "", fail(contract.ErrUnavailable, p, "this gh is too old for --user; upgrade gh: %s", stderr)
	}
	return "", fail(contract.ErrUnavailable, p, "gh exited with %d: %s", code, stderr)
}
