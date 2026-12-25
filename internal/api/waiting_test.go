package api

import (
	"testing"
	"time"

	"github.com/Yud/minimill/internal/contracts/store"
)

func TestBlockerIsTheRunHoldingTheWorkItem(t *testing.T) {
	t0 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	run := func(id, status string, min int) store.Run {
		return store.Run{ID: store.RunID(id), Workflow: "wf-" + id, Status: status, WorkItem: "T-1", CreatedAt: t0.Add(time.Duration(min) * time.Minute)}
	}
	me := toRun(run("me", store.RunQueued, 10))

	cases := []struct {
		name   string
		others []store.Run // newest first, as the read model lists them
		want   string
	}{
		{"nothing ahead", []store.Run{run("me", store.RunQueued, 10), run("old", store.RunSucceeded, 1)}, ""},
		{"a running run", []store.Run{run("me", store.RunQueued, 10), run("a", store.RunRunning, 5)}, "a"},
		{"a run waiting for you", []store.Run{run("me", store.RunQueued, 10), run("a", store.RunWaiting, 5)}, "a"},
		{"the earliest queued before it", []store.Run{run("later", store.RunQueued, 12), run("me", store.RunQueued, 10), run("b", store.RunQueued, 8), run("a", store.RunQueued, 6)}, "a"},
		{"running beats queued", []store.Run{run("me", store.RunQueued, 10), run("b", store.RunQueued, 8), run("a", store.RunRunning, 6)}, "a"},
		{"only later ones queued", []store.Run{run("later", store.RunQueued, 12), run("me", store.RunQueued, 10)}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := blocker(me, c.others)
			switch {
			case c.want == "" && got != nil:
				t.Fatalf("waits for %s, want nothing", got.Run)
			case c.want != "" && (got == nil || got.Run != c.want):
				t.Fatalf("waits for %+v, want %s", got, c.want)
			case got != nil && got.Workflow != "wf-"+c.want:
				t.Fatalf("workflow %s, want wf-%s", got.Workflow, c.want)
			}
		})
	}
}
