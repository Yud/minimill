-- Workspace commits: the commit a step
-- started from, which retry-from resets to, and the commit each attempt
-- ended at, which gives per-step and per-attempt diffs.
ALTER TABLE run_steps ADD COLUMN head TEXT;
ALTER TABLE step_attempts ADD COLUMN head TEXT;
