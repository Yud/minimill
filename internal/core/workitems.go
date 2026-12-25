package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/store"
)

// Work items and their links: an action that
// makes something with a resource, such as pr.open's PR, links it to the
// run's work item, so the events about it find the work item.

// linkResource adds an action's output resource, if it has one, to the
// run's work item. A run without a work item (started by hand) gets one,
// keyed by the resource. Doing it twice changes nothing.
func (c *Core) linkResource(ctx context.Context, run store.RunID, project, branch string, out json.RawMessage) error {
	var o struct {
		Resource string `json:"resource"`
	}
	if json.Unmarshal(out, &o) != nil || !isResourceRef(o.Resource) {
		return nil
	}
	r, err := c.o.Store.ReadModel().Run(ctx, run)
	if err != nil {
		return err
	}
	return c.o.Store.Tx(ctx, func(q store.Querier) error {
		key := r.WorkItem
		if key == "" {
			key = o.Resource
			if err := c.o.Store.SetRunWorkItem(ctx, q, run, key); err != nil {
				return err
			}
		}
		if _, err := c.o.Store.EnsureWorkItem(ctx, q, store.WorkItem{
			Key: key, Project: project, Source: "run", Links: []string{o.Resource}, CreatedAt: time.Now(),
		}, true); err != nil {
			return err
		}
		if err := c.o.Store.LinkWorkItem(ctx, q, key, []string{o.Resource}, time.Now()); err != nil {
			return err
		}
		// A run that made its work item owns it; one a trigger started has owned it from the start.
		if r.WorkItem == "" {
			if err := c.o.Store.SetWorkItemOwner(ctx, q, key, run); err != nil {
				return err
			}
		}
		// The branch the PR is on, for the runs that continue it.
		if branch == "" {
			return nil
		}
		return c.o.Store.SetWorkItemBranch(ctx, q, key, branch)
	})
}

// workspaceWorkItem is a workflow's workspace source that continues the
// branch its work item's PR is on.
const workspaceWorkItem = configc.WorkspaceWorkItem

// workItemBranch is the branch a run with a work_item workspace continues:
// its work item's.
func (c *Core) workItemBranch(ctx context.Context, run store.RunID) (string, error) {
	r, err := c.o.Store.ReadModel().Run(ctx, run)
	if err != nil {
		return "", err
	}
	if r.WorkItem == "" {
		return "", errors.New("it continues a work item's branch, and this run has no work item: start it from a trigger on the PR")
	}
	w, err := c.o.Store.ReadModel().WorkItem(ctx, r.WorkItem)
	if err != nil {
		return "", err
	}
	if w.Branch == "" {
		return "", fmt.Errorf("work item %s has no branch yet: no run of it has opened a PR", w.Key)
	}
	return w.Branch, nil
}

// isResourceRef says s looks like a connector's resource reference, such
// as github:acme/billing#481: a connector name, a colon, and something.
func isResourceRef(s string) bool {
	name, rest, ok := strings.Cut(s, ":")
	return ok && name != "" && rest != "" && !strings.HasPrefix(rest, "//")
}

// linkedWorkItem finds the open work item an event is about by its links:
// its resource first, then its other links. "" if none is.
func (c *Core) linkedWorkItem(ctx context.Context, e store.ConnectorEvent) (store.WorkItem, bool, error) {
	links := append([]string{e.Resource}, e.Links...)
	for _, l := range links {
		if l == "" {
			continue
		}
		items, err := c.o.Store.ReadModel().WorkItems(ctx, store.WorkItemFilter{Status: store.WorkItemOpen, Link: l})
		if err != nil {
			return store.WorkItem{}, false, err
		}
		if len(items) > 0 {
			// The newest: a ticket reopened with a new PR wins over an
			// old one.
			return items[len(items)-1], true, nil
		}
	}
	return store.WorkItem{}, false, nil
}

// watchedLinks returns the links of a project's open work items that
// are resources of the pattern ref, such as github:{owner}/{repo}#{number}:
// what a trigger on that resource's events watches. Each comes with when
// it was linked (the earliest, if several work items link it), which the
// watch passes on as Since.
func (c *Core) watchedLinks(ctx context.Context, project, ref string) []watchedLink {
	re := refPattern(ref)
	if re == nil {
		return nil
	}
	items, err := c.o.Store.ReadModel().WorkItems(ctx, store.WorkItemFilter{Project: project, Status: store.WorkItemOpen})
	if err != nil {
		c.o.Logger.Warn("can't list the work items to watch", "project", project, "err", err)
		return nil
	}
	var out []watchedLink
	for _, w := range items {
		for _, l := range w.Links {
			if !re.MatchString(l) {
				continue
			}
			since, ok := w.LinkedAt[l]
			if !ok {
				since = w.CreatedAt
			}
			i := slices.IndexFunc(out, func(x watchedLink) bool { return x.ref == l })
			switch {
			case i < 0:
				out = append(out, watchedLink{ref: l, since: since})
			case since.Before(out[i].since):
				out[i].since = since
			}
		}
	}
	return out
}

// watchedLink is a resource a work item links, and when it was linked.
type watchedLink struct {
	ref   string
	since time.Time
}

// refPattern turns a resource's reference pattern into a regexp: each
// {name} is one part without / # or :, and each {name...} a path that may
// have slashes, such as a GitLab project in nested groups. nil for an
// empty pattern.
func refPattern(ref string) *regexp.Regexp {
	if ref == "" {
		return nil
	}
	var b strings.Builder
	b.WriteString("^")
	for ref != "" {
		i := strings.Index(ref, "{")
		j := strings.Index(ref, "}")
		if i < 0 || j < i {
			b.WriteString(regexp.QuoteMeta(ref))
			break
		}
		b.WriteString(regexp.QuoteMeta(ref[:i]))
		if strings.HasSuffix(ref[i:j], "...") {
			b.WriteString(`[^#:]+?`)
		} else {
			b.WriteString(`[^/#:]+`)
		}
		ref = ref[j+1:]
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil
	}
	return re
}

// routeWatches calls watch for each event a waiting run's route step names,
// with the run's project folder and its work item's links.
func (c *Core) routeWatches(ctx context.Context, watch func(repo configc.RepoPath, event string, links func(ref string) []watchedLink)) {
	waits, err := c.o.Store.ReadModel().RouteWaits(ctx)
	if err != nil {
		c.o.Logger.Warn("can't list the runs waiting for events", "err", err)
		return
	}
	paths := map[string]configc.RepoPath{}
	for _, p := range c.o.Registry.Projects() {
		if p.Broken == "" {
			paths[p.ID] = p.Path
		}
	}
	for _, w := range waits {
		repo, ok := paths[w.Project]
		if !ok {
			continue
		}
		if w.Agent {
			// An agent's wait_for: the resources it named and those linked
			// to them (the PRs runs opened for a ticket, as they come),
			// from the start of their history, so an event that already
			// happened is found.
			for _, cond := range w.Conditions {
				named := c.linkedTo(ctx, w.Project, cond.On)
				links := func(ref string) []watchedLink {
					re := refPattern(ref)
					var out []watchedLink
					for _, l := range named {
						if re != nil && re.MatchString(l) {
							out = append(out, watchedLink{ref: l, since: time.Unix(0, 0).UTC()})
						}
					}
					return out
				}
				watch(repo, cond.Event, links)
			}
			continue
		}
		wi, err := c.o.Store.ReadModel().WorkItem(ctx, w.WorkItem)
		if err != nil {
			continue
		}
		links := func(ref string) []watchedLink {
			re := refPattern(ref)
			if re == nil {
				return nil
			}
			var out []watchedLink
			for _, l := range wi.Links {
				if re.MatchString(l) {
					since, ok := wi.LinkedAt[l]
					if !ok {
						since = wi.CreatedAt
					}
					out = append(out, watchedLink{ref: l, since: since})
				}
			}
			return out
		}
		for _, ev := range w.Events {
			watch(repo, ev, links)
		}
	}
}
