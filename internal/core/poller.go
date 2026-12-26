package core

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/Yud/minimill/internal/contracts/base"
	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
	corec "github.com/Yud/minimill/internal/contracts/core"
)

// The poller: for
// each connector scope that a trigger needs, it calls the connector's poll
// with the scope's query watches and stored cursor, every PollEvery, and
// hands what comes back to Receive. A failing poll backs off; a service
// that says to slow down is waited for.
//
// Scopes that log in to the same account (the same connector, settings and
// credential reference: several projects each set up with one token) are
// polled once together, so N projects don't poll one account N times.
// Each scope still receives the events for its own watches, and keeps its
// own cursor and status.

const (
	defaultPollEvery = time.Minute
	// defaultPollTick is how often the poller looks for scopes due.
	defaultPollTick = 5 * time.Second
	// maxBackoff caps the wait after repeated failures.
	maxBackoff = 30 * time.Minute
	// pollTimeout bounds one poll.
	pollTimeout = 2 * time.Minute
)

// PollStatus is how polling a connector scope is going.
type PollStatus = corec.PollStatus

// pollTarget is one connector scope to poll, and its watches.
type pollTarget struct {
	scope   base.Scope
	name    string
	watches []connector.Watch
	// every is the scope's poll_every, or zero for Core's default.
	every time.Duration
	// account tells scopes on the same account apart from others: the
	// connector, its settings and its credential reference. Scopes with
	// no credential each have their own.
	account string
}

type poller struct {
	mu    sync.Mutex
	state map[string]*PollStatus // by EventScope
	// forced are connector names to poll at the next look, "" for all.
	forced map[string]bool
	wake   chan struct{}
	stop   context.CancelFunc
	done   chan struct{}
}

func newPoller() *poller {
	return &poller{state: map[string]*PollStatus{}, forced: map[string]bool{}, wake: make(chan struct{}, 1)}
}

// startPolling starts the poller, if Core has connectors.
func (c *Core) startPolling() {
	if c.o.Connectors == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.poll.stop, c.poll.done = cancel, make(chan struct{})
	tick := c.o.PollTick
	if tick <= 0 {
		tick = defaultPollTick
	}
	go func() {
		defer close(c.poll.done)
		t := time.NewTicker(tick)
		defer t.Stop()
		for {
			c.pollDue(ctx)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			case <-c.poll.wake:
			}
		}
	}()
}

// stopPolling stops the poller and waits for a poll in progress.
func (c *Core) stopPolling() {
	if c.poll.stop == nil {
		return
	}
	c.poll.stop()
	<-c.poll.done
	c.poll.stop = nil
}

// PollNow polls a connector's scopes (every connector's for "") without
// waiting for their turn. It returns at once; the poll follows.
func (c *Core) PollNow(connectorName string) {
	c.poll.mu.Lock()
	c.poll.forced[connectorName] = true
	c.poll.mu.Unlock()
	select {
	case c.poll.wake <- struct{}{}:
	default:
	}
}

// PollStatuses reports every connector scope being polled.
func (c *Core) PollStatuses() []PollStatus {
	c.poll.mu.Lock()
	defer c.poll.mu.Unlock()
	out := make([]PollStatus, 0, len(c.poll.state))
	for _, s := range c.poll.state {
		cp := *s
		cp.Watches = slices.Clone(s.Watches)
		cp.Rejected = slices.Clone(s.Rejected)
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Connector != out[j].Connector {
			return out[i].Connector < out[j].Connector
		}
		return out[i].Scope < out[j].Scope
	})
	return out
}

// pollDue polls every target whose turn has come.
func (c *Core) pollDue(ctx context.Context) {
	targets := c.pollTargets(ctx)
	now := time.Now()
	c.poll.mu.Lock()
	forced := c.poll.forced
	c.poll.forced = map[string]bool{}
	keep := map[string]bool{}
	var due []pollTarget
	for _, t := range targets {
		key := EventScope(t.scope, t.name)
		keep[key] = true
		st, ok := c.poll.state[key]
		if !ok {
			st = &PollStatus{Scope: t.scope, Connector: t.name, NextPoll: now}
			c.poll.state[key] = st
		}
		st.Every = t.every
		if st.Every <= 0 {
			st.Every = c.pollEvery()
		}
		st.EverySeconds = st.Every.Seconds()
		st.Watches = st.Watches[:0]
		for _, w := range t.watches {
			st.Watches = append(st.Watches, w.ID)
		}
		if forced[""] || forced[t.name] || !now.Before(st.NextPoll) {
			due = append(due, t)
		}
	}
	// One member due makes its whole account due: they're polled together.
	dueAccount := map[string]bool{}
	for _, t := range due {
		dueAccount[t.account] = true
	}
	// A scope no trigger needs any more stops being polled. Its cursor
	// stays, so a trigger added later resumes from it.
	for key := range c.poll.state {
		if !keep[key] {
			delete(c.poll.state, key)
		}
	}
	c.poll.mu.Unlock()
	var groups [][]pollTarget
	index := map[string]int{}
	for _, t := range targets {
		if !dueAccount[t.account] {
			continue
		}
		i, ok := index[t.account]
		if !ok {
			i = len(groups)
			index[t.account] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], t)
	}
	for _, g := range groups {
		if ctx.Err() != nil {
			return
		}
		c.pollAccount(ctx, g)
	}
}

// pollAccount polls the scopes of one account once: through the first
// scope's login and cursor, with every scope's watches, at the shortest
// interval among them. Each scope receives the events for its watches and
// stores the cursor, so any of them can lead the next poll.
func (c *Core) pollAccount(ctx context.Context, members []pollTarget) {
	if len(members) == 1 {
		c.pollOne(ctx, members[0])
		return
	}
	lead := members[0]
	merged := pollTarget{scope: lead.scope, name: lead.name, account: lead.account}
	byID := map[string]*connector.Watch{}
	var ids []string
	for _, m := range members {
		if m.every > 0 && (merged.every <= 0 || m.every < merged.every) {
			merged.every = m.every
		}
		for _, w := range m.watches {
			have := byID[w.ID]
			if have == nil {
				cp := w
				cp.Events = slices.Clone(w.Events)
				byID[w.ID] = &cp
				ids = append(ids, w.ID)
				continue
			}
			for _, ev := range w.Events {
				if !slices.Contains(have.Events, ev) {
					have.Events = append(have.Events, ev)
				}
			}
			slices.Sort(have.Events)
			if !w.Since.IsZero() && (have.Since.IsZero() || w.Since.Before(have.Since)) {
				have.Since = w.Since
			}
		}
	}
	sort.Strings(ids)
	resourceWatch := map[string]bool{}
	for _, id := range ids {
		merged.watches = append(merged.watches, *byID[id])
		if byID[id].Resource != "" {
			resourceWatch[byID[id].Resource] = true
		}
	}

	pctx, cancel := context.WithTimeout(ctx, pollTimeout)
	defer cancel()
	cursor, err := c.o.Store.ReadModel().Cursor(pctx, EventScope(lead.scope, lead.name), pollCursor)
	var res connector.PollResult
	if err == nil {
		res, err = c.o.Connectors.Poll(pctx, lead.scope, lead.name, merged.watches, connector.Cursor(cursor))
	}
	if err == nil {
		for _, m := range members {
			own := map[string]bool{}
			for _, w := range m.watches {
				own[w.ID] = true
			}
			mine := connector.PollResult{Cursor: res.Cursor, RetryAfter: res.RetryAfter}
			for _, e := range res.Events {
				if eventFor(e, own, resourceWatch) {
					mine.Events = append(mine.Events, e)
				}
			}
			if _, rerr := c.Receive(pctx, m.scope, m.name, mine); rerr != nil && err == nil {
				err = rerr
			}
		}
	}
	if ctx.Err() != nil {
		return
	}
	for _, m := range members {
		c.pollDone(m, merged.every, err, res)
	}
}

// eventFor says whether a scope with these watches wants an event from a
// poll it shared: one a watch of its own reported, one about a resource it
// watches, or, from a connector that doesn't say which watch reported it,
// any event not about a resource someone else watches.
func eventFor(e connector.Event, own, resourceWatch map[string]bool) bool {
	for _, w := range e.Watches {
		if own[w] {
			return true
		}
	}
	if len(e.Watches) > 0 {
		return false
	}
	if resourceWatch[e.Resource] {
		return own[e.Resource]
	}
	return true
}

// pollOne polls one target and schedules its next poll.
func (c *Core) pollOne(ctx context.Context, t pollTarget) {
	key := EventScope(t.scope, t.name)
	pctx, cancel := context.WithTimeout(ctx, pollTimeout)
	defer cancel()
	cursor, err := c.o.Store.ReadModel().Cursor(pctx, key, pollCursor)
	var res connector.PollResult
	if err == nil {
		res, err = c.o.Connectors.Poll(pctx, t.scope, t.name, t.watches, connector.Cursor(cursor))
	}
	if err == nil {
		_, err = c.Receive(pctx, t.scope, t.name, res)
	}
	if ctx.Err() != nil {
		return // shutting down: the poll is done again at the next start
	}
	c.pollDone(t, t.every, err, res)
}

// pollDone records a poll of t's scope, and schedules its next one.
func (c *Core) pollDone(t pollTarget, every time.Duration, err error, res connector.PollResult) {
	now := time.Now()
	c.poll.mu.Lock()
	defer c.poll.mu.Unlock()
	st, ok := c.poll.state[EventScope(t.scope, t.name)]
	if !ok {
		return
	}
	st.LastPoll = now
	if err != nil {
		st.Failures++
		st.LastError = err.Error()
		c.o.Logger.Warn("poll failed", "connector", t.name, "scope", t.scope, "failures", st.Failures, "err", err)
	} else {
		st.Failures, st.LastError = 0, ""
	}
	st.Rejected = slices.Clone(res.Rejected)
	if every <= 0 {
		every = c.pollEvery()
	}
	st.NextPoll = now.Add(nextPollIn(every, st.Failures, err, res.RetryAfter))
}

func (c *Core) pollEvery() time.Duration {
	if c.o.PollEvery > 0 {
		return c.o.PollEvery
	}
	return defaultPollEvery
}

// nextPollIn is how long to wait before the next poll: the interval after
// a success, doubling with each failure in a row up to maxBackoff, and
// never sooner than the service asked (retry_after).
func nextPollIn(every time.Duration, failures int, err error, retryAfter time.Duration) time.Duration {
	wait := every
	for i := 1; i < failures && wait < maxBackoff; i++ {
		wait *= 2
	}
	if failures > 0 {
		wait = min(wait, max(maxBackoff, every))
	}
	var ce *connector.Error
	if errors.As(err, &ce) && ce.RetryAfter > retryAfter {
		retryAfter = ce.RetryAfter
	}
	return max(wait, retryAfter)
}

// pollTargets works out what to poll from the triggers: for each trigger
// whose project is usable, each connector that reports its event (the
// event type's own, or every one implementing its interface event), in
// the scope that gives the project that connector, watching the query
// the connector declares for the event. Triggers that are off are polled for too, so
// their events are recorded as "trigger off" and turning them on doesn't
// replay old ones.
func (c *Core) pollTargets(ctx context.Context) []pollTarget {
	type group struct {
		scope   base.Scope
		name    string
		account string
		every   time.Duration
		watches map[string]*connector.Watch // by id: a query and its parameters
		events  map[string]map[string]bool  // watch id → event types
	}
	groups := map[string]*group{}
	// add watches what one source of an event needs: for a resource event,
	// each of links (a project's open work items' links, or a waiting run's
	// work item's); for a query event, the query with its parameters.
	add := func(src eventSource, with map[string]any, links func(ref string) []watchedLink) {
		name, conn, m, ev := src.name, src.conn, src.manifest, src.def
		if ev.Query == "" && ev.Resource == "" {
			return
		}
		key := EventScope(conn.Scope, name)
		g := groups[key]
		if g == nil {
			g = &group{scope: conn.Scope, name: name, account: accountKey(conn), every: conn.PollEvery, watches: map[string]*connector.Watch{}, events: map[string]map[string]bool{}}
			groups[key] = g
		}
		if ev.Query == "" {
			for _, wl := range links(m.Resources[ev.Resource].Ref) {
				link := wl.ref
				if w := g.watches[link]; w != nil && wl.since.Before(w.Since) {
					w.Since = wl.since // another work item linked it first
				}
				if g.watches[link] == nil {
					g.watches[link] = &connector.Watch{ID: link, Resource: link, Since: wl.since}
					g.events[link] = map[string]bool{}
				}
				g.events[link][src.own] = true
			}
			return
		}
		id := WatchID(ev.Query, with)
		if g.watches[id] == nil {
			w := &connector.Watch{ID: id, Query: ev.Query}
			if len(with) > 0 {
				w.Input, _ = json.Marshal(with)
			}
			g.watches[id] = w
			g.events[id] = map[string]bool{}
		}
		g.events[id][src.own] = true
	}
	for _, b := range c.o.Registry.Triggers() {
		if b.Broken != "" || b.Repo == "" {
			continue
		}
		for _, src := range c.eventSources(ctx, b.Repo, b.On.Event) {
			// A resource event: each of the project's open work items' links
			// to that kind of resource, such as their PRs.
			with, err := c.watchWith(ctx, b, src.manifest, src.own)
			if err != nil {
				c.o.Logger.Warn("can't watch a trigger's event", "trigger", b.ID, "event", src.own, "err", err)
				continue
			}
			add(src, with, func(ref string) []watchedLink { return c.watchedLinks(ctx, b.Project, ref) })
		}
	}
	// Runs waiting for events: their work item's links, for the events
	// their route steps' cases name.
	c.routeWatches(ctx, func(repo configc.RepoPath, event string, links func(ref string) []watchedLink) {
		for _, src := range c.eventSources(ctx, repo, event) {
			add(src, nil, links)
		}
	})
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]pollTarget, 0, len(keys))
	for _, k := range keys {
		g := groups[k]
		t := pollTarget{scope: g.scope, name: g.name, every: g.every, account: g.account}
		for _, id := range sortedKeys(g.watches) {
			w := *g.watches[id]
			w.Events = sortedKeys(g.events[id])
			t.watches = append(t.watches, w)
		}
		out = append(out, t)
	}
	return out
}

// accountKey tells apart the accounts connector settings log in to: the
// same connector, settings (a Jira site, say) and credential reference is
// the same login. Settings without a credential are their scope's own.
func accountKey(conn configc.Connector) string {
	if conn.Credential == nil || conn.Credential.Ref == "" {
		return "scope\x00" + string(conn.Scope) + "\x00" + conn.Name
	}
	b, _ := json.Marshal([]any{conn.Name, conn.Config, conn.Credential.Kind, conn.Credential.Username, conn.Credential.Ref})
	return string(b)
}
