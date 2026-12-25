-- What an action step called, as its workflow wrote it (tracker.ticket.get,
-- or github.pr.open), and the connector's operation that served it
-- (jira.issue.get): an interface call resolves to a connector at run time.
-- Empty for other steps and steps from before.
ALTER TABLE run_steps ADD COLUMN action TEXT;
ALTER TABLE run_steps ADD COLUMN served_by TEXT;
