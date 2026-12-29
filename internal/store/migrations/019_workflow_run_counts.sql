-- Run totals outlive the runs themselves.
CREATE TABLE workflow_run_counts (
  project  TEXT    NOT NULL,
  workflow TEXT    NOT NULL,
  runs     INTEGER NOT NULL,
  PRIMARY KEY (project, workflow)
);

-- Seed from the workflow id frozen in each retained run.
WITH retained AS (
  SELECT r.project, CASE WHEN json_valid(d.definition)
         THEN d.definition -> 'workflows' -> r.workflow ->> 'id'
         END AS workflow
  FROM runs r JOIN run_definitions d ON d.run_id = r.id
)
INSERT INTO workflow_run_counts (project, workflow, runs)
SELECT project, workflow, count(*) FROM retained
WHERE workflow <> ''
GROUP BY project, workflow;
