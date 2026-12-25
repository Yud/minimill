// Package build builds custom connectors from their Go source into
// Minimill's cache, ~/.minimill/connector-builds/<hash>/<name>
// committed; the binary for each accepted version is built once.
package build

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// ErrNoGo means the go command isn't installed, or Minimill can't find it.
var ErrNoGo = errors.New("Go isn't installed, so Minimill can't build custom connectors: install it with `brew install go` on macOS, or from https://go.dev/dl/. If it is installed, the PATH Minimill runs with may not include it")

// goPlaces are where installers put the go command, for when PATH doesn't
// have it (a daemon started outside your shell).
var goPlaces = []string{"/opt/homebrew/bin/go", "/usr/local/go/bin/go", "/usr/local/bin/go"}

// FindGo returns the go command's path, or ErrNoGo.
func FindGo() (string, error) {
	if p, err := exec.LookPath("go"); err == nil {
		return p, nil
	}
	for _, p := range goPlaces {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p, nil
		}
	}
	return "", ErrNoGo
}

// Builder builds connectors into Cache. It's safe for concurrent use.
type Builder struct {
	// Cache is the folder that holds the builds:
	// ~/.minimill/connector-builds.
	Cache string
	// Go is the go command; empty finds it with FindGo at each build.
	Go string

	mu sync.Mutex
	// failed are the versions that didn't build, by Path, so they aren't
	// built again at every call. A missing go command isn't kept.
	failed map[string]error
}

// Path is where a connector's version is built: <cache>/<hash>/<name>.
func (b *Builder) Path(name, hash string) string {
	return filepath.Join(b.Cache, strings.TrimPrefix(hash, "sha256:"), name)
}

// Built reports whether a connector's version is built, and where.
func (b *Builder) Built(name, hash string) (string, bool) {
	p := b.Path(name, hash)
	fi, err := os.Stat(p)
	return p, err == nil && fi.Mode().IsRegular()
}

// Failed returns why a connector's version didn't build, or nil.
func (b *Builder) Failed(name, hash string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.failed[b.Path(name, hash)]
}

// Binary returns the binary for a connector's version (hash), built from
// the Go module in src if it isn't built yet.
func (b *Builder) Binary(ctx context.Context, name, hash, src string) (string, error) {
	if p, ok := b.Built(name, hash); ok {
		return p, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if p, ok := b.Built(name, hash); ok {
		return p, nil
	}
	out := b.Path(name, hash)
	if err := b.failed[out]; err != nil {
		return "", err
	}
	goCmd := b.Go
	if goCmd == "" {
		var err error
		if goCmd, err = FindGo(); err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
		return "", err
	}
	// The daemon and a CLI command may build at once.
	tmp := fmt.Sprintf("%s.%d.tmp", out, os.Getpid())
	err := checkReplaces(ctx, goCmd, src)
	if err == nil {
		cmd := exec.CommandContext(ctx, goCmd, "build", "-o", tmp, ".")
		cmd.Dir = src
		cmd.Env = goEnv()
		var output bytes.Buffer
		cmd.Stdout, cmd.Stderr = &output, &output
		if err = cmd.Run(); err != nil {
			err = fmt.Errorf("%v\n%s", err, tail(output.String(), 4000))
		}
	}
	if err != nil {
		_ = os.Remove(tmp)
		err = fmt.Errorf("building connector %s: %v", name, err)
		if ctx.Err() == nil {
			if b.failed == nil {
				b.failed = map[string]error{}
			}
			b.failed[out] = err
		}
		return "", err
	}
	if err := os.Rename(tmp, out); err != nil {
		return "", err
	}
	return out, nil
}

// goEnv is the go command's environment. Static binaries, and no C
// compiler run on the connector's behalf. No go.work: a workspace file
// above the accepted copy would bring in code nobody accepted.
func goEnv() []string {
	return append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off")
}

// checkReplaces fails a module whose go.mod replaces a module with a
// folder outside its own. The acceptance hash covers only the connector's
// folder, so such a folder could change and run without being accepted.
// A replace with a module version is fine: go.sum pins it.
func checkReplaces(ctx context.Context, goCmd, src string) error {
	cmd := exec.CommandContext(ctx, goCmd, "mod", "edit", "-json")
	cmd.Dir = src
	cmd.Env = goEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("reading go.mod: %v\n%s", err, tail(stderr.String(), 4000))
	}
	var mod struct {
		Replace []struct {
			Old, New struct{ Path, Version string }
		}
	}
	if err := json.Unmarshal(out, &mod); err != nil {
		return fmt.Errorf("reading go.mod: %v", err)
	}
	for _, r := range mod.Replace {
		if r.New.Version != "" {
			continue
		}
		p := filepath.FromSlash(r.New.Path)
		if filepath.IsAbs(p) || !filepath.IsLocal(p) {
			return fmt.Errorf("go.mod replaces %s with %s, a folder outside the connector's: only the connector's folder is accepted, so use a module version or a folder inside it", r.Old.Path, r.New.Path)
		}
	}
	return nil
}

// tail is the end of s, at most n bytes.
func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}
