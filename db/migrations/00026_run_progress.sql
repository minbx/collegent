-- +goose Up
-- Progress snapshot: when a run is cut off (out of turns, out of time,
-- cancelled, broken by a fault or a restart, or paused), nobody knew how far
-- it had got and people guessed from files in the work directory. The
-- snapshot is assembled by rules from the run's own event log (the tool calls
-- it already recorded) and its files: JSON, so its shape can grow without
-- another migration. A run that succeeded has no snapshot (its report says
-- what was done) and keeps the column NULL.
ALTER TABLE runs ADD COLUMN IF NOT EXISTS progress_snapshot jsonb;

-- +goose Down
ALTER TABLE runs DROP COLUMN IF EXISTS progress_snapshot;
