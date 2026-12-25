package store

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	contract "github.com/Yud/minimill/internal/contracts/store"
)

// TestFiles checks that a file's bytes go in
// its attempt's files folder, its row in run_files, and both go with
// the run.
func TestFiles(t *testing.T) {
	ctx := context.Background()
	s, c := openTest(t), newClock()
	createRun(t, s, c, "r1")
	createRun(t, s, c, "r2")
	var step contract.StepID
	var ids []int64
	tx(t, s, func(q contract.Querier) error {
		_ = s.StartRun(ctx, q, "r1", c.next())
		var err error
		if step, err = s.StartStep(ctx, q, "r1", contract.StepRef{Workflow: "w", StepID: "shots", Kind: "shell"}, 1, c.next()); err != nil {
			return err
		}
		for _, f := range []contract.File{
			{Run: "r1", Step: step, Attempt: 1, Name: "a.png", Title: "Home", Type: "image/png", Size: 3},
			{Run: "r1", Step: step, Attempt: 2, Name: "a.png", Title: "Home, again", Type: "image/png", Size: 4},
			{Run: "r2", Step: step, Attempt: 1, Name: "b.csv", Title: "Other", Type: "text/csv", Size: 1},
		} {
			id, err := s.RecordFile(ctx, q, f, c.next())
			if err != nil {
				return err
			}
			ids = append(ids, id)
		}
		if _, err := s.RecordFile(ctx, q, contract.File{Run: "r1", Step: step, Attempt: 1, Name: "x"}, c.next()); err == nil {
			t.Error("a file without a title was recorded")
		}
		return nil
	})
	got, err := s.ReadModel().Files(ctx, []contract.RunID{"r1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != ids[0] || got[0].Title != "Home" || got[0].Step != step || got[0].Attempt != 1 ||
		got[1].Attempt != 2 || got[1].Size != 4 || got[1].Type != "image/png" || got[1].CreatedAt.IsZero() {
		t.Fatalf("files = %+v", got)
	}
	if none, err := s.ReadModel().Files(ctx, nil); err != nil || len(none) != 0 {
		t.Fatalf("no runs = %+v, %v", none, err)
	}

	a := s.Artifacts()
	w, err := a.CreateFile("r1", step, 1, "a.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("png"))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	p, _ := a.Path("r1", step, 1, "a.png")
	if _, err := os.Stat(filepath.Join(filepath.Dir(p), "files", "a.png")); err != nil {
		t.Fatalf("not in the files folder: %v", err)
	}
	r, err := a.OpenFile("r1", step, 1, "a.png")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r)
	r.Close()
	if string(b) != "png" {
		t.Fatalf("read %q", b)
	}
	if _, err := a.CreateFile("r1", step, 1, "../x"); err == nil {
		t.Fatal("a name with a path was accepted")
	}
}
