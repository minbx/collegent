-- +goose Up
CREATE TABLE runs (
    id          uuid PRIMARY KEY DEFAULT uuidv7(),
    created_at  timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    status      text NOT NULL,
    endpoint    text NOT NULL,
    model       text NOT NULL,
    prompt      text NOT NULL,
    final_text  text NOT NULL DEFAULT '',
    error       text NOT NULL DEFAULT '',
    usage       jsonb NOT NULL DEFAULT '{}'::jsonb,
    cost_usd    double precision NOT NULL DEFAULT 0
);

-- Append-only event log. mission/assignment/team columns are reserved for
-- later milestones so the log never needs to be rewritten.
CREATE TABLE events (
    id            bigserial PRIMARY KEY,
    ts            timestamptz NOT NULL DEFAULT now(),
    run_id        uuid REFERENCES runs(id) ON DELETE CASCADE,
    mission_id    uuid,
    assignment_id uuid,
    team_id       uuid,
    agent_id      text NOT NULL DEFAULT '',
    parent_id     bigint REFERENCES events(id),
    type          text NOT NULL,
    payload       jsonb NOT NULL
);
CREATE INDEX events_run_id_id ON events (run_id, id);
CREATE INDEX events_type ON events (type);

CREATE TABLE sources (
    id          uuid PRIMARY KEY DEFAULT uuidv7(),
    run_id      uuid REFERENCES runs(id) ON DELETE CASCADE,
    url         text NOT NULL,
    final_url   text NOT NULL,
    title       text NOT NULL DEFAULT '',
    content     text NOT NULL,
    fetched_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sources_run_id ON sources (run_id);

-- +goose Down
DROP TABLE sources;
DROP TABLE events;
DROP TABLE runs;
