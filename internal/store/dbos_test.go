package store_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	_ "github.com/dbos-inc/dbos-transact-golang/dbos/driver/sqlite"

	contract "github.com/Yud/minimill/internal/contracts/store"
	"github.com/Yud/minimill/internal/store"
)

// dbosQuerier adapts a DBOS transaction to the Store's Querier. The engine
// will own the real one; this is the same few lines.
type dbosQuerier struct{ tx dbos.Tx }

func (a dbosQuerier) Exec(ctx context.Context, query string, args ...any) (int64, error) {
	r, err := a.tx.Exec(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

func (a dbosQuerier) Query(ctx context.Context, query string, args ...any) (contract.Rows, error) {
	return a.tx.Query(ctx, query, args...)
}

func (a dbosQuerier) QueryRow(ctx context.Context, query string, args ...any) contract.Row {
	return a.tx.QueryRow(ctx, query, args...)
}

// TestSharedFileWithDBOS checks the main assumption:
// DBOS and the Store share one file,
// a step writes Store events inside DBOS's RunAsTransaction, and a
// checkpointed transaction isn't executed again when the workflow is
// re-executed (here, by forking it after those steps).
func TestSharedFileWithDBOS(t *testing.T) {
	if testing.Short() {
		t.Skip("starts DBOS")
	}
	bg := context.Background()
	dir := t.TempDir()
	st, err := store.Open(bg, store.Options{Path: filepath.Join(dir, "minimill.db"), RunsDir: filepath.Join(dir, "runs")})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx, err := dbos.NewContext(bg, dbos.Config{
		AppName:            "minimill-test",
		SQLiteSystemDB:     st.DB(),
		ApplicationVersion: "test",
		Logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	ds, err := dbos.NewDataSource(ctx, st.DB())
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	executions := 0
	workflow := func(ctx dbos.Context, run string) (string, error) {
		id := contract.RunID(run)
		step, err := dbos.RunAsTransaction(ctx, ds, func(c context.Context, tx dbos.Tx) (int64, error) {
			executions++
			q := dbosQuerier{tx}
			if err := st.StartRun(c, q, id, now.Add(time.Second)); err != nil {
				return 0, err
			}
			s, err := st.StartStep(c, q, id, contract.StepRef{Workflow: "w", StepID: "a", Kind: "shell"}, 1, now.Add(2*time.Second))
			return int64(s), err
		}, dbos.WithStepName("start"))
		if err != nil {
			return "", err
		}
		if _, err := dbos.RunAsTransaction(ctx, ds, func(c context.Context, tx dbos.Tx) (bool, error) {
			executions++
			q := dbosQuerier{tx}
			if err := st.SucceedStep(c, q, id, contract.StepID(step), 1, json.RawMessage(`{"ok":true}`), nil, now.Add(3*time.Second)); err != nil {
				return false, err
			}
			return true, st.EndRun(c, q, id, contract.RunEnd{Status: contract.RunSucceeded}, now.Add(4*time.Second))
		}, dbos.WithStepName("finish")); err != nil {
			return "", err
		}
		return dbos.RunAsStep(ctx, func(context.Context) (string, error) { return "done", nil }, dbos.WithStepName("last"))
	}
	dbos.RegisterWorkflow(ctx, workflow)
	if err := dbos.Launch(ctx); err != nil {
		t.Fatal(err)
	}
	defer dbos.Shutdown(ctx, 5*time.Second)

	if err := st.Tx(bg, func(q contract.Querier) error {
		return st.CreateRun(bg, q, contract.NewRun{ID: "r1", Project: "p", Workflow: "w", At: now})
	}); err != nil {
		t.Fatal(err)
	}
	h, err := dbos.RunWorkflow(ctx, workflow, "r1", dbos.WithWorkflowID("r1"))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := h.GetResult(); err != nil || out != "done" {
		t.Fatalf("workflow: %q, %v", out, err)
	}
	events, _ := st.ReadModel().Events(bg, "r1")
	if len(events) != 5 || executions != 2 {
		t.Fatalf("after the run: %d events, %d transaction executions; want 5 and 2", len(events), executions)
	}

	// Re-execute the workflow from its last step: the two transactions are
	// replayed from DBOS's checkpoints, not executed again.
	fork, err := dbos.ForkWorkflow[string](ctx, dbos.ForkWorkflowInput{OriginalWorkflowID: "r1", ForkedWorkflowID: "r1-fork", StartStep: 2})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := fork.GetResult(); err != nil || out != "done" {
		t.Fatalf("fork: %q, %v", out, err)
	}
	events, _ = st.ReadModel().Events(bg, "r1")
	if len(events) != 5 || executions != 2 {
		t.Errorf("after re-execution: %d events, %d transaction executions; want still 5 and 2", len(events), executions)
	}
	run, _ := st.ReadModel().Run(bg, "r1")
	if run.Status != contract.RunSucceeded {
		t.Errorf("run status = %s", run.Status)
	}
}
