-- Minimill Store schema, version 1.

CREATE TABLE runs (
  id           TEXT PRIMARY KEY,         -- also the DBOS workflow id
  project      TEXT NOT NULL,
  workflow     TEXT NOT NULL,
  status       TEXT NOT NULL,            -- queued | running | waiting | succeeded | failed | aborted
  outcome      TEXT,                     -- optional label (workflows.md, "Status and outcomes")
  failed_step  INTEGER,                  -- run_steps.id, when failed at a step
  error        TEXT,
  inputs       TEXT NOT NULL,            -- JSON
  created_at   TEXT NOT NULL,            -- RFC 3339, UTC
  started_at   TEXT,
  ended_at     TEXT
);

-- What the run was frozen with: the diagram's structure (workflows.md, "Accepting changes").
CREATE TABLE run_definitions (
  run_id      TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
  definition  TEXT NOT NULL,             -- JSON: the workflow, child workflows, pasted-in shared steps, resolved vars
  versions    TEXT NOT NULL              -- JSON: content hash of each workflow, shared step and agent used
);

-- Steps as a tree. Read model.
CREATE TABLE run_steps (
  id          INTEGER PRIMARY KEY,
  run_id      TEXT    NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  parent_id   INTEGER REFERENCES run_steps(id),   -- the `uses` or `branch` step that ran this one; NULL at the top
  round       INTEGER,                            -- the parent's `repeat` round; NULL if not repeated
  workflow    TEXT    NOT NULL,                   -- the workflow this step belongs to
  step_id     TEXT    NOT NULL,                   -- the step's id there; a step written in a branch case is `<branch id>.case<N>`
  kind        TEXT    NOT NULL,                   -- agent | shell | action | ask_human | branch | uses | end
  status      TEXT    NOT NULL,                   -- running | retrying | waiting | succeeded | failed | skipped
  attempts    INTEGER NOT NULL DEFAULT 0,
  next_try_at TEXT,
  output      TEXT,                               -- JSON
  error       TEXT,                               -- the last error, or why it was skipped
  started_at  TEXT,
  ended_at    TEXT
);
CREATE UNIQUE INDEX run_steps_key ON run_steps (run_id, coalesce(parent_id, 0), coalesce(round, 0), step_id);
CREATE INDEX run_steps_by_parent ON run_steps (parent_id, round);

-- One row per attempt. Read model.
CREATE TABLE step_attempts (
  step        INTEGER NOT NULL REFERENCES run_steps(id) ON DELETE CASCADE,
  attempt     INTEGER NOT NULL,
  status      TEXT    NOT NULL,          -- running | succeeded | failed | interrupted | skipped
  error       TEXT,
  usage       TEXT,                      -- JSON: tokens, cost, turns, where reported
  started_at  TEXT    NOT NULL,
  ended_at    TEXT,
  PRIMARY KEY (step, attempt)
);

-- The timeline: where the time went, as non-overlapping segments. Read model.
CREATE TABLE step_spans (
  id          INTEGER PRIMARY KEY,
  run_id      TEXT    NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  step        INTEGER REFERENCES run_steps(id) ON DELETE CASCADE,  -- NULL: the run's own queued time
  attempt     INTEGER,
  kind        TEXT    NOT NULL,          -- queued | running | waiting_for_you | retry_wait
  started_at  TEXT    NOT NULL,
  ended_at    TEXT                       -- NULL while open
);
CREATE INDEX step_spans_by_run ON step_spans (run_id, started_at);

-- The event log: append-only, never updated.
CREATE TABLE run_events (
  id        INTEGER PRIMARY KEY AUTOINCREMENT,   -- global order; the live stream resumes from it
  run_id    TEXT    NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  seq       INTEGER NOT NULL,                    -- order within the run
  at        TEXT    NOT NULL,
  type      TEXT    NOT NULL,
  step      INTEGER REFERENCES run_steps(id),    -- NULL for run-level events
  attempt   INTEGER,
  data      TEXT    NOT NULL DEFAULT '{}',       -- JSON: small values, and artifact names for big ones
  UNIQUE (run_id, seq)
);
CREATE INDEX run_events_by_step ON run_events (step, seq);

-- Questions, decisions, failures and interrupted steps waiting for you. Read model.
CREATE TABLE inbox_items (
  id          INTEGER PRIMARY KEY,
  run_id      TEXT    NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  step        INTEGER REFERENCES run_steps(id),
  attempt     INTEGER,
  kind        TEXT    NOT NULL,          -- question (an agent asked) | decision (an ask_human step) | failed | interrupted
  title       TEXT    NOT NULL,
  body        TEXT    NOT NULL,          -- JSON: message, choices, what to show, handoff artifact
  status      TEXT    NOT NULL,          -- open | answered | dismissed
  answer      TEXT,                      -- JSON: choice, comment
  created_at  TEXT    NOT NULL,
  answered_at TEXT
);
CREATE INDEX inbox_open ON inbox_items (status, created_at);
CREATE TABLE step_markers (
  step        INTEGER NOT NULL REFERENCES run_steps(id) ON DELETE CASCADE,
  attempt     INTEGER NOT NULL,
  started_at  TEXT    NOT NULL,
  PRIMARY KEY (step, attempt)
);
