-- +goose Up
-- The research-tool configuration (search backend, limits, domain rules)
-- a run used, recorded when it starts.
ALTER TABLE runs ADD COLUMN tool_snapshot jsonb;
-- Tool usage statistics scan recent tool.result events.
CREATE INDEX events_type_ts ON events (type, ts);

-- +goose Down
DROP INDEX events_type_ts;
ALTER TABLE runs DROP COLUMN tool_snapshot;
