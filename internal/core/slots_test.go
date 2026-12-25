package core

import (
	"context"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/contracts/base"
	configc "github.com/Yud/minimill/internal/contracts/config"
)

func TestSlots(t *testing.T) {
	t.Parallel()
	s := newSlots()
	global := []slotLimit{{key: "g", max: 2}}
	a := s.take(global, false)
	b := s.take(global, false)
	if !a.grantedNow() || !b.grantedNow() {
		t.Fatal("two slots under a limit of 2")
	}
	c := s.take(global, false)
	resumed := s.take(global, true)
	if c.grantedNow() || resumed.grantedNow() {
		t.Fatal("a third must wait")
	}
	// A resumed session goes first, though it asked later.
	a.release()
	if !resumed.grantedNow() || c.grantedNow() {
		t.Error("the resumed session gets the freed slot")
	}
	// Releasing twice frees one slot.
	a.release()
	if c.grantedNow() {
		t.Error("a double release freed a second slot")
	}
	b.release()
	if err := c.wait(context.Background()); err != nil || !c.grantedNow() {
		t.Errorf("c: %v", err)
	}

	// One that waits for its own agent's limit doesn't hold up others.
	s2 := newSlots()
	busy := s2.take([]slotLimit{{key: "g", max: 3}, {key: "agent:x", max: 1}}, false)
	blocked := s2.take([]slotLimit{{key: "g", max: 3}, {key: "agent:x", max: 1}}, false)
	other := s2.take([]slotLimit{{key: "g", max: 3}}, false)
	if !busy.grantedNow() || blocked.grantedNow() || !other.grantedNow() {
		t.Errorf("busy %v, blocked %v, other %v", busy.grantedNow(), blocked.grantedNow(), other.grantedNow())
	}

	// Giving up while waiting leaves the queue.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := blocked.wait(ctx); err == nil {
		t.Error("the wait should end with its context")
	}
	busy.release()
	if blocked.grantedNow() {
		t.Error("a ticket that gave up was granted")
	}
}

func TestAgentLimits(t *testing.T) {
	t.Parallel()
	keys := func(ls []slotLimit) map[string]int {
		m := map[string]int{}
		for _, l := range ls {
			m[l.key] = l.max
		}
		return m
	}
	// No settings: the default, everywhere.
	if got := keys(agentLimits(configc.Settings{}, &configc.Agent{Name: "dev"})); len(got) != 1 || got["scope:/"] != configc.DefaultAgentLimit {
		t.Errorf("default: %v", got)
	}
	s := configc.Settings{AgentLimits: []configc.AgentLimit{{Scope: base.Everywhere, Max: 4}, {Scope: "/work/a", Max: 1}}}
	got := keys(agentLimits(s, &configc.Agent{Name: "dev", MaxRunning: 2}))
	if len(got) != 3 || got["scope:/"] != 4 || got["scope:/work/a"] != 1 || got["agent:dev"] != 2 {
		t.Errorf("limits: %v", got)
	}
}
