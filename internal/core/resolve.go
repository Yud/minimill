package core

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/Yud/minimill/internal/contracts/base"
	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
)

// Resolving: which configured connector serves a
// call to an interface, such as tracker.ticket.get. The core never names
// a vendor; the connectors' manifests say what they implement, which links
// are theirs and which git remotes they host.

// resolveRequest is what resolving goes by.
type resolveRequest struct {
	iface string
	// input is the call's input: a URL in it picks the connector that
	// owns it.
	input map[string]any
	// remote is the run's git remote: it picks the code host.
	remote string
}

// resolved is the connector picked, and its manifest.
type resolved struct {
	name     string
	manifest connector.Manifest
}

// manifestIn returns the manifest of the connector a project runs under a
// name, from the folder config that configures it there. A project that
// doesn't configure it gets a built-in or global connector's: never
// another project's.
func (c *Core) manifestIn(ctx context.Context, repo configc.RepoPath, name string) (connector.Manifest, error) {
	var scope base.Scope
	if repo != "" {
		if s, err := c.o.Registry.Settings(repo); err == nil {
			scope = s.Connectors[name].Scope
		}
	}
	return c.o.Connectors.Manifest(ctx, scope, name)
}

// resolveInterface picks the connector configured for a project that
// serves an interface: the one that owns a URL in the input; else, for a
// code host, the one hosting the remote; else the one the project's
// settings name; else the only one there is.
func (c *Core) resolveInterface(ctx context.Context, s configc.Settings, req resolveRequest) (resolved, error) {
	var cands []resolved
	for _, name := range sortedKeys(s.Connectors) {
		m, err := c.o.Connectors.Manifest(ctx, s.Connectors[name].Scope, name)
		if err != nil {
			return resolved{}, fmt.Errorf("connector %s: %w", name, err)
		}
		if _, ok := m.Implements[req.iface]; ok {
			cands = append(cands, resolved{name, m})
		}
	}
	if len(cands) == 0 {
		return resolved{}, fmt.Errorf("no connector configured for this project implements %s: add one to a folder config above it", req.iface)
	}
	names := func(rs []resolved) string {
		out := make([]string, len(rs))
		for i, r := range rs {
			out[i] = r.name
		}
		return strings.Join(out, ", ")
	}

	// 1. A link in the input.
	for _, k := range sortedKeys(req.input) {
		link, ok := req.input[k].(string)
		if !ok || !isLink(link) {
			continue
		}
		var owners []resolved
		for _, r := range cands {
			if r.manifest.OwnsURL(s.Connectors[r.name].Config, link) {
				owners = append(owners, r)
			}
		}
		switch len(owners) {
		case 1:
			return owners[0], nil
		case 0:
			continue
		default:
			return resolved{}, fmt.Errorf("%s %s: connectors %s all claim %s", req.iface, k, names(owners), link)
		}
	}

	// 2. The remote's host.
	if host, _ := remoteParts(req.remote); host != "" {
		var hosts []resolved
		for _, r := range cands {
			if r.manifest.ServesHost(s.Connectors[r.name].Config, host) {
				hosts = append(hosts, r)
			}
		}
		if len(hosts) == 1 {
			return hosts[0], nil
		}
	}

	// 3. The project's choice.
	chosen, from := s.Interfaces[req.iface], "interfaces."+req.iface
	if chosen != "" {
		i := slices.IndexFunc(cands, func(r resolved) bool { return r.name == chosen })
		if i < 0 {
			return resolved{}, fmt.Errorf("%s names %s, which isn't a configured connector implementing %s; these are: %s", from, chosen, req.iface, names(cands))
		}
		return cands[i], nil
	}

	// 4. The only one.
	if len(cands) == 1 {
		return cands[0], nil
	}
	return resolved{}, fmt.Errorf("connectors %s all implement %s: choose one with interfaces: { %s: <name> } in a folder config", names(cands), req.iface, req.iface)
}

// isLink says s is a web link.
func isLink(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

// remoteParts splits a git remote into its host and the repo's path on it,
// without .git: git@github.com:acme/app.git and https://github.com/acme/app
// are github.com and acme/app; a GitLab remote's path can have more parts
// (acme/backend/billing). Both are empty for a path on disk.
func remoteParts(remote string) (host, path string) {
	r := strings.TrimSuffix(strings.TrimSuffix(remote, "/"), ".git")
	switch {
	case strings.Contains(r, "://"):
		u, err := url.Parse(r)
		if err != nil || u.Host == "" || u.Scheme == "file" {
			return "", ""
		}
		host, path = u.Hostname(), strings.TrimPrefix(u.Path, "/")
	case strings.Contains(r, ":") && !strings.HasPrefix(r, "/"):
		// scp-like: [user@]host:path
		h, p, _ := strings.Cut(r, ":")
		if i := strings.LastIndex(h, "@"); i >= 0 {
			h = h[i+1:]
		}
		host, path = h, strings.TrimPrefix(p, "/")
	default:
		return "", ""
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" {
			return "", ""
		}
	}
	if !strings.Contains(path, "/") {
		return "", ""
	}
	return host, path
}
