package api

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/Yud/minimill/internal/contracts/store"
)

type workItemJSON struct {
	Key   string   `json:"key"`
	Links []string `json:"links,omitempty"`
	// Branch is its PR's branch; empty until a run opens a PR.
	Branch string `json:"branch,omitempty"`
	// OwnerRun is the run whose end closes it; empty for one no run owns
	// (a PR a person opened), which stays open until you close it.
	OwnerRun  string     `json:"owner_run,omitempty"`
	Status    string     `json:"status"`
	CreatedAt *time.Time `json:"created_at,omitempty"`
	// Resources are those its runs created.
	Resources []resourceJSON `json:"resources,omitempty"`
}

// workItems lists a project's open work items, for the start form's pick
// of the PR a workflow continues.
func (s *Server) workItems(w http.ResponseWriter, r *http.Request) {
	items, err := s.o.Read.WorkItems(r.Context(), store.WorkItemFilter{Project: s.projectID(r.PathValue("project")), Status: store.WorkItemOpen})
	if err != nil {
		s.fail(w, err)
		return
	}
	keys := mapAll(items, func(i store.WorkItem) string { return i.Key })
	created, err := s.o.Read.Resources(r.Context(), store.ResourceFilter{WorkItems: keys})
	if err != nil {
		s.fail(w, err)
		return
	}
	byItem := map[string][]resourceJSON{}
	for _, c := range created {
		x := toResource(c)
		x.Run = string(c.Run)
		byItem[c.WorkItem] = append(byItem[c.WorkItem], x)
	}
	writeJSON(w, http.StatusOK, mapAll(items, func(i store.WorkItem) workItemJSON {
		return workItemJSON{Key: i.Key, Links: i.Links, Branch: i.Branch, OwnerRun: string(i.OwnerRun), Status: i.Status, CreatedAt: when(i.CreatedAt), Resources: byItem[i.Key]}
	}))
}

// addResources sets each run's resources created.
func (s *Server) addResources(ctx context.Context, runs []runJSON) error {
	if len(runs) == 0 {
		return nil
	}
	ids := mapAll(runs, func(r runJSON) store.RunID { return store.RunID(r.ID) })
	byRun := map[string][]resourceJSON{}
	// In batches, to stay under SQLite's limit on a query's parameters.
	for batch := range slices.Chunk(ids, 500) {
		created, err := s.o.Read.Resources(ctx, store.ResourceFilter{Runs: batch})
		if err != nil {
			return err
		}
		for _, c := range created {
			byRun[string(c.Run)] = append(byRun[string(c.Run)], toResource(c))
		}
	}
	for i := range runs {
		runs[i].Resources = byRun[runs[i].ID]
	}
	return nil
}

// closeWorkItem closes an open work item by hand: one no run owns
func (s *Server) closeWorkItem(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key string `json:"key"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Key == "" {
		writeError(w, http.StatusBadRequest, "key is required: the work item to close")
		return
	}
	s.done(w, s.o.Core.CloseWorkItem(r.Context(), req.Key))
}
