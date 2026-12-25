package main

// Custom connectors:
// Go source in a project's .minimill/connectors/<name>/ or in
// ~/.minimill/connectors/<name>/, built into ~/.minimill/connector-builds/
// from the accepted version, and run like a built-in one.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/Yud/minimill/internal/api"
	"github.com/Yud/minimill/internal/config"
	"github.com/Yud/minimill/internal/connectors/build"
	"github.com/Yud/minimill/internal/connectors/builtin"
	"github.com/Yud/minimill/internal/contracts/base"
	contract "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
)

// buildTimeout caps building one connector, downloads included.
const buildTimeout = 5 * time.Minute

// builders are by cache folder: the host and the API share one, so the
// API sees a version that didn't build.
var builders sync.Map

// newBuilder returns the builder for the registry's folder.
func newBuilder(reg *config.Registry) *build.Builder {
	cache := filepath.Join(reg.Dir(), "connector-builds")
	b, _ := builders.LoadOrStore(cache, &build.Builder{Cache: cache})
	return b.(*build.Builder)
}

// customConnector returns the custom connector a scope runs: the
// project's own when the scope is the project, else the global one. With
// no scope (reading a manifest), it's the global one: never another
// project's, whose code would then decide for this one.
func customConnector(reg *config.Registry, scope base.Scope, name string) (contract.CustomConnector, error) {
	c, ok, err := reg.CustomConnector(contract.RepoPath(scope), name)
	if err != nil {
		return contract.CustomConnector{}, err
	}
	if !ok {
		return contract.CustomConnector{}, fmt.Errorf("connector %s isn't found: it isn't built in, nor in a project's .minimill/connectors or %s", name, filepath.Join(reg.Dir(), "connectors"))
	}
	return c, nil
}

// customLaunch builds the accepted version of a custom connector, if it
// isn't built yet, and returns how to start it: with an empty environment
func customLaunch(builds *build.Builder, c contract.CustomConnector) (base.ProcSpec, error) {
	if c.AcceptedPath == "" {
		return base.ProcSpec{}, connector.Errorf(connector.ErrUnavailable,
			"connector %s in %s waits to be accepted: minimill connector accept <project> %s", c.Name, c.Path, c.Name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), buildTimeout)
	defer cancel()
	bin, err := builds.Binary(ctx, c.Name, c.Accepted, c.AcceptedPath)
	if err != nil {
		return base.ProcSpec{}, connector.Errorf(connector.ErrUnavailable, "%v", err)
	}
	return base.ProcSpec{Path: bin, Name: "connector:" + c.Name}, nil
}

// unavailable says why a custom connector can't run now, without building
// it; empty if it can, or may once built.
func unavailable(builds *build.Builder, c contract.CustomConnector) string {
	switch {
	case c.Accepted == "":
		return "it waits to be accepted"
	case c.AcceptedPath == "":
		return "the accepted version's copy is missing; accept it again"
	}
	if _, ok := builds.Built(c.Name, c.Accepted); ok {
		return ""
	}
	if err := builds.Failed(c.Name, c.Accepted); err != nil {
		return err.Error()
	}
	if _, err := build.FindGo(); err != nil {
		return err.Error()
	}
	return ""
}

// connectorList implements api.ConnectorList.
type connectorList struct {
	reg    *config.Registry
	builds *build.Builder
}

func (l connectorList) info(c contract.CustomConnector) api.ConnectorInfo {
	origin := "project"
	if c.Origin == contract.OriginShared {
		origin = "global"
	}
	return api.ConnectorInfo{
		Name: c.Name, Origin: origin, Path: c.Path, AlsoGlobal: c.AlsoGlobal, State: c.State,
		Current: c.Current, Accepted: c.Accepted, Unavailable: unavailable(l.builds, c), Problems: c.Problems,
	}
}

func (l connectorList) List(project string) ([]api.ConnectorInfo, error) {
	custom, err := l.reg.CustomConnectors(project)
	if err != nil {
		return nil, err
	}
	var out []api.ConnectorInfo
	for _, name := range builtin.Names() {
		out = append(out, api.ConnectorInfo{Name: name, Origin: "builtin"})
	}
	for _, c := range custom {
		out = append(out, l.info(c))
	}
	return out, nil
}

func (l connectorList) Share(project, name string) (api.ConnectorInfo, error) {
	c, err := l.reg.ShareConnector(project, name)
	if err != nil {
		return api.ConnectorInfo{}, err
	}
	return l.info(c), nil
}

func (l connectorList) Delete(project, name string) error {
	_, err := deleteConnector(l.reg, project, name)
	return err
}

// deleteConnector deletes a project's custom connector, saying so for a
// built-in one, which can't be deleted.
func deleteConnector(reg *config.Registry, project, name string) (contract.CustomConnector, error) {
	c, err := reg.DeleteConnector(project, name)
	if errors.Is(err, contract.ErrNotFound) && slices.Contains(builtin.Names(), name) {
		return c, fmt.Errorf("connector %s is built in, and only a custom connector can be deleted: %w", name, contract.ErrNotFound)
	}
	return c, err
}

// connectorList prints `minimill connector list [project]`: the built-in
// connectors, and a project's custom ones with where they come from.
func connectorListCmd(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		for _, n := range builtin.Names() {
			fmt.Fprintln(stdout, n)
		}
		return nil
	}
	if len(args) != 1 {
		return errors.New("usage: minimill connector list [project]")
	}
	reg, err := newRegistry()
	if err != nil {
		return err
	}
	list, err := connectorList{reg: reg, builds: newBuilder(reg)}.List(args[0])
	if err != nil {
		return err
	}
	for _, c := range list {
		line := fmt.Sprintf("%-20s %-8s", c.Name, c.Origin)
		if c.AlsoGlobal {
			line += " (also global)"
		}
		if c.State != "" {
			line += fmt.Sprintf(" [%s: minimill connector accept %s %s]", c.State, args[0], c.Name)
		}
		if c.Unavailable != "" {
			line += " unavailable: " + c.Unavailable
		}
		fmt.Fprintln(stdout, line)
		for _, p := range c.Problems {
			fmt.Fprintf(stdout, "         %s\n", p)
		}
	}
	return nil
}

// connectorAcceptCmd runs `minimill connector accept <project> <name>`.
func connectorAcceptCmd(args []string, stdout io.Writer) error {
	if len(args) != 2 {
		return errors.New("usage: minimill connector accept <project> <name>")
	}
	reg, err := newRegistry()
	if err != nil {
		return err
	}
	c, err := reg.AcceptConnector(args[0], args[1])
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "accepted connector %s (%s) in %s\n", c.Name, c.State, c.Path)
	return nil
}

// connectorShareCmd runs `minimill connector share <project> <name>`.
func connectorShareCmd(args []string, stdout io.Writer) error {
	if len(args) != 2 {
		return errors.New("usage: minimill connector share <project> <name>")
	}
	reg, err := newRegistry()
	if err != nil {
		return err
	}
	c, err := reg.ShareConnector(args[0], args[1])
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "shared connector %s: every project can use it from %s; %s keeps its own copy\n", c.Name, c.Path, args[0])
	return nil
}

// connectorDeleteCmd runs `minimill connector delete <project> <name>`.
func connectorDeleteCmd(args []string, stdout io.Writer) error {
	if len(args) != 2 {
		return errors.New("usage: minimill connector delete <project> <name>")
	}
	reg, err := newRegistry()
	if err != nil {
		return err
	}
	c, err := deleteConnector(reg, args[0], args[1])
	if err != nil {
		return err
	}
	switch {
	case c.Origin == contract.OriginShared:
		fmt.Fprintf(stdout, "deleted connector %s from %s: it's removed from all projects\n", c.Name, c.Path)
	case c.AlsoGlobal:
		fmt.Fprintf(stdout, "deleted connector %s from %s: %s now uses the global copy\n", c.Name, c.Path, args[0])
	default:
		fmt.Fprintf(stdout, "deleted connector %s from %s\n", c.Name, c.Path)
	}
	return nil
}
