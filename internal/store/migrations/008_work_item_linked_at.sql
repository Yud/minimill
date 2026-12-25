-- When each link was added to the work item, as a JSON object of link to
-- time. A PR's first poll reports what happened on it after its link.
-- '{}' for work items made
-- before: their links count from the work item's creation.
ALTER TABLE work_items ADD COLUMN linked_at TEXT NOT NULL DEFAULT '{}';
