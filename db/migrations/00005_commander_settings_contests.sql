-- +goose Up
-- Application-wide settings edited in the web UI (e.g. the Commander's model).
CREATE TABLE app_settings (
    key        text PRIMARY KEY,
    value      jsonb NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- Runs started together on the same question (a contest) share a contest_id.
ALTER TABLE runs ADD COLUMN contest_id uuid;
CREATE INDEX runs_contest_id ON runs (contest_id) WHERE contest_id IS NOT NULL;

-- +goose Down
DROP INDEX runs_contest_id;
ALTER TABLE runs DROP COLUMN contest_id;
DROP TABLE app_settings;
