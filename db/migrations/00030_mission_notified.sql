-- +goose Up
-- When a mission's end notice reached its conversation's log (or turned out
-- not to be needed). A finished mission with NULL here still owes its notice:
-- the chat queue lives in memory, so a restart between "mission finished" and
-- "notice delivered" would otherwise lose it without a trace. Startup sends
-- the notices still owed.
ALTER TABLE missions ADD COLUMN notified_at timestamptz;
-- Missions that ended before this column existed were handled by the old code.
UPDATE missions SET notified_at = finished_at WHERE finished_at IS NOT NULL;

-- +goose Down
ALTER TABLE missions DROP COLUMN notified_at;
