package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Yud/minimill/internal/contracts/base"
	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
)

// manifestsOnly serves manifests and nothing else: resolving needs no more.
type manifestsOnly map[string]connector.Manifest

func (m manifestsOnly) Manifest(_ context.Context, _ base.Scope, name string) (connector.Manifest, error) {
	if mf, ok := m[name]; ok {
		return mf, nil
	}
	return connector.Manifest{}, fmt.Errorf("no connector %s", name)
}
func (manifestsOnly) Check(context.Context, base.Scope, string) (connector.CheckResult, error) {
	return connector.CheckResult{}, nil
}
func (manifestsOnly) Poll(context.Context, base.Scope, string, []connector.Watch, connector.Cursor) (connector.PollResult, error) {
	return connector.PollResult{}, nil
}
func (manifestsOnly) Act(context.Context, base.Scope, string, string, json.RawMessage, string) (json.RawMessage, error) {
	return nil, nil
}
func (manifestsOnly) Read(context.Context, base.Scope, string, string, json.RawMessage) (json.RawMessage, error) {
	return nil, nil
}

func trackerManifest(name string, match connector.Match) connector.Manifest {
	return connector.Manifest{
		Name:       name,
		Reads:      map[string]connector.Operation{"item.get": {}},
		Implements: map[string]connector.Implementation{connector.Tracker: {Version: 1, Reads: map[string]string{"ticket.get": "item.get"}}},
		Match:      match,
	}
}

func hostManifest(name, host string) connector.Manifest {
	return connector.Manifest{
		Name:       name,
		Actions:    map[string]connector.Operation{"pr.open": {}},
		Implements: map[string]connector.Implementation{connector.CodeHost: {Version: 1, Actions: map[string]string{"pr.open": "pr.open"}}},
		Match:      connector.Match{ConfigURL: "api_url"},
		Git:        &connector.Git{Hosts: []string{host}, Username: "u"},
	}
}

// TestResolveInterface checks how the connector serving an interface is
// picked, with made-up vendors: the
// rules go by what manifests declare, never by names.
func TestResolveInterface(t *testing.T) {
	t.Parallel()
	c := &Core{o: Options{Connectors: manifestsOnly{
		"tasks":  trackerManifest("tasks", connector.Match{URLs: []string{"https://tasks.example/"}}),
		"issues": trackerManifest("issues", connector.Match{ConfigURL: "site"}),
		"hub":    hostManifest("hub", "hub.example"),
		"lab":    hostManifest("lab", "lab.example"),
		"plain":  {Name: "plain"},
	}}}
	conns := func(names ...string) map[string]configc.Connector {
		out := map[string]configc.Connector{}
		for _, n := range names {
			cfg := json.RawMessage(`{}`)
			switch n {
			case "issues":
				cfg = json.RawMessage(`{"site": "https://acme.issues.example"}`)
			case "lab":
				cfg = json.RawMessage(`{"api_url": "https://git.acme.example/api/v4"}`)
			}
			out[n] = configc.Connector{Name: n, Config: cfg}
		}
		return out
	}
	both := conns("tasks", "issues", "hub", "lab", "plain")
	for _, tc := range []struct {
		name       string
		settings   configc.Settings
		req        resolveRequest
		want, fail string
	}{
		{"a link a connector's match owns", configc.Settings{Connectors: both},
			resolveRequest{iface: "tracker", input: map[string]any{"key": "https://tasks.example/0/1/2"}}, "tasks", ""},
		{"a link on a configured site", configc.Settings{Connectors: both},
			resolveRequest{iface: "tracker", input: map[string]any{"key": "https://acme.issues.example/browse/A-1"}}, "issues", ""},
		{"a bare key: the project's choice", configc.Settings{Connectors: both, Interfaces: map[string]string{"tracker": "issues"}},
			resolveRequest{iface: "tracker", input: map[string]any{"key": "A-1"}}, "issues", ""},
		{"a bare key, two trackers, no choice", configc.Settings{Connectors: both},
			resolveRequest{iface: "tracker", input: map[string]any{"key": "A-1"}}, "", "choose one with interfaces: { tracker: <name> }"},
		{"the only tracker", configc.Settings{Connectors: conns("issues", "hub")},
			resolveRequest{iface: "tracker", input: map[string]any{"key": "A-1"}}, "issues", ""},
		{"a choice that doesn't implement it", configc.Settings{Connectors: both, Interfaces: map[string]string{"tracker": "hub"}},
			resolveRequest{iface: "tracker", input: map[string]any{"key": "A-1"}}, "", "isn't a configured connector implementing tracker"},
		{"the remote's host", configc.Settings{Connectors: both},
			resolveRequest{iface: "code_host", remote: "git@hub.example:acme/app.git"}, "hub", ""},
		{"a self-hosted remote, from config", configc.Settings{Connectors: both},
			resolveRequest{iface: "code_host", remote: "https://git.acme.example/acme/backend/app.git"}, "lab", ""},
		{"nothing implements it", configc.Settings{Connectors: conns("plain")},
			resolveRequest{iface: "code_host"}, "", "no connector configured for this project implements code_host"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := c.resolveInterface(context.Background(), tc.settings, tc.req)
			if tc.fail != "" {
				if err == nil || !strings.Contains(err.Error(), tc.fail) {
					t.Fatalf("got %q, %v; want an error with %q", got.name, err, tc.fail)
				}
				return
			}
			if err != nil || got.name != tc.want {
				t.Fatalf("got %q, %v; want %q", got.name, err, tc.want)
			}
		})
	}
}
