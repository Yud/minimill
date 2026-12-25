// Package secrets is the contract for resolving secret references.
package secrets

import (
	"context"
	"errors"
	"fmt"

	"github.com/Yud/minimill/internal/contracts/base"
)

// Ref is a reference to a secret, never the secret itself:
//
//	keychain://<service>/<account>   macOS Keychain, or the Secret Service on Linux
//	op://<vault>/<item>/<field>      1Password, through the op CLI
//	env://<NAME>                     an environment variable of the Minimill daemon
//	file://<path>                    a file only the user can read (~ allowed)
//	gh://[<host>/]<user>             the token of a gh CLI login
type Ref string

// Resolver turns references into values for a scope: a reference resolves
// only for scopes inside the folder whose config declares it.
type Resolver interface {
	// Check reports whether the reference resolves for the scope. Where
	// the store allows it, the value isn't read.
	Check(ctx context.Context, scope base.Scope, ref Ref) error
	Resolve(ctx context.Context, scope base.Scope, ref Ref) (base.Secret, error)
}

// Proxies start credential-injecting proxies, so a caller such as a
// connector never holds the secret (a placeholder is swapped for the secret).
type Proxies interface {
	// StartProxy starts a proxy on 127.0.0.1 for the scope's ref. A
	// request to BaseURL/<host>/<path> goes to https://<host>/<path>, only
	// for the given hosts, with Placeholder in its headers swapped for the
	// secret.
	StartProxy(ctx context.Context, scope base.Scope, ref Ref, hosts []string) (Proxy, error)
}

// Proxy is a running proxy.
type Proxy struct {
	BaseURL     string
	Placeholder string
	// Close stops the proxy.
	Close func() error
}

// ErrorKind classifies resolution failures.
type ErrorKind string

const (
	// ErrInvalidRef: the reference is malformed or uses an unknown scheme.
	ErrInvalidRef ErrorKind = "invalid_ref"
	// ErrDenied: no folder config at or above the scope declares the reference.
	ErrDenied ErrorKind = "denied"
	// ErrNotFound: the store has no such secret.
	ErrNotFound ErrorKind = "not_found"
	// ErrLocked: the store needs a human to unlock it or sign in (a locked
	// keychain, 1Password asking for Touch ID). Runs that need it should
	// wait for the user, not fail.
	ErrLocked ErrorKind = "locked"
	// ErrUnavailable: the store's tool is missing or broken.
	ErrUnavailable ErrorKind = "unavailable"
)

// Error is returned by Resolver. It never contains a secret value.
type Error struct {
	Kind ErrorKind
	Ref  Ref
	// Message says what went wrong and, where possible, how to fix it.
	Message string
}

func (e *Error) Error() string {
	return fmt.Sprintf("secret %s: %s: %s", e.Ref, e.Kind, e.Message)
}

// KindOf returns the kind of a resolution error, or "" for other errors.
func KindOf(err error) ErrorKind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return ""
}
