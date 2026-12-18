-- +goose Up
-- One row per restart that was asked for: who asked, which conversation it
-- came from, and what was running at that moment. The process that answers
-- the request writes it; the process that starts next reads it and tells
-- those conversations the server is back. It is a table rather than columns
-- on startup_notices because the request exists before (and without) a start,
-- it carries a list of topics, and one start may answer no request at all.
CREATE TABLE restart_requests (
    id              uuid PRIMARY KEY DEFAULT uuidv7(),
    requested_at    timestamptz NOT NULL DEFAULT now(),
    user_id         uuid REFERENCES users(id) ON DELETE SET NULL,
    username        text NOT NULL DEFAULT '',
    conversation_id uuid REFERENCES conversations(id) ON DELETE SET NULL,
    source          text NOT NULL DEFAULT '',  -- admin | bootloader
    topics          jsonb NOT NULL DEFAULT '[]'::jsonb, -- [{kind,id,conversation_id,title}]
    notified_at     timestamptz  -- set by the next start once it announced the restart
);
CREATE INDEX restart_requests_pending ON restart_requests (requested_at DESC) WHERE notified_at IS NULL;

ALTER TABLE startup_notices ADD COLUMN restart_request_id uuid REFERENCES restart_requests(id) ON DELETE SET NULL;
ALTER TABLE startup_notices ADD COLUMN recovered_runs jsonb NOT NULL DEFAULT '[]'::jsonb;

-- +goose Down
ALTER TABLE startup_notices DROP COLUMN recovered_runs;
ALTER TABLE startup_notices DROP COLUMN restart_request_id;
DROP INDEX restart_requests_pending;
DROP TABLE restart_requests;
