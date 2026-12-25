-- Work items belong to a project, so the poller can watch the PRs linked
-- to a project's open work items. Empty for
-- work items made before.
ALTER TABLE work_items ADD COLUMN project TEXT NOT NULL DEFAULT '';
ALTER TABLE work_items ADD COLUMN closed_at TEXT;
-- The branch its PR is on, which runs with a work_item workspace continue.
ALTER TABLE work_items ADD COLUMN branch TEXT NOT NULL DEFAULT '';
CREATE INDEX work_items_open ON work_items (project, status);
