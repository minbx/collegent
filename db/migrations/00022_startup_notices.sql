-- +goose Up
-- Platform-level notices written once per successful server start. They are
-- not run or conversation events, so they do not belong in the event log.
CREATE TABLE startup_notices (
    id         uuid PRIMARY KEY DEFAULT uuidv7(),
    started_at timestamptz NOT NULL,
    pid        integer NOT NULL,
    parent_pid integer NOT NULL DEFAULT 0,
    reason     text NOT NULL,              -- cold | restart
    recovered  integer NOT NULL DEFAULT 0, -- interrupted runs picked up again
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX startup_notices_created_at ON startup_notices (created_at DESC);

-- +goose Down
DROP TABLE startup_notices;
