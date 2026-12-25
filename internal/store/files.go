package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	contract "github.com/Yud/minimill/internal/contracts/store"
)

// Files a run created.

const evFileRecorded = "file.recorded"

// RecordFile records a file a step created. Its bytes are in the
// artifacts already.
func (s *Store) RecordFile(ctx context.Context, q contract.Querier, f contract.File, at time.Time) (int64, error) {
	if f.Name == "" || f.Title == "" || f.Step <= 0 || f.Attempt <= 0 {
		return 0, errors.New("store: RecordFile needs a step, an attempt, a name and a title")
	}
	if err := live(ctx, q, f.Run); err != nil {
		return 0, err
	}
	if _, err := q.Exec(ctx, `INSERT INTO run_files (run_id, step, attempt, name, title, type, size, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		string(f.Run), int64(f.Step), f.Attempt, f.Name, f.Title, f.Type, f.Size, ts(at)); err != nil {
		return 0, err
	}
	var id int64
	if err := q.QueryRow(ctx, `SELECT last_insert_rowid()`).Scan(&id); err != nil {
		return 0, err
	}
	return id, appendEvent(ctx, q, f.Run, evFileRecorded, f.Step, f.Attempt,
		map[string]any{"id": id, "name": f.Name, "title": f.Title, "type": f.Type, "size": f.Size}, at)
}

func (m *readModel) Files(ctx context.Context, runs []contract.RunID) ([]contract.File, error) {
	if len(runs) == 0 {
		return nil, nil
	}
	args := make([]any, len(runs))
	for i, r := range runs {
		args[i] = string(r)
	}
	return queryAll(ctx, m.db, `SELECT id, run_id, step, attempt, name, title, type, size, created_at
		FROM run_files WHERE run_id IN (`+placeholders(len(runs))+`) ORDER BY id`, args,
		func(row interface{ Scan(...any) error }) (contract.File, error) {
			var f contract.File
			var run string
			var step int64
			var created sql.NullString
			err := row.Scan(&f.ID, &run, &step, &f.Attempt, &f.Name, &f.Title, &f.Type, &f.Size, &created)
			f.Run, f.Step, f.CreatedAt = contract.RunID(run), contract.StepID(step), parseTS(created)
			return f, err
		})
}
