-- +goose Up
-- The model dossier. agent_records: one model in one seat of one finished
-- team run, with what the platform saw it do (facts, never scored). Written
-- when a run finishes (and rewritten when a resumed run finishes again);
-- older runs are filled in at startup. agent_scores: what people scored a
-- record, one row per rater, kept apart so one rater's leniency shows.
CREATE TABLE agent_records (
    run_id     uuid NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    agent_id   text NOT NULL,
    model      text NOT NULL,
    endpoint   text NOT NULL DEFAULT '',
    name       text NOT NULL DEFAULT '',
    track      text NOT NULL,              -- manage | craft
    duty_kind  text NOT NULL DEFAULT '',   -- craft only
    duty       text NOT NULL DEFAULT '',
    project_id uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    facts      jsonb NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (run_id, agent_id, model)
);
CREATE INDEX agent_records_model ON agent_records (model, track, duty_kind);

CREATE TABLE agent_scores (
    run_id     uuid NOT NULL,
    agent_id   text NOT NULL,
    model      text NOT NULL,
    rater_id   uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    dims       jsonb NOT NULL DEFAULT '{}',
    note       text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (run_id, agent_id, model, rater_id),
    FOREIGN KEY (run_id, agent_id, model) REFERENCES agent_records (run_id, agent_id, model) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE agent_scores;
DROP TABLE agent_records;
