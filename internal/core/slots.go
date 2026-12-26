package core

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/Yud/minimill/internal/contracts/base"
	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/store"
)

// slotLimit is one limit a session counts against: everywhere, beneath a
// folder, or for one agent.
type slotLimit struct {
	key string
	max int
}

// slots limits how many agent sessions run at once. A session
// holds a slot while it runs, including while it holds a question for
// you; a suspended agent, and a run waiting for you, hold none. Waiters
// get slots in order, resumed sessions first; one that can't run
// yet (its agent is at its own limit) doesn't block the others. It lives
// in memory: there's one daemon, and after a restart sessions ask again.
type slots struct {
	mu    sync.Mutex
	used  map[string]int
	queue []*slotTicket
	seq   int
}

type slotTicket struct {
	s        *slots
	limits   []slotLimit
	resumed  bool
	seq      int
	granted  bool
	released bool
	ready    chan struct{}
}

func newSlots() *slots { return &slots{used: map[string]int{}} }

// take asks for a slot under every limit; the ticket says whether it was
// granted at once, and waits otherwise.
func (s *slots) take(limits []slotLimit, resumed bool) *slotTicket {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	t := &slotTicket{s: s, limits: limits, resumed: resumed, seq: s.seq, ready: make(chan struct{})}
	s.queue = append(s.queue, t)
	sort.SliceStable(s.queue, func(i, j int) bool {
		if s.queue[i].resumed != s.queue[j].resumed {
			return s.queue[i].resumed
		}
		return s.queue[i].seq < s.queue[j].seq
	})
	s.dispatch()
	return t
}

func (s *slots) fits(limits []slotLimit) bool {
	for _, l := range limits {
		if s.used[l.key] >= l.max {
			return false
		}
	}
	return true
}

// dispatch grants waiters in order, each that fits; s.mu is held.
func (s *slots) dispatch() {
	rest := s.queue[:0]
	for _, t := range s.queue {
		if s.fits(t.limits) {
			for _, l := range t.limits {
				s.used[l.key]++
			}
			t.granted = true
			close(t.ready)
			continue
		}
		rest = append(rest, t)
	}
	s.queue = rest
}

func (t *slotTicket) grantedNow() bool {
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	return t.granted
}

// wait blocks until the slot is granted or ctx ends.
func (t *slotTicket) wait(ctx context.Context) error {
	select {
	case <-t.ready:
		return nil
	case <-ctx.Done():
	}
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	if t.granted {
		t.releaseLocked()
	} else {
		for i, q := range t.s.queue {
			if q == t {
				t.s.queue = append(t.s.queue[:i], t.s.queue[i+1:]...)
				break
			}
		}
	}
	return ctx.Err()
}

func (t *slotTicket) release() {
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	t.releaseLocked()
}

func (t *slotTicket) releaseLocked() {
	if !t.granted || t.released {
		return
	}
	t.released = true
	for _, l := range t.limits {
		t.s.used[l.key]--
	}
	t.s.dispatch()
}

// agentLimits are the limits an agent's sessions count against: each
// limits.agents that applies (your settings' or a default, and each folder
// config's), and the agent's own max_running.
func agentLimits(settings configc.Settings, def *configc.Agent) []slotLimit {
	var out []slotLimit
	everywhere := false
	for _, l := range settings.AgentLimits {
		everywhere = everywhere || l.Scope == base.Everywhere
		out = append(out, slotLimit{key: "scope:" + string(l.Scope), max: l.Max})
	}
	if !everywhere {
		out = append(out, slotLimit{key: "scope:" + string(base.Everywhere), max: configc.DefaultAgentLimit})
	}
	if def != nil && def.MaxRunning > 0 {
		out = append(out, slotLimit{key: "agent:" + def.Name, max: def.MaxRunning})
	}
	return out
}

const waitingForSlot = "waiting for an agent slot"

// withSlot runs an agent session once it has a slot (resumed sessions go
// first), recording the step as queued while it waits. The wait doesn't
// count against the attempt's timeout, and cancelling the run ends it.
func (r *runState) withSlot(ctx context.Context, def *configc.Agent, step store.StepID, attempt int, resumed bool, run func() doResult) (doResult, error) {
	t := r.c.slots.take(agentLimits(r.snap.Settings, def), resumed)
	defer t.release()
	if !t.grantedNow() {
		cx, cancel := context.WithCancelCause(ctx)
		defer cancel(nil)
		r.c.setWorking(string(r.run), 0, cancel) // no step: waiting can't be skipped
		if err := r.c.o.Store.Tx(ctx, func(q store.Querier) error {
			return r.c.o.Store.QueueStep(ctx, q, r.run, step, attempt, waitingForSlot, time.Now())
		}); err != nil {
			r.c.setWorking(string(r.run), 0, nil)
			return doResult{}, err
		}
		err := t.wait(cx)
		r.c.setWorking(string(r.run), 0, nil)
		if err != nil {
			return failure(err, false), nil
		}
		if err := r.c.o.Store.Tx(ctx, func(q store.Querier) error {
			return r.c.o.Store.UnqueueStep(ctx, q, r.run, step, attempt, time.Now())
		}); err != nil {
			return doResult{}, err
		}
	}
	return run(), nil
}
