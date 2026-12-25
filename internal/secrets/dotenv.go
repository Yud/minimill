package secrets

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	contract "github.com/Yud/minimill/internal/contracts/secrets"
)

// dotenv: one variable of a .env file, dotenv://<path>#<NAME>. It's where
// the GUI keeps a pasted token by default, in the project's own folder
// (~/.minimill/projects/<id>/.env), and it can name any .env file you
// already keep. The file is read on every use, so an edit applies at once.
//
// The format is the common one: NAME=value lines, an optional "export ",
// values in single or double quotes, # comments; the last NAME wins.
type dotenv struct{}

const maxDotenvFile = 1 << 20

func (d dotenv) check(ctx context.Context, r *Resolver, p parsed) error {
	_, err := d.resolve(ctx, r, p)
	return err
}

func (dotenv) resolve(_ context.Context, _ *Resolver, p parsed) (string, error) {
	data, err := readDotenv(p)
	if err != nil {
		return "", err
	}
	v, ok := dotenvValue(data, p.b)
	if !ok {
		return "", fail(contract.ErrNotFound, p, "%s has no %s", p.a, p.b)
	}
	return v, nil
}

func readDotenv(p parsed) (string, error) {
	info, err := os.Stat(p.a)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "", fail(contract.ErrNotFound, p, "%s doesn't exist", p.a)
	case err != nil:
		return "", fail(contract.ErrUnavailable, p, "%v", err)
	case !info.Mode().IsRegular():
		return "", fail(contract.ErrInvalidRef, p, "%s isn't a regular file", p.a)
	case info.Size() > maxDotenvFile:
		return "", fail(contract.ErrInvalidRef, p, "%s is too large to be a .env file (%d bytes)", p.a, info.Size())
	}
	b, err := os.ReadFile(p.a)
	if err != nil {
		return "", fail(contract.ErrUnavailable, p, "%v", err)
	}
	return string(b), nil
}

var dotenvLine = regexp.MustCompile(`^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.*)$`)

// dotenvValue is the value of name in a .env file's text.
func dotenvValue(data, name string) (string, bool) {
	var val string
	found := false
	sc := bufio.NewScanner(strings.NewReader(data))
	sc.Buffer(make([]byte, 64<<10), maxDotenvFile)
	for sc.Scan() {
		m := dotenvLine.FindStringSubmatch(strings.TrimSuffix(sc.Text(), "\r"))
		if m == nil || m[1] != name {
			continue
		}
		val, found = unquote(m[2]), true
	}
	return val, found
}

func unquote(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && v[0] == '\'' {
		if i := strings.IndexByte(v[1:], '\''); i >= 0 {
			return v[1 : i+1]
		}
	}
	if len(v) >= 2 && v[0] == '"' {
		var b strings.Builder
		for i := 1; i < len(v); i++ {
			switch c := v[i]; {
			case c == '\\' && i+1 < len(v):
				i++
				switch v[i] {
				case 'n':
					b.WriteByte('\n')
				default:
					b.WriteByte(v[i])
				}
			case c == '"':
				return b.String()
			default:
				b.WriteByte(c)
			}
		}
		return b.String()
	}
	if i := strings.Index(v, " #"); i >= 0 {
		v = v[:i]
	}
	return strings.TrimSpace(v)
}

var plainValue = regexp.MustCompile(`^[A-Za-z0-9_\-.:/+=@~,]*$`)

// store sets name in the .env file, replacing its line or adding one, and
// keeps the rest of the file as it is. A new file is readable only by you.
func (dotenv) store(p parsed, value string) error {
	old, err := os.ReadFile(p.a)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fail(contract.ErrUnavailable, p, "%v", err)
	}
	q := value
	if !plainValue.MatchString(value) {
		q = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value) + `"`
	}
	line := p.b + "=" + q
	var out []string
	replaced := false
	text := strings.TrimSuffix(string(old), "\n")
	if text != "" {
		for _, l := range strings.Split(text, "\n") {
			if m := dotenvLine.FindStringSubmatch(strings.TrimSuffix(l, "\r")); m != nil && m[1] == p.b {
				if replaced {
					continue // a later duplicate would win over the new value
				}
				l, replaced = line, true
			}
			out = append(out, l)
		}
	}
	if !replaced {
		out = append(out, line)
	}
	mode := os.FileMode(0o600)
	if info, err := os.Stat(p.a); err == nil {
		mode = info.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(p.a), 0o700); err != nil {
		return fail(contract.ErrUnavailable, p, "%v", err)
	}
	tmp := p.a + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(out, "\n")+"\n"), mode); err != nil {
		return fail(contract.ErrUnavailable, p, "%v", err)
	}
	if err := os.Rename(tmp, p.a); err != nil {
		_ = os.Remove(tmp)
		return fail(contract.ErrUnavailable, p, "%v", err)
	}
	return nil
}
