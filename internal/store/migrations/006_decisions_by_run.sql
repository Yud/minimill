-- The decision that started a run, for the run page's "Started by".
CREATE INDEX trigger_decisions_run ON trigger_decisions (run_id);
