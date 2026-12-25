-- A marker left by a planned stop (Ctrl-C, or the daemon replaced) rather
-- than a crash. At the next start, a step cut off by a planned stop is
-- retried on its own.
ALTER TABLE step_markers ADD COLUMN stopped INTEGER NOT NULL DEFAULT 0;
