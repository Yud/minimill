-- What the last check at startup found about each workflow: whether it
-- loaded, the hash of its files, and its open notice (empty when none).
CREATE TABLE workflow_health (
  project    TEXT    NOT NULL,
  workflow   TEXT    NOT NULL,
  name       TEXT    NOT NULL,
  hash       TEXT    NOT NULL,
  loaded     INTEGER NOT NULL,
  notice     TEXT    NOT NULL DEFAULT '',
  notice_at  TEXT,
  PRIMARY KEY (project, workflow)
);
