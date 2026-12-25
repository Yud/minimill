-- An agent's wait_for on a ticket: it wakes when the
-- ticket is completed, or when a PR Minimill opened for the ticket is merged
-- into base. The PRs are found by the work items that link the ticket.
ALTER TABLE route_waits ADD COLUMN ticket INTEGER NOT NULL DEFAULT 0;
ALTER TABLE route_waits ADD COLUMN base TEXT NOT NULL DEFAULT '';
