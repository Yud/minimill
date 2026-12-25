package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	contract "github.com/Yud/minimill/internal/contracts/store"
)

// Resources a run created.

const evResourceRecorded = "resource.recorded"

// RecordResource records a resource a run created, or updates the record
// of the same resource: by ref, or by URL when it has no ref.
func (s *Store) RecordResource(ctx context.Context, q contract.Querier, r contract.Resource, at time.Time) error {
	if r.Title == "" || r.URL == "" {
		return errors.New("store: RecordResource needs a title and a url")
	}
	if err := live(ctx, q, r.Run); err != nil {
		return err
	}
	match, key := `ref = ?`, r.Ref
	if r.Ref == "" {
		match, key = `ref = '' AND url = ?`, r.URL
	}
	n, err := q.Exec(ctx, `UPDATE run_resources SET step = ?, title = ?, url = ? WHERE run_id = ? AND `+match,
		int64(r.Step), r.Title, r.URL, string(r.Run), key)
	if err != nil {
		return err
	}
	if n == 0 {
		if _, err := q.Exec(ctx, `INSERT INTO run_resources (run_id, step, ref, title, url, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			string(r.Run), int64(r.Step), r.Ref, r.Title, r.URL, ts(at)); err != nil {
			return err
		}
	}
	return appendEvent(ctx, q, r.Run, evResourceRecorded, r.Step, 0, map[string]any{"ref": r.Ref, "title": r.Title, "url": r.URL}, at)
}

func (m *readModel) Resources(ctx context.Context, f contract.ResourceFilter) ([]contract.Resource, error) {
	var or []string
	var args []any
	if len(f.Runs) > 0 {
		or = append(or, `x.run_id IN (`+placeholders(len(f.Runs))+`)`)
		for _, r := range f.Runs {
			args = append(args, string(r))
		}
	}
	if len(f.WorkItems) > 0 {
		or = append(or, `r.work_item IN (`+placeholders(len(f.WorkItems))+`)`)
		for _, w := range f.WorkItems {
			args = append(args, w)
		}
	}
	if len(or) == 0 {
		return nil, nil
	}
	return queryAll(ctx, m.db, `SELECT x.run_id, x.step, x.ref, x.title, x.url, x.created_at, coalesce(r.work_item, '')
		FROM run_resources x JOIN runs r ON r.id = x.run_id
		WHERE `+strings.Join(or, " OR ")+` ORDER BY x.id`, args,
		func(row interface{ Scan(...any) error }) (contract.Resource, error) {
			var res contract.Resource
			var run string
			var step int64
			var created sql.NullString
			err := row.Scan(&run, &step, &res.Ref, &res.Title, &res.URL, &created, &res.WorkItem)
			res.Run, res.Step, res.CreatedAt = contract.RunID(run), contract.StepID(step), parseTS(created)
			return res, err
		})
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}
