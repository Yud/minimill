-- Resources a run created: the PR an action opened,
-- or what a step's creates: names. One row per run and ref, or per run and
-- url when the resource has no ref; a later record of the same resource
-- replaces its title and url. step is the run_steps row that made it.
CREATE TABLE run_resources (
  id          INTEGER PRIMARY KEY,
  run_id      TEXT    NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  step        INTEGER NOT NULL,
  ref         TEXT    NOT NULL DEFAULT '',
  title       TEXT    NOT NULL,
  url         TEXT    NOT NULL,
  created_at  TEXT    NOT NULL
);
CREATE INDEX run_resources_by_run ON run_resources (run_id, id);
