package store

import (
	"context"
	"fmt"

	contract "github.com/Yud/minimill/internal/contracts/store"
)

// ProjectsByID rewrites the runs and work items that name a project by
// its name to name it by its id, for each name → id given. Before
// projects could be renamed, the database named them by name;
// a run of a project that's gone keeps
// its name. Doing it again changes nothing. It returns how many rows
// changed.
func (s *Store) ProjectsByID(ctx context.Context, ids map[string]string) (int64, error) {
	var changed int64
	err := s.Tx(ctx, func(q contract.Querier) error {
		for name, id := range ids {
			if name == id {
				continue
			}
			for _, table := range []string{"runs", "work_items"} {
				n, err := q.Exec(ctx, `UPDATE `+table+` SET project = ? WHERE project = ?`, id, name)
				if err != nil {
					return fmt.Errorf("store: project %s in %s: %w", name, table, err)
				}
				changed += n
			}
			if _, err := q.Exec(ctx, `INSERT INTO workflow_run_counts (project, workflow, runs)
				SELECT ?, workflow, runs FROM workflow_run_counts WHERE project = ?
				ON CONFLICT (project, workflow) DO UPDATE SET runs = workflow_run_counts.runs + excluded.runs`, id, name); err != nil {
				return err
			}
			if _, err := q.Exec(ctx, `DELETE FROM workflow_run_counts WHERE project = ?`, name); err != nil {
				return err
			}
		}
		return nil
	})
	return changed, err
}
