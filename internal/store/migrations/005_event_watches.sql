-- The ids of the watches that reported an event: only the triggers on those watches get it. Empty
-- means every trigger on its type.
ALTER TABLE connector_events ADD COLUMN watches TEXT NOT NULL DEFAULT '[]';
