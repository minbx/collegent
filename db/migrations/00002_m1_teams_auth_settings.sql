-- +goose Up
CREATE TABLE users (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    username      text NOT NULL UNIQUE,
    password_hash text NOT NULL,
    role          text NOT NULL,
    disabled      boolean NOT NULL DEFAULT false,
    created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sessions (
    token_hash   bytea PRIMARY KEY,
    user_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL
);
CREATE INDEX sessions_user_id ON sessions (user_id);

-- Model endpoints managed in the Web UI. API keys are AES-GCM encrypted
-- with the app secret (never stored or returned in plain text).
CREATE TABLE endpoints (
    id               text PRIMARY KEY,
    name             text NOT NULL,
    protocol         text NOT NULL,
    base_url         text NOT NULL DEFAULT '',
    api_key_enc      bytea,
    api_key_hint     text NOT NULL DEFAULT '',
    headers          jsonb NOT NULL DEFAULT '{}'::jsonb,
    max_concurrency  integer NOT NULL DEFAULT 4,
    first_party      boolean NOT NULL DEFAULT false,
    refusal_fallback boolean NOT NULL DEFAULT false,
    models           jsonb NOT NULL DEFAULT '[]'::jsonb,
    position         integer NOT NULL DEFAULT 0,
    updated_at       timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE teams (
    id         uuid PRIMARY KEY DEFAULT uuidv7(),
    name       text NOT NULL UNIQUE,
    config     jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE runs
    ADD COLUMN kind          text NOT NULL DEFAULT 'solo',
    ADD COLUMN team_id       uuid REFERENCES teams(id) ON DELETE SET NULL,
    ADD COLUMN team_name     text NOT NULL DEFAULT '',
    ADD COLUMN team_snapshot jsonb,
    ADD COLUMN report        jsonb,
    ADD COLUMN created_by    uuid REFERENCES users(id) ON DELETE SET NULL;

-- Team blackboard.
CREATE TABLE notes (
    id           uuid PRIMARY KEY DEFAULT uuidv7(),
    run_id       uuid NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    author       text NOT NULL,
    milestone_id text NOT NULL DEFAULT '',
    content      text NOT NULL,
    source_ids   text[] NOT NULL DEFAULT '{}',
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX notes_run_id ON notes (run_id);

-- Milestones (sub-questions). "claimed" = marked done by the team;
-- "evidenced" = done AND backed by a note that cites a fetched source.
CREATE TABLE milestones (
    run_id            uuid NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    id                text NOT NULL,
    position          integer NOT NULL,
    title             text NOT NULL,
    status            text NOT NULL DEFAULT 'pending',
    evidence_note_ids text[] NOT NULL DEFAULT '{}',
    comment           text NOT NULL DEFAULT '',
    claimed           boolean NOT NULL DEFAULT false,
    evidenced         boolean NOT NULL DEFAULT false,
    updated_at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (run_id, id)
);

-- +goose Down
DROP TABLE milestones;
DROP TABLE notes;
ALTER TABLE runs DROP COLUMN created_by, DROP COLUMN report, DROP COLUMN team_snapshot,
    DROP COLUMN team_name, DROP COLUMN team_id, DROP COLUMN kind;
DROP TABLE teams;
DROP TABLE endpoints;
DROP TABLE sessions;
DROP TABLE users;
