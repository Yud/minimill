-- The route step: runs that wait for events on
-- their work item, and the run that owns each work item, which closes it
-- when it ends.

-- The run whose end closes the work item: the one a trigger started on it
-- when it was new, or the run that made it when it opened a PR. Empty for
-- a work item no run made (a PR a person opened), which stays open until
-- you close it.
ALTER TABLE work_items ADD COLUMN owner_run TEXT NOT NULL DEFAULT '';

-- A run's route step while it waits: the poller watches its work item's
-- links for these events, and the router delivers them to the run before
-- any trigger sees them.
CREATE TABLE route_waits (
  run_id      TEXT PRIMARY KEY,
  step_id     INTEGER NOT NULL,
  project     TEXT NOT NULL,             -- the project's id
  work_item   TEXT NOT NULL,
  events      TEXT NOT NULL,             -- JSON array: the event types its cases name
  started_at  TEXT NOT NULL,
  ended_at    TEXT
);
CREATE INDEX route_waits_open ON route_waits (ended_at);
