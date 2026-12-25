-- Core's needs: a retried step gets a fresh row while its
-- superseded one stays in the history, so the step key covers only rows
-- that aren't superseded.
DROP INDEX run_steps_key;
CREATE UNIQUE INDEX run_steps_key ON run_steps (run_id, coalesce(parent_id, 0), coalesce(round, 0), step_id)
  WHERE status <> 'superseded';
