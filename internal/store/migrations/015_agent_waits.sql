-- An agent's wait_for: a run waits in an agent step
-- for an event on links of the agent's choosing, or for a time. It uses the
-- route step's table, so the poller watches it and the router delivers to it.
ALTER TABLE route_waits ADD COLUMN agent INTEGER NOT NULL DEFAULT 0;
ALTER TABLE route_waits ADD COLUMN links TEXT NOT NULL DEFAULT '[]'; -- JSON array: what the agent waits on
ALTER TABLE route_waits ADD COLUMN reason TEXT NOT NULL DEFAULT '';
