package core

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
)

// A trigger's parameters: what it gives in on.with, plus what its project
// gives. An event about the project's repo, such as
// code_host.branch.updated, never asks for the repo: the project has it.

// aboutProjectRepo says a connector's event is about the project's repo.
func aboutProjectRepo(m connector.Manifest, own string) bool {
	iface, name, ok := connector.SplitInterface(m.InterfaceEventOf(own))
	return ok && connector.Interfaces[iface].Events[name].ProjectRepo
}

// takesBranch says a connector's event has a branch parameter.
func takesBranch(m connector.Manifest, own string) bool {
	iface, name, ok := connector.SplitInterface(m.InterfaceEventOf(own))
	return ok && connector.Interfaces[iface].Events[name].TakesBranch()
}

// watchWith is the parameters of the watch a trigger needs on a
// connector's event.
func (c *Core) watchWith(ctx context.Context, t configc.Trigger, m connector.Manifest, own string) (map[string]any, error) {
	if !aboutProjectRepo(m, own) {
		return t.On.With, nil
	}
	project := cmp.Or(t.ProjectName, t.Project)
	remote, err := c.o.Workspaces.Remote(ctx, string(t.Repo))
	if err != nil {
		return nil, fmt.Errorf("project %s: %w", project, err)
	}
	slug := repoSlug(remote)
	if slug == "" {
		return nil, fmt.Errorf("project %s: its origin remote isn't a repo on a code host", project)
	}
	with := maps.Clone(t.On.With)
	if with == nil {
		with = map[string]any{}
	}
	with["repo"] = slug
	if b, _ := with["branch"].(string); b == "" && takesBranch(m, own) {
		delete(with, "branch") // the connector takes the repo's default
		s, err := c.o.Registry.Settings(t.Repo)
		if err != nil {
			return nil, fmt.Errorf("project %s: %w", project, err)
		}
		if s.Repo.Base != "" {
			with["branch"] = s.Repo.Base
		}
	}
	return with, nil
}

// withoutRepo is a parameters' schema without the repo, for an event whose
// project gives it.
func withoutRepo(schema json.RawMessage) json.RawMessage {
	var s map[string]any
	if json.Unmarshal(schema, &s) != nil {
		return schema
	}
	if props, ok := s["properties"].(map[string]any); ok {
		delete(props, "repo")
	}
	if req, ok := s["required"].([]any); ok {
		s["required"] = slices.DeleteFunc(req, func(v any) bool { return v == "repo" })
	}
	b, err := json.Marshal(s)
	if err != nil {
		return schema
	}
	return b
}
