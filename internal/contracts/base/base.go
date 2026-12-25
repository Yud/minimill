// Package base holds the types shared by two or more contract boundaries.
//
// It imports nothing from internal/. Nothing goes here unless at least two
// boundary packages need it.
package base

import (
	"fmt"
	"log/slog"
	"strings"
)

// Scope is the folder whose config declares something: an absolute, clean
// path such as /Users/me/work/acme. What a folder config declares applies at
// and beneath its folder: its credentials resolve only for scopes inside it
// settings apply everywhere, as the scope "/".
type Scope string

// Everywhere is the scope of your own settings.
const Everywhere Scope = "/"

// Contains reports whether inner is s or a folder beneath it.
func (s Scope) Contains(inner Scope) bool {
	if s == Everywhere || s == inner {
		return true
	}
	return strings.HasPrefix(string(inner), string(s)+"/")
}

// Secret holds a secret value. It redacts itself whenever it is printed,
// formatted, logged or marshalled, so a value can't leak into logs or state
// by accident. Call Reveal only at the point of use.
type Secret struct {
	value string
}

// NewSecret wraps a secret value.
func NewSecret(value string) Secret { return Secret{value: value} }

// Reveal returns the secret value.
func (s Secret) Reveal() string { return s.value }

// IsZero reports whether the secret is empty.
func (s Secret) IsZero() bool { return s.value == "" }

const redacted = "[redacted]"

func (Secret) String() string                { return redacted }
func (Secret) GoString() string              { return redacted }
func (Secret) LogValue() slog.Value          { return slog.StringValue(redacted) }
func (Secret) MarshalJSON() ([]byte, error)  { return []byte(`"` + redacted + `"`), nil }
func (Secret) MarshalText() ([]byte, error)  { return []byte(redacted), nil }
func (Secret) Format(f fmt.State, verb rune) { _, _ = f.Write([]byte(redacted)) }

// ProcSpec describes a process to start. It is plain data: the supervisor
// starts it, and the sandbox may wrap it first.
type ProcSpec struct {
	// Path is the executable to run.
	Path string
	Args []string
	// Env is the complete environment. Nothing is inherited from Minimill's
	// own environment; a nil Env means an empty one.
	Env []string
	Dir string
	// Name labels the process in logs, for example "connector:acme/github".
	Name string
}
