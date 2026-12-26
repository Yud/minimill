package core_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
)

const (
	quickWorkflow = "name: quick\nworkspace: { source: new_branch }\nsteps:\n  - { id: s, shell: 'echo hi > f.txt' }\n"
	askWorkflow   = "name: ask\nworkspace: { source: new_branch }\nsteps:\n  - id: q\n    ask_human: { message: \"ok?\", choices: [yes] }\n"
)

// endedAgo makes a run look as if it ended days ago.
func (e *env) endedAgo(run string, days int) {
	e.t.Helper()
	at := time.Now().AddDate(0, 0, -days).UTC().Format("2006-01-02T15:04:05.000000000Z")
	if _, err := e.st.DB().Exec(`UPDATE runs SET created_at = ?, started_at = ?, ended_at = ? WHERE id = ?`, at, at, at, run); err != nil {
		e.t.Fatal(err)
	}
}

// rowsOf counts the rows of every table that name the run, DBOS's too.
func (e *env) rowsOf(run string) int {
	e.t.Helper()
	db := e.st.DB()
	tables, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		e.t.Fatal(err)
	}
	var names []string
	for tables.Next() {
		var n string
		if err := tables.Scan(&n); err != nil {
			e.t.Fatal(err)
		}
		names = append(names, n)
	}
	tables.Close()
	total := 0
	for _, table := range names {
		cols, err := db.Query(fmt.Sprintf(`SELECT name FROM pragma_table_info('%s')`, table))
		if err != nil {
			e.t.Fatal(err)
		}
		var named []string
		for cols.Next() {
			var c string
			if err := cols.Scan(&c); err != nil {
				e.t.Fatal(err)
			}
			if slices.Contains([]string{"run_id", "workflow_uuid", "destination_uuid", "owner_run"}, c) || (table == "runs" && c == "id") {
				named = append(named, c)
			}
		}
		cols.Close()
		for _, c := range named {
			var n int
			if err := db.QueryRow(fmt.Sprintf(`SELECT count(*) FROM "%s" WHERE "%s" = ?`, table, c), run).Scan(&n); err != nil {
				e.t.Fatal(err)
			}
			total += n
		}
	}
	return total
}

// finished starts a run that ends at once, and leaves a session folder.
func (e *env) finished(workflow string) string {
	e.t.Helper()
	run := e.startRun(workflow, nil)
	e.wait(run, store.RunSucceeded)
	dir := filepath.Join(e.home, ".minimill", "sessions", run)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "brief.md"), []byte("x"), 0o644); err != nil {
		e.t.Fatal(err)
	}
	return run
}

func (e *env) gone(run string) bool {
	e.t.Helper()
	_, err := e.st.ReadModel().Run(context.Background(), store.RunID(run))
	return errors.Is(err, store.ErrNotFound)
}

func (e *env) released(run string) bool {
	e.ws.mu.Lock()
	defer e.ws.mu.Unlock()
	return slices.Contains(e.ws.released, filepath.Join(e.ws.root, run))
}

func (e *env) keepRunData(v any) {
	e.t.Helper()
	ps, err := e.reg.ProjectSettings("app")
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.reg.SaveProjectSettings("app", map[string]any{"keep_run_data": v}, ps.Hash); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) cleanup() { e.core.CleanUp(context.Background()) }

func TestCleanUpOldRuns(t *testing.T) {
	t.Parallel()
	e := newEnv(t, workflows(map[string]string{
		"work/app/.minimill/workflows/quick/workflow.yaml": quickWorkflow,
		"work/app/.minimill/workflows/ask/workflow.yaml":   askWorkflow,
	}))

	old, recent := e.finished("quick"), e.finished("quick")
	e.endedAgo(old, 29)
	e.endedAgo(recent, 27)
	// Still waiting for you, however old.
	waiting := e.startRun("ask", nil)
	e.openItem(waiting)
	e.wait(waiting, store.RunWaiting)
	e.endedAgo(waiting, 100)
	if _, err := e.st.DB().Exec(`UPDATE runs SET ended_at = NULL WHERE id = ?`, waiting); err != nil {
		t.Fatal(err)
	}
	// What points at the old run from outside.
	if _, err := e.st.DB().Exec(`INSERT INTO trigger_decisions (trigger_id, scope, event_id, outcome, reason, run_id, decided_at) VALUES ('trg_x', 's', 'ev1', 'started', '', ?, '2020-01-01T00:00:00Z')`, old); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB().Exec(`INSERT INTO work_items (key, source, links, status, created_at, owner_run) VALUES ('k:1', 'manual', '[]', 'closed', '2020-01-01T00:00:00Z', ?)`, old); err != nil {
		t.Fatal(err)
	}
	if e.rowsOf(old) == 0 {
		t.Fatal("the run left nothing to delete")
	}
	artifacts := filepath.Join(e.home, ".minimill", "runs", old)
	if _, err := os.Stat(artifacts); err != nil {
		t.Fatalf("the run left no files: %v", err)
	}

	e.cleanup()

	if !e.gone(old) || e.rowsOf(old) != 0 {
		t.Errorf("the old run is still there: %d rows", e.rowsOf(old))
	}
	for _, p := range []string{artifacts, filepath.Join(e.home, ".minimill", "sessions", old)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s is still there", p)
		}
	}
	if !e.released(old) {
		t.Error("the old run's workspace wasn't released")
	}
	var run sql.NullString
	if err := e.st.DB().QueryRow(`SELECT run_id FROM trigger_decisions WHERE event_id = 'ev1'`).Scan(&run); err != nil || run.Valid {
		t.Errorf("the trigger decision: %v, run %v", err, run)
	}
	if owner := e.workItemOwner("k:1"); owner != "" {
		t.Errorf("the work item is still owned by %q", owner)
	}
	for name, id := range map[string]string{"recent": recent, "waiting": waiting} {
		if e.gone(id) || e.released(id) {
			t.Errorf("the %s run was deleted", name)
		}
	}

	// A custom number of days.
	e.keepRunData(3)
	e.endedAgo(recent, 2)
	short := e.finished("quick")
	e.endedAgo(short, 4)
	e.cleanup()
	if !e.gone(short) || e.rowsOf(short) != 0 {
		t.Error("a run older than the custom days is still there")
	}
	if e.gone(recent) {
		t.Error("a run younger than the custom days was deleted")
	}

	// Keep forever.
	e.keepRunData("forever")
	forever := e.finished("quick")
	e.endedAgo(forever, 5000)
	e.endedAgo(recent, 5000)
	e.cleanup()
	if e.gone(forever) || e.gone(recent) || e.released(forever) {
		t.Error("run data was deleted though the project keeps it forever")
	}
	if e.gone(waiting) {
		t.Error("the waiting run was deleted")
	}
}

func (e *env) workItemOwner(key string) string {
	var owner string
	if err := e.st.DB().QueryRow(`SELECT owner_run FROM work_items WHERE key = ?`, key).Scan(&owner); err != nil {
		e.t.Fatal(err)
	}
	return owner
}

func TestCleanUpAsksAboutUnpushedWork(t *testing.T) {
	t.Parallel()
	e := newEnv(t, workflows(map[string]string{"work/app/.minimill/workflows/quick/workflow.yaml": quickWorkflow}))
	ctx := context.Background()
	kept, deleted := e.finished("quick"), e.finished("quick")
	for _, r := range []string{kept, deleted} {
		e.endedAgo(r, 30)
		e.ws.mu.Lock()
		if e.ws.unpushed == nil {
			e.ws.unpushed = map[string]string{}
		}
		e.ws.unpushed[filepath.Join(e.ws.root, r)] = "uncommitted changes"
		e.ws.mu.Unlock()
	}

	e.cleanup()
	e.cleanup() // asking twice would be a nuisance
	for _, r := range []string{kept, deleted} {
		if e.gone(r) || e.released(r) {
			t.Fatalf("run %s with unpushed work was deleted", r)
		}
	}
	var items []store.InboxItem
	all, _ := e.st.ReadModel().Inbox(ctx, store.InboxFilter{})
	for _, it := range all {
		if it.Kind == store.InboxCleanup {
			items = append(items, it)
		}
	}
	if len(items) != 2 || items[0].Status != store.InboxOpen {
		t.Fatalf("cleanup items: %+v", items)
	}
	for _, it := range items {
		if string(it.Body) == "" || !strings.Contains(string(it.Body), `"choices":["delete","keep"]`) {
			t.Errorf("body: %s", it.Body)
		}
	}
	item := func(run string) int64 {
		for _, it := range items {
			if string(it.Run) == run {
				return int64(it.ID)
			}
		}
		t.Fatalf("no item for %s", run)
		return 0
	}

	if err := e.core.Answer(ctx, item(kept), corec.Answer{Choice: "abort"}); !errors.Is(err, corec.ErrInvalid) {
		t.Errorf("an answer that isn't a choice: %v", err)
	}
	if err := e.core.Answer(ctx, item(kept), corec.Answer{Choice: "keep"}); err != nil {
		t.Fatal(err)
	}
	if err := e.core.Answer(ctx, item(kept), corec.Answer{Choice: "delete"}); err == nil {
		t.Error("answered twice")
	}
	e.cleanup()
	if e.gone(kept) {
		t.Error("a run you chose to keep was deleted")
	}
	left, _ := e.st.ReadModel().Inbox(ctx, store.InboxFilter{Run: store.RunID(kept)})
	for _, it := range left {
		if it.Kind == store.InboxCleanup && it.Status != store.InboxAnswered {
			t.Errorf("a kept run was asked again: %+v", it)
		}
	}

	if err := e.core.Answer(ctx, item(deleted), corec.Answer{Choice: "delete"}); err != nil {
		t.Fatal(err)
	}
	if !e.gone(deleted) || e.rowsOf(deleted) != 0 || !e.released(deleted) {
		t.Errorf("the run you chose to delete is still there: %d rows", e.rowsOf(deleted))
	}
}

func TestCleanUpFailureIsRetried(t *testing.T) {
	t.Parallel()
	e := newEnv(t, workflows(map[string]string{"work/app/.minimill/workflows/quick/workflow.yaml": quickWorkflow}))
	bad, good := e.finished("quick"), e.finished("quick")
	e.endedAgo(bad, 40)
	e.endedAgo(good, 40)
	e.ws.mu.Lock()
	e.ws.releaseErr = map[string]error{filepath.Join(e.ws.root, bad): errors.New("disk on fire")}
	e.ws.mu.Unlock()

	e.cleanup()
	if e.gone(bad) {
		t.Error("a run whose deletion failed lost its rows")
	}
	if !e.gone(good) || e.rowsOf(good) != 0 {
		t.Error("one failure stopped the others")
	}

	e.ws.mu.Lock()
	e.ws.releaseErr = nil
	e.ws.mu.Unlock()
	e.cleanup()
	if !e.gone(bad) || e.rowsOf(bad) != 0 {
		t.Error("the run wasn't deleted at the next cleanup")
	}
}

func TestCleanUpPackageCache(t *testing.T) {
	t.Parallel()
	e := newEnv(t, workflows(map[string]string{"work/app/.minimill/workflows/quick/workflow.yaml": quickWorkflow}))
	cache := filepath.Join(e.home, ".minimill", "cache", e.projectID("app"))
	strict := func(run string) {
		if _, err := e.st.DB().Exec(`UPDATE run_definitions SET definition = json_set(definition, '$.settings.strict', json('true')) WHERE run_id = ?`, run); err != nil {
			t.Fatal(err)
		}
	}
	// A recent strict run keeps the cache. (Made after Core started: its
	// cleanup at launch deletes a cache no strict run needs.)
	recent := e.finished("quick")
	strict(recent)
	e.endedAgo(recent, 10)
	if err := os.MkdirAll(filepath.Join(cache, "npm"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.cleanup()
	if _, err := os.Stat(cache); err != nil {
		t.Fatalf("the cache was deleted though a strict run ended 10 days ago: %v", err)
	}
	// A recent run that isn't strict doesn't.
	e.endedAgo(recent, 400)
	plain := e.finished("quick")
	e.endedAgo(plain, 1)
	e.cleanup()
	if _, err := os.Stat(cache); !os.IsNotExist(err) {
		t.Errorf("the cache stayed though no strict run is recent: %v", err)
	}
	if e.gone(plain) {
		t.Error("a recent run was deleted")
	}
}
