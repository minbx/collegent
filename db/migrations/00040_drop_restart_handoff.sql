-- +goose Up
-- The hot-restart hand-over (00025) only ever worked under the Windows
-- bootloader, which is gone: POST /api/admin/restart, the restart requests it
-- wrote and the notices the next process posted from them. A start is told
-- apart from a cold one by the runs it interrupted, not by its parent process,
-- so parent_pid goes too. startup_notices itself stays.
ALTER TABLE startup_notices DROP COLUMN recovered_runs;
ALTER TABLE startup_notices DROP COLUMN restart_request_id;
ALTER TABLE startup_notices DROP COLUMN parent_pid;
DROP TABLE restart_requests;

-- +goose Down
CREATE TABLE restart_requests (
    id              uuid PRIMARY KEY DEFAULT uuidv7(),
    requested_at    timestamptz NOT NULL DEFAULT now(),
    user_id         uuid REFERENCES users(id) ON DELETE SET NULL,
    username        text NOT NULL DEFAULT '',
    conversation_id uuid REFERENCES conversations(id) ON DELETE SET NULL,
    source          text NOT NULL DEFAULT '',
    topics          jsonb NOT NULL DEFAULT '[]'::jsonb,
    notified_at     timestamptz
);
CREATE INDEX restart_requests_pending ON restart_requests (requested_at DESC) WHERE notified_at IS NULL;
ALTER TABLE startup_notices ADD COLUMN parent_pid integer NOT NULL DEFAULT 0;
ALTER TABLE startup_notices ADD COLUMN restart_request_id uuid REFERENCES restart_requests(id) ON DELETE SET NULL;
ALTER TABLE startup_notices ADD COLUMN recovered_runs jsonb NOT NULL DEFAULT '[]'::jsonb;
