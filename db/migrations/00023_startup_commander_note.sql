-- +goose Up
-- The Commander's one-line report about this start. One model call writes it
-- (no conversation, no run, no event log) and the platform-notice bell shows
-- it next to "server is up"; the columns also record what the call cost.
ALTER TABLE startup_notices
    ADD COLUMN commander_note     text NOT NULL DEFAULT '',
    ADD COLUMN commander_model    text NOT NULL DEFAULT '',
    ADD COLUMN commander_tokens   bigint  NOT NULL DEFAULT 0,
    ADD COLUMN commander_cost_usd double precision NOT NULL DEFAULT 0,
    ADD COLUMN commander_error    text NOT NULL DEFAULT '',
    ADD COLUMN commander_at       timestamptz;

-- +goose Down
ALTER TABLE startup_notices
    DROP COLUMN commander_note,
    DROP COLUMN commander_model,
    DROP COLUMN commander_tokens,
    DROP COLUMN commander_cost_usd,
    DROP COLUMN commander_error,
    DROP COLUMN commander_at;
