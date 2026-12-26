package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	configc "github.com/Yud/minimill/internal/contracts/config"
	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
)

// defaultCleanupEvery is how often old run data is deleted, besides once
// when Core starts.
const defaultCleanupEvery = 24 * time.Hour

// Answers to a cleanup item in the inbox.
const (
	cleanupDelete = "delete"
	cleanupKeep   = "keep"
)

// keepPolicy is how long a project keeps its runs' data.
type keepPolicy struct {
	// ok is false when the project's settings can't be read: nothing of
	// its is deleted.
	ok      bool
	forever bool
	days    int
}

func (c *Core) keepPolicies() map[string]keepPolicy {
	out := map[string]keepPolicy{}
	for _, p := range c.o.Registry.Projects() {
		s, err := c.o.Registry.Settings(p.Path)
		if err != nil {
			c.o.Logger.Warn("cleanup: reading the project's settings; its run data is kept", "project", p.ID, "err", err)
			out[p.ID] = keepPolicy{}
			continue
		}
		out[p.ID] = keepPolicy{ok: true, forever: s.KeepRunForever, days: s.KeepRunDays}
	}
	return out
}

// CleanUp deletes the data of runs that ended longer ago than their
// project keeps it, and the package caches of projects with no strict run
// for as long. A run with unpushed work is kept, and you're asked in the
// inbox. A failure is logged and doesn't stop the rest; what failed is
// tried again at the next cleanup.
func (c *Core) CleanUp(ctx context.Context) {
	rm := c.o.Store.ReadModel()
	runs, err := rm.Runs(ctx, store.RunFilter{})
	if err != nil {
		c.o.Logger.Warn("cleanup: listing runs", "err", err)
		return
	}
	items, err := rm.Inbox(ctx, store.InboxFilter{})
	if err != nil {
		c.o.Logger.Warn("cleanup: reading the inbox", "err", err)
		return
	}
	// A run you were asked about, or chose to keep, isn't asked again.
	asked := map[store.RunID]bool{}
	for _, it := range items {
		if it.Kind == store.InboxCleanup && it.Status != store.InboxDismissed {
			asked[it.Run] = true
		}
	}
	policies := c.keepPolicies()
	now := time.Now()
	for _, r := range runs {
		if ctx.Err() != nil {
			return
		}
		if r.EndedAt.IsZero() || asked[r.ID] {
			continue
		}
		// A project that's gone keeps the default.
		pol, known := policies[r.Project]
		if !known {
			pol = keepPolicy{ok: true, days: configc.DefaultKeepRunDays}
		}
		if !pol.ok || pol.forever || r.EndedAt.After(now.AddDate(0, 0, -pol.days)) {
			continue
		}
		if err := c.deleteRun(ctx, r, false); err != nil {
			c.o.Logger.Warn("cleanup: deleting a run's data; it will be tried again", "run", r.ID, "err", err)
		}
	}
	c.cleanCaches(ctx, runs, policies, now)
}

// deleteRun deletes everything a run left behind: its workspace, its
// files and transcripts, its DBOS records and its rows. Unless force is
// set, a workspace with unpushed work stops it, and the inbox is asked.
// The run's rows go last, so a run that failed halfway is found again.
func (c *Core) deleteRun(ctx context.Context, r store.Run, force bool) error {
	if r.EndedAt.IsZero() {
		return fmt.Errorf("%w: run %s is %s: its data can't be deleted while it's active", corec.ErrInvalid, r.ID, r.Status)
	}
	rows, err := c.o.Store.ReadModel().Steps(ctx, r.ID)
	if err != nil {
		return err
	}
	ws, hasWS, err := workspaceOf(rows)
	if err != nil {
		return err
	}
	if hasWS && !force {
		lost, err := c.o.Workspaces.Unpushed(ctx, ws)
		if err != nil {
			return fmt.Errorf("checking the workspace for unpushed work: %w", err)
		}
		if lost != "" {
			return c.askCleanup(ctx, r, lost)
		}
	}
	if hasWS {
		if err := c.o.Workspaces.Release(ctx, ws); err != nil {
			return err
		}
	}
	if err := c.o.Store.Artifacts().RemoveRun(r.ID); err != nil {
		return fmt.Errorf("deleting the run's files: %w", err)
	}
	if c.o.Sessions != "" {
		if err := os.RemoveAll(filepath.Join(c.o.Sessions, string(r.ID))); err != nil {
			return fmt.Errorf("deleting the run's session files: %w", err)
		}
	}
	if err := dbos.DeleteWorkflow(c.dbos, string(r.ID)); err != nil {
		return fmt.Errorf("deleting the run's workflow records: %w", err)
	}
	return c.o.Store.Tx(ctx, func(q store.Querier) error { return c.o.Store.DeleteRun(ctx, q, r.ID) })
}

// askCleanup puts the question in the inbox: the run's old data holds
// work that isn't on the remote.
func (c *Core) askCleanup(ctx context.Context, r store.Run, lost string) error {
	body, err := json.Marshal(map[string]any{
		"message": fmt.Sprintf("The data of run %s is old enough to delete, but its workspace has %s. Deleting it loses that work.", r.ID, lost),
		"choices": []string{cleanupDelete, cleanupKeep},
	})
	if err != nil {
		return err
	}
	return c.o.Store.Tx(ctx, func(q store.Querier) error {
		_, err := c.o.Store.RequestCleanup(ctx, q, r.ID, store.InboxRequest{
			Kind: store.InboxCleanup, Title: "Delete a run's workspace with unpushed work?", Body: body,
		}, time.Now())
		return err
	})
}

// answerCleanup handles your answer to a cleanup item: delete the run's
// data, or keep it for good.
func (c *Core) answerCleanup(ctx context.Context, it store.InboxItem, a corec.Answer) error {
	if a.Choice != cleanupDelete && a.Choice != cleanupKeep {
		return fmt.Errorf("%w: %q isn't one of the choices: %s, %s", corec.ErrInvalid, a.Choice, cleanupDelete, cleanupKeep)
	}
	if it.Status != store.InboxOpen {
		return fmt.Errorf("inbox item %d: %w", it.ID, store.ErrAlreadyAnswered)
	}
	if a.Choice == cleanupDelete {
		// The item goes with the run's rows.
		r, err := c.o.Store.ReadModel().Run(ctx, it.Run)
		if err != nil {
			return err
		}
		return c.deleteRun(ctx, r, true)
	}
	answer, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return c.o.Store.Tx(ctx, func(q store.Querier) error {
		return c.o.Store.AnswerItem(ctx, q, it.ID, answer, time.Now())
	})
}

// cleanCaches deletes the package cache of each project that had no strict
// run since the period began. A cache folder is named after its project.
func (c *Core) cleanCaches(ctx context.Context, runs []store.Run, policies map[string]keepPolicy, now time.Time) {
	if c.o.CacheDir == "" {
		return
	}
	entries, err := os.ReadDir(c.o.CacheDir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			c.o.Logger.Warn("cleanup: reading the package caches", "err", err)
		}
		return
	}
	for _, e := range entries {
		if ctx.Err() != nil {
			return
		}
		project := e.Name()
		pol, known := policies[project]
		if !known {
			pol = keepPolicy{ok: true, days: configc.DefaultKeepRunDays}
		}
		if !e.IsDir() || !pol.ok || pol.forever {
			continue
		}
		since := now.AddDate(0, 0, -pol.days)
		if c.strictRunSince(ctx, runs, project, since) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(c.o.CacheDir, project)); err != nil {
			c.o.Logger.Warn("cleanup: deleting a package cache; it will be tried again", "project", project, "err", err)
		}
	}
}

// strictRunSince says whether the project has a strict run that's active
// or ended after since.
func (c *Core) strictRunSince(ctx context.Context, runs []store.Run, project string, since time.Time) bool {
	for _, r := range runs {
		if r.Project != project || (!r.EndedAt.IsZero() && !r.EndedAt.After(since)) {
			continue
		}
		def, err := c.o.Store.ReadModel().Definition(ctx, r.ID)
		if err != nil {
			// Can't tell: the cache stays.
			return true
		}
		var snap struct {
			Settings struct {
				Strict bool `json:"strict"`
			} `json:"settings"`
		}
		if err := json.Unmarshal(def.Definition, &snap); err != nil || snap.Settings.Strict {
			return true
		}
	}
	return false
}

// startCleanup cleans up once, then every CleanupEvery.
func (c *Core) startCleanup() {
	every := c.o.CleanupEvery
	if every <= 0 {
		every = defaultCleanupEvery
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.cleanStop, c.cleanDone = cancel, make(chan struct{})
	go func() {
		defer close(c.cleanDone)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			c.CleanUp(ctx)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

// stopCleanup stops the cleanup and waits for one in progress.
func (c *Core) stopCleanup() {
	if c.cleanStop == nil {
		return
	}
	c.cleanStop()
	<-c.cleanDone
	c.cleanStop = nil
}
