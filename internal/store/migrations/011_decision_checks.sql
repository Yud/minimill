-- Every check a trigger made on an event, in order, each passed, failed or
-- not reached, with the values it used: JSON, written by Core. Older decisions have none.
ALTER TABLE trigger_decisions ADD COLUMN checks TEXT NOT NULL DEFAULT '[]';
CREATE INDEX trigger_decisions_by_trigger ON trigger_decisions (trigger_id, decided_at);
