-- An agent's wait_for takes conditions: each an event
-- on a resource, with an optional if, and the run's values the if reads.
-- They replace the wait on a ticket (016).
ALTER TABLE route_waits ADD COLUMN conditions TEXT NOT NULL DEFAULT '[]';
ALTER TABLE route_waits ADD COLUMN run_values TEXT NOT NULL DEFAULT '{}';
ALTER TABLE route_waits DROP COLUMN ticket;
ALTER TABLE route_waits DROP COLUMN base;
