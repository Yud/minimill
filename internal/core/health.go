package core

// Workflow notices. At startup Core checks that each workflow loads and
// remembers the result, by workflow id, with the hash of the workflow's
// files. If the files are the same as last time and the workflow no longer
// loads, Minimill changed: an update. That opens a notice, one per
// workflow, which closes when the workflow loads again. A workflow that was
// already broken, or whose files you edited, gets none.

import (
	"context"
	"path/filepath"
	"slices"
	"time"

	configc "github.com/Yud/minimill/internal/contracts/config"
	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
)

// workflowState is how a workflow loads now.
type workflowState struct {
	name    string
	hash    string
	problem string // empty when it loads
}

// workflowsNow checks every workflow of a project, by workflow id. A
// workflow without an id is left out: Minimill hasn't saved it yet.
func (c *Core) workflowsNow(p configc.Project) (map[string]workflowState, error) {
	list, err := c.o.Registry.Workflows(p.Name)
	if err != nil {
		return nil, err
	}
	out := map[string]workflowState{}
	for _, w := range list {
		if w.ID == "" {
			continue
		}
		doc, err := c.o.Registry.Workflow(p.Name, w.Name)
		if err != nil {
			continue
		}
		out[w.ID] = workflowState{name: w.Name, hash: doc.Hash, problem: errorsText(doc.Problems)}
	}
	return out, nil
}

// errorsText is the errors, one per line. A file is named by its folder and
// name, such as ship/workflow.yaml: the notice says which project it's in.
func errorsText(ps configc.Problems) string {
	errs := slices.Clone(ps.Errors())
	if len(errs) == 0 {
		return ""
	}
	for i := range errs {
		if f := errs[i].File; f != "" {
			errs[i].File = filepath.Join(filepath.Base(filepath.Dir(f)), filepath.Base(f))
		}
	}
	return errs.Error()
}

// checkWorkflows is the check at startup. A failure to check one project
// is logged and leaves what was remembered for it.
func (c *Core) checkWorkflows(ctx context.Context) {
	rm := c.o.Store.ReadModel()
	before, err := rm.WorkflowHealth(ctx)
	if err != nil {
		c.o.Logger.Warn("reading workflow health", "err", err)
		return
	}
	prev := map[[2]string]store.WorkflowHealth{}
	for _, h := range before {
		prev[[2]string{h.Project, h.ID}] = h
	}
	now := time.Now()
	for _, p := range c.o.Registry.Projects() {
		if p.Broken != "" {
			continue
		}
		states, err := c.workflowsNow(p)
		if err != nil {
			c.o.Logger.Warn("checking workflows", "project", p.Name, "err", err)
			continue
		}
		var save []store.WorkflowHealth
		for id, s := range states {
			h := store.WorkflowHealth{Project: p.ID, ID: id, Name: s.name, Hash: s.hash, Loaded: s.problem == ""}
			old, had := prev[[2]string{p.ID, id}]
			switch {
			case h.Loaded:
				// Loads: a notice closes.
			case had && old.Notice != "":
				// Still broken: its notice stays, with what's wrong now.
				h.Notice, h.NoticeAt = s.problem, old.NoticeAt
			case had && old.Loaded && old.Hash == s.hash:
				// Its files are the same and it loaded before: Minimill changed.
				h.Notice, h.NoticeAt = s.problem, now
			}
			save = append(save, h)
		}
		// A workflow that's gone has nothing to be noticed about.
		for key, old := range prev {
			if key[0] != p.ID || old.Notice == "" {
				continue
			}
			if _, ok := states[key[1]]; !ok {
				old.Notice = ""
				save = append(save, old)
			}
		}
		if err := c.o.Store.Tx(ctx, func(q store.Querier) error {
			for _, h := range save {
				if err := c.o.Store.SaveWorkflowHealth(ctx, q, h, now); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			c.o.Logger.Warn("saving workflow health", "project", p.Name, "err", err)
		}
	}
}

// WorkflowNotices implements contracts/core.Core. It looks again at the
// workflows with a notice: one that loads now closes its notice, and one
// that's gone or renamed is followed by its id.
func (c *Core) WorkflowNotices(ctx context.Context) ([]corec.WorkflowNotice, error) {
	rm := c.o.Store.ReadModel()
	all, err := rm.WorkflowHealth(ctx)
	if err != nil {
		return nil, err
	}
	projects := map[string]configc.Project{}
	for _, p := range c.o.Registry.Projects() {
		projects[p.ID] = p
	}
	now := time.Now()
	var out []corec.WorkflowNotice
	for _, h := range all {
		if h.Notice == "" {
			continue
		}
		p, ok := projects[h.Project]
		if !ok || p.Broken != "" {
			continue
		}
		if states, err := c.workflowsNow(p); err == nil {
			s, there := states[h.ID]
			switch {
			case !there || s.problem == "":
				h.Notice = ""
				if there {
					h.Name, h.Hash, h.Loaded = s.name, s.hash, true
				}
			default:
				h.Name, h.Hash, h.Notice = s.name, s.hash, s.problem
			}
			err := c.o.Store.Tx(ctx, func(q store.Querier) error { return c.o.Store.SaveWorkflowHealth(ctx, q, h, now) })
			if err != nil {
				return nil, err
			}
		}
		if h.Notice != "" {
			out = append(out, corec.WorkflowNotice{Project: p.Name, ID: h.ID, Name: h.Name, Problem: h.Notice, CreatedAt: h.NoticeAt})
		}
	}
	return out, nil
}
