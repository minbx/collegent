-- +goose Up
-- Pausing is not cancelling: a paused run keeps its context and files and can
-- carry on later. The reason is required by the API and shown in the UI; the
-- resume clears it (the run.resumed event keeps the history).
ALTER TABLE runs ADD COLUMN IF NOT EXISTS pause_reason text;

-- +goose Down
ALTER TABLE runs DROP COLUMN IF EXISTS pause_reason;
