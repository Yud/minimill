-- Files a run created: screenshots,
-- recordings, reports a step handed to its run. One row per file. The
-- bytes are in the run's artifacts, under
-- <run>/steps/<step>/<attempt>/files/<name>. step is the run_steps row
-- that made it; type is its MIME type.
CREATE TABLE run_files (
  id          INTEGER PRIMARY KEY,
  run_id      TEXT    NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  step        INTEGER NOT NULL,
  attempt     INTEGER NOT NULL,
  name        TEXT    NOT NULL,
  title       TEXT    NOT NULL,
  type        TEXT    NOT NULL,
  size        INTEGER NOT NULL,
  created_at  TEXT    NOT NULL
);
CREATE INDEX run_files_by_run ON run_files (run_id, id);
