package workspaces

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
)

// mirrorDir is where the mirror of a remote lives, under ~/.minimill/repos:
// <host>/<owner>/<repo>.git for a hosted remote, local/<name>-<hash>.git
// for a remote on this machine.
func mirrorDir(reposDir, remote string) (string, error) {
	host, p, err := splitRemote(remote)
	if err != nil {
		return "", err
	}
	if host == "" {
		sum := sha256.Sum256([]byte(p))
		name := strings.TrimSuffix(filepath.Base(p), ".git")
		return filepath.Join(reposDir, "local", safeName(name)+"-"+hex.EncodeToString(sum[:6])+".git"), nil
	}
	parts := []string{reposDir, safeName(host)}
	for _, s := range strings.Split(strings.Trim(p, "/"), "/") {
		if s == "" || s == "." || s == ".." {
			return "", fmt.Errorf("remote %q: can't name a mirror for it", remote)
		}
		parts = append(parts, safeName(s))
	}
	if len(parts) < 3 {
		return "", fmt.Errorf("remote %q has no repository path", remote)
	}
	last := len(parts) - 1
	parts[last] = strings.TrimSuffix(parts[last], ".git") + ".git"
	return filepath.Join(parts...), nil
}

var scpLike = regexp.MustCompile(`^(?:[^@/]+@)?([^:/]+):(.+)$`)

// splitRemote returns a remote URL's host and path. The host is empty for
// a path on this machine (a plain path or file://).
func splitRemote(remote string) (host, p string, err error) {
	switch {
	case strings.Contains(remote, "://"):
		u, err := url.Parse(remote)
		if err != nil {
			return "", "", fmt.Errorf("remote %q: %w", remote, err)
		}
		if u.Scheme == "file" {
			return "", u.Path, nil
		}
		return u.Hostname(), u.Path, nil
	case filepath.IsAbs(remote) || strings.HasPrefix(remote, "."):
		return "", remote, nil
	}
	if m := scpLike.FindStringSubmatch(remote); m != nil {
		return m[1], m[2], nil
	}
	return "", "", fmt.Errorf("remote %q isn't a URL git understands", remote)
}

var unsafeChars = regexp.MustCompile(`[^A-Za-z0-9._-]`)

func safeName(s string) string { return unsafeChars.ReplaceAllString(s, "_") }

// validKey is what a workspace may be named after: it ends up in a folder
// name and a branch name.
var validKey = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
