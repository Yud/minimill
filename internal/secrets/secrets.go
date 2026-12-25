// Package secrets resolves secret references and resolves each one
// only for scopes inside the folder that declares it. It implements
// contracts/secrets.Resolver.
//
// Values are resolved on every call and never cached or persisted: the
// caller holds a value only as long as it needs it, as a base.Secret that
// redacts itself.
package secrets

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/proc"
	contract "github.com/Yud/minimill/internal/contracts/secrets"
)

// Scope decides whether a reference may resolve for a scope. It is given
// canonical references (see Canonical).
type Scope interface {
	Allows(scope base.Scope, ref contract.Ref) bool
}

// Options configure a Resolver.
type Options struct {
	// Supervisor runs the store CLIs (security, op, gh, secret-tool).
	Supervisor proc.Supervisor
	// Scope is required. Without it, nothing resolves.
	Scope  Scope
	Logger *slog.Logger
	// Timeout bounds each lookup. 1Password may wait for Touch ID, so the
	// default is generous: one minute.
	Timeout time.Duration

	// For tests. Defaults: exec.LookPath, os.Environ, os.UserHomeDir,
	// runtime.GOOS.
	LookPath func(string) (string, error)
	Environ  func() []string
	HomeDir  func() (string, error)
	GOOS     string
}

// Resolver implements contracts/secrets.Resolver.
type Resolver struct {
	opts Options
	log  *slog.Logger
}

var _ contract.Resolver = (*Resolver)(nil)

// New returns a Resolver.
func New(opts Options) *Resolver {
	if opts.Timeout == 0 {
		opts.Timeout = time.Minute
	}
	if opts.LookPath == nil {
		opts.LookPath = exec.LookPath
	}
	if opts.Environ == nil {
		opts.Environ = os.Environ
	}
	if opts.HomeDir == nil {
		opts.HomeDir = os.UserHomeDir
	}
	if opts.GOOS == "" {
		opts.GOOS = goos
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	return &Resolver{opts: opts, log: log.With("module", "secrets")}
}

// Check reports whether ref resolves for scope.
func (r *Resolver) Check(ctx context.Context, scope base.Scope, ref contract.Ref) error {
	p, b, err := r.prepare(scope, ref)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, r.opts.Timeout)
	defer cancel()
	return b.check(ctx, r, p)
}

// Resolve returns the value of ref for scope.
func (r *Resolver) Resolve(ctx context.Context, scope base.Scope, ref contract.Ref) (base.Secret, error) {
	p, b, err := r.prepare(scope, ref)
	if err != nil {
		return base.Secret{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, r.opts.Timeout)
	defer cancel()
	v, err := b.resolve(ctx, r, p)
	if err != nil {
		return base.Secret{}, err
	}
	if v == "" {
		return base.Secret{}, &contract.Error{Kind: contract.ErrNotFound, Ref: p.canonical, Message: "the stored value is empty"}
	}
	r.log.Debug("resolved secret", "scope", scope, "ref", p.canonical)
	return base.NewSecret(v), nil
}

// Store saves value under ref, replacing what's there: a dotenv://
// reference (a line in a .env file) or a keychain:// one. It's how a token
// pasted into the GUI is kept.
// Storing isn't scoped: where a secret may be used is up to the configs
// that declare it.
func (r *Resolver) Store(ctx context.Context, ref contract.Ref, value string) error {
	p, err := r.parse(ref)
	if err != nil {
		return err
	}
	if p.scheme != "keychain" && p.scheme != "dotenv" {
		return &contract.Error{Kind: contract.ErrInvalidRef, Ref: ref, Message: "Minimill stores secrets only in a .env file (dotenv://…) or the keychain (keychain://…)"}
	}
	if value == "" || strings.ContainsAny(value, "\r\n") {
		return &contract.Error{Kind: contract.ErrInvalidRef, Ref: ref, Message: "the value must be one non-empty line"}
	}
	ctx, cancel := context.WithTimeout(ctx, r.opts.Timeout)
	defer cancel()
	if p.scheme == "dotenv" {
		err = (dotenv{}).store(p, value)
	} else {
		err = (keychain{}).store(ctx, r, p, value)
	}
	if err != nil {
		return err
	}
	r.log.Info("stored secret", "ref", p.canonical)
	return nil
}

func (r *Resolver) prepare(scope base.Scope, ref contract.Ref) (parsed, backend, error) {
	p, err := r.parse(ref)
	if err != nil {
		return parsed{}, nil, err
	}
	if r.opts.Scope == nil || !r.opts.Scope.Allows(scope, p.canonical) {
		return parsed{}, nil, &contract.Error{Kind: contract.ErrDenied, Ref: p.canonical,
			Message: fmt.Sprintf("no folder config at or above %s declares this reference", scope)}
	}
	return p, backends[p.scheme], nil
}

// parsed is a reference split into its parts.
type parsed struct {
	scheme    string
	canonical contract.Ref
	// keychain: service, account. op: the whole ref. env: name. file:
	// absolute path. dotenv: absolute path, name. gh: host, user.
	a, b string
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Canonical returns the canonical spelling of a reference, so two spellings
// of the same secret (file://~/x and file:///Users/me/x, gh://me and
// gh://github.com/me) can't be declared in two unrelated folders.
func Canonical(ref contract.Ref) (contract.Ref, error) {
	p, err := New(Options{}).parse(ref)
	if err != nil {
		return "", err
	}
	return p.canonical, nil
}

func (r *Resolver) parse(ref contract.Ref) (parsed, error) {
	bad := func(format string, args ...any) (parsed, error) {
		return parsed{}, &contract.Error{Kind: contract.ErrInvalidRef, Ref: ref, Message: fmt.Sprintf(format, args...)}
	}
	scheme, rest, ok := strings.Cut(string(ref), "://")
	if !ok || rest == "" {
		return bad("expected <scheme>://…, for example keychain://minimill/acme-github")
	}
	p := parsed{scheme: scheme}
	switch scheme {
	case "keychain":
		i := strings.LastIndex(rest, "/")
		if i <= 0 || i == len(rest)-1 {
			return bad("expected keychain://<service>/<account>")
		}
		p.a, p.b = rest[:i], rest[i+1:]
		p.canonical = ref
	case "op":
		if strings.Count(rest, "/") < 2 {
			return bad("expected op://<vault>/<item>/<field>")
		}
		p.a = string(ref)
		p.canonical = ref
	case "env":
		if !envName.MatchString(rest) {
			return bad("expected env://<NAME>, a valid environment variable name")
		}
		p.a = rest
		p.canonical = ref
	case "file":
		path, err := r.absPath(rest)
		if err != nil {
			return bad("%v", err)
		}
		p.a = path
		p.canonical = contract.Ref("file://" + p.a)
	case "dotenv":
		path, name, ok := strings.Cut(rest, "#")
		if !ok || !envName.MatchString(name) {
			return bad("expected dotenv://<path>#<NAME>, for example dotenv://~/.minimill/projects/prj_…/.env#GITHUB_TOKEN")
		}
		abs, err := r.absPath(path)
		if err != nil {
			return bad("%v", err)
		}
		p.a, p.b = abs, name
		p.canonical = contract.Ref("dotenv://" + abs + "#" + name)
	case "gh":
		host, user := "github.com", rest
		if h, u, ok := strings.Cut(rest, "/"); ok {
			host, user = h, u
		}
		if host == "" || user == "" || strings.Contains(user, "/") {
			return bad("expected gh://<user> or gh://<host>/<user>")
		}
		p.a, p.b = host, user
		p.canonical = contract.Ref("gh://" + host + "/" + user)
	default:
		return bad("unknown scheme %q (supported: dotenv, keychain, op, env, file, gh)", scheme)
	}
	return p, nil
}

// absPath expands a leading ~ and requires an absolute path.
func (r *Resolver) absPath(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := r.opts.HomeDir()
		if err != nil {
			return "", fmt.Errorf("can't find the home directory: %v", err)
		}
		path = filepath.Join(home, strings.TrimPrefix(path, "~"))
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("expected an absolute path or one starting with ~/")
	}
	return filepath.Clean(path), nil
}

// FolderScope lets a reference resolve for scopes inside the folder whose
// config declares it.
type FolderScope struct {
	declared map[contract.Ref][]base.Scope
}

// NewFolderScope builds a scope from the references each folder config
// declares, keyed by the config's folder (base.Everywhere for your own
// settings). A reference declared in two unrelated folders, neither inside
// the other, is an error: each secret belongs to one place. The exception
// is shared: projects' folders, whose own settings may each declare the
// same secret, as you chose for each.
func NewFolderScope(refs map[base.Scope][]contract.Ref, shared ...base.Scope) (*FolderScope, error) {
	s := &FolderScope{declared: map[contract.Ref][]base.Scope{}}
	for folder, list := range refs {
		for _, ref := range list {
			c, err := Canonical(ref)
			if err != nil {
				return nil, err
			}
			for _, other := range s.declared[c] {
				if !other.Contains(folder) && !folder.Contains(other) && !(slices.Contains(shared, other) && slices.Contains(shared, folder)) {
					return nil, fmt.Errorf("secret %s is declared in both %s and %s; each secret belongs to one place", c, other, folder)
				}
			}
			s.declared[c] = append(s.declared[c], folder)
		}
	}
	return s, nil
}

// Allows reports whether a folder config at or above scope declares ref.
func (s *FolderScope) Allows(scope base.Scope, ref contract.Ref) bool {
	for _, folder := range s.declared[ref] {
		if folder.Contains(scope) {
			return true
		}
	}
	return false
}
