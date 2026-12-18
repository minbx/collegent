-- +goose Up
-- The auditor: an independent model that reads a finished run's record
-- (messages, commands, receipts, files, members' confidential notes) and
-- reports what went wrong and whose problem it is (a model's or the
-- platform's) straight to the user. Off by default: it takes part when the
-- user asks, when the Commander proposes it and the user approves, or —
-- when a project turns it on — when a run ends with a risk sign.
ALTER TABLE projects ADD COLUMN auditor jsonb NOT NULL DEFAULT '{}';

CREATE TABLE audits (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    run_id        uuid NOT NULL REFERENCES runs(id) ON DELETE CASCADE, -- the audit's own run
    target_run_id uuid NOT NULL REFERENCES runs(id) ON DELETE CASCADE, -- the run audited
    trigger       text NOT NULL,                    -- manual | commander | risk
    reasons       jsonb NOT NULL DEFAULT '[]',
    requested_by  text NOT NULL DEFAULT '',
    summary       text NOT NULL DEFAULT '',
    findings      jsonb NOT NULL DEFAULT '[]',
    created_at    timestamptz NOT NULL DEFAULT now(),
    finished_at   timestamptz
);
CREATE INDEX audits_target ON audits (target_run_id, created_at DESC);
CREATE INDEX audits_created ON audits (created_at DESC);

-- +goose Down
DROP TABLE audits;
ALTER TABLE projects DROP COLUMN auditor;
