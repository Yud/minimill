-- Triggers: events from connectors, where each
-- connector's polls left off, minimal work items, and what each trigger did
-- with each event.

-- Where the last poll of a watch left off, per connector scope.
CREATE TABLE cursors (
  scope       TEXT NOT NULL,             -- the connector scope: folder config and connector
  watch       TEXT NOT NULL,
  cursor      TEXT NOT NULL,             -- JSON, opaque to Minimill
  updated_at  TEXT NOT NULL,
  PRIMARY KEY (scope, watch)
);

-- Every event received. A second copy of an event (the same scope and id)
-- is dropped, so each is processed once.
CREATE TABLE connector_events (
  scope        TEXT NOT NULL,
  id           TEXT NOT NULL,            -- the connector's stable event id
  type         TEXT NOT NULL,            -- e.g. asana.task.assigned
  resource     TEXT NOT NULL,
  occurred_at  TEXT,
  links        TEXT NOT NULL,            -- JSON array
  payload      TEXT NOT NULL,            -- JSON, untrusted
  received_at  TEXT NOT NULL,
  PRIMARY KEY (scope, id)
);
CREATE INDEX connector_events_received ON connector_events (received_at);

-- The thing runs work on, such as a ticket. The minimal version: a key and
-- the runs on it, so a trigger's repeat policy can be checked.
CREATE TABLE work_items (
  key         TEXT PRIMARY KEY,          -- e.g. asana:1209876543
  source      TEXT NOT NULL,             -- the event type or "manual" that created it
  links       TEXT NOT NULL,             -- JSON array
  status      TEXT NOT NULL,             -- open | closed
  created_at  TEXT NOT NULL
);

-- What a trigger did with an event, and why: started a run, or skipped.
CREATE TABLE trigger_decisions (
  trigger_id  TEXT NOT NULL,
  scope       TEXT NOT NULL,
  event_id    TEXT NOT NULL,
  outcome     TEXT NOT NULL,             -- started | skipped
  reason      TEXT NOT NULL,             -- why it skipped (or a note), in words
  run_id      TEXT,                      -- the run it started
  work_item   TEXT,
  decided_at  TEXT NOT NULL,
  PRIMARY KEY (trigger_id, scope, event_id)
);
CREATE INDEX trigger_decisions_event ON trigger_decisions (scope, event_id);

-- Which work item a run works on, and which trigger started it (empty for
-- a manual start).
ALTER TABLE runs ADD COLUMN work_item TEXT;
ALTER TABLE runs ADD COLUMN trigger_id TEXT;
CREATE INDEX runs_work_item ON runs (work_item, project, workflow);
