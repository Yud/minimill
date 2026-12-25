package expr

import (
	"errors"
	"strings"

	"github.com/nikolalohinski/gonja/v2/exec"
)

// slugLength is slug's limit when no length is given.
const slugLength = 50

// Slug makes text safe in a branch name: lowercase
// ASCII letters and digits, each run of other characters one -, no - at
// either end. It's cut to at most n characters at the last - that fits; a
// single word longer than n is cut at n.
func Slug(s string, n int) string {
	var b strings.Builder
	dash := false
	for _, c := range strings.ToLower(s) {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(c)
			dash = false
		} else {
			dash = true
		}
	}
	out := b.String()
	if n < 0 {
		n = 0
	}
	if len(out) <= n {
		return out
	}
	if out[n] == '-' {
		return out[:n]
	}
	if i := strings.LastIndexByte(out[:n], '-'); i > 0 {
		return out[:i]
	}
	return out[:n]
}

// slugFilter is the slug filter: text | slug, or text | slug(n).
func slugFilter(_ *exec.Evaluator, in *exec.Value, params *exec.VarArgs) *exec.Value {
	if in.IsError() {
		return in
	}
	n := slugLength
	if err := params.Take(exec.KeywordArgument("length", exec.AsValue(slugLength), func(v *exec.Value) error {
		if !v.IsInteger() {
			return errors.New("slug's length is a whole number")
		}
		n = v.Integer()
		return nil
	})); err != nil {
		return exec.AsValue(exec.ErrInvalidCall(err))
	}
	if in.IsNil() {
		return exec.AsValue("")
	}
	return exec.AsValue(Slug(in.String(), n))
}

// CheckBranchName says why name isn't a branch name git accepts
// (git check-ref-format --branch), or nil if it is one.
func CheckBranchName(name string) error {
	switch {
	case name == "":
		return errors.New("it's empty")
	case strings.HasPrefix(name, "-"):
		return errors.New("it starts with -")
	case name == "@":
		return errors.New("it's @")
	case strings.Contains(name, ".."):
		return errors.New("it has ..")
	case strings.Contains(name, "@{"):
		return errors.New("it has @{")
	case strings.HasSuffix(name, "."):
		return errors.New("it ends with .")
	}
	for _, c := range name {
		if c < 0x20 || c == 0x7f || strings.ContainsRune(" ~^:?*[\\", c) {
			return errors.New("it has a space, a control character or one of ~^:?*[\\")
		}
	}
	for _, part := range strings.Split(name, "/") {
		switch {
		case part == "":
			return errors.New("it has an empty part between slashes")
		case strings.HasPrefix(part, "."):
			return errors.New("a part starts with .")
		case strings.HasSuffix(part, ".lock"):
			return errors.New("a part ends with .lock")
		}
	}
	return nil
}
