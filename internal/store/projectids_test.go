package store

import (
	"context"
	"testing"
	"time"

	contract "github.com/Yud/minimill/internal/contracts/store"
)

func TestProjectsByID(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	if err := s.Tx(ctx, func(q contract.Querier) error {
		for id, project := range map[string]string{"r1": "billing", "r2": "gone", "r3": "prj_bbbbbbbbbbbbbbbb"} {
			if err := s.CreateRun(ctx, q, contract.NewRun{ID: contract.RunID(id), Project: project, Workflow: "w", WorkflowID: "wf_w", At: at}); err != nil {
				return err
			}
		}
		_, err := s.EnsureWorkItem(ctx, q, contract.WorkItem{Key: "k1", Project: "billing", CreatedAt: at}, true)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	ids := map[string]string{"billing": "prj_aaaaaaaaaaaaaaaa", "api": "prj_bbbbbbbbbbbbbbbb"}
	n, err := s.ProjectsByID(ctx, ids)
	if err != nil || n != 2 {
		t.Fatalf("changed %d, %v; want the run and the work item", n, err)
	}
	if n, err := s.ProjectsByID(ctx, ids); err != nil || n != 0 {
		t.Fatalf("again: changed %d, %v", n, err)
	}
	want := map[string]string{"r1": "prj_aaaaaaaaaaaaaaaa", "r2": "gone", "r3": "prj_bbbbbbbbbbbbbbbb"}
	for id, project := range want {
		r, err := s.ReadModel().Run(ctx, contract.RunID(id))
		if err != nil || r.Project != project {
			t.Errorf("run %s: project %q, %v; want %q", id, r.Project, err, project)
		}
	}
	if w, err := s.ReadModel().WorkItem(ctx, "k1"); err != nil || w.Project != "prj_aaaaaaaaaaaaaaaa" {
		t.Errorf("work item: %+v, %v", w, err)
	}
	counts, err := s.ReadModel().WorkflowRunCounts(ctx, "prj_aaaaaaaaaaaaaaaa")
	if err != nil || counts["wf_w"] != 1 {
		t.Errorf("run counts: %v, %v", counts, err)
	}
}
